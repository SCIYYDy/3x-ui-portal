package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound               = errors.New("record not found")
	ErrConflict               = errors.New("record already exists")
	ErrAdminExists            = errors.New("admin already initialized")
	ErrInviteInvalid          = errors.New("invite code not found")
	ErrInviteRevoked          = errors.New("invite code revoked")
	ErrInviteExpired          = errors.New("invite code expired")
	ErrInviteExhausted        = errors.New("invite code usage limit reached")
	ErrUsernameExists         = errors.New("username already exists")
	ErrDeviceLimitReached     = errors.New("device limit reached")
	ErrSelfUnbindDisabled     = errors.New("self unbind disabled")
	ErrSelfUnbindLimitReached = errors.New("self unbind weekly limit reached")
)

type Store struct {
	db            *sql.DB
	catalogWrites sync.RWMutex
}

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer/connection pool eliminates SQLITE_BUSY under concurrent goroutines.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	}
	if dbPath != ":memory:" {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL;")
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	if err := s.SeedDefaultTutorials(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed default tutorials: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	schema := `
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	traffic_limit_gb REAL NOT NULL DEFAULT 0,
	traffic_rate_x10 INTEGER NOT NULL DEFAULT 10,
	valid_days INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0,
	reset_cycle TEXT NOT NULL DEFAULT 'monthly',
	node_ids_json TEXT NOT NULL DEFAULT '[]',
	inbound_bindings_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'member',
	status TEXT NOT NULL DEFAULT 'active',
	plan_id INTEGER REFERENCES plans(id) ON DELETE SET NULL,
	sub_token TEXT NOT NULL UNIQUE,
	client_uuid TEXT NOT NULL,
	xui_email TEXT NOT NULL UNIQUE,
	traffic_limit_bytes INTEGER NOT NULL DEFAULT 0,
	traffic_used_bytes INTEGER NOT NULL DEFAULT 0,
	traffic_up_bytes INTEGER NOT NULL DEFAULT 0,
	traffic_down_bytes INTEGER NOT NULL DEFAULT 0,
	raw_traffic_up_bytes INTEGER NOT NULL DEFAULT 0,
	raw_traffic_down_bytes INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0,
	devices_json TEXT NOT NULL DEFAULT '[]',
	expires_at DATETIME,
	next_reset_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_users_sub_token ON users(sub_token);
CREATE INDEX IF NOT EXISTS idx_users_role ON users(role);
CREATE INDEX IF NOT EXISTS idx_users_status ON users(status);

CREATE TABLE IF NOT EXISTS invite_codes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	code TEXT NOT NULL UNIQUE,
	plan_id INTEGER NOT NULL REFERENCES plans(id) ON DELETE CASCADE,
	expires_at DATETIME,
	max_uses INTEGER NOT NULL DEFAULT 1,
	used_count INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'active',
	note TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_invite_codes_code ON invite_codes(code);

CREATE TABLE IF NOT EXISTS invite_usages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	invite_id INTEGER NOT NULL REFERENCES invite_codes(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	used_at DATETIME NOT NULL,
	client_ip TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_invite_usages_invite_id ON invite_usages(invite_id);

CREATE TABLE IF NOT EXISTS tutorials (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	title TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT 'general',
	content TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	published INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS downloads (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT 'other',
	version TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	storage_mode TEXT NOT NULL DEFAULT 'external',
	external_url TEXT NOT NULL DEFAULT '',
	file_name TEXT NOT NULL DEFAULT '',
	stored_name TEXT NOT NULL DEFAULT '',
	file_size INTEGER NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS user_devices (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	hwid TEXT NOT NULL,
	device_model TEXT NOT NULL DEFAULT '',
	device_os TEXT NOT NULL DEFAULT '',
	os_version TEXT NOT NULL DEFAULT '',
	app_version TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	first_seen_at DATETIME NOT NULL,
	last_seen_at DATETIME NOT NULL,
	last_ip TEXT NOT NULL DEFAULT '',
	UNIQUE(user_id, hwid)
);

CREATE INDEX IF NOT EXISTS idx_user_devices_user_id ON user_devices(user_id);

CREATE TABLE IF NOT EXISTS device_unbind_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	hwid TEXT NOT NULL,
	device_model TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_device_unbind_logs_user_created ON device_unbind_logs(user_id, actor, created_at);

CREATE TABLE IF NOT EXISTS traffic_hourly (
	hour_ts INTEGER PRIMARY KEY,
	nic_rx_bytes INTEGER NOT NULL DEFAULT 0,
	nic_tx_bytes INTEGER NOT NULL DEFAULT 0,
	node_managed_up_bytes INTEGER NOT NULL DEFAULT 0,
	node_managed_down_bytes INTEGER NOT NULL DEFAULT 0,
	node_unmanaged_up_bytes INTEGER NOT NULL DEFAULT 0,
	node_unmanaged_down_bytes INTEGER NOT NULL DEFAULT 0,
	portal_download_bytes INTEGER NOT NULL DEFAULT 0,
	portal_web_bytes INTEGER NOT NULL DEFAULT 0,
	non_node_other_bytes INTEGER NOT NULL DEFAULT 0,
	nic_source TEXT NOT NULL DEFAULT '',
	sample_count INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS traffic_daily (
	day_date TEXT PRIMARY KEY,
	nic_rx_bytes INTEGER NOT NULL DEFAULT 0,
	nic_tx_bytes INTEGER NOT NULL DEFAULT 0,
	node_managed_up_bytes INTEGER NOT NULL DEFAULT 0,
	node_managed_down_bytes INTEGER NOT NULL DEFAULT 0,
	node_unmanaged_up_bytes INTEGER NOT NULL DEFAULT 0,
	node_unmanaged_down_bytes INTEGER NOT NULL DEFAULT 0,
	portal_download_bytes INTEGER NOT NULL DEFAULT 0,
	portal_web_bytes INTEGER NOT NULL DEFAULT 0,
	non_node_other_bytes INTEGER NOT NULL DEFAULT 0,
	peak_non_node_hour_bytes INTEGER NOT NULL DEFAULT 0,
	sample_count INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS traffic_top_items (
	hour_ts INTEGER NOT NULL,
	category TEXT NOT NULL,
	item_key TEXT NOT NULL,
	source_ip TEXT NOT NULL DEFAULT '',
	dst_port INTEGER NOT NULL DEFAULT 0,
	proto TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL DEFAULT '',
	target TEXT NOT NULL DEFAULT '',
	rx_bytes INTEGER NOT NULL DEFAULT 0,
	tx_bytes INTEGER NOT NULL DEFAULT 0,
	total_bytes INTEGER NOT NULL DEFAULT 0,
	conn_count INTEGER NOT NULL DEFAULT 0,
	last_seen_at DATETIME NOT NULL,
	PRIMARY KEY (hour_ts, category, item_key)
);

CREATE INDEX IF NOT EXISTS idx_traffic_top_items_hour_cat_total ON traffic_top_items(hour_ts, category, total_bytes DESC);
CREATE INDEX IF NOT EXISTS idx_traffic_top_items_hour_ip ON traffic_top_items(hour_ts, source_ip);

CREATE TABLE IF NOT EXISTS ip_guard_anomalies (
	ip TEXT PRIMARY KEY,
	first_seen_at DATETIME NOT NULL,
	last_seen_at DATETIME NOT NULL,
	hit_count INTEGER NOT NULL DEFAULT 0,
	distinct_port_count INTEGER NOT NULL DEFAULT 0,
	suspicious INTEGER NOT NULL DEFAULT 0,
	last_suspicious_at DATETIME,
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_ip_guard_anomalies_last_seen ON ip_guard_anomalies(last_seen_at DESC);

CREATE TABLE IF NOT EXISTS ip_guard_anomaly_ports (
	ip TEXT NOT NULL,
	dst_port INTEGER NOT NULL,
	hit_count INTEGER NOT NULL DEFAULT 0,
	first_seen_at DATETIME NOT NULL,
	last_seen_at DATETIME NOT NULL,
	PRIMARY KEY (ip, dst_port)
);

CREATE INDEX IF NOT EXISTS idx_ip_guard_anomaly_ports_last_seen ON ip_guard_anomaly_ports(last_seen_at);

CREATE TABLE IF NOT EXISTS ip_guard_window_ports (
	ip TEXT NOT NULL,
	window_start INTEGER NOT NULL,
	dst_port INTEGER NOT NULL,
	first_seen_at DATETIME NOT NULL,
	last_seen_at DATETIME NOT NULL,
	hit_count INTEGER NOT NULL DEFAULT 1,
	PRIMARY KEY (ip, window_start, dst_port)
);

CREATE INDEX IF NOT EXISTS idx_ip_guard_window_ports_window ON ip_guard_window_ports(window_start);
CREATE INDEX IF NOT EXISTS idx_ip_guard_window_ports_ip_window ON ip_guard_window_ports(ip, window_start);

CREATE TABLE IF NOT EXISTS ip_guard_bans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ip TEXT NOT NULL,
	source TEXT NOT NULL,
	status TEXT NOT NULL,
	duration_key TEXT NOT NULL,
	reason TEXT NOT NULL,
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	expires_at DATETIME,
	ended_at DATETIME,
	unbanned_by TEXT NOT NULL DEFAULT '',
	unbanned_at DATETIME,
	trigger_window1_start DATETIME,
	trigger_window1_end DATETIME,
	trigger_window1_ports INTEGER NOT NULL DEFAULT 0,
	trigger_window2_start DATETIME,
	trigger_window2_end DATETIME,
	trigger_window2_ports INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_ip_guard_bans_ip_created ON ip_guard_bans(ip, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_ip_guard_bans_status ON ip_guard_bans(status, expires_at);
CREATE INDEX IF NOT EXISTS idx_ip_guard_bans_created_source ON ip_guard_bans(created_at, source);

CREATE TABLE IF NOT EXISTS ip_guard_ip_meta (
	ip TEXT PRIMARY KEY,
	evidence_cutoff_at DATETIME,
	last_auto_ban_window_start INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);
`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return err
	}

	// Idempotent additive column migrations for existing SQLite databases.
	if _, err := s.ensureColumn(ctx, "plans", "traffic_rate_x10", "INTEGER NOT NULL DEFAULT 10"); err != nil {
		return fmt.Errorf("ensure plans.traffic_rate_x10: %w", err)
	}
	if _, err := s.ensureColumn(ctx, "plans", "node_ids_json", "TEXT NOT NULL DEFAULT '[]'"); err != nil {
		return fmt.Errorf("ensure plans.node_ids_json: %w", err)
	}
	if _, err := s.ensureColumn(ctx, "users", "raw_traffic_up_bytes", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("ensure users.raw_traffic_up_bytes: %w", err)
	}
	if _, err := s.ensureColumn(ctx, "users", "raw_traffic_down_bytes", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("ensure users.raw_traffic_down_bytes: %w", err)
	}

	// One-time upgrade backfill: initialize raw_traffic_* from historical 1.0x traffic_*
	// so the first sync after upgrading never double-bills pre-existing traffic.
	if err := s.backfillLegacyRawTrafficOnce(ctx); err != nil {
		return fmt.Errorf("backfill legacy raw traffic: %w", err)
	}
	if err := s.ensurePlanSyncSchema(ctx); err != nil {
		return fmt.Errorf("ensure plan sync schema: %w", err)
	}
	return nil
}

func (s *Store) tableHasColumn(ctx context.Context, tableName, colName string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", tableName))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, colName) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) ensureColumn(ctx context.Context, tableName, colName, colDef string) (bool, error) {
	has, err := s.tableHasColumn(ctx, tableName, colName)
	if err != nil {
		return false, err
	}
	if has {
		return false, nil
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", tableName, colName, colDef)); err != nil {
		return false, err
	}
	return true, nil
}

const settingMigrationRawTrafficV1 = "migration.raw_traffic_backfilled_v1"

func (s *Store) backfillLegacyRawTrafficOnce(ctx context.Context) error {
	var done string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, settingMigrationRawTrafficV1).Scan(&done)
	if err == nil && done == "1" {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(ctx, `
		UPDATE users
		SET raw_traffic_up_bytes = traffic_up_bytes,
		    raw_traffic_down_bytes = traffic_down_bytes
		WHERE raw_traffic_up_bytes = 0
		  AND raw_traffic_down_bytes = 0
		  AND (traffic_up_bytes > 0 OR traffic_down_bytes > 0)
	`); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO settings(key, value, updated_at) VALUES(?, '1', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, settingMigrationRawTrafficV1, formatTime(time.Now())); err != nil {
		return err
	}

	return tx.Commit()
}

const timeFormatUTC = "2006-01-02T15:04:05.000000000Z"

func formatTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(timeFormatUTC)
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeFormatUTC)
}

func parseTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func parseNullTime(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTime(ns.String)
	if t.IsZero() {
		return nil
	}
	return &t
}
