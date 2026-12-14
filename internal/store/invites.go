package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func (s *Store) CreateInviteCode(ctx context.Context, inv model.InviteCode) (model.InviteCode, error) {
	now := time.Now().UTC()
	inv.Code = strings.TrimSpace(inv.Code)
	if inv.Status == "" {
		inv.Status = model.InviteStatusActive
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO invite_codes(code, plan_id, expires_at, max_uses, used_count, status, note, created_at)
		VALUES(?, ?, ?, ?, 0, ?, ?, ?)
	`, inv.Code, inv.PlanID, formatTimePtr(inv.ExpiresAt), inv.MaxUses, inv.Status, inv.Note, formatTime(now))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return model.InviteCode{}, ErrConflict
		}
		return model.InviteCode{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.InviteCode{}, err
	}
	return s.GetInviteByID(ctx, id)
}

func (s *Store) GetInviteByID(ctx context.Context, id int64) (model.InviteCode, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT i.id, i.code, i.plan_id, COALESCE(p.name, ''), i.expires_at, i.max_uses, i.used_count, i.status, i.note, i.created_at
		FROM invite_codes i
		LEFT JOIN plans p ON p.id = i.plan_id
		WHERE i.id = ?
	`, id)
	return scanInvite(row)
}

func (s *Store) GetInviteByCode(ctx context.Context, code string) (model.InviteCode, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT i.id, i.code, i.plan_id, COALESCE(p.name, ''), i.expires_at, i.max_uses, i.used_count, i.status, i.note, i.created_at
		FROM invite_codes i
		LEFT JOIN plans p ON p.id = i.plan_id
		WHERE i.code = ?
	`, strings.TrimSpace(code))
	return scanInvite(row)
}

func (s *Store) ListInvites(ctx context.Context) ([]model.InviteCode, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.id, i.code, i.plan_id, COALESCE(p.name, ''), i.expires_at, i.max_uses, i.used_count, i.status, i.note, i.created_at
		FROM invite_codes i
		LEFT JOIN plans p ON p.id = i.plan_id
		ORDER BY i.id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.InviteCode
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, inv)
	}
	if list == nil {
		list = []model.InviteCode{}
	}
	return list, rows.Err()
}

func (s *Store) RevokeInvite(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE invite_codes SET status = ? WHERE id = ?`, model.InviteStatusRevoked, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteInvite(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM invite_codes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListInviteUsages(ctx context.Context, inviteID int64) ([]model.InviteUsage, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.invite_id, u.user_id, COALESCE(usr.username, ''), u.used_at, u.client_ip
		FROM invite_usages u
		LEFT JOIN users usr ON usr.id = u.user_id
		WHERE u.invite_id = ?
		ORDER BY u.id DESC
	`, inviteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.InviteUsage
	for rows.Next() {
		var item model.InviteUsage
		var usedRaw string
		if err := rows.Scan(&item.ID, &item.InviteID, &item.UserID, &item.Username, &usedRaw, &item.ClientIP); err != nil {
			return nil, err
		}
		item.UsedAt = parseTime(usedRaw)
		list = append(list, item)
	}
	if list == nil {
		list = []model.InviteUsage{}
	}
	return list, rows.Err()
}

func scanInvite(r rowScanner) (model.InviteCode, error) {
	var inv model.InviteCode
	var exp sql.NullString
	var createdRaw string
	err := r.Scan(
		&inv.ID, &inv.Code, &inv.PlanID, &inv.PlanName,
		&exp, &inv.MaxUses, &inv.UsedCount, &inv.Status, &inv.Note, &createdRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.InviteCode{}, ErrNotFound
	}
	if err != nil {
		return model.InviteCode{}, err
	}
	inv.ExpiresAt = parseNullTime(exp)
	inv.CreatedAt = parseTime(createdRaw)
	return inv, nil
}
