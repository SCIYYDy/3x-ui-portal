package server_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
)

func TestNodePublicationReview(t *testing.T) {
	e := newPortalV1TestEnv(t)
	ctx := context.Background()
	path := "/api/admin/node-catalog/2"
	put := map[string]any{"mode": "direct", "host": "edge.example.org", "port": 443, "overrides": map[string]any{"ws_path": "/edge", "tls_override": "tls"}}
	request := func(method, path string, body any, want int, out any) {
		t.Helper()
		res, raw := e.req(e.adminCli, method, path, body)
		if res.StatusCode != want {
			t.Fatalf("%s %s returned %d: %s", method, path, res.StatusCode, raw)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	type review struct {
		ID    string `json:"preview_id"`
		Node  nodecatalog.NodeView
		Users int `json:"affected_users"`
	}
	preview := func() review {
		t.Helper()
		var out review
		request("POST", path+"/preview", put, 200, &out)
		if out.ID == "" || !out.Node.Ready || len(out.Node.Routes) != 1 {
			t.Fatal("incomplete preview")
		}
		return out
	}
	first := preview()
	if cat, _ := e.store.GetNodeCatalog(ctx); cat.Version != 0 || len(cat.Entries) != 0 {
		t.Fatal("preview persisted")
	}
	if first.Users != 0 || first.Node.Routes[0].Origin.Path != "/ws-v1" || first.Node.Routes[0].Public.Path != "/edge" || first.Node.Routes[0].Public.SNI != "ws.example.com" {
		t.Fatal(first.Node.Routes)
	}
	put["preview_id"] = first.ID
	var saved review
	request("PUT", path, put, 200, &saved)
	if !reflect.DeepEqual(saved.Node, first.Node) {
		t.Fatal("save differs from preview")
	}
	request("PUT", path, put, 409, nil)
	var plan struct{ Plan model.Plan }
	request("POST", "/api/admin/plans", map[string]any{"name": "test live", "node_ids": []int{2}}, 201, &plan)
	e.registerMember(plan.Plan.ID, "publication_a")
	changed := preview()
	if changed.Users != 1 || changed.Node.RefCount != 1 {
		t.Fatal("missing plan or member reference")
	}
	e.registerMember(plan.Plan.ID, "publication_b")
	put["preview_id"] = changed.ID
	before, _ := e.store.GetNodeCatalog(ctx)
	request("PUT", path, put, 409, nil)
	stale := preview()
	e.xuiMock.mu.Lock()
	e.xuiMock.findInboundLocked(2).Listen = "::1"
	e.xuiMock.mu.Unlock()
	put["preview_id"] = stale.ID
	request("PUT", path, put, 409, nil)
	expired := preview()
	e.nowMu.Lock()
	e.now = e.now.Add(5 * time.Minute)
	e.nowMu.Unlock()
	put["preview_id"] = expired.ID
	request("PUT", path, put, 409, nil)
	latest := preview()
	put["preview_id"] = latest.ID
	put["host"] = "changed.example.org"
	request("PUT", path, put, 409, nil)
	if after, _ := e.store.GetNodeCatalog(ctx); !reflect.DeepEqual(before, after) {
		t.Fatal("stale confirmation wrote catalog")
	}
	put["mode"] = "cf_domain"
	put["inherit_cf_domain"] = false
	one, two := preview(), preview()
	if one.Users != 2 || len(one.Node.Routes) != 1 || one.Node.Routes[0].Public.SNI != "changed.example.org" || one.Node.Routes[0].Public.TransportHost != "changed.example.org" {
		t.Fatal("switched mapping did not resolve effective public fields")
	}
	statuses := make(chan int, 2)
	for _, id := range []string{one.ID, two.ID} {
		b := map[string]any{}
		for k, v := range put {
			b[k] = v
		}
		b["preview_id"] = id
		go func() { r, _ := e.req(e.adminCli, "PUT", path, b); statuses <- r.StatusCode }()
	}
	got := []int{<-statuses, <-statuses}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 409}) {
		t.Fatalf("concurrent confirmations: %v", got)
	}
	var snap nodecatalog.CatalogSnapshot
	request("GET", "/api/admin/node-catalog", nil, 200, &snap)
	for _, n := range snap.Nodes {
		if n.InboundID == 2 && !reflect.DeepEqual(n, one.Node) {
			t.Fatal("refresh differs from approved mapping")
		}
	}
}

func TestLegacyPublicationBlocksInvalidFlowAndKeepsQuotaEdit(t *testing.T) {
	e := newPortalV1TestEnv(t)
	ctx := context.Background()
	in := e.xuiMock.inbounds[0].ID
	e.xuiMock.mu.Lock()
	e.xuiMock.findInboundLocked(in).StreamSettings = `{"network":"raw","security":"none"}`
	e.xuiMock.mu.Unlock()
	invalid := model.PlanInboundBinding{InboundID: in, PublicHost: "legacy.example.org", Flow: "xtls-rprx-vision"}
	req := map[string]any{"name": "test legacy", "inbound_bindings": []model.PlanInboundBinding{invalid}}
	check := func(method, path string, body any, want int) []byte {
		t.Helper()
		r, b := e.req(e.adminCli, method, path, body)
		if r.StatusCode != want {
			t.Fatalf("%s %s: got %d: %s", method, path, r.StatusCode, b)
		}
		return b
	}
	for _, version := range []bool{false, true} {
		if version {
			req["node_ids"] = []int{}
		}
		if b := check("POST", "/api/admin/plans", req, 400); !strings.Contains(string(b), "Vision") {
			t.Fatal(string(b))
		}
	}
	path := "/api/admin/node-catalog/" + itoa(in)
	mapping := map[string]any{"host": "edge.example.org", "mode": "direct", "overrides": map[string]any{"flow": "xtls-rprx-vision"}}
	check("POST", path+"/preview", mapping, 400)
	check("PUT", path, mapping, 400)
	if cat, _ := e.store.GetNodeCatalog(ctx); cat.Version != 0 || len(cat.Entries) != 0 {
		t.Fatal("invalid mapping wrote catalog")
	}
	// Old stored invalid rows remain editable; a new publication is validated separately.
	old, err := e.store.CreatePlan(ctx, model.Plan{Name: "historical", InboundBindings: []model.PlanInboundBinding{invalid}})
	if err != nil {
		t.Fatal(err)
	}
	path = "/api/admin/plans/" + itoa(int(old.ID))
	check("PUT", path, map[string]any{"name": old.Name, "traffic_limit_gb": 8}, 200)
	kept, _ := e.store.GetPlan(ctx, old.ID)
	if kept.TrafficLimitGB != 8 || !reflect.DeepEqual(kept.InboundBindings, old.InboundBindings) || len(kept.NodeIDs) > 0 {
		t.Fatal("historical entry changed during quota edit")
	}
	if len(nodecatalog.ResolvePlanBindingsForInbounds(ctx, e.store, kept, e.xuiMock.inbounds, true)) != 0 {
		t.Fatal("historical plaintext Vision was republished")
	}
	invalid.PublicHost = "other.example.org"
	req["inbound_bindings"] = []model.PlanInboundBinding{invalid}
	check("POST", path+"/preview", req, 400)
	check("PUT", path, req, 400)
	now, _ := e.store.GetPlan(ctx, old.ID)
	if !reflect.DeepEqual(kept, now) {
		t.Fatal("invalid preview or save wrote the plan")
	}
}

func TestPublicationVisionMatchesObservedMember(t *testing.T) {
	e := newPortalV1TestEnv(t)
	path := "/api/admin/node-catalog/4"
	base := map[string]any{"mode": "direct", "host": "edge.example.org", "port": 443}
	send := func(method, path string, body any, status int) []byte {
		t.Helper()
		resp, b := e.req(e.adminCli, method, path, body)
		if resp.StatusCode != status {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		return b
	}
	send("PUT", path, base, 200)
	b := send("POST", "/api/admin/plans", map[string]any{"name": "vision-test", "node_ids": []int{4}}, 201)
	var created struct{ Plan model.Plan }
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	_, member := e.registerMember(created.Plan.ID, "vision_compat")
	base["overrides"] = map[string]any{"flow": "xtls-rprx-vision"}
	before, _ := e.store.GetNodeCatalog(context.Background())
	send("POST", path+"/preview", base, 400)
	send("PUT", path, base, 400)
	after, _ := e.store.GetNodeCatalog(context.Background())
	if before.Version != after.Version {
		t.Fatal("incompatible member Flow was published")
	}
	e.xuiMock.mu.Lock()
	source := e.xuiMock.findInboundLocked(4)
	raw, err := json.Marshal(map[string]any{"clients": []map[string]string{{"id": member.ClientUUID, "flow": "xtls-rprx-vision"}}})
	if err != nil {
		t.Fatal(err)
	}
	source.Settings = string(raw)
	e.xuiMock.mu.Unlock()
	send("PUT", path, base, 200)
}

func TestPlanReviewUsesLiveOriginForBothSides(t *testing.T) {
	e := newPortalV1TestEnv(t)
	request := func(method, path string, body any, out any) {
		t.Helper()
		resp, raw := e.req(e.adminCli, method, path, body)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("%s %d %s", path, resp.StatusCode, raw)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	request("PUT", "/api/admin/node-catalog/2", map[string]any{"mode": "direct", "host": "ws.example.org"}, nil)
	var saved struct{ Plan model.Plan }
	request("POST", "/api/admin/plans", map[string]any{"name": "live origin", "node_ids": []int{2}}, &saved)
	e.xuiMock.mu.Lock()
	e.xuiMock.findInboundLocked(2).StreamSettings = `{"network":"ws","wsSettings":{"path":"/new-origin"}}`
	e.xuiMock.mu.Unlock()
	var result struct {
		Before []nodecatalog.Route `json:"before_routes"`
		After  []nodecatalog.Route `json:"after_routes"`
	}
	request("POST", "/api/admin/plans/"+itoa(int(saved.Plan.ID))+"/preview", map[string]any{"name": saved.Plan.Name, "traffic_limit_gb": 3, "node_ids": []int{2}}, &result)
	if len(result.Before) != 1 || !reflect.DeepEqual(result.Before, result.After) || result.Before[0].Public.Path != "/new-origin" {
		t.Fatal(result)
	}
	stored, _ := e.store.GetPlan(context.Background(), saved.Plan.ID)
	if !reflect.DeepEqual(stored.InboundBindings, saved.Plan.InboundBindings) {
		t.Fatal("preview persisted a new projection")
	}
}
