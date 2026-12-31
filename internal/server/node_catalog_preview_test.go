package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func execReadOnlyGuardSQL(t *testing.T, dbPath, query string) {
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
		t.Fatalf("exec sql %q: %v", query, err)
	}
}

func installWriteForbidTriggers(t *testing.T, dbPath string) {
	t.Helper()
	execReadOnlyGuardSQL(t, dbPath, `
		CREATE TRIGGER forbid_settings_insert BEFORE INSERT ON settings BEGIN SELECT RAISE(ABORT, 'unexpected settings insert during read-only preview'); END;
		CREATE TRIGGER forbid_settings_update BEFORE UPDATE ON settings BEGIN SELECT RAISE(ABORT, 'unexpected settings update during read-only preview'); END;
		CREATE TRIGGER forbid_settings_delete BEFORE DELETE ON settings BEGIN SELECT RAISE(ABORT, 'unexpected settings delete during read-only preview'); END;
		CREATE TRIGGER forbid_plans_insert BEFORE INSERT ON plans BEGIN SELECT RAISE(ABORT, 'unexpected plans insert during read-only preview'); END;
		CREATE TRIGGER forbid_plans_update BEFORE UPDATE ON plans BEGIN SELECT RAISE(ABORT, 'unexpected plans update during read-only preview'); END;
		CREATE TRIGGER forbid_plans_delete BEFORE DELETE ON plans BEGIN SELECT RAISE(ABORT, 'unexpected plans delete during read-only preview'); END;
	`)
}

func dropWriteForbidTriggers(t *testing.T, dbPath string) {
	t.Helper()
	execReadOnlyGuardSQL(t, dbPath, `
		DROP TRIGGER IF EXISTS forbid_settings_insert;
		DROP TRIGGER IF EXISTS forbid_settings_update;
		DROP TRIGGER IF EXISTS forbid_settings_delete;
		DROP TRIGGER IF EXISTS forbid_plans_insert;
		DROP TRIGGER IF EXISTS forbid_plans_update;
		DROP TRIGGER IF EXISTS forbid_plans_delete;
	`)
}

// TestReadOnlyPreviewTriggersZeroDatabaseWrites verifies that read-only plan preview
// (buildPlanFromRequest used by POST /api/admin/plans/{id}/preview), live binding resolution,
// member dashboard, subscriptions, and BuildCurrentSnapshot never trigger side-effecting saves
// or legacy bootstrap writes.
func TestReadOnlyPreviewTriggersZeroDatabaseWrites(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "readonly_preview.db")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	inbounds := []xui.Inbound{
		{
			ID:             1,
			Remark:         "gRPC-CF",
			Enable:         true,
			Listen:         "127.0.0.1",
			Port:           10001,
			Protocol:       "vless",
			StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-svc"}}`,
		},
		{
			ID:             4,
			Remark:         "REALITY-Direct",
			Enable:         true,
			Listen:         "0.0.0.0",
			Port:           8443,
			Protocol:       "vless",
			StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"dest":"www.example.com:443","serverNames":["www.example.com"],"shortIds":["abcd"],"settings":{"publicKey":"PUBKEY_PREVIEW","fingerprint":"chrome","spiderX":"/"}}}`,
		},
	}

	xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": inbounds})
	}))
	defer xuiTS.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    xuiTS.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "tok",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	legacyBindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "gRPC-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 1, Remark: "gRPC-CF-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "grpc.example.com", TLSOverride: "tls", GRPCServiceName: "grpc-svc"},
		{InboundID: 4, Remark: "REALITY-Direct", PublicHost: "203.0.113.10", PublicPort: 8443, SNI: "www.example.com", Flow: "xtls-rprx-vision"},
	}
	legacyPlan, err := st.CreatePlan(ctx, model.Plan{
		Name:            "Legacy-Preview-Plan",
		TrafficLimitGB:  100,
		ValidDays:       30,
		DeviceLimit:     3,
		ResetCycle:      model.ResetCycleMonthly,
		InboundBindings: legacyBindings,
	})
	if err != nil {
		t.Fatalf("create legacy plan: %v", err)
	}

	cfg := config.Config{DataDir: tmpDir, DBPath: dbPath, DownloadsDir: filepath.Join(tmpDir, "downloads"), SyncInterval: time.Minute, ProbeInterval: time.Minute}
	authMgr := auth.NewManager("preview-secret", false)
	sy := syncer.New(st, time.Minute, nil)
	pr := probe.New(st, time.Minute, nil)
	srv := New(cfg, st, authMgr, sy, pr, nil)

	// 1. Before legacy bootstrap has ever run, forbid ALL writes on settings & plans.
	installWriteForbidTriggers(t, dbPath)

	// Read-only preview of legacy plan via buildPlanFromRequest (same entry point as POST /api/admin/plans/{id}/preview).
	emptyIDs := []int{}
	candLegacy, err := srv.buildPlanFromRequest(ctx, adminPlanRequest{
		Name:            legacyPlan.Name,
		TrafficLimitGB:  200,
		ValidDays:       30,
		DeviceLimit:     3,
		ResetCycle:      model.ResetCycleMonthly,
		NodeIDs:         &emptyIDs,
		InboundBindings: legacyBindings,
	}, &legacyPlan)
	if err != nil {
		t.Fatalf("legacy buildPlanFromRequest preview failed: %v", err)
	}
	if len(candLegacy.NodeIDs) != 0 || len(candLegacy.InboundBindings) != 3 {
		t.Fatalf("unexpected legacy preview candidate: %+v", candLegacy)
	}

	// Read-only ResolvePlanBindingsForInbounds & BuildCurrentSnapshot must also trigger zero writes.
	resolved := nodecatalog.ResolvePlanBindingsForInbounds(ctx, st, legacyPlan, inbounds, true)
	if len(resolved) != 3 {
		t.Fatalf("expected 3 resolved legacy bindings, got %d", len(resolved))
	}
	if _, err := srv.nodeCatalog.BuildCurrentSnapshot(ctx, inbounds, true); err != nil {
		t.Fatalf("BuildCurrentSnapshot failed under read-only triggers: %v", err)
	}
	if done, err := st.IsNodeCatalogBootstrapped(ctx); err != nil || done {
		t.Fatalf("read-only preview unexpectedly ran legacy bootstrap! done=%v err=%v", done, err)
	}

	// 2. Now allow bootstrap once, then re-install read-only triggers and verify catalog node_ids preview triggers zero writes!
	dropWriteForbidTriggers(t, dbPath)
	if _, err := srv.nodeCatalog.EnsureBootstrapped(ctx, inbounds, settings); err != nil {
		t.Fatalf("EnsureBootstrapped: %v", err)
	}
	migratedPlan, err := st.GetPlan(ctx, legacyPlan.ID)
	if err != nil || len(migratedPlan.NodeIDs) != 2 {
		t.Fatalf("expected migrated plan with 2 node_ids, got %+v err=%v", migratedPlan, err)
	}

	installWriteForbidTriggers(t, dbPath)
	defer dropWriteForbidTriggers(t, dbPath)

	previewIDs := []int{1, 4}
	candCatalog, err := srv.buildPlanFromRequest(ctx, adminPlanRequest{
		Name:           migratedPlan.Name,
		TrafficLimitGB: 300,
		ValidDays:      30,
		DeviceLimit:    5,
		ResetCycle:     model.ResetCycleMonthly,
		NodeIDs:        &previewIDs,
	}, &migratedPlan)
	if err != nil {
		t.Fatalf("catalog node_ids buildPlanFromRequest preview failed: %v", err)
	}
	if len(candCatalog.NodeIDs) != 2 || len(candCatalog.InboundBindings) != 3 {
		t.Fatalf("unexpected catalog preview candidate: %+v", candCatalog)
	}

	// Preview with omitted node_ids/inbound_bindings also stays 100% read-only.
	candOmitted, err := srv.buildPlanFromRequest(ctx, adminPlanRequest{
		Name:           migratedPlan.Name,
		TrafficLimitGB: 350,
		ValidDays:      30,
		DeviceLimit:    5,
		ResetCycle:     model.ResetCycleMonthly,
	}, &migratedPlan)
	if err != nil || len(candOmitted.NodeIDs) != 2 || len(candOmitted.InboundBindings) != 3 {
		t.Fatalf("omitted-fields preview failed: cand=%+v err=%v", candOmitted, err)
	}

	// Verify /sub/{token} and /api/member/dashboard also perform zero writes on settings/plans!
	dropWriteForbidTriggers(t, dbPath)
	planID := migratedPlan.ID
	member, err := st.CreateUser(ctx, model.User{
		Username:     "preview_member",
		PasswordHash: "unused",
		Role:         model.RoleMember,
		Status:       model.UserStatusActive,
		PlanID:       &planID,
		SubToken:     "preview-sub-token-001",
		ClientUUID:   "00000000-0000-4000-8000-000000000099",
		XUIEmail:     "preview_member",
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	jwtToken, err := authMgr.Sign(member.ID, member.Username, member.Role)
	if err != nil {
		t.Fatalf("sign member token: %v", err)
	}

	installWriteForbidTriggers(t, dbPath)
	for _, format := range []string{"clash", "v2ray"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/sub/"+member.SubToken+"?format="+format, nil)
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("read-only /sub?format=%s failed (%d): %s", format, rec.Code, rec.Body.String())
		}
	}
	recDash := httptest.NewRecorder()
	reqDash := httptest.NewRequest(http.MethodGet, "/api/member/dashboard", nil)
	reqDash.Header.Set("Authorization", "Bearer "+jwtToken)
	srv.ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("read-only /api/member/dashboard failed (%d): %s", recDash.Code, recDash.Body.String())
	}
}
