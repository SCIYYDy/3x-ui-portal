package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func (s *Store) CreateDownload(ctx context.Context, d model.DownloadItem) (model.DownloadItem, error) {
	now := time.Now().UTC()
	d.Name = strings.TrimSpace(d.Name)
	if d.Platform == "" {
		d.Platform = "other"
	}
	if d.StorageMode == "" {
		d.StorageMode = model.StorageModeExternal
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO downloads(
			name, platform, version, description, storage_mode, external_url,
			file_name, stored_name, file_size, sha256, sort_order, created_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		d.Name, d.Platform, d.Version, d.Description, d.StorageMode, d.ExternalURL,
		d.FileName, d.StoredName, d.FileSize, d.SHA256, d.SortOrder,
		formatTime(now), formatTime(now),
	)
	if err != nil {
		return model.DownloadItem{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.DownloadItem{}, err
	}
	return s.GetDownload(ctx, id)
}

func (s *Store) UpdateDownload(ctx context.Context, d model.DownloadItem) (model.DownloadItem, error) {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE downloads
		SET name = ?, platform = ?, version = ?, description = ?, storage_mode = ?, external_url = ?,
		    file_name = ?, stored_name = ?, file_size = ?, sha256 = ?, sort_order = ?, updated_at = ?
		WHERE id = ?
	`,
		strings.TrimSpace(d.Name), d.Platform, d.Version, d.Description, d.StorageMode, d.ExternalURL,
		d.FileName, d.StoredName, d.FileSize, d.SHA256, d.SortOrder, formatTime(now), d.ID,
	)
	if err != nil {
		return model.DownloadItem{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.DownloadItem{}, ErrNotFound
	}
	return s.GetDownload(ctx, d.ID)
}

func (s *Store) DeleteDownload(ctx context.Context, id int64) (model.DownloadItem, error) {
	existing, err := s.GetDownload(ctx, id)
	if err != nil {
		return model.DownloadItem{}, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM downloads WHERE id = ?`, id); err != nil {
		return model.DownloadItem{}, err
	}
	return existing, nil
}

func (s *Store) GetDownload(ctx context.Context, id int64) (model.DownloadItem, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, platform, version, description, storage_mode, external_url,
		       file_name, stored_name, file_size, sha256, sort_order, created_at, updated_at
		FROM downloads WHERE id = ?
	`, id)
	return scanDownload(row)
}

func (s *Store) ListDownloads(ctx context.Context) ([]model.DownloadItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, platform, version, description, storage_mode, external_url,
		       file_name, stored_name, file_size, sha256, sort_order, created_at, updated_at
		FROM downloads ORDER BY sort_order ASC, id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.DownloadItem
	for rows.Next() {
		d, err := scanDownload(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	if list == nil {
		list = []model.DownloadItem{}
	}
	return list, rows.Err()
}

func scanDownload(r rowScanner) (model.DownloadItem, error) {
	var d model.DownloadItem
	var createdRaw, updatedRaw string
	err := r.Scan(
		&d.ID, &d.Name, &d.Platform, &d.Version, &d.Description, &d.StorageMode, &d.ExternalURL,
		&d.FileName, &d.StoredName, &d.FileSize, &d.SHA256, &d.SortOrder, &createdRaw, &updatedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return model.DownloadItem{}, ErrNotFound
	}
	if err != nil {
		return model.DownloadItem{}, err
	}
	d.CreatedAt = parseTime(createdRaw)
	d.UpdatedAt = parseTime(updatedRaw)
	return d, nil
}
