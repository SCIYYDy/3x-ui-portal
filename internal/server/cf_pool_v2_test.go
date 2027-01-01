package server_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// Exercise real Portal HTTP, file-backed SQLite and a loopback mock panel. A database
// write trigger proves that preview is read-only and that the second plan rolls back
// together with the first plan and pool when confirmation fails partway.
func TestCFPoolV2AtomicHTTPAndSubscriptions(t *testing.T) {
	e := newPortalV1TestEnv(t)
	e.seedDefaultCatalog()
	ctx := context.Background()
	const base = "/api/admin/cf-pool"
	call := func(cli *http.Client, method, path string, req any, status int, out any) {
		t.Helper()
		resp, raw := e.req(cli, method, path, req)
		if resp.StatusCode != status {
			t.Fatalf("%s %s status=%d want=%d, body=%s", method, path, resp.StatusCode, status, raw)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	create := func(name string, ids []int) model.Plan {
		var out struct {
			Plan model.Plan `json:"plan"`
		}
		call(e.adminCli, "POST", "/api/admin/plans", map[string]any{"name": name, "node_ids": ids, "traffic_limit_gb": 100, "traffic_rate": 1.5, "device_limit": 2, "valid_days": 30, "reset_cycle": "monthly"}, 201, &out)
		return out.Plan
	}
	pure := create("pure", []int{1, 2})
	mixed := create("mixed", []int{1, 2, 4})
	c1, u1 := e.registerMember(pure.ID, "pure_cf")
	c2, u2 := e.registerMember(mixed.ID, "mixed_cf")
	for _, ep := range []struct{ method, path string }{{"GET", base}, {"POST", base + "/preview"}, {"POST", base + "/apply"}} {
		call(http.DefaultClient, ep.method, ep.path, nil, 401, nil)
		call(c1, ep.method, ep.path, nil, 403, nil)
	}
	e.xuiMock.setTraffic(1, xui.ClientEmailForInbound(u1.XUIEmail, 1), 10, 10)
	if _, err := e.syncer.SyncOnce(ctx, e.nowFunc()); err != nil {
		t.Fatal(err)
	}
	initialUser, err := e.store.GetUserByID(ctx, u1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if initialUser.TrafficUsedBytes != 30 {
		t.Fatalf("billing at 1.5x=%d want 30", initialUser.TrafficUsedBytes)
	}
	mutations := func() string {
		e.xuiMock.mu.Lock()
		defer e.xuiMock.mu.Unlock()
		return fmt.Sprint(e.xuiMock.addCalls, e.xuiMock.updateCalls, e.xuiMock.deleteCalls)
	}
	initialMutations := mutations()
	getPool := func() nodecatalog.PoolView {
		var out struct {
			Pool nodecatalog.PoolView `json:"pool"`
		}
		call(e.adminCli, "GET", base, nil, 200, &out)
		return out.Pool
	}
	preview := func(action map[string]any, status int) nodecatalog.PoolReview {
		t.Helper()
		action["revision"] = getPool().Revision
		var out nodecatalog.PoolReview
		call(e.adminCli, "POST", base+"/preview", action, status, &out)
		return out
	}
	apply := func(v nodecatalog.PoolReview, status int) {
		t.Helper()
		call(e.adminCli, "POST", base+"/apply", map[string]any{"preview_id": v.PreviewID}, status, nil)
	}
	// Seed the probe cache at 6/7. The next status read after disabling an address
	// must reflect the committed pool even before any new measurement runs.
	e.prober.SetThresholds(50*time.Millisecond, 40*time.Millisecond)
	if _, err := e.prober.ProbeOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.prober.CachedInbounds(); !ok {
		t.Fatal("expected populated inbound cache")
	}
	check := func(label string, n1, n2 int) {
		t.Helper()
		for i, want := range []int{n1, n2} {
			name := []string{pure.Name, mixed.Name}[i]
			adminCount := 0
			for _, n := range e.prober.AdminStatus(ctx) {
				if slices.Contains(n.PlanNames, name) {
					adminCount++
				}
			}
			if adminCount != want {
				t.Fatalf("%s cached admin probe count %d for %s, want %d", label, adminCount, name, want)
			}
			member := []model.User{u1, u2}[i]
			cli := []*http.Client{c1, c2}[i]
			clash, uris := fetchSubNodes(t, e.portalTS.URL, member.SubToken)
			if len(uris) != want || len(clash) != want {
				t.Fatalf("%s subscriptions %d/%d want %d", label, len(uris), len(clash), want)
			}
			resp, _ := e.req(cli, "GET", "/sub/"+member.SubToken, nil)
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatal("subscription cache policy")
			}
			var dash struct {
				NodeCount int `json:"node_count"`
			}
			call(cli, "GET", "/api/member/dashboard", nil, 200, &dash)
			var status struct {
				Nodes []json.RawMessage `json:"nodes"`
			}
			call(cli, "GET", "/api/member/nodes/status", nil, 200, &status)
			if dash.NodeCount != want || len(status.Nodes) != want {
				t.Fatalf("%s dashboard/probe=%d/%d want %d", label, dash.NodeCount, len(status.Nodes), want)
			}
			ids, n, cp := readRawPlanNodeIDsAndSyncCount(t, e.dbPath, []int64{pure.ID, mixed.ID}[i])
			if n != want || cp != 0 || ids != []string{"[1,2]", "[1,2,4]"}[i] {
				t.Fatalf("%s DB %s %d checkpoint=%d", label, ids, n, cp)
			}
			if i == 1 && (!strings.Contains(uris[want-1], "203.0.113.10:8443") || !strings.Contains(uris[want-1], "security=reality")) {
				t.Fatalf("%s direct changed", label)
			}
		}
		t.Logf("%s: V2Ray/Clash, dashboard, admin/member probe and SQLite agree on pure=%d mixed=%d", label, n1, n2)
	}
	check("baseline", 6, 7)
	db, err := sql.Open("sqlite", e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sqlExec := func(q string) {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, tbl := range []string{"settings", "plans", "users", "plan_sync_state", "user_quota_overrides"} {
		for _, op := range []string{"insert", "update", "delete"} {
			sqlExec(fmt.Sprintf("CREATE TRIGGER protect_%s_%s BEFORE %s ON %s BEGIN SELECT RAISE(ABORT,'preview wrote data'); END", tbl, op, op, tbl))
		}
	}
	toggle := map[string]any{"action": "toggle", "address": "198.51.100.11", "enabled": false}
	v := preview(toggle, 200)
	if v.AffectedInbounds != 2 || v.AffectedPlans != 2 || len(v.Plans) != 2 || v.Plans[0].BeforeNodes != 6 || v.Plans[0].AfterNodes != 4 || v.Plans[1].BeforeNodes != 7 || v.Plans[1].AfterNodes != 5 {
		t.Fatalf("preview=%+v", v)
	}
	for _, tbl := range []string{"settings", "plans", "users", "plan_sync_state", "user_quota_overrides"} {
		for _, op := range []string{"insert", "update", "delete"} {
			sqlExec("DROP TRIGGER protect_" + tbl + "_" + op)
		}
	}
	sqlExec(fmt.Sprintf("CREATE TRIGGER fail_second BEFORE UPDATE ON plans WHEN NEW.id=%d BEGIN SELECT RAISE(ABORT,'injected failure'); END", mixed.ID))
	apply(v, 500)
	if getPool().Revision != v.Pool.Revision {
		t.Fatal("pool changed on rollback")
	}
	check("failed second plan rolled back", 6, 7)
	sqlExec("DROP TRIGGER fail_second")
	v = preview(toggle, 200)
	other := preview(toggle, 200)
	apply(v, 200)
	apply(v, 409)
	apply(other, 409)
	check("disabled", 4, 5)
	old := preview(map[string]any{"action": "delete", "address": "198.51.100.11"}, 200)
	e.restart()
	check("restarted while disabled", 4, 5)
	apply(old, 409)
	apply(preview(map[string]any{"action": "delete", "address": "198.51.100.11"}, 200), 200)
	apply(preview(map[string]any{"action": "restore", "address": "198.51.100.11"}, 200), 200)
	check("restored", 6, 7)
	apply(preview(map[string]any{"action": "delete", "address": "198.51.100.12"}, 200), 200)
	apply(preview(map[string]any{"action": "delete", "address": "198.51.100.13"}, 200), 200)
	preview(toggle, 409)
	if len(getPool().Addresses) != 1 {
		t.Fatal("last enabled address changed")
	}
	current, err := e.store.GetUserByID(ctx, u1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(initialUser, current) {
		t.Fatal("pool edits changed member identity, billing or expiry")
	}
	if got := mutations(); got != initialMutations {
		t.Fatal("pool edit wrote upstream clients")
	}
	t.Log("pool-only actions: 0 panel client writes, billed bytes=30 before/after, 401/403 for all three endpoints")
}

func TestCFPoolV2LegacyConversion(t *testing.T) {
	e := newPortalV1TestEnv(t)
	e.seedDefaultCatalog()
	ctx := context.Background()
	p, err := e.store.CreatePlan(ctx, model.Plan{Name: "historical", TrafficLimitGB: 100, TrafficRate: 1, ValidDays: 30, DeviceLimit: 2, ResetCycle: "monthly", InboundBindings: []model.PlanInboundBinding{{InboundID: 1, Remark: "custom", PublicHost: "old.example.org", PublicPort: 8443, SNI: "old.example.org", GRPCServiceName: "legacy"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, u := e.registerMember(p.ID, "legacy_convert")
	path := "/api/admin/plans/" + itoa(int(p.ID))
	change := map[string]any{"name": p.Name, "traffic_limit_gb": 100, "valid_days": 30, "device_limit": 2, "traffic_rate": 1, "reset_cycle": "monthly", "node_ids": []int{1, 2}}
	r, b := e.req(e.adminCli, "POST", path+"/preview", change)
	var preview struct {
		ID     string                     `json:"conversion_preview_id"`
		Before []model.PlanInboundBinding `json:"before_bindings"`
		After  []model.PlanInboundBinding `json:"after_bindings"`
		Users  int                        `json:"affected_users"`
	}
	if r.StatusCode != 200 || json.Unmarshal(b, &preview) != nil || !reflect.DeepEqual(preview.Before, p.InboundBindings) || len(preview.After) != 6 || preview.Users != 1 {
		t.Fatalf("conversion preview: %d %s", r.StatusCode, b)
	}
	key := fmt.Sprintf("migration.plan_conversion.%d.%d", p.ID, p.UpdatedAt.UnixNano())
	if _, ok, err := e.store.GetRawSetting(ctx, key); err != nil || ok {
		t.Fatalf("preview wrote conversion backup: %v", err)
	}
	change["conversion_preview_id"] = preview.ID
	r, b = e.req(e.adminCli, "PUT", path, change)
	var result struct {
		Sync struct {
			Status string `json:"status"`
		} `json:"sync"`
	}
	if r.StatusCode != 200 || json.Unmarshal(b, &result) != nil || result.Sync.Status != "succeeded" {
		t.Fatalf("conversion: %d %s", r.StatusCode, b)
	}
	data, ok, err := e.store.GetRawSetting(ctx, key)
	var backup model.Plan
	if err != nil || !ok || json.Unmarshal([]byte(data), &backup) != nil || !reflect.DeepEqual(backup.InboundBindings, p.InboundBindings) || len(backup.NodeIDs) != 0 {
		t.Fatalf("legacy backup missing: %v", err)
	}
	current, err := e.store.GetPlan(ctx, p.ID)
	if err != nil || !reflect.DeepEqual(current.InboundBindings, preview.After) {
		t.Fatalf("committed target differs from preview: %v", err)
	}
	for _, id := range []int{1, 2} {
		if n := e.xuiMock.clientCountForEmail(id, xui.ClientEmailForInbound(u.XUIEmail, id)); n != 1 {
			t.Fatalf("inbound %d synced client count %d", id, n)
		}
	}
	t.Log("legacy custom parameters backed up before conversion; preview 1 -> 6 nodes, 1 member; existing sync succeeded with 1 client per inbound")
}
