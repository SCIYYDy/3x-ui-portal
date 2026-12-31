package ipguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

// Manager coordinates passive rejected-TCP log ingestion, consecutive 2x5m port-scan detection,
// manual/auto ban management, and dedicated inet portal_ip_guard nftables enforcement.
type Manager struct {
	store  *store.Store
	cfg    config.Config
	logger *slog.Logger

	opMu sync.Mutex

	nowFunc               func() time.Time
	enforcer              Enforcer
	tailer                *LogTailer
	cursorLoaded          bool
	loadCursorFunc        func(ctx context.Context) (store.IPGuardLogCursor, bool, error)
	listeningTCPPortsFunc func() (map[int]bool, error)
	activeInboundPortFunc func(port int) bool

	// Runtime diagnostics protected by opMu.
	logAvailable      bool
	logError          string
	listeningPortsOK  bool
	listeningPortsErr string
	lastScanAt        *time.Time
	lastEventAt       *time.Time
	totalParsed       int64
	totalIgnored      int64
	lastSyncAt        *time.Time
	lastSyncError     string
	lastReadError     string
	lastKernelState   KernelState
	hasKernelState    bool
}

func New(st *store.Store, cfg config.Config, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.IPGuardScanInterval < 5*time.Second {
		cfg.IPGuardScanInterval = 30 * time.Second
	}
	m := &Manager{
		store:                 st,
		cfg:                   cfg,
		logger:                logger,
		nowFunc:               func() time.Time { return time.Now().UTC() },
		enforcer:              NewDefaultEnforcer(cfg.IPGuardNftBin),
		listeningTCPPortsFunc: readLocalListeningTCPPorts,
		lastKernelState:       KernelState{BlockedIPs: make(map[string]bool)},
	}
	if st != nil {
		m.loadCursorFunc = st.GetIPGuardLogCursor
	}
	if strings.TrimSpace(cfg.IPGuardLogPath) != "" {
		m.tailer = NewLogTailer(cfg.IPGuardLogPath)
	}
	return m
}

// SetNowFunc overrides the manager clock (primarily for deterministic offline tests).
func (m *Manager) SetNowFunc(fn func() time.Time) {
	if fn == nil {
		return
	}
	m.opMu.Lock()
	m.nowFunc = fn
	m.opMu.Unlock()
}

// SetEnforcer replaces the firewall rule enforcer (primarily for isolated offline test doubles).
func (m *Manager) SetEnforcer(e Enforcer) {
	if e == nil {
		return
	}
	m.opMu.Lock()
	m.enforcer = e
	m.clearKernelStateLocked("")
	m.opMu.Unlock()
}

// SetListeningTCPPortsFunc injects local listening TCP port discovery (primarily for tests).
func (m *Manager) SetListeningTCPPortsFunc(fn func() (map[int]bool, error)) {
	m.opMu.Lock()
	m.listeningTCPPortsFunc = fn
	m.opMu.Unlock()
}

// SetLoadCursorFunc overrides persisted log cursor loading (primarily for deterministic failure/recovery tests).
func (m *Manager) SetLoadCursorFunc(fn func(ctx context.Context) (store.IPGuardLogCursor, bool, error)) {
	m.opMu.Lock()
	if fn != nil {
		m.loadCursorFunc = fn
	} else if m.store != nil {
		m.loadCursorFunc = m.store.GetIPGuardLogCursor
	} else {
		m.loadCursorFunc = nil
	}
	m.opMu.Unlock()
}

// SetActiveInboundPortFunc wires 3x-ui active inbound port checks (e.g. from traffic.Collector).
func (m *Manager) SetActiveInboundPortFunc(fn func(port int) bool) {
	m.opMu.Lock()
	m.activeInboundPortFunc = fn
	m.opMu.Unlock()
}

func (m *Manager) nowLocked() time.Time {
	if m.nowFunc != nil {
		return m.nowFunc().UTC()
	}
	return time.Now().UTC()
}

func (m *Manager) clearKernelStateLocked(readErr string) {
	m.hasKernelState = false
	m.lastKernelState = KernelState{BlockedIPs: make(map[string]bool)}
	m.lastReadError = readErr
}

// Init prepares the log cursor (restoring persisted cursor or skipping existing historical log content)
// and runs an initial expiry + kernel reconciliation pass. Safe to call repeatedly.
func (m *Manager) Init(ctx context.Context) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.ensureCursorLocked(ctx)
	return m.reconcileLocked(ctx)
}

// Run starts the background passive log scan and ban expiry/reconcile loop.
// Degradation or missing privileges never block Portal startup.
func (m *Manager) Run(ctx context.Context) {
	if err := m.Init(ctx); err != nil && ctx.Err() == nil {
		m.logger.Warn("ip-guard initial reconcile completed with warning", "error", err)
	}

	interval := m.cfg.IPGuardScanInterval
	if interval < 5*time.Second {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := m.Tick(ctx); err != nil && ctx.Err() == nil {
				m.logger.Warn("ip-guard periodic tick finished with warning", "error", err)
			}
		}
	}
}

// Tick runs one full scan + detection + expiry + kernel reconcile + 7-day retention prune cycle.
func (m *Manager) Tick(ctx context.Context) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.tickLocked(ctx)
}

// Refresh forces an immediate passive log scan, expiry sweep, and kernel verification, returning the fresh overview.
func (m *Manager) Refresh(ctx context.Context) (OverviewResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	_ = m.tickLocked(ctx)
	return m.buildOverviewLocked(ctx)
}

// Overview expires any past-due bans, verifies live kernel state, and returns the compact Admin Overview payload.
func (m *Manager) Overview(ctx context.Context) (OverviewResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.ensureCursorLocked(ctx)
	m.probeLogSourceLocked()
	_ = m.expireAndReconcileLocked(ctx, false)
	return m.buildOverviewLocked(ctx)
}

// ListBans returns a filtered page of active/historical ban records with exact total count.
func (m *Manager) ListBans(ctx context.Context, statusFilter string, limit, offset int, queryIP string) (BanListPageResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.store == nil {
		return BanListPageResponse{}, fmt.Errorf("%w: 存储未初始化", ErrUnavailable)
	}
	now := m.nowLocked()
	_ = m.expireAndReconcileLocked(ctx, false)

	enfStatus := m.evaluateEnforcerReadinessLocked(ctx)
	m.verifyKernelStateForStatusLocked(ctx, &enfStatus, nil)

	rows, total, err := m.store.ListIPGuardBansPage(ctx, statusFilter, limit, offset, queryIP)
	if err != nil {
		return BanListPageResponse{}, err
	}
	items := make([]BanDTO, 0, len(rows))
	for _, b := range rows {
		items = append(items, m.toBanDTO(b, now, enfStatus.Available, enfStatus.TargetPorts))
	}
	return BanListPageResponse{
		Items:      items,
		Total:      total,
		HasMore:    offset+len(items) < total,
		ServerTime: now,
	}, nil
}

// ListAnomalies returns a paginated slice of 7-day anomaly records with exact total count.
func (m *Manager) ListAnomalies(ctx context.Context, limit, offset int, queryIP string) (AnomalyListPageResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.store == nil {
		return AnomalyListPageResponse{}, fmt.Errorf("%w: 存储未初始化", ErrUnavailable)
	}
	now := m.nowLocked()
	_, _ = m.store.ExpireIPGuardBans(ctx, now)

	rows, total, err := m.store.ListIPGuardAnomaliesPage(ctx, limit, offset, queryIP)
	if err != nil {
		return AnomalyListPageResponse{}, err
	}
	activeBans, err := m.store.ListIPGuardActiveBans(ctx)
	if err != nil {
		return AnomalyListPageResponse{}, err
	}
	items, err := m.buildAnomalyDTOsLocked(ctx, rows, activeBans)
	if err != nil {
		return AnomalyListPageResponse{}, err
	}
	return AnomalyListPageResponse{
		Items:      items,
		Total:      total,
		HasMore:    offset+len(items) < total,
		ServerTime: now,
	}, nil
}

// SetAutoBanEnabled toggles the auto-ban switch.
// Enabling auto-ban is rejected if log source, listening-port discovery, or nftables enforcement is unavailable.
func (m *Manager) SetAutoBanEnabled(ctx context.Context, enabled bool) (OverviewResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if m.store == nil {
		return OverviewResponse{}, fmt.Errorf("%w: 存储未初始化", ErrUnavailable)
	}

	m.ensureCursorLocked(ctx)
	m.probeLogSourceLocked()
	_, listeningErr := m.probeListeningPortsLocked()

	now := m.nowLocked()
	if enabled {
		if !m.logAvailable {
			reason := m.logError
			if reason == "" {
				reason = "未配置或无法读取防火墙拒绝日志"
			}
			return OverviewResponse{}, fmt.Errorf("%w: 无法开启自动封禁（%s）", ErrUnavailable, reason)
		}
		if listeningErr != nil {
			return OverviewResponse{}, fmt.Errorf("%w: 无法开启自动封禁（读取本机监听 TCP 端口失败，为防误封正常监听业务已禁止自动封禁：%s）", ErrUnavailable, listeningErr.Error())
		}
		enfStatus := m.evaluateEnforcerReadinessLocked(ctx)
		if !enfStatus.Available {
			if enfStatus.ConfigConflict {
				return OverviewResponse{}, fmt.Errorf("%w: %s", ErrConfigConflict, enfStatus.Error)
			}
			return OverviewResponse{}, fmt.Errorf("%w: 无法开启自动封禁（%s）", ErrUnavailable, enfStatus.Error)
		}

		t := now
		if err := m.store.SaveIPGuardConfig(ctx, store.IPGuardConfig{
			AutoBanEnabled:   true,
			AutoBanEnabledAt: &t,
		}); err != nil {
			return OverviewResponse{}, err
		}
	} else {
		existing, _ := m.store.GetIPGuardConfig(ctx)
		existing.AutoBanEnabled = false
		if err := m.store.SaveIPGuardConfig(ctx, existing); err != nil {
			return OverviewResponse{}, err
		}
	}

	_ = m.expireAndReconcileLocked(ctx, false)
	return m.buildOverviewLocked(ctx)
}

// ManualBan validates input, applies the ban to table inet portal_ip_guard FIRST,
// then persists the ban record to SQLite. If kernel apply fails, no fake active DB record is committed.
func (m *Manager) ManualBan(ctx context.Context, ipRaw, durationKey, reasonRaw, operator string) (BanDTO, OverviewResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if m.store == nil {
		return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: 存储未初始化", ErrUnavailable)
	}

	addr, err := NormalizeExternalIP(ipRaw)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	dur, permanent, err := ParseBanDuration(durationKey)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	reason, err := ValidateReason(reasonRaw)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	op := strings.TrimSpace(operator)
	if op == "" {
		op = "admin"
	}

	enfStatus := m.evaluateEnforcerReadinessLocked(ctx)
	if !enfStatus.Available {
		if enfStatus.ConfigConflict {
			return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: %s", ErrConfigConflict, enfStatus.Error)
		}
		return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: %s", ErrUnavailable, enfStatus.Error)
	}

	now := m.nowLocked()
	_, _ = m.store.ExpireIPGuardBans(ctx, now)

	activeBans, err := m.store.ListIPGuardActiveBans(ctx)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}

	var expiresAt *time.Time
	if !permanent {
		t := now.Add(dur)
		expiresAt = &t
	}

	ipStr := addr.String()
	desired := make([]DesiredBan, 0, len(activeBans)+1)
	for _, b := range activeBans {
		if b.IP == ipStr {
			continue // superseded by the new manual ban
		}
		if parsed, pErr := NormalizeExternalIP(b.IP); pErr == nil {
			desired = append(desired, DesiredBan{IP: parsed, ExpiresAt: b.ExpiresAt})
		}
	}
	desired = append(desired, DesiredBan{IP: addr, ExpiresAt: expiresAt})

	// Apply to kernel BEFORE committing DB state so failures never misreport success.
	if err := m.enforcer.Sync(ctx, enfStatus.TargetPorts, desired, now); err != nil {
		m.lastSyncError = err.Error()
		m.refreshKernelStateLocked(ctx)
		return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: %v", ErrKernelSync, err)
	}
	syncTS := now
	m.lastSyncAt = &syncTS
	m.lastSyncError = ""

	created, err := m.store.CreateIPGuardBan(ctx, store.IPGuardBanRow{
		IP:          ipStr,
		Source:      store.IPGuardBanSourceManual,
		Status:      store.IPGuardBanStatusActive,
		DurationKey: strings.ToLower(strings.TrimSpace(durationKey)),
		Reason:      reason,
		CreatedBy:   op,
		CreatedAt:   now,
		ExpiresAt:   expiresAt,
	}, true, 0)
	if err != nil {
		rollbackDesired := desired[:len(desired)-1]
		for _, b := range activeBans {
			if b.IP == ipStr {
				if parsed, pErr := NormalizeExternalIP(b.IP); pErr == nil {
					rollbackDesired = append(rollbackDesired, DesiredBan{IP: parsed, ExpiresAt: b.ExpiresAt})
				}
			}
		}
		_ = m.enforcer.Sync(ctx, enfStatus.TargetPorts, rollbackDesired, now)
		m.refreshKernelStateLocked(ctx)
		return BanDTO{}, OverviewResponse{}, err
	}

	ov, err := m.buildOverviewLocked(ctx)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	banDTO := m.toBanDTO(created, now, ov.Status.Enforcer.Available, ov.Status.Enforcer.TargetPorts)
	return banDTO, ov, nil
}

// ManualUnban removes an active ban from table inet portal_ip_guard first, then marks it unbanned
// in SQLite and advances the IP's evidence_cutoff_at so old anomaly windows cannot immediately re-ban it.
func (m *Manager) ManualUnban(ctx context.Context, banID int64, operator string) (BanDTO, OverviewResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if m.store == nil {
		return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: 存储未初始化", ErrUnavailable)
	}

	existing, err := m.store.GetIPGuardBanByID(ctx, banID)
	if errors.Is(err, store.ErrNotFound) {
		return BanDTO{}, OverviewResponse{}, ErrNotFound
	}
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	if existing.Status != store.IPGuardBanStatusActive {
		return BanDTO{}, OverviewResponse{}, ErrBanNotActive
	}

	enfStatus := m.evaluateEnforcerReadinessLocked(ctx)
	if !enfStatus.Available {
		if enfStatus.ConfigConflict {
			return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: %s", ErrConfigConflict, enfStatus.Error)
		}
		return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: %s", ErrUnavailable, enfStatus.Error)
	}

	now := m.nowLocked()
	_, _ = m.store.ExpireIPGuardBans(ctx, now)

	existing, err = m.store.GetIPGuardBanByID(ctx, banID)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	if existing.Status != store.IPGuardBanStatusActive {
		return BanDTO{}, OverviewResponse{}, ErrBanNotActive
	}

	activeBans, err := m.store.ListIPGuardActiveBans(ctx)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	remaining := make([]DesiredBan, 0, len(activeBans))
	for _, b := range activeBans {
		if b.ID == banID || b.IP == existing.IP {
			continue
		}
		if parsed, pErr := NormalizeExternalIP(b.IP); pErr == nil {
			remaining = append(remaining, DesiredBan{IP: parsed, ExpiresAt: b.ExpiresAt})
		}
	}

	if err := m.enforcer.Sync(ctx, enfStatus.TargetPorts, remaining, now); err != nil {
		m.lastSyncError = err.Error()
		m.refreshKernelStateLocked(ctx)
		return BanDTO{}, OverviewResponse{}, fmt.Errorf("%w: %v", ErrKernelSync, err)
	}
	syncTS := now
	m.lastSyncAt = &syncTS
	m.lastSyncError = ""

	op := strings.TrimSpace(operator)
	if op == "" {
		op = "admin"
	}
	updated, err := m.store.MarkIPGuardBanUnbanned(ctx, banID, op, now)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}

	ov, err := m.buildOverviewLocked(ctx)
	if err != nil {
		return BanDTO{}, OverviewResponse{}, err
	}
	return m.toBanDTO(updated, now, ov.Status.Enforcer.Available, ov.Status.Enforcer.TargetPorts), ov, nil
}

// GetIPDetail returns per-port hit counts, first/last seen times, active/historical bans, and counts for one IP.
func (m *Manager) GetIPDetail(ctx context.Context, ipRaw string) (IPDetailResponse, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if m.store == nil {
		return IPDetailResponse{}, fmt.Errorf("%w: 存储未初始化", ErrUnavailable)
	}
	addr, err := NormalizeExternalIP(ipRaw)
	if err != nil {
		return IPDetailResponse{}, err
	}

	now := m.nowLocked()
	_ = m.expireAndReconcileLocked(ctx, false)
	enfStatus := m.evaluateEnforcerReadinessLocked(ctx)
	m.verifyKernelStateForStatusLocked(ctx, &enfStatus, nil)

	data, err := m.store.GetIPGuardIPDetail(ctx, addr.String())
	if err != nil {
		return IPDetailResponse{}, err
	}

	resp := IPDetailResponse{
		IP:               addr.String(),
		Anomaly:          data.Anomaly,
		Ports:            data.Ports,
		BanHistory:       make([]BanDTO, 0, len(data.Bans)),
		EvidenceCutoffAt: data.EvidenceCutoffAt,
		ServerTime:       now,
	}
	if resp.Ports == nil {
		resp.Ports = []store.IPGuardAnomalyPort{}
	}

	for _, b := range data.Bans {
		dto := m.toBanDTO(b, now, enfStatus.Available, enfStatus.TargetPorts)
		resp.BanHistory = append(resp.BanHistory, dto)
		resp.BanStats.TotalCount++
		switch b.Source {
		case store.IPGuardBanSourceAuto:
			resp.BanStats.AutoCount++
		case store.IPGuardBanSourceManual:
			resp.BanStats.ManualCount++
		}
		if b.Status == store.IPGuardBanStatusActive && resp.ActiveBan == nil {
			cp := dto
			resp.ActiveBan = &cp
		}
	}
	return resp, nil
}

func (m *Manager) ensureCursorLocked(ctx context.Context) {
	if m.tailer == nil || m.cursorLoaded {
		return
	}
	if m.loadCursorFunc != nil {
		cur, ok, err := m.loadCursorFunc(ctx)
		if err != nil {
			// Never overwrite an existing persisted cursor with EOF when reading fails:
			// pause passive scanning and surface the error until a later retry succeeds.
			m.logAvailable = false
			m.logError = fmt.Sprintf("读取已保存的日志游标失败（已暂停被动扫描，等待重试以防漏计）：%v", err)
			return
		}
		if ok && m.tailer.RestoreCursor(cur) {
			m.cursorLoaded = true
			if cur.LastEventTS != nil {
				t := cur.LastEventTS.UTC()
				m.lastEventAt = &t
			}
			m.probeLogSourceLocked()
			return
		}
	}

	// Cold start (no persisted cursor row, or configured log path changed):
	// compute EOF cursor without mutating in-memory cursor until SQLite persists it.
	nextState, err := m.tailer.PrepareSkipExisting()
	if err != nil {
		m.logAvailable = false
		m.logError = classifyLogFileError(m.tailer.Path(), err)
		return
	}
	if m.store != nil {
		if saveErr := m.store.SaveIPGuardLogCursor(ctx, m.tailer.SnapshotFromState(nextState, m.lastEventAt, m.nowLocked())); saveErr != nil {
			m.logAvailable = false
			m.logError = fmt.Sprintf("保存日志游标失败：%v", saveErr)
			return
		}
	}
	m.tailer.CommitState(nextState)
	m.cursorLoaded = true
	m.logAvailable = true
	m.logError = ""
}

func (m *Manager) probeLogSourceLocked() {
	if m.tailer == nil {
		m.logAvailable = false
		m.logError = "未配置防火墙拒绝日志路径（PORTAL_IP_GUARD_LOG_PATH）"
		return
	}
	if !m.cursorLoaded {
		// Keep paused error from ensureCursorLocked intact instead of falsely marking logAvailable=true.
		m.logAvailable = false
		if m.logError == "" {
			m.logError = "日志游标尚未就绪，已暂停被动扫描"
		}
		return
	}
	f, err := os.Open(m.tailer.Path())
	if err != nil {
		m.logAvailable = false
		m.logError = classifyLogFileError(m.tailer.Path(), err)
		return
	}
	_ = f.Close()
	m.logAvailable = true
	m.logError = ""
}

func (m *Manager) probeListeningPortsLocked() (map[int]bool, error) {
	if m.listeningTCPPortsFunc == nil {
		m.listeningPortsOK = false
		m.listeningPortsErr = "监听端口探测函数未初始化"
		return nil, errors.New(m.listeningPortsErr)
	}
	ports, err := m.listeningTCPPortsFunc()
	if err != nil {
		m.listeningPortsOK = false
		m.listeningPortsErr = err.Error()
		return nil, err
	}
	m.listeningPortsOK = true
	m.listeningPortsErr = ""
	return ports, nil
}

func classifyLogFileError(path string, err error) string {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Sprintf("防火墙日志文件不存在：%s", path)
	}
	if errors.Is(err, os.ErrPermission) {
		return fmt.Sprintf("无权读取防火墙日志文件：%s（请为非 root 用户 portal 授予只读权限）", path)
	}
	return fmt.Sprintf("无法读取防火墙日志文件 %s：%v", path, err)
}

func (m *Manager) tickLocked(ctx context.Context) error {
	if m.store == nil {
		return nil
	}
	m.ensureCursorLocked(ctx)
	now := m.nowLocked()

	// 1. Passively scan newly appended rejected inbound TCP firewall log lines.
	var touched []store.IPGuardTouchedWindow
	listeningPorts, listeningErr := m.probeListeningPortsLocked()

	if m.tailer != nil {
		if !m.cursorLoaded {
			// Persisted cursor could not be loaded; stay paused without reading or overwriting cursor.
			m.logAvailable = false
		} else if listeningErr != nil {
			// Fail closed on listening-port discovery error: never treat an unreadable
			// /proc/net/tcp as "no listening ports", and do not advance cursor past unverified lines.
			m.probeLogSourceLocked()
		} else {
			lines, nextState, _, readErr := m.tailer.ReadNewLines()
			scanTS := now
			m.lastScanAt = &scanTS
			if readErr != nil {
				m.logAvailable = false
				m.logError = classifyLogFileError(m.tailer.Path(), readErr)
			} else {
				m.logAvailable = true
				m.logError = ""

				excludedPorts := m.buildExcludedPortSetFromListeningLocked(ctx, listeningPorts)
				retentionCutoff := now.Add(-AnomalyRetention)
				events := make([]store.IPGuardEventInput, 0, len(lines))
				candidateLastEvent := m.lastEventAt
				var parsedDelta, ignoredDelta int64

				for _, line := range lines {
					ev, ok := ParseFirewallRejectLine(line, now)
					if !ok {
						ignoredDelta++
						continue
					}
					if excludedPorts[ev.DstPort] {
						ignoredDelta++
						continue
					}
					if m.activeInboundPortFunc != nil && m.activeInboundPortFunc(ev.DstPort) {
						ignoredDelta++
						continue
					}
					if ev.Timestamp.Before(retentionCutoff) || ev.Timestamp.After(now.Add(10*time.Minute)) {
						ignoredDelta++
						continue
					}

					parsedDelta++
					if candidateLastEvent == nil || ev.Timestamp.After(*candidateLastEvent) {
						t := ev.Timestamp
						candidateLastEvent = &t
					}

					events = append(events, store.IPGuardEventInput{
						IP:          ev.SourceIP,
						DstPort:     ev.DstPort,
						EventTime:   ev.Timestamp,
						WindowStart: ev.Timestamp.Truncate(WindowDuration).Unix(),
					})
				}

				// Persist events + cursor atomically in ONE transaction ONLY when cursor changed or events exist.
				// Never advance in-memory cursor before DB commit succeeds!
				if len(events) > 0 || nextState.changed {
					cursorSnap := m.tailer.SnapshotFromState(nextState, candidateLastEvent, now)
					var recErr error
					touched, recErr = m.store.RecordIPGuardEventsWithCursor(ctx, events, MinDistinctPorts, &cursorSnap, now)
					if recErr != nil {
						return recErr
					}
					m.tailer.CommitState(nextState)
					m.lastEventAt = candidateLastEvent
					m.totalParsed += parsedDelta
					m.totalIgnored += ignoredDelta
				}
			}
		}
	} else {
		m.logAvailable = false
		m.logError = "未配置防火墙拒绝日志路径（PORTAL_IP_GUARD_LOG_PATH）"
	}

	// 2. Expire past-due bans before evaluating new auto-bans.
	expired, _ := m.store.ExpireIPGuardBans(ctx, now)
	needSync := len(expired) > 0

	// 3. Evaluate consecutive 2x5-minute auto-ban triggers ONLY when listening ports are trusted & auto-ban is ON.
	if len(touched) > 0 && listeningErr == nil {
		if triggered := m.evaluateAutoBansLocked(ctx, touched, now); triggered {
			needSync = false // already synced atomically when each auto-ban was applied
		}
	}

	// 4. Prune anomaly records older than 7 days (fast zero-write pre-check when nothing is expired).
	_, _ = m.store.PruneIPGuardAnomalies(ctx, now.Add(-AnomalyRetention), MinDistinctPorts, now)

	// 5. Reconcile kernel nftables state (expiry removals, startup restore, or external drift recovery).
	return m.expireAndReconcileLocked(ctx, needSync)
}

func (m *Manager) evaluateAutoBansLocked(ctx context.Context, touched []store.IPGuardTouchedWindow, now time.Time) bool {
	if !m.listeningPortsOK {
		return false
	}
	guardCfg, err := m.store.GetIPGuardConfig(ctx)
	if err != nil || !guardCfg.AutoBanEnabled {
		return false
	}

	enfStatus := m.evaluateEnforcerReadinessLocked(ctx)
	if !enfStatus.Available {
		return false
	}

	currentWinStart := now.Truncate(WindowDuration).Unix()
	prevWinStart := currentWinStart - WindowSeconds
	anyTriggered := false

	for _, tw := range touched {
		// Prevent historical/replayed logs from triggering new auto-bans:
		// W2 must be either the current 5-minute window or the immediately preceding 5-minute window.
		if tw.WindowStart != currentWinStart && tw.WindowStart != prevWinStart {
			continue
		}
		if guardCfg.AutoBanEnabledAt != nil && tw.LatestEvent.Before(*guardCfg.AutoBanEnabledAt) {
			continue
		}

		if _, hasActive, err := m.store.GetIPGuardActiveBanByIP(ctx, tw.IP); err != nil || hasActive {
			continue
		}

		meta, err := m.store.GetIPGuardIPMeta(ctx, tw.IP)
		if err != nil {
			continue
		}
		if tw.WindowStart <= meta.LastAutoBanWindowStart {
			continue
		}
		if meta.EvidenceCutoffAt != nil && !tw.LatestEvent.After(*meta.EvidenceCutoffAt) {
			continue
		}

		w2Start := tw.WindowStart
		w1Start := w2Start - WindowSeconds

		// Enforce BOTH anti-replay cutoffs on BOTH W1 and W2 so neither pre-enablement nor pre-unban
		// evidence can ever contribute to a new auto-ban via log replay or stray single packets.
		w1Count, _, err := m.store.CountIPGuardWindowPortsQualified(ctx, tw.IP, w1Start, meta.EvidenceCutoffAt, guardCfg.AutoBanEnabledAt)
		if err != nil || w1Count < MinDistinctPorts {
			continue
		}
		w2Count, w2Latest, err := m.store.CountIPGuardWindowPortsQualified(ctx, tw.IP, w2Start, meta.EvidenceCutoffAt, guardCfg.AutoBanEnabledAt)
		if err != nil || w2Count < MinDistinctPorts {
			continue
		}
		if guardCfg.AutoBanEnabledAt != nil && (w2Latest.IsZero() || w2Latest.Before(*guardCfg.AutoBanEnabledAt)) {
			continue
		}

		addr, err := NormalizeExternalIP(tw.IP)
		if err != nil {
			continue
		}

		activeBans, err := m.store.ListIPGuardActiveBans(ctx)
		if err != nil {
			continue
		}
		expiresAt := now.Add(AutoBanDuration)
		desired := make([]DesiredBan, 0, len(activeBans)+1)
		for _, b := range activeBans {
			if parsed, pErr := NormalizeExternalIP(b.IP); pErr == nil {
				desired = append(desired, DesiredBan{IP: parsed, ExpiresAt: b.ExpiresAt})
			}
		}
		desired = append(desired, DesiredBan{IP: addr, ExpiresAt: &expiresAt})

		if err := m.enforcer.Sync(ctx, enfStatus.TargetPorts, desired, now); err != nil {
			m.lastSyncError = err.Error()
			m.refreshKernelStateLocked(ctx)
			m.logger.Warn("ip-guard auto-ban kernel sync failed", "ip", tw.IP, "error", err)
			continue
		}
		syncTS := now
		m.lastSyncAt = &syncTS
		m.lastSyncError = ""
		m.refreshKernelStateLocked(ctx)

		w1S := time.Unix(w1Start, 0).UTC()
		w1E := time.Unix(w1Start+WindowSeconds, 0).UTC()
		w2S := time.Unix(w2Start, 0).UTC()
		w2E := time.Unix(w2Start+WindowSeconds, 0).UTC()
		reason := fmt.Sprintf(
			"连续两个 5 分钟窗口探测关闭端口：窗口 1 命中 %d 个关闭端口，窗口 2 命中 %d 个关闭端口",
			w1Count, w2Count,
		)

		if _, err := m.store.CreateIPGuardBan(ctx, store.IPGuardBanRow{
			IP:                  tw.IP,
			Source:              store.IPGuardBanSourceAuto,
			Status:              store.IPGuardBanStatusActive,
			DurationKey:         Duration1H,
			Reason:              reason,
			CreatedBy:           "system",
			CreatedAt:           now,
			ExpiresAt:           &expiresAt,
			TriggerWindow1Start: &w1S,
			TriggerWindow1End:   &w1E,
			TriggerWindow1Ports: w1Count,
			TriggerWindow2Start: &w2S,
			TriggerWindow2End:   &w2E,
			TriggerWindow2Ports: w2Count,
		}, false, w2Start); err != nil {
			m.logger.Error("ip-guard persist auto-ban failed", "ip", tw.IP, "error", err)
			_ = m.enforcer.Sync(ctx, enfStatus.TargetPorts, desired[:len(desired)-1], now)
			m.refreshKernelStateLocked(ctx)
			continue
		}
		anyTriggered = true
	}

	return anyTriggered
}

func (m *Manager) reconcileLocked(ctx context.Context) error {
	return m.expireAndReconcileLocked(ctx, true)
}

func (m *Manager) expireAndReconcileLocked(ctx context.Context, forceSync bool) error {
	if m.store == nil {
		return nil
	}
	now := m.nowLocked()
	expired, err := m.store.ExpireIPGuardBans(ctx, now)
	if err != nil {
		return err
	}
	if len(expired) > 0 {
		forceSync = true
	}

	enfStatus := m.evaluateEnforcerReadinessLocked(ctx)
	if !enfStatus.Available {
		// Never write to nftables when unconfigured, conflicted, or lacking privileges!
		// Clear stale enforcement cache (read-only verification happens in buildOverviewLocked).
		m.clearKernelStateLocked("")
		return nil
	}

	activeBans, err := m.store.ListIPGuardActiveBans(ctx)
	if err != nil {
		return err
	}

	m.refreshKernelStateLocked(ctx)
	if m.lastReadError != "" && !forceSync {
		// ReadState failed; do not assume InSync or blindly clobber rules on read-only Overview checks.
		return errors.New(m.lastReadError)
	}
	inSync := m.isKernelInSyncLocked(activeBans, enfStatus.TargetPorts)
	if !forceSync && inSync {
		return nil
	}
	// If 0 active bans and table is already verified absent, skip needless write!
	if len(activeBans) == 0 && m.hasKernelState && m.lastReadError == "" && !m.lastKernelState.TablePresent {
		return nil
	}

	desired := make([]DesiredBan, 0, len(activeBans))
	for _, b := range activeBans {
		if parsed, pErr := NormalizeExternalIP(b.IP); pErr == nil {
			desired = append(desired, DesiredBan{IP: parsed, ExpiresAt: b.ExpiresAt})
		}
	}

	if err := m.enforcer.Sync(ctx, enfStatus.TargetPorts, desired, now); err != nil {
		m.lastSyncError = err.Error()
		m.refreshKernelStateLocked(ctx)
		return err
	}
	syncTS := now
	m.lastSyncAt = &syncTS
	m.lastSyncError = ""
	m.refreshKernelStateLocked(ctx)
	return nil
}

func (m *Manager) refreshKernelStateLocked(ctx context.Context) {
	if m.enforcer == nil {
		m.clearKernelStateLocked("防火墙执行器未初始化")
		return
	}
	st, err := m.enforcer.ReadState(ctx)
	if err != nil {
		m.clearKernelStateLocked(err.Error())
		return
	}
	if st.BlockedIPs == nil {
		st.BlockedIPs = make(map[string]bool)
	}
	m.lastKernelState = st
	m.hasKernelState = true
	m.lastReadError = ""
}

func (m *Manager) isKernelInSyncLocked(activeBans []store.IPGuardBanRow, targetPorts []int) bool {
	if !m.hasKernelState || m.lastReadError != "" {
		return false
	}
	if len(activeBans) == 0 {
		// Strictly require the dedicated table to be absent when no active bans exist.
		return !m.lastKernelState.TablePresent
	}
	// Strictly verify table, chain hook/policy, loopback & established accept guards, v4/v6 sets,
	// zero unexpected drop rules, AND exact match of V4RulePorts & V6RulePorts against targetPorts.
	if !KernelRulesValidForPorts(m.lastKernelState, targetPorts) {
		return false
	}
	if len(m.lastKernelState.BlockedIPs) != len(activeBans) {
		return false
	}
	for _, b := range activeBans {
		if !m.lastKernelState.BlockedIPs[b.IP] {
			return false
		}
	}
	return true
}

// verifyKernelStateForStatusLocked performs a strictly read-only ReadState and populates
// KernelTablePresent, KernelActiveCount, InSync, ResidualTable, KernelVerifyState, and LastReadError.
// Never writes to nftables!
func (m *Manager) verifyKernelStateForStatusLocked(ctx context.Context, enfStatus *EnforcerStatusDTO, activeBans []store.IPGuardBanRow) {
	if activeBans == nil && m.store != nil {
		activeBans, _ = m.store.ListIPGuardActiveBans(ctx)
	}
	enfStatus.DBActiveCount = len(activeBans)

	if enfStatus.Available {
		m.refreshKernelStateLocked(ctx)
		enfStatus.LastReadError = m.lastReadError
		if m.lastReadError != "" || !m.hasKernelState {
			enfStatus.KernelTablePresent = false
			enfStatus.KernelActiveCount = 0
			enfStatus.InSync = false
			enfStatus.KernelVerifyState = KernelVerifyUnverified
			return
		}
		enfStatus.KernelTablePresent = m.lastKernelState.TablePresent
		enfStatus.KernelActiveCount = len(m.lastKernelState.BlockedIPs)
		if m.isKernelInSyncLocked(activeBans, enfStatus.TargetPorts) {
			enfStatus.InSync = true
			enfStatus.KernelVerifyState = KernelVerifyVerified
		} else {
			enfStatus.InSync = false
			enfStatus.KernelVerifyState = KernelVerifyMismatch
		}
		return
	}

	// Enforcer is unavailable (unconfigured, port conflict, or probe failed):
	// clear stale enforcement assumptions first, then attempt a READ-ONLY check for residual table.
	m.clearKernelStateLocked("")
	enfStatus.InSync = false
	enfStatus.KernelVerifyState = KernelVerifyUnavailable

	if m.enforcer == nil {
		return
	}
	st, err := m.enforcer.ReadState(ctx)
	if err != nil {
		m.lastReadError = err.Error()
		enfStatus.LastReadError = err.Error()
		if len(activeBans) > 0 {
			enfStatus.KernelVerifyState = KernelVerifyUnverified
		}
		return
	}
	if st.BlockedIPs == nil {
		st.BlockedIPs = make(map[string]bool)
	}
	m.lastKernelState = st
	m.hasKernelState = true
	m.lastReadError = ""
	enfStatus.KernelTablePresent = st.TablePresent
	enfStatus.KernelActiveCount = len(st.BlockedIPs)

	if st.TablePresent {
		enfStatus.ResidualTable = true
		enfStatus.KernelVerifyState = KernelVerifyResidual
		residualMsg := fmt.Sprintf(
			"检测到内核仍残留专表 %s %s（含 %d 个 IP），因当前已禁止自动写入请手动执行 sudo nft delete table %s %s 清理",
			TableFamily, TableName, len(st.BlockedIPs), TableFamily, TableName,
		)
		if enfStatus.Error != "" {
			enfStatus.Error = enfStatus.Error + "；" + residualMsg
		} else {
			enfStatus.Error = residualMsg
		}
	}
}

type protectedPortInfo struct {
	ports   []int
	reasons map[int]string
}

func (m *Manager) computeProtectedPortsLocked(ctx context.Context) protectedPortInfo {
	reasons := make(map[int]string)
	add := func(port int, label string) {
		if port < 1 || port > 65535 {
			return
		}
		if prev, ok := reasons[port]; ok {
			if !strings.Contains(prev, label) {
				reasons[port] = prev + " / " + label
			}
			return
		}
		reasons[port] = label
	}

	add(22, "SSH")
	for _, p := range m.cfg.IPGuardSSHPorts {
		add(p, "SSH")
	}
	add(443, "CF 回源 443")

	if p := parsePortFromListenAddr(m.cfg.ListenAddr); p > 0 {
		add(p, "门户监听端口")
	}

	if p := parsePortFromURL(m.cfg.XUIBaseURL); p > 0 {
		add(p, "3x-ui 面板端口")
	}
	if m.store != nil {
		if settings, err := m.store.GetSiteSettings(ctx); err == nil {
			if p := parsePortFromURL(settings.XUI.BaseURL); p > 0 {
				add(p, "3x-ui 面板端口")
			}
		}
	}

	for _, p := range m.cfg.IPGuardProtectedPorts {
		add(p, "受保护入口")
	}

	ports := make([]int, 0, len(reasons))
	for p := range reasons {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	return protectedPortInfo{ports: ports, reasons: reasons}
}

func (m *Manager) buildExcludedPortSetFromListeningLocked(ctx context.Context, listeningPorts map[int]bool) map[int]bool {
	excluded := make(map[int]bool)
	prot := m.computeProtectedPortsLocked(ctx)
	for _, p := range prot.ports {
		excluded[p] = true
	}
	for _, p := range m.cfg.IPGuardTargetPorts {
		if p >= 1 && p <= 65535 {
			excluded[p] = true
		}
	}
	for p, ok := range listeningPorts {
		if ok && p >= 1 && p <= 65535 {
			excluded[p] = true
		}
	}
	return excluded
}

func (m *Manager) evaluateEnforcerReadinessLocked(ctx context.Context) EnforcerStatusDTO {
	prot := m.computeProtectedPortsLocked(ctx)
	backend := "none"
	if m.enforcer != nil {
		backend = m.enforcer.Name()
	}

	status := EnforcerStatusDTO{
		Backend:           backend,
		TableName:         TableFamily + " " + TableName,
		TargetPorts:       append([]int(nil), m.cfg.IPGuardTargetPorts...),
		ProtectedPorts:    prot.ports,
		KernelVerifyState: KernelVerifyUnavailable,
		LastSyncAt:        m.lastSyncAt,
		LastSyncError:     m.lastSyncError,
	}
	if status.TargetPorts == nil {
		status.TargetPorts = []int{}
	}

	var invalidPortParts []string
	if len(m.cfg.IPGuardInvalidTargetPorts) > 0 {
		invalidPortParts = append(invalidPortParts, "目标端口 PORTAL_IP_GUARD_TARGET_PORTS："+strings.Join(m.cfg.IPGuardInvalidTargetPorts, ", "))
	}
	if len(m.cfg.IPGuardInvalidSSHPorts) > 0 {
		invalidPortParts = append(invalidPortParts, "SSH 端口 PORTAL_IP_GUARD_SSH_PORTS："+strings.Join(m.cfg.IPGuardInvalidSSHPorts, ", "))
	}
	if len(m.cfg.IPGuardInvalidProtectedPorts) > 0 {
		invalidPortParts = append(invalidPortParts, "额外受保护端口 PORTAL_IP_GUARD_PROTECTED_PORTS："+strings.Join(m.cfg.IPGuardInvalidProtectedPorts, ", "))
	}
	if len(invalidPortParts) > 0 {
		status.ConfigConflict = true
		status.ConflictDetails = append(status.ConflictDetails, invalidPortParts...)
		status.Error = fmt.Sprintf("端口配置含非法值（%s），请使用 1-65535 的逗号分隔端口号（如 8443 或 22,22222），已禁止写入 nftables", strings.Join(invalidPortParts, "；"))
		return status
	}

	if len(status.TargetPorts) == 0 {
		status.Error = "未配置直连业务 TCP 目标端口（PORTAL_IP_GUARD_TARGET_PORTS），已禁止写入 nftables"
		return status
	}

	for _, tp := range status.TargetPorts {
		if reason, conflict := prot.reasons[tp]; conflict {
			status.ConfigConflict = true
			status.ConflictPorts = append(status.ConflictPorts, tp)
			status.ConflictDetails = append(status.ConflictDetails, fmt.Sprintf("%d（%s）", tp, reason))
		}
	}
	if status.ConfigConflict {
		status.Error = fmt.Sprintf("目标业务端口与受保护入口冲突：%s，已禁止写入 nftables", strings.Join(status.ConflictDetails, "、"))
		return status
	}

	if m.enforcer == nil {
		status.Error = "防火墙执行器未初始化"
		return status
	}
	if err := m.enforcer.Probe(ctx); err != nil {
		status.Error = err.Error()
		return status
	}

	status.Available = true
	return status
}

func (m *Manager) buildAnomalyDTOsLocked(ctx context.Context, anomalies []store.IPGuardAnomalyRow, activeBans []store.IPGuardBanRow) ([]AnomalyDTO, error) {
	activeByIP := make(map[string]store.IPGuardBanRow, len(activeBans))
	for _, b := range activeBans {
		activeByIP[b.IP] = b
	}
	ips := make([]string, len(anomalies))
	for i, a := range anomalies {
		ips[i] = a.IP
	}
	banCountByIP, err := m.store.CountIPGuardBansByIPs(ctx, ips)
	if err != nil {
		return nil, err
	}

	out := make([]AnomalyDTO, 0, len(anomalies))
	for _, a := range anomalies {
		st := "observed"
		var activeBanID int64
		var activeBanSource string
		if ab, ok := activeByIP[a.IP]; ok {
			st = "banned"
			activeBanID = ab.ID
			activeBanSource = ab.Source
		} else if a.Suspicious {
			st = "suspicious"
		}
		topPorts := a.TopPorts
		if topPorts == nil {
			topPorts = []store.IPGuardAnomalyPort{}
		}
		out = append(out, AnomalyDTO{
			IP:                a.IP,
			Status:            st,
			FirstSeenAt:       a.FirstSeenAt,
			LastSeenAt:        a.LastSeenAt,
			HitCount:          a.HitCount,
			DistinctPortCount: a.DistinctPortCount,
			Suspicious:        a.Suspicious,
			LastSuspiciousAt:  a.LastSuspiciousAt,
			TopPorts:          topPorts,
			ActiveBanID:       activeBanID,
			ActiveBanSource:   activeBanSource,
			BanCount:          banCountByIP[a.IP],
		})
	}
	return out, nil
}

func (m *Manager) buildOverviewLocked(ctx context.Context) (OverviewResponse, error) {
	now := m.nowLocked()
	guardCfg, err := m.store.GetIPGuardConfig(ctx)
	if err != nil {
		return OverviewResponse{}, err
	}

	listeningPorts, _ := m.probeListeningPortsLocked()
	enfStatus := m.evaluateEnforcerReadinessLocked(ctx)

	activeCount, historyCount, anomalyTotal, err := m.store.CountIPGuardTotals(ctx)
	if err != nil {
		return OverviewResponse{}, err
	}

	// ALWAYS fetch ALL active bans (no 200 cap!) so every active ban can be seen and unbanned.
	activeBans, err := m.store.ListIPGuardActiveBans(ctx)
	if err != nil {
		return OverviewResponse{}, err
	}
	historyBans, _, err := m.store.ListIPGuardBansPage(ctx, "history", DefaultHistoryPage, 0, "")
	if err != nil {
		return OverviewResponse{}, err
	}
	anomalies, _, err := m.store.ListIPGuardAnomaliesPage(ctx, DefaultAnomalyPage, 0, "")
	if err != nil {
		return OverviewResponse{}, err
	}

	// Strictly verify live kernel state (read-only) & clear stale judgments on failure.
	m.verifyKernelStateForStatusLocked(ctx, &enfStatus, activeBans)

	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.Add(24 * time.Hour)

	todaySuspicious, err := m.store.CountIPGuardTodaySuspiciousIPs(ctx, dayStart.Unix(), dayEnd.Unix(), MinDistinctPorts)
	if err != nil {
		return OverviewResponse{}, err
	}
	todayAutoBans, err := m.store.CountIPGuardTodayAutoBans(ctx, dayStart, dayEnd)
	if err != nil {
		return OverviewResponse{}, err
	}

	banDTOs := make([]BanDTO, 0, len(activeBans)+len(historyBans))
	for _, b := range activeBans {
		banDTOs = append(banDTOs, m.toBanDTO(b, now, enfStatus.Available, enfStatus.TargetPorts))
	}
	for _, b := range historyBans {
		banDTOs = append(banDTOs, m.toBanDTO(b, now, enfStatus.Available, enfStatus.TargetPorts))
	}

	anomalyDTOs, err := m.buildAnomalyDTOsLocked(ctx, anomalies, activeBans)
	if err != nil {
		return OverviewResponse{}, err
	}

	excludedSet := m.buildExcludedPortSetFromListeningLocked(ctx, listeningPorts)
	excludedPorts := make([]int, 0, len(excludedSet))
	for p := range excludedSet {
		excludedPorts = append(excludedPorts, p)
	}
	sort.Ints(excludedPorts)

	logStatus := LogSourceStatusDTO{
		Configured:   m.tailer != nil,
		Available:    m.logAvailable,
		Error:        m.logError,
		LastScanAt:   m.lastScanAt,
		LastEventAt:  m.lastEventAt,
		TotalParsed:  m.totalParsed,
		TotalIgnored: m.totalIgnored,
	}
	if m.tailer != nil {
		logStatus.Path = m.tailer.Path()
	}

	return OverviewResponse{
		Summary: SummaryDTO{
			TodaySuspiciousCount: todaySuspicious,
			ActiveBanCount:       activeCount,
			TodayAutoBanCount:    todayAutoBans,
			AnomalyCount:         anomalyTotal,
			HistoryBanCount:      historyCount,
		},
		Config: ConfigDTO{
			AutoBanEnabled:         guardCfg.AutoBanEnabled,
			AutoBanEnabledAt:       guardCfg.AutoBanEnabledAt,
			AutoBanEffective:       guardCfg.AutoBanEnabled && logStatus.Available && m.listeningPortsOK && enfStatus.Available,
			WindowSeconds:          WindowSeconds,
			MinDistinctPorts:       MinDistinctPorts,
			ConsecutiveWindows:     ConsecutiveWindows,
			AutoBanDurationSeconds: int(AutoBanDuration.Seconds()),
			AnomalyRetentionDays:   AnomalyRetentionDays,
		},
		Status: StatusDTO{
			LogSource:               logStatus,
			Enforcer:                enfStatus,
			ListeningPortsAvailable: m.listeningPortsOK,
			ListeningPortsError:     m.listeningPortsErr,
			ExcludedPorts:           excludedPorts,
		},
		Anomalies:        anomalyDTOs,
		Bans:             banDTOs,
		HasMoreHistory:   len(historyBans) < historyCount,
		HasMoreAnomalies: len(anomalyDTOs) < anomalyTotal,
		ServerTime:       now,
	}, nil
}

func (m *Manager) toBanDTO(b store.IPGuardBanRow, now time.Time, enfAvailable bool, targetPorts []int) BanDTO {
	dto := BanDTO{
		ID:                  b.ID,
		IP:                  b.IP,
		Source:              b.Source,
		Status:              b.Status,
		DurationKey:         b.DurationKey,
		Reason:              b.Reason,
		CreatedBy:           b.CreatedBy,
		CreatedAt:           b.CreatedAt,
		ExpiresAt:           b.ExpiresAt,
		EndedAt:             b.EndedAt,
		UnbannedBy:          b.UnbannedBy,
		UnbannedAt:          b.UnbannedAt,
		TriggerWindow1Start: b.TriggerWindow1Start,
		TriggerWindow1End:   b.TriggerWindow1End,
		TriggerWindow1Ports: b.TriggerWindow1Ports,
		TriggerWindow2Start: b.TriggerWindow2Start,
		TriggerWindow2End:   b.TriggerWindow2End,
		TriggerWindow2Ports: b.TriggerWindow2Ports,
	}
	if b.Status == store.IPGuardBanStatusActive {
		if b.ExpiresAt != nil {
			rem := int64(b.ExpiresAt.UTC().Sub(now.UTC()).Seconds())
			if rem < 0 {
				rem = 0
			}
			dto.RemainingSeconds = &rem
		}
		if enfAvailable && m.hasKernelState && m.lastReadError == "" && IsIPEnforcedInKernel(m.lastKernelState, b.IP, targetPorts) {
			dto.KernelEnforced = true
		}
	}
	return dto
}

func parsePortFromListenAddr(addr string) int {
	s := strings.TrimSpace(addr)
	if s == "" {
		return 0
	}
	if _, portStr, err := net.SplitHostPort(s); err == nil {
		if p, pErr := strconv.Atoi(portStr); pErr == nil && p >= 1 && p <= 65535 {
			return p
		}
	}
	return 0
}

func parsePortFromURL(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return 0
	}
	if portStr := u.Port(); portStr != "" {
		if p, pErr := strconv.Atoi(portStr); pErr == nil && p >= 1 && p <= 65535 {
			return p
		}
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return 80
	case "https":
		return 443
	default:
		return 0
	}
}

func intSlicesEqual(a, b []int) bool {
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
