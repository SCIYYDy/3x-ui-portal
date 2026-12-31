package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

const (
	settingKeyNodeCatalog             = "node_catalog_v1"
	settingKeyCFPool                  = "cf_pool_v1"
	settingKeyNodeCatalogBootstrapped = "migration.node_catalog_bootstrapped_v1"
	settingKeyNodeCatalogLegacyBackup = "migration.node_catalog_legacy_backup_v1"
)

// DefaultCFPool returns the default single Cloudflare preferred-address pool settings.
func DefaultCFPool() model.CFPool {
	return model.CFPool{
		ManualAddresses: []string{},
		RemoteAddresses: []string{},
		SourceURL:       "",
		AutoRefresh:     false,
		IntervalHours:   model.DefaultCFPoolIntervalHours,
	}
}

func normalizeCFPool(p *model.CFPool) {
	if p.ManualAddresses == nil {
		p.ManualAddresses = []string{}
	}
	if p.RemoteAddresses == nil {
		p.RemoteAddresses = []string{}
	}
	p.SourceURL = strings.TrimSpace(p.SourceURL)
	if p.IntervalHours <= 0 {
		p.IntervalHours = model.DefaultCFPoolIntervalHours
	} else if p.IntervalHours < model.MinCFPoolIntervalHours {
		p.IntervalHours = model.MinCFPoolIntervalHours
	} else if p.IntervalHours > model.MaxCFPoolIntervalHours {
		p.IntervalHours = model.MaxCFPoolIntervalHours
	}
}

// GetNodeCatalog loads the persisted reusable node catalog (always non-nil Entries map).
func (s *Store) GetNodeCatalog(ctx context.Context) (model.NodeCatalog, error) {
	out := model.NodeCatalog{
		Entries: make(map[int]model.NodeCatalogEntry),
	}
	raw, ok, err := s.GetRawSetting(ctx, settingKeyNodeCatalog)
	if err != nil {
		return out, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return model.NodeCatalog{Entries: make(map[int]model.NodeCatalogEntry)}, err
	}
	if out.Entries == nil {
		out.Entries = make(map[int]model.NodeCatalogEntry)
	}
	return out, nil
}

// SaveNodeCatalog persists the reusable node catalog atomically into settings.
func (s *Store) SaveNodeCatalog(ctx context.Context, cat model.NodeCatalog) error {
	if cat.Entries == nil {
		cat.Entries = make(map[int]model.NodeCatalogEntry)
	}
	b, err := json.Marshal(cat)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeyNodeCatalog, string(b))
}

// GetCFPool loads the persisted single shared Cloudflare address pool.
func (s *Store) GetCFPool(ctx context.Context) (model.CFPool, error) {
	out := DefaultCFPool()
	raw, ok, err := s.GetRawSetting(ctx, settingKeyCFPool)
	if err != nil {
		return out, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return DefaultCFPool(), err
	}
	normalizeCFPool(&out)
	return out, nil
}

// SaveCFPool persists the single shared Cloudflare address pool atomically into settings.
func (s *Store) SaveCFPool(ctx context.Context, pool model.CFPool) error {
	normalizeCFPool(&pool)
	pool.UpdatedAt = time.Now().UTC()
	b, err := json.Marshal(pool)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeyCFPool, string(b))
}

// IsNodeCatalogBootstrapped reports whether one-time legacy node/pool bootstrap has completed
// or an administrator has explicitly written catalog/pool config.
func (s *Store) IsNodeCatalogBootstrapped(ctx context.Context) (bool, error) {
	val, ok, err := s.GetRawSetting(ctx, settingKeyNodeCatalogBootstrapped)
	if err != nil {
		return false, err
	}
	return ok && val == "1", nil
}

// MarkNodeCatalogBootstrapped marks legacy bootstrap as completed so future reads never overwrite admin edits.
func (s *Store) MarkNodeCatalogBootstrapped(ctx context.Context) error {
	return s.SetRawSetting(ctx, settingKeyNodeCatalogBootstrapped, "1")
}

// LegacyPlanBackupSnapshot records pre-migration plan bindings for lossless rollback.
type LegacyPlanBackupSnapshot struct {
	CapturedAt time.Time    `json:"captured_at"`
	Plans      []model.Plan `json:"plans"`
}

// SaveLegacyPlansBackupOnce stores the initial pre-migration plans snapshot if no backup exists yet.
func (s *Store) SaveLegacyPlansBackupOnce(ctx context.Context, plans []model.Plan) error {
	if raw, ok, err := s.GetRawSetting(ctx, settingKeyNodeCatalogLegacyBackup); err != nil {
		return err
	} else if ok && strings.TrimSpace(raw) != "" {
		return nil
	}
	snap := LegacyPlanBackupSnapshot{
		CapturedAt: time.Now().UTC(),
		Plans:      plans,
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	return s.SetRawSetting(ctx, settingKeyNodeCatalogLegacyBackup, string(b))
}

// GetLegacyPlansBackup loads the pre-migration plans snapshot if one was recorded.
func (s *Store) GetLegacyPlansBackup(ctx context.Context) (LegacyPlanBackupSnapshot, bool, error) {
	raw, ok, err := s.GetRawSetting(ctx, settingKeyNodeCatalogLegacyBackup)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return LegacyPlanBackupSnapshot{}, false, err
	}
	var snap LegacyPlanBackupSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return LegacyPlanBackupSnapshot{}, false, err
	}
	return snap, true, nil
}

// UpdatePlanNodeBindings updates only a plan's node_ids_json and inbound_bindings_json in place.
func (s *Store) UpdatePlanNodeBindings(ctx context.Context, planID int64, nodeIDs []int, bindings []model.PlanInboundBinding) error {
	if nodeIDs == nil {
		nodeIDs = []int{}
	}
	if bindings == nil {
		bindings = []model.PlanInboundBinding{}
	}
	nodeIDsJSON, err := json.Marshal(nodeIDs)
	if err != nil {
		return err
	}
	bindJSON, err := json.Marshal(bindings)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE plans
		SET node_ids_json = ?, inbound_bindings_json = ?, updated_at = ?
		WHERE id = ?
	`, string(nodeIDsJSON), string(bindJSON), formatTime(time.Now()), planID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
