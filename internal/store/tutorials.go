package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func (s *Store) CreateTutorial(ctx context.Context, t model.Tutorial) (model.Tutorial, error) {
	now := time.Now().UTC()
	t.Title = strings.TrimSpace(t.Title)
	if t.Platform == "" {
		t.Platform = "general"
	}
	pub := 0
	if t.Published {
		pub = 1
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO tutorials(title, platform, content, sort_order, published, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
	`, t.Title, t.Platform, t.Content, t.SortOrder, pub, formatTime(now), formatTime(now))
	if err != nil {
		return model.Tutorial{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.Tutorial{}, err
	}
	return s.GetTutorial(ctx, id)
}

func (s *Store) UpdateTutorial(ctx context.Context, t model.Tutorial) (model.Tutorial, error) {
	now := time.Now().UTC()
	pub := 0
	if t.Published {
		pub = 1
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE tutorials
		SET title = ?, platform = ?, content = ?, sort_order = ?, published = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(t.Title), t.Platform, t.Content, t.SortOrder, pub, formatTime(now), t.ID)
	if err != nil {
		return model.Tutorial{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.Tutorial{}, ErrNotFound
	}
	return s.GetTutorial(ctx, t.ID)
}

func (s *Store) DeleteTutorial(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tutorials WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetTutorial(ctx context.Context, id int64) (model.Tutorial, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, title, platform, content, sort_order, published, created_at, updated_at
		FROM tutorials WHERE id = ?
	`, id)
	return scanTutorial(row)
}

func (s *Store) ListTutorials(ctx context.Context, publishedOnly bool) ([]model.Tutorial, error) {
	query := `SELECT id, title, platform, content, sort_order, published, created_at, updated_at FROM tutorials`
	if publishedOnly {
		query += ` WHERE published = 1`
	}
	query += ` ORDER BY sort_order ASC, id ASC`

	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Tutorial
	for rows.Next() {
		t, err := scanTutorial(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	if list == nil {
		list = []model.Tutorial{}
	}
	return list, rows.Err()
}

func scanTutorial(r rowScanner) (model.Tutorial, error) {
	var t model.Tutorial
	var pub int
	var createdRaw, updatedRaw string
	err := r.Scan(&t.ID, &t.Title, &t.Platform, &t.Content, &t.SortOrder, &pub, &createdRaw, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Tutorial{}, ErrNotFound
	}
	if err != nil {
		return model.Tutorial{}, err
	}
	t.Published = pub != 0
	t.CreatedAt = parseTime(createdRaw)
	t.UpdatedAt = parseTime(updatedRaw)
	return t, nil
}

// SeedDefaultTutorials marks tutorial initialization idempotently without
// pre-populating hardcoded client tutorials. Existing tutorials in upgraded
// databases are left untouched, and admins author tutorials on demand.
func (s *Store) SeedDefaultTutorials(ctx context.Context) error {
	_, seeded, err := s.GetRawSetting(ctx, settingKeyTutorialsSeeded)
	if err != nil {
		return err
	}
	if seeded {
		return nil
	}
	return s.SetRawSetting(ctx, settingKeyTutorialsSeeded, "1")
}
