package nodecatalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

const (
	defaultCFPoolTimeout      = 10 * time.Second
	maxCFPoolRedirects        = 3
	defaultMinRefreshInterval = 30 * time.Second
	defaultAutoPollInterval   = 5 * time.Minute
	defaultAutoErrorBackoff   = 15 * time.Minute
)

// UpsertNodeRequest is the payload accepted by PUT /api/admin/node-catalog/{id}.
type UpsertNodeRequest struct {
	InheritCFDomain *bool                       `json:"inherit_cf_domain"`
	Name            string                      `json:"name"`
	Mode            string                      `json:"mode"`
	Host            string                      `json:"host"`
	Port            int                         `json:"port"`
	Overrides       *model.NodeCatalogOverrides `json:"overrides,omitempty"`
}

// UpdateCFPoolRequest is the payload accepted by PUT /api/admin/cf-pool.
type UpdateCFPoolRequest struct {
	Addresses       []string  `json:"addresses"`
	ManualAddresses *[]string `json:"manual_addresses,omitempty"`
	AddressesText   string    `json:"addresses_text,omitempty"`
	SourceURL       string    `json:"source_url"`
	AutoRefresh     bool      `json:"auto_refresh"`
	IntervalHours   int       `json:"interval_hours"`
}

// ProjectionStatus reports whether materialized plans.inbound_bindings_json match the latest
// node catalog and CF pool versions and exposes any recoverable projection failure.
type ProjectionStatus struct {
	Pending               bool   `json:"pending"`
	TargetCatalogVersion  int64  `json:"target_catalog_version"`
	AppliedCatalogVersion int64  `json:"applied_catalog_version"`
	TargetPoolVersion     int64  `json:"target_pool_version"`
	AppliedPoolVersion    int64  `json:"applied_pool_version"`
	LastError             string `json:"last_error,omitempty"`
}

type flightKey struct {
	sourceURL     string
	sourceVersion int64
}

type refreshFlight struct {
	done chan struct{}
	err  error
}

type bootstrapFlight struct {
	done          chan struct{}
	inbounds      []xui.Inbound
	inboundsKnown bool
	settings      model.SiteSettings
	report        MigrationReport
	err           error
}

type refreshScope int

const (
	refreshScopeAll refreshScope = iota
	refreshScopeInbound
	refreshScopeCFPool
)

// Manager orchestrates reusable node catalog configs, the shared CF address pool,
// safe HTTPS remote refreshes, lossless legacy bootstrap, and plan binding materialization.
type Manager struct {
	previewsMu         sync.Mutex
	previews           map[string]poolTicket
	store              *store.Store
	logger             *slog.Logger
	httpClient         *http.Client
	nowFunc            func() time.Time
	minRefreshInterval time.Duration
	onChanged          func()

	mu                sync.RWMutex
	client            *http.Client
	lastProjectionErr string

	bootstrapMu     sync.Mutex
	bootstrapFlight *bootstrapFlight

	flightMu                       sync.Mutex
	flights                        map[flightKey]*refreshFlight
	lastManualRefreshAt            time.Time
	lastManualRefreshSourceVersion int64
	lastAutoRefreshTryAt           time.Time
	lastAutoRefreshSourceVersion   int64

	refreshSeq     atomic.Int64
	lastAppliedSeq atomic.Int64
}

func safeCFPoolCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxCFPoolRedirects {
		return ErrTooManyRedirects
	}
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	return ValidateCFPoolSourceURL(req.URL.String())
}

// NewSafeCFPoolHTTPClient builds a strict SSRF-hardened HTTPS client reusing the repository's
// rulesets safe outbound transport, tightened to HTTPS-only, max 3 redirects, no credentials,
// and Cloudflare official full-range URL blocking on every redirect hop.
func NewSafeCFPoolHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultCFPoolTimeout
	}
	cli := rulesets.NewSafeHTTPClient(timeout)
	if tr, ok := cli.Transport.(*http.Transport); ok {
		tr.TLSHandshakeTimeout = 5 * time.Second
		tr.ResponseHeaderTimeout = 8 * time.Second
	}
	cli.CheckRedirect = safeCFPoolCheckRedirect
	return cli
}

// New creates a new nodecatalog Manager.
func New(st *store.Store, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	safeClient := NewSafeCFPoolHTTPClient(defaultCFPoolTimeout)
	return &Manager{
		store:              st,
		logger:             logger,
		httpClient:         safeClient,
		client:             safeClient,
		nowFunc:            func() time.Time { return time.Now().UTC() },
		minRefreshInterval: defaultMinRefreshInterval,
		flights:            make(map[flightKey]*refreshFlight),
	}
}

// SetHTTPClient overrides the outbound HTTP client (primarily for unit/integration tests).
func (m *Manager) SetHTTPClient(cli *http.Client) {
	if cli == nil {
		return
	}
	cp := *cli
	if cp.CheckRedirect == nil {
		cp.CheckRedirect = safeCFPoolCheckRedirect
	}
	m.mu.Lock()
	m.client = &cp
	m.mu.Unlock()
}

// SetNowFunc overrides the manager clock (primarily for tests).
func (m *Manager) SetNowFunc(fn func() time.Time) {
	if fn != nil {
		m.mu.Lock()
		m.nowFunc = fn
		m.mu.Unlock()
	}
}

// SetMinRefreshInterval overrides the manual refresh cooldown (primarily for tests).
func (m *Manager) SetMinRefreshInterval(d time.Duration) {
	m.mu.Lock()
	m.minRefreshInterval = d
	m.mu.Unlock()
}

// SetOnChanged registers a callback invoked after catalog or CF pool updates (e.g. async probe).
func (m *Manager) SetOnChanged(fn func()) {
	m.mu.Lock()
	m.onChanged = fn
	m.mu.Unlock()
}

func (m *Manager) now() time.Time {
	m.mu.RLock()
	fn := m.nowFunc
	m.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return time.Now().UTC()
}

func (m *Manager) getHTTPClient() *http.Client {
	m.mu.RLock()
	cli := m.client
	m.mu.RUnlock()
	if cli != nil {
		return cli
	}
	return m.httpClient
}

func (m *Manager) notifyChanged() {
	m.mu.RLock()
	fn := m.onChanged
	m.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (m *Manager) setMemoryProjectionError(msg string) {
	m.mu.Lock()
	m.lastProjectionErr = strings.TrimSpace(msg)
	m.mu.Unlock()
}

func (m *Manager) getMemoryProjectionError() string {
	m.mu.RLock()
	msg := m.lastProjectionErr
	m.mu.RUnlock()
	return msg
}

func (m *Manager) recordProjectionError(ctx context.Context, err error) {
	if err == nil {
		return
	}
	msg := strings.TrimSpace(err.Error())
	m.setMemoryProjectionError(msg)
	if m.store != nil {
		_ = m.store.RecordPlanProjectionError(ctx, m.now(), msg)
	}
}

func (m *Manager) advanceLastAppliedSeq(seq int64) {
	for {
		cur := m.lastAppliedSeq.Load()
		if seq <= cur {
			return
		}
		if m.lastAppliedSeq.CompareAndSwap(cur, seq) {
			return
		}
	}
}

// ProjectionStatus reports whether plan binding projections are caught up with the latest catalog & pool versions.
func (m *Manager) ProjectionStatus(ctx context.Context) (ProjectionStatus, error) {
	if m.store == nil {
		return ProjectionStatus{}, nil
	}
	cat, err := m.store.GetNodeCatalog(ctx)
	if err != nil {
		return ProjectionStatus{}, err
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return ProjectionStatus{}, err
	}
	state, err := m.store.GetPlanProjectionState(ctx)
	if err != nil {
		return ProjectionStatus{}, err
	}
	plans, err := m.store.ListPlans(ctx)
	if err != nil {
		return ProjectionStatus{}, err
	}

	hasCatalogPlans := false
	for _, p := range plans {
		if len(p.NodeIDs) > 0 {
			hasCatalogPlans = true
			break
		}
	}

	lastErr := strings.TrimSpace(state.LastError)
	if lastErr == "" {
		lastErr = m.getMemoryProjectionError()
	}
	versionLag := state.AppliedCatalogVersion < cat.Version || state.AppliedPoolVersion < pool.Version
	pending := lastErr != "" || (hasCatalogPlans && versionLag)

	return ProjectionStatus{
		Pending:               pending,
		TargetCatalogVersion:  cat.Version,
		AppliedCatalogVersion: state.AppliedCatalogVersion,
		TargetPoolVersion:     pool.Version,
		AppliedPoolVersion:    state.AppliedPoolVersion,
		LastError:             lastErr,
	}, nil
}

// HasPendingPlanProjection reports whether a previous plan binding projection needs recovery.
func (m *Manager) HasPendingPlanProjection(ctx context.Context) bool {
	st, err := m.ProjectionStatus(ctx)
	return err == nil && st.Pending
}

func (m *Manager) attachProjectionStatus(ctx context.Context, pv PoolView) PoolView {
	if st, err := m.ProjectionStatus(ctx); err == nil && st.Pending {
		pv.ProjectionPending = true
		pv.ProjectionError = st.LastError
	}
	return pv
}

func (m *Manager) currentPoolView(ctx context.Context, inbounds []xui.Inbound, inboundsKnown bool) PoolView {
	pool, _ := m.store.GetCFPool(ctx)
	catalog, _ := m.store.GetNodeCatalog(ctx)
	plans, _ := m.store.ListCatalogReferencePlans(ctx)
	return m.attachProjectionStatus(ctx, BuildPoolView(pool, catalog, plans, inbounds, inboundsKnown))
}

// Run runs the optional background CF pool auto-refresh and projection recovery loop (auto-refresh off by default).
func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(defaultAutoPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.RunScheduledTick(ctx)
		}
	}
}

// RunScheduledTick runs one background maintenance tick: recovers pending plan binding projections
// and executes scheduled CF pool auto-refresh if due.
func (m *Manager) RunScheduledTick(ctx context.Context) {
	if m.HasPendingPlanProjection(ctx) {
		if err := m.RefreshReferencingPlans(ctx, nil); err != nil && ctx.Err() == nil {
			m.logger.Warn("background plan projection recovery failed", "error", err)
		}
	}
	if _, err := m.RefreshIfDue(ctx); err != nil && ctx.Err() == nil {
		m.logger.Warn("periodic cf pool refresh failed", "error", err)
	}
}

// RefreshIfDue checks whether scheduled CF pool auto-refresh is enabled and due at m.now(),
// enforcing failure retry backoff without real wall-clock waiting. Returns (true, err) when a refresh ran.
func (m *Manager) RefreshIfDue(ctx context.Context) (bool, error) {
	if m.store == nil {
		return false, nil
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return false, err
	}
	if !pool.AutoRefresh || strings.TrimSpace(pool.SourceURL) == "" {
		return false, nil
	}
	interval := time.Duration(pool.IntervalHours) * time.Hour
	if interval < time.Hour {
		interval = time.Duration(model.DefaultCFPoolIntervalHours) * time.Hour
	}
	now := m.now()
	if pool.LastSuccessAt != nil && now.Sub(*pool.LastSuccessAt) < interval {
		return false, nil
	}

	m.flightMu.Lock()
	if m.lastAutoRefreshSourceVersion == pool.SourceVersion &&
		!m.lastAutoRefreshTryAt.IsZero() &&
		now.Sub(m.lastAutoRefreshTryAt) < defaultAutoErrorBackoff {
		m.flightMu.Unlock()
		return false, nil
	}
	m.lastAutoRefreshTryAt = now
	m.lastAutoRefreshSourceVersion = pool.SourceVersion
	m.flightMu.Unlock()

	_, err = m.refreshSource(ctx, pool, false, nil)
	if err == nil {
		m.flightMu.Lock()
		if m.lastAutoRefreshSourceVersion == pool.SourceVersion {
			m.lastAutoRefreshTryAt = time.Time{}
		}
		m.flightMu.Unlock()
	}
	return true, err
}

// EnsureBootstrappedWithLoader coordinates one-time atomic legacy bootstrap across concurrent
// first-load callers (such as parallel GET /api/admin/plans and GET /api/admin/node-catalog).
// Only one leader fetches 3x-ui inbounds and commits the bootstrap transaction while parallel
// callers wait and then observe the exact post-migration database state.
func (m *Manager) EnsureBootstrappedWithLoader(
	ctx context.Context,
	load func(context.Context) ([]xui.Inbound, bool, model.SiteSettings, error),
) (loaded bool, inbounds []xui.Inbound, inboundsKnown bool, settings model.SiteSettings, report MigrationReport, err error) {
	if m.store == nil || load == nil {
		return false, nil, false, model.SiteSettings{}, MigrationReport{}, nil
	}

	for {
		done, err := m.store.IsNodeCatalogBootstrapped(ctx)
		if err != nil || done {
			return false, nil, false, model.SiteSettings{}, MigrationReport{}, err
		}
		hasLegacy, err := m.store.HasLegacyUnmigratedPlans(ctx)
		if err != nil || !hasLegacy {
			return false, nil, false, model.SiteSettings{}, MigrationReport{}, err
		}

		m.bootstrapMu.Lock()
		if existing := m.bootstrapFlight; existing != nil {
			m.bootstrapMu.Unlock()
			select {
			case <-existing.done:
				if existing.err != nil && errors.Is(existing.err, context.Canceled) && ctx.Err() == nil {
					continue
				}
				return true, existing.inbounds, existing.inboundsKnown, existing.settings, existing.report, existing.err
			case <-ctx.Done():
				return false, nil, false, model.SiteSettings{}, MigrationReport{}, ctx.Err()
			}
		}

		done, err = m.store.IsNodeCatalogBootstrapped(ctx)
		if err != nil || done {
			m.bootstrapMu.Unlock()
			return false, nil, false, model.SiteSettings{}, MigrationReport{}, err
		}
		flight := &bootstrapFlight{done: make(chan struct{})}
		m.bootstrapFlight = flight
		m.bootstrapMu.Unlock()

		var inbs []xui.Inbound
		var known bool
		var cfg model.SiteSettings
		var rep MigrationReport
		var runErr error

		func() {
			defer func() {
				flight.inbounds = inbs
				flight.inboundsKnown = known
				flight.settings = cfg
				flight.report = rep
				flight.err = runErr
				m.bootstrapMu.Lock()
				if m.bootstrapFlight == flight {
					m.bootstrapFlight = nil
				}
				m.bootstrapMu.Unlock()
				close(flight.done)
			}()
			inbs, known, cfg, runErr = load(ctx)
			if runErr != nil {
				return
			}
			if known && len(inbs) > 0 {
				rep, runErr = BootstrapFromLegacy(ctx, m.store, inbs, cfg)
			}
		}()

		return true, inbs, known, cfg, rep, runErr
	}
}

// EnsureBootstrapped runs lossless legacy extraction at most once when catalog & pool are still empty.
func (m *Manager) EnsureBootstrapped(ctx context.Context, inbounds []xui.Inbound, settings model.SiteSettings) (MigrationReport, error) {
	if m.store == nil || len(inbounds) == 0 {
		return MigrationReport{}, nil
	}
	_, _, _, _, rep, err := m.EnsureBootstrappedWithLoader(ctx, func(context.Context) ([]xui.Inbound, bool, model.SiteSettings, error) {
		return inbounds, true, settings, nil
	})
	return rep, err
}

// BuildCurrentSnapshot builds a read-only NodeCatalogSnapshot from current persisted state without
// triggering bootstrap or side-effecting saves.
func (m *Manager) BuildCurrentSnapshot(ctx context.Context, inbounds []xui.Inbound, inboundsKnown bool) (CatalogSnapshot, error) {
	catalog, err := m.store.GetNodeCatalog(ctx)
	if err != nil {
		return CatalogSnapshot{}, err
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return CatalogSnapshot{}, err
	}
	plans, err := m.store.ListCatalogReferencePlans(ctx)
	if err != nil {
		return CatalogSnapshot{}, err
	}
	snap := BuildSnapshot(inbounds, inboundsKnown, catalog, pool, plans)
	snap.Pool = m.attachProjectionStatus(ctx, snap.Pool)
	return snap, nil
}

// GetSnapshot returns the current NodeCatalogSnapshot, running one-time lossless legacy bootstrap first if needed.
func (m *Manager) GetSnapshot(ctx context.Context, inbounds []xui.Inbound, inboundsKnown bool, settings model.SiteSettings) (CatalogSnapshot, error) {
	if inboundsKnown && len(inbounds) > 0 {
		if _, err := m.EnsureBootstrapped(ctx, inbounds, settings); err != nil {
			return CatalogSnapshot{}, err
		}
	}
	return m.BuildCurrentSnapshot(ctx, inbounds, inboundsKnown)
}

// UpsertNode atomically validates and persists one inbound's reusable public node configuration,
// then refreshes materialized bindings on referencing plans (never resetting user identities or
// losing concurrent edits to other inbounds).
func (m *Manager) UpsertNode(ctx context.Context, inboundID int, req UpsertNodeRequest, inbounds []xui.Inbound) (NodeView, PoolView, error) {
	if inboundID <= 0 {
		return NodeView{}, PoolView{}, errors.New("无效的入站 ID")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if !model.IsValidNodeMode(mode) {
		return NodeView{}, PoolView{}, errors.New("节点模式仅支持 direct、cf_domain、cf_pool 或 unconfigured")
	}

	inMap := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = in
	}

	if mode != model.NodeModeUnconfigured {
		if _, exists := inMap[inboundID]; !exists {
			return NodeView{}, PoolView{}, fmt.Errorf("%w: 3x-ui 中不存在入站 #%d", store.ErrNotFound, inboundID)
		}
	}

	var savedEntry model.NodeCatalogEntry
	var prevCatalogVer int64
	now := m.now()

	catalog, pool, plans, err := m.store.MutateNodeCatalog(ctx, now, true, func(cat *model.NodeCatalog, pool model.CFPool, currentPlans []model.Plan) (bool, error) {
		prevCatalogVer = cat.Version
		if mode == model.NodeModeUnconfigured {
			var refNames []string
			for _, p := range currentPlans {
				for _, nid := range p.NodeIDs {
					if nid == inboundID {
						refNames = append(refNames, p.Name)
						break
					}
				}
			}
			if len(refNames) > 0 {
				return false, fmt.Errorf("%w: 入站 #%d 正被套餐 %s 引用，请先从套餐取消选择后再取消配置", ErrPoolReferenced, inboundID, strings.Join(refNames, "、"))
			}
			delete(cat.Entries, inboundID)
			return true, nil
		}

		in := inMap[inboundID]
		var ov model.NodeCatalogOverrides
		if req.Overrides != nil {
			ov = *req.Overrides
		}
		cand := model.NodeCatalogEntry{
			InboundID: inboundID,
			Name:      req.Name,
			Mode:      mode,
			Host:      req.Host,
			Port:      req.Port,
			Overrides: ov,
			UpdatedAt: now,
		}
		// Preserve legacy per-address remarks if staying in cf_pool with the same node name.
		if prev, ok := cat.Entries[inboundID]; ok && prev.Mode == model.NodeModeCFPool && mode == model.NodeModeCFPool {
			trimmedName := strings.TrimSpace(req.Name)
			if trimmedName == "" || trimmedName == prev.Name {
				cand.AddressRemarks = copyStringMap(prev.AddressRemarks)
			}
		}

		inherit := mode != model.NodeModeDirect && strings.TrimSpace(req.Host) == "" && req.InheritCFDomain == nil
		if inherit {
			prev := cat.Entries[inboundID]
			if (prev.Mode == model.NodeModeCFDomain || prev.Mode == model.NodeModeCFPool) && prev.Host != "" {
				return false, errors.New("此入站已有专属域名，请填写域名或明确选择继承")
			}
		}
		if req.InheritCFDomain != nil {
			inherit = *req.InheritCFDomain
		}
		if inherit {
			if mode == model.NodeModeDirect || strings.TrimSpace(req.Host) != "" {
				return false, errors.New("仅 CF 模式可继承，继承时请清空单入站域名")
			}
			cand.Host = pool.DefaultCFDomain
		}
		if mode != model.NodeModeDirect {
			prev := cat.Entries[inboundID]
			sameDomain := prev.Mode == mode && strings.EqualFold(prev.Host, strings.TrimSpace(req.Host))
			// Editing an existing v1 mapping must preserve its original transport
			// Host and authority until the administrator changes the domain mode.
			preserveV1 := sameDomain && !inherit && prev.InheritCFDomain == nil
			if !preserveV1 && (inherit || req.InheritCFDomain != nil || (sameDomain && prev.InheritCFDomain != nil)) {
				cand.InheritCFDomain = &inherit
			}
		}
		normalized, vErr := ValidateAndNormalizeEntry(in, cand)
		if vErr != nil {
			return false, vErr
		}
		if inherit {
			normalized.Host = ""
		}
		cat.Entries[inboundID] = normalized
		savedEntry = normalized
		return true, nil
	})
	if err != nil {
		return NodeView{}, PoolView{}, err
	}

	if mode == model.NodeModeUnconfigured {
		if err := m.refreshPlansScoped(ctx, inbounds, refreshScopeInbound, inboundID, prevCatalogVer, catalog.Version); err != nil {
			m.logger.Warn("refresh plans after node unconfigure failed", "inbound_id", inboundID, "error", err)
		}
		var inPtr *xui.Inbound
		if in, ok := inMap[inboundID]; ok {
			cp := in
			inPtr = &cp
		}
		plans, _ = m.store.ListCatalogReferencePlans(ctx)
		m.notifyChanged()
		return EvaluateNode(inPtr, nil, pool, 0), m.attachProjectionStatus(ctx, BuildPoolView(pool, catalog, plans, inbounds, true)), nil
	}

	if err := m.refreshPlansScoped(ctx, inbounds, refreshScopeInbound, inboundID, prevCatalogVer, catalog.Version); err != nil {
		m.logger.Warn("refresh plans after node catalog update failed", "inbound_id", inboundID, "error", err)
	}

	freshCatalog, cErr := m.store.GetNodeCatalog(ctx)
	if cErr == nil {
		catalog = freshCatalog
	}
	freshPool, pErr := m.store.GetCFPool(ctx)
	if pErr == nil {
		pool = freshPool
	}
	plans, _ = m.store.ListCatalogReferencePlans(ctx)
	refCount := 0
	for _, p := range plans {
		for _, nid := range p.NodeIDs {
			if nid == inboundID {
				refCount++
				break
			}
		}
	}

	in := inMap[inboundID]
	m.notifyChanged()
	return EvaluateNode(&in, &savedEntry, pool, refCount), m.attachProjectionStatus(ctx, BuildPoolView(pool, catalog, plans, inbounds, true)), nil
}

// UpdateCFPool atomically validates and saves the shared CF address pool, preserving remote/manual
// separation, blocking empty pool updates while referenced, resetting source-bound timestamps on
// source switch, and refreshing referencing plans' bindings without holding locks across network I/O.
func (m *Manager) UpdateCFPool(ctx context.Context, req UpdateCFPoolRequest, inbounds []xui.Inbound, inboundsKnown bool) (PoolView, error) {
	interval := req.IntervalHours
	if interval == 0 {
		interval = model.DefaultCFPoolIntervalHours
	}
	if interval < model.MinCFPoolIntervalHours || interval > model.MaxCFPoolIntervalHours {
		return PoolView{}, fmt.Errorf("定时刷新间隔必须在 %d 到 %d 小时之间", model.MinCFPoolIntervalHours, model.MaxCFPoolIntervalHours)
	}

	sourceURL := strings.TrimSpace(req.SourceURL)
	if sourceURL != "" {
		if err := ValidateCFPoolSourceURL(sourceURL); err != nil {
			return PoolView{}, err
		}
	}
	if req.AutoRefresh && sourceURL == "" {
		return PoolView{}, errors.New("开启定时自动刷新前请先配置可信 HTTPS 来源地址")
	}

	var manualClean []string
	var submittedClean []string
	var err error
	if req.ManualAddresses != nil {
		manualClean, err = NormalizeManualCFAddresses(*req.ManualAddresses)
		if err != nil {
			return PoolView{}, err
		}
	} else {
		submittedRaw := append([]string(nil), req.Addresses...)
		if strings.TrimSpace(req.AddressesText) != "" {
			for _, line := range strings.Split(req.AddressesText, "\n") {
				submittedRaw = append(submittedRaw, line)
			}
		}
		submittedClean, err = NormalizeManualCFAddresses(submittedRaw)
		if err != nil {
			return PoolView{}, err
		}
	}

	sourceChanged := false
	var prevPoolVer int64
	savedPool, catalog, _, effectiveChanged, err := m.store.MutateCFPool(ctx, m.now(), true, func(existing *model.CFPool, currentCatalog model.NodeCatalog, currentPlans []model.Plan) (bool, error) {
		prevPoolVer = existing.Version
		next := *existing
		prevSourceURL := strings.TrimSpace(existing.SourceURL)
		sourceChanged = sourceURL != prevSourceURL

		next.SourceURL = sourceURL
		next.AutoRefresh = req.AutoRefresh
		next.IntervalHours = interval
		if sourceChanged {
			next.SourceVersion = existing.SourceVersion + 1
			next.LastError = ""
			next.LastSuccessAt = nil
		} else if sourceURL == "" {
			next.LastError = ""
			next.LastSuccessAt = nil
		}

		if req.ManualAddresses != nil {
			next.ManualAddresses = append([]string(nil), manualClean...)
			if sourceURL == "" {
				next.RemoteAddresses = []string{}
			}
		} else {
			if sourceURL == "" {
				next.ManualAddresses = append([]string(nil), submittedClean...)
				next.RemoteAddresses = []string{}
			} else if len(existing.RemoteAddresses) == 0 {
				next.ManualAddresses = append([]string(nil), submittedClean...)
				next.RemoteAddresses = []string{}
			} else {
				// Preserve manual vs remote attribution when a contract-only UI submits the merged addresses list:
				// entries that came solely from existing.RemoteAddresses stay in RemoteAddresses so future
				// refreshes can rotate them out cleanly without losing manual items.
				prevManual := make(map[string]struct{}, len(existing.ManualAddresses))
				for _, a := range existing.ManualAddresses {
					prevManual[strings.ToLower(a)] = struct{}{}
				}
				prevRemote := make(map[string]struct{}, len(existing.RemoteAddresses))
				for _, a := range existing.RemoteAddresses {
					prevRemote[strings.ToLower(a)] = struct{}{}
				}

				var nextManual, nextRemote []string
				for _, a := range submittedClean {
					key := strings.ToLower(a)
					_, wasManual := prevManual[key]
					_, wasRemote := prevRemote[key]
					if wasRemote && !wasManual {
						nextRemote = append(nextRemote, a)
					} else {
						nextManual = append(nextManual, a)
					}
				}
				if nextManual == nil {
					nextManual = []string{}
				}
				if nextRemote == nil {
					nextRemote = []string{}
				}
				next.ManualAddresses = nextManual
				next.RemoteAddresses = nextRemote
			}
		}

		if err := validatePoolAvailability(next, currentCatalog, currentPlans, inbounds, inboundsKnown); err != nil {
			return false, err
		}

		*existing = next
		return true, nil
	})
	if err != nil {
		return PoolView{}, err
	}

	if sourceChanged {
		m.flightMu.Lock()
		m.lastManualRefreshAt = time.Time{}
		m.lastAutoRefreshTryAt = time.Time{}
		m.flightMu.Unlock()
	}

	if effectiveChanged || m.HasPendingPlanProjection(ctx) {
		var refreshInbounds []xui.Inbound
		if inboundsKnown {
			refreshInbounds = inbounds
		}
		if err := m.refreshPlansScoped(ctx, refreshInbounds, refreshScopeCFPool, 0, prevPoolVer, savedPool.Version); err != nil {
			m.logger.Warn("refresh plans after cf pool update failed", "error", err)
		}
	}

	freshPlans, _ := m.store.ListCatalogReferencePlans(ctx)
	m.notifyChanged()
	return m.attachProjectionStatus(ctx, BuildPoolView(savedPool, catalog, freshPlans, inbounds, inboundsKnown)), nil
}

func (m *Manager) recordCFPoolFetchErrorIfCurrent(ctx context.Context, fetchURL string, fetchSourceVersion int64, errMsg string) {
	if m.store == nil {
		return
	}
	_, _, _, _, _ = m.store.MutateCFPool(ctx, m.now(), false, func(latest *model.CFPool, _ model.NodeCatalog, _ []model.Plan) (bool, error) {
		if strings.TrimSpace(latest.SourceURL) != fetchURL || latest.SourceVersion != fetchSourceVersion {
			return false, nil
		}
		latest.LastError = errMsg
		return true, nil
	})
}

// RefreshCFPool fetches preferred CF addresses from pool.SourceURL using the safe HTTPS client.
// Singleflight is scoped by (source_url, source_version) so switching sources never coalesces onto
// or reuses an older source's in-flight request or timestamp. Manual addresses and concurrent admin
// pool updates are always preserved via atomic post-fetch merge.
func (m *Manager) RefreshCFPool(ctx context.Context, manual bool, inbounds []xui.Inbound) (PoolView, error) {
	if m.store == nil {
		return PoolView{}, errors.New("store not configured")
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return PoolView{}, err
	}
	return m.refreshSource(ctx, pool, manual, inbounds)
}

func (m *Manager) refreshSource(ctx context.Context, pool model.CFPool, manual bool, inbounds []xui.Inbound) (PoolView, error) {
	inboundsKnown := inbounds != nil
	rawURL := strings.TrimSpace(pool.SourceURL)
	sourceVer := pool.SourceVersion

	if rawURL == "" {
		return m.currentPoolView(ctx, inbounds, inboundsKnown), fmt.Errorf("%w: 尚未配置 CF 地址池远端来源地址", ErrInvalidSourceURL)
	}
	if err := ValidateCFPoolSourceURL(rawURL); err != nil {
		m.recordCFPoolFetchErrorIfCurrent(ctx, rawURL, sourceVer, err.Error())
		return m.currentPoolView(ctx, inbounds, inboundsKnown), err
	}

	key := flightKey{
		sourceURL:     rawURL,
		sourceVersion: sourceVer,
	}

	// Source-scoped singleflight + manual cooldown rate limiting.
	m.flightMu.Lock()
	if m.flights == nil {
		m.flights = make(map[flightKey]*refreshFlight)
	}
	if existing, ok := m.flights[key]; ok {
		m.flightMu.Unlock()
		select {
		case <-existing.done:
			return m.currentPoolView(ctx, inbounds, inboundsKnown), existing.err
		case <-ctx.Done():
			return m.currentPoolView(ctx, inbounds, inboundsKnown), ctx.Err()
		}
	}
	if manual {
		m.mu.RLock()
		minGap := m.minRefreshInterval
		m.mu.RUnlock()
		now := m.now()
		if minGap > 0 &&
			m.lastManualRefreshSourceVersion == sourceVer &&
			!m.lastManualRefreshAt.IsZero() {
			if elapsed := now.Sub(m.lastManualRefreshAt); elapsed < minGap {
				waitSec := int((minGap - elapsed + time.Second - 1) / time.Second)
				if waitSec < 1 {
					waitSec = 1
				}
				m.flightMu.Unlock()
				return m.currentPoolView(ctx, inbounds, inboundsKnown), fmt.Errorf("%w（请 %d 秒后再试）", ErrRateLimited, waitSec)
			}
		}
		m.lastManualRefreshAt = now
		m.lastManualRefreshSourceVersion = sourceVer
	}
	flight := &refreshFlight{done: make(chan struct{})}
	m.flights[key] = flight
	m.flightMu.Unlock()

	var refreshErr error
	func() {
		defer func() {
			flight.err = refreshErr
			m.flightMu.Lock()
			if m.flights[key] == flight {
				delete(m.flights, key)
			}
			m.flightMu.Unlock()
			close(flight.done)
		}()
		refreshErr = m.doRefreshCFPool(ctx, rawURL, sourceVer, manual, inbounds)
	}()

	return m.currentPoolView(ctx, inbounds, inboundsKnown), refreshErr
}

type sanitizedFetchError struct {
	msg      string
	sentinel error
}

func (e sanitizedFetchError) Error() string { return e.msg }
func (e sanitizedFetchError) Unwrap() error { return e.sentinel }

func wrapSanitizedFetchError(err error) error {
	switch {
	case errors.Is(err, rulesets.ErrSSRFBlocked):
		return sanitizedFetchError{msg: rulesets.ErrSSRFBlocked.Error(), sentinel: rulesets.ErrSSRFBlocked}
	case errors.Is(err, ErrCloudflareRangeBlocked):
		return sanitizedFetchError{msg: ErrCloudflareRangeBlocked.Error(), sentinel: ErrCloudflareRangeBlocked}
	case errors.Is(err, ErrSourceHTTPSRequired):
		return sanitizedFetchError{msg: ErrSourceHTTPSRequired.Error(), sentinel: ErrSourceHTTPSRequired}
	case errors.Is(err, ErrSourceCredsForbidden):
		return sanitizedFetchError{msg: ErrSourceCredsForbidden.Error(), sentinel: ErrSourceCredsForbidden}
	case errors.Is(err, ErrTooManyRedirects):
		return sanitizedFetchError{msg: ErrTooManyRedirects.Error(), sentinel: ErrTooManyRedirects}
	case errors.Is(err, ErrResponseTooLarge):
		return sanitizedFetchError{msg: ErrResponseTooLarge.Error(), sentinel: ErrResponseTooLarge}
	case errors.Is(err, ErrEmptySourceResult):
		return sanitizedFetchError{msg: ErrEmptySourceResult.Error(), sentinel: ErrEmptySourceResult}
	case errors.Is(err, ErrInvalidSourceContent):
		return sanitizedFetchError{msg: err.Error(), sentinel: ErrInvalidSourceContent}
	case errors.Is(err, context.DeadlineExceeded):
		return sanitizedFetchError{msg: "拉取远端来源超时，已保留上次可用版本", sentinel: context.DeadlineExceeded}
	case errors.Is(err, context.Canceled):
		return sanitizedFetchError{msg: "拉取远端来源已取消，已保留上次可用版本", sentinel: context.Canceled}
	default:
		// Never expose raw URL query parameters, credentials, or upstream body details.
		return sanitizedFetchError{msg: "拉取远端来源失败（网络连接或 TLS 错误），已保留上次可用版本"}
	}
}

func (m *Manager) doRefreshCFPool(ctx context.Context, fetchURL string, fetchSourceVersion int64, manual bool, inbounds []xui.Inbound) error {
	raw, err := m.fetchCFSource(ctx, fetchURL)
	var parsedAddrs []string
	if err == nil {
		parsedAddrs, err = ParseRemoteCFAddresses(raw)
	}
	if err != nil {
		m.recordCFPoolFetchErrorIfCurrent(ctx, fetchURL, fetchSourceVersion, err.Error())
		return err
	}

	// Atomically merge only refresh-owned fields into the latest persisted pool, verifying the
	// source URL and SourceVersion still match so admin edits never regress and stale sources
	// never pollute a switched source.
	var stale bool
	var capErr error
	var prevPoolVer int64
	now := m.now()

	savedPool, _, _, effectiveChanged, dbErr := m.store.MutateCFPool(ctx, now, true, func(latest *model.CFPool, cat model.NodeCatalog, plans []model.Plan) (bool, error) {
		prevPoolVer = latest.Version
		if strings.TrimSpace(latest.SourceURL) != fetchURL || latest.SourceVersion != fetchSourceVersion {
			stale = true
			return false, nil
		}
		if !manual && !latest.AutoRefresh {
			return false, nil
		}
		candidate := *latest
		candidate.RemoteAddresses = parsedAddrs
		if err := validatePoolAvailability(candidate, cat, plans, nil, false); err != nil {
			latest.LastError = err.Error()
			capErr = err
			return true, nil
		}

		latest.RemoteAddresses = append([]string(nil), parsedAddrs...)
		ts := now
		latest.LastSuccessAt = &ts
		latest.LastError = ""
		return true, nil
	})
	if dbErr != nil {
		return dbErr
	}
	if stale {
		return ErrCFPoolSourceChanged
	}
	if capErr != nil {
		return capErr
	}

	if effectiveChanged || m.HasPendingPlanProjection(ctx) {
		if err := m.refreshPlansScoped(ctx, inbounds, refreshScopeCFPool, 0, prevPoolVer, savedPool.Version); err != nil {
			m.logger.Warn("refresh plans after cf pool fetch failed", "error", err)
		}
	}
	m.notifyChanged()
	return nil
}

func (m *Manager) fetchCFSource(ctx context.Context, fetchURL string) ([]byte, error) {
	if err := ValidateCFPoolSourceURL(fetchURL); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fetchURL, nil)
	if err != nil {
		msg := "构造远端请求失败，已保留上次可用版本"
		return nil, errors.New(msg)
	}
	req.Header.Set("User-Agent", "3x-ui-portal-cf-pool-sync/1.0")
	req.Header.Set("Accept", "text/plain, text/csv;q=0.5, */*;q=0.1")

	// Remote network I/O runs completely without holding DB transactions or Manager mutexes.
	resp, err := m.getHTTPClient().Do(req)
	if err != nil {
		safeErr := wrapSanitizedFetchError(err)
		return nil, safeErr
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("远端来源返回 HTTP %d，已保留上次可用版本", resp.StatusCode)
		return nil, errors.New(msg)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, MaxCFPoolFetchBytes+1))
	if err != nil {
		msg := "读取远端响应失败，已保留上次可用版本"
		return nil, errors.New(msg)
	}
	if len(rawBytes) > MaxCFPoolFetchBytes {
		return nil, ErrResponseTooLarge
	}

	return rawBytes, nil
}

func bindingsSliceEqual(a, b []model.PlanInboundBinding) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func planMatchesScope(p model.Plan, cat model.NodeCatalog, scope refreshScope, scopeInboundID int) bool {
	switch scope {
	case refreshScopeInbound:
		for _, nid := range p.NodeIDs {
			if nid == scopeInboundID {
				return true
			}
		}
		return false
	case refreshScopeCFPool:
		for _, nid := range p.NodeIDs {
			if entry, ok := cat.Entries[nid]; ok && entry.Mode == model.NodeModeCFPool {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func scopeCoversProjectionGap(
	scope refreshScope,
	prevVer, newVer int64,
	cat model.NodeCatalog,
	pool model.CFPool,
	state model.PlanProjectionState,
	lastErr string,
) bool {
	if lastErr != "" {
		return false
	}
	switch scope {
	case refreshScopeInbound:
		// Inbound-scoped filtering is safe ONLY when the entire unapplied delta is strictly this
		// single catalog mutation (prevVer -> newVer) with no prior/newer catalog edits and no pool lag.
		return newVer > 0 &&
			state.AppliedCatalogVersion >= prevVer &&
			cat.Version <= newVer &&
			state.AppliedPoolVersion >= pool.Version
	case refreshScopeCFPool:
		// Pool-scoped filtering is safe ONLY when no catalog lag and no prior/newer pool edits exist.
		return state.AppliedCatalogVersion >= cat.Version &&
			state.AppliedPoolVersion >= prevVer &&
			pool.Version <= newVer
	default:
		return false
	}
}

func isStaleScopedRefresh(scope refreshScope, newVer int64, state model.PlanProjectionState) bool {
	switch scope {
	case refreshScopeInbound:
		return newVer > 0 && newVer < state.AppliedCatalogVersion
	case refreshScopeCFPool:
		return newVer < state.AppliedPoolVersion
	default:
		return false
	}
}

// RefreshReferencingPlans re-materializes inbound_bindings_json for catalog-backed plans
// without ever modifying plans.node_ids_json, user credentials, UUIDs, sub_tokens, or 3x-ui clients.
// It fetches 3x-ui inbounds outside any DB lock, then atomically reads the latest catalog, pool,
// and plans inside a single SQLite transaction, skipping unrelated/unchanged plans and surfacing
// any projection write failure explicitly for recovery.
func (m *Manager) RefreshReferencingPlans(ctx context.Context, inbounds []xui.Inbound) error {
	return m.refreshPlansScoped(ctx, inbounds, refreshScopeAll, 0, 0, 0)
}

var errIncompleteInboundSnapshot = errors.New("预拉取的 3x-ui 入站快照不完整或已过期，套餐绑定投影待恢复")

func planHasInboundBinding(bindings []model.PlanInboundBinding, inboundID int) bool {
	for _, b := range bindings {
		if b.InboundID == inboundID {
			return true
		}
	}
	return false
}

func (m *Manager) fetchLiveInboundsWithCatalogVer(ctx context.Context) ([]xui.Inbound, int64, bool, error) {
	settings, err := m.store.GetSiteSettings(ctx)
	if err != nil {
		return nil, 0, false, err
	}
	if strings.TrimSpace(settings.XUI.BaseURL) == "" {
		return nil, 0, false, nil
	}
	preCat, err := m.store.GetNodeCatalog(ctx)
	if err != nil {
		return nil, 0, true, err
	}
	cli, err := xui.NewClient(settings.XUI)
	if err != nil {
		return nil, 0, true, err
	}
	fetched, err := cli.ListInbounds(ctx)
	if err != nil {
		return nil, 0, true, err
	}
	return fetched, preCat.Version, true, nil
}

func (m *Manager) refreshPlansScoped(ctx context.Context, inbounds []xui.Inbound, scope refreshScope, scopeInboundID int, prevVer, newVer int64) error {
	if m.store == nil {
		return nil
	}
	seq := m.refreshSeq.Add(1)
	fromPreFetch := inbounds != nil
	var fetchStartCatVer int64
	liveFetches := 0

	// Fast pre-check before any 3x-ui network call: atomically inspect latest catalog, pool,
	// projection state, and plans. Skip fetching 3x-ui only when either already caught up,
	// no catalog-backed plan exists, or this scope provably covers the entire unapplied version gap
	// and no catalog plan references it.
	if inbounds == nil {
		needsFetch := false
		skipped := false
		_, _, err := m.store.ApplyPlanBindingsProjection(ctx, m.now(), func(latestCat model.NodeCatalog, latestPool model.CFPool, latestState model.PlanProjectionState, rows []store.PlanRowSnapshot) ([]store.PlanProjectionUpdate, bool, error) {
			lastErr := strings.TrimSpace(latestState.LastError)
			if lastErr == "" {
				lastErr = m.getMemoryProjectionError()
			}
			alreadyAppliedLatest := latestState.AppliedCatalogVersion >= latestCat.Version &&
				latestState.AppliedPoolVersion >= latestPool.Version &&
				lastErr == ""
			if alreadyAppliedLatest && (seq < m.lastAppliedSeq.Load() || scope != refreshScopeAll) {
				skipped = true
				return nil, false, nil
			}

			fullCheck := !scopeCoversProjectionGap(scope, prevVer, newVer, latestCat, latestPool, latestState, lastErr)
			for _, row := range rows {
				if len(row.Plan.NodeIDs) == 0 {
					continue
				}
				if fullCheck || planMatchesScope(row.Plan, latestCat, scope, scopeInboundID) {
					needsFetch = true
					return nil, false, nil
				}
			}
			return nil, true, nil
		})
		if err != nil {
			m.recordProjectionError(ctx, err)
			return err
		}
		if skipped {
			return nil
		}
		if !needsFetch {
			m.setMemoryProjectionError("")
			m.advanceLastAppliedSeq(seq)
			return nil
		}

		// Slow upstream 3x-ui call executes strictly outside any DB transaction or lock.
		fetched, catVerBeforeFetch, configured, err := m.fetchLiveInboundsWithCatalogVer(ctx)
		if err != nil {
			m.recordProjectionError(ctx, err)
			return err
		}
		if !configured {
			cfgErr := errors.New("3x-ui 未配置，无法刷新套餐绑定投影")
			m.recordProjectionError(ctx, cfgErr)
			return cfgErr
		}
		inbounds = fetched
		fetchStartCatVer = catVerBeforeFetch
		fromPreFetch = false
		liveFetches = 1
	}

	// Atomically inspect latest catalog, CF pool, and plans inside one SQLite TX and apply ONLY
	// changed inbound_bindings_json projections via CAS (never modifying plans.node_ids_json).
	// If a pre-fetched inbound snapshot predated a new inbound or catalog change, refuse to
	// truncate bindings or mark projection complete: re-fetch live inbounds once or mark pending.
	for {
		inMap := make(map[int]xui.Inbound, len(inbounds))
		for _, in := range inbounds {
			inMap[in.ID] = in
		}

		applied := false
		_, _, err := m.store.ApplyPlanBindingsProjection(ctx, m.now(), func(cat model.NodeCatalog, pool model.CFPool, state model.PlanProjectionState, rows []store.PlanRowSnapshot) ([]store.PlanProjectionUpdate, bool, error) {
			lastErr := strings.TrimSpace(state.LastError)
			if lastErr == "" {
				lastErr = m.getMemoryProjectionError()
			}
			alreadyAppliedLatest := state.AppliedCatalogVersion >= cat.Version &&
				state.AppliedPoolVersion >= pool.Version &&
				lastErr == ""
			if alreadyAppliedLatest && (seq < m.lastAppliedSeq.Load() || isStaleScopedRefresh(scope, newVer, state)) {
				// A strictly newer refresh already projected the latest catalog & pool versions;
				// skip to avoid re-applying older pre-fetched inbounds.
				return nil, false, nil
			}

			fullCheck := !scopeCoversProjectionGap(scope, prevVer, newVer, cat, pool, state, lastErr)
			expectedCatVer := fetchStartCatVer
			if fromPreFetch {
				switch scope {
				case refreshScopeInbound:
					expectedCatVer = newVer
				case refreshScopeCFPool:
					expectedCatVer = state.AppliedCatalogVersion
				default:
					expectedCatVer = cat.Version
				}
			}

			var updates []store.PlanProjectionUpdate
			for _, row := range rows {
				p := row.Plan
				if len(p.NodeIDs) == 0 {
					continue
				}
				if !fullCheck && !planMatchesScope(p, cat, scope, scopeInboundID) {
					continue
				}
				for _, nid := range p.NodeIDs {
					if nid <= 0 {
						continue
					}
					in, present := inMap[nid]
					if !present {
						if fromPreFetch || cat.Version > fetchStartCatVer {
							return nil, false, fmt.Errorf("%w（缺少入站 #%d）", errIncompleteInboundSnapshot, nid)
						}
					} else if fromPreFetch && cat.Version > expectedCatVer && !in.Enable && planHasInboundBinding(p.InboundBindings, nid) {
						return nil, false, fmt.Errorf("%w（入站 #%d 启停状态可能已更新）", errIncompleteInboundSnapshot, nid)
					}
				}
				expanded, expErr := ExpandPlanNodes(p.NodeIDs, cat, pool, inbounds, false)
				if expErr != nil {
					return nil, false, fmt.Errorf("展开套餐 #%d（%s）节点绑定失败: %w", p.ID, p.Name, expErr)
				}
				if bindingsSliceEqual(p.InboundBindings, expanded) {
					continue
				}
				updates = append(updates, store.PlanProjectionUpdate{
					PlanID:              p.ID,
					ExpectedNodeIDsJSON: row.RawNodeIDsJSON,
					ExpectedBindJSON:    row.RawInboundBindJSON,
					ExpectedUpdatedAt:   row.RawUpdatedAt,
					NewBindings:         expanded,
				})
			}
			applied = true
			return updates, true, nil
		})
		if err == nil {
			if applied {
				m.setMemoryProjectionError("")
				m.advanceLastAppliedSeq(seq)
			}
			return nil
		}
		if errors.Is(err, errIncompleteInboundSnapshot) && liveFetches < 2 {
			fetched, catVerBeforeFetch, configured, fetchErr := m.fetchLiveInboundsWithCatalogVer(ctx)
			if fetchErr != nil {
				recErr := fmt.Errorf("%v；重新拉取 3x-ui 入站失败: %w", err, fetchErr)
				m.recordProjectionError(ctx, recErr)
				return recErr
			}
			if configured {
				inbounds = fetched
				fetchStartCatVer = catVerBeforeFetch
				fromPreFetch = false
				liveFetches++
				continue
			}
		}
		m.recordProjectionError(ctx, err)
		return err
	}
}
