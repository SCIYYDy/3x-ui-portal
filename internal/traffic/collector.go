package traffic

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

const defaultManualCooldown = 15 * time.Second

type rawPair struct {
	up   int64
	down int64
}

type inboundClientKey struct {
	inboundID int
	email     string
}

// SampleReport summarizes a single collection cycle.
type SampleReport struct {
	SampledAt              time.Time `json:"sampled_at"`
	BaselineOnly           bool      `json:"baseline_only"`
	NICSource              string    `json:"nic_source"`
	NICRxDeltaBytes        int64     `json:"nic_rx_delta_bytes"`
	NICTxDeltaBytes        int64     `json:"nic_tx_delta_bytes"`
	NodeManagedUpDelta     int64     `json:"node_managed_up_delta"`
	NodeManagedDownDelta   int64     `json:"node_managed_down_delta"`
	NodeUnmanagedUpDelta   int64     `json:"node_unmanaged_up_delta"`
	NodeUnmanagedDownDelta int64     `json:"node_unmanaged_down_delta"`
	PortalDownloadDelta    int64     `json:"portal_download_delta"`
	PortalWebDelta         int64     `json:"portal_web_delta"`
	NonNodeOtherDelta      int64     `json:"non_node_other_delta"`
	TopItemsFlushed        int       `json:"top_items_flushed"`
	Warnings               []string  `json:"warnings,omitempty"`
}

// CollectorStatus describes the active traffic monitoring layers and configuration.
type CollectorStatus struct {
	IntervalSeconds int        `json:"interval_seconds"`
	NICSource       string     `json:"nic_source"`
	Layers          []string   `json:"layers"`
	ConntrackActive bool       `json:"conntrack_active"`
	ConntrackStatus string     `json:"conntrack_status"`
	AccessLogActive bool       `json:"access_log_active"`
	AccessLogPath   string     `json:"access_log_path,omitempty"`
	LastSampleAt    *time.Time `json:"last_sample_at"`
	BaselineReady   bool       `json:"baseline_ready"`
}

// ManualSampleResult is returned by ManualSample, including cooldown throttling info.
type ManualSampleResult struct {
	Throttled            bool            `json:"throttled"`
	CooldownRemainingSec int             `json:"cooldown_remaining_seconds,omitempty"`
	Message              string          `json:"message,omitempty"`
	Report               SampleReport    `json:"report"`
	Collector            CollectorStatus `json:"collector"`
}

// Collector orchestrates 3-layer low-overhead host NIC & source-IP traffic monitoring.
type Collector struct {
	store          *store.Store
	cfg            config.Config
	logger         *slog.Logger
	nowFunc        func() time.Time
	procNetDevFn   func() (int64, int64, string, bool)
	manualCooldown time.Duration

	agg       *BucketAggregator
	accessLog *AccessLogTailer
	conntrack *conntrackRunner

	sampleMu         sync.Mutex
	lastManualSample time.Time

	stateMu            sync.RWMutex
	nicBaselineReady   bool
	xuiBaselineReady   bool
	prevNICRx          int64
	prevNICTx          int64
	prevNICSource      string
	prevInboundTotals  map[int]rawPair
	prevClientTotals   map[inboundClientKey]rawPair
	activeInboundPorts map[int]bool
	lastNICSource      string
	accessLogActive    bool
	lastSampleAt       *time.Time
	lastReport         SampleReport
}

func New(st *store.Store, cfg config.Config, logger *slog.Logger) *Collector {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.TrafficSampleInterval < 30*time.Second {
		cfg.TrafficSampleInterval = 300 * time.Second
	}
	agg := NewBucketAggregator(DefaultMaxKeys)
	c := &Collector{
		store:              st,
		cfg:                cfg,
		logger:             logger,
		nowFunc:            func() time.Time { return time.Now().UTC() },
		procNetDevFn:       readProcNetDevFallback,
		manualCooldown:     defaultManualCooldown,
		agg:                agg,
		prevInboundTotals:  make(map[int]rawPair),
		prevClientTotals:   make(map[inboundClientKey]rawPair),
		activeInboundPorts: make(map[int]bool),
		lastNICSource:      NICSourceUnavail,
	}
	if strings.TrimSpace(cfg.AccessLogPath) != "" {
		c.accessLog = NewAccessLogTailer(cfg.AccessLogPath)
	}
	c.conntrack = newConntrackRunner(cfg.ConntrackMode, agg, c.IsActiveInboundPort, logger)
	return c
}

// SetNowFunc overrides the collector clock (primarily for deterministic tests).
func (c *Collector) SetNowFunc(fn func() time.Time) {
	if fn != nil {
		c.stateMu.Lock()
		c.nowFunc = fn
		c.stateMu.Unlock()
	}
}

func (c *Collector) now() time.Time {
	c.stateMu.RLock()
	fn := c.nowFunc
	c.stateMu.RUnlock()
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

// SetManualCooldown overrides the manual sample cooldown duration (primarily for tests).
func (c *Collector) SetManualCooldown(d time.Duration) {
	c.sampleMu.Lock()
	c.manualCooldown = d
	c.sampleMu.Unlock()
}

// Aggregator exposes the in-memory bucket aggregator (primarily for tests).
func (c *Collector) Aggregator() *BucketAggregator {
	return c.agg
}

// IsActiveInboundPort reports whether port belongs to a currently enabled 3x-ui inbound.
func (c *Collector) IsActiveInboundPort(port int) bool {
	if port <= 0 {
		return false
	}
	c.stateMu.RLock()
	ok := c.activeInboundPorts[port]
	c.stateMu.RUnlock()
	return ok
}

// RecordHTTP records a single portal HTTP response into the Layer 2 memory bucket.
func (c *Collector) RecordHTTP(category, sourceIP, actor, target string, rxBytes, txBytes int64) {
	rxBytes = nonNeg64(rxBytes)
	txBytes = nonNeg64(txBytes)
	if txBytes <= 0 && rxBytes <= 0 {
		return
	}
	if category == "" {
		category = CategoryPortalWeb
	}
	if target == "" {
		target = "/"
	}
	ip := strings.TrimSpace(sourceIP)
	act := strings.TrimSpace(actor)
	itemKey := ip + "|" + act + "|" + target
	c.agg.Record(TopItemDelta{
		Category:   category,
		ItemKey:    itemKey,
		SourceIP:   ip,
		Actor:      act,
		Target:     target,
		RxBytes:    rxBytes,
		TxBytes:    txBytes,
		TotalBytes: satAddInt64(rxBytes, txBytes),
		ConnCount:  1,
		SeenAt:     c.now(),
	})
}

func (c *Collector) currentInterval(ctx context.Context) time.Duration {
	if c.store != nil {
		if settings, err := c.store.GetSiteSettings(ctx); err == nil && settings.TrafficSampleIntervalSeconds >= 30 {
			return time.Duration(settings.TrafficSampleIntervalSeconds) * time.Second
		}
	}
	if c.cfg.TrafficSampleInterval >= 30*time.Second {
		return c.cfg.TrafficSampleInterval
	}
	return 300 * time.Second
}

// Run starts Layer 3 conntrack (if supported), seeks access logs to EOF,
// captures the initial baseline asynchronously, and runs periodic sampling.
func (c *Collector) Run(ctx context.Context) {
	if c.conntrack != nil {
		c.conntrack.Start(ctx)
	}
	if c.accessLog != nil {
		if err := c.accessLog.SkipExisting(); err == nil {
			c.stateMu.Lock()
			c.accessLogActive = true
			c.stateMu.Unlock()
		}
	}

	// Capture baseline shortly after startup without blocking Run setup.
	go func() {
		if _, err := c.SampleOnce(ctx, c.now()); err != nil && ctx.Err() == nil {
			c.logger.Warn("initial traffic baseline sample finished with warning", "error", err)
		}
	}()

	for {
		interval := c.currentInterval(ctx)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			// Best-effort final flush of in-memory L2/L3 counters before exit.
			flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = c.SampleOnce(flushCtx, c.now())
			cancel()
			return
		case <-timer.C:
			if _, err := c.SampleOnce(ctx, c.now()); err != nil && ctx.Err() == nil {
				c.logger.Warn("periodic traffic sample finished with warning", "error", err)
			}
		}
	}
}

// Status returns current collector runtime metadata and active layer status.
func (c *Collector) Status(ctx context.Context) CollectorStatus {
	intervalSec := int(c.currentInterval(ctx).Seconds())
	ctActive, ctStatus := false, "未启用"
	if c.conntrack != nil {
		ctActive, ctStatus = c.conntrack.Status()
	}

	c.stateMu.RLock()
	nicSrc := c.lastNICSource
	accessActive := c.accessLogActive
	baselineReady := c.nicBaselineReady || c.xuiBaselineReady
	var lastAt *time.Time
	if c.lastSampleAt != nil {
		cp := *c.lastSampleAt
		lastAt = &cp
	}
	c.stateMu.RUnlock()

	layers := []string{"L1_nic_reconcile", "L2_portal_http"}
	if accessActive {
		layers = append(layers, "L2_proxy_access_log")
	}
	if ctActive {
		layers = append(layers, "L3_host_conntrack")
	}

	return CollectorStatus{
		IntervalSeconds: intervalSec,
		NICSource:       nicSrc,
		Layers:          layers,
		ConntrackActive: ctActive,
		ConntrackStatus: ctStatus,
		AccessLogActive: accessActive,
		AccessLogPath:   c.cfg.AccessLogPath,
		LastSampleAt:    lastAt,
		BaselineReady:   baselineReady,
	}
}

// ManualSample executes an immediate sample with reentrancy & cooldown protection.
func (c *Collector) ManualSample(ctx context.Context) (ManualSampleResult, error) {
	now := c.now()
	if !c.sampleMu.TryLock() {
		c.stateMu.RLock()
		rep := c.lastReport
		c.stateMu.RUnlock()
		return ManualSampleResult{
			Throttled:            true,
			CooldownRemainingSec: 1,
			Message:              "采样正在进行中，已返回最新状态",
			Report:               rep,
			Collector:            c.Status(ctx),
		}, nil
	}
	defer c.sampleMu.Unlock()

	if c.manualCooldown > 0 && !c.lastManualSample.IsZero() {
		elapsed := now.Sub(c.lastManualSample)
		if elapsed >= 0 && elapsed < c.manualCooldown {
			rem := int(math.Ceil((c.manualCooldown - elapsed).Seconds()))
			if rem < 1 {
				rem = 1
			}
			c.stateMu.RLock()
			rep := c.lastReport
			c.stateMu.RUnlock()
			return ManualSampleResult{
				Throttled:            true,
				CooldownRemainingSec: rem,
				Message:              fmt.Sprintf("采样过于频繁，已返回最新状态（%d 秒后可再次手动采样）", rem),
				Report:               rep,
				Collector:            c.Status(ctx),
			}, nil
		}
	}

	rep, err := c.sampleLocked(ctx, now)
	if err == nil {
		c.lastManualSample = now
	}
	return ManualSampleResult{
		Throttled: false,
		Report:    rep,
		Collector: c.Status(ctx),
	}, err
}

// SampleOnce executes one full 3-layer collection and SQLite persistence cycle.
func (c *Collector) SampleOnce(ctx context.Context, now time.Time) (SampleReport, error) {
	if now.IsZero() {
		now = c.now()
	} else {
		now = now.UTC()
	}
	c.sampleMu.Lock()
	defer c.sampleMu.Unlock()
	return c.sampleLocked(ctx, now)
}

func (c *Collector) sampleLocked(ctx context.Context, now time.Time) (SampleReport, error) {
	report := SampleReport{SampledAt: now, NICSource: NICSourceUnavail}
	if c.store == nil {
		return report, nil
	}

	settings, err := c.store.GetSiteSettings(ctx)
	if err != nil {
		return report, err
	}
	nicFactor := settings.TrafficNICFactor
	if math.IsNaN(nicFactor) || math.IsInf(nicFactor, 0) || nicFactor < 1.0 || nicFactor > 4.0 {
		nicFactor = 2.0
	}

	// Build managed (inbound_id, email) index from portal plans & users.
	managedKeys, err := c.buildManagedClientKeys(ctx)
	if err != nil {
		report.Warnings = append(report.Warnings, "load portal users/plans: "+err.Error())
	}

	// Layer 1: Query 3x-ui inbounds (raw bytes!) + host NIC status.
	var inbounds []xui.Inbound
	var haveInbounds bool
	var curNICRx, curNICTx int64
	nicSource := NICSourceUnavail
	xuiConfigured := strings.TrimSpace(settings.XUI.BaseURL) != ""

	if xuiConfigured {
		cli, cliErr := xui.NewClient(settings.XUI)
		if cliErr != nil {
			report.Warnings = append(report.Warnings, "init 3x-ui client: "+cliErr.Error())
		} else {
			if list, listErr := cli.ListInbounds(ctx); listErr == nil {
				inbounds = list
				haveInbounds = true
			} else {
				report.Warnings = append(report.Warnings, "list 3x-ui inbounds: "+listErr.Error())
			}

			if srvStatus, stErr := cli.GetServerStatus(ctx); stErr == nil && srvStatus != nil && srvStatus.HasNetTraffic {
				curNICRx = nonNeg64(srvStatus.NetTraffic.Recv)
				curNICTx = nonNeg64(srvStatus.NetTraffic.Sent)
				nicSource = NICSourceXUI
			} else if stErr != nil && !xui.IsRouteNotFound(stErr) {
				report.Warnings = append(report.Warnings, "3x-ui server status: "+stErr.Error())
			}
		}
	}

	if nicSource == NICSourceUnavail {
		c.stateMu.RLock()
		fallbackFn := c.procNetDevFn
		c.stateMu.RUnlock()
		if fallbackFn != nil {
			if rx, tx, src, ok := fallbackFn(); ok {
				curNICRx = nonNeg64(rx)
				curNICTx = nonNeg64(tx)
				nicSource = src
			}
		}
	}
	report.NICSource = nicSource

	// Layer 2: Optional reverse-proxy access log incremental scan.
	if c.accessLog != nil {
		if _, logErr := c.accessLog.ScanInto(c.agg, now); logErr != nil {
			c.stateMu.Lock()
			c.accessLogActive = false
			c.stateMu.Unlock()
			report.Warnings = append(report.Warnings, "scan access log: "+logErr.Error())
		} else {
			c.stateMu.Lock()
			c.accessLogActive = true
			c.stateMu.Unlock()
		}
	}

	// Compute Layer 1 deltas safely (baseline-only first frame, reset/reboot anti-spike).
	var (
		nicDeltaRx, nicDeltaTx             int64
		managedUpDelta, managedDownDelta   int64
		unmanagedUpDelta, unmanagedDownDlt int64
		unmanagedItems                     []store.TrafficTopItem
		baselineOnly                       bool
	)

	c.stateMu.Lock()
	c.lastNICSource = nicSource

	// Refresh active 3x-ui inbound ports for Layer 3 conntrack exclusion.
	if haveInbounds {
		newPorts := make(map[int]bool, len(inbounds))
		for _, in := range inbounds {
			if in.Enable && in.Port > 0 {
				newPorts[in.Port] = true
			}
		}
		c.activeInboundPorts = newPorts
	}

	// 3x-ui raw inbound/client delta (strictly physical raw bytes, NEVER multiplied by plan TrafficRate!)
	xuiJustBaselined := false
	if haveInbounds {
		if !c.xuiBaselineReady {
			for _, in := range inbounds {
				c.prevInboundTotals[in.ID] = rawPair{up: nonNeg64(in.Up), down: nonNeg64(in.Down)}
				for _, cs := range in.ClientStats {
					key := inboundClientKey{inboundID: in.ID, email: strings.TrimSpace(cs.Email)}
					c.prevClientTotals[key] = rawPair{up: nonNeg64(cs.Up), down: nonNeg64(cs.Down)}
				}
			}
			c.xuiBaselineReady = true
			xuiJustBaselined = true
			baselineOnly = true
		} else {
			for _, in := range inbounds {
				curIn := rawPair{up: nonNeg64(in.Up), down: nonNeg64(in.Down)}
				if len(in.ClientStats) > 0 {
					for _, cs := range in.ClientStats {
						email := strings.TrimSpace(cs.Email)
						key := inboundClientKey{inboundID: in.ID, email: email}
						cur := rawPair{up: nonNeg64(cs.Up), down: nonNeg64(cs.Down)}
						prev, existed := c.prevClientTotals[key]
						dUp, dDown := computeResettableDelta(prev, cur, existed)
						c.prevClientTotals[key] = cur

						if managedKeys[key] {
							managedUpDelta += dUp
							managedDownDelta += dDown
						} else {
							unmanagedUpDelta += dUp
							unmanagedDownDlt += dDown
							if dUp+dDown > 0 {
								actor := email
								if actor == "" {
									actor = "(匿名客户端)"
								}
								unmanagedItems = append(unmanagedItems, store.TrafficTopItem{
									Category:   CategoryUnmanagedInbound,
									ItemKey:    fmt.Sprintf("in%d:%s", in.ID, email),
									DstPort:    in.Port,
									Proto:      in.Protocol,
									Actor:      actor,
									Target:     formatInboundTarget(in),
									RxBytes:    dUp,
									TxBytes:    dDown,
									TotalBytes: dUp + dDown,
									ConnCount:  1,
									LastSeenAt: now,
								})
							}
						}
					}
					c.prevInboundTotals[in.ID] = curIn
				} else {
					prev, existed := c.prevInboundTotals[in.ID]
					dUp, dDown := computeResettableDelta(prev, curIn, existed)
					c.prevInboundTotals[in.ID] = curIn

					unmanagedUpDelta += dUp
					unmanagedDownDlt += dDown
					if dUp+dDown > 0 {
						unmanagedItems = append(unmanagedItems, store.TrafficTopItem{
							Category:   CategoryUnmanagedInbound,
							ItemKey:    fmt.Sprintf("in%d", in.ID),
							DstPort:    in.Port,
							Proto:      in.Protocol,
							Actor:      "(未纳管入站)",
							Target:     formatInboundTarget(in),
							RxBytes:    dUp,
							TxBytes:    dDown,
							TotalBytes: dUp + dDown,
							ConnCount:  1,
							LastSeenAt: now,
						})
					}
				}
			}
		}
	}

	// Host NIC delta:
	// - Re-baseline on first sample, NIC source switch, or whenever XUI just established its baseline.
	// - When 3x-ui is configured but ListInbounds failed transiently, hold the existing NIC baseline
	//   rather than advancing it without node deltas (which would misattribute node traffic to non_node_other).
	if nicSource != NICSourceUnavail {
		if xuiConfigured && !haveInbounds {
			if !c.nicBaselineReady {
				c.prevNICRx = curNICRx
				c.prevNICTx = curNICTx
				c.prevNICSource = nicSource
				c.nicBaselineReady = true
				baselineOnly = true
			}
		} else if !c.nicBaselineReady || c.prevNICSource != nicSource || xuiJustBaselined {
			c.prevNICRx = curNICRx
			c.prevNICTx = curNICTx
			c.prevNICSource = nicSource
			c.nicBaselineReady = true
			baselineOnly = true
		} else if curNICRx < c.prevNICRx || curNICTx < c.prevNICTx {
			// Host rebooted or NIC counter wrapped: record 0 and rebuild baseline.
			c.prevNICRx = curNICRx
			c.prevNICTx = curNICTx
		} else {
			nicDeltaRx = curNICRx - c.prevNICRx
			nicDeltaTx = curNICTx - c.prevNICTx
			c.prevNICRx = curNICRx
			c.prevNICTx = curNICTx
		}
	}
	c.stateMu.Unlock()

	// Drain Layer 2 + Layer 3 memory buckets.
	topItems := c.agg.Drain()
	var portalDownloadBytes, portalWebBytes int64
	for _, it := range topItems {
		itemTotal := satAddInt64(nonNeg64(it.RxBytes), nonNeg64(it.TxBytes))
		if itemTotal == 0 {
			itemTotal = nonNeg64(it.TotalBytes)
		}
		switch it.Category {
		case CategoryPortalDownload:
			portalDownloadBytes = satAddInt64(portalDownloadBytes, itemTotal)
		case CategoryPortalWeb:
			portalWebBytes = satAddInt64(portalWebBytes, itemTotal)
		}
	}
	if len(unmanagedItems) > 0 {
		topItems = append(topItems, unmanagedItems...)
	}

	// Bidirectional NIC reconciliation:
	// node_managed_nic = round((node_managed_up + node_managed_down) * nic_factor)
	// node_unmanaged_nic = round((node_unmanaged_up + node_unmanaged_down) * nic_factor)
	// non_node_other = max(0, nic_rx + nic_tx - node_managed_nic - node_unmanaged_nic - portal_download - portal_web)
	nodeManagedNIC := int64(math.Round(float64(managedUpDelta+managedDownDelta) * nicFactor))
	nodeUnmanagedNIC := int64(math.Round(float64(unmanagedUpDelta+unmanagedDownDlt) * nicFactor))
	nonNodeOther := (nicDeltaRx + nicDeltaTx) - nodeManagedNIC - nodeUnmanagedNIC - portalDownloadBytes - portalWebBytes
	if nonNodeOther < 0 {
		nonNodeOther = 0
	}

	hourTS := now.UTC().Truncate(time.Hour).Unix()
	for i := range topItems {
		topItems[i].HourTS = hourTS
	}

	hourlyRow := store.TrafficHourlyRow{
		HourTS:                 hourTS,
		NICRxBytes:             nicDeltaRx,
		NICTxBytes:             nicDeltaTx,
		NodeManagedUpBytes:     managedUpDelta,
		NodeManagedDownBytes:   managedDownDelta,
		NodeUnmanagedUpBytes:   unmanagedUpDelta,
		NodeUnmanagedDownBytes: unmanagedDownDlt,
		PortalDownloadBytes:    portalDownloadBytes,
		PortalWebBytes:         portalWebBytes,
		NonNodeOtherBytes:      nonNodeOther,
		NICSource:              nicSource,
		SampleCount:            1,
		UpdatedAt:              now,
	}

	if err := c.store.RecordTrafficSample(ctx, hourlyRow, topItems, now); err != nil {
		return report, fmt.Errorf("persist traffic sample: %w", err)
	}

	report.BaselineOnly = baselineOnly && nicDeltaRx == 0 && nicDeltaTx == 0 && managedUpDelta == 0 && managedDownDelta == 0 && unmanagedUpDelta == 0 && unmanagedDownDlt == 0
	report.NICRxDeltaBytes = nicDeltaRx
	report.NICTxDeltaBytes = nicDeltaTx
	report.NodeManagedUpDelta = managedUpDelta
	report.NodeManagedDownDelta = managedDownDelta
	report.NodeUnmanagedUpDelta = unmanagedUpDelta
	report.NodeUnmanagedDownDelta = unmanagedDownDlt
	report.PortalDownloadDelta = portalDownloadBytes
	report.PortalWebDelta = portalWebBytes
	report.NonNodeOtherDelta = nonNodeOther
	report.TopItemsFlushed = len(topItems)

	c.stateMu.Lock()
	ts := now
	c.lastSampleAt = &ts
	c.lastReport = report
	c.stateMu.Unlock()

	return report, nil
}

func (c *Collector) buildManagedClientKeys(ctx context.Context) (map[inboundClientKey]bool, error) {
	out := make(map[inboundClientKey]bool)
	plans, err := c.store.ListPlans(ctx)
	if err != nil {
		return out, err
	}
	planMap := make(map[int64]model.Plan, len(plans))
	for _, p := range plans {
		planMap[p.ID] = p
	}
	users, err := c.store.ListUsers(ctx)
	if err != nil {
		return out, err
	}
	for _, u := range users {
		if u.PlanID == nil {
			continue
		}
		plan, ok := planMap[*u.PlanID]
		if !ok {
			continue
		}
		for _, b := range plan.InboundBindings {
			out[inboundClientKey{
				inboundID: b.InboundID,
				email:     xui.ClientEmailForInbound(u.XUIEmail, b.InboundID),
			}] = true
			if strings.TrimSpace(u.XUIEmail) != "" {
				out[inboundClientKey{
					inboundID: b.InboundID,
					email:     strings.TrimSpace(u.XUIEmail),
				}] = true
			}
		}
	}
	return out, nil
}

func computeResettableDelta(prev, cur rawPair, existed bool) (int64, int64) {
	if !existed {
		return cur.up, cur.down
	}
	dUp := cur.up - prev.up
	if cur.up < prev.up {
		// Inbound or client traffic was reset in 3x-ui: count traffic accumulated since reset.
		dUp = cur.up
	}
	dDown := cur.down - prev.down
	if cur.down < prev.down {
		dDown = cur.down
	}
	return nonNeg64(dUp), nonNeg64(dDown)
}

func formatInboundTarget(in xui.Inbound) string {
	remark := strings.TrimSpace(in.Remark)
	if remark == "" {
		remark = fmt.Sprintf("Inbound #%d", in.ID)
	}
	return fmt.Sprintf("%s (%s:%d)", remark, in.Protocol, in.Port)
}

func nonNeg64(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
