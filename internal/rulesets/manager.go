package rulesets

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
)

const (
	MaxRulesetBytes    = 16 << 20 // 16 MiB
	defaultHTTPTimeout = 30 * time.Second
	maxRedirects       = 5
	metaFileName       = "meta.json"
)

var (
	ErrInvalidRuleset = errors.New("不支持的规则集名称")
	ErrInvalidContent = errors.New("规则集内容无效或疑似错误页面")
	ErrTooLarge       = errors.New("规则集文件超过 16 MiB 限制")
	ErrSSRFBlocked    = errors.New("上游地址被安全策略拦截（禁止内网/回环/保留地址）")
	ErrNotReady       = errors.New("规则集尚未缓存")
)

var canonicalBehaviors = map[string]string{
	"private": "domain",
	"direct":  "domain",
	"proxy":   "domain",
	"cncidr":  "ipcidr",
	"lancidr": "ipcidr",
}

// IsValidName reports whether name conforms to the safe ruleset naming rule (^[a-z0-9][a-z0-9_-]{0,31}$).
func IsValidName(name string) bool {
	return model.IsValidClashRulesetName(strings.ToLower(strings.TrimSpace(name)))
}

// BehaviorFor returns the default Clash rule-provider behavior ("domain" or "ipcidr") for a canonical name.
func BehaviorFor(name string) (string, bool) {
	b, ok := canonicalBehaviors[strings.ToLower(strings.TrimSpace(name))]
	return b, ok
}

// RulesetStatus describes the configuration and runtime cache status of one ruleset.
type RulesetStatus struct {
	Name        string     `json:"name"`
	Behavior    string     `json:"behavior"`
	Target      string     `json:"target"`
	UpstreamURL string     `json:"upstream_url"`
	Source      string     `json:"source"`
	Enabled     bool       `json:"enabled"`
	Ready       bool       `json:"ready"`
	LastSyncAt  *time.Time `json:"last_sync_at"`
	LastError   string     `json:"last_error"`
	RuleCount   int        `json:"rule_count"`
	SizeBytes   int64      `json:"size_bytes"`
	ETag        string     `json:"etag"`
	PublicURL   string     `json:"public_url,omitempty"`
}

// SyncSummary captures the result of a batch ruleset sync.
type SyncSummary struct {
	Synced  []string          `json:"synced"`
	Skipped []string          `json:"skipped"`
	Failed  map[string]string `json:"failed,omitempty"`
}

// FilePayload holds a cached ruleset file ready to be served over HTTP.
type FilePayload struct {
	Content   []byte
	ETag      string
	ModTime   time.Time
	SizeBytes int64
}

type rulesetMeta struct {
	LastSyncAt *time.Time `json:"last_sync_at,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	RuleCount  int        `json:"rule_count"`
	SizeBytes  int64      `json:"size_bytes"`
	ETag       string     `json:"etag,omitempty"`
}

type syncFlight struct {
	done chan struct{}
	err  error
}

// Manager manages local caching, periodic/manual synchronization, upload overrides,
// and read-only HTTP serving of self-hosted Clash rule-providers.
type Manager struct {
	store      *store.Store
	dir        string
	logger     *slog.Logger
	httpClient *http.Client
	nowFunc    func() time.Time

	mu     sync.RWMutex
	meta   map[string]rulesetMeta
	client *http.Client

	flightMu sync.Mutex
	inFlight map[string]*syncFlight
}

// New creates a new self-hosted ruleset Manager rooted at dir.
func New(st *store.Store, dir string, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	safeClient := NewSafeHTTPClient(defaultHTTPTimeout)
	m := &Manager{
		store:      st,
		dir:        dir,
		logger:     logger,
		httpClient: safeClient,
		client:     safeClient,
		nowFunc:    func() time.Time { return time.Now().UTC() },
		meta:       make(map[string]rulesetMeta),
		inFlight:   make(map[string]*syncFlight),
	}
	m.loadMetaFromDisk()
	return m
}

// SetHTTPClient overrides the HTTP client used for upstream fetches (primarily for tests).
func (m *Manager) SetHTTPClient(cli *http.Client) {
	if cli == nil {
		return
	}
	m.mu.Lock()
	m.client = cli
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

// Run starts background startup check and periodic ruleset synchronization.
func (m *Manager) Run(ctx context.Context) {
	// Async startup check: populate any missing rulesets without blocking startup.
	go func() {
		if m.store == nil {
			return
		}
		settings, err := m.store.GetSiteSettings(ctx)
		if err != nil || settings.ClashRulesetMode != model.ClashRulesetModeManaged {
			return
		}
		summary, err := m.SyncAll(ctx, true)
		if err != nil && ctx.Err() == nil {
			m.logger.Warn("initial ruleset sync finished with error", "error", err)
		} else if len(summary.Synced) > 0 || len(summary.Failed) > 0 {
			m.logger.Info("initial ruleset sync completed", "synced", len(summary.Synced), "failed", len(summary.Failed))
		}
	}()

	const pollTick = 10 * time.Minute
	ticker := time.NewTicker(pollTick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.syncDueRulesets(ctx)
		}
	}
}

func (m *Manager) syncDueRulesets(ctx context.Context) {
	if m.store == nil {
		return
	}
	settings, err := m.store.GetSiteSettings(ctx)
	if err != nil {
		return
	}
	if settings.ClashRulesetMode != model.ClashRulesetModeManaged || settings.ClashRulesetSyncHours <= 0 {
		return
	}
	maxAge := time.Duration(settings.ClashRulesetSyncHours) * time.Hour
	now := m.now()

	for _, rs := range settings.ClashRulesets {
		if ctx.Err() != nil {
			return
		}
		if !rs.Enabled || rs.Source == model.ClashRulesetSourceUploaded {
			continue
		}
		m.mu.RLock()
		mt := m.meta[rs.Name]
		m.mu.RUnlock()
		hasFile := m.hasFileOnDisk(rs.Name)
		due := !hasFile || mt.LastSyncAt == nil || now.Sub(*mt.LastSyncAt) >= maxAge
		if !due {
			continue
		}
		if _, err := m.SyncOne(ctx, rs.Name); err != nil && ctx.Err() == nil {
			m.logger.Warn("periodic ruleset sync failed", "ruleset", rs.Name, "error", err)
		}
	}
}

// ListStatus returns the merged config + runtime status for all configured rulesets in order.
func (m *Manager) ListStatus(ctx context.Context, publicBaseURL string) ([]RulesetStatus, bool, error) {
	var cfgList []model.ClashRulesetConfig
	if m.store != nil {
		settings, err := m.store.GetSiteSettings(ctx)
		if err != nil {
			return nil, false, err
		}
		cfgList = settings.ClashRulesets
	} else {
		cfgList = model.DefaultClashRulesets()
	}

	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	out := make([]RulesetStatus, 0, len(cfgList))
	enabledCount := 0
	allEnabledReady := true

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, rs := range cfgList {
		mt := m.meta[rs.Name]
		ready := m.hasFileOnDisk(rs.Name)
		if rs.Enabled {
			enabledCount++
			if !ready {
				allEnabledReady = false
			}
		}
		var syncAt *time.Time
		if mt.LastSyncAt != nil {
			cp := *mt.LastSyncAt
			syncAt = &cp
		}
		pubURL := fmt.Sprintf("/clash-rules/%s.txt", rs.Name)
		if base != "" {
			pubURL = base + pubURL
		}
		target := strings.TrimSpace(rs.Target)
		if target == "" {
			target = model.DefaultClashRulesetTarget(rs.Name)
		}
		out = append(out, RulesetStatus{
			Name:        rs.Name,
			Behavior:    rs.Behavior,
			Target:      target,
			UpstreamURL: rs.UpstreamURL,
			Source:      rs.Source,
			Enabled:     rs.Enabled,
			Ready:       ready,
			LastSyncAt:  syncAt,
			LastError:   mt.LastError,
			RuleCount:   mt.RuleCount,
			SizeBytes:   mt.SizeBytes,
			ETag:        mt.ETag,
			PublicURL:   pubURL,
		})
	}
	return out, enabledCount > 0 && allEnabledReady, nil
}

// ReadyProviders returns RuleProviderSpec entries in configured order for every enabled ruleset
// that has a cached file on disk.
func (m *Manager) ReadyProviders(ctx context.Context, publicBaseURL string) []sub.RuleProviderSpec {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if base == "" {
		return nil
	}
	intervalSec := 86400
	cfgList := model.DefaultClashRulesets()
	if m.store != nil {
		if settings, err := m.store.GetSiteSettings(ctx); err == nil {
			cfgList = settings.ClashRulesets
			if settings.ClashRulesetSyncHours > 0 {
				intervalSec = settings.ClashRulesetSyncHours * 3600
			}
		}
	}

	out := make([]sub.RuleProviderSpec, 0, len(cfgList))
	for _, rs := range cfgList {
		if !rs.Enabled || !m.hasFileOnDisk(rs.Name) {
			continue
		}
		target := strings.TrimSpace(rs.Target)
		if target == "" {
			target = model.DefaultClashRulesetTarget(rs.Name)
		}
		out = append(out, sub.RuleProviderSpec{
			Name:     rs.Name,
			Behavior: rs.Behavior,
			Target:   target,
			URL:      fmt.Sprintf("%s/clash-rules/%s.txt", base, rs.Name),
			Interval: intervalSec,
		})
	}
	return out
}

func (m *Manager) lookupConfiguredRuleset(ctx context.Context, name string) (model.ClashRulesetConfig, bool, error) {
	if m.store == nil {
		for _, rs := range model.DefaultClashRulesets() {
			if rs.Name == name {
				return rs, true, nil
			}
		}
		return model.ClashRulesetConfig{}, false, nil
	}
	settings, err := m.store.GetSiteSettings(ctx)
	if err != nil {
		return model.ClashRulesetConfig{}, false, err
	}
	for _, rs := range settings.ClashRulesets {
		if rs.Name == name {
			return rs, true, nil
		}
	}
	return model.ClashRulesetConfig{}, false, nil
}

// ReadFile loads a cached ruleset file for HTTP serving.
func (m *Manager) ReadFile(name string) (FilePayload, error) {
	canonical := strings.ToLower(strings.TrimSpace(name))
	if !IsValidName(canonical) {
		return FilePayload{}, ErrInvalidRuleset
	}
	if _, found, err := m.lookupConfiguredRuleset(context.Background(), canonical); err == nil && !found {
		return FilePayload{}, ErrInvalidRuleset
	}
	path := m.filePath(canonical)
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FilePayload{}, ErrNotReady
		}
		return FilePayload{}, err
	}
	if !info.Mode().IsRegular() {
		return FilePayload{}, ErrNotReady
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return FilePayload{}, err
	}
	etag := computeETag(data)
	return FilePayload{
		Content:   data,
		ETag:      etag,
		ModTime:   info.ModTime().UTC(),
		SizeBytes: int64(len(data)),
	}, nil
}

// DeleteCache removes a ruleset's cached file from disk and purges its metadata.
func (m *Manager) DeleteCache(name string) error {
	canonical := strings.ToLower(strings.TrimSpace(name))
	if !IsValidName(canonical) {
		return ErrInvalidRuleset
	}
	if m.dir != "" {
		if err := os.Remove(m.filePath(canonical)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	m.mu.Lock()
	delete(m.meta, canonical)
	m.saveMetaLocked()
	m.mu.Unlock()
	return nil
}

// PruneOrphanCaches removes cached files and metadata for rulesets no longer present in keep.
func (m *Manager) PruneOrphanCaches(keep []model.ClashRulesetConfig) {
	if m.dir == "" {
		return
	}
	keepSet := make(map[string]struct{}, len(keep))
	for _, rs := range keep {
		name := strings.ToLower(strings.TrimSpace(rs.Name))
		if IsValidName(name) {
			keepSet[name] = struct{}{}
		}
	}

	entries, err := os.ReadDir(m.dir)
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
				continue
			}
			name := strings.TrimSuffix(entry.Name(), ".txt")
			if !IsValidName(name) {
				continue
			}
			if _, ok := keepSet[name]; !ok {
				_ = os.Remove(filepath.Join(m.dir, entry.Name()))
			}
		}
	}

	m.mu.Lock()
	changed := false
	for k := range m.meta {
		if _, ok := keepSet[k]; !ok {
			delete(m.meta, k)
			changed = true
		}
	}
	if changed {
		m.saveMetaLocked()
	}
	m.mu.Unlock()
}

// SyncAll synchronizes all enabled URL-sourced rulesets (skipping disabled and uploaded overrides).
// When onlyMissing is true, rulesets that already have a cached file on disk are skipped.
func (m *Manager) SyncAll(ctx context.Context, onlyMissing bool) (SyncSummary, error) {
	summary := SyncSummary{
		Synced:  []string{},
		Skipped: []string{},
		Failed:  map[string]string{},
	}
	if m.store == nil {
		return summary, errors.New("store not configured")
	}
	settings, err := m.store.GetSiteSettings(ctx)
	if err != nil {
		return summary, err
	}
	for _, rs := range settings.ClashRulesets {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		if !rs.Enabled || rs.Source == model.ClashRulesetSourceUploaded {
			summary.Skipped = append(summary.Skipped, rs.Name)
			continue
		}
		if onlyMissing && m.hasFileOnDisk(rs.Name) {
			summary.Skipped = append(summary.Skipped, rs.Name)
			continue
		}
		if _, syncErr := m.SyncOne(ctx, rs.Name); syncErr != nil {
			summary.Failed[rs.Name] = syncErr.Error()
		} else {
			summary.Synced = append(summary.Synced, rs.Name)
		}
	}
	if len(summary.Failed) == 0 {
		summary.Failed = nil
	}
	return summary, nil
}

// SyncOne synchronizes a single URL-sourced ruleset with singleflight concurrency protection.
// On failure, any existing cached file on disk is preserved untouched and last_error is recorded.
func (m *Manager) SyncOne(ctx context.Context, name string) (RulesetStatus, error) {
	canonical := strings.ToLower(strings.TrimSpace(name))
	if !IsValidName(canonical) {
		return RulesetStatus{}, ErrInvalidRuleset
	}
	if m.store == nil {
		return RulesetStatus{}, errors.New("store not configured")
	}

	// Singleflight per ruleset name to prevent concurrent re-entrant fetches.
	m.flightMu.Lock()
	if existing, ok := m.inFlight[canonical]; ok {
		m.flightMu.Unlock()
		select {
		case <-existing.done:
			st, _ := m.statusForOne(ctx, canonical)
			return st, existing.err
		case <-ctx.Done():
			return RulesetStatus{}, ctx.Err()
		}
	}
	flight := &syncFlight{done: make(chan struct{})}
	m.inFlight[canonical] = flight
	m.flightMu.Unlock()

	err := m.doSyncOne(ctx, canonical)
	flight.err = err
	close(flight.done)

	m.flightMu.Lock()
	delete(m.inFlight, canonical)
	m.flightMu.Unlock()

	st, _ := m.statusForOne(ctx, canonical)
	return st, err
}

func (m *Manager) doSyncOne(ctx context.Context, name string) error {
	settings, err := m.store.GetSiteSettings(ctx)
	if err != nil {
		return err
	}
	var target *model.ClashRulesetConfig
	for i := range settings.ClashRulesets {
		if settings.ClashRulesets[i].Name == name {
			target = &settings.ClashRulesets[i]
			break
		}
	}
	if target == nil {
		return ErrInvalidRuleset
	}
	if target.Source == model.ClashRulesetSourceUploaded {
		return errors.New("该规则集当前为本地上传覆盖模式，请先恢复地址同步")
	}

	rawURL := strings.TrimSpace(target.UpstreamURL)
	if err := ValidateUpstreamURLSyntax(rawURL); err != nil {
		m.recordSyncError(name, err.Error())
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		m.recordSyncError(name, err.Error())
		return err
	}
	req.Header.Set("User-Agent", "3x-ui-portal-ruleset-sync/1.0")
	req.Header.Set("Accept", "text/plain, application/x-yaml, text/yaml, */*")

	resp, err := m.getHTTPClient().Do(req)
	if err != nil {
		m.recordSyncError(name, err.Error())
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errMsg := fmt.Sprintf("上游返回 HTTP %d", resp.StatusCode)
		m.recordSyncError(name, errMsg)
		return errors.New(errMsg)
	}

	// Read up to MaxRulesetBytes + 1 to detect oversized responses cleanly.
	limited := io.LimitReader(resp.Body, MaxRulesetBytes+1)
	rawBytes, err := io.ReadAll(limited)
	if err != nil {
		m.recordSyncError(name, fmt.Sprintf("读取响应失败: %v", err))
		return err
	}
	if len(rawBytes) > MaxRulesetBytes {
		m.recordSyncError(name, ErrTooLarge.Error())
		return ErrTooLarge
	}

	normalized, ruleCount, err := ValidateAndNormalizeWithBehavior(target.Behavior, rawBytes)
	if err != nil {
		m.recordSyncError(name, err.Error())
		return err
	}

	if err := writeFileAtomic(m.dir, name+".txt", normalized); err != nil {
		m.recordSyncError(name, fmt.Sprintf("写入本地缓存失败: %v", err))
		return err
	}

	now := m.now()
	etag := computeETag(normalized)
	m.mu.Lock()
	m.meta[name] = rulesetMeta{
		LastSyncAt: &now,
		LastError:  "",
		RuleCount:  ruleCount,
		SizeBytes:  int64(len(normalized)),
		ETag:       etag,
	}
	m.saveMetaLocked()
	m.mu.Unlock()
	return nil
}

// Upload validates and saves an admin-uploaded ruleset file, switching its source to "uploaded".
func (m *Manager) Upload(ctx context.Context, name string, raw []byte) (RulesetStatus, error) {
	canonical := strings.ToLower(strings.TrimSpace(name))
	if !IsValidName(canonical) {
		return RulesetStatus{}, ErrInvalidRuleset
	}
	if len(raw) > MaxRulesetBytes {
		return RulesetStatus{}, ErrTooLarge
	}

	rsCfg, found, err := m.lookupConfiguredRuleset(ctx, canonical)
	if err != nil {
		return RulesetStatus{}, err
	}
	if !found {
		return RulesetStatus{}, ErrInvalidRuleset
	}

	normalized, ruleCount, err := ValidateAndNormalizeWithBehavior(rsCfg.Behavior, raw)
	if err != nil {
		return RulesetStatus{}, err
	}
	if err := writeFileAtomic(m.dir, canonical+".txt", normalized); err != nil {
		return RulesetStatus{}, fmt.Errorf("写入规则集文件失败: %w", err)
	}

	if m.store != nil {
		settings, err := m.store.GetSiteSettings(ctx)
		if err != nil {
			return RulesetStatus{}, err
		}
		for i := range settings.ClashRulesets {
			if settings.ClashRulesets[i].Name == canonical {
				settings.ClashRulesets[i].Source = model.ClashRulesetSourceUploaded
				break
			}
		}
		if err := m.store.SaveSiteSettings(ctx, settings); err != nil {
			return RulesetStatus{}, err
		}
	}

	now := m.now()
	etag := computeETag(normalized)
	m.mu.Lock()
	m.meta[canonical] = rulesetMeta{
		LastSyncAt: &now,
		LastError:  "",
		RuleCount:  ruleCount,
		SizeBytes:  int64(len(normalized)),
		ETag:       etag,
	}
	m.saveMetaLocked()
	m.mu.Unlock()

	return m.statusForOne(ctx, canonical)
}

// RestoreURLSync switches a ruleset from "uploaded" back to "url" source.
// When syncNow is true, it immediately attempts to sync from the configured upstream URL;
// if that sync fails, the source remains "url", the existing file stays intact, and the error is returned alongside status.
func (m *Manager) RestoreURLSync(ctx context.Context, name string, syncNow bool) (RulesetStatus, error) {
	canonical := strings.ToLower(strings.TrimSpace(name))
	if !IsValidName(canonical) {
		return RulesetStatus{}, ErrInvalidRuleset
	}
	if _, found, err := m.lookupConfiguredRuleset(ctx, canonical); err != nil {
		return RulesetStatus{}, err
	} else if !found {
		return RulesetStatus{}, ErrInvalidRuleset
	}
	if m.store != nil {
		settings, err := m.store.GetSiteSettings(ctx)
		if err != nil {
			return RulesetStatus{}, err
		}
		for i := range settings.ClashRulesets {
			if settings.ClashRulesets[i].Name == canonical {
				settings.ClashRulesets[i].Source = model.ClashRulesetSourceURL
				break
			}
		}
		if err := m.store.SaveSiteSettings(ctx, settings); err != nil {
			return RulesetStatus{}, err
		}
	}

	if syncNow {
		return m.SyncOne(ctx, canonical)
	}
	return m.statusForOne(ctx, canonical)
}

func (m *Manager) statusForOne(ctx context.Context, name string) (RulesetStatus, error) {
	list, _, err := m.ListStatus(ctx, "")
	if err != nil {
		return RulesetStatus{}, err
	}
	for _, item := range list {
		if item.Name == name {
			return item, nil
		}
	}
	return RulesetStatus{}, ErrInvalidRuleset
}

func (m *Manager) recordSyncError(name, errMsg string) {
	m.mu.Lock()
	mt := m.meta[name]
	mt.LastError = errMsg
	m.meta[name] = mt
	m.saveMetaLocked()
	m.mu.Unlock()
}

func (m *Manager) filePath(name string) string {
	return filepath.Join(m.dir, name+".txt")
}

func (m *Manager) hasFileOnDisk(name string) bool {
	if !IsValidName(name) || m.dir == "" {
		return false
	}
	info, err := os.Stat(m.filePath(name))
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func (m *Manager) loadMetaFromDisk() {
	if m.dir == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if raw, err := os.ReadFile(filepath.Join(m.dir, metaFileName)); err == nil {
		var loaded map[string]rulesetMeta
		if json.Unmarshal(raw, &loaded) == nil {
			for k, v := range loaded {
				if IsValidName(k) {
					m.meta[k] = v
				}
			}
		}
	}

	// Reconcile metadata with actual *.txt files present on disk.
	behaviorByName := make(map[string]string, len(canonicalBehaviors))
	for k, v := range canonicalBehaviors {
		behaviorByName[k] = v
	}
	if m.store != nil {
		if settings, err := m.store.GetSiteSettings(context.Background()); err == nil {
			for _, rs := range settings.ClashRulesets {
				behaviorByName[rs.Name] = rs.Behavior
			}
		}
	}

	if entries, err := os.ReadDir(m.dir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
				continue
			}
			name := strings.TrimSuffix(entry.Name(), ".txt")
			if !IsValidName(name) {
				continue
			}
			info, statErr := entry.Info()
			if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				continue
			}
			mt := m.meta[name]
			if mt.SizeBytes == 0 || mt.ETag == "" || mt.RuleCount == 0 {
				if data, readErr := os.ReadFile(m.filePath(name)); readErr == nil {
					behavior := behaviorByName[name]
					if behavior == "" {
						behavior = model.DefaultClashRulesetBehavior(name)
					}
					if _, cnt, valErr := ValidateAndNormalizeWithBehavior(behavior, data); valErr == nil {
						mt.RuleCount = cnt
					}
					mt.SizeBytes = int64(len(data))
					mt.ETag = computeETag(data)
					if mt.LastSyncAt == nil {
						mod := info.ModTime().UTC()
						mt.LastSyncAt = &mod
					}
					m.meta[name] = mt
				}
			}
		}
	}
}

func (m *Manager) saveMetaLocked() {
	if m.dir == "" {
		return
	}
	b, err := json.MarshalIndent(m.meta, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileAtomic(m.dir, metaFileName, b)
}

func computeETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func writeFileAtomic(dir, filename string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filename+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, filename)); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// ValidateAndNormalize checks raw ruleset bytes for a canonical ruleset name.
func ValidateAndNormalize(name string, raw []byte) ([]byte, int, error) {
	behavior, ok := BehaviorFor(name)
	if !ok {
		return nil, 0, ErrInvalidRuleset
	}
	return ValidateAndNormalizeWithBehavior(behavior, raw)
}

// ValidateAndNormalizeWithBehavior checks that raw ruleset bytes are non-empty, not HTML/binary error pages,
// and conform to either Clash YAML rule-provider format (payload: ...) or plain newline rules for behavior
// ("domain", "ipcidr", or "classical"). Plain newline rule lists are normalized into Clash YAML payload format.
func ValidateAndNormalizeWithBehavior(behavior string, raw []byte) ([]byte, int, error) {
	behavior = strings.ToLower(strings.TrimSpace(behavior))
	if !model.IsValidClashRulesetBehavior(behavior) {
		return nil, 0, ErrInvalidRuleset
	}
	if len(raw) == 0 {
		return nil, 0, fmt.Errorf("%w: 内容为空", ErrInvalidContent)
	}
	if len(raw) > MaxRulesetBytes {
		return nil, 0, ErrTooLarge
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, 0, fmt.Errorf("%w: 包含非法二进制字符", ErrInvalidContent)
	}

	// Strip optional UTF-8 BOM.
	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(cleaned)
	if len(trimmed) == 0 {
		return nil, 0, fmt.Errorf("%w: 内容为空", ErrInvalidContent)
	}

	// Reject HTML / XML / JSON error pages immediately.
	sampleLen := len(trimmed)
	if sampleLen > 4096 {
		sampleLen = 4096
	}
	lowerSample := strings.ToLower(string(trimmed[:sampleLen]))
	for _, badPrefix := range []string{"<!doctype", "<html", "<head", "<body", "<title", "<script", "<style", "<?xml", "{", "["} {
		if strings.HasPrefix(lowerSample, badPrefix) {
			return nil, 0, fmt.Errorf("%w: 检测到 HTML/JSON 错误页", ErrInvalidContent)
		}
	}
	for _, htmlTag := range []string{"<html", "</html>", "<body", "</body>", "<!doctype html", "<title>", "<script"} {
		if strings.Contains(lowerSample, htmlTag) {
			return nil, 0, fmt.Errorf("%w: 检测到 HTML 标签", ErrInvalidContent)
		}
	}

	scanner := bufio.NewScanner(bytes.NewReader(cleaned))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	isYAMLPayload := false
	firstContentSeen := false
	var plainItems []string
	yamlCount := 0

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !firstContentSeen {
			firstContentSeen = true
			if line == "payload:" {
				isYAMLPayload = true
				continue
			}
		}

		if isYAMLPayload {
			if !strings.HasPrefix(line, "-") {
				return nil, 0, fmt.Errorf("%w: YAML payload 包含非法行", ErrInvalidContent)
			}
			val := strings.TrimSpace(strings.TrimPrefix(line, "-"))
			val = trimRuleQuotes(val)
			if !isValidRuleEntry(val, behavior) {
				return nil, 0, fmt.Errorf("%w: 包含无效的 %s 规则项 %q", ErrInvalidContent, behavior, truncateForErr(val, 40))
			}
			yamlCount++
		} else {
			val := trimRuleQuotes(line)
			if !isValidRuleEntry(val, behavior) {
				return nil, 0, fmt.Errorf("%w: 包含无效的 %s 规则项 %q", ErrInvalidContent, behavior, truncateForErr(val, 40))
			}
			plainItems = append(plainItems, val)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrInvalidContent, err)
	}

	if isYAMLPayload {
		if yamlCount == 0 {
			return nil, 0, fmt.Errorf("%w: payload 规则列表为空", ErrInvalidContent)
		}
		return cleaned, yamlCount, nil
	}

	if len(plainItems) == 0 {
		return nil, 0, fmt.Errorf("%w: 未解析到有效规则", ErrInvalidContent)
	}
	var buf bytes.Buffer
	buf.Grow(len(cleaned) + len(plainItems)*6 + 16)
	buf.WriteString("payload:\n")
	for _, item := range plainItems {
		buf.WriteString("  - '")
		buf.WriteString(strings.ReplaceAll(item, "'", "''"))
		buf.WriteString("'\n")
	}
	return buf.Bytes(), len(plainItems), nil
}

func trimRuleQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if s[0] == '\'' {
			if end := strings.IndexByte(s[1:], '\''); end >= 0 {
				rest := strings.TrimSpace(s[end+2:])
				if rest == "" || strings.HasPrefix(rest, "#") {
					return s[1 : end+1]
				}
			}
		} else if s[0] == '"' {
			if end := strings.IndexByte(s[1:], '"'); end >= 0 {
				rest := strings.TrimSpace(s[end+2:])
				if rest == "" || strings.HasPrefix(rest, "#") {
					return s[1 : end+1]
				}
			}
		}
	}
	if idx := strings.Index(s, " #"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

func isValidRuleEntry(val, behavior string) bool {
	if val == "" || len(val) > 512 {
		return false
	}
	if behavior == "classical" {
		if strings.ContainsAny(val, "\r\n\x00") {
			return false
		}
		commaIdx := strings.IndexByte(val, ',')
		if commaIdx <= 0 || commaIdx == len(val)-1 {
			return false
		}
		rType := strings.TrimSpace(val[:commaIdx])
		rest := strings.TrimSpace(val[commaIdx+1:])
		if rType == "" || rest == "" {
			return false
		}
		for _, r := range rType {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				continue
			}
			return false
		}
		return true
	}
	if strings.ContainsAny(val, " \t\r\n<>{};") {
		return false
	}
	if behavior == "ipcidr" {
		_, _, err := net.ParseCIDR(val)
		return err == nil
	}
	// behavior == "domain"
	if strings.Contains(val, "://") || strings.Contains(val, "/") {
		return false
	}
	// Allow Loyalsoldier domain rule syntax: example.com, +.example.com, *.example.com, .example.com, or single labels like localhost.
	for _, r := range val {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '-' || r == '_' || r == '+' || r == '*' {
			continue
		}
		return false
	}
	return true
}

func truncateForErr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// ValidateUpstreamURLSyntax checks URL scheme, host format, and rejects literal private/loopback/local hosts
// without performing a live DNS lookup (safe to call on settings save even offline).
func ValidateUpstreamURLSyntax(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("上游地址不能为空")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("上游地址格式无效")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: 仅支持 http/https 协议", ErrSSRFBlocked)
	}
	if u.Host == "" {
		return errors.New("上游地址格式无效")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return errors.New("上游地址主机名为空")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return ErrSSRFBlocked
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return ErrSSRFBlocked
		}
	}
	return nil
}

// ValidateUpstreamURL performs syntax validation PLUS live DNS resolution checks for SSRF safety.
func ValidateUpstreamURL(ctx context.Context, rawURL string) error {
	if err := ValidateUpstreamURLSyntax(rawURL); err != nil {
		return err
	}
	u, _ := url.Parse(strings.TrimSpace(rawURL))
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return ErrSSRFBlocked
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("解析上游主机失败: %w", err)
	}
	if len(addrs) == 0 {
		return errors.New("上游主机未解析到任何 IP")
	}
	for _, addr := range addrs {
		if isBlockedIP(addr.IP) {
			return ErrSSRFBlocked
		}
	}
	return nil
}

// isBlockedIP reports whether ip belongs to loopback, private, link-local, multicast, unspecified,
// CGNAT (100.64.0.0/10), or other special-use ranges prohibited for upstream fetches.
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 {
			return true
		}
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
		if ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0 {
			return true
		}
		if ip4[0] >= 240 {
			return true
		}
	}
	return false
}

// NewSafeHTTPClient returns an HTTP client hardened against SSRF on initial requests,
// DNS rebinding, and redirect hops.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy: nil, // Never silently bypass SSRF policy through ambient proxy env unless explicitly desired
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			hostLower := strings.ToLower(strings.TrimSpace(host))
			if hostLower == "localhost" || strings.HasSuffix(hostLower, ".localhost") ||
				strings.HasSuffix(hostLower, ".local") || strings.HasSuffix(hostLower, ".internal") {
				return nil, ErrSSRFBlocked
			}
			if ip := net.ParseIP(host); ip != nil {
				if isBlockedIP(ip) {
					return nil, ErrSSRFBlocked
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(addrs) == 0 {
				return nil, errors.New("no IP addresses resolved")
			}
			// Reject if ANY resolved address is internal/blocked.
			for _, a := range addrs {
				if isBlockedIP(a.IP) {
					return nil, ErrSSRFBlocked
				}
			}
			var lastErr error
			for _, a := range addrs {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("重定向次数过多")
			}
			return ValidateUpstreamURLSyntax(req.URL.String())
		},
	}
}
