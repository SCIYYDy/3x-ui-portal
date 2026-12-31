package syncer_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestDiffPlanInboundsAndPlansEqualForSync(t *testing.T) {
	oldBindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "CF-1a", PublicHost: "198.51.100.1", PublicPort: 443},
		{InboundID: 1, Remark: "CF-1b", PublicHost: "198.51.100.2", PublicPort: 443},
		{InboundID: 2, Remark: "CF-2a", PublicHost: "198.51.100.10", PublicPort: 443, Flow: ""},
		{InboundID: 2, Remark: "CF-2b", PublicHost: "198.51.100.11", PublicPort: 443, Flow: "xtls-rprx-vision"},
	}

	// Pure IP/remark/duplicate-row change on same unique inbound IDs & same effective Flow
	pureIPSwap := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "CF-1-new", PublicHost: "198.51.100.99", PublicPort: 443},
		{InboundID: 2, Remark: "CF-2-only", PublicHost: "198.51.100.20", PublicPort: 443, Flow: "xtls-rprx-vision"},
	}
	diffSwap := syncer.DiffPlanInbounds(oldBindings, pureIPSwap)
	if len(diffSwap.AddedInboundIDs) != 0 || len(diffSwap.RemovedInboundIDs) != 0 || len(diffSwap.FlowChangedInboundIDs) != 0 {
		t.Fatalf("pure IP swap must not report inbound or flow diffs: %+v", diffSwap)
	}
	if !reflect.DeepEqual(diffSwap.RetainedInboundIDs, []int{1, 2}) {
		t.Fatalf("expected retained [1,2], got %v", diffSwap.RetainedInboundIDs)
	}
	if diffSwap.HasClientRelevantChange() {
		t.Fatalf("pure IP swap must have HasClientRelevantChange=false")
	}

	pA := model.Plan{TrafficLimitGB: 100, TrafficRate: 1.5, DeviceLimit: 3, ResetCycle: model.ResetCycleMonthly, InboundBindings: oldBindings}
	pB := model.Plan{TrafficLimitGB: 100, TrafficRate: 1.5, DeviceLimit: 3, ResetCycle: "", InboundBindings: pureIPSwap}
	if !syncer.PlansEqualForSync(pA, pB) {
		t.Fatalf("expected PlansEqualForSync=true for pure IP swap + default monthly normalization")
	}

	// Add inbound 3 with 3 CF rows + remove all rows of inbound 2 + change flow on inbound 1
	changed := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "CF-1", PublicHost: "198.51.100.1", Flow: "xtls-rprx-vision"},
		{InboundID: 3, Remark: "CF-3a", PublicHost: "198.51.100.31"},
		{InboundID: 3, Remark: "CF-3b", PublicHost: "198.51.100.32"},
		{InboundID: 3, Remark: "CF-3c", PublicHost: "198.51.100.33"},
	}
	diffChanged := syncer.DiffPlanInbounds(oldBindings, changed)
	if !reflect.DeepEqual(diffChanged.AddedInboundIDs, []int{3}) {
		t.Fatalf("expected deduplicated added [3], got %v", diffChanged.AddedInboundIDs)
	}
	if !reflect.DeepEqual(diffChanged.RemovedInboundIDs, []int{2}) {
		t.Fatalf("expected deduplicated removed [2], got %v", diffChanged.RemovedInboundIDs)
	}
	if !reflect.DeepEqual(diffChanged.FlowChangedInboundIDs, []int{1}) {
		t.Fatalf("expected flow changed [1], got %v", diffChanged.FlowChangedInboundIDs)
	}
	pC := pA
	pC.InboundBindings = changed
	if syncer.PlansEqualForSync(pA, pC) {
		t.Fatalf("expected PlansEqualForSync=false when inbounds/flow changed")
	}
}

type planSyncMockXUI struct {
	mu           sync.Mutex
	inbounds     []int
	clients      map[string]*fakeClientState
	failAddOn    map[string]bool
	failDeleteOn map[string]bool
	bumpOnList   map[string]int64 // optional live traffic bump on 2nd ListInbounds
	listCalls    int
	addCalls     []string
	updateCalls  []string
	deleteCalls  []string
}

func newPlanSyncMockXUI(inbounds []int) *planSyncMockXUI {
	return &planSyncMockXUI{
		inbounds:     inbounds,
		clients:      make(map[string]*fakeClientState),
		failAddOn:    make(map[string]bool),
		failDeleteOn: make(map[string]bool),
		bumpOnList:   make(map[string]int64),
	}
}

func (m *planSyncMockXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/panel/api/inbounds/list":
		m.mu.Lock()
		m.listCalls++
		if m.listCalls == 2 {
			for email, bump := range m.bumpOnList {
				if c, ok := m.clients[email]; ok {
					c.Down += bump
				}
			}
		}
		out := make([]xui.Inbound, 0, len(m.inbounds))
		for _, id := range m.inbounds {
			var stats []xui.ClientTraffic
			for _, c := range m.clients {
				if c.InboundID == id {
					stats = append(stats, xui.ClientTraffic{
						InboundID: id,
						Email:     c.Email,
						Enable:    c.Enable,
						Up:        c.Up,
						Down:      c.Down,
					})
				}
			}
			out = append(out, xui.Inbound{
				ID:          id,
				Remark:      "In",
				Enable:      true,
				Port:        10000 + id,
				Protocol:    "vless",
				ClientStats: stats,
			})
		}
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": out})

	case r.URL.Path == "/panel/api/clients/add":
		var body struct {
			Client struct {
				Email      string `json:"email"`
				UUID       string `json:"id"`
				Enable     bool   `json:"enable"`
				LimitIP    int    `json:"limitIp"`
				ExpiryTime int64  `json:"expiryTime"`
			} `json:"client"`
			InboundIds []int `json:"inboundIds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		inID := 0
		if len(body.InboundIds) > 0 {
			inID = body.InboundIds[0]
		}
		m.mu.Lock()
		if m.failAddOn[body.Client.Email] {
			m.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"msg":"injected add failure"}`))
			return
		}
		m.clients[body.Client.Email] = &fakeClientState{
			InboundID:  inID,
			Email:      body.Client.Email,
			UUID:       body.Client.UUID,
			Enable:     body.Client.Enable,
			LimitIP:    body.Client.LimitIP,
			ExpiryTime: body.Client.ExpiryTime,
		}
		m.addCalls = append(m.addCalls, body.Client.Email)
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(r.URL.Path, "/panel/api/clients/update/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/update/")
		var cl struct {
			Enable     bool  `json:"enable"`
			LimitIP    int   `json:"limitIp"`
			ExpiryTime int64 `json:"expiryTime"`
		}
		_ = json.NewDecoder(r.Body).Decode(&cl)
		m.mu.Lock()
		c, ok := m.clients[email]
		if ok {
			c.Enable = cl.Enable
			c.LimitIP = cl.LimitIP
			c.ExpiryTime = cl.ExpiryTime
			m.updateCalls = append(m.updateCalls, email)
		}
		m.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":false,"msg":"not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(r.URL.Path, "/panel/api/clients/del/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/del/")
		m.mu.Lock()
		shouldFail := m.failDeleteOn[email]
		if shouldFail {
			m.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"msg":"injected delete failure"}`))
			return
		}
		_, ok := m.clients[email]
		delete(m.clients, email)
		m.deleteCalls = append(m.deleteCalls, email)
		m.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":false,"msg":"not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	default:
		http.NotFound(w, r)
	}
}

func TestReconcileUserForPlanEdit_LiveTrafficPreExistingInboundAndMultiDeleteRetry(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "reconcile.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mock := newPlanSyncMockXUI([]int{1, 2, 3, 4})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "tok",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	const MB int64 = 1024 * 1024
	oldPlan, err := st.CreatePlan(ctx, model.Plan{
		Name:           "OldPlan",
		TrafficLimitGB: 100,
		TrafficRate:    1.0,
		DeviceLimit:    3,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1},
			{InboundID: 2},
			{InboundID: 3},
		},
	})
	if err != nil {
		t.Fatalf("create old plan: %v", err)
	}
	newPlan := oldPlan
	newPlan.TrafficRate = 2.0
	newPlan.InboundBindings = []model.PlanInboundBinding{
		{InboundID: 1},
		{InboundID: 4},
	}

	u, err := st.CreateUser(ctx, model.User{
		Username:            "alice",
		PasswordHash:        "h",
		Role:                model.RoleMember,
		Status:              model.UserStatusActive,
		PlanID:              &oldPlan.ID,
		SubToken:            "sub-alice",
		ClientUUID:          "uuid-alice",
		XUIEmail:            "alice",
		TrafficLimitBytes:   oldPlan.TrafficLimitBytes(),
		TrafficDownBytes:    8 * MB,
		TrafficUsedBytes:    8 * MB,
		RawTrafficDownBytes: 8 * MB,
		DeviceLimit:         3,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	// Pre-seed 3x-ui:
	// in1=10MB, in2=5MB, in3=3MB -> total old raw = 18MB (unsynced delta = +10MB at 1.0x -> settled = 18MB)
	// in4 ALREADY exists with stale 50MB counter!
	// Also inject failure when deleting alice-in3 on attempt 1!
	mock.mu.Lock()
	mock.clients["alice-in1"] = &fakeClientState{InboundID: 1, Email: "alice-in1", UUID: u.ClientUUID, Enable: true, LimitIP: 3, Down: 10 * MB}
	mock.clients["alice-in2"] = &fakeClientState{InboundID: 2, Email: "alice-in2", UUID: u.ClientUUID, Enable: true, LimitIP: 3, Down: 5 * MB}
	mock.clients["alice-in3"] = &fakeClientState{InboundID: 3, Email: "alice-in3", UUID: u.ClientUUID, Enable: true, LimitIP: 3, Down: 3 * MB}
	mock.clients["alice-in4"] = &fakeClientState{InboundID: 4, Email: "alice-in4", UUID: u.ClientUUID, Enable: true, LimitIP: 3, Down: 50 * MB}
	mock.failDeleteOn["alice-in3"] = true
	mock.mu.Unlock()

	sy := syncer.New(st, time.Minute, nil)

	// Attempt 1: in4 updated, in2 deleted (checkpointed raw = 13MB), in3 delete FAILS!
	snap1, err := sy.LoadPlanSyncSnapshot(ctx)
	if err != nil {
		t.Fatalf("load snap1: %v", err)
	}
	sUp, sDown, sUsed, _, _, ok := syncer.EstimateSettledTraffic(u, oldPlan, snap1)
	if !ok || sUsed != 18*MB {
		t.Fatalf("expected settled 18MB, got used=%d ok=%v", sUsed, ok)
	}
	uAttempt1 := u
	uAttempt1.TrafficUpBytes = sUp
	uAttempt1.TrafficDownBytes = sDown
	uAttempt1.TrafficUsedBytes = sUsed
	_, err = sy.ReconcileUserForPlanEdit(ctx, snap1, u, uAttempt1, oldPlan, newPlan, func(rawUp, rawDown int64) error {
		return st.UpdateUserTrafficWithRaw(ctx, u.ID, uAttempt1.TrafficUpBytes, uAttempt1.TrafficDownBytes, rawUp, rawDown)
	})
	if err == nil {
		t.Fatalf("expected attempt 1 to fail on injected delete failure for alice-in3")
	}

	// Verify mid-deletion checkpoint: billed=18MB, raw=13MB (in1 10MB + in3 3MB; in2 5MB subtracted!)
	uMid, _ := st.GetUserByID(ctx, u.ID)
	if uMid.TrafficUsedBytes != 18*MB || uMid.RawTrafficDownBytes != 13*MB {
		t.Fatalf("mid-deletion checkpoint mismatch: used=%d rawDown=%d (want 18MB / 13MB)", uMid.TrafficUsedBytes, uMid.RawTrafficDownBytes)
	}

	// Before retry, +1MB traffic flows on in1 (11MB) and +1MB on in3 (4MB).
	// Also during retry's mutation window, bump in1 by +2MB on the 2nd ListInbounds call!
	mock.mu.Lock()
	mock.failDeleteOn["alice-in3"] = false
	mock.clients["alice-in1"].Down += 1 * MB
	mock.clients["alice-in3"].Down += 1 * MB
	mock.listCalls = 0
	mock.bumpOnList["alice-in1"] = 2 * MB
	mock.mu.Unlock()

	snap2, err := sy.LoadPlanSyncSnapshot(ctx)
	if err != nil {
		t.Fatalf("load snap2: %v", err)
	}
	sUp2, sDown2, sUsed2, _, _, _ := syncer.EstimateSettledTraffic(uMid, oldPlan, snap2)
	// Exact delta on remaining old inbounds = (11+4) - 13 = +2MB at 1.0x -> settled = 20MB!
	if sUsed2 != 20*MB {
		t.Fatalf("expected retry settled 20MB (zero double billing!), got %d", sUsed2)
	}
	uAttempt2 := uMid
	uAttempt2.TrafficUpBytes = sUp2
	uAttempt2.TrafficDownBytes = sDown2
	uAttempt2.TrafficUsedBytes = sUsed2
	recRes, err := sy.ReconcileUserForPlanEdit(ctx, snap2, uMid, uAttempt2, oldPlan, newPlan, func(rawUp, rawDown int64) error {
		return st.UpdateUserTrafficWithRaw(ctx, u.ID, uAttempt2.TrafficUpBytes, uAttempt2.TrafficDownBytes, rawUp, rawDown)
	})
	if err != nil {
		t.Fatalf("retry reconcile failed: %v", err)
	}
	// Baseline MUST be: in1 min(11MB pre, 13MB fresh)=11MB + in4 fresh 50MB = 61MB!
	// (So the +2MB live traffic during mutation is NOT lost, and in4's stale 50MB causes ZERO jump!)
	if recRes.RawTrafficDown != 61*MB {
		t.Fatalf("expected raw baseline 61MB (11MB retained + 50MB pre-existing in4), got %d", recRes.RawTrafficDown)
	}
	if _, err := st.UpdateUserAdminFieldsWithTrafficAndRawBaseline(ctx, uAttempt2, recRes.RawTrafficUp, recRes.RawTrafficDown); err != nil {
		t.Fatalf("save user: %v", err)
	}
	if _, err := st.UpdatePlan(ctx, newPlan); err != nil {
		t.Fatalf("update plan: %v", err)
	}

	// Next SyncOnce: in1 is at 13MB (+2MB accrued during mutation), in4 is at 50MB (+0MB) -> delta = +2MB @ 2.0x = +4MB -> total = 24MB!
	if _, err := sy.SyncOnce(ctx, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("SyncOnce after retry: %v", err)
	}
	uFinal, _ := st.GetUserByID(ctx, u.ID)
	if uFinal.TrafficUsedBytes != 24*MB || uFinal.RawTrafficDownBytes != 63*MB {
		t.Fatalf("final billing mismatch: used=%d rawDown=%d (want 24MB / 63MB)", uFinal.TrafficUsedBytes, uFinal.RawTrafficDownBytes)
	}
}

func TestSyncOnceRespectsPendingPlanSyncState(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "pending_sync.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mock := newPlanSyncMockXUI([]int{1, 2, 3})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "tok",
		APIVersion: model.XUIAPIVersionV3,
	}
	_ = st.SaveSiteSettings(ctx, settings)

	const MB int64 = 1024 * 1024
	basePlan, err := st.CreatePlan(ctx, model.Plan{
		Name:           "SplitPlan",
		TrafficLimitGB: 100,
		TrafficRate:    1.0,
		DeviceLimit:    3,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1},
			{InboundID: 2},
		},
	})
	if err != nil {
		t.Fatalf("create basePlan: %v", err)
	}
	targetPlan := basePlan
	targetPlan.TrafficRate = 2.0
	targetPlan.InboundBindings = []model.PlanInboundBinding{
		{InboundID: 1},
		{InboundID: 3},
	}

	alice, _ := st.CreateUser(ctx, model.User{
		Username: "alice", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: &basePlan.ID, SubToken: "tok-a", ClientUUID: "uuid-a", XUIEmail: "alice",
		TrafficLimitBytes: basePlan.TrafficLimitBytes(), DeviceLimit: 3,
	})
	bob, _ := st.CreateUser(ctx, model.User{
		Username: "bob", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: &basePlan.ID, SubToken: "tok-b", ClientUUID: "uuid-b", XUIEmail: "bob",
		TrafficLimitBytes: basePlan.TrafficLimitBytes(), DeviceLimit: 3,
	})

	// Simulate partial failure checkpoint: alice already on targetPlan [1,3]@2x, bob still on basePlan [1,2]@1x
	if err := st.SavePlanSyncState(ctx, store.PlanSyncState{
		PlanID:        basePlan.ID,
		BasePlan:      basePlan,
		TargetPlan:    targetPlan,
		SyncedUserIDs: []int64{alice.ID},
		LastError:     "bob failed",
		UpdatedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("save plan sync state: %v", err)
	}

	mock.mu.Lock()
	mock.clients["alice-in1"] = &fakeClientState{InboundID: 1, Email: "alice-in1", UUID: alice.ClientUUID, Enable: true, Down: 5 * MB}
	mock.clients["alice-in3"] = &fakeClientState{InboundID: 3, Email: "alice-in3", UUID: alice.ClientUUID, Enable: true, Down: 5 * MB}
	mock.clients["bob-in1"] = &fakeClientState{InboundID: 1, Email: "bob-in1", UUID: bob.ClientUUID, Enable: true, Down: 5 * MB}
	mock.clients["bob-in2"] = &fakeClientState{InboundID: 2, Email: "bob-in2", UUID: bob.ClientUUID, Enable: true, Down: 5 * MB}
	mock.mu.Unlock()

	sy := syncer.New(st, time.Minute, nil)
	if _, err := sy.SyncOnce(ctx, time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}

	aliceAfter, _ := st.GetUserByID(ctx, alice.ID)
	bobAfter, _ := st.GetUserByID(ctx, bob.ID)
	// Alice: (5+5)MB * 2.0x = 20MB; Bob: (5+5)MB * 1.0x = 10MB
	if aliceAfter.TrafficUsedBytes != 20*MB || aliceAfter.RawTrafficDownBytes != 10*MB {
		t.Fatalf("alice split-plan sync mismatch: used=%d raw=%d (want 20MB/10MB)", aliceAfter.TrafficUsedBytes, aliceAfter.RawTrafficDownBytes)
	}
	if bobAfter.TrafficUsedBytes != 10*MB || bobAfter.RawTrafficDownBytes != 10*MB {
		t.Fatalf("bob split-plan sync mismatch: used=%d raw=%d (want 10MB/10MB)", bobAfter.TrafficUsedBytes, bobAfter.RawTrafficDownBytes)
	}
}

func TestReconcileUserForPlanEditWithOptions_MidAddCleanupAndResidualDelete(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "reconcile_opts.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mock := newPlanSyncMockXUI([]int{1, 2, 3, 4, 5})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "tok",
		APIVersion: model.XUIAPIVersionV3,
	}
	_ = st.SaveSiteSettings(ctx, settings)

	const MB int64 = 1024 * 1024
	oldPlan := model.Plan{
		ID:              1,
		TrafficLimitGB:  100,
		TrafficRate:     1.0,
		DeviceLimit:     3,
		ResetCycle:      model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{{InboundID: 1}, {InboundID: 2}},
	}
	newPlan := oldPlan
	newPlan.InboundBindings = []model.PlanInboundBinding{{InboundID: 1}, {InboundID: 4}, {InboundID: 5}}

	u := model.User{
		ID:                  1,
		Username:            "opt_u",
		Status:              model.UserStatusActive,
		ClientUUID:          "uuid-opt",
		SubToken:            "tok-opt",
		XUIEmail:            "opt_u",
		DeviceLimit:         3,
		RawTrafficDownBytes: 10 * MB,
	}

	mock.mu.Lock()
	mock.clients["opt_u-in1"] = &fakeClientState{InboundID: 1, Email: "opt_u-in1", UUID: u.ClientUUID, Enable: true, LimitIP: 1, Down: 6 * MB}
	mock.clients["opt_u-in2"] = &fakeClientState{InboundID: 2, Email: "opt_u-in2", UUID: u.ClientUUID, Enable: true, LimitIP: 3, Down: 4 * MB}
	mock.failAddOn["opt_u-in5"] = true
	mock.mu.Unlock()

	sy := syncer.New(st, time.Minute, nil)
	snap1, err := sy.LoadPlanSyncSnapshot(ctx)
	if err != nil {
		t.Fatalf("load snap1: %v", err)
	}

	var preAdded []int
	var cleanedIDs []int
	_, err = sy.ReconcileUserForPlanEditWithOptions(ctx, snap1, u, u, oldPlan, newPlan, syncer.ReconcilePlanUserOptions{
		OnBeforeAddPhase: func(added []model.PlanInboundBinding) error {
			for _, b := range added {
				preAdded = append(preAdded, b.InboundID)
			}
			return nil
		},
		OnAddPhaseRollbackResult: func(cleaned []int, _ []int, _ bool) error {
			cleanedIDs = append(cleanedIDs, cleaned...)
			return nil
		},
	})
	if err == nil {
		t.Fatalf("expected add failure on opt_u-in5")
	}
	if !reflect.DeepEqual(preAdded, []int{4, 5}) || !reflect.DeepEqual(cleanedIDs, []int{4}) {
		t.Fatalf("expected preAdded=[4,5] and cleanedIDs=[4], got pre=%v cleaned=%v", preAdded, cleanedIDs)
	}
	mock.mu.Lock()
	if _, leaked := mock.clients["opt_u-in4"]; leaked {
		mock.mu.Unlock()
		t.Fatalf("opt_u-in4 should have been immediately deleted during add-phase rollback")
	}
	// Seed residual opt_u-in4 with 50MB counter and verify rollback ExtraDeleteBindings + ForceUpdateRetained
	// deletes opt_u-in4, restores opt_u-in1 LimitIP=3, and preserves oldPlan's 10MB raw baseline!
	mock.clients["opt_u-in4"] = &fakeClientState{InboundID: 4, Email: "opt_u-in4", UUID: u.ClientUUID, Enable: true, LimitIP: 1, Down: 50 * MB}
	mock.mu.Unlock()

	snap2, err := sy.LoadPlanSyncSnapshot(ctx)
	if err != nil {
		t.Fatalf("load snap2: %v", err)
	}
	var deletedResiduals []int
	recRes, err := sy.ReconcileUserForPlanEditWithOptions(ctx, snap2, u, u, oldPlan, oldPlan, syncer.ReconcilePlanUserOptions{
		ExtraDeleteBindings: []model.PlanInboundBinding{{InboundID: 4}},
		ForceUpdateRetained: true,
		OnResidualInboundDeleted: func(id int) error {
			deletedResiduals = append(deletedResiduals, id)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("rollback reconcile failed: %v", err)
	}
	if !reflect.DeepEqual(deletedResiduals, []int{4}) || recRes.RawTrafficDown != 10*MB {
		t.Fatalf("expected deletedResiduals=[4] and rawDown=10MB, got del=%v raw=%d", deletedResiduals, recRes.RawTrafficDown)
	}
	mock.mu.Lock()
	_, has4 := mock.clients["opt_u-in4"]
	lip1 := mock.clients["opt_u-in1"].LimitIP
	mock.mu.Unlock()
	if has4 || lip1 != 3 {
		t.Fatalf("expected residual in4 deleted and in1 limitIp restored to 3, got has4=%v lip1=%d", has4, lip1)
	}
}
