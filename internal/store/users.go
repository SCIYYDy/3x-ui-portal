package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = ?`, model.RoleAdmin).Scan(&cnt)
	return cnt, err
}

func (s *Store) CreateUser(ctx context.Context, u model.User) (model.User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.User{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	id, err := insertUserTx(ctx, tx, u)
	if err != nil {
		return model.User{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.User{}, err
	}
	return s.GetUserByID(ctx, id)
}

// CreateFirstAdmin atomically checks that no admin account exists yet and creates the initial admin.
func (s *Store) CreateFirstAdmin(ctx context.Context, u model.User) (model.User, error) {
	u.Role = model.RoleAdmin
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.User{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var cnt int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = ?`, model.RoleAdmin).Scan(&cnt); err != nil {
		return model.User{}, err
	}
	if cnt > 0 {
		return model.User{}, ErrAdminExists
	}

	id, err := insertUserTx(ctx, tx, u)
	if err != nil {
		return model.User{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.User{}, err
	}
	return s.GetUserByID(ctx, id)
}

func insertUserTx(ctx context.Context, tx *sql.Tx, u model.User) (int64, error) {
	now := time.Now().UTC()
	u.Username = strings.TrimSpace(u.Username)
	if u.Role == "" {
		u.Role = model.RoleMember
	}
	if u.Status == "" {
		u.Status = model.UserStatusActive
	}
	if u.XUIEmail == "" {
		u.XUIEmail = u.Username
	}

	var dupCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE LOWER(username) = LOWER(?)`, u.Username).Scan(&dupCount); err != nil {
		return 0, err
	}
	if dupCount > 0 {
		return 0, ErrUsernameExists
	}

	devJSON, _ := json.Marshal(u.Devices)
	if len(devJSON) == 0 || string(devJSON) == "null" {
		devJSON = []byte("[]")
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO users(
			username, password_hash, role, status, plan_id, sub_token, client_uuid, xui_email,
			traffic_limit_bytes, traffic_used_bytes, traffic_up_bytes, traffic_down_bytes,
			raw_traffic_up_bytes, raw_traffic_down_bytes,
			device_limit, devices_json, expires_at, next_reset_at, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		u.Username, u.PasswordHash, u.Role, u.Status, u.PlanID, u.SubToken, u.ClientUUID, u.XUIEmail,
		u.TrafficLimitBytes, u.TrafficUsedBytes, u.TrafficUpBytes, u.TrafficDownBytes,
		u.RawTrafficUpBytes, u.RawTrafficDownBytes,
		u.DeviceLimit, string(devJSON), formatTimePtr(u.ExpiresAt), formatTimePtr(u.NextResetAt),
		formatTime(now), formatTime(now),
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrUsernameExists
		}
		return 0, err
	}
	return res.LastInsertId()
}

type RegisterMemberParams struct {
	InviteCode   string
	Username     string
	PasswordHash string
	SubToken     string
	ClientUUID   string
	ClientIP     string
	Now          time.Time
}

// RegisterMemberWithInvite atomically validates & consumes an invite code, creates the member user
// bound to the invite's plan, and records invite usage inside a single SQLite transaction.
func (s *Store) RegisterMemberWithInvite(ctx context.Context, params RegisterMemberParams) (model.User, model.Plan, int64, error) {
	now := params.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	code := strings.TrimSpace(params.InviteCode)
	username := strings.TrimSpace(params.Username)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.User{}, model.Plan{}, 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var inv model.InviteCode
	var exp sql.NullString
	var createdRaw string
	err = tx.QueryRowContext(ctx, `
		SELECT id, code, plan_id, expires_at, max_uses, used_count, status, note, created_at
		FROM invite_codes WHERE code = ?
	`, code).Scan(&inv.ID, &inv.Code, &inv.PlanID, &exp, &inv.MaxUses, &inv.UsedCount, &inv.Status, &inv.Note, &createdRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, model.Plan{}, 0, ErrInviteInvalid
	}
	if err != nil {
		return model.User{}, model.Plan{}, 0, err
	}
	inv.ExpiresAt = parseNullTime(exp)

	if inv.Status != model.InviteStatusActive {
		return model.User{}, model.Plan{}, 0, ErrInviteRevoked
	}
	if inv.ExpiresAt != nil && !now.Before(*inv.ExpiresAt) {
		return model.User{}, model.Plan{}, 0, ErrInviteExpired
	}
	if inv.MaxUses > 0 && inv.UsedCount >= inv.MaxUses {
		return model.User{}, model.Plan{}, 0, ErrInviteExhausted
	}

	// Enforce case-insensitive username uniqueness before consuming invite usage
	var dupCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE LOWER(username) = LOWER(?)`, username).Scan(&dupCount); err != nil {
		return model.User{}, model.Plan{}, 0, err
	}
	if dupCount > 0 {
		return model.User{}, model.Plan{}, 0, ErrUsernameExists
	}

	// Guarded atomic increment
	res, err := tx.ExecContext(ctx, `
		UPDATE invite_codes
		SET used_count = used_count + 1
		WHERE id = ? AND status = ? AND (max_uses = 0 OR used_count < max_uses)
	`, inv.ID, model.InviteStatusActive)
	if err != nil {
		return model.User{}, model.Plan{}, 0, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return model.User{}, model.Plan{}, 0, ErrInviteExhausted
	}

	// Load plan
	planRow := tx.QueryRowContext(ctx, `SELECT `+planSelectCols+` FROM plans WHERE id = ?`, inv.PlanID)
	plan, err := scanPlan(planRow)
	if err != nil {
		return model.User{}, model.Plan{}, 0, err
	}

	var expiresAt *time.Time
	if plan.ValidDays > 0 {
		e := now.Add(time.Duration(plan.ValidDays) * 24 * time.Hour)
		expiresAt = &e
	}
	nextResetAt := model.ComputeNextReset(now, plan.ResetCycle)
	planID := plan.ID

	insRes, err := tx.ExecContext(ctx, `
		INSERT INTO users(
			username, password_hash, role, status, plan_id, sub_token, client_uuid, xui_email,
			traffic_limit_bytes, traffic_used_bytes, traffic_up_bytes, traffic_down_bytes,
			raw_traffic_up_bytes, raw_traffic_down_bytes,
			device_limit, devices_json, expires_at, next_reset_at, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, 0, 0, ?, '[]', ?, ?, ?, ?)
	`,
		username, params.PasswordHash, model.RoleMember, model.UserStatusActive, planID,
		params.SubToken, params.ClientUUID, username,
		plan.TrafficLimitBytes(), plan.DeviceLimit,
		formatTimePtr(expiresAt), formatTimePtr(nextResetAt),
		formatTime(now), formatTime(now),
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.User{}, model.Plan{}, 0, ErrUsernameExists
		}
		return model.User{}, model.Plan{}, 0, err
	}
	userID, err := insRes.LastInsertId()
	if err != nil {
		return model.User{}, model.Plan{}, 0, err
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO invite_usages(invite_id, user_id, used_at, client_ip)
		VALUES(?, ?, ?, ?)
	`, inv.ID, userID, formatTime(now), params.ClientIP)
	if err != nil {
		return model.User{}, model.Plan{}, 0, err
	}

	if err := tx.Commit(); err != nil {
		return model.User{}, model.Plan{}, 0, err
	}

	user, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return model.User{}, model.Plan{}, 0, err
	}
	return user, plan, inv.ID, nil
}

// RollbackMemberRegistration removes a newly created user and restores invite code usage count
// if downstream 3x-ui provisioning fails.
func (s *Store) RollbackMemberRegistration(ctx context.Context, userID, inviteID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE invite_codes SET used_count = CASE WHEN used_count > 0 THEN used_count - 1 ELSE 0 END WHERE id = ?`, inviteID); err != nil {
		return err
	}
	return tx.Commit()
}

const userSelectCols = `
	u.id, u.username, u.password_hash, u.role, u.status, u.plan_id, COALESCE(p.name, ''),
	u.sub_token, u.client_uuid, u.xui_email,
	u.traffic_limit_bytes, u.traffic_used_bytes, u.traffic_up_bytes, u.traffic_down_bytes,
	u.raw_traffic_up_bytes, u.raw_traffic_down_bytes,
	u.device_limit, COALESCE((SELECT COUNT(*) FROM user_devices ud WHERE ud.user_id = u.id), 0),
	u.devices_json, u.expires_at, u.next_reset_at, u.created_at, u.updated_at
`

func (s *Store) GetUserByID(ctx context.Context, id int64) (model.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users u LEFT JOIN plans p ON p.id = u.plan_id WHERE u.id = ?`, id)
	return scanUser(row)
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (model.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users u LEFT JOIN plans p ON p.id = u.plan_id WHERE u.username = ?`, strings.TrimSpace(username))
	return scanUser(row)
}

func (s *Store) GetUserBySubToken(ctx context.Context, token string) (model.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users u LEFT JOIN plans p ON p.id = u.plan_id WHERE u.sub_token = ?`, strings.TrimSpace(token))
	return scanUser(row)
}

func (s *Store) ListUsers(ctx context.Context) ([]model.User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userSelectCols+` FROM users u LEFT JOIN plans p ON p.id = u.plan_id ORDER BY u.id DESC`)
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

func (s *Store) UpdateUserPassword(ctx context.Context, userID int64, passwordHash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, passwordHash, formatTime(time.Now()), userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateUserStatus(ctx context.Context, userID int64, status string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET status = ?, updated_at = ? WHERE id = ?`, status, formatTime(time.Now()), userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateUserSubCredentials(ctx context.Context, userID int64, subToken, clientUUID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE users SET sub_token = ?, client_uuid = ?, updated_at = ? WHERE id = ?`, subToken, clientUUID, formatTime(time.Now()), userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateUserTraffic(ctx context.Context, userID int64, up, down int64) error {
	return s.UpdateUserTrafficWithRaw(ctx, userID, up, down, up, down)
}

func (s *Store) UpdateUserTrafficWithRaw(ctx context.Context, userID int64, billedUp, billedDown, rawUp, rawDown int64) error {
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
	res, err := s.db.ExecContext(ctx, `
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

func (s *Store) UpdateUserAdminFields(ctx context.Context, u model.User) (model.User, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE users
		SET status = ?, plan_id = ?, traffic_limit_bytes = ?, device_limit = ?, expires_at = ?, next_reset_at = ?, updated_at = ?
		WHERE id = ?
	`, u.Status, u.PlanID, u.TrafficLimitBytes, u.DeviceLimit, formatTimePtr(u.ExpiresAt), formatTimePtr(u.NextResetAt), formatTime(time.Now()), u.ID)
	if err != nil {
		return model.User{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.User{}, ErrNotFound
	}
	return s.GetUserByID(ctx, u.ID)
}

// UpdateUserAdminFieldsWithRawBaseline atomically updates admin-editable user fields together with
// the raw 3x-ui traffic baseline. Used on plan switches so inbound additions/removals never cause
// false upstream-reset double billing while keeping historical billed traffic_*_bytes untouched.
func (s *Store) UpdateUserAdminFieldsWithRawBaseline(ctx context.Context, u model.User, rawUp, rawDown int64) (model.User, error) {
	if rawUp < 0 {
		rawUp = 0
	}
	if rawDown < 0 {
		rawDown = 0
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE users
		SET status = ?, plan_id = ?, traffic_limit_bytes = ?, device_limit = ?, expires_at = ?, next_reset_at = ?,
		    raw_traffic_up_bytes = ?, raw_traffic_down_bytes = ?, updated_at = ?
		WHERE id = ?
	`, u.Status, u.PlanID, u.TrafficLimitBytes, u.DeviceLimit, formatTimePtr(u.ExpiresAt), formatTimePtr(u.NextResetAt),
		rawUp, rawDown, formatTime(time.Now()), u.ID)
	if err != nil {
		return model.User{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.User{}, ErrNotFound
	}
	return s.GetUserByID(ctx, u.ID)
}

// UpdateUserAdminFieldsWithTrafficAndRawBaseline atomically persists admin-editable fields,
// settled billed traffic counters, and the fresh raw 3x-ui traffic baseline in a single UPDATE.
func (s *Store) UpdateUserAdminFieldsWithTrafficAndRawBaseline(ctx context.Context, u model.User, rawUp, rawDown int64) (model.User, error) {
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
	res, err := s.db.ExecContext(ctx, `
		UPDATE users
		SET status = ?, plan_id = ?, traffic_limit_bytes = ?, device_limit = ?, expires_at = ?, next_reset_at = ?,
		    traffic_up_bytes = ?, traffic_down_bytes = ?, traffic_used_bytes = ?,
		    raw_traffic_up_bytes = ?, raw_traffic_down_bytes = ?, updated_at = ?
		WHERE id = ?
	`, u.Status, u.PlanID, u.TrafficLimitBytes, u.DeviceLimit, formatTimePtr(u.ExpiresAt), formatTimePtr(u.NextResetAt),
		billedUp, billedDown, totalUsed, rawUp, rawDown, formatTime(time.Now()), u.ID)
	if err != nil {
		return model.User{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.User{}, ErrNotFound
	}
	return s.GetUserByID(ctx, u.ID)
}

func (s *Store) ResetUserTrafficAndSchedule(ctx context.Context, userID int64, nextResetAt *time.Time, newStatus string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE users
		SET traffic_up_bytes = 0, traffic_down_bytes = 0, traffic_used_bytes = 0,
		    raw_traffic_up_bytes = 0, raw_traffic_down_bytes = 0,
		    next_reset_at = ?, status = ?, updated_at = ?
		WHERE id = ?
	`, formatTimePtr(nextResetAt), newStatus, formatTime(time.Now()), userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteUser(ctx context.Context, userID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanUser(r rowScanner) (model.User, error) {
	var u model.User
	var planID sql.NullInt64
	var devJSON string
	var exp, nextReset sql.NullString
	var createdRaw, updatedRaw string
	err := r.Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Status, &planID, &u.PlanName,
		&u.SubToken, &u.ClientUUID, &u.XUIEmail,
		&u.TrafficLimitBytes, &u.TrafficUsedBytes, &u.TrafficUpBytes, &u.TrafficDownBytes,
		&u.RawTrafficUpBytes, &u.RawTrafficDownBytes,
		&u.DeviceLimit, &u.DeviceCount, &devJSON, &exp, &nextReset, &createdRaw, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, ErrNotFound
	}
	if err != nil {
		return model.User{}, err
	}
	if planID.Valid {
		v := planID.Int64
		u.PlanID = &v
	}
	_ = json.Unmarshal([]byte(devJSON), &u.Devices)
	u.ExpiresAt = parseNullTime(exp)
	u.NextResetAt = parseNullTime(nextReset)
	u.CreatedAt = parseTime(createdRaw)
	u.UpdatedAt = parseTime(updatedRaw)
	return u, nil
}
