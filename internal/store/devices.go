package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

type TouchDeviceParams struct {
	UserID      int64
	HWID        string
	DeviceModel string
	DeviceOS    string
	OSVersion   string
	AppVersion  string
	UserAgent   string
	LastIP      string
	DeviceLimit int
	Now         time.Time
}

// TouchOrBindDevice atomically updates an existing (user_id, hwid) device record or inserts a new one
// if within deviceLimit (0 = unlimited). Returns (device, created, error).
func (s *Store) TouchOrBindDevice(ctx context.Context, params TouchDeviceParams) (model.UserDevice, bool, error) {
	now := params.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	hwid := strings.TrimSpace(params.HWID)
	if hwid == "" {
		return model.UserDevice{}, false, errors.New("empty hwid")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.UserDevice{}, false, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var existing model.UserDevice
	var firstRaw, lastRaw string
	err = tx.QueryRowContext(ctx, `
		SELECT id, user_id, hwid, device_model, device_os, os_version, app_version, user_agent, first_seen_at, last_seen_at, last_ip
		FROM user_devices
		WHERE user_id = ? AND hwid = ?
	`, params.UserID, hwid).Scan(
		&existing.ID, &existing.UserID, &existing.HWID,
		&existing.DeviceModel, &existing.DeviceOS, &existing.OSVersion, &existing.AppVersion, &existing.UserAgent,
		&firstRaw, &lastRaw, &existing.LastIP,
	)

	if err == nil {
		existing.FirstSeenAt = parseTime(firstRaw)
		existing.LastSeenAt = now
		if v := strings.TrimSpace(params.DeviceModel); v != "" {
			existing.DeviceModel = v
		}
		if v := strings.TrimSpace(params.DeviceOS); v != "" {
			existing.DeviceOS = v
		}
		if v := strings.TrimSpace(params.OSVersion); v != "" {
			existing.OSVersion = v
		}
		if v := strings.TrimSpace(params.AppVersion); v != "" {
			existing.AppVersion = v
		}
		if v := strings.TrimSpace(params.UserAgent); v != "" {
			existing.UserAgent = v
		}
		if v := strings.TrimSpace(params.LastIP); v != "" {
			existing.LastIP = v
		}

		_, err = tx.ExecContext(ctx, `
			UPDATE user_devices
			SET device_model = ?, device_os = ?, os_version = ?, app_version = ?, user_agent = ?, last_seen_at = ?, last_ip = ?
			WHERE id = ?
		`,
			existing.DeviceModel, existing.DeviceOS, existing.OSVersion, existing.AppVersion, existing.UserAgent,
			formatTime(now), existing.LastIP, existing.ID,
		)
		if err != nil {
			return model.UserDevice{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return model.UserDevice{}, false, err
		}
		return existing, false, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return model.UserDevice{}, false, err
	}

	if params.DeviceLimit > 0 {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_devices WHERE user_id = ?`, params.UserID).Scan(&count); err != nil {
			return model.UserDevice{}, false, err
		}
		if count >= params.DeviceLimit {
			return model.UserDevice{}, false, ErrDeviceLimitReached
		}
	}

	dev := model.UserDevice{
		UserID:      params.UserID,
		HWID:        hwid,
		DeviceModel: strings.TrimSpace(params.DeviceModel),
		DeviceOS:    strings.TrimSpace(params.DeviceOS),
		OSVersion:   strings.TrimSpace(params.OSVersion),
		AppVersion:  strings.TrimSpace(params.AppVersion),
		UserAgent:   strings.TrimSpace(params.UserAgent),
		FirstSeenAt: now,
		LastSeenAt:  now,
		LastIP:      strings.TrimSpace(params.LastIP),
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO user_devices(
			user_id, hwid, device_model, device_os, os_version, app_version, user_agent, first_seen_at, last_seen_at, last_ip
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		dev.UserID, dev.HWID, dev.DeviceModel, dev.DeviceOS, dev.OSVersion, dev.AppVersion, dev.UserAgent,
		formatTime(now), formatTime(now), dev.LastIP,
	)
	if err != nil {
		return model.UserDevice{}, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.UserDevice{}, false, err
	}
	dev.ID = id

	if err := tx.Commit(); err != nil {
		return model.UserDevice{}, false, err
	}
	return dev, true, nil
}

func (s *Store) ListUserDevices(ctx context.Context, userID int64) ([]model.UserDevice, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, hwid, device_model, device_os, os_version, app_version, user_agent, first_seen_at, last_seen_at, last_ip
		FROM user_devices
		WHERE user_id = ?
		ORDER BY last_seen_at DESC, id DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.UserDevice
	for rows.Next() {
		var d model.UserDevice
		var firstRaw, lastRaw string
		if err := rows.Scan(
			&d.ID, &d.UserID, &d.HWID,
			&d.DeviceModel, &d.DeviceOS, &d.OSVersion, &d.AppVersion, &d.UserAgent,
			&firstRaw, &lastRaw, &d.LastIP,
		); err != nil {
			return nil, err
		}
		d.FirstSeenAt = parseTime(firstRaw)
		d.LastSeenAt = parseTime(lastRaw)
		list = append(list, d)
	}
	if list == nil {
		list = []model.UserDevice{}
	}
	return list, rows.Err()
}

func (s *Store) CountUserDevices(ctx context.Context, userID int64) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_devices WHERE user_id = ?`, userID).Scan(&count)
	return count, err
}

func countMemberUnbindsSinceQuery(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, userID int64, since time.Time) (int, error) {
	sinceUTC := since.UTC()
	// Prefilter with a 24h margin so legacy variable-width RFC3339Nano rows (where '.' < 'Z')
	// are never dropped prematurely by SQLite's lexicographical TEXT comparison, then filter
	// accurately by parsed time.Time in Go.
	prefilter := formatTime(sinceUTC.Add(-24 * time.Hour))
	rows, err := q.QueryContext(ctx, `
		SELECT created_at FROM device_unbind_logs
		WHERE user_id = ? AND actor = ? AND created_at >= ?
	`, userID, model.DeviceUnbindActorMember, prefilter)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return 0, err
		}
		ts := parseTime(raw)
		if !ts.IsZero() && !ts.Before(sinceUTC) {
			count++
		}
	}
	return count, rows.Err()
}

func (s *Store) CountMemberUnbindsSince(ctx context.Context, userID int64, since time.Time) (int, error) {
	return countMemberUnbindsSinceQuery(ctx, s.db, userID, since)
}

func (s *Store) ListDeviceUnbindLogs(ctx context.Context, userID int64, limit int) ([]model.DeviceUnbindLog, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, hwid, device_model, actor, created_at
		FROM device_unbind_logs
		WHERE user_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.DeviceUnbindLog
	for rows.Next() {
		var l model.DeviceUnbindLog
		var createdRaw string
		if err := rows.Scan(&l.ID, &l.UserID, &l.HWID, &l.DeviceModel, &l.Actor, &createdRaw); err != nil {
			return nil, err
		}
		l.CreatedAt = parseTime(createdRaw)
		list = append(list, l)
	}
	if list == nil {
		list = []model.DeviceUnbindLog{}
	}
	return list, rows.Err()
}

// MemberUnbindDevice atomically verifies weekly self-unbind quota, removes a device owned by userID,
// and appends an audit log with actor='member'.
func (s *Store) MemberUnbindDevice(ctx context.Context, userID, deviceID int64, weeklyLimit int, now time.Time) (model.UserDevice, error) {
	if weeklyLimit <= 0 {
		return model.UserDevice{}, ErrSelfUnbindDisabled
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.UserDevice{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var dev model.UserDevice
	var firstRaw, lastRaw string
	err = tx.QueryRowContext(ctx, `
		SELECT id, user_id, hwid, device_model, device_os, os_version, app_version, user_agent, first_seen_at, last_seen_at, last_ip
		FROM user_devices
		WHERE id = ? AND user_id = ?
	`, deviceID, userID).Scan(
		&dev.ID, &dev.UserID, &dev.HWID,
		&dev.DeviceModel, &dev.DeviceOS, &dev.OSVersion, &dev.AppVersion, &dev.UserAgent,
		&firstRaw, &lastRaw, &dev.LastIP,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.UserDevice{}, ErrNotFound
	}
	if err != nil {
		return model.UserDevice{}, err
	}
	dev.FirstSeenAt = parseTime(firstRaw)
	dev.LastSeenAt = parseTime(lastRaw)

	since := now.Add(-7 * 24 * time.Hour)
	used, err := countMemberUnbindsSinceQuery(ctx, tx, userID, since)
	if err != nil {
		return model.UserDevice{}, err
	}
	if used >= weeklyLimit {
		return model.UserDevice{}, ErrSelfUnbindLimitReached
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM user_devices WHERE id = ? AND user_id = ?`, deviceID, userID)
	if err != nil {
		return model.UserDevice{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.UserDevice{}, ErrNotFound
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO device_unbind_logs(user_id, hwid, device_model, actor, created_at)
		VALUES(?, ?, ?, ?, ?)
	`, userID, dev.HWID, dev.DeviceModel, model.DeviceUnbindActorMember, formatTime(now))
	if err != nil {
		return model.UserDevice{}, err
	}

	if err := tx.Commit(); err != nil {
		return model.UserDevice{}, err
	}
	return dev, nil
}

// AdminUnbindDevice forcefully removes a single user device without weekly quota restriction
// and records actor='admin' in device_unbind_logs.
func (s *Store) AdminUnbindDevice(ctx context.Context, userID, deviceID int64, now time.Time) (model.UserDevice, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.UserDevice{}, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var dev model.UserDevice
	var firstRaw, lastRaw string
	err = tx.QueryRowContext(ctx, `
		SELECT id, user_id, hwid, device_model, device_os, os_version, app_version, user_agent, first_seen_at, last_seen_at, last_ip
		FROM user_devices
		WHERE id = ? AND user_id = ?
	`, deviceID, userID).Scan(
		&dev.ID, &dev.UserID, &dev.HWID,
		&dev.DeviceModel, &dev.DeviceOS, &dev.OSVersion, &dev.AppVersion, &dev.UserAgent,
		&firstRaw, &lastRaw, &dev.LastIP,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.UserDevice{}, ErrNotFound
	}
	if err != nil {
		return model.UserDevice{}, err
	}
	dev.FirstSeenAt = parseTime(firstRaw)
	dev.LastSeenAt = parseTime(lastRaw)

	res, err := tx.ExecContext(ctx, `DELETE FROM user_devices WHERE id = ? AND user_id = ?`, deviceID, userID)
	if err != nil {
		return model.UserDevice{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.UserDevice{}, ErrNotFound
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO device_unbind_logs(user_id, hwid, device_model, actor, created_at)
		VALUES(?, ?, ?, ?, ?)
	`, userID, dev.HWID, dev.DeviceModel, model.DeviceUnbindActorAdmin, formatTime(now))
	if err != nil {
		return model.UserDevice{}, err
	}

	if err := tx.Commit(); err != nil {
		return model.UserDevice{}, err
	}
	return dev, nil
}

// ClearUserDevices deletes all bound devices for userID.
// When recordAdminLog is true, each removed device is logged with actor='admin'.
// When recordAdminLog is false (e.g., member subscription reset), devices are cleared without consuming member self-unbind quota.
func (s *Store) ClearUserDevices(ctx context.Context, userID int64, recordAdminLog bool, now time.Time) (int, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	rows, err := tx.QueryContext(ctx, `SELECT hwid, device_model FROM user_devices WHERE user_id = ?`, userID)
	if err != nil {
		return 0, err
	}
	type removed struct {
		hwid  string
		model string
	}
	var list []removed
	for rows.Next() {
		var r removed
		if err := rows.Scan(&r.hwid, &r.model); err != nil {
			_ = rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	if len(list) == 0 {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 0, nil
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_devices WHERE user_id = ?`, userID); err != nil {
		return 0, err
	}

	if recordAdminLog {
		ts := formatTime(now)
		for _, item := range list {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO device_unbind_logs(user_id, hwid, device_model, actor, created_at)
				VALUES(?, ?, ?, ?, ?)
			`, userID, item.hwid, item.model, model.DeviceUnbindActorAdmin, ts); err != nil {
				return 0, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(list), nil
}
