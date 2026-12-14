package store_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
