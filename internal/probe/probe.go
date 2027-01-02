package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

const (
	StatusOnline   = "online"
	StatusDegraded = "degraded"
	StatusOffline  = "offline"
	StatusUnknown  = "unknown"

	ProbeModeTCP = "tcp"
	ProbeModeTLS = "tls"

	defaultTimeout           = 5 * time.Second
	defaultDegradedThreshold = 1500 * time.Millisecond
	defaultMaxConcurrency    = 6
	defaultHistorySize       = 10
)

// MemberNodeStatus is the strictly sanitized node status view returned to team members.
// It intentionally omits target host/port, listen address, and raw dial error details.
type MemberNodeStatus struct {
	ProtocolStatus string     `json:"protocol_status"`
	ProbeMode      string     `json:"probe_mode"`
	InboundID      int        `json:"inbound_id"`
	Name           string     `json:"name"`
	Protocol       string     `json:"protocol"`
	Network        string     `json:"network"`
	Security       string     `json:"security"`
	Status         string     `json:"status"`
	LatencyMs      int64      `json:"latency_ms"`
	UptimePct      float64    `json:"uptime_pct"`
	CheckedAt      *time.Time `json:"checked_at"`
}

// AdminNodeStatus is the detailed node status view returned to administrators.
type AdminNodeStatus struct {
	ProtocolStatus string     `json:"protocol_status"`
	InboundID      int        `json:"inbound_id"`
	Name           string     `json:"name"`
	PlanNames      []string   `json:"plan_names,omitempty"`
	Protocol       string     `json:"protocol"`
	Network        string     `json:"network"`
	Security       string     `json:"security"`
	Target         string     `json:"target"`
	ProbeMode      string     `json:"probe_mode"`
	Status         string     `json:"status"`
	LatencyMs      int64      `json:"latency_ms"`
	UptimePct      float64    `json:"uptime_pct"`
	SampleCount    int        `json:"sample_count"`
	Error          string     `json:"error,omitempty"`
	CheckedAt      *time.Time `json:"checked_at"`
}

// ProbeTarget represents a deduplicated host:port endpoint to probe.
type ProbeTarget struct {
	Key       string // host:port
	Host      string
	Port      int
	UseTLS    bool
	SNI       string
	ProbeMode string // "tcp" | "tls"
}

// A TLS probe measures the handshake for a particular SNI, even when several
// inherited and overridden domains use the same preferred IP and port.
func (t ProbeTarget) cacheKey() string {
	if t.UseTLS {
		return t.Key + "/tls/" + strings.ToLower(t.SNI)
	}
	return t.Key
}

type targetState struct {
	Target      ProbeTarget
	Status      string
	LatencyMs   int64
	Error       string
	CheckedAt   time.Time
	History     []bool // up to last 10 outcomes (true = online/degraded, false = offline)
	UptimePct   float64
	SampleCount int
}

type nodeDescriptor struct {
	InboundID int
	Name      string
	PlanNames []string
	Protocol  string
	Network   string
	Security  string
	Target    ProbeTarget
}

type Prober struct {
	requests          chan struct{}
	store             *store.Store
	defaultInterval   time.Duration
	timeout           time.Duration
	degradedThreshold time.Duration
	maxConcurrency    int
	historySize       int
	logger            *slog.Logger

	// probeMu prevents overlapping probe rounds (single-instance anti-reentrancy).
	probeMu sync.Mutex

	mu           sync.RWMutex
	targets      map[string]*targetState
	inbounds     map[int]xui.Inbound
	hasProbed    bool
	adminNodes   []nodeDescriptor
	lastProbedAt *time.Time
}

func New(st *store.Store, defaultInterval time.Duration, logger *slog.Logger) *Prober {
	if defaultInterval < 10*time.Second {
		defaultInterval = 120 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Prober{
		requests:          make(chan struct{}, 1),
		store:             st,
		defaultInterval:   defaultInterval,
		timeout:           defaultTimeout,
		degradedThreshold: defaultDegradedThreshold,
		maxConcurrency:    defaultMaxConcurrency,
		historySize:       defaultHistorySize,
		logger:            logger,
		targets:           make(map[string]*targetState),
		inbounds:          make(map[int]xui.Inbound),
	}
}

// SetThresholds overrides timeout and degraded latency threshold (primarily for tests).
func (p *Prober) SetThresholds(timeout, degradedThreshold time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if timeout > 0 {
		p.timeout = timeout
	}
	if degradedThreshold > 0 {
		p.degradedThreshold = degradedThreshold
	}
}

func (p *Prober) currentInterval(ctx context.Context) time.Duration {
	if p.store != nil {
		if settings, err := p.store.GetSiteSettings(ctx); err == nil && settings.ProbeIntervalSeconds >= 10 {
			return time.Duration(settings.ProbeIntervalSeconds) * time.Second
		}
	}
	return p.defaultInterval
}

// RequestProbe coalesces mutations while preserving a round after any in-flight
// check. The background worker owns all automatic panel reads and stops with Run.
func (p *Prober) RequestProbe() {
	select {
	case p.requests <- struct{}{}:
	default:
	}
}

func (p *Prober) Run(ctx context.Context) {
	p.RequestProbe()
	for ctx.Err() == nil {
		timer := time.NewTimer(p.currentInterval(ctx))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.requests:
			timer.Stop()
		case <-timer.C:
		}
		if _, err := p.ProbeOnce(ctx); err != nil && ctx.Err() == nil {
			p.logger.Warn("node probe finished with warning", "error", err)
		}
	}
}

// TryProbeOnce runs a probe round only if no other round is currently active.
func (p *Prober) TryProbeOnce(ctx context.Context) ([]AdminNodeStatus, error) {
	if !p.probeMu.TryLock() {
		return p.AdminStatus(ctx), nil
	}
	defer p.probeMu.Unlock()
	return p.probeLocked(ctx)
}

// ProbeOnce runs a full probe round (serializing with any in-flight round) and returns the latest admin status.
func (p *Prober) ProbeOnce(ctx context.Context) ([]AdminNodeStatus, error) {
	p.probeMu.Lock()
	defer p.probeMu.Unlock()
	return p.probeLocked(ctx)
}

func (p *Prober) probeLocked(ctx context.Context) ([]AdminNodeStatus, error) {
	if p.store == nil {
		return []AdminNodeStatus{}, nil
	}
	settings, err := p.store.GetSiteSettings(ctx)
	if err != nil {
		return p.AdminStatus(ctx), err
	}
	if strings.TrimSpace(settings.XUI.BaseURL) == "" {
		return []AdminNodeStatus{}, nil
	}

	cli, err := xui.NewClient(settings.XUI)
	if err != nil {
		return p.AdminStatus(ctx), err
	}
	inbounds, err := cli.ListInbounds(ctx)
	if err != nil {
		return p.AdminStatus(ctx), fmt.Errorf("list 3x-ui inbounds: %w", err)
	}
	plans, err := p.store.ListPlans(ctx)
	if err != nil {
		return p.AdminStatus(ctx), err
	}

	inMap := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = in
	}

	resolvedPlans := make([]model.Plan, len(plans))
	for i, pl := range plans {
		pl.InboundBindings = nodecatalog.ResolvePlanBindingsForInbounds(ctx, p.store, pl, inbounds, true)
		resolvedPlans[i] = pl
	}
	descriptors, uniqueTargets := deriveTargets(resolvedPlans, inbounds, true, settings)

	// Also probe targets from any in-progress/partially-failed plan sync target or intermediate user plans
	// so synced members see live probe status on newly added targets without polluting admin plan names.
	if pendingSyncs, psErr := p.store.ListPlanSyncStates(ctx); psErr == nil && len(pendingSyncs) > 0 {
		var extraPlans []model.Plan
		for _, st := range pendingSyncs {
			if st == nil {
				continue
			}
			tp := st.TargetPlan
			tp.InboundBindings = nodecatalog.ResolvePlanBindingsForInbounds(ctx, p.store, tp, inbounds, true)
			extraPlans = append(extraPlans, tp)
			for _, up := range st.UserPlans {
				upCopy := up
				upCopy.InboundBindings = nodecatalog.ResolvePlanBindingsForInbounds(ctx, p.store, upCopy, inbounds, true)
				extraPlans = append(extraPlans, upCopy)
			}
		}
		if len(extraPlans) > 0 {
			_, extraTargets := deriveTargets(extraPlans, inbounds, true, settings)
			seenKeys := make(map[string]bool, len(uniqueTargets))
			for _, t := range uniqueTargets {
				seenKeys[t.cacheKey()] = true
			}
			for _, et := range extraTargets {
				if seenKeys[et.cacheKey()] {
					continue
				}
				seenKeys[et.cacheKey()] = true
				uniqueTargets = append(uniqueTargets, et)
			}
		}
	}

	// Probe deduplicated targets with bounded concurrency.
	results := p.probeAllTargets(ctx, uniqueTargets)
	now := time.Now().UTC()

	p.mu.Lock()
	p.inbounds = inMap
	p.hasProbed = true
	p.adminNodes = descriptors
	p.lastProbedAt = &now
	for key, res := range results {
		st, ok := p.targets[key]
		if !ok {
			st = &targetState{Target: res.target}
			p.targets[key] = st
		}
		st.Target = res.target
		st.Status = res.status
		st.LatencyMs = res.latencyMs
		st.Error = res.errMsg
		st.CheckedAt = now
		st.History = append(st.History, res.status == StatusOnline || res.status == StatusDegraded)
		if len(st.History) > p.historySize {
			st.History = st.History[len(st.History)-p.historySize:]
		}
		st.SampleCount = len(st.History)
		st.UptimePct = calcUptimePct(st.History)
	}
	// Prune stale targets that are no longer referenced.
	activeKeys := make(map[string]bool, len(uniqueTargets))
	for _, t := range uniqueTargets {
		activeKeys[t.cacheKey()] = true
	}
	for k := range p.targets {
		if !activeKeys[k] {
			delete(p.targets, k)
		}
	}
	p.mu.Unlock()

	return p.AdminStatus(ctx), nil
}

type ProbeOutcome struct {
	target    ProbeTarget
	status    string
	latencyMs int64
	errMsg    string
}

func (o ProbeOutcome) Status() string   { return o.status }
func (o ProbeOutcome) LatencyMs() int64 { return o.latencyMs }
func (o ProbeOutcome) Error() string    { return o.errMsg }

func (p *Prober) probeAllTargets(ctx context.Context, targets []ProbeTarget) map[string]ProbeOutcome {
	out := make(map[string]ProbeOutcome, len(targets))
	if len(targets) == 0 {
		return out
	}

	p.mu.RLock()
	timeout := p.timeout
	degraded := p.degradedThreshold
	maxConc := p.maxConcurrency
	p.mu.RUnlock()

	if maxConc <= 0 {
		maxConc = defaultMaxConcurrency
	}
	sem := make(chan struct{}, maxConc)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, t := range targets {
		target := t
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			res := ProbeTargetOnce(ctx, target, timeout, degraded)
			mu.Lock()
			out[target.cacheKey()] = res
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// ProbeTargetOnce probes a single TCP (or TCP+TLS) target and classifies its status.
func ProbeTargetOnce(ctx context.Context, target ProbeTarget, timeout, degradedThreshold time.Duration) ProbeOutcome {
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	if degradedThreshold <= 0 {
		degradedThreshold = defaultDegradedThreshold
	}
	host := strings.Trim(strings.TrimSpace(target.Host), "[]")
	if host == "" || strings.ContainsAny(host, " \t\r\n") || (strings.Contains(host, ":") && net.ParseIP(host) == nil) || target.Port <= 0 || target.Port > 65535 {
		return ProbeOutcome{
			target: target,
			status: StatusOffline,
			errMsg: "invalid probe target host or port",
		}
	}
	addr := net.JoinHostPort(host, strconv.Itoa(target.Port))
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(probeCtx, "tcp", addr)
	if err != nil {
		return ProbeOutcome{
			target: target,
			status: StatusOffline,
			errMsg: err.Error(),
		}
	}

	if target.UseTLS {
		tlsCfg := &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // Connectivity probe tolerates self-signed origin certificates
		}
		if sni := strings.TrimSpace(target.SNI); sni != "" && net.ParseIP(sni) == nil {
			tlsCfg.ServerName = sni
		}
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(probeCtx); err != nil {
			_ = conn.Close()
			return ProbeOutcome{
				target: target,
				status: StatusOffline,
				errMsg: "tls handshake: " + err.Error(),
			}
		}
		_ = tlsConn.Close()
	} else {
		_ = conn.Close()
	}

	elapsed := time.Since(start)
	latencyMs := elapsed.Milliseconds()
	status := StatusOnline
	if elapsed >= degradedThreshold {
		status = StatusDegraded
	}
	return ProbeOutcome{
		target:    target,
		status:    status,
		latencyMs: latencyMs,
	}
}

// LastProbedAt returns the timestamp of the last completed probe round.
func (p *Prober) LastProbedAt() *time.Time {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.lastProbedAt == nil {
		return nil
	}
	cp := *p.lastProbedAt
	return &cp
}

// CachedInbounds returns a snapshot of the last fetched 3x-ui inbounds if at least one probe succeeded.
func (p *Prober) CachedInbounds() ([]xui.Inbound, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if !p.hasProbed {
		return nil, false
	}
	out := make([]xui.Inbound, 0, len(p.inbounds))
	for _, in := range p.inbounds {
		out = append(out, in)
	}
	return out, true
}

// AdminStatus returns detailed node status for all plan-bound nodes and enabled 3x-ui inbounds.
func (p *Prober) AdminStatus(ctx context.Context) []AdminNodeStatus {
	p.mu.RLock()
	descs := make([]nodeDescriptor, len(p.adminNodes))
	copy(descs, p.adminNodes)
	targetCopy := make(map[string]targetState, len(p.targets))
	for k, v := range p.targets {
		cp := *v
		targetCopy[k] = cp
	}
	p.mu.RUnlock()

	// Probe outcomes are cached, but an approved pool edit changes membership immediately.
	if p.store != nil {
		inbounds, known := p.CachedInbounds()
		if settings, err := p.store.GetSiteSettings(ctx); err == nil {
			if plans, err := p.store.ListPlans(ctx); err == nil {
				for i := range plans {
					plans[i].InboundBindings = nodecatalog.ResolvePlanBindingsForInbounds(ctx, p.store, plans[i], inbounds, known)
				}
				descs, _ = deriveTargets(plans, inbounds, known, settings)
			}
		}
	}

	out := make([]AdminNodeStatus, 0, len(descs))
	for _, d := range descs {
		var planNames []string
		if len(d.PlanNames) > 0 {
			planNames = append([]string(nil), d.PlanNames...)
		}
		item := AdminNodeStatus{
			ProtocolStatus: model.ProtocolPending,
			InboundID:      d.InboundID,
			Name:           d.Name,
			PlanNames:      planNames,
			Protocol:       d.Protocol,
			Network:        d.Network,
			Security:       d.Security,
			Target:         d.Target.Key,
			ProbeMode:      d.Target.ProbeMode,
			Status:         StatusUnknown,
		}
		if st, ok := targetCopy[d.Target.cacheKey()]; ok {
			item.Status = st.Status
			item.LatencyMs = st.LatencyMs
			item.UptimePct = st.UptimePct
			item.SampleCount = st.SampleCount
			item.Error = st.Error
			t := st.CheckedAt
			item.CheckedAt = &t
		}
		out = append(out, item)
	}
	return out
}

// MemberStatus returns strictly sanitized node status restricted to the given plan.
func (p *Prober) MemberStatus(ctx context.Context, planID *int64) []MemberNodeStatus {
	if planID == nil || p.store == nil {
		return []MemberNodeStatus{}
	}
	plan, err := p.store.GetPlan(ctx, *planID)
	if err != nil {
		return []MemberNodeStatus{}
	}
	nodes, _ := p.memberStatusForPlan(ctx, plan)
	return nodes
}

// MemberStatusForUser returns strictly sanitized node status restricted to the member's
// effective plan, accounting for any in-progress or partially-failed plan sync checkpoint
// so removed inbounds are never re-expanded and corrupt checkpoints surface explicitly.
func (p *Prober) MemberStatusForUser(ctx context.Context, u model.User) ([]MemberNodeStatus, error) {
	if u.PlanID == nil || p.store == nil {
		return []MemberNodeStatus{}, nil
	}
	plan, err := p.store.GetPlan(ctx, *u.PlanID)
	if errors.Is(err, store.ErrNotFound) {
		return []MemberNodeStatus{}, nil
	}
	if err != nil {
		return nil, err
	}
	pending, err := p.store.GetPlanSyncState(ctx, plan.ID)
	if err != nil {
		return nil, err
	}
	eff := pending.EffectivePlanForUser(u.ID, plan)
	return p.memberStatusForPlan(ctx, eff)
}

// MemberDirectory holds the bindings used by the status list and the inbound
// snapshot used to resolve them. Cached data may describe status during a panel
// outage, but only a current snapshot can determine what a subscription exports.
type MemberDirectory struct {
	Bindings []model.PlanInboundBinding
	Inbounds []xui.Inbound
	Current  bool
}

func (p *Prober) ResolveMemberDirectory(ctx context.Context, plan model.Plan, settings model.SiteSettings) (MemberDirectory, error) {
	if len(plan.InboundBindings) == 0 && len(plan.NodeIDs) == 0 {
		return MemberDirectory{Bindings: []model.PlanInboundBinding{}, Current: true}, nil
	}
	var directory MemberDirectory
	var known bool
	if strings.TrimSpace(settings.XUI.BaseURL) != "" {
		cli, err := xui.NewClient(settings.XUI)
		if err == nil {
			directory.Inbounds, err = cli.ListInbounds(ctx)
		}
		if err == nil {
			directory.Current, known = true, true
		} else {
			directory.Inbounds, known = p.CachedInbounds()
			if !known && len(plan.NodeIDs) > 0 {
				return directory, err
			}
		}
	}
	if !known && len(plan.NodeIDs) > 0 {
		return directory, errors.New("缺少入站目录，无法读取当前套餐节点")
	}
	directory.Bindings = nodecatalog.ResolvePlanBindingsForInbounds(ctx, p.store, plan, directory.Inbounds, known)
	return directory, nil
}

func (p *Prober) memberStatusForPlan(ctx context.Context, plan model.Plan) ([]MemberNodeStatus, error) {
	settings, err := p.store.GetSiteSettings(ctx)
	if err != nil {
		return nil, err
	}
	directory, err := p.ResolveMemberDirectory(ctx, plan, settings)
	if err != nil {
		return nil, err
	}
	inMap := make(map[int]xui.Inbound, len(directory.Inbounds))
	for _, in := range directory.Inbounds {
		inMap[in.ID] = in
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]MemberNodeStatus, 0, len(directory.Bindings))
	for i := range directory.Bindings {
		b := directory.Bindings[i]
		in, hasInbound := inMap[b.InboundID]
		desc := buildDescriptor(in, hasInbound, &b, settings)
		item := MemberNodeStatus{
			ProtocolStatus: model.ProtocolPending, ProbeMode: desc.Target.ProbeMode,
			InboundID: desc.InboundID,
			Name:      desc.Name,
			Protocol:  desc.Protocol,
			Network:   desc.Network,
			Security:  desc.Security,
			Status:    StatusUnknown,
		}
		if st, ok := p.targets[desc.Target.cacheKey()]; ok {
			item.Status = st.Status
			item.LatencyMs = st.LatencyMs
			item.UptimePct = st.UptimePct
			t := st.CheckedAt
			item.CheckedAt = &t
		}
		out = append(out, item)
	}
	return out, nil
}

// DeriveProbeTarget computes the effective host, port, and TLS mode for a single inbound/binding pair.
func DeriveProbeTarget(in xui.Inbound, hasInbound bool, binding *model.PlanInboundBinding, settings model.SiteSettings) ProbeTarget {
	var parsed xui.ParsedNode
	if hasInbound {
		parsed = xui.ParseInboundNode(in, binding, settings.DefaultPublicHost, settings.XUI.BaseURL, "", "")
	}

	host := ""
	port := in.Port
	sni := parsed.SNI
	security := parsed.Security

	if binding != nil {
		if h := strings.TrimSpace(binding.PublicHost); h != "" {
			host = h
		}
		if binding.PublicPort > 0 {
			port = binding.PublicPort
		}
		if s := strings.TrimSpace(binding.SNI); s != "" {
			sni = s
		}
		switch strings.ToLower(strings.TrimSpace(binding.TLSOverride)) {
		case "tls":
			security = "tls"
		case "none":
			security = "none"
		}
	}

	if host == "" {
		listen := strings.TrimSpace(in.Listen)
		if listen == "" || listen == "0.0.0.0" || listen == "::" || listen == "[::]" {
			host = "127.0.0.1"
		} else {
			host = listen
		}
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		host = "127.0.0.1"
	}
	if port <= 0 {
		port = 443
	}

	useTLS := false
	explicitTLS := binding != nil && strings.EqualFold(strings.TrimSpace(binding.TLSOverride), "tls")
	if security == "tls" && (explicitTLS || port == 443 || port == 8443 || (hasInbound && parsed.Security == "tls")) {
		useTLS = true
	}
	if useTLS && sni == "" {
		sni = host
	}

	mode := ProbeModeTCP
	if useTLS {
		mode = ProbeModeTLS
	}

	return ProbeTarget{
		Key:       net.JoinHostPort(host, strconv.Itoa(port)),
		Host:      host,
		Port:      port,
		UseTLS:    useTLS,
		SNI:       sni,
		ProbeMode: mode,
	}
}

func buildDescriptor(in xui.Inbound, hasInbound bool, binding *model.PlanInboundBinding, settings model.SiteSettings) nodeDescriptor {
	target := DeriveProbeTarget(in, hasInbound, binding, settings)
	var name, proto, network, security string
	inboundID := in.ID
	if binding != nil {
		inboundID = binding.InboundID
	}
	if hasInbound {
		parsed := xui.ParseInboundNode(in, binding, settings.DefaultPublicHost, settings.XUI.BaseURL, "", "")
		name = parsed.Name
		proto = parsed.Protocol
		network = parsed.Network
		security = parsed.Security
	} else {
		if binding != nil && strings.TrimSpace(binding.Remark) != "" {
			name = strings.TrimSpace(binding.Remark)
		} else {
			name = fmt.Sprintf("Inbound #%d", inboundID)
		}
		proto = "unknown"
		network = "tcp"
		security = "none"
		if binding != nil && strings.EqualFold(strings.TrimSpace(binding.TLSOverride), "tls") {
			security = "tls"
		}
	}
	return nodeDescriptor{
		InboundID: inboundID,
		Name:      name,
		Protocol:  proto,
		Network:   network,
		Security:  security,
		Target:    target,
	}
}

func deriveTargets(plans []model.Plan, inbounds []xui.Inbound, inboundsKnown bool, settings model.SiteSettings) ([]nodeDescriptor, []ProbeTarget) {
	inMap := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = in
	}

	seenTargets := make(map[string]bool)
	var uniqueTargets []ProbeTarget
	addTarget := func(t ProbeTarget) {
		key := t.cacheKey()
		if !seenTargets[key] {
			seenTargets[key] = true
			uniqueTargets = append(uniqueTargets, t)
		}
	}

	// Deduplicate admin display nodes by (inbound_id, target.Key) while merging plan names.
	type nodeKey struct {
		inboundID int
		targetKey string
	}
	descIndex := make(map[nodeKey]int)
	var descriptors []nodeDescriptor
	boundInboundIDs := make(map[int]bool)

	for _, plan := range plans {
		for i := range plan.InboundBindings {
			b := plan.InboundBindings[i]
			in, hasInbound := inMap[b.InboundID]
			if inboundsKnown && (!hasInbound || !in.Enable) {
				continue
			}
			if hasInbound && !in.Enable {
				continue
			}
			boundInboundIDs[b.InboundID] = true
			desc := buildDescriptor(in, hasInbound, &b, settings)
			addTarget(desc.Target)

			k := nodeKey{inboundID: desc.InboundID, targetKey: desc.Target.cacheKey()}
			if idx, exists := descIndex[k]; exists {
				if !containsStr(descriptors[idx].PlanNames, plan.Name) {
					descriptors[idx].PlanNames = append(descriptors[idx].PlanNames, plan.Name)
				}
			} else {
				desc.PlanNames = []string{plan.Name}
				descIndex[k] = len(descriptors)
				descriptors = append(descriptors, desc)
			}
		}
	}

	// Also include enabled 3x-ui inbounds not yet bound to any plan for admin visibility.
	for _, in := range inbounds {
		if !in.Enable || boundInboundIDs[in.ID] {
			continue
		}
		desc := buildDescriptor(in, true, nil, settings)
		addTarget(desc.Target)
		descriptors = append(descriptors, desc)
	}

	return descriptors, uniqueTargets
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func calcUptimePct(history []bool) float64 {
	if len(history) == 0 {
		return 0
	}
	okCount := 0
	for _, ok := range history {
		if ok {
			okCount++
		}
	}
	pct := float64(okCount) * 100.0 / float64(len(history))
	return math.Round(pct*10) / 10
}
