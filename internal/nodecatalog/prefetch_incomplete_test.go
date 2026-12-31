package nodecatalog_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestPreFetchedIncompleteInboundsSnapshotMarksPendingInsteadOfFalseComplete(t *testing.T) {
	ctx := context.Background()

	baseInbounds := func() []xui.Inbound {
		return []xui.Inbound{
			{
				ID:             1,
				Remark:         "CF-gRPC",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10001,
				Protocol:       "vless",
				StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-svc"}}`,
			},
			{
				ID:             2,
				Remark:         "CF-WS",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10002,
				Protocol:       "vless",
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws","host":"ws.example.com"}}`,
			},
		}
	}
	newInbound5 := xui.Inbound{
		ID:             5,
		Remark:         "New-REALITY-5",
		Enable:         true,
		Listen:         "0.0.0.0",
		Port:           8443,
		Protocol:       "vless",
		StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"dest":"www.example.com:443","serverNames":["www.example.com"],"shortIds":["abcd"],"settings":{"publicKey":"PUBKEY","fingerprint":"chrome","spiderX":"/"}}}`,
	}

	t.Run("incomplete_prefetch_without_live_xui_marks_pending_and_preserves_existing_bindings", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "incomplete_prefetch_offline.db"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()
		mgr := nodecatalog.New(st, nil)

		oldInbounds := baseInbounds()
		allInbounds := append(baseInbounds(), newInbound5)

		if _, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			ManualAddresses: &[]string{"198.51.100.11", "198.51.100.12"},
			IntervalHours:   6,
		}, allInbounds, true); err != nil {
			t.Fatalf("seed pool: %v", err)
		}
		if _, _, err := mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{
			Name: "CF-gRPC", Mode: model.NodeModeCFPool, Host: "grpc.example.com", Port: 443,
		}, allInbounds); err != nil {
			t.Fatalf("upsert 1: %v", err)
		}
		if _, _, err := mgr.UpsertNode(ctx, 5, nodecatalog.UpsertNodeRequest{
			Name: "New-REALITY-5", Mode: model.NodeModeDirect, Host: "203.0.113.55", Port: 8443,
		}, allInbounds); err != nil {
			t.Fatalf("upsert 5: %v", err)
		}

		cat, _ := st.GetNodeCatalog(ctx)
		pool, _ := st.GetCFPool(ctx)
		initialBindings, err := nodecatalog.ExpandPlanNodes([]int{1, 5}, cat, pool, allInbounds, true)
		if err != nil || len(initialBindings) != 3 {
			t.Fatalf("initial expand failed: len=%d err=%v", len(initialBindings), err)
		}
		plan, err := st.CreatePlan(ctx, model.Plan{
			Name:            "Plan-With-New-Inbound",
			NodeIDs:         []int{1, 5},
			InboundBindings: initialBindings,
		})
		if err != nil {
			t.Fatalf("create plan: %v", err)
		}

		// Update CF pool while passing stale pre-fetched oldInbounds (missing inbound #5) and no live XUI configured.
		pv, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			ManualAddresses: &[]string{"198.51.100.11", "198.51.100.12", "198.51.100.13"},
			IntervalHours:   6,
		}, oldInbounds, true)
		if err != nil {
			t.Fatalf("UpdateCFPool should persist pool config: %v", err)
		}
		if !pv.ProjectionPending || pv.ProjectionError == "" {
			t.Fatalf("expected projection_pending=true when pre-fetched snapshot misses inbound #5, got %+v", pv)
		}
		ps, err := mgr.ProjectionStatus(ctx)
		if err != nil || !ps.Pending || ps.LastError == "" {
			t.Fatalf("expected ProjectionStatus pending with error, got %+v err=%v", ps, err)
		}

		// Plan's stored inbound_bindings must NOT have been truncated (inbound #5 must still be intact!).
		stored, err := st.GetPlan(ctx, plan.ID)
		if err != nil {
			t.Fatalf("GetPlan: %v", err)
		}
		has5 := false
		for _, b := range stored.InboundBindings {
			if b.InboundID == 5 {
				has5 = true
			}
		}
		if !has5 || len(stored.InboundBindings) != 3 {
			t.Fatalf("stale incomplete pre-fetch overwrote/truncated plan bindings: %+v", stored.InboundBindings)
		}

		// Once live 3x-ui (returning [1, 2, 5]) becomes available, scheduled tick recovers accurately!
		xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": allInbounds})
		}))
		defer xuiTS.Close()
		settings := store.DefaultSiteSettings()
		settings.XUI = model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
		if err := st.SaveSiteSettings(ctx, settings); err != nil {
			t.Fatalf("SaveSiteSettings: %v", err)
		}

		mgr.RunScheduledTick(ctx)
		psAfter, err := mgr.ProjectionStatus(ctx)
		if err != nil || psAfter.Pending || psAfter.LastError != "" {
			t.Fatalf("expected projection recovered after tick, got %+v err=%v", psAfter, err)
		}
		recovered, _ := st.GetPlan(ctx, plan.ID)
		if len(recovered.InboundBindings) != 4 {
			t.Fatalf("expected 4 recovered bindings (3 CF + 1 REALITY #5), got %d: %+v", len(recovered.InboundBindings), recovered.InboundBindings)
		}
		if recovered.InboundBindings[3].InboundID != 5 || recovered.InboundBindings[3].PublicPort != 8443 {
			t.Fatalf("inbound #5 binding mismatch after recovery: %+v", recovered.InboundBindings[3])
		}
	})

	t.Run("incomplete_prefetch_auto_refetches_live_xui_and_converges", func(t *testing.T) {
		var mu sync.Mutex
		currentInbounds := append(baseInbounds(), newInbound5)
		var xuiHits atomic.Int32

		xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			xuiHits.Add(1)
			mu.Lock()
			cp := append([]xui.Inbound(nil), currentInbounds...)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": cp})
		}))
		defer xuiTS.Close()

		st, err := store.Open(filepath.Join(t.TempDir(), "incomplete_prefetch_live.db"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()
		settings := store.DefaultSiteSettings()
		settings.XUI = model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
		if err := st.SaveSiteSettings(ctx, settings); err != nil {
			t.Fatalf("SaveSiteSettings: %v", err)
		}
		mgr := nodecatalog.New(st, nil)

		oldInbounds := baseInbounds()
		allInbounds := append(baseInbounds(), newInbound5)

		_, _ = mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			ManualAddresses: &[]string{"198.51.100.11"},
			IntervalHours:   6,
		}, allInbounds, true)
		_, _, _ = mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{
			Name: "CF-gRPC", Mode: model.NodeModeCFPool, Host: "grpc.example.com", Port: 443,
		}, allInbounds)
		_, _, _ = mgr.UpsertNode(ctx, 5, nodecatalog.UpsertNodeRequest{
			Name: "New-REALITY-5", Mode: model.NodeModeDirect, Host: "203.0.113.55", Port: 8443,
		}, allInbounds)

		cat, _ := st.GetNodeCatalog(ctx)
		pool, _ := st.GetCFPool(ctx)
		b, _ := nodecatalog.ExpandPlanNodes([]int{1, 5}, cat, pool, allInbounds, true)
		plan, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-Live-Refetch", NodeIDs: []int{1, 5}, InboundBindings: b})
		if err != nil {
			t.Fatalf("create plan: %v", err)
		}

		// Pass stale oldInbounds (missing #5) -> manager detects missing #5 and auto re-fetches live [1, 2, 5]!
		pv, err := mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			ManualAddresses: &[]string{"198.51.100.11", "198.51.100.22"},
			IntervalHours:   6,
		}, oldInbounds, true)
		if err != nil {
			t.Fatalf("UpdateCFPool: %v", err)
		}
		if pv.ProjectionPending {
			t.Fatalf("expected live re-fetch to clear projection_pending, got %+v", pv)
		}
		if xuiHits.Load() == 0 {
			t.Fatalf("expected live 3x-ui re-fetch when pre-fetched snapshot missed inbound #5")
		}
		got, _ := st.GetPlan(ctx, plan.ID)
		if len(got.InboundBindings) != 3 || got.InboundBindings[2].InboundID != 5 {
			t.Fatalf("expected 3 bindings including #5 after live re-fetch, got %+v", got.InboundBindings)
		}
	})

	t.Run("refresh_cf_pool_with_nil_inbounds_fetches_post_http_new_inbounds", func(t *testing.T) {
		var mu sync.Mutex
		liveInbounds := baseInbounds()

		xuiTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			cp := append([]xui.Inbound(nil), liveInbounds...)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": cp})
		}))
		defer xuiTS.Close()

		st, err := store.Open(filepath.Join(t.TempDir(), "refresh_pool_post_http.db"))
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer st.Close()
		settings := store.DefaultSiteSettings()
		settings.XUI = model.XUIConfig{BaseURL: xuiTS.URL, AuthMode: model.XUIAuthBearer, APIToken: "tok", APIVersion: model.XUIAPIVersionV3}
		_ = st.SaveSiteSettings(ctx, settings)

		started := make(chan struct{}, 1)
		release := make(chan struct{})

		mgr := nodecatalog.New(st, nil)
		mgr.SetMinRefreshInterval(0)
		mgr.SetHTTPClient(&http.Client{
			Timeout: 5 * time.Second,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				started <- struct{}{}
				<-release
				return makeHTTPResp(http.StatusOK, "198.51.100.88\n198.51.100.89\n", nil), nil
			}),
		})

		_, _ = mgr.UpdateCFPool(ctx, nodecatalog.UpdateCFPoolRequest{
			ManualAddresses: &[]string{"198.51.100.11"},
			SourceURL:       "https://trusted.example.com/cf.txt",
			IntervalHours:   6,
		}, liveInbounds, true)
		_, _, _ = mgr.UpsertNode(ctx, 1, nodecatalog.UpsertNodeRequest{
			Name: "CF-gRPC", Mode: model.NodeModeCFPool, Host: "grpc.example.com", Port: 443,
		}, liveInbounds)

		errCh := make(chan error, 1)
		go func() {
			_, rErr := mgr.RefreshCFPool(ctx, true, nil)
			errCh <- rErr
		}()
		<-started

		// While remote HTTPS pull is in flight, add inbound #5 to 3x-ui, catalog, and a plan!
		mu.Lock()
		liveInbounds = append(liveInbounds, newInbound5)
		curAll := append([]xui.Inbound(nil), liveInbounds...)
		mu.Unlock()
		if _, _, err := mgr.UpsertNode(ctx, 5, nodecatalog.UpsertNodeRequest{
			Name: "New-REALITY-5", Mode: model.NodeModeDirect, Host: "203.0.113.55", Port: 8443,
		}, curAll); err != nil {
			t.Fatalf("upsert 5 during refresh: %v", err)
		}
		cat, _ := st.GetNodeCatalog(ctx)
		pool, _ := st.GetCFPool(ctx)
		b, _ := nodecatalog.ExpandPlanNodes([]int{1, 5}, cat, pool, curAll, true)
		plan, err := st.CreatePlan(ctx, model.Plan{Name: "Plan-During-Pool-Pull", NodeIDs: []int{1, 5}, InboundBindings: b})
		if err != nil {
			t.Fatalf("create plan: %v", err)
		}

		close(release)
		if err := <-errCh; err != nil {
			t.Fatalf("RefreshCFPool: %v", err)
		}
		ps, _ := mgr.ProjectionStatus(ctx)
		if ps.Pending {
			t.Fatalf("expected synced projection after post-HTTP fetch, got %+v", ps)
		}
		got, _ := st.GetPlan(ctx, plan.ID)
		if len(got.InboundBindings) != 4 {
			t.Fatalf("expected 4 bindings (1 manual + 2 remote on #1 + 1 REALITY #5), got %d: %+v", len(got.InboundBindings), got.InboundBindings)
		}
		if got.InboundBindings[3].InboundID != 5 {
			t.Fatalf("inbound #5 lost during pool refresh: %+v", got.InboundBindings)
		}
	})
}
