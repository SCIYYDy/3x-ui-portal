package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

const (
	settingKeyNodeCatalog             = "node_catalog_v1"
	settingKeyCFPool                  = "cf_pool_v1"
	settingKeyNodeCatalogBootstrapped = "migration.node_catalog_bootstrapped_v1"
	settingKeyNodeCatalogLegacyBackup = "migration.node_catalog_legacy_backup_v1"
	settingKeyPlanProjectionState     = "plan_projection_state_v1"
)

// ErrProjectionConflict indicates a concurrent modification occurred while applying a plan binding projection.
var ErrProjectionConflict = errors.New("plan binding projection version conflict")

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

func stringSlicesEqual(a, b []string) bool {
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

func getRawSettingTx(ctx context.Context, tx *sql.Tx, key string) (string, bool, error) {
	var val string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func setRawSettingTx(ctx context.Context, tx *sql.Tx, key, val string, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO settings(key, value, updated_at) VALUES(?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, val, formatTime(now))
	return err
}

func getNodeCatalogTx(ctx context.Context, tx *sql.Tx) (model.NodeCatalog, error) {
	out := model.NodeCatalog{
		Entries: make(map[int]model.NodeCatalogEntry),
	}
	raw, ok, err := getRawSettingTx(ctx, tx, settingKeyNodeCatalog)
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

func saveNodeCatalogTx(ctx context.Context, tx *sql.Tx, cat model.NodeCatalog, now time.Time) error {
	if cat.Entries == nil {
		cat.Entries = make(map[int]model.NodeCatalogEntry)
	}
	b, err := json.Marshal(cat)
	if err != nil {
		return err
	}
	return setRawSettingTx(ctx, tx, settingKeyNodeCatalog, string(b), now)
}

func getCFPoolTx(ctx context.Context, tx *sql.Tx) (model.CFPool, error) {
	out := DefaultCFPool()
	raw, ok, err := getRawSettingTx(ctx, tx, settingKeyCFPool)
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

func saveCFPoolTx(ctx context.Context, tx *sql.Tx, pool model.CFPool, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	normalizeCFPool(&pool)
	pool.UpdatedAt = now.UTC()
	b, err := json.Marshal(pool)
	if err != nil {
		return err
	}
	return setRawSettingTx(ctx, tx, settingKeyCFPool, string(b), now)
}

func getPlanProjectionStateTx(ctx context.Context, tx *sql.Tx) (model.PlanProjectionState, error) {
	raw, ok, err := getRawSettingTx(ctx, tx, settingKeyPlanProjectionState)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return model.PlanProjectionState{}, err
	}
	var state model.PlanProjectionState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return model.PlanProjectionState{}, err
	}
	return state, nil
}

func savePlanProjectionStateTx(ctx context.Context, tx *sql.Tx, state model.PlanProjectionState, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state.UpdatedAt = now.UTC()
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return setRawSettingTx(ctx, tx, settingKeyPlanProjectionState, string(b), now)
}

type PlanMemberScope struct {
	NodeIDs   []int
	MemberIDs []int64
}

// PlanRowSnapshot pairs a published plan with its original CAS fields.
type PlanRowSnapshot struct {
	MemberScopes       []PlanMemberScope // Populated for pool operations only, when a checkpoint has bound users.
	Plan               model.Plan
	RawNodeIDsJSON     string
	RawInboundBindJSON string
	RawUpdatedAt       string
}

const planSnapshotSelectCols = `id, name, description, traffic_limit_gb, traffic_rate_x10, valid_days, device_limit, reset_cycle, node_ids_json, inbound_bindings_json, created_at, CAST(updated_at AS TEXT)`

func listPlanRowSnapshotsTx(ctx context.Context, tx *sql.Tx) ([]PlanRowSnapshot, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+planSnapshotSelectCols+` FROM plans ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PlanRowSnapshot
	for rows.Next() {
		var p model.Plan
		var rateX10 int
		var nodeIDsJSON, bindJSON, createdRaw, updatedRaw string
		if err := rows.Scan(
			&p.ID, &p.Name, &p.Description, &p.TrafficLimitGB, &rateX10, &p.ValidDays,
			&p.DeviceLimit, &p.ResetCycle, &nodeIDsJSON, &bindJSON, &createdRaw, &updatedRaw,
		); err != nil {
			return nil, err
		}
		p.TrafficRate = model.TrafficRateFromX10(rateX10)
		_ = json.Unmarshal([]byte(nodeIDsJSON), &p.NodeIDs)
		if p.NodeIDs == nil {
			p.NodeIDs = []int{}
		}
		_ = json.Unmarshal([]byte(bindJSON), &p.InboundBindings)
		if p.InboundBindings == nil {
			p.InboundBindings = []model.PlanInboundBinding{}
		}
		p.CreatedAt = parseTime(createdRaw)
		p.UpdatedAt = parseTime(updatedRaw)
		out = append(out, PlanRowSnapshot{
			Plan:               p,
			RawNodeIDsJSON:     nodeIDsJSON,
			RawInboundBindJSON: bindJSON,
			RawUpdatedAt:       updatedRaw,
		})
	}
	if out == nil {
		out = []PlanRowSnapshot{}
	}
	return out, rows.Err()
}

func listPlansTx(ctx context.Context, tx *sql.Tx) ([]model.Plan, error) {
	snaps, err := listPlanRowSnapshotsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	plans := make([]model.Plan, len(snaps))
	for i, s := range snaps {
		plans[i] = s.Plan
	}
	return plans, nil
}

// poolPlanRowsTx reads the published routing and the effective selections of
// members in unfinished syncs in the same transaction as a pool decision.
func poolPlanRowsTx(ctx context.Context, tx *sql.Tx) ([]PlanRowSnapshot, error) {
	plans, err := listPlanRowSnapshotsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	states, err := listPlanSyncStates(ctx, tx)
	if err != nil || len(states) == 0 {
		return plans, err
	}
	// Membership is checked once per bound user while SQLite holds the snapshot.
	type membership struct{ planID, userID int64 }
	synced := map[membership]bool{}
	for pid, state := range states {
		for _, uid := range state.SyncedUserIDs {
			synced[membership{pid, uid}] = true
		}
	}
	byID := make(map[int64]*PlanRowSnapshot, len(states))
	for i := range plans {
		if states[plans[i].Plan.ID] != nil {
			byID[plans[i].Plan.ID] = &plans[i]
		}
	}
	members, err := tx.QueryContext(ctx, `SELECT u.plan_id,u.id FROM users u JOIN plan_sync_state s ON s.plan_id=u.plan_id ORDER BY u.plan_id,u.id`)
	if err != nil {
		return nil, err
	}
	defer members.Close()
	for members.Next() {
		var pid, uid int64
		if err := members.Scan(&pid, &uid); err != nil {
			return nil, err
		}
		row := byID[pid]
		if row == nil {
			continue
		}
		ids := states[pid].effectiveMemberPlan(uid, synced[membership{pid, uid}]).NodeIDs
		group := slices.IndexFunc(row.MemberScopes, func(g PlanMemberScope) bool { return slices.Equal(g.NodeIDs, ids) })
		if group < 0 {
			group = len(row.MemberScopes)
			row.MemberScopes = append(row.MemberScopes, PlanMemberScope{NodeIDs: ids})
		}
		row.MemberScopes[group].MemberIDs = append(row.MemberScopes[group].MemberIDs, uid)
	}
	return plans, members.Err()
}

// CatalogReferencePlans returns one selection per published plan, including
// nodes actually in use by members. These unions must never be persisted.
func CatalogReferencePlans(rows []PlanRowSnapshot) []model.Plan {
	out := make([]model.Plan, 0, len(rows))
	for _, row := range rows {
		p := row.Plan
		if len(row.MemberScopes) > 0 {
			p.NodeIDs = slices.Clone(p.NodeIDs)
			for _, scope := range row.MemberScopes {
				for _, id := range scope.NodeIDs {
					if !slices.Contains(p.NodeIDs, id) {
						p.NodeIDs = append(p.NodeIDs, id)
					}
				}
			}
		}
		out = append(out, p)
	}
	return out
}

func catalogReferencePlansTx(ctx context.Context, tx *sql.Tx) ([]model.Plan, error) {
	rows, err := poolPlanRowsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	return CatalogReferencePlans(rows), nil
}

func (s *Store) ListCatalogReferencePlans(ctx context.Context) ([]model.Plan, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return catalogReferencePlansTx(ctx, tx)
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

// HoldCatalogForConversion keeps the reviewed inputs stable through member synchronization.
// Pool fetches may proceed concurrently; their database commits wait for this conversion.
func (s *Store) HoldCatalogForConversion() (release func()) {
	s.catalogWrites.Lock()
	return s.catalogWrites.Unlock
}

// SaveNodeCatalog persists the reusable node catalog atomically into settings, advancing Version.
func (s *Store) SaveNodeCatalog(ctx context.Context, cat model.NodeCatalog) error {
	s.catalogWrites.RLock()
	defer s.catalogWrites.RUnlock()
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	prev, err := getNodeCatalogTx(ctx, tx)
	if err != nil {
		return err
	}
	if cat.Version <= prev.Version {
		cat.Version = prev.Version + 1
	}
	if err := saveNodeCatalogTx(ctx, tx, cat, now); err != nil {
		return err
	}
	return tx.Commit()
}

// MutateNodeCatalog performs an atomic transactional read-modify-write of node_catalog_v1
// against the latest pool and read-only catalog reference selections, preventing lost updates under concurrent node edits.
func (s *Store) MutateNodeCatalog(
	ctx context.Context,
	now time.Time,
	markBootstrapped bool,
	fn func(cat *model.NodeCatalog, pool model.CFPool, plans []model.Plan) (changed bool, err error),
) (model.NodeCatalog, model.CFPool, []model.Plan, error) {
	s.catalogWrites.RLock()
	defer s.catalogWrites.RUnlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.NodeCatalog{}, model.CFPool{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	cat, err := getNodeCatalogTx(ctx, tx)
	if err != nil {
		return model.NodeCatalog{}, model.CFPool{}, nil, err
	}
	prevVer := cat.Version
	pool, err := getCFPoolTx(ctx, tx)
	if err != nil {
		return model.NodeCatalog{}, model.CFPool{}, nil, err
	}
	plans, err := catalogReferencePlansTx(ctx, tx)
	if err != nil {
		return model.NodeCatalog{}, model.CFPool{}, nil, err
	}

	changed, err := fn(&cat, pool, plans)
	if err != nil {
		return model.NodeCatalog{}, model.CFPool{}, nil, err
	}
	if changed {
		if cat.Version <= prevVer {
			cat.Version = prevVer + 1
		}
		if err := saveNodeCatalogTx(ctx, tx, cat, now); err != nil {
			return model.NodeCatalog{}, model.CFPool{}, nil, err
		}
		if markBootstrapped {
			if err := setRawSettingTx(ctx, tx, settingKeyNodeCatalogBootstrapped, "1", now); err != nil {
				return model.NodeCatalog{}, model.CFPool{}, nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return model.NodeCatalog{}, model.CFPool{}, nil, err
	}
	return cat, pool, plans, nil
}

// DeleteNodeCatalogEntry atomically removes one inbound entry from node_catalog_v1 if present.
func (s *Store) DeleteNodeCatalogEntry(ctx context.Context, inboundID int) (bool, error) {
	removed := false
	_, _, _, err := s.MutateNodeCatalog(ctx, time.Now().UTC(), false, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
		if _, exists := cat.Entries[inboundID]; !exists {
			return false, nil
		}
		delete(cat.Entries, inboundID)
		removed = true
		return true, nil
	})
	return removed, err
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
	s.catalogWrites.RLock()
	defer s.catalogWrites.RUnlock()
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	prev, err := getCFPoolTx(ctx, tx)
	if err != nil {
		return err
	}
	normalizeCFPool(&pool)
	if (prev.DefaultCFDomain != pool.DefaultCFDomain || !stringSlicesEqual(prev.EffectiveAddresses(), pool.EffectiveAddresses())) && pool.Version <= prev.Version {
		pool.Version = prev.Version + 1
	} else if pool.Version < prev.Version {
		pool.Version = prev.Version
	}
	if strings.TrimSpace(pool.SourceURL) != strings.TrimSpace(prev.SourceURL) && pool.SourceVersion <= prev.SourceVersion {
		pool.SourceVersion = prev.SourceVersion + 1
	} else if pool.SourceVersion < prev.SourceVersion {
		pool.SourceVersion = prev.SourceVersion
	}
	pool.Revision = prev.Revision + 1
	if err := saveCFPoolTx(ctx, tx, pool, now); err != nil {
		return err
	}
	return tx.Commit()
}

// MutateCFPool performs an atomic transactional read-modify-write of cf_pool_v1 against the
// latest catalog and read-only plan references. Effective-address changes automatically advance pool.Version,
// while status-only writes (such as recording last_error) do not falsely dirty plan projections.
func (s *Store) MutateCFPool(
	ctx context.Context,
	now time.Time,
	markBootstrapped bool,
	fn func(pool *model.CFPool, catalog model.NodeCatalog, plans []model.Plan) (changed bool, err error),
) (model.CFPool, model.NodeCatalog, []model.Plan, bool, error) {
	s.catalogWrites.RLock()
	defer s.catalogWrites.RUnlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.CFPool{}, model.NodeCatalog{}, nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	pool, err := getCFPoolTx(ctx, tx)
	if err != nil {
		return model.CFPool{}, model.NodeCatalog{}, nil, false, err
	}
	prevVer := pool.Version
	prevSourceVer := pool.SourceVersion
	prevSourceURL := strings.TrimSpace(pool.SourceURL)
	prevEffective := pool.EffectiveAddresses()
	prevDomain := pool.DefaultCFDomain

	catalog, err := getNodeCatalogTx(ctx, tx)
	if err != nil {
		return model.CFPool{}, model.NodeCatalog{}, nil, false, err
	}
	plans, err := catalogReferencePlansTx(ctx, tx)
	if err != nil {
		return model.CFPool{}, model.NodeCatalog{}, nil, false, err
	}

	changed, err := fn(&pool, catalog, plans)
	if err != nil {
		return model.CFPool{}, model.NodeCatalog{}, nil, false, err
	}
	effectiveChanged := false
	if changed {
		normalizeCFPool(&pool)
		effectiveChanged = prevDomain != pool.DefaultCFDomain || !stringSlicesEqual(prevEffective, pool.EffectiveAddresses())
		if effectiveChanged && pool.Version <= prevVer {
			pool.Version = prevVer + 1
		}
		if strings.TrimSpace(pool.SourceURL) != prevSourceURL && pool.SourceVersion <= prevSourceVer {
			pool.SourceVersion = prevSourceVer + 1
		}
		pool.Revision++
		if err := saveCFPoolTx(ctx, tx, pool, now); err != nil {
			return model.CFPool{}, model.NodeCatalog{}, nil, false, err
		}
		if markBootstrapped {
			if err := setRawSettingTx(ctx, tx, settingKeyNodeCatalogBootstrapped, "1", now); err != nil {
				return model.CFPool{}, model.NodeCatalog{}, nil, false, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return model.CFPool{}, model.NodeCatalog{}, nil, false, err
	}
	return pool, catalog, plans, effectiveChanged, nil
}

// GetPlanProjectionState loads the persisted plan binding projection state.
func (s *Store) GetPlanProjectionState(ctx context.Context) (model.PlanProjectionState, error) {
	raw, ok, err := s.GetRawSetting(ctx, settingKeyPlanProjectionState)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return model.PlanProjectionState{}, err
	}
	var state model.PlanProjectionState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return model.PlanProjectionState{}, err
	}
	return state, nil
}

// RecordPlanProjectionError persists a projection error without advancing applied versions.
func (s *Store) RecordPlanProjectionError(ctx context.Context, now time.Time, errMsg string) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	state, err := getPlanProjectionStateTx(ctx, tx)
	if err != nil {
		return err
	}
	state.LastError = strings.TrimSpace(errMsg)
	if err := savePlanProjectionStateTx(ctx, tx, state, now); err != nil {
		return err
	}
	return tx.Commit()
}

// PlanProjectionUpdate describes one conditional materialized inbound_bindings_json update.
// It intentionally never modifies plans.node_ids_json.
type PlanProjectionUpdate struct {
	PlanID              int64
	ExpectedNodeIDsJSON string
	ExpectedBindJSON    string
	ExpectedUpdatedAt   string
	NewBindings         []model.PlanInboundBinding
}

// ApplyPlanBindingsProjection atomically reads the latest catalog, pool, projection state, and plans,
// lets buildUpdates compute changed binding projections, and conditionally updates ONLY
// plans.inbound_bindings_json (never touching node_ids_json) inside a single transaction.
func (s *Store) ApplyPlanBindingsProjection(
	ctx context.Context,
	now time.Time,
	buildUpdates func(cat model.NodeCatalog, pool model.CFPool, state model.PlanProjectionState, rows []PlanRowSnapshot) (updates []PlanProjectionUpdate, markApplied bool, err error),
) (int, model.PlanProjectionState, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, model.PlanProjectionState{}, err
	}
	defer func() { _ = tx.Rollback() }()

	cat, err := getNodeCatalogTx(ctx, tx)
	if err != nil {
		return 0, model.PlanProjectionState{}, err
	}
	pool, err := getCFPoolTx(ctx, tx)
	if err != nil {
		return 0, model.PlanProjectionState{}, err
	}
	state, err := getPlanProjectionStateTx(ctx, tx)
	if err != nil {
		return 0, model.PlanProjectionState{}, err
	}
	rows, err := listPlanRowSnapshotsTx(ctx, tx)
	if err != nil {
		return 0, model.PlanProjectionState{}, err
	}

	updates, markApplied, err := buildUpdates(cat, pool, state, rows)
	if err != nil {
		return 0, state, err
	}

	updatedCount, err := writePlanProjectionUpdates(ctx, tx, now, updates)
	if err != nil {
		return 0, state, err
	}

	if markApplied {
		state.AppliedCatalogVersion = cat.Version
		state.AppliedPoolVersion = pool.Version
		state.LastError = ""
		if err := savePlanProjectionStateTx(ctx, tx, state, now); err != nil {
			return 0, state, err
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, state, err
	}
	return updatedCount, state, nil
}

func writePlanProjectionUpdates(ctx context.Context, tx *sql.Tx, now time.Time, updates []PlanProjectionUpdate) (int, error) {
	updatedCount := 0
	for _, u := range updates {
		bindings := u.NewBindings
		if bindings == nil {
			bindings = []model.PlanInboundBinding{}
		}
		bindJSON, err := json.Marshal(bindings)
		if err != nil {
			return 0, err
		}
		nextUpdated := now.UTC()
		if prevT := parseTime(u.ExpectedUpdatedAt); !prevT.IsZero() && !nextUpdated.After(prevT) {
			nextUpdated = prevT.Add(time.Nanosecond)
		}
		nextUpdatedRaw := formatTime(nextUpdated)
		if nextUpdatedRaw == u.ExpectedUpdatedAt {
			nextUpdatedRaw = formatTime(nextUpdated.Add(time.Nanosecond))
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE plans
			SET inbound_bindings_json = ?, updated_at = ?
			WHERE id = ?
			  AND node_ids_json = ?
			  AND inbound_bindings_json = ?
			  AND updated_at = ?
		`, string(bindJSON), nextUpdatedRaw, u.PlanID, u.ExpectedNodeIDsJSON, u.ExpectedBindJSON, u.ExpectedUpdatedAt)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return 0, ErrProjectionConflict
		}
		updatedCount++
	}

	return updatedCount, nil
}

var ErrPoolStorage = errors.New("地址池存储操作失败")

// WithPoolSnapshot evaluates a preview or commits its pool and affected plan projections
// against exactly the same local database snapshot. A nil candidate is a read-only preview.
func (s *Store) WithPoolSnapshot(ctx context.Context, now time.Time,
	evaluate func(model.CFPool, model.NodeCatalog, []PlanRowSnapshot) (*model.CFPool, []PlanProjectionUpdate, error)) (resultErr error) {
	s.catalogWrites.RLock()
	defer s.catalogWrites.RUnlock()
	var evaluationErr error
	defer func() {
		if resultErr != nil && evaluationErr == nil {
			resultErr = fmt.Errorf("%w: %w", ErrPoolStorage, resultErr)
		}
	}()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	pool, err := getCFPoolTx(ctx, tx)
	if err != nil {
		return err
	}
	cat, err := getNodeCatalogTx(ctx, tx)
	if err != nil {
		return err
	}
	rows, err := poolPlanRowsTx(ctx, tx)
	if err != nil {
		return err
	}
	next, updates, evaluationErr := evaluate(pool, cat, rows)
	if evaluationErr != nil || next == nil {
		return evaluationErr
	}
	if err = saveCFPoolTx(ctx, tx, *next, now); err != nil {
		return err
	}
	if _, err = writePlanProjectionUpdates(ctx, tx, now, updates); err != nil {
		return err
	}
	state, err := getPlanProjectionStateTx(ctx, tx)
	if err != nil {
		return err
	}
	// Other outstanding projections still require the normal recovery path.
	if state.AppliedCatalogVersion == cat.Version && state.AppliedPoolVersion == pool.Version && state.LastError == "" && pool.Version != next.Version {
		state.AppliedPoolVersion = next.Version
		if err = savePlanProjectionStateTx(ctx, tx, state, now); err != nil {
			return err
		}
	}
	if err = setRawSettingTx(ctx, tx, settingKeyNodeCatalogBootstrapped, "1", now); err != nil {
		return err
	}
	return tx.Commit()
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

// HasLegacyUnmigratedPlans reports whether any plan still uses legacy bindings without node_ids.
func (s *Store) HasLegacyUnmigratedPlans(ctx context.Context) (bool, error) {
	plans, err := s.ListPlans(ctx)
	if err != nil {
		return false, err
	}
	for _, p := range plans {
		if len(p.NodeIDs) == 0 && len(p.InboundBindings) > 0 {
			return true, nil
		}
	}
	return false, nil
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

// LegacyBootstrapPlanUpdate describes one plan migration executed inside RunLegacyBootstrapAtomic.
type LegacyBootstrapPlanUpdate struct {
	PlanID   int64
	NodeIDs  []int
	Bindings []model.PlanInboundBinding
}

// LegacyBootstrapMutation describes all writes committed atomically by RunLegacyBootstrapAtomic.
type LegacyBootstrapMutation struct {
	SaveBackup  bool
	BackupPlans []model.Plan
	SavePool    bool
	Pool        model.CFPool
	SaveCatalog bool
	Catalog     model.NodeCatalog
	PlanUpdates []LegacyBootstrapPlanUpdate
	MarkDone    bool
}

// RunLegacyBootstrapAtomic executes legacy bootstrap checks, analysis, backup snapshot, pool,
// node catalog, per-plan node_ids updates, projection state sync, and completion marker inside
// one atomic SQLite transaction so partial failure leaves zero half-migrated state and retries cleanly.
func (s *Store) RunLegacyBootstrapAtomic(
	ctx context.Context,
	now time.Time,
	planFn func(bootstrapped bool, catalog model.NodeCatalog, pool model.CFPool, plans []model.Plan) (LegacyBootstrapMutation, error),
) error {
	s.catalogWrites.RLock()
	defer s.catalogWrites.RUnlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	doneVal, doneOK, err := getRawSettingTx(ctx, tx, settingKeyNodeCatalogBootstrapped)
	if err != nil {
		return err
	}
	bootstrapped := doneOK && doneVal == "1"

	catalog, err := getNodeCatalogTx(ctx, tx)
	if err != nil {
		return err
	}
	pool, err := getCFPoolTx(ctx, tx)
	if err != nil {
		return err
	}
	plans, err := listPlansTx(ctx, tx)
	if err != nil {
		return err
	}

	mut, err := planFn(bootstrapped, catalog, pool, plans)
	if err != nil {
		return err
	}

	if mut.SaveBackup {
		if raw, ok, bErr := getRawSettingTx(ctx, tx, settingKeyNodeCatalogLegacyBackup); bErr != nil {
			return bErr
		} else if !ok || strings.TrimSpace(raw) == "" {
			snap := LegacyPlanBackupSnapshot{
				CapturedAt: now.UTC(),
				Plans:      mut.BackupPlans,
			}
			b, mErr := json.Marshal(snap)
			if mErr != nil {
				return mErr
			}
			if err := setRawSettingTx(ctx, tx, settingKeyNodeCatalogLegacyBackup, string(b), now); err != nil {
				return err
			}
		}
	}

	finalPoolVer := pool.Version
	if mut.SavePool {
		p := mut.Pool
		if p.Version <= pool.Version {
			p.Version = pool.Version + 1
		}
		finalPoolVer = p.Version
		p.Revision = pool.Revision + 1
		if err := saveCFPoolTx(ctx, tx, p, now); err != nil {
			return err
		}
	}

	finalCatalogVer := catalog.Version
	if mut.SaveCatalog {
		c := mut.Catalog
		if c.Version <= catalog.Version {
			c.Version = catalog.Version + 1
		}
		finalCatalogVer = c.Version
		if err := saveNodeCatalogTx(ctx, tx, c, now); err != nil {
			return err
		}
	}

	for _, u := range mut.PlanUpdates {
		nodeIDs := u.NodeIDs
		if nodeIDs == nil {
			nodeIDs = []int{}
		}
		bindings := u.Bindings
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
		res, err := tx.ExecContext(ctx, `
			UPDATE plans
			SET node_ids_json = ?, inbound_bindings_json = ?, updated_at = ?
			WHERE id = ?
		`, string(nodeIDsJSON), string(bindJSON), formatTime(now), u.PlanID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrNotFound
		}
	}

	if mut.SavePool || mut.SaveCatalog || len(mut.PlanUpdates) > 0 {
		state := model.PlanProjectionState{
			AppliedCatalogVersion: finalCatalogVer,
			AppliedPoolVersion:    finalPoolVer,
			LastError:             "",
		}
		if err := savePlanProjectionStateTx(ctx, tx, state, now); err != nil {
			return err
		}
	}

	if mut.MarkDone {
		if err := setRawSettingTx(ctx, tx, settingKeyNodeCatalogBootstrapped, "1", now); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// RollbackLegacyPlansAtomic atomically restores backed-up plans to pure legacy bindings mode (node_ids=[]).
func (s *Store) RollbackLegacyPlansAtomic(ctx context.Context, now time.Time) error {
	s.catalogWrites.RLock()
	defer s.catalogWrites.RUnlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	raw, ok, err := getRawSettingTx(ctx, tx, settingKeyNodeCatalogLegacyBackup)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return err
	}
	var snap LegacyPlanBackupSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return err
	}
	for _, oldPlan := range snap.Plans {
		bindings := oldPlan.InboundBindings
		if bindings == nil {
			bindings = []model.PlanInboundBinding{}
		}
		bindJSON, err := json.Marshal(bindings)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE plans
			SET node_ids_json = '[]', inbound_bindings_json = ?, updated_at = ?
			WHERE id = ?
		`, string(bindJSON), formatTime(now), oldPlan.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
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

// BackupPlanConversion captures the exact legacy plan before explicit conversion starts.
// Retries of a partial sync reuse its original backup, and distinct edits keep distinct backups.
func (s *Store) BackupPlanConversion(ctx context.Context, plan model.Plan) error {
	b, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("migration.plan_conversion.%d.%d", plan.ID, plan.UpdatedAt.UnixNano())
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES (?,?,?) ON CONFLICT(key) DO NOTHING`, key, string(b), formatTime(time.Now().UTC()))
	return err
}
