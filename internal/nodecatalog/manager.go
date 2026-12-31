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
	Name      string                      `json:"name"`
	Mode      string                      `json:"mode"`
	Host      string                      `json:"host"`
	Port      int                         `json:"port"`
	Overrides *model.NodeCatalogOverrides `json:"overrides,omitempty"`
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

type refreshFlight struct {
	done chan struct{}
	err  error
}

// Manager orchestrates reusable node catalog configs, the shared CF address pool,
// safe HTTPS remote refreshes, lossless legacy bootstrap, and plan binding materialization.
type Manager struct {
	store              *store.Store
	logger             *slog.Logger
	httpClient         *http.Client
	nowFunc            func() time.Time
	minRefreshInterval time.Duration
	onChanged          func()

	mu                   sync.RWMutex
	client               *http.Client
	bootstrapMu          sync.Mutex
	flightMu             sync.Mutex
	inFlight             *refreshFlight
	lastManualRefreshAt  time.Time
	lastAutoRefreshTryAt time.Time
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

// Run runs the optional background CF pool auto-refresh loop (off by default).
func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(defaultAutoPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.refreshIfDue(ctx)
		}
	}
}

func (m *Manager) refreshIfDue(ctx context.Context) {
	if m.store == nil {
		return
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil || !pool.AutoRefresh || strings.TrimSpace(pool.SourceURL) == "" {
		return
	}
	interval := time.Duration(pool.IntervalHours) * time.Hour
	if interval < time.Hour {
		interval = time.Duration(model.DefaultCFPoolIntervalHours) * time.Hour
	}
	now := m.now()
	if pool.LastSuccessAt != nil && now.Sub(*pool.LastSuccessAt) < interval {
		return
	}
	m.flightMu.Lock()
	if !m.lastAutoRefreshTryAt.IsZero() && now.Sub(m.lastAutoRefreshTryAt) < defaultAutoErrorBackoff {
		m.flightMu.Unlock()
		return
	}
	m.lastAutoRefreshTryAt = now
	m.flightMu.Unlock()

	if _, err := m.RefreshCFPool(ctx, false, nil); err != nil && ctx.Err() == nil {
		m.logger.Warn("periodic cf pool refresh failed", "error", err)
	}
}

// EnsureBootstrapped runs lossless legacy extraction at most once when catalog & pool are still empty.
func (m *Manager) EnsureBootstrapped(ctx context.Context, inbounds []xui.Inbound, settings model.SiteSettings) (MigrationReport, error) {
	m.bootstrapMu.Lock()
	defer m.bootstrapMu.Unlock()
	return BootstrapFromLegacy(ctx, m.store, inbounds, settings)
}

// GetSnapshot returns the current NodeCatalogSnapshot, running one-time lossless legacy bootstrap first if needed.
func (m *Manager) GetSnapshot(ctx context.Context, inbounds []xui.Inbound, inboundsKnown bool, settings model.SiteSettings) (CatalogSnapshot, error) {
	if inboundsKnown && len(inbounds) > 0 {
		if _, err := m.EnsureBootstrapped(ctx, inbounds, settings); err != nil {
			return CatalogSnapshot{}, err
		}
	}
	catalog, err := m.store.GetNodeCatalog(ctx)
	if err != nil {
		return CatalogSnapshot{}, err
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return CatalogSnapshot{}, err
	}
	plans, err := m.store.ListPlans(ctx)
	if err != nil {
		return CatalogSnapshot{}, err
	}
	return BuildSnapshot(inbounds, inboundsKnown, catalog, pool, plans), nil
}

// UpsertNode validates and persists one inbound's reusable public node configuration, then refreshes
// materialized bindings on all plans referencing that inbound (never resetting user identities).
func (m *Manager) UpsertNode(ctx context.Context, inboundID int, req UpsertNodeRequest, inbounds []xui.Inbound) (NodeView, PoolView, error) {
	if inboundID <= 0 {
		return NodeView{}, PoolView{}, errors.New("无效的入站 ID")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if !model.IsValidNodeMode(mode) {
		return NodeView{}, PoolView{}, errors.New("节点模式仅支持 direct、cf_domain、cf_pool 或 unconfigured")
	}

	catalog, err := m.store.GetNodeCatalog(ctx)
	if err != nil {
		return NodeView{}, PoolView{}, err
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return NodeView{}, PoolView{}, err
	}
	plans, err := m.store.ListPlans(ctx)
	if err != nil {
		return NodeView{}, PoolView{}, err
	}

	inMap := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = in
	}

	if mode == model.NodeModeUnconfigured {
		var refNames []string
		for _, p := range plans {
			for _, nid := range p.NodeIDs {
				if nid == inboundID {
					refNames = append(refNames, p.Name)
					break
				}
			}
		}
		if len(refNames) > 0 {
			return NodeView{}, PoolView{}, fmt.Errorf("%w: 入站 #%d 正被套餐 %s 引用，请先从套餐取消选择后再取消配置", ErrPoolReferenced, inboundID, strings.Join(refNames, "、"))
		}
		delete(catalog.Entries, inboundID)
		if err := m.store.SaveNodeCatalog(ctx, catalog); err != nil {
			return NodeView{}, PoolView{}, err
		}
		_ = m.store.MarkNodeCatalogBootstrapped(ctx)
		var inPtr *xui.Inbound
		if in, ok := inMap[inboundID]; ok {
			cp := in
			inPtr = &cp
		}
		m.notifyChanged()
		return EvaluateNode(inPtr, nil, pool, 0), BuildPoolView(pool, catalog, plans, inbounds, true), nil
	}

	in, exists := inMap[inboundID]
	if !exists {
		return NodeView{}, PoolView{}, fmt.Errorf("%w: 3x-ui 中不存在入站 #%d", store.ErrNotFound, inboundID)
	}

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
		UpdatedAt: m.now(),
	}
	// Preserve legacy per-address remarks if staying in cf_pool with the same node name.
	if prev, ok := catalog.Entries[inboundID]; ok && prev.Mode == model.NodeModeCFPool && mode == model.NodeModeCFPool {
		trimmedName := strings.TrimSpace(req.Name)
		if trimmedName == "" || trimmedName == prev.Name {
			cand.AddressRemarks = copyStringMap(prev.AddressRemarks)
		}
	}

	normalized, err := ValidateAndNormalizeEntry(in, cand)
	if err != nil {
		return NodeView{}, PoolView{}, err
	}

	catalog.Entries[inboundID] = normalized
	if err := m.store.SaveNodeCatalog(ctx, catalog); err != nil {
		return NodeView{}, PoolView{}, err
	}
	_ = m.store.MarkNodeCatalogBootstrapped(ctx)

	if err := m.RefreshReferencingPlans(ctx, inbounds); err != nil {
		m.logger.Warn("refresh plans after node catalog update failed", "inbound_id", inboundID, "error", err)
	}

	plans, _ = m.store.ListPlans(ctx)
	refCount := 0
	for _, p := range plans {
		for _, nid := range p.NodeIDs {
			if nid == inboundID {
				refCount++
				break
			}
		}
	}

	m.notifyChanged()
	return EvaluateNode(&in, &normalized, pool, refCount), BuildPoolView(pool, catalog, plans, inbounds, true), nil
}

// UpdateCFPool validates and saves the shared CF address pool, preserving remote/manual separation,
// blocking empty pool updates while referenced, and refreshing referencing plans' bindings.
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

	existing, err := m.store.GetCFPool(ctx)
	if err != nil {
		return PoolView{}, err
	}
	catalog, err := m.store.GetNodeCatalog(ctx)
	if err != nil {
		return PoolView{}, err
	}
	plans, err := m.store.ListPlans(ctx)
	if err != nil {
		return PoolView{}, err
	}

	// Support optional newline batch text alongside addresses[].
	submittedRaw := append([]string(nil), req.Addresses...)
	if strings.TrimSpace(req.AddressesText) != "" {
		for _, line := range strings.Split(req.AddressesText, "\n") {
			submittedRaw = append(submittedRaw, line)
		}
	}

	next := existing
	next.SourceURL = sourceURL
	next.AutoRefresh = req.AutoRefresh
	next.IntervalHours = interval
	if sourceURL == "" {
		next.LastError = ""
	}

	if req.ManualAddresses != nil {
		manualClean, err := NormalizeManualCFAddresses(*req.ManualAddresses)
		if err != nil {
			return PoolView{}, err
		}
		next.ManualAddresses = manualClean
		if sourceURL == "" {
			next.RemoteAddresses = []string{}
		}
	} else {
		submittedClean, err := NormalizeManualCFAddresses(submittedRaw)
		if err != nil {
			return PoolView{}, err
		}
		if sourceURL == "" {
			next.ManualAddresses = submittedClean
			next.RemoteAddresses = []string{}
		} else if len(existing.RemoteAddresses) == 0 {
			next.ManualAddresses = submittedClean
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

	if len(next.EffectiveAddresses()) > model.MaxCFPoolAddresses {
		return PoolView{}, ErrTooManyAddresses
	}

	nodeRefCount, planRefCount := CountPoolReferences(catalog, plans, inbounds, inboundsKnown)
	if len(next.EffectiveAddresses()) == 0 && (nodeRefCount > 0 || planRefCount > 0) {
		return PoolView{}, fmt.Errorf("%w（正被 %d 个节点配置引用，请先切换节点模式后再清空）", ErrPoolReferenced, nodeRefCount)
	}

	if err := m.store.SaveCFPool(ctx, next); err != nil {
		return PoolView{}, err
	}
	_ = m.store.MarkNodeCatalogBootstrapped(ctx)

	if inboundsKnown {
		if err := m.RefreshReferencingPlans(ctx, inbounds); err != nil {
			m.logger.Warn("refresh plans after cf pool update failed", "error", err)
		}
	} else {
		_ = m.RefreshReferencingPlans(ctx, nil)
	}

	plans, _ = m.store.ListPlans(ctx)
	m.notifyChanged()
	return BuildPoolView(next, catalog, plans, inbounds, inboundsKnown), nil
}

// RefreshCFPool fetches preferred CF addresses from pool.SourceURL using the safe HTTPS client.
// Manual addresses are always preserved, and any failure/empty/non-compliant response keeps the
// last good remote addresses untouched while recording a sanitized last_error.
func (m *Manager) RefreshCFPool(ctx context.Context, manual bool, inbounds []xui.Inbound) (PoolView, error) {
	if m.store == nil {
		return PoolView{}, errors.New("store not configured")
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return PoolView{}, err
	}
	catalog, _ := m.store.GetNodeCatalog(ctx)
	plans, _ := m.store.ListPlans(ctx)
	inboundsKnown := inbounds != nil

	if strings.TrimSpace(pool.SourceURL) == "" {
		return BuildPoolView(pool, catalog, plans, inbounds, inboundsKnown), fmt.Errorf("%w: 尚未配置 CF 地址池远端来源地址", ErrInvalidSourceURL)
	}
	if err := ValidateCFPoolSourceURL(pool.SourceURL); err != nil {
		pool.LastError = err.Error()
		_ = m.store.SaveCFPool(ctx, pool)
		return BuildPoolView(pool, catalog, plans, inbounds, inboundsKnown), err
	}

	// Singleflight + manual cooldown rate limiting.
	m.flightMu.Lock()
	if existing := m.inFlight; existing != nil {
		m.flightMu.Unlock()
		select {
		case <-existing.done:
			freshPool, _ := m.store.GetCFPool(ctx)
			freshPlans, _ := m.store.ListPlans(ctx)
			return BuildPoolView(freshPool, catalog, freshPlans, inbounds, inboundsKnown), existing.err
		case <-ctx.Done():
			return BuildPoolView(pool, catalog, plans, inbounds, inboundsKnown), ctx.Err()
		}
	}
	if manual {
		m.mu.RLock()
		minGap := m.minRefreshInterval
		m.mu.RUnlock()
		now := m.now()
		if minGap > 0 && !m.lastManualRefreshAt.IsZero() {
			if elapsed := now.Sub(m.lastManualRefreshAt); elapsed < minGap {
				waitSec := int((minGap - elapsed + time.Second - 1) / time.Second)
				if waitSec < 1 {
					waitSec = 1
				}
				m.flightMu.Unlock()
				return BuildPoolView(pool, catalog, plans, inbounds, inboundsKnown), fmt.Errorf("%w（请 %d 秒后再试）", ErrRateLimited, waitSec)
			}
		}
		m.lastManualRefreshAt = now
	}
	flight := &refreshFlight{done: make(chan struct{})}
	m.inFlight = flight
	m.flightMu.Unlock()

	refreshErr := m.doRefreshCFPool(ctx, inbounds)
	flight.err = refreshErr
	close(flight.done)

	m.flightMu.Lock()
	m.inFlight = nil
	m.flightMu.Unlock()

	freshPool, _ := m.store.GetCFPool(ctx)
	freshCatalog, _ := m.store.GetNodeCatalog(ctx)
	freshPlans, _ := m.store.ListPlans(ctx)
	return BuildPoolView(freshPool, freshCatalog, freshPlans, inbounds, inboundsKnown), refreshErr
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

func (m *Manager) doRefreshCFPool(ctx context.Context, inbounds []xui.Inbound) error {
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return err
	}
	rawURL := strings.TrimSpace(pool.SourceURL)
	if err := ValidateCFPoolSourceURL(rawURL); err != nil {
		pool.LastError = err.Error()
		_ = m.store.SaveCFPool(ctx, pool)
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		msg := "构造远端请求失败，已保留上次可用版本"
		pool.LastError = msg
		_ = m.store.SaveCFPool(ctx, pool)
		return errors.New(msg)
	}
	req.Header.Set("User-Agent", "3x-ui-portal-cf-pool-sync/1.0")
	req.Header.Set("Accept", "text/plain, text/csv;q=0.5, */*;q=0.1")

	resp, err := m.getHTTPClient().Do(req)
	if err != nil {
		safeErr := wrapSanitizedFetchError(err)
		pool.LastError = safeErr.Error()
		_ = m.store.SaveCFPool(ctx, pool)
		return safeErr
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("远端来源返回 HTTP %d，已保留上次可用版本", resp.StatusCode)
		pool.LastError = msg
		_ = m.store.SaveCFPool(ctx, pool)
		return errors.New(msg)
	}

	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, MaxCFPoolFetchBytes+1))
	if err != nil {
		msg := "读取远端响应失败，已保留上次可用版本"
		pool.LastError = msg
		_ = m.store.SaveCFPool(ctx, pool)
		return errors.New(msg)
	}
	if len(rawBytes) > MaxCFPoolFetchBytes {
		pool.LastError = ErrResponseTooLarge.Error()
		_ = m.store.SaveCFPool(ctx, pool)
		return ErrResponseTooLarge
	}

	parsedAddrs, err := ParseRemoteCFAddresses(rawBytes)
	if err != nil {
		pool.LastError = err.Error()
		_ = m.store.SaveCFPool(ctx, pool)
		return err
	}

	// Verify combined manual + remote count stays within safe cap.
	candidate := pool
	candidate.RemoteAddresses = parsedAddrs
	if len(candidate.EffectiveAddresses()) > model.MaxCFPoolAddresses {
		msg := fmt.Sprintf("合并手动项与远端项后超过 %d 条上限，已保留上次可用版本", model.MaxCFPoolAddresses)
		pool.LastError = msg
		_ = m.store.SaveCFPool(ctx, pool)
		return fmt.Errorf("%w: %s", ErrTooManyAddresses, msg)
	}

	now := m.now()
	pool.RemoteAddresses = parsedAddrs
	pool.LastSuccessAt = &now
	pool.LastError = ""
	if err := m.store.SaveCFPool(ctx, pool); err != nil {
		return err
	}
	_ = m.store.MarkNodeCatalogBootstrapped(ctx)

	if err := m.RefreshReferencingPlans(ctx, inbounds); err != nil {
		m.logger.Warn("refresh plans after cf pool fetch failed", "error", err)
	}
	m.notifyChanged()
	return nil
}

// RefreshReferencingPlans re-materializes inbound_bindings_json for all plans referencing node_ids.
// It never modifies user credentials, UUIDs, sub_tokens, or 3x-ui clients.
func (m *Manager) RefreshReferencingPlans(ctx context.Context, inbounds []xui.Inbound) error {
	if m.store == nil {
		return nil
	}
	plans, err := m.store.ListPlans(ctx)
	if err != nil {
		return err
	}
	hasNodePlans := false
	for _, p := range plans {
		if len(p.NodeIDs) > 0 {
			hasNodePlans = true
			break
		}
	}
	if !hasNodePlans {
		return nil
	}

	if inbounds == nil {
		settings, err := m.store.GetSiteSettings(ctx)
		if err != nil || strings.TrimSpace(settings.XUI.BaseURL) == "" {
			return nil
		}
		cli, err := xui.NewClient(settings.XUI)
		if err != nil {
			return nil
		}
		fetched, err := cli.ListInbounds(ctx)
		if err != nil {
			return err
		}
		inbounds = fetched
	}

	catalog, err := m.store.GetNodeCatalog(ctx)
	if err != nil {
		return err
	}
	pool, err := m.store.GetCFPool(ctx)
	if err != nil {
		return err
	}

	for _, p := range plans {
		if len(p.NodeIDs) == 0 {
			continue
		}
		expanded, err := ExpandPlanNodes(p.NodeIDs, catalog, pool, inbounds, false)
		if err != nil {
			continue
		}
		if err := m.store.UpdatePlanNodeBindings(ctx, p.ID, p.NodeIDs, expanded); err != nil {
			return err
		}
	}
	return nil
}
