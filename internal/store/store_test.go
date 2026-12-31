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

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestInviteConcurrentConsumptionAndBoundaries(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	plan, err := st.CreatePlan(ctx, model.Plan{
		Name:           "团队标准",
		TrafficLimitGB: 50,
		ValidDays:      30,
		DeviceLimit:    3,
		ResetCycle:     model.ResetCycleMonthly,
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	// 1. Concurrency test: max_uses=3 with 20 concurrent registrations
	inv, err := st.CreateInviteCode(ctx, model.InviteCode{
		Code:    "CONCURRENT3",
		PlanID:  plan.ID,
		MaxUses: 3,
		Status:  model.InviteStatusActive,
	})
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}

	const goroutines = 20
	var succeeded int32
	var exhausted int32
	var otherErrs int32

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		idx := i
		go func() {
			defer wg.Done()
			_, _, _, regErr := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
				InviteCode:   inv.Code,
				Username:     fmt.Sprintf("user_%02d", idx),
				PasswordHash: "hashed",
				SubToken:     fmt.Sprintf("token_%02d", idx),
				ClientUUID:   fmt.Sprintf("uuid-%02d", idx),
				ClientIP:     "127.0.0.1",
				Now:          time.Now().UTC(),
			})
			switch {
			case regErr == nil:
				atomic.AddInt32(&succeeded, 1)
			case errors.Is(regErr, store.ErrInviteExhausted):
				atomic.AddInt32(&exhausted, 1)
			default:
				atomic.AddInt32(&otherErrs, 1)
			}
		}()
	}
	wg.Wait()

	if succeeded != 3 {
		t.Fatalf("expected exactly 3 successes, got %d (exhausted=%d, other=%d)", succeeded, exhausted, otherErrs)
	}
	if exhausted != goroutines-3 || otherErrs != 0 {
		t.Fatalf("expected %d exhausted and 0 other errors, got exhausted=%d other=%d", goroutines-3, exhausted, otherErrs)
	}

	reloaded, err := st.GetInviteByID(ctx, inv.ID)
	if err != nil {
		t.Fatalf("reload invite: %v", err)
	}
	if reloaded.UsedCount != 3 {
		t.Fatalf("expected used_count=3, got %d", reloaded.UsedCount)
	}
	usages, err := st.ListInviteUsages(ctx, inv.ID)
	if err != nil || len(usages) != 3 {
		t.Fatalf("expected 3 usage rows, got %d (err=%v)", len(usages), err)
	}

	// 2. Expired invite
	past := time.Now().UTC().Add(-1 * time.Hour)
	expInv, err := st.CreateInviteCode(ctx, model.InviteCode{
		Code:      "EXPIRED1",
		PlanID:    plan.ID,
		MaxUses:   5,
		ExpiresAt: &past,
	})
	if err != nil {
		t.Fatalf("create expired invite: %v", err)
	}
	if _, _, _, err := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
		InviteCode:   expInv.Code,
		Username:     "exp_user",
		PasswordHash: "h",
		SubToken:     "tok_exp",
		ClientUUID:   "uuid-exp",
	}); !errors.Is(err, store.ErrInviteExpired) {
		t.Fatalf("expected ErrInviteExpired, got %v", err)
	}

	// 3. Revoked invite
	revInv, err := st.CreateInviteCode(ctx, model.InviteCode{
		Code:    "REVOKED1",
		PlanID:  plan.ID,
		MaxUses: 5,
	})
	if err != nil {
		t.Fatalf("create revoked invite: %v", err)
	}
	if err := st.RevokeInvite(ctx, revInv.ID); err != nil {
		t.Fatalf("revoke invite: %v", err)
	}
	if _, _, _, err := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
		InviteCode:   revInv.Code,
		Username:     "rev_user",
		PasswordHash: "h",
		SubToken:     "tok_rev",
		ClientUUID:   "uuid-rev",
	}); !errors.Is(err, store.ErrInviteRevoked) {
		t.Fatalf("expected ErrInviteRevoked, got %v", err)
	}

	// 4. Invalid invite
	if _, _, _, err := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
		InviteCode:   "NO_SUCH_CODE",
		Username:     "bad_user",
		PasswordHash: "h",
		SubToken:     "tok_bad",
		ClientUUID:   "uuid-bad",
	}); !errors.Is(err, store.ErrInviteInvalid) {
		t.Fatalf("expected ErrInviteInvalid, got %v", err)
	}

	// 5. Rollback registration restores invite used_count cleanly
	rbInv, err := st.CreateInviteCode(ctx, model.InviteCode{
		Code:    "ROLLBACK1",
		PlanID:  plan.ID,
		MaxUses: 1,
	})
	if err != nil {
		t.Fatalf("create rollback invite: %v", err)
	}
	u, _, invID, err := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
		InviteCode:   rbInv.Code,
		Username:     "temp_user",
		PasswordHash: "h",
		SubToken:     "tok_temp",
		ClientUUID:   "uuid-temp",
	})
	if err != nil {
		t.Fatalf("register temp_user: %v", err)
	}
	if err := st.RollbackMemberRegistration(ctx, u.ID, invID); err != nil {
		t.Fatalf("rollback registration: %v", err)
	}
	rbAfter, _ := st.GetInviteByID(ctx, rbInv.ID)
	if rbAfter.UsedCount != 0 {
		t.Fatalf("expected used_count=0 after rollback, got %d", rbAfter.UsedCount)
	}
	if _, err := st.GetUserByID(ctx, u.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected temp_user removed after rollback, got %v", err)
	}
}

func TestDefaultTutorialsNotPreSeededAndIdempotent(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "seed.db")

	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	list1, err := st1.ListTutorials(ctx, false)
	if err != nil {
		t.Fatalf("list1: %v", err)
	}
	if len(list1) != 0 {
		t.Fatalf("expected 0 pre-seeded tutorials on fresh db, got %d", len(list1))
	}

	created, err := st1.CreateTutorial(ctx, model.Tutorial{
		Title:     "Clash Mi 上手指南",
		Platform:  "windows",
		Content:   "开启 X-HWID 开关后刷新一次订阅。",
		SortOrder: 10,
		Published: true,
	})
	if err != nil {
		t.Fatalf("create tutorial: %v", err)
	}
	_ = st1.Close()

	// Reopening must remain idempotent and keep admin-created tutorials without seeding defaults.
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	defer st2.Close()
	list2, err := st2.ListTutorials(ctx, true)
	if err != nil {
		t.Fatalf("list2: %v", err)
	}
	if len(list2) != 1 || list2[0].ID != created.ID || list2[0].Title != created.Title {
		t.Fatalf("expected only custom tutorial %q preserved across reopen, got %+v", created.Title, list2)
	}
}

func TestLegacySchemaLosslessUpgradeBackfillsRawTrafficOnce(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy_stage_a.db")

	// 1. Construct a legacy SQLite DB without plans.traffic_rate_x10 and users.raw_traffic_* columns.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	legacySchema := `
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
`
	if _, err := rawDB.Exec(legacySchema); err != nil {
		t.Fatalf("exec legacy schema: %v", err)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := rawDB.Exec(`
		INSERT INTO plans(name, traffic_limit_gb, valid_days, device_limit, reset_cycle, inbound_bindings_json, created_at, updated_at)
		VALUES('存量旧套餐', 200, 30, 3, 'monthly', '[{"inbound_id":1,"remark":"Node1"}]', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("insert legacy plan: %v", err)
	}

	const histUp int64 = 40 * 1024 * 1024
	const histDown int64 = 60 * 1024 * 1024
	if _, err := rawDB.Exec(`
		INSERT INTO users(
			username, password_hash, role, status, plan_id, sub_token, client_uuid, xui_email,
			traffic_limit_bytes, traffic_used_bytes, traffic_up_bytes, traffic_down_bytes,
			device_limit, created_at, updated_at
		) VALUES('legacy_alice', 'h', 'member', 'active', 1, 'tok_legacy', 'uuid-legacy', 'legacy_alice', ?, ?, ?, ?, 3, ?, ?)
	`, 200*1024*1024*1024, histUp+histDown, histUp, histDown, nowStr, nowStr); err != nil {
		t.Fatalf("insert legacy user: %v", err)
	}
	_ = rawDB.Close()

	// 2. Open with new store.Open -> additive ALTER TABLE + one-time raw_traffic backfill.
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open on legacy db: %v", err)
	}

	p, err := st.GetPlan(ctx, 1)
	if err != nil {
		t.Fatalf("get migrated plan: %v", err)
	}
	if p.TrafficRate != 1.0 || p.TrafficRateX10() != 10 {
		t.Fatalf("expected migrated plan rate=1.0 (10), got %v (%d)", p.TrafficRate, p.TrafficRateX10())
	}

	u, err := st.GetUserByUsername(ctx, "legacy_alice")
	if err != nil {
		t.Fatalf("get migrated user: %v", err)
	}
	if u.TrafficUpBytes != histUp || u.TrafficDownBytes != histDown || u.TrafficUsedBytes != histUp+histDown {
		t.Fatalf("historical billed traffic mutated: %+v", u)
	}
	if u.RawTrafficUpBytes != histUp || u.RawTrafficDownBytes != histDown {
		t.Fatalf("expected raw traffic backfilled to up=%d down=%d, got up=%d down=%d", histUp, histDown, u.RawTrafficUpBytes, u.RawTrafficDownBytes)
	}

	// 3. Simulate an upstream counter reset after upgrade (billed remains >0, raw becomes 0),
	//    then reopen DB to ensure the one-time backfill does NOT overwrite legitimate raw=0.
	if err := st.UpdateUserTrafficWithRaw(ctx, u.ID, histUp, histDown, 0, 0); err != nil {
		t.Fatalf("update traffic with raw=0: %v", err)
	}
	_ = st.Close()

	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen upgraded db: %v", err)
	}
	defer st2.Close()

	u2, err := st2.GetUserByUsername(ctx, "legacy_alice")
	if err != nil {
		t.Fatalf("reload user: %v", err)
	}
	if u2.RawTrafficUpBytes != 0 || u2.RawTrafficDownBytes != 0 {
		t.Fatalf("expected one-time backfill not to re-run, got raw up=%d down=%d", u2.RawTrafficUpBytes, u2.RawTrafficDownBytes)
	}
	if u2.TrafficUsedBytes != histUp+histDown {
		t.Fatalf("expected billed traffic preserved at %d, got %d", histUp+histDown, u2.TrafficUsedBytes)
	}
}

func TestChaosLegacyUpgradeIdempotentThreeOpens(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy_3x.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	legacySchema := `
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at DATETIME NOT NULL);
CREATE TABLE plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, description TEXT NOT NULL DEFAULT '',
	traffic_limit_gb REAL NOT NULL DEFAULT 0, valid_days INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0, reset_cycle TEXT NOT NULL DEFAULT 'monthly',
	inbound_bindings_json TEXT NOT NULL DEFAULT '[]', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
);
CREATE TABLE users (
	id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'member', status TEXT NOT NULL DEFAULT 'active',
	plan_id INTEGER REFERENCES plans(id) ON DELETE SET NULL, sub_token TEXT NOT NULL UNIQUE,
	client_uuid TEXT NOT NULL, xui_email TEXT NOT NULL UNIQUE,
	traffic_limit_bytes INTEGER NOT NULL DEFAULT 0, traffic_used_bytes INTEGER NOT NULL DEFAULT 0,
	traffic_up_bytes INTEGER NOT NULL DEFAULT 0, traffic_down_bytes INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0, devices_json TEXT NOT NULL DEFAULT '[]',
	expires_at DATETIME, next_reset_at DATETIME, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
);
`
	if _, err := rawDB.Exec(legacySchema); err != nil {
		t.Fatalf("exec legacy schema: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	const histUp int64 = 12 * 1024 * 1024
	const histDown int64 = 38 * 1024 * 1024
	if _, err := rawDB.Exec(`INSERT INTO plans(name, traffic_limit_gb, valid_days, device_limit, reset_cycle, inbound_bindings_json, created_at, updated_at) VALUES('Stage1Plan', 100, 30, 2, 'monthly', '[]', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert plan: %v", err)
	}
	if _, err := rawDB.Exec(`
		INSERT INTO users(username, password_hash, role, status, plan_id, sub_token, client_uuid, xui_email,
			traffic_limit_bytes, traffic_used_bytes, traffic_up_bytes, traffic_down_bytes, device_limit, created_at, updated_at)
		VALUES('legacy_3x', 'h', 'member', 'active', 1, 'tok_3x', 'uuid-3x', 'legacy_3x', ?, ?, ?, ?, 2, ?, ?)
	`, 100*1024*1024*1024, histUp+histDown, histUp, histDown, nowStr, nowStr); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	_ = rawDB.Close()

	for round := 1; round <= 3; round++ {
		st, err := store.Open(dbPath)
		if err != nil {
			t.Fatalf("store.Open round %d failed: %v", round, err)
		}
		u, err := st.GetUserByUsername(ctx, "legacy_3x")
		if err != nil {
			_ = st.Close()
			t.Fatalf("round %d get user: %v", round, err)
		}
		if u.TrafficUsedBytes != histUp+histDown || u.RawTrafficUpBytes != histUp || u.RawTrafficDownBytes != histDown {
			_ = st.Close()
			t.Fatalf("round %d traffic mismatch: %+v", round, u)
		}
		p, err := st.GetPlan(ctx, 1)
		if err != nil || p.TrafficRate != 1.0 {
			_ = st.Close()
			t.Fatalf("round %d plan rate mismatch: plan=%+v err=%v", round, p, err)
		}
		_ = st.Close()
	}
}

func TestChaosInvite50GoroutinesSingleUseAndCaseInsensitiveUsername(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	plan, err := st.CreatePlan(ctx, model.Plan{
		Name:           "50抢1测试套餐",
		TrafficLimitGB: 50,
		ValidDays:      30,
		DeviceLimit:    2,
		ResetCycle:     model.ResetCycleMonthly,
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	// 1. 50 goroutines competing for 1 max_uses=1 invite -> strictly 1 succeeds, 0 SQLITE_BUSY
	inv, err := st.CreateInviteCode(ctx, model.InviteCode{
		Code:    "STORM50-ONE",
		PlanID:  plan.ID,
		MaxUses: 1,
		Status:  model.InviteStatusActive,
	})
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}

	const workers = 50
	var okCount, exhaustedCount, otherCount int32
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-startCh
			_, _, _, regErr := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
				InviteCode:   inv.Code,
				Username:     fmt.Sprintf("storm_u_%02d", idx),
				PasswordHash: "h",
				SubToken:     fmt.Sprintf("storm_tok_%02d", idx),
				ClientUUID:   fmt.Sprintf("storm-uuid-%02d", idx),
				ClientIP:     "127.0.0.1",
				Now:          time.Now().UTC(),
			})
			switch {
			case regErr == nil:
				atomic.AddInt32(&okCount, 1)
			case errors.Is(regErr, store.ErrInviteExhausted):
				atomic.AddInt32(&exhaustedCount, 1)
			default:
				atomic.AddInt32(&otherCount, 1)
			}
		}()
	}
	close(startCh)
	wg.Wait()

	if okCount != 1 || exhaustedCount != workers-1 || otherCount != 0 {
		t.Fatalf("expected 1 success, %d exhausted, 0 other; got ok=%d exhausted=%d other=%d",
			workers-1, okCount, exhaustedCount, otherCount)
	}
	reloaded, _ := st.GetInviteByID(ctx, inv.ID)
	if reloaded.UsedCount != 1 {
		t.Fatalf("expected used_count=1, got %d", reloaded.UsedCount)
	}

	// 2. Case-insensitive duplicate username rejected without consuming invite
	invMulti, err := st.CreateInviteCode(ctx, model.InviteCode{
		Code:    "CASE-CHECK",
		PlanID:  plan.ID,
		MaxUses: 5,
		Status:  model.InviteStatusActive,
	})
	if err != nil {
		t.Fatalf("create multi invite: %v", err)
	}
	if _, _, _, err := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
		InviteCode:   invMulti.Code,
		Username:     "MixedCaseUser",
		PasswordHash: "h",
		SubToken:     "tok_mixed_1",
		ClientUUID:   "uuid-mixed-1",
		Now:          time.Now().UTC(),
	}); err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	if _, _, _, err := st.RegisterMemberWithInvite(ctx, store.RegisterMemberParams{
		InviteCode:   invMulti.Code,
		Username:     "mixedcaseuser",
		PasswordHash: "h",
		SubToken:     "tok_mixed_2",
		ClientUUID:   "uuid-mixed-2",
		Now:          time.Now().UTC(),
	}); !errors.Is(err, store.ErrUsernameExists) {
		t.Fatalf("expected ErrUsernameExists for case-insensitive duplicate, got %v", err)
	}
	invMultiAfter, _ := st.GetInviteByID(ctx, invMulti.ID)
	if invMultiAfter.UsedCount != 1 {
		t.Fatalf("duplicate username must not consume invite; used_count=%d", invMultiAfter.UsedCount)
	}

	// 3. 20 goroutines racing CreateFirstAdmin -> strictly 1 succeeds
	var adminOK, adminDup, adminOther int32
	startAdmin := make(chan struct{})
	wg.Add(20)
	for i := 0; i < 20; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-startAdmin
			_, err := st.CreateFirstAdmin(ctx, model.User{
				Username:     fmt.Sprintf("admin_%02d", idx),
				PasswordHash: "h",
				SubToken:     fmt.Sprintf("adm_tok_%02d", idx),
				ClientUUID:   fmt.Sprintf("adm-uuid-%02d", idx),
			})
			switch {
			case err == nil:
				atomic.AddInt32(&adminOK, 1)
			case errors.Is(err, store.ErrAdminExists):
				atomic.AddInt32(&adminDup, 1)
			default:
				atomic.AddInt32(&adminOther, 1)
			}
		}()
	}
	close(startAdmin)
	wg.Wait()
	if adminOK != 1 || adminDup != 19 || adminOther != 0 {
		t.Fatalf("expected 1 admin created, 19 ErrAdminExists, 0 other; got ok=%d dup=%d other=%d", adminOK, adminDup, adminOther)
	}
}

func TestChaosRolling7DayUnbindExactBoundaryAndConcurrency(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "unbind_chaos.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	u, err := st.CreateUser(ctx, model.User{
		Username:     "unbind_chaos",
		PasswordHash: "h",
		Role:         model.RoleMember,
		Status:       model.UserStatusActive,
		SubToken:     "tok_unbind_chaos",
		ClientUUID:   "uuid-unbind-chaos",
		DeviceLimit:  20,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	// Reproduce the sub-second RFC3339Nano '.' < 'Z' bug:
	// Unbind 1 happens at t0 = 2026-06-01T00:00:00.500000000Z (fractional second!)
	// Unbind 2 happens at t0 + 100ms
	t0 := time.Date(2026, 6, 1, 0, 0, 0, 500_000_000, time.UTC)
	var devs []model.UserDevice
	for i := 0; i < 4; i++ {
		d, _, err := st.TouchOrBindDevice(ctx, store.TouchDeviceParams{
			UserID:      u.ID,
			HWID:        fmt.Sprintf("DEV-BOUND-%d", i),
			DeviceLimit: 20,
			Now:         t0,
		})
		if err != nil {
			t.Fatalf("bind dev %d: %v", i, err)
		}
		devs = append(devs, d)
	}

	// Consume 2/2 weekly unbind slots at t0 and t0+100ms
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devs[0].ID, 2, t0); err != nil {
		t.Fatalf("unbind 1: %v", err)
	}
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devs[1].ID, 2, t0.Add(100*time.Millisecond)); err != nil {
		t.Fatalf("unbind 2: %v", err)
	}

	// Check at exact whole-second 2026-06-08T00:00:00Z (0.5s BEFORE t0+7d -> since=2026-06-01T00:00:00Z)!
	// With variable-width RFC3339Nano TEXT comparison, '.5Z' < 'Z' would wrongly report 0 used!
	halfSecBefore := time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC)
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devs[2].ID, 2, halfSecBefore); !errors.Is(err, store.ErrSelfUnbindLimitReached) {
		t.Fatalf("expected ErrSelfUnbindLimitReached at -0.5s whole-second boundary, got %v", err)
	}

	// Check at t0 + 7d - 1s -> MUST reject
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devs[2].ID, 2, t0.Add(7*24*time.Hour-time.Second)); !errors.Is(err, store.ErrSelfUnbindLimitReached) {
		t.Fatalf("expected ErrSelfUnbindLimitReached at 7d-1s, got %v", err)
	}

	// Check at t0 + 7d + 1s -> both logs expired -> MUST succeed!
	if _, err := st.MemberUnbindDevice(ctx, u.ID, devs[2].ID, 2, t0.Add(7*24*time.Hour+time.Second)); err != nil {
		t.Fatalf("expected unbind to succeed at 7d+1s, got %v", err)
	}

	// Also verify legacy variable-width RFC3339Nano log row stored directly in SQLite works accurately
	tLegacy := time.Date(2026, 7, 1, 0, 0, 0, 500_000_000, time.UTC)
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if _, err := rawDB.Exec(`INSERT INTO device_unbind_logs(user_id, hwid, device_model, actor, created_at) VALUES(?, 'LEGACY-HWID', 'Legacy', 'member', '2026-07-01T00:00:00.5Z')`, u.ID); err != nil {
		_ = rawDB.Close()
		t.Fatalf("insert legacy unbind log: %v", err)
	}
	_ = rawDB.Close()
	// Query with whole-second since = 2026-07-01T00:00:00Z -> MUST count the legacy .5Z row!
	cnt, err := st.CountMemberUnbindsSince(ctx, u.ID, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || cnt != 1 {
		t.Fatalf("expected legacy .5Z row counted when since=whole-second, got cnt=%d err=%v", cnt, err)
	}
	// Query with since = tLegacy + 1ns -> MUST NOT count
	cntAfter, err := st.CountMemberUnbindsSince(ctx, u.ID, tLegacy.Add(time.Nanosecond))
	if err != nil || cntAfter != 0 {
		t.Fatalf("expected legacy .5Z row NOT counted after +1ns, got cnt=%d err=%v", cntAfter, err)
	}

	// Concurrent 10 unbinds vs weeklyLimit=2 -> strictly 2 succeed, 8 rejected!
	tConc := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	var concDevs []model.UserDevice
	for i := 0; i < 10; i++ {
		d, _, err := st.TouchOrBindDevice(ctx, store.TouchDeviceParams{
			UserID:      u.ID,
			HWID:        fmt.Sprintf("CONC-DEV-%02d", i),
			DeviceLimit: 20,
			Now:         tConc,
		})
		if err != nil {
			t.Fatalf("bind conc dev %d: %v", i, err)
		}
		concDevs = append(concDevs, d)
	}
	var unbindOK, unbindLimited, unbindOther int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(len(concDevs))
	for _, dev := range concDevs {
		d := dev
		go func() {
			defer wg.Done()
			<-start
			_, err := st.MemberUnbindDevice(ctx, u.ID, d.ID, 2, tConc.Add(time.Second))
			switch {
			case err == nil:
				atomic.AddInt32(&unbindOK, 1)
			case errors.Is(err, store.ErrSelfUnbindLimitReached):
				atomic.AddInt32(&unbindLimited, 1)
			default:
				atomic.AddInt32(&unbindOther, 1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if unbindOK != 2 || unbindLimited != 8 || unbindOther != 0 {
		t.Fatalf("expected 2 unbinds ok, 8 limited, 0 other; got ok=%d limited=%d other=%d", unbindOK, unbindLimited, unbindOther)
	}
}

func TestLegacySiteSettingsMigrationAndClashDefaults(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// Simulate an older DB row without any of the new Clash auto / rulesets JSON keys.
	legacyJSON := `{"site_name":"旧门户","sub_title":"旧订阅","sub_update_interval":12,"clash_rules_template":"DOMAIN-SUFFIX,example.com,DIRECT"}`
	if err := st.SetRawSetting(ctx, "site_settings", legacyJSON); err != nil {
		t.Fatalf("SetRawSetting legacy: %v", err)
	}

	cfg, err := st.GetSiteSettings(ctx)
	if err != nil {
		t.Fatalf("GetSiteSettings: %v", err)
	}
	if cfg.SiteName != "旧门户" || cfg.ClashRulesTemplate != "DOMAIN-SUFFIX,example.com,DIRECT" {
		t.Fatalf("legacy fields lost: %+v", cfg)
	}
	if cfg.ClashAutoGroupName != "auto" || cfg.ClashAutoInterval != 300 || cfg.ClashAutoTolerance != 80 || cfg.ClashAutoTimeout != 2000 {
		t.Fatalf("unexpected default Clash auto params: %+v", cfg)
	}
	if !cfg.ClashAutoLazy || !cfg.ClashWSEarlyData {
		t.Fatalf("expected ClashAutoLazy=true and ClashWSEarlyData=true by default on legacy migration")
	}
	if cfg.ClashGRPCUserAgent == "" || cfg.ClashRulesetMode != model.ClashRulesetModeManaged || cfg.ClashRulesetSyncHours != 24 {
		t.Fatalf("unexpected default ruleset settings: %+v", cfg)
	}
	if len(cfg.ClashRulesets) != 5 {
		t.Fatalf("expected 5 default rulesets, got %d", len(cfg.ClashRulesets))
	}

	// Explicit false / 0 values must persist cleanly without snapping back to defaults.
	cfg.ClashAutoLazy = false
	cfg.ClashWSEarlyData = false
	cfg.ClashAutoTolerance = 0
	cfg.ClashRulesetSyncHours = 0
	cfg.ClashRulesetMode = model.ClashRulesetModeManual
	cfg.ClashProfileName = "custom-clash"
	if err := st.SaveSiteSettings(ctx, cfg); err != nil {
		t.Fatalf("SaveSiteSettings: %v", err)
	}
	reloaded, err := st.GetSiteSettings(ctx)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if reloaded.ClashAutoLazy || reloaded.ClashWSEarlyData || reloaded.ClashAutoTolerance != 0 || reloaded.ClashRulesetSyncHours != 0 || reloaded.ClashRulesetMode != model.ClashRulesetModeManual || reloaded.ClashProfileName != "custom-clash" {
		t.Fatalf("explicit false/0 settings did not persist: %+v", reloaded)
	}
}

func TestLegacyClashRulesetsUpgradeCompatibility(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// Simulate legacy DB JSON where clash_rulesets items omit "target" and "enabled".
	legacyJSON := `{
		"site_name": "Legacy Portal",
		"clash_ruleset_mode": "managed",
		"clash_rulesets": [
			{"name":"private","behavior":"domain","upstream_url":"https://rules.example.com/private.txt","source":"url"},
			{"name":"direct","behavior":"domain","upstream_url":"https://rules.example.com/direct.txt","source":"url"},
			{"name":"proxy","behavior":"domain","upstream_url":"https://rules.example.com/proxy.txt","source":"uploaded"},
			{"name":"cncidr","behavior":"ipcidr","upstream_url":"https://rules.example.com/cncidr.txt","source":"url"},
			{"name":"lancidr","behavior":"ipcidr","upstream_url":"https://rules.example.com/lancidr.txt","source":"url"}
		]
	}`
	if err := st.SetRawSetting(ctx, "site_settings", legacyJSON); err != nil {
		t.Fatalf("seed legacy site_settings: %v", err)
	}

	cfg, err := st.GetSiteSettings(ctx)
	if err != nil {
		t.Fatalf("GetSiteSettings: %v", err)
	}
	if len(cfg.ClashRulesets) != 5 {
		t.Fatalf("expected 5 rulesets, got %d", len(cfg.ClashRulesets))
	}
	for _, rs := range cfg.ClashRulesets {
		if !rs.Enabled {
			t.Fatalf("legacy ruleset %q should default to enabled=true", rs.Name)
		}
		wantTarget := "DIRECT"
		if rs.Name == "proxy" {
			wantTarget = model.ClashSelectGroupName
		}
		if rs.Target != wantTarget {
			t.Fatalf("legacy ruleset %q target = %q, want %q", rs.Name, rs.Target, wantTarget)
		}
	}
	if cfg.ClashRulesets[2].Source != model.ClashRulesetSourceUploaded {
		t.Fatalf("expected proxy source=uploaded preserved, got %q", cfg.ClashRulesets[2].Source)
	}

	// Now customize: disable private, add custom classical ruleset at index 0, save and reload.
	cfg.ClashRulesets[0].Enabled = false
	cfg.ClashRulesets = append([]model.ClashRulesetConfig{
		{
			Name:        "custom_ads",
			Behavior:    "classical",
			Target:      "REJECT",
			UpstreamURL: "https://rules.example.com/ads.txt",
			Source:      model.ClashRulesetSourceURL,
			Enabled:     true,
		},
	}, cfg.ClashRulesets...)
	if err := st.SaveSiteSettings(ctx, cfg); err != nil {
		t.Fatalf("SaveSiteSettings: %v", err)
	}

	reloaded, err := st.GetSiteSettings(ctx)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	if len(reloaded.ClashRulesets) != 6 {
		t.Fatalf("expected 6 rulesets after adding custom, got %d", len(reloaded.ClashRulesets))
	}
	if reloaded.ClashRulesets[0].Name != "custom_ads" || reloaded.ClashRulesets[0].Behavior != "classical" || reloaded.ClashRulesets[0].Target != "REJECT" || !reloaded.ClashRulesets[0].Enabled {
		t.Fatalf("unexpected custom ruleset[0]: %+v", reloaded.ClashRulesets[0])
	}
	if reloaded.ClashRulesets[1].Name != "private" || reloaded.ClashRulesets[1].Enabled {
		t.Fatalf("expected private at index 1 with enabled=false preserved, got %+v", reloaded.ClashRulesets[1])
	}
}
