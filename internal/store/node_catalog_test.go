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
