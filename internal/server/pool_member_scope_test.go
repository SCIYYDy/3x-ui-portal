package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

func TestPoolReviewMemberScopeAndColdStatus(t *testing.T) {
	e := newPortalV1TestEnv(t)
	e.seedDefaultCatalog()
	ctx := context.Background()
	const path = "/api/admin/cf-pool"
	api := func(method, url string, body any, status int, out any) {
		t.Helper()
		r, b := e.req(e.adminCli, method, url, body)
		if r.StatusCode != status {
			t.Fatalf("%s %s: %d %s", method, url, r.StatusCode, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	preview := func(action map[string]any) nodecatalog.PoolReview {
		t.Helper()
		var current struct{ Pool nodecatalog.PoolView }
		api("GET", path, nil, 200, &current)
		action["revision"] = current.Pool.Revision
		var v nodecatalog.PoolReview
		api("POST", path+"/preview", action, 200, &v)
		return v
	}
	apply := func(v nodecatalog.PoolReview, code int) {
		t.Helper()
		api("POST", path+"/apply", map[string]string{"preview_id": v.PreviewID}, code, nil)
	}
	p, err := e.store.CreatePlan(ctx, model.Plan{Name: "historical", TrafficRate: 1, InboundBindings: []model.PlanInboundBinding{{InboundID: 1, Remark: "old", PublicHost: "old.example.org", PublicPort: 443}}})
	if err != nil {
		t.Fatal(err)
	}
	_, first := e.registerMember(p.ID, "scope_first")
	_, second := e.registerMember(p.ID, "scope_second")
	action := map[string]any{"action": "toggle", "address": "198.51.100.13", "enabled": false}
	before := preview(action)
	target := p
	target.NodeIDs = []int{1, 2, 4}
	cp := store.PlanSyncState{PlanID: p.ID, BasePlan: p, TargetPlan: target, SyncedUserIDs: []int64{first.ID}}
	persist := func() {
		t.Helper()
		if err := e.store.SavePlanSyncState(ctx, cp); err != nil {
			t.Fatal(err)
		}
	}
	persist()
	apply(before, 409)
	review := preview(action)
	if len(review.Plans) != 1 || review.Pool.PlanRefCount != 1 || len(review.Pool.ReferencedPlans) != 1 || review.Pool.ReferencedPlans[0].ID != p.ID {
		t.Fatalf("missing deduplicated reference: %+v", review)
	}
	imp := review.Plans[0]
	if imp.PublishedBeforeNodes == nil || *imp.PublishedBeforeNodes != 1 || imp.TotalMembers != 2 || imp.PublishedAffected || !reflect.DeepEqual(imp.MemberGroups, []nodecatalog.MemberImpact{{Members: 1, BeforeNodes: 7, AfterNodes: 5}}) {
		t.Fatalf("affected cohort: %+v", imp)
	}
	// Same number of affected members, different person. EffectivePlanForUser
	// gives an intermediate override precedence over the synced member list.
	cp.UserPlans = map[int64]model.Plan{first.ID: p, second.ID: target}
	persist()
	apply(review, 409)
	rev := preview(action)
	stored, _ := e.store.GetPlanSyncState(ctx, p.ID)
	e.closeServer()
	e.openServer(false)
	apply(rev, 409) // in-memory preview expires across restart
	apply(preview(action), 200)
	assertNodes := func(user model.User, want int) []probe.MemberNodeStatus {
		t.Helper()
		got, err := e.prober.MemberStatusForUser(ctx, user)
		clash, uris := fetchSubNodes(t, e.portalTS.URL, user.SubToken)
		if err != nil || len(got) != want || len(uris) != want || len(clash) != want {
			t.Fatalf("status/sub %v %d/%d err=%v", got, len(clash), len(uris), err)
		}
		return got
	}
	for _, n := range assertNodes(second, 5) {
		if n.CheckedAt != nil || n.Status != probe.StatusUnknown {
			t.Fatal("cold endpoint inherited a measurement")
		}
	}
	assertNodes(first, 1)
	e.prober.SetThresholds(50*time.Millisecond, 25*time.Millisecond)
	if _, err := e.prober.ProbeOnce(ctx); err != nil {
		t.Fatal(err)
	}
	// Remove manual addresses before a scheduled source change. A new endpoint
	// must have no measurement, even if it occupies an old remark/position.
	api("PUT", path, map[string]any{"manual_addresses": []string{"198.51.100.11"}, "source_url": "https://feed.example.org/list", "auto_refresh": true, "interval_hours": 1}, 200, nil)
	e.srv.NodeCatalog().SetHTTPClient(&http.Client{Transport: simRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("198.51.100.99"))}, nil
	})})
	ran, err := e.srv.NodeCatalog().RefreshIfDue(ctx)
	if !ran || err != nil {
		t.Fatalf("scheduled rotation %t %v", ran, err)
	}
	nodes := assertNodes(second, 5)
	if nodes[0].CheckedAt == nil || nodes[1].CheckedAt != nil || nodes[3].CheckedAt != nil || nodes[4].CheckedAt == nil {
		t.Fatalf("endpoint identity or direct reuse: %+v", nodes)
	}
	assertNodes(first, 1)
	saved, _ := e.store.GetPlan(ctx, p.ID)
	after, _ := e.store.GetPlanSyncState(ctx, p.ID)
	if !reflect.DeepEqual(after, stored) || !reflect.DeepEqual(p, saved) {
		t.Fatal("pool edit overwrote historical plan or frozen checkpoint")
	}
	// A published catalog selection and a different in-flight selection share
	// the same plan ID. Show both deltas but project only the published row.
	saved.NodeIDs = []int{1}
	if _, err = e.store.UpdatePlan(ctx, saved); err != nil {
		t.Fatal(err)
	}
	final := preview(map[string]any{"action": "toggle", "address": "198.51.100.99", "enabled": false})
	if final.AffectedPlans != 1 || len(final.Plans) != 1 || final.Pool.PlanRefCount != 1 {
		t.Fatalf("duplicate published plan: %+v", final)
	}
	both := final.Plans[0]
	if !both.PublishedAffected || both.BeforeNodes != 2 || both.AfterNodes != 1 || !reflect.DeepEqual(both.MemberGroups, []nodecatalog.MemberImpact{{Members: 1, BeforeNodes: 5, AfterNodes: 3}}) {
		t.Fatalf("published/member deltas: %+v", both)
	}
	apply(final, 200)
	projected, _ := e.store.GetPlan(ctx, p.ID)
	frozen, _ := e.store.GetPlanSyncState(ctx, p.ID)
	if len(projected.InboundBindings) != 1 || !reflect.DeepEqual(frozen, stored) {
		t.Fatal("wrote wrong projection")
	}
	pool, _ := e.store.GetCFPool(ctx)
	api("POST", path+"/preview", map[string]any{"action": "delete", "address": "198.51.100.11", "revision": pool.Revision}, 409, nil)

}
