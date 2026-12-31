package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// PlanSyncState records an interrupted multi-user plan update so SyncOnce, subscriptions,
// and retries remain consistent and idempotent until all bound users finish syncing.
type PlanSyncState struct {
	PlanID        int64                `json:"plan_id"`
	BasePlan      model.Plan           `json:"base_plan"`
	TargetPlan    model.Plan           `json:"target_plan"`
	SyncedUserIDs []int64              `json:"synced_user_ids"`
	UserPlans     map[int64]model.Plan `json:"user_plans,omitempty"`
	LastError     string               `json:"last_error"`
	UpdatedAt     time.Time            `json:"updated_at"`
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

func (s *Store) SetUserQuotaOverride(ctx context.Context, userID int64, customTraffic, customDevice bool) error {
	if !customTraffic && !customDevice {
		_, err := s.db.ExecContext(ctx, `DELETE FROM user_quota_overrides WHERE user_id = ?`, userID)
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
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO user_quota_overrides(user_id, custom_traffic_limit, custom_device_limit, updated_at)
		VALUES(?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			custom_traffic_limit = excluded.custom_traffic_limit,
			custom_device_limit = excluded.custom_device_limit,
			updated_at = excluded.updated_at
	`, userID, ct, cd, formatTime(time.Now()))
	return err
}

func (s *Store) GetPlanSyncState(ctx context.Context, planID int64) (*PlanSyncState, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT plan_id, base_plan_json, target_plan_json, synced_user_ids_json, user_plans_json, last_error, updated_at
		FROM plan_sync_state
		WHERE plan_id = ?
	`, planID)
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
	rows, err := s.db.QueryContext(ctx, `
		SELECT plan_id, base_plan_json, target_plan_json, synced_user_ids_json, user_plans_json, last_error, updated_at
		FROM plan_sync_state
	`)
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

func (s *Store) SavePlanSyncState(ctx context.Context, state PlanSyncState) error {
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
	now := state.UpdatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO plan_sync_state(plan_id, base_plan_json, target_plan_json, synced_user_ids_json, user_plans_json, last_error, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(plan_id) DO UPDATE SET
			base_plan_json = excluded.base_plan_json,
			target_plan_json = excluded.target_plan_json,
			synced_user_ids_json = excluded.synced_user_ids_json,
			user_plans_json = excluded.user_plans_json,
			last_error = excluded.last_error,
			updated_at = excluded.updated_at
	`, state.PlanID, string(baseJSON), string(targetJSON), string(idsJSON), string(userPlansJSON), state.LastError, formatTime(now))
	return err
}

func (s *Store) DeletePlanSyncState(ctx context.Context, planID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM plan_sync_state WHERE plan_id = ?`, planID)
	return err
}

func scanPlanSyncState(r rowScanner) (PlanSyncState, error) {
	var st PlanSyncState
	var baseJSON, targetJSON, idsJSON, userPlansJSON, updatedRaw string
	err := r.Scan(&st.PlanID, &baseJSON, &targetJSON, &idsJSON, &userPlansJSON, &st.LastError, &updatedRaw)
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
	if st.BasePlan.InboundBindings == nil {
		st.BasePlan.InboundBindings = []model.PlanInboundBinding{}
	}
	if st.TargetPlan.InboundBindings == nil {
		st.TargetPlan.InboundBindings = []model.PlanInboundBinding{}
	}
	if st.SyncedUserIDs == nil {
		st.SyncedUserIDs = []int64{}
	}
	st.UpdatedAt = parseTime(updatedRaw)
	return st, nil
}
