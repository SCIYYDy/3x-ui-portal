package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

// UserQuotaOverride tracks whether a user's traffic_limit_bytes or device_limit was
// explicitly customized by an admin rather than inherited from their bound plan.
type UserQuotaOverride struct {
	UserID             int64     `json:"user_id"`
	CustomTrafficLimit bool      `json:"custom_traffic_limit"`
	CustomDeviceLimit  bool      `json:"custom_device_limit"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// PlanSyncPendingDelete records an in-flight old-inbound deletion intent and its pre-delete
// raw traffic counters so a network drop, request cancel, or process crash mid-DeleteClient
// can be reconciled against 3x-ui without double-billing remaining inbounds.
type PlanSyncPendingDelete struct {
	InboundID int   `json:"inbound_id"`
	RawUp     int64 `json:"raw_up"`
	RawDown   int64 `json:"raw_down"`
}

// PlanSyncState records an interrupted multi-user plan update so SyncOnce, subscriptions,
// retries, and rollbacks remain consistent and idempotent until all bound users finish syncing.
type PlanSyncState struct {
	PlanID               int64                                `json:"plan_id"`
	BasePlan             model.Plan                           `json:"base_plan"`
	TargetPlan           model.Plan                           `json:"target_plan"`
	SyncedUserIDs        []int64                              `json:"synced_user_ids"`
	UserPlans            map[int64]model.Plan                 `json:"user_plans,omitempty"`
	UserResidualInbounds map[int64][]model.PlanInboundBinding `json:"user_residual_inbounds,omitempty"`
	DirtyUserIDs         []int64                              `json:"dirty_user_ids,omitempty"`
	UserPendingDeletes   map[int64]PlanSyncPendingDelete      `json:"user_pending_deletes,omitempty"`
	LastError            string                               `json:"last_error"`
	UpdatedAt            time.Time                            `json:"updated_at"`
}

// HasSyncedUser reports whether userID has already been synced to TargetPlan.
func (s *PlanSyncState) HasSyncedUser(userID int64) bool {
	if s == nil {
		return false
	}
	for _, id := range s.SyncedUserIDs {
		if id == userID {
			return true
		}
	}
	return false
}

// IsDirtyUser reports whether userID may have mutated retained 3x-ui clients from an
// interrupted reconciliation and therefore requires retained-inbound reconciliation on retry/rollback.
func (s *PlanSyncState) IsDirtyUser(userID int64) bool {
	if s == nil {
		return false
	}
	for _, id := range s.DirtyUserIDs {
		if id == userID {
			return true
		}
	}
	return false
}

// ResidualInboundsForUser returns a defensive copy of any residual newly-added inbounds
// tracked for userID that are not part of userID's active billing plan.
func (s *PlanSyncState) ResidualInboundsForUser(userID int64) []model.PlanInboundBinding {
	if s == nil || len(s.UserResidualInbounds) == 0 {
		return nil
	}
	list := s.UserResidualInbounds[userID]
	if len(list) == 0 {
		return nil
	}
	cp := make([]model.PlanInboundBinding, len(list))
	copy(cp, list)
	return cp
}

// HasUserProgress reports whether userID has any recorded state in this checkpoint.
func (s *PlanSyncState) HasUserProgress(userID int64) bool {
	if s == nil {
		return false
	}
	if s.HasSyncedUser(userID) || s.IsDirtyUser(userID) {
		return true
	}
	if _, ok := s.UserPlans[userID]; ok {
		return true
	}
	if len(s.UserResidualInbounds[userID]) > 0 {
		return true
	}
	if _, ok := s.UserPendingDeletes[userID]; ok {
		return true
	}
	return false
}

// IsEmpty reports whether no user holds diverged plan state, residual inbounds, dirty flags, or pending deletes.
func (s *PlanSyncState) IsEmpty() bool {
	if s == nil {
		return true
	}
	return len(s.SyncedUserIDs) == 0 &&
		len(s.UserPlans) == 0 &&
		len(s.UserResidualInbounds) == 0 &&
		len(s.DirtyUserIDs) == 0 &&
		len(s.UserPendingDeletes) == 0
}

// RemoveUser scrubs all tracked sync progress, intermediate plans, residuals, and dirty flags
// for userID. It reports whether any entry was removed.
func (s *PlanSyncState) RemoveUser(userID int64) bool {
	if s == nil {
		return false
	}
	changed := false
	if len(s.SyncedUserIDs) > 0 {
		filtered := s.SyncedUserIDs[:0]
		for _, id := range s.SyncedUserIDs {
			if id == userID {
				changed = true
				continue
			}
			filtered = append(filtered, id)
		}
		s.SyncedUserIDs = filtered
	}
	if _, ok := s.UserPlans[userID]; ok {
		delete(s.UserPlans, userID)
		changed = true
	}
	if _, ok := s.UserResidualInbounds[userID]; ok {
		delete(s.UserResidualInbounds, userID)
		changed = true
	}
	if _, ok := s.UserPendingDeletes[userID]; ok {
		delete(s.UserPendingDeletes, userID)
		changed = true
	}
	if len(s.DirtyUserIDs) > 0 {
		filtered := s.DirtyUserIDs[:0]
		for _, id := range s.DirtyUserIDs {
			if id == userID {
				changed = true
				continue
			}
			filtered = append(filtered, id)
		}
		s.DirtyUserIDs = filtered
	}
	return changed
}

// EffectivePlanForUser returns the plan definition currently active for userID, accounting for
// any in-progress or partially-failed plan sync checkpoint.
func (s *PlanSyncState) EffectivePlanForUser(userID int64, plan model.Plan) model.Plan {
	if s == nil || s.PlanID != plan.ID {
		return plan
	}
	return s.effectiveMemberPlan(userID, s.HasSyncedUser(userID))
}

func (s *PlanSyncState) effectiveMemberPlan(userID int64, synced bool) model.Plan {
	if customPlan, ok := s.UserPlans[userID]; ok {
		return customPlan
	}
	if synced {
		return s.TargetPlan
	}
	return s.BasePlan
}

// PlanCatalogCommitGuard protects plan commits (CreatePlan / CommitPlanSyncFinal) from
// overwriting concurrent node catalog or CF pool updates with stale bindings expanded earlier.
type PlanCatalogCommitGuard struct {
	ExpectedCatalogVersion int64
	ExpectedPoolVersion    int64
	// Reexpand recomputes materialized inbound bindings against the latest catalog and pool
	// inside the SQLite transaction. Returning complete=false leaves bindings unchanged and
	// marks plan_projection_state_v1 pending so background recovery refreshes them.
	Reexpand func(nodeIDs []int, cat model.NodeCatalog, pool model.CFPool) (bindings []model.PlanInboundBinding, complete bool, err error)
}

// PlanSyncUserCommit describes an atomic per-user completion write during plan synchronization.
type PlanSyncUserCommit struct {
	PlanID               int64
	UpdateUser           bool
	User                 model.User
	UpdateTrafficAndRaw  bool
	RawTrafficUp         int64
	RawTrafficDown       int64
	PersistQuotaOverride bool
	CustomTrafficLimit   bool
	CustomDeviceLimit    bool
	Checkpoint           *PlanSyncState
	DeleteCheckpoint     bool
}

// AdminUserUpdateCommit describes an atomic admin user update together with quota-override
// persistence and stale plan_sync_state scrubbing.
type AdminUserUpdateCommit struct {
	User                model.User
	UpdateTrafficAndRaw bool
	RawTrafficUp        int64
	RawTrafficDown      int64
	CustomTrafficLimit  bool
	CustomDeviceLimit   bool
	ScrubPlanIDs        []int64
}

func (s *Store) ensurePlanSyncSchema(ctx context.Context) error {
	schema := `
CREATE TABLE IF NOT EXISTS user_quota_overrides (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	custom_traffic_limit INTEGER NOT NULL DEFAULT 0,
	custom_device_limit INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS plan_sync_state (
	plan_id INTEGER PRIMARY KEY REFERENCES plans(id) ON DELETE CASCADE,
	base_plan_json TEXT NOT NULL,
	target_plan_json TEXT NOT NULL,
	synced_user_ids_json TEXT NOT NULL DEFAULT '[]',
	user_plans_json TEXT NOT NULL DEFAULT '{}',
	user_residual_inbounds_json TEXT NOT NULL DEFAULT '{}',
	dirty_user_ids_json TEXT NOT NULL DEFAULT '[]',
	user_pending_deletes_json TEXT NOT NULL DEFAULT '{}',
	last_error TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);
`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create plan sync tables: %w", err)
	}
	if _, err := s.ensureColumn(ctx, "plan_sync_state", "user_plans_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return fmt.Errorf("ensure plan_sync_state.user_plans_json: %w", err)
	}
	if _, err := s.ensureColumn(ctx, "plan_sync_state", "user_residual_inbounds_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return fmt.Errorf("ensure plan_sync_state.user_residual_inbounds_json: %w", err)
	}
	if _, err := s.ensureColumn(ctx, "plan_sync_state", "dirty_user_ids_json", "TEXT NOT NULL DEFAULT '[]'"); err != nil {
		return fmt.Errorf("ensure plan_sync_state.dirty_user_ids_json: %w", err)
	}
	if _, err := s.ensureColumn(ctx, "plan_sync_state", "user_pending_deletes_json", "TEXT NOT NULL DEFAULT '{}'"); err != nil {
		return fmt.Errorf("ensure plan_sync_state.user_pending_deletes_json: %w", err)
	}
	return nil
}

// ListUsersByPlanID returns all users currently bound to planID, ordered deterministically by id ASC.
func (s *Store) ListUsersByPlanID(ctx context.Context, planID int64) ([]model.User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userSelectCols+` FROM users u LEFT JOIN plans p ON p.id = u.plan_id WHERE u.plan_id = ? ORDER BY u.id ASC`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	if list == nil {
		list = []model.User{}
	}
	return list, rows.Err()
}

// PlanNameExistsExcludingID reports whether another plan (id != excludeID) already uses name.
func (s *Store) PlanNameExistsExcludingID(ctx context.Context, name string, excludeID int64) (bool, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM plans WHERE name = ? AND id != ?`, strings.TrimSpace(name), excludeID).Scan(&cnt)
	if err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func (s *Store) GetUserQuotaOverride(ctx context.Context, userID int64) (UserQuotaOverride, error) {
	var out UserQuotaOverride
	var customTraffic, customDevice int
	var updatedRaw string
	err := s.db.QueryRowContext(ctx, `
		SELECT user_id, custom_traffic_limit, custom_device_limit, updated_at
		FROM user_quota_overrides
		WHERE user_id = ?
	`, userID).Scan(&out.UserID, &customTraffic, &customDevice, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return UserQuotaOverride{UserID: userID}, nil
	}
	if err != nil {
		return UserQuotaOverride{}, err
	}
	out.CustomTrafficLimit = customTraffic != 0
	out.CustomDeviceLimit = customDevice != 0
	out.UpdatedAt = parseTime(updatedRaw)
	return out, nil
}

// ListUserQuotaOverridesByPlanID loads explicit quota override flags for all users bound to planID.
func (s *Store) ListUserQuotaOverridesByPlanID(ctx context.Context, planID int64) (map[int64]UserQuotaOverride, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT o.user_id, o.custom_traffic_limit, o.custom_device_limit, o.updated_at
		FROM user_quota_overrides o
		INNER JOIN users u ON u.id = o.user_id
		WHERE u.plan_id = ?
	`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	res := make(map[int64]UserQuotaOverride)
	for rows.Next() {
		var o UserQuotaOverride
		var ct, cd int
		var updatedRaw string
		if err := rows.Scan(&o.UserID, &ct, &cd, &updatedRaw); err != nil {
			return nil, err
		}
		o.CustomTrafficLimit = ct != 0
		o.CustomDeviceLimit = cd != 0
		o.UpdatedAt = parseTime(updatedRaw)
		res[o.UserID] = o
	}
	return res, rows.Err()
}

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func setUserQuotaOverrideExec(ctx context.Context, ex sqlExecer, userID int64, customTraffic, customDevice bool) error {
	if !customTraffic && !customDevice {
		_, err := ex.ExecContext(ctx, `DELETE FROM user_quota_overrides WHERE user_id = ?`, userID)
		return err
	}
	ct := 0
	if customTraffic {
		ct = 1
	}
	cd := 0
	if customDevice {
		cd = 1
	}
	_, err := ex.ExecContext(ctx, `
		INSERT INTO user_quota_overrides(user_id, custom_traffic_limit, custom_device_limit, updated_at)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			custom_traffic_limit = excluded.custom_traffic_limit,
			custom_device_limit = excluded.custom_device_limit,
			updated_at = excluded.updated_at
	`, userID, ct, cd, formatTime(time.Now()))
	return err
}

func (s *Store) SetUserQuotaOverride(ctx context.Context, userID int64, customTraffic, customDevice bool) error {
	return setUserQuotaOverrideExec(ctx, s.db, userID, customTraffic, customDevice)
}

const planSyncStateSelectCols = `plan_id, base_plan_json, target_plan_json, synced_user_ids_json, user_plans_json, user_residual_inbounds_json, dirty_user_ids_json, user_pending_deletes_json, last_error, updated_at`

func (s *Store) GetPlanSyncState(ctx context.Context, planID int64) (*PlanSyncState, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+planSyncStateSelectCols+` FROM plan_sync_state WHERE plan_id = ?`, planID)
	st, err := scanPlanSyncState(row)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func getPlanSyncStateTx(ctx context.Context, tx *sql.Tx, planID int64) (*PlanSyncState, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+planSyncStateSelectCols+` FROM plan_sync_state WHERE plan_id = ?`, planID)
	st, err := scanPlanSyncState(row)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *Store) ListPlanSyncStates(ctx context.Context) (map[int64]*PlanSyncState, error) {
	return listPlanSyncStates(ctx, s.db)
}

func listPlanSyncStates(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) (map[int64]*PlanSyncState, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+planSyncStateSelectCols+` FROM plan_sync_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64]*PlanSyncState)
	for rows.Next() {
		st, err := scanPlanSyncState(rows)
		if err != nil {
			return nil, err
		}
		cp := st
		out[st.PlanID] = &cp
	}
	return out, rows.Err()
}

func savePlanSyncStateExec(ctx context.Context, ex sqlExecer, state PlanSyncState) error {
	baseJSON, err := json.Marshal(state.BasePlan)
	if err != nil {
		return err
	}
	targetJSON, err := json.Marshal(state.TargetPlan)
	if err != nil {
		return err
	}
	ids := state.SyncedUserIDs
	if ids == nil {
		ids = []int64{}
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	userPlans := state.UserPlans
	if userPlans == nil {
		userPlans = map[int64]model.Plan{}
	}
	userPlansJSON, err := json.Marshal(userPlans)
	if err != nil {
		return err
	}
	residuals := state.UserResidualInbounds
	if residuals == nil {
		residuals = map[int64][]model.PlanInboundBinding{}
	}
	residualsJSON, err := json.Marshal(residuals)
	if err != nil {
		return err
	}
	dirtyIDs := state.DirtyUserIDs
	if dirtyIDs == nil {
		dirtyIDs = []int64{}
	}
	dirtyJSON, err := json.Marshal(dirtyIDs)
	if err != nil {
		return err
	}
	pendingDeletes := state.UserPendingDeletes
	if pendingDeletes == nil {
		pendingDeletes = map[int64]PlanSyncPendingDelete{}
	}
	pendingDeletesJSON, err := json.Marshal(pendingDeletes)
	if err != nil {
		return err
	}
	now := state.UpdatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err = ex.ExecContext(ctx, `
		INSERT INTO plan_sync_state(
			plan_id, base_plan_json, target_plan_json, synced_user_ids_json,
			user_plans_json, user_residual_inbounds_json, dirty_user_ids_json, user_pending_deletes_json,
			last_error, updated_at
		)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(plan_id) DO UPDATE SET
			base_plan_json = excluded.base_plan_json,
			target_plan_json = excluded.target_plan_json,
			synced_user_ids_json = excluded.synced_user_ids_json,
			user_plans_json = excluded.user_plans_json,
			user_residual_inbounds_json = excluded.user_residual_inbounds_json,
			dirty_user_ids_json = excluded.dirty_user_ids_json,
			user_pending_deletes_json = excluded.user_pending_deletes_json,
			last_error = excluded.last_error,
			updated_at = excluded.updated_at
	`, state.PlanID, string(baseJSON), string(targetJSON), string(idsJSON),
		string(userPlansJSON), string(residualsJSON), string(dirtyJSON), string(pendingDeletesJSON),
		state.LastError, formatTime(now))
	return err
}

func (s *Store) SavePlanSyncState(ctx context.Context, state PlanSyncState) error {
	return savePlanSyncStateExec(ctx, s.db, state)
}

func deletePlanSyncStateExec(ctx context.Context, ex sqlExecer, planID int64) error {
	_, err := ex.ExecContext(ctx, `DELETE FROM plan_sync_state WHERE plan_id = ?`, planID)
	return err
}

func (s *Store) DeletePlanSyncState(ctx context.Context, planID int64) error {
	return deletePlanSyncStateExec(ctx, s.db, planID)
}

func updateUserTrafficWithRawExec(ctx context.Context, ex sqlExecer, userID int64, billedUp, billedDown, rawUp, rawDown int64) error {
	if billedUp < 0 {
		billedUp = 0
	}
	if billedDown < 0 {
		billedDown = 0
	}
	if rawUp < 0 {
		rawUp = 0
	}
	if rawDown < 0 {
		rawDown = 0
	}
	total := model.SaturatingAddInt64(billedUp, billedDown)
	res, err := ex.ExecContext(ctx, `
		UPDATE users
		SET traffic_up_bytes = ?, traffic_down_bytes = ?, traffic_used_bytes = ?,
		    raw_traffic_up_bytes = ?, raw_traffic_down_bytes = ?, updated_at = ?
		WHERE id = ?
	`, billedUp, billedDown, total, rawUp, rawDown, formatTime(time.Now()), userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func updateUserAdminFieldsExec(ctx context.Context, ex sqlExecer, u model.User, withTrafficAndRaw bool, rawUp, rawDown int64) error {
	if withTrafficAndRaw {
		billedUp := u.TrafficUpBytes
		if billedUp < 0 {
			billedUp = 0
		}
		billedDown := u.TrafficDownBytes
		if billedDown < 0 {
			billedDown = 0
		}
		totalUsed := model.SaturatingAddInt64(billedUp, billedDown)
		if rawUp < 0 {
			rawUp = 0
		}
		if rawDown < 0 {
			rawDown = 0
		}
		res, err := ex.ExecContext(ctx, `
			UPDATE users
			SET status = ?, plan_id = ?, traffic_limit_bytes = ?, device_limit = ?, expires_at = ?, next_reset_at = ?,
			    traffic_up_bytes = ?, traffic_down_bytes = ?, traffic_used_bytes = ?,
			    raw_traffic_up_bytes = ?, raw_traffic_down_bytes = ?, updated_at = ?
			WHERE id = ?
		`, u.Status, u.PlanID, u.TrafficLimitBytes, u.DeviceLimit, formatTimePtr(u.ExpiresAt), formatTimePtr(u.NextResetAt),
			billedUp, billedDown, totalUsed, rawUp, rawDown, formatTime(time.Now()), u.ID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrNotFound
		}
		return nil
	}

	res, err := ex.ExecContext(ctx, `
		UPDATE users
		SET status = ?, plan_id = ?, traffic_limit_bytes = ?, device_limit = ?, expires_at = ?, next_reset_at = ?, updated_at = ?
		WHERE id = ?
	`, u.Status, u.PlanID, u.TrafficLimitBytes, u.DeviceLimit, formatTimePtr(u.ExpiresAt), formatTimePtr(u.NextResetAt), formatTime(time.Now()), u.ID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CommitPlanSyncUserTrafficAndState atomically persists a user's settled traffic & adjusted raw baseline
// together with the updated plan_sync_state checkpoint (used before and after each deleted old inbound).
func (s *Store) CommitPlanSyncUserTrafficAndState(
	ctx context.Context,
	userID int64,
	billedUp, billedDown, rawUp, rawDown int64,
	state *PlanSyncState,
) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := updateUserTrafficWithRawExec(ctx, tx, userID, billedUp, billedDown, rawUp, rawDown); err != nil {
		return err
	}
	if state != nil {
		if state.IsEmpty() {
			if err := deletePlanSyncStateExec(ctx, tx, state.PlanID); err != nil {
				return err
			}
		} else {
			if err := savePlanSyncStateExec(ctx, tx, *state); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// CommitPlanSyncUserCompletion atomically commits one user's post-sync DB fields, detected legacy
// quota overrides, and updated plan_sync_state checkpoint in a single SQLite transaction.
func (s *Store) CommitPlanSyncUserCompletion(ctx context.Context, c PlanSyncUserCommit) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if c.PersistQuotaOverride {
		if err := setUserQuotaOverrideExec(ctx, tx, c.User.ID, c.CustomTrafficLimit, c.CustomDeviceLimit); err != nil {
			return err
		}
	}
	if c.UpdateUser {
		if err := updateUserAdminFieldsExec(ctx, tx, c.User, c.UpdateTrafficAndRaw, c.RawTrafficUp, c.RawTrafficDown); err != nil {
			return err
		}
	}
	if c.Checkpoint != nil && !c.Checkpoint.IsEmpty() {
		if err := savePlanSyncStateExec(ctx, tx, *c.Checkpoint); err != nil {
			return err
		}
	} else if c.DeleteCheckpoint {
		if err := deletePlanSyncStateExec(ctx, tx, c.PlanID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CommitPlanSyncFinal atomically publishes the updated plan definition (including node_ids_json
// and inbound_bindings_json) and deletes its plan_sync_state checkpoint in a single SQLite transaction.
func (s *Store) CommitPlanSyncFinal(ctx context.Context, p model.Plan) (model.Plan, error) {
	updated, _, err := s.CommitPlanSyncFinalWithCatalogGuard(ctx, p, nil)
	return updated, err
}

// CommitPlanSyncFinalWithCatalogGuard atomically publishes the updated plan definition (including
// node_ids_json and inbound_bindings_json), reconciles against concurrent catalog/CF-pool updates
// when guard is provided, and deletes the plan_sync_state checkpoint in a single SQLite transaction.
// It returns needsProjectionRecovery=true when a concurrent catalog/pool update could not be
// re-expanded in-transaction and was marked pending in plan_projection_state_v1.
func (s *Store) CommitPlanSyncFinalWithCatalogGuard(ctx context.Context, p model.Plan, guard *PlanCatalogCommitGuard) (model.Plan, bool, error) {
	now := time.Now().UTC()
	p.Name = strings.TrimSpace(p.Name)
	if p.ResetCycle == "" {
		p.ResetCycle = model.ResetCycleMonthly
	}
	rateX10, err := resolvePlanTrafficRateX10(p.TrafficRate)
	if err != nil {
		return model.Plan{}, false, err
	}
	p.TrafficRate = model.TrafficRateFromX10(rateX10)
	if p.NodeIDs == nil {
		p.NodeIDs = []int{}
	}
	if p.InboundBindings == nil {
		p.InboundBindings = []model.PlanInboundBinding{}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Plan{}, false, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	needsProjectionRecovery := false
	var txCat model.NodeCatalog
	var txPool model.CFPool
	if len(p.NodeIDs) > 0 && guard != nil {
		txCat, err = getNodeCatalogTx(ctx, tx)
		if err != nil {
			return model.Plan{}, false, err
		}
		txPool, err = getCFPoolTx(ctx, tx)
		if err != nil {
			return model.Plan{}, false, err
		}
		if txCat.Version != guard.ExpectedCatalogVersion || txPool.Version != guard.ExpectedPoolVersion {
			if guard.Reexpand != nil {
				freshBindings, complete, rErr := guard.Reexpand(p.NodeIDs, txCat, txPool)
				if rErr == nil && complete {
					if freshBindings == nil {
						freshBindings = []model.PlanInboundBinding{}
					}
					p.InboundBindings = freshBindings
				} else {
					needsProjectionRecovery = true
				}
			} else {
				needsProjectionRecovery = true
			}
		}
	}

	nodeIDsJSON, err := json.Marshal(p.NodeIDs)
	if err != nil {
		return model.Plan{}, false, err
	}
	bindJSON, err := json.Marshal(p.InboundBindings)
	if err != nil {
		return model.Plan{}, false, err
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE plans
		SET name = ?, description = ?, traffic_limit_gb = ?, traffic_rate_x10 = ?, valid_days = ?, device_limit = ?, reset_cycle = ?, node_ids_json = ?, inbound_bindings_json = ?, updated_at = ?
		WHERE id = ?
	`, p.Name, p.Description, p.TrafficLimitGB, rateX10, p.ValidDays, p.DeviceLimit, p.ResetCycle, string(nodeIDsJSON), string(bindJSON), formatTime(now), p.ID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.Plan{}, false, ErrConflict
		}
		return model.Plan{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.Plan{}, false, ErrNotFound
	}
	if err := deletePlanSyncStateExec(ctx, tx, p.ID); err != nil {
		return model.Plan{}, false, fmt.Errorf("delete plan sync checkpoint: %w", err)
	}
	if needsProjectionRecovery {
		projState, pErr := getPlanProjectionStateTx(ctx, tx)
		if pErr != nil {
			return model.Plan{}, false, pErr
		}
		if txCat.Version != guard.ExpectedCatalogVersion && projState.AppliedCatalogVersion >= txCat.Version {
			projState.AppliedCatalogVersion = guard.ExpectedCatalogVersion
		}
		if txPool.Version != guard.ExpectedPoolVersion && projState.AppliedPoolVersion >= txPool.Version {
			projState.AppliedPoolVersion = guard.ExpectedPoolVersion
		}
		projState.LastError = "套餐保存期间节点目录或 CF 地址池发生并发更新，套餐绑定投影待刷新恢复"
		if err := savePlanProjectionStateTx(ctx, tx, projState, now); err != nil {
			return model.Plan{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return model.Plan{}, false, err
	}
	updated, err := s.GetPlan(ctx, p.ID)
	return updated, needsProjectionRecovery, err
}

func removeUserFromPlanSyncStateTx(ctx context.Context, tx *sql.Tx, planID, userID int64) error {
	if planID <= 0 {
		return nil
	}
	st, err := getPlanSyncStateTx(ctx, tx, planID)
	if err != nil {
		return err
	}
	if st == nil {
		return nil
	}
	if !st.RemoveUser(userID) {
		return nil
	}
	if st.IsEmpty() {
		return deletePlanSyncStateExec(ctx, tx, planID)
	}
	st.UpdatedAt = time.Now().UTC()
	return savePlanSyncStateExec(ctx, tx, *st)
}

// CommitAdminUserUpdateWithSyncCleanup atomically persists admin user updates, quota overrides,
// and scrubs any stale user progress from plan_sync_state for the specified plans.
func (s *Store) CommitAdminUserUpdateWithSyncCleanup(ctx context.Context, c AdminUserUpdateCommit) (model.User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.User{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := updateUserAdminFieldsExec(ctx, tx, c.User, c.UpdateTrafficAndRaw, c.RawTrafficUp, c.RawTrafficDown); err != nil {
		return model.User{}, err
	}
	if err := setUserQuotaOverrideExec(ctx, tx, c.User.ID, c.CustomTrafficLimit, c.CustomDeviceLimit); err != nil {
		return model.User{}, err
	}
	seen := make(map[int64]bool, len(c.ScrubPlanIDs))
	scrubIDs := make([]int64, 0, len(c.ScrubPlanIDs))
	for _, pid := range c.ScrubPlanIDs {
		if pid > 0 && !seen[pid] {
			seen[pid] = true
			scrubIDs = append(scrubIDs, pid)
		}
	}
	sort.Slice(scrubIDs, func(i, j int) bool { return scrubIDs[i] < scrubIDs[j] })
	for _, pid := range scrubIDs {
		if err := removeUserFromPlanSyncStateTx(ctx, tx, pid, c.User.ID); err != nil {
			return model.User{}, fmt.Errorf("scrub plan %d sync state: %w", pid, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return model.User{}, err
	}
	return s.GetUserByID(ctx, c.User.ID)
}

// DeleteUserAndScrubPlanSyncState atomically deletes a user and removes any stale entries
// for that user from their plan's plan_sync_state checkpoint.
func (s *Store) DeleteUserAndScrubPlanSyncState(ctx context.Context, userID int64, planID *int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if planID != nil && *planID > 0 {
		if err := removeUserFromPlanSyncStateTx(ctx, tx, *planID, userID); err != nil {
			return fmt.Errorf("scrub plan %d sync state: %w", *planID, err)
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func scanPlanSyncState(r rowScanner) (PlanSyncState, error) {
	var st PlanSyncState
	var baseJSON, targetJSON, idsJSON, userPlansJSON, residualsJSON, dirtyJSON, pendingDelJSON, updatedRaw string
	err := r.Scan(&st.PlanID, &baseJSON, &targetJSON, &idsJSON, &userPlansJSON, &residualsJSON, &dirtyJSON, &pendingDelJSON, &st.LastError, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return PlanSyncState{}, ErrNotFound
	}
	if err != nil {
		return PlanSyncState{}, err
	}
	if err := json.Unmarshal([]byte(baseJSON), &st.BasePlan); err != nil {
		return PlanSyncState{}, fmt.Errorf("decode base_plan_json: %w", err)
	}
	if err := json.Unmarshal([]byte(targetJSON), &st.TargetPlan); err != nil {
		return PlanSyncState{}, fmt.Errorf("decode target_plan_json: %w", err)
	}
	if err := json.Unmarshal([]byte(idsJSON), &st.SyncedUserIDs); err != nil {
		return PlanSyncState{}, fmt.Errorf("decode synced_user_ids_json: %w", err)
	}
	if strings.TrimSpace(userPlansJSON) != "" {
		if err := json.Unmarshal([]byte(userPlansJSON), &st.UserPlans); err != nil {
			return PlanSyncState{}, fmt.Errorf("decode user_plans_json: %w", err)
		}
	}
	if strings.TrimSpace(residualsJSON) != "" {
		if err := json.Unmarshal([]byte(residualsJSON), &st.UserResidualInbounds); err != nil {
			return PlanSyncState{}, fmt.Errorf("decode user_residual_inbounds_json: %w", err)
		}
	}
	if strings.TrimSpace(dirtyJSON) != "" {
		if err := json.Unmarshal([]byte(dirtyJSON), &st.DirtyUserIDs); err != nil {
			return PlanSyncState{}, fmt.Errorf("decode dirty_user_ids_json: %w", err)
		}
	}
	if strings.TrimSpace(pendingDelJSON) != "" {
		if err := json.Unmarshal([]byte(pendingDelJSON), &st.UserPendingDeletes); err != nil {
			return PlanSyncState{}, fmt.Errorf("decode user_pending_deletes_json: %w", err)
		}
	}
	if st.BasePlan.InboundBindings == nil {
		st.BasePlan.InboundBindings = []model.PlanInboundBinding{}
	}
	if st.TargetPlan.InboundBindings == nil {
		st.TargetPlan.InboundBindings = []model.PlanInboundBinding{}
	}
	if st.SyncedUserIDs == nil {
		st.SyncedUserIDs = []int64{}
	}
	if st.DirtyUserIDs == nil {
		st.DirtyUserIDs = []int64{}
	}
	st.UpdatedAt = parseTime(updatedRaw)
	return st, nil
}
