package server_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
)

func TestLegacyConversionReviewedSnapshot(t *testing.T) {
	for _, scenario := range []string{"same_count_pool", "default_domain", "selected_node", "original_plan", "changed_members", "converted_elsewhere", "scheduled_same_count", "upstream_params", "missing_token", "expired", "different_request"} {
		t.Run(scenario, func(t *testing.T) {
			e := newPortalV1TestEnv(t)
			e.seedDefaultCatalog()
			ctx := context.Background()
			request := func(method, path string, body any, status int, dest any) {
				t.Helper()
				r, b := e.req(e.adminCli, method, path, body)
				if r.StatusCode != status {
					t.Fatalf("%s %s expected %d got %d %s", method, path, status, r.StatusCode, b)
				}
				if dest != nil {
					if err := json.Unmarshal(b, dest); err != nil {
						t.Fatal(err)
					}
				}
			}
			poolAction := func(action map[string]any) {
				var state struct{ Pool nodecatalog.PoolView }
				request("GET", "/api/admin/cf-pool", nil, 200, &state)
				action["revision"] = state.Pool.Revision
				var preview nodecatalog.PoolReview
				request("POST", "/api/admin/cf-pool/preview", action, 200, &preview)
				request("POST", "/api/admin/cf-pool/apply", map[string]string{"preview_id": preview.PreviewID}, 200, nil)
			}
			poolAction(map[string]any{"action": "default_domain", "default_cf_domain": "old-domain.example.org"})
			request("PUT", "/api/admin/node-catalog/1", map[string]any{"mode": "cf_pool", "inherit_cf_domain": true}, 200, nil)
			p, err := e.store.CreatePlan(ctx, model.Plan{Name: "custom", TrafficLimitGB: 100, TrafficRate: 1, ValidDays: 30, DeviceLimit: 2, ResetCycle: "monthly", InboundBindings: []model.PlanInboundBinding{{InboundID: 1, PublicHost: "before.example.org", PublicPort: 443, SNI: "old.example.org", Remark: "custom"}}})
			if err != nil {
				t.Fatal(err)
			}
			_, member := e.registerMember(p.ID, "first_member")
			path := "/api/admin/plans/" + itoa(int(p.ID))
			body := map[string]any{"name": p.Name, "node_ids": []int{1, 2}, "traffic_limit_gb": 100, "valid_days": 30, "reset_cycle": "monthly", "device_limit": 2}
			type result struct {
				ID    string                     `json:"conversion_preview_id"`
				After []model.PlanInboundBinding `json:"after_bindings"`
			}
			preview := func() result { var v result; request("POST", path+"/preview", body, 200, &v); return v }
			if scenario == "scheduled_same_count" {
				var calls atomic.Int32
				e.srv.NodeCatalog().SetHTTPClient(&http.Client{Transport: simRoundTripFunc(func(*http.Request) (*http.Response, error) {
					address := fmt.Sprintf("remote-%d.example.org", calls.Add(1))
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(address)), Header: http.Header{}}, nil
				})})
				poolAction(map[string]any{"action": "refresh", "source_url": "https://feed.example.org/list", "auto_refresh": true})
			}
			v := preview()
			switch scenario {
			case "same_count_pool":
				request("PUT", "/api/admin/cf-pool", map[string]any{"addresses": []string{"198.51.100.20", "198.51.100.21", "198.51.100.22"}}, 200, nil)
			case "scheduled_same_count":
				now := e.nowFunc().Add(7 * time.Hour)
				e.srv.NodeCatalog().SetNowFunc(func() time.Time { return now })
				if ran, err := e.srv.NodeCatalog().RefreshIfDue(ctx); !ran || err != nil {
					t.Fatalf("scheduled refresh %v %v", ran, err)
				}
			case "upstream_params":
				e.xuiMock.mu.Lock()
				e.xuiMock.findInboundLocked(1).Protocol = "vmess"
				e.xuiMock.mu.Unlock()
			case "missing_token":
				v.ID = ""
			case "expired":
				e.nowMu.Lock()
				e.now = e.now.Add(5 * time.Minute)
				e.nowMu.Unlock()
			case "different_request":
				body["traffic_limit_gb"] = 123
			case "default_domain":
				poolAction(map[string]any{"action": "default_domain", "default_cf_domain": "new-domain.example.org"})
			case "selected_node":
				request("PUT", "/api/admin/node-catalog/1", map[string]any{"mode": "cf_pool", "host": "alternate.example.org", "inherit_cf_domain": false}, 200, nil)
			case "original_plan":
				request("PUT", path, map[string]any{"name": "edited elsewhere", "traffic_limit_gb": 101}, 200, nil)
			case "changed_members":
				e.registerMember(p.ID, "second_member")
			case "converted_elsewhere":
				v2 := preview()
				body["conversion_preview_id"] = v2.ID
				request("PUT", path, body, 200, nil)
			}
			before, _ := e.store.GetPlan(ctx, p.ID)
			beforeUser, _ := e.store.GetUserByID(ctx, member.ID)
			raw, err := sql.Open("sqlite", e.dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			backups := func() int {
				var n int
				if err := raw.QueryRow("SELECT count(*) FROM settings WHERE key LIKE 'migration.plan_conversion.%'").Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			oldBackups := backups()
			mutations := func() string {
				e.xuiMock.mu.Lock()
				defer e.xuiMock.mu.Unlock()
				return fmt.Sprint(e.xuiMock.addCalls, e.xuiMock.updateCalls, e.xuiMock.deleteCalls)
			}
			oldWrites := mutations()
			body["conversion_preview_id"] = v.ID
			resp, b := e.req(e.adminCli, "PUT", path, body)
			after, _ := e.store.GetPlan(ctx, p.ID)
			afterUser, _ := e.store.GetUserByID(ctx, member.ID)
			t.Logf("HTTP %d preview_nodes=%d saved_nodes=%d saved_equals_preview=%v plan_changed=%v member_changed=%v panel_writes_changed=%v backups_delta=%d", resp.StatusCode, len(v.After), len(after.InboundBindings), reflect.DeepEqual(v.After, after.InboundBindings), !reflect.DeepEqual(before, after), !reflect.DeepEqual(beforeUser, afterUser), oldWrites != mutations(), backups()-oldBackups)
			if resp.StatusCode != http.StatusConflict || !strings.Contains(string(b), "重新预览") || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeUser, afterUser) || oldBackups != backups() || oldWrites != mutations() {
				t.Fatal("stale confirmation accepted or caused side effects")
			}
			if scenario == "converted_elsewhere" {
				return
			}
			fresh := preview()
			body["conversion_preview_id"] = fresh.ID
			request("PUT", path, body, 200, nil)
			after, _ = e.store.GetPlan(ctx, p.ID)
			if !reflect.DeepEqual(fresh.After, after.InboundBindings) || backups() != 1 {
				t.Fatal("fresh preview retry did not commit reviewed bindings")
			}
		})
	}
}

func TestReviewReverseReferenceAndOfflineSource(t *testing.T) {
	e := newPortalV1TestEnv(t)
	e.seedDefaultCatalog()
	post := func(method, path string, body any, status int, out any) {
		t.Helper()
		r, b := e.req(e.adminCli, method, path, body)
		if r.StatusCode != status {
			t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const base = "/api/admin/cf-pool"
	pool := func() nodecatalog.PoolView {
		var v struct{ Pool nodecatalog.PoolView }
		post("GET", base, nil, 200, &v)
		return v.Pool
	}
	preview := func(a map[string]any) nodecatalog.PoolReview {
		a["revision"] = pool().Revision
		var v nodecatalog.PoolReview
		post("POST", base+"/preview", a, 200, &v)
		return v
	}
	apply := func(v nodecatalog.PoolReview, status int) {
		post("POST", base+"/apply", map[string]string{"preview_id": v.PreviewID}, status, nil)
	}
	v := preview(map[string]any{"action": "add", "addresses_text": "another.example.org"})
	post("POST", "/api/admin/plans", map[string]any{"name": "new reference", "node_ids": []int{1}}, 201, nil)
	before := pool()
	apply(v, 409)
	if !reflect.DeepEqual(pool(), before) {
		t.Fatal("stale pool apply wrote changes")
	}
	apply(preview(map[string]any{"action": "source", "source_url": "https://offline.example.org/list", "auto_refresh": true}), 200)
	var calls atomic.Int32
	e.srv.NodeCatalog().SetHTTPClient(&http.Client{Transport: simRoundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("unavailable")), Header: http.Header{}}, nil
	})})
	failed := pool()
	post("POST", base+"/preview", map[string]any{"revision": failed.Revision, "action": "refresh"}, 502, nil)
	apply(preview(map[string]any{"action": "source", "auto_refresh": false}), 200)
	after := pool()
	ran, err := e.srv.NodeCatalog().RefreshIfDue(context.Background())
	if err != nil || ran || after.AutoRefresh || failed.SourceURL != after.SourceURL || !reflect.DeepEqual(failed.Addresses, after.Addresses) || calls.Load() != 1 {
		t.Fatal("disabling refresh depended on the offline source")
	}
	t.Log("pool preview -> new referencing plan -> 409 with unchanged pool; HTTPS 503 -> source(auto_refresh=false) preview/apply 200; 0 further fetches; URL and active addresses retained")
}

func TestLegacyConversionCheckpointAndPoolReview(t *testing.T) {
	e := newPortalV1TestEnv(t)
	e.seedDefaultCatalog()
	ctx := context.Background()
	plan, err := e.store.CreatePlan(ctx, model.Plan{Name: "staged conversion", ResetCycle: "none", TrafficRate: 1, InboundBindings: []model.PlanInboundBinding{{InboundID: 1, PublicHost: "legacy.example.org", PublicPort: 443}}})
	if err != nil {
		t.Fatal(err)
	}
	_, first := e.registerMember(plan.ID, "conversion_first")
	_, second := e.registerMember(plan.ID, "conversion_second")
	path := "/api/admin/plans/" + itoa(int(plan.ID))
	body := map[string]any{"name": plan.Name, "node_ids": []int{1, 2}}
	preview := func() {
		t.Helper()
		resp, raw := e.req(e.adminCli, "POST", path+"/preview", body)
		var v struct {
			ID string `json:"conversion_preview_id"`
		}
		if resp.StatusCode != 200 || json.Unmarshal(raw, &v) != nil || v.ID == "" {
			t.Fatalf("conversion preview %d %s", resp.StatusCode, raw)
		}
		body["conversion_preview_id"] = v.ID
	}
	preview()
	e.xuiMock.mu.Lock()
	e.xuiMock.failAddHook = func(id int, email string) bool { return id == 2 && email == second.XUIEmail+"-in2" }
	e.xuiMock.mu.Unlock()
	r, b := e.req(e.adminCli, "PUT", path, body)
	if r.StatusCode != 502 || !strings.Contains(string(b), "partial_failure") {
		t.Fatalf("partial conversion %d %s", r.StatusCode, b)
	}
	checkpoint, err := e.store.GetPlanSyncState(ctx, plan.ID)
	if err != nil || checkpoint == nil || !checkpoint.HasSyncedUser(first.ID) {
		t.Fatal("missing successful member checkpoint")
	}
	key := fmt.Sprintf("migration.plan_conversion.%d.%d", plan.ID, plan.UpdatedAt.UnixNano())
	backup, ok, err := e.store.GetRawSetting(ctx, key)
	if err != nil || !ok {
		t.Fatal("missing original backup")
	}
	e.xuiMock.mu.Lock()
	e.xuiMock.failAddHook = nil
	e.xuiMock.mu.Unlock()
	e.closeServer()
	e.openServer(false)
	r, b = e.req(e.adminCli, "PUT", path, body)
	if r.StatusCode != 409 {
		t.Fatalf("old confirmation after restart %d %s", r.StatusCode, b)
	}
	pool, err := e.store.GetCFPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r, b = e.req(e.adminCli, "POST", "/api/admin/cf-pool/preview", map[string]any{"action": "add", "addresses_text": "late.example.org", "revision": pool.Revision})
	var poolReview nodecatalog.PoolReview
	if r.StatusCode != 200 || json.Unmarshal(b, &poolReview) != nil {
		t.Fatalf("pool preview %d %s", r.StatusCode, b)
	}
	preview()
	r, b = e.req(e.adminCli, "PUT", path, body)
	if r.StatusCode != 200 || !strings.Contains(string(b), "succeeded") {
		t.Fatalf("retry %d %s", r.StatusCode, b)
	}
	checkpoint, err = e.store.GetPlanSyncState(ctx, plan.ID)
	if err != nil || checkpoint != nil {
		t.Fatal("checkpoint retained after successful retry")
	}
	if b2, ok, err := e.store.GetRawSetting(ctx, key); err != nil || !ok || b2 != backup {
		t.Fatal("retry changed the backup")
	}
	for _, u := range []model.User{first, second} {
		email := u.XUIEmail + "-in2"
		if e.xuiMock.clientCountForEmail(2, email) != 1 {
			t.Fatal("duplicate or missing client after retry")
		}
		e.xuiMock.mu.Lock()
		count := e.xuiMock.addCalls[2][email]
		e.xuiMock.mu.Unlock()
		if count != 1 {
			t.Fatalf("successful add count=%d", count)
		}
	}
	r, b = e.req(e.adminCli, "POST", "/api/admin/cf-pool/apply", map[string]string{"preview_id": poolReview.PreviewID})
	if r.StatusCode != 409 {
		t.Fatalf("pool apply after conversion %d %s", r.StatusCode, b)
	}
	t.Log("partial_failure 502; checkpoint and original backup survived restart; consumed ticket 409; new review 200; one successful add per member; pool preview before completed conversion returned 409")
}
