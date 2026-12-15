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

func TestDefaultTutorialsSeededOnce(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "seed.db")

	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	list1, err := st1.ListTutorials(ctx, true)
	if err != nil {
		t.Fatalf("list1: %v", err)
	}
	if len(list1) < 4 {
		t.Fatalf("expected at least 4 default tutorials, got %d", len(list1))
	}
	_ = st1.Close()

	// Reopening must not duplicate tutorials
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	defer st2.Close()
	list2, err := st2.ListTutorials(ctx, true)
	if err != nil {
		t.Fatalf("list2: %v", err)
	}
	if len(list2) != len(list1) {
		t.Fatalf("expected tutorial count unchanged (%d), got %d", len(list1), len(list2))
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
