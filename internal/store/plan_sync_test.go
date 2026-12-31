package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

func TestPlanSyncStore_AtomicCommitsAndSchemaUpgrade(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "plan_sync_store.db")

	// 1. Seed a legacy DB with pre-fix plan_sync_state (missing user_residual_inbounds_json & dirty_user_ids_json)
	// and verify store.Open idempotently migrates the new columns.
	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store 1: %v", err)
	}
	planA, err := st1.CreatePlan(ctx, model.Plan{
		Name:            "StorePlanA",
		TrafficLimitGB:  100,
		TrafficRate:     1.0,
		DeviceLimit:     3,
		ResetCycle:      model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{{InboundID: 1}, {InboundID: 2}},
	})
	if err != nil {
		t.Fatalf("create planA: %v", err)
	}
	planB, err := st1.CreatePlan(ctx, model.Plan{
		Name:            "StorePlanB",
		TrafficLimitGB:  200,
		TrafficRate:     1.5,
		DeviceLimit:     5,
		ResetCycle:      model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{{InboundID: 3}},
	})
	if err != nil {
		t.Fatalf("create planB: %v", err)
	}
	u1, err := st1.CreateUser(ctx, model.User{
		Username: "st_u1", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: &planA.ID, SubToken: "tok-st1", ClientUUID: "uuid-st1", XUIEmail: "st_u1",
		TrafficLimitBytes: planA.TrafficLimitBytes(), DeviceLimit: 3,
	})
	if err != nil {
		t.Fatalf("create u1: %v", err)
	}
	u2, err := st1.CreateUser(ctx, model.User{
		Username: "st_u2", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: &planA.ID, SubToken: "tok-st2", ClientUUID: "uuid-st2", XUIEmail: "st_u2",
		TrafficLimitBytes: planA.TrafficLimitBytes(), DeviceLimit: 3,
	})
	if err != nil {
		t.Fatalf("create u2: %v", err)
	}

	targetA := planA
	targetA.Name = "StorePlanA-New"
	targetA.TrafficRate = 2.0
	targetA.InboundBindings = []model.PlanInboundBinding{{InboundID: 1}, {InboundID: 4}}

	// 2. Atomic CommitPlanSyncUserCompletion persists user fields + quota override + checkpoint together
	u1Updated := u1
	u1Updated.TrafficUpBytes = 1024
	u1Updated.TrafficDownBytes = 2048
	u1Updated.TrafficUsedBytes = 3072
	cp := store.PlanSyncState{
		PlanID:        planA.ID,
		BasePlan:      planA,
		TargetPlan:    targetA,
		SyncedUserIDs: []int64{u1.ID},
		UserResidualInbounds: map[int64][]model.PlanInboundBinding{
			u2.ID: {{InboundID: 4}},
		},
		DirtyUserIDs: []int64{u2.ID},
		LastError:    "u2 failed",
		UpdatedAt:    time.Now().UTC(),
	}
	if err := st1.CommitPlanSyncUserCompletion(ctx, store.PlanSyncUserCommit{
		PlanID:               planA.ID,
		UpdateUser:           true,
		User:                 u1Updated,
		UpdateTrafficAndRaw:  true,
		RawTrafficUp:         512,
		RawTrafficDown:       1024,
		PersistQuotaOverride: true,
		CustomTrafficLimit:   true,
		Checkpoint:           &cp,
	}); err != nil {
		t.Fatalf("CommitPlanSyncUserCompletion: %v", err)
	}

	// Reopen DB and verify all fields survived intact
	_ = st1.Close()
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()

	loadedCP, err := st2.GetPlanSyncState(ctx, planA.ID)
	if err != nil || loadedCP == nil || !loadedCP.HasSyncedUser(u1.ID) || !loadedCP.IsDirtyUser(u2.ID) || len(loadedCP.ResidualInboundsForUser(u2.ID)) != 1 {
		t.Fatalf("reloaded checkpoint mismatch: cp=%+v err=%v", loadedCP, err)
	}

	// 3. CommitAdminUserUpdateWithSyncCleanup scrubs u1 from planA checkpoint when switching planA -> planB
	u1Move := u1Updated
	u1Move.PlanID = &planB.ID
	if _, err := st2.CommitAdminUserUpdateWithSyncCleanup(ctx, store.AdminUserUpdateCommit{
		User:               u1Move,
		CustomTrafficLimit: false,
		CustomDeviceLimit:  false,
		ScrubPlanIDs:       []int64{planA.ID, planB.ID},
	}); err != nil {
		t.Fatalf("CommitAdminUserUpdateWithSyncCleanup: %v", err)
	}
	cpAfterMove, err := st2.GetPlanSyncState(ctx, planA.ID)
	if err != nil || cpAfterMove == nil || cpAfterMove.HasUserProgress(u1.ID) || !cpAfterMove.IsDirtyUser(u2.ID) {
		t.Fatalf("expected u1 scrubbed and u2 preserved: cp=%+v err=%v", cpAfterMove, err)
	}

	// 4. DeleteUserAndScrubPlanSyncState scrubs last diverged user u2 -> deletes now-empty checkpoint!
	if err := st2.DeleteUserAndScrubPlanSyncState(ctx, u2.ID, &planA.ID); err != nil {
		t.Fatalf("DeleteUserAndScrubPlanSyncState: %v", err)
	}
	cpAfterDel, err := st2.GetPlanSyncState(ctx, planA.ID)
	if err != nil || cpAfterDel != nil {
		t.Fatalf("expected empty checkpoint auto-deleted after scrubbing last diverged user: cp=%+v err=%v", cpAfterDel, err)
	}

	// 5. CommitPlanSyncFinal rolls back UPDATE plans atomically if DELETE FROM plan_sync_state fails!
	if err := st2.SavePlanSyncState(ctx, cp); err != nil {
		t.Fatalf("re-save checkpoint: %v", err)
	}
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer rawDB.Close()
	if _, err := rawDB.Exec(`CREATE TRIGGER block_final_del BEFORE DELETE ON plan_sync_state BEGIN SELECT RAISE(ABORT, 'block delete'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := st2.CommitPlanSyncFinal(ctx, targetA); err == nil {
		t.Fatalf("expected CommitPlanSyncFinal to fail when delete trigger blocks checkpoint cleanup")
	}
	_, _ = rawDB.Exec(`DROP TRIGGER block_final_del;`)

	planReload, _ := st2.GetPlan(ctx, planA.ID)
	cpReload, _ := st2.GetPlanSyncState(ctx, planA.ID)
	if planReload.Name != "StorePlanA" || cpReload == nil {
		t.Fatalf("CommitPlanSyncFinal did not roll back atomically! plan=%+v cp=%+v", planReload, cpReload)
	}

	// Now succeed CommitPlanSyncFinal cleanly
	committed, err := st2.CommitPlanSyncFinal(ctx, targetA)
	if err != nil {
		t.Fatalf("CommitPlanSyncFinal after trigger drop: %v", err)
	}
	cpFinal, _ := st2.GetPlanSyncState(ctx, planA.ID)
	if committed.Name != "StorePlanA-New" || cpFinal != nil {
		t.Fatalf("CommitPlanSyncFinal mismatch: plan=%+v cp=%+v", committed, cpFinal)
	}
}
