package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

func TestDeviceConcurrentBindingAndUnbindQuotas(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	u, err := st.CreateUser(ctx, model.User{
		Username:     "dev_member",
		PasswordHash: "hash",
		Role:         model.RoleMember,
		Status:       model.UserStatusActive,
		SubToken:     "tok_dev_member",
		ClientUUID:   "uuid-dev-member",
		DeviceLimit:  3,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	// 1. Concurrency test: 20 goroutines with distinct HWIDs competing for device_limit=3
	const workers = 20
	var okCount int32
	var limitCount int32
	var otherErr int32

	baseNow := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			_, _, err := st.TouchOrBindDevice(ctx, store.TouchDeviceParams{
				UserID:      u.ID,
				HWID:        fmt.Sprintf("HWID-%02d", idx),
				DeviceModel: fmt.Sprintf("Model-%02d", idx),
				DeviceOS:    "iOS",
				OSVersion:   "18.0",
				AppVersion:  "2.5.0",
				UserAgent:   "TestClient/2.5",
				LastIP:      "203.0.113.10",
				DeviceLimit: u.DeviceLimit,
				Now:         baseNow,
			})
			switch {
			case err == nil:
				atomic.AddInt32(&okCount, 1)
			case errors.Is(err, store.ErrDeviceLimitReached):
				atomic.AddInt32(&limitCount, 1)
			default:
				atomic.AddInt32(&otherErr, 1)
			}
		}()
	}
	wg.Wait()

	if okCount != 3 || limitCount != workers-3 || otherErr != 0 {
		t.Fatalf("expected 3 bound, %d limit-reached, 0 other; got ok=%d limit=%d other=%d",
			workers-3, okCount, limitCount, otherErr)
	}

	devices, err := st.ListUserDevices(ctx, u.ID)
	if err != nil || len(devices) != 3 {
		t.Fatalf("expected 3 persisted devices, got %d (err=%v)", len(devices), err)
	}

	// Verify User.DeviceCount reflects bound devices
	reloadedUser, err := st.GetUserByID(ctx, u.ID)
	if err != nil || reloadedUser.DeviceCount != 3 {
		t.Fatalf("expected user.DeviceCount=3, got %d (err=%v)", reloadedUser.DeviceCount, err)
	}

	// 2. Existing HWID refreshes metadata & last_seen_at without consuming another slot
	later := baseNow.Add(10 * time.Minute)
	updated, created, err := st.TouchOrBindDevice(ctx, store.TouchDeviceParams{
		UserID:      u.ID,
		HWID:        devices[0].HWID,
		DeviceModel: "Updated-Pro",
		AppVersion:  "2.6.0",
		LastIP:      "198.51.100.22",
		DeviceLimit: u.DeviceLimit,
		Now:         later,
	})
	if err != nil || created {
		t.Fatalf("expected existing device touch success with created=false, got created=%v err=%v", created, err)
	}
	if updated.DeviceModel != "Updated-Pro" || updated.AppVersion != "2.6.0" || updated.LastIP != "198.51.100.22" {
		t.Fatalf("unexpected updated device fields: %+v", updated)
	}

	// 3. Member self-unbind disabled when weeklyLimit=0
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devices[0].ID, 0, later); !errors.Is(err, store.ErrSelfUnbindDisabled) {
		t.Fatalf("expected ErrSelfUnbindDisabled, got %v", err)
	}

	// 4. Member self-unbind succeeds up to weeklyLimit=2, then rejects 3rd
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devices[0].ID, 2, later); err != nil {
		t.Fatalf("first self-unbind failed: %v", err)
	}
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devices[1].ID, 2, later.Add(time.Minute)); err != nil {
		t.Fatalf("second self-unbind failed: %v", err)
	}
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devices[2].ID, 2, later.Add(2*time.Minute)); !errors.Is(err, store.ErrSelfUnbindLimitReached) {
		t.Fatalf("expected ErrSelfUnbindLimitReached on 3rd unbind, got %v", err)
	}

	// 5. Admin unbind bypasses weekly quota and logs actor='admin'
	if _, err := st.AdminUnbindDevice(ctx, u.ID, devices[2].ID, later.Add(3*time.Minute)); err != nil {
		t.Fatalf("admin unbind failed: %v", err)
	}
	logs, err := st.ListDeviceUnbindLogs(ctx, u.ID, 10)
	if err != nil || len(logs) != 3 {
		t.Fatalf("expected 3 unbind logs, got %d (err=%v)", len(logs), err)
	}
	if logs[0].Actor != model.DeviceUnbindActorAdmin {
		t.Fatalf("expected latest unbind log actor=admin, got %q", logs[0].Actor)
	}

	// 6. After 7 days pass, member quota resets
	nextWeek := later.Add(7*24*time.Hour + time.Hour)
	newDev, created, err := st.TouchOrBindDevice(ctx, store.TouchDeviceParams{
		UserID:      u.ID,
		HWID:        "HWID-NEXT-WEEK",
		DeviceLimit: u.DeviceLimit,
		Now:         nextWeek,
	})
	if err != nil || !created {
		t.Fatalf("bind next-week device failed: created=%v err=%v", created, err)
	}
	if _, err := st.MemberUnbindDevice(ctx, u.ID, newDev.ID, 2, nextWeek.Add(time.Minute)); err != nil {
		t.Fatalf("expected member self-unbind to succeed after 7 days, got %v", err)
	}
}

func TestStage1ToStage2LosslessMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "stage1_legacy.db")

	// Step 1: Create an exact Stage 1 database without user_devices / device_unbind_logs
	// and with Stage 1 site_settings JSON (missing Stage 2 keys).
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	stage1Schema := `
CREATE TABLE settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	traffic_limit_gb REAL NOT NULL DEFAULT 0,
	valid_days INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0,
	reset_cycle TEXT NOT NULL DEFAULT 'monthly',
	inbound_bindings_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE users (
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
	device_limit INTEGER NOT NULL DEFAULT 0,
	devices_json TEXT NOT NULL DEFAULT '[]',
	expires_at DATETIME,
	next_reset_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE invite_codes (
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
CREATE TABLE invite_usages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	invite_id INTEGER NOT NULL REFERENCES invite_codes(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	used_at DATETIME NOT NULL,
	client_ip TEXT NOT NULL DEFAULT ''
);
CREATE TABLE tutorials (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	title TEXT NOT NULL,
	platform TEXT NOT NULL DEFAULT 'general',
	content TEXT NOT NULL,
	sort_order INTEGER NOT NULL DEFAULT 0,
	published INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE downloads (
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
`
	if _, err := rawDB.Exec(stage1Schema); err != nil {
		t.Fatalf("init stage1 schema: %v", err)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	legacySettingsJSON := `{"site_name":"老版本站点","announcement":"阶段1公告","public_base_url":"https://portal.example.com","sub_title":"旧订阅","sub_update_interval":12,"xui":{"base_url":"http://127.0.0.1:2053","auth_mode":"session","api_version":"auto"}}`
	if _, err := rawDB.Exec(`INSERT INTO settings(key, value, updated_at) VALUES('site_settings', ?, ?)`, legacySettingsJSON, nowStr); err != nil {
		t.Fatalf("insert stage1 settings: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO plans(name, traffic_limit_gb, valid_days, device_limit, reset_cycle, inbound_bindings_json, created_at, updated_at) VALUES('老套餐', 100, 30, 2, 'monthly', '[]', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert stage1 plan: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO users(username, password_hash, role, status, plan_id, sub_token, client_uuid, xui_email, device_limit, created_at, updated_at) VALUES('legacy_user', 'h', 'member', 'active', 1, 'legacy_tok', 'legacy-uuid', 'legacy_user', 2, ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert stage1 user: %v", err)
	}
	_ = rawDB.Close()

	// Step 2: Open with Stage 2 store.Open -> triggers automatic migration
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("stage2 open on stage1 db failed: %v", err)
	}
	defer st.Close()

	// Verify existing Stage 1 user & plan are preserved losslessly
	u, err := st.GetUserByUsername(ctx, "legacy_user")
	if err != nil {
		t.Fatalf("legacy_user missing after migration: %v", err)
	}
	if u.SubToken != "legacy_tok" || u.PlanName != "老套餐" || u.DeviceLimit != 2 || u.DeviceCount != 0 {
		t.Fatalf("unexpected migrated user: %+v", u)
	}

	// Verify Stage 1 site_settings fields preserved AND Stage 2 defaults populated cleanly
	settings, err := st.GetSiteSettings(ctx)
	if err != nil {
		t.Fatalf("get settings after migration: %v", err)
	}
	if settings.SiteName != "老版本站点" || settings.Announcement != "阶段1公告" {
		t.Fatalf("stage1 settings lost: %+v", settings)
	}
	if settings.HWIDEnforceMode != model.HWIDModeTrack || settings.SelfUnbindWeeklyLimit != 2 || settings.ProbeIntervalSeconds != 120 {
		t.Fatalf("expected stage2 defaults (track, 2, 120), got mode=%q limit=%d probe=%d",
			settings.HWIDEnforceMode, settings.SelfUnbindWeeklyLimit, settings.ProbeIntervalSeconds)
	}

	// Verify explicit 0 for self_unbind_weekly_limit is persisted and NOT overridden back to 2
	settings.SelfUnbindWeeklyLimit = 0
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings with 0 limit: %v", err)
	}
	reloadedSettings, err := st.GetSiteSettings(ctx)
	if err != nil || reloadedSettings.SelfUnbindWeeklyLimit != 0 {
		t.Fatalf("expected explicit 0 self_unbind_weekly_limit preserved, got %d (err=%v)", reloadedSettings.SelfUnbindWeeklyLimit, err)
	}

	// Verify new user_devices & device_unbind_logs tables work immediately on migrated DB
	dev, created, err := st.TouchOrBindDevice(ctx, store.TouchDeviceParams{
		UserID:      u.ID,
		HWID:        "MIGRATED-HWID-1",
		DeviceModel: "MacBook",
		DeviceLimit: u.DeviceLimit,
		Now:         time.Now().UTC(),
	})
	if err != nil || !created {
		t.Fatalf("bind device on migrated db failed: created=%v err=%v", created, err)
	}
	if _, err := st.AdminUnbindDevice(ctx, u.ID, dev.ID, time.Now().UTC()); err != nil {
		t.Fatalf("unbind device on migrated db failed: %v", err)
	}
}
