package nodecatalog

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestRefreshPlansScopedInboundInterleavings(t *testing.T) {
	ctx := context.Background()

	makeInbounds := func(wsPath string) []xui.Inbound {
		return []xui.Inbound{
			{
				ID:             1,
				Remark:         "Node-A",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10001,
				Protocol:       "vless",
				StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-svc"}}`,
			},
			{
				ID:             2,
				Remark:         "Node-B",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10002,
				Protocol:       "vless",
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"` + wsPath + `","host":"ws.example.com"}}`,
			},
			{
				ID:             4,
				Remark:         "Node-C",
				Enable:         true,
				Listen:         "0.0.0.0",
				Port:           8443,
				Protocol:       "vless",
				StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"dest":"www.example.com:443","serverNames":["www.example.com"],"shortIds":["abcd"],"settings":{"publicKey":"PUBKEY","fingerprint":"chrome","spiderX":"/"}}}`,
			},
		}
	}

	seed := func(t *testing.T, inbs []xui.Inbound) (*store.Store, *Manager, model.Plan, model.Plan, model.Plan) {
		t.Helper()
		st, err := store.Open(filepath.Join(t.TempDir(), "scoped_interleaving.db"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		mgr := New(st, nil)

		if _, _, err := mgr.UpsertNode(ctx, 1, UpsertNodeRequest{Name: "Node-A", Mode: model.NodeModeCFDomain, Host: "a-old.example.com", Port: 443}, inbs); err != nil {
			t.Fatalf("seed A: %v", err)
		}
		if _, _, err := mgr.UpsertNode(ctx, 2, UpsertNodeRequest{Name: "Node-B", Mode: model.NodeModeCFDomain, Host: "b-old.example.com", Port: 443}, inbs); err != nil {
			t.Fatalf("seed B: %v", err)
		}
		if _, _, err := mgr.UpsertNode(ctx, 4, UpsertNodeRequest{Name: "Node-C", Mode: model.NodeModeDirect, Host: "203.0.113.10", Port: 8443}, inbs); err != nil {
			t.Fatalf("seed C: %v", err)
		}
		cat, _ := st.GetNodeCatalog(ctx)
		pool, _ := st.GetCFPool(ctx)
		exp := func(ids []int) []model.PlanInboundBinding {
			b, err := ExpandPlanNodes(ids, cat, pool, inbs, true)
			if err != nil {
				t.Fatalf("expand %v: %v", ids, err)
			}
			return b
		}
		pA, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-A", NodeIDs: []int{1}, InboundBindings: exp([]int{1})})
		if err != nil {
			t.Fatalf("create Plan-A: %v", err)
		}
		pB, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-B", NodeIDs: []int{2}, InboundBindings: exp([]int{2})})
		if err != nil {
			t.Fatalf("create Plan-B: %v", err)
		}
		pC, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-C", NodeIDs: []int{4}, InboundBindings: exp([]int{4})})
		if err != nil {
			t.Fatalf("create Plan-C: %v", err)
		}
		return st, mgr, pA, pB, pC
	}

	t.Run("delayed_inbound_A_arrives_after_B_even_with_higher_seq_does_not_regress_B", func(t *testing.T) {
		inbsOld := makeInbounds("/ws-old")
		inbsFresh := makeInbounds("/ws-fresh")
		st, mgr, pA, pB, pC := seed(t, inbsOld)
		cUpdatedBefore := pC.UpdatedAt

		// 1. A commits catalog mutation V -> V+1 and pauses BEFORE entering refreshPlansScoped.
		var prevA int64
		catA, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
			prevA = cat.Version
			e := cat.Entries[1]
			e.Host = "a-new.example.com"
			cat.Entries[1] = e
			return true, nil
		})
		if err != nil {
			t.Fatalf("mutate A: %v", err)
		}

		// 2. B commits catalog mutation V+1 -> V+2 and refreshes FIRST with fresh inbounds (/ws-fresh).
		if _, _, err := mgr.UpsertNode(ctx, 2, UpsertNodeRequest{Name: "Node-B", Mode: model.NodeModeCFDomain, Host: "b-new.example.com", Port: 443}, inbsFresh); err != nil {
			t.Fatalf("UpsertNode B: %v", err)
		}

		// 3. Now A finally enters refreshPlansScoped (getting a HIGHER seq than B!) with older inbsOld (/ws-old).
		if err := mgr.refreshPlansScoped(ctx, inbsOld, refreshScopeInbound, 1, prevA, catA.Version); err != nil {
			t.Fatalf("delayed refresh A: %v", err)
		}

		gotA, _ := st.GetPlan(ctx, pA.ID)
		gotB, _ := st.GetPlan(ctx, pB.ID)
		gotC, _ := st.GetPlan(ctx, pC.ID)
		if len(gotA.InboundBindings) != 1 || gotA.InboundBindings[0].PublicHost != "a-new.example.com" {
			t.Fatalf("Plan-A persisted bindings wrong: %+v", gotA.InboundBindings)
		}
		if len(gotB.InboundBindings) != 1 || gotB.InboundBindings[0].PublicHost != "b-new.example.com" || gotB.InboundBindings[0].WSPath != "/ws-fresh" {
			t.Fatalf("Plan-B regressed by delayed A with older inbounds: %+v", gotB.InboundBindings)
		}
		if !gotC.UpdatedAt.Equal(cUpdatedBefore) {
			t.Fatalf("unrelated Plan-C updated_at changed: before=%v after=%v", cUpdatedBefore, gotC.UpdatedAt)
		}
		if ps, err := mgr.ProjectionStatus(ctx); err != nil || ps.Pending {
			t.Fatalf("expected synced projection, got %+v err=%v", ps, err)
		}
	})

	t.Run("inbound_A_refreshes_after_concurrent_B_committed_and_crashed_updates_both", func(t *testing.T) {
		inbs := makeInbounds("/ws-path")
		st, mgr, pA, pB, pC := seed(t, inbs)
		cUpdatedBefore := pC.UpdatedAt

		// 1. A commits V -> V+1.
		var prevA int64
		catA, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
			prevA = cat.Version
			e := cat.Entries[1]
			e.Host = "a-new.example.com"
			cat.Entries[1] = e
			return true, nil
		})
		if err != nil {
			t.Fatalf("mutate A: %v", err)
		}

		// 2. B commits V+1 -> V+2 before A's TX runs, then B crashes before refreshing.
		if _, _, _, err := st.MutateNodeCatalog(ctx, time.Now().UTC(), true, func(cat *model.NodeCatalog, _ model.CFPool, _ []model.Plan) (bool, error) {
			e := cat.Entries[2]
			e.Host = "b-new.example.com"
			cat.Entries[2] = e
			return true, nil
		}); err != nil {
			t.Fatalf("mutate B: %v", err)
		}

		// 3. A's inbound-scoped refresh runs, sees cat.Version (V+2) > newVer (V+1), escalates to fullCheck.
		if err := mgr.refreshPlansScoped(ctx, inbs, refreshScopeInbound, 1, prevA, catA.Version); err != nil {
			t.Fatalf("refresh A: %v", err)
		}

		gotA, _ := st.GetPlan(ctx, pA.ID)
		gotB, _ := st.GetPlan(ctx, pB.ID)
		gotC, _ := st.GetPlan(ctx, pC.ID)
		if len(gotA.InboundBindings) != 1 || gotA.InboundBindings[0].PublicHost != "a-new.example.com" {
			t.Fatalf("Plan-A persisted bindings wrong: %+v", gotA.InboundBindings)
		}
		if len(gotB.InboundBindings) != 1 || gotB.InboundBindings[0].PublicHost != "b-new.example.com" {
			t.Fatalf("Plan-B persisted bindings still stale after A marked V+2 applied: %+v", gotB.InboundBindings)
		}
		if !gotC.UpdatedAt.Equal(cUpdatedBefore) {
			t.Fatalf("unrelated Plan-C updated_at changed: before=%v after=%v", cUpdatedBefore, gotC.UpdatedAt)
		}
		if ps, err := mgr.ProjectionStatus(ctx); err != nil || ps.Pending {
			t.Fatalf("expected synced projection, got %+v err=%v", ps, err)
		}
	})
}
