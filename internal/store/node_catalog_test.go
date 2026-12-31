package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

func TestNodeCatalogCFPoolAndLegacyPlanNodeIDsColumnMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy_plans_node_ids.db")

	// Simulate an 83da61a SQLite database without plans.node_ids_json.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = rawDB.Exec(`
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at DATETIME NOT NULL);
CREATE TABLE plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	traffic_limit_gb REAL NOT NULL DEFAULT 0,
	traffic_rate_x10 INTEGER NOT NULL DEFAULT 10,
	valid_days INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0,
	reset_cycle TEXT NOT NULL DEFAULT 'monthly',
	inbound_bindings_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
INSERT INTO plans(name, traffic_limit_gb, valid_days, device_limit, reset_cycle, inbound_bindings_json, created_at, updated_at)
VALUES('OldPlan', 50, 30, 2, 'monthly', '[{"inbound_id":1,"remark":"Old-1","public_host":"198.51.100.1","public_port":443}]', ?, ?);
`, nowStr, nowStr)
	if err != nil {
		t.Fatalf("seed legacy db: %v", err)
	}
	_ = rawDB.Close()

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	// Legacy plan reads cleanly with empty non-nil NodeIDs and intact InboundBindings.
	oldPlan, err := st.GetPlan(ctx, 1)
	if err != nil {
		t.Fatalf("GetPlan(1): %v", err)
	}
	if oldPlan.NodeIDs == nil || len(oldPlan.NodeIDs) != 0 || len(oldPlan.InboundBindings) != 1 || oldPlan.InboundBindings[0].PublicHost != "198.51.100.1" {
		t.Fatalf("unexpected legacy plan after migration: %+v", oldPlan)
	}

	// Default CF pool has auto_refresh=false, interval_hours=6.
	defPool, err := st.GetCFPool(ctx)
	if err != nil {
		t.Fatalf("GetCFPool: %v", err)
	}
	if defPool.AutoRefresh || defPool.IntervalHours != model.DefaultCFPoolIntervalHours || len(defPool.EffectiveAddresses()) != 0 {
		t.Fatalf("unexpected default CF pool: %+v", defPool)
	}

	// Save & reload NodeCatalog and CFPool.
	if err := st.SaveNodeCatalog(ctx, model.NodeCatalog{
		Entries: map[int]model.NodeCatalogEntry{
			4: {InboundID: 4, Name: "REALITY-Direct", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 8443},
		},
	}); err != nil {
		t.Fatalf("SaveNodeCatalog: %v", err)
	}
	cat, err := st.GetNodeCatalog(ctx)
	if err != nil || cat.Entries[4].Port != 8443 || cat.Entries[4].Host != "203.0.113.10" {
		t.Fatalf("unexpected catalog round-trip: %+v err=%v", cat, err)
	}

	// Create new plan with node_ids and verify backup snapshot write-once behavior.
	p2, err := st.CreatePlan(ctx, model.Plan{
		Name:    "NewNodePlan",
		NodeIDs: []int{1, 2, 4},
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 4, Remark: "REALITY-Direct", PublicHost: "203.0.113.10", PublicPort: 8443},
		},
	})
	if err != nil {
		t.Fatalf("CreatePlan with node_ids: %v", err)
	}
	if len(p2.NodeIDs) != 3 || p2.NodeIDs[2] != 4 {
		t.Fatalf("unexpected NodeIDs on created plan: %+v", p2.NodeIDs)
	}

	if err := st.SaveLegacyPlansBackupOnce(ctx, []model.Plan{oldPlan}); err != nil {
		t.Fatalf("SaveLegacyPlansBackupOnce #1: %v", err)
	}
	// Second call must NOT overwrite the first snapshot.
	if err := st.SaveLegacyPlansBackupOnce(ctx, []model.Plan{p2}); err != nil {
		t.Fatalf("SaveLegacyPlansBackupOnce #2: %v", err)
	}
	snap, ok, err := st.GetLegacyPlansBackup(ctx)
	if err != nil || !ok || len(snap.Plans) != 1 || snap.Plans[0].Name != "OldPlan" {
		t.Fatalf("backup snapshot write-once violated: ok=%v err=%v snap=%+v", ok, err, snap)
	}
}

func execRawSQL(t *testing.T, dbPath, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA busy_timeout = 5000;"); err != nil {
		t.Fatalf("pragma busy_timeout: %v", err)
	}
	if _, err := db.Exec(query); err != nil {
		t.Fatalf("exec raw sql %q: %v", query, err)
	}
}

func TestAtomicBootstrapRollbackAndRetryInStore(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "atomic_bootstrap.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	p1, err := st.CreatePlan(ctx, model.Plan{
		Name: "P1",
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "N1", PublicHost: "198.51.100.1", PublicPort: 443},
		},
	})
	if err != nil {
		t.Fatalf("create p1: %v", err)
	}
	p2, err := st.CreatePlan(ctx, model.Plan{
		Name: "P2",
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "N1", PublicHost: "198.51.100.1", PublicPort: 443},
		},
	})
	if err != nil {
		t.Fatalf("create p2: %v", err)
	}

	// Inject failure on updating the second plan inside the bootstrap transaction.
	execRawSQL(t, dbPath, fmt.Sprintf(`
		CREATE TRIGGER fail_p2_bootstrap BEFORE UPDATE ON plans
		WHEN NEW.id = %d
		BEGIN
			SELECT RAISE(ABORT, 'simulated mid-bootstrap plan update failure');
		END;
	`, p2.ID))

	runBootstrap := func() error {
		return st.RunLegacyBootstrapAtomic(ctx, time.Now().UTC(), func(bootstrapped bool, catalog model.NodeCatalog, pool model.CFPool, plans []model.Plan) (store.LegacyBootstrapMutation, error) {
			if bootstrapped {
				return store.LegacyBootstrapMutation{}, nil
			}
			return store.LegacyBootstrapMutation{
				SaveBackup:  true,
				BackupPlans: plans,
				SavePool:    true,
				Pool:        model.CFPool{ManualAddresses: []string{"198.51.100.1"}, IntervalHours: 6},
				SaveCatalog: true,
				Catalog: model.NodeCatalog{
					Entries: map[int]model.NodeCatalogEntry{
						1: {InboundID: 1, Name: "N1", Mode: model.NodeModeCFPool, Host: "grpc.example.com", Port: 443},
					},
				},
				PlanUpdates: []store.LegacyBootstrapPlanUpdate{
					{PlanID: p1.ID, NodeIDs: []int{1}, Bindings: p1.InboundBindings},
					{PlanID: p2.ID, NodeIDs: []int{1}, Bindings: p2.InboundBindings},
				},
				MarkDone: true,
			}, nil
		})
	}

	if err := runBootstrap(); err == nil {
		t.Fatalf("expected atomic bootstrap to fail when p2 trigger aborts")
	}

	// Every single write (backup, pool, catalog, p1, done flag) must have rolled back cleanly.
	if done, err := st.IsNodeCatalogBootstrapped(ctx); err != nil || done {
		t.Fatalf("expected bootstrapped=false after rollback, got %v err=%v", done, err)
	}
	if _, ok, err := st.GetLegacyPlansBackup(ctx); err != nil || ok {
		t.Fatalf("expected no backup after rollback, ok=%v err=%v", ok, err)
	}
	if pool, err := st.GetCFPool(ctx); err != nil || len(pool.EffectiveAddresses()) != 0 {
		t.Fatalf("expected empty pool after rollback, got %+v err=%v", pool, err)
	}
	if cat, err := st.GetNodeCatalog(ctx); err != nil || len(cat.Entries) != 0 {
		t.Fatalf("expected empty catalog after rollback, got %+v err=%v", cat, err)
	}
	if got1, _ := st.GetPlan(ctx, p1.ID); len(got1.NodeIDs) != 0 {
		t.Fatalf("expected p1 node_ids=[] after rollback, got %v", got1.NodeIDs)
	}

	// Drop failure trigger and retry -> all writes commit atomically!
	execRawSQL(t, dbPath, `DROP TRIGGER fail_p2_bootstrap;`)
	if err := runBootstrap(); err != nil {
		t.Fatalf("retry bootstrap failed: %v", err)
	}
	if done, _ := st.IsNodeCatalogBootstrapped(ctx); !done {
		t.Fatalf("expected bootstrapped=true after retry")
	}
	if got1, _ := st.GetPlan(ctx, p1.ID); len(got1.NodeIDs) != 1 || got1.NodeIDs[0] != 1 {
		t.Fatalf("expected p1 migrated after retry, got %v", got1.NodeIDs)
	}
	if got2, _ := st.GetPlan(ctx, p2.ID); len(got2.NodeIDs) != 1 || got2.NodeIDs[0] != 1 {
		t.Fatalf("expected p2 migrated after retry, got %v", got2.NodeIDs)
	}
}

func TestApplyPlanBindingsProjectionNeverMutatesNodeIDsAndDetectsConflict(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "projection_cas.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	p, err := st.CreatePlan(ctx, model.Plan{
		Name:    "CatalogPlan",
		NodeIDs: []int{1, 2},
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Old", PublicHost: "198.51.100.1", PublicPort: 443},
		},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	// Stale expected updated_at or node_ids_json must fail with ErrProjectionConflict without modifying DB.
	_, _, err = st.ApplyPlanBindingsProjection(ctx, time.Now().UTC(), func(_ model.NodeCatalog, _ model.CFPool, _ model.PlanProjectionState, rows []store.PlanRowSnapshot) ([]store.PlanProjectionUpdate, bool, error) {
		return []store.PlanProjectionUpdate{
			{
				PlanID:              p.ID,
				ExpectedNodeIDsJSON: "[999]",
				ExpectedBindJSON:    rows[0].RawInboundBindJSON,
				ExpectedUpdatedAt:   rows[0].RawUpdatedAt,
				NewBindings: []model.PlanInboundBinding{
					{InboundID: 1, Remark: "New", PublicHost: "198.51.100.9", PublicPort: 443},
				},
			},
		}, true, nil
	})
	if !errors.Is(err, store.ErrProjectionConflict) {
		t.Fatalf("expected ErrProjectionConflict for mismatched node_ids_json, got %v", err)
	}

	// Matching snapshot updates ONLY inbound_bindings_json and leaves node_ids untouched.
	updated, _, err := st.ApplyPlanBindingsProjection(ctx, time.Now().UTC(), func(_ model.NodeCatalog, _ model.CFPool, _ model.PlanProjectionState, rows []store.PlanRowSnapshot) ([]store.PlanProjectionUpdate, bool, error) {
		return []store.PlanProjectionUpdate{
			{
				PlanID:              p.ID,
				ExpectedNodeIDsJSON: rows[0].RawNodeIDsJSON,
				ExpectedBindJSON:    rows[0].RawInboundBindJSON,
				ExpectedUpdatedAt:   rows[0].RawUpdatedAt,
				NewBindings: []model.PlanInboundBinding{
					{InboundID: 1, Remark: "New", PublicHost: "198.51.100.9", PublicPort: 443},
				},
			},
		}, true, nil
	})
	if err != nil || updated != 1 {
		t.Fatalf("expected 1 updated plan, got updated=%d err=%v", updated, err)
	}
	got, _ := st.GetPlan(ctx, p.ID)
	if len(got.NodeIDs) != 2 || got.NodeIDs[0] != 1 || got.NodeIDs[1] != 2 {
		t.Fatalf("projection must never alter node_ids, got %v", got.NodeIDs)
	}
	if len(got.InboundBindings) != 1 || got.InboundBindings[0].PublicHost != "198.51.100.9" {
		t.Fatalf("expected projected bindings updated, got %+v", got.InboundBindings)
	}
}

func TestConcurrentMutateNodeCatalogPreservesAllInbounds(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "concurrent_catalog.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	const total = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 1; i <= total; i++ {
		id := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
				cat.Entries[id] = model.NodeCatalogEntry{
					InboundID: id,
					Name:      fmt.Sprintf("Node-%d", id),
					Mode:      model.NodeModeDirect,
					Host:      "203.0.113.10",
					Port:      8000 + id,
				}
				return true, nil
			})
			if err != nil {
				t.Errorf("MutateNodeCatalog(%d): %v", id, err)
			}
		}()
	}
	close(start)
	wg.Wait()

	cat, err := st.GetNodeCatalog(ctx)
	if err != nil {
		t.Fatalf("GetNodeCatalog: %v", err)
	}
	if len(cat.Entries) != total {
		t.Fatalf("lost concurrent node updates: got %d entries, want %d", len(cat.Entries), total)
	}
	for i := 1; i <= total; i++ {
		if cat.Entries[i].Port != 8000+i {
			t.Fatalf("entry %d mismatch: %+v", i, cat.Entries[i])
		}
	}
}
