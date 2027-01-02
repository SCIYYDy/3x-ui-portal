package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
)

func TestLegacyConversionReviewedSnapshot(t *testing.T) {
	for _, scenario := range []string{"same_count_pool", "default_domain", "selected_node", "original_plan", "changed_members", "converted_elsewhere", "scheduled_same_count", "upstream_params", "origin_listener", "missing_token", "expired", "different_request", "panel_unavailable"} {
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
				BeforeRoutes []nodecatalog.Route        `json:"before_routes"`
				AfterRoutes  []nodecatalog.Route        `json:"after_routes"`
				ID           string                     `json:"conversion_preview_id"`
				After        []model.PlanInboundBinding `json:"after_bindings"`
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
			if len(v.BeforeRoutes) != 1 || v.BeforeRoutes[0].Public.Host != "before.example.org" || len(v.AfterRoutes) != len(v.After) ||
				len(v.AfterRoutes) == 0 || v.AfterRoutes[0].Origin.Host != "127.0.0.1" || v.AfterRoutes[0].Public.SNI != "old-domain.example.org" ||
				v.AfterRoutes[0].ProtocolStatus != model.ProtocolPending {
				t.Fatalf("incorrect effective before/after routes: %+v %+v", v.BeforeRoutes, v.AfterRoutes)
			}
			switch scenario {
			case "panel_unavailable":
				e.xuiTS.Close()
			case "same_count_pool":
				request("PUT", "/api/admin/cf-pool", map[string]any{"addresses": []string{"198.51.100.20", "198.51.100.21", "198.51.100.22"}}, 200, nil)
			case "scheduled_same_count":
				now := e.nowFunc().Add(7 * time.Hour)
				e.srv.NodeCatalog().SetNowFunc(func() time.Time { return now })
				if ran, err := e.srv.NodeCatalog().RefreshIfDue(ctx); !ran || err != nil {
					t.Fatalf("scheduled refresh %v %v", ran, err)
				}
			case "origin_listener":
				e.xuiMock.mu.Lock()
				e.xuiMock.findInboundLocked(1).Listen = "::1"
				e.xuiMock.mu.Unlock()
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
			expected := http.StatusConflict
			if scenario == "panel_unavailable" {
				expected = http.StatusBadGateway
				var problem struct {
					NewPreview bool `json:"requires_conversion_preview"`
				}
				if json.Unmarshal(b, &problem) != nil || !problem.NewPreview {
					t.Fatalf("missing recovery advice: %s", b)
				}
				request("PUT", path, body, http.StatusConflict, nil)
			}
			if resp.StatusCode != expected || !strings.Contains(string(b), "重新预览") || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeUser, afterUser) || oldBackups != backups() || oldWrites != mutations() {
				t.Fatal("stale confirmation accepted or caused side effects")
			}
			if scenario == "converted_elsewhere" || scenario == "panel_unavailable" {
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
	for _, scenario := range []string{"panel_error", "request_canceled"} {
		t.Run(scenario, func(t *testing.T) {
			testLegacyConversionRecovery(t, scenario == "request_canceled")
		})
	}
}

func testLegacyConversionRecovery(t *testing.T, cancelRequest bool) {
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
	body := map[string]any{"name": plan.Name, "node_ids": []int{1, 2}, "traffic_rate": 2}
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
	const mb = 1 << 20
	for _, u := range []model.User{first, second} {
		e.xuiMock.setTraffic(1, u.XUIEmail+"-in1", 0, 2*mb)
	}
	preview()
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.xuiMock.mu.Lock()
	target := func(id int, email string) bool { return id == 2 && email == second.XUIEmail+"-in2" }
	expectedStatus := http.StatusBadGateway
	if cancelRequest {
		expectedStatus = http.StatusGatewayTimeout
		e.xuiMock.beforeAddHook = func(upstreamCtx context.Context, id int, email string) {
			if target(id, email) {
				cancel()
				<-upstreamCtx.Done()
			}
		}
	} else {
		e.xuiMock.failAddHook = target
	}
	e.xuiMock.mu.Unlock()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(requestCtx, "PUT", path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	origin, err := url.Parse(e.portalTS.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range e.adminCli.Jar.Cookies(origin) {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	r, b := rec.Result(), rec.Body.Bytes()
	defer r.Body.Close()
	var failure struct {
		Error           string
		RequiresPreview bool `json:"requires_conversion_preview"`
		Sync            struct {
			Status      string
			Retryable   bool
			SyncedUsers int `json:"synced_users"`
		}
	}
	if r.StatusCode != expectedStatus || json.Unmarshal(b, &failure) != nil || failure.Sync.Status != "partial_failure" ||
		failure.Sync.Retryable || !failure.RequiresPreview || failure.Sync.SyncedUsers != 1 || !strings.Contains(failure.Error, "重新预览") {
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
	e.xuiMock.beforeAddHook = nil
	e.xuiMock.mu.Unlock()
	r, _ = e.req(e.adminCli, "PUT", path, body)
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("consumed ticket before restart: HTTP %d", r.StatusCode)
	}
	e.closeServer()
	e.openServer(false)
	checkMember := func(u model.User, count int, billed int64) {
		t.Helper()
		clash, uris := fetchSubNodes(t, e.portalTS.URL, u.SubToken)
		current, err := e.store.GetUserByID(ctx, u.ID)
		if err != nil || len(clash) != count || len(uris) != count || current.TrafficUsedBytes != billed {
			t.Fatalf("member %d: clash=%d uri=%d billed=%d err=%v", u.ID, len(clash), len(uris), current.TrafficUsedBytes, err)
		}
	}
	checkMember(first, 6, 2*mb)
	checkMember(second, 1, 0)
	e.xuiMock.setTraffic(1, first.XUIEmail+"-in1", 0, 3*mb)
	e.xuiMock.setTraffic(2, first.XUIEmail+"-in2", 0, mb)
	e.xuiMock.setTraffic(1, second.XUIEmail+"-in1", 0, 4*mb)
	if _, err := e.syncer.SyncOnce(ctx, e.nowFunc().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	checkMember(first, 6, 6*mb)
	checkMember(second, 1, 4*mb)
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
	checkMember(first, 6, 6*mb)
	checkMember(second, 6, 4*mb)
	t.Logf("partial_failure %d, consumed confirmation 409, fresh confirmation 200; backup preserved, one successful add per member, billed 6/4 MiB; subscriptions 6/1 -> 6/6", expectedStatus)
}
