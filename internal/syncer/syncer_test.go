package syncer_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type fakeClientState struct {
	InboundID  int
	Email      string
	UUID       string
	Enable     bool
	LimitIP    int
	TotalGB    int64
	ExpiryTime int64
	Up         int64
	Down       int64
}

type fakeXUIBackend struct {
	mu          sync.Mutex
	clients     map[string]*fakeClientState
	addCalls    []string
	updateCalls []string
	deleteCalls []string
	resetCalls  []string
}

func newFakeXUIBackend() *fakeXUIBackend {
	return &fakeXUIBackend{clients: make(map[string]*fakeClientState)}
}

func (f *fakeXUIBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/panel/api/inbounds/list":
		f.mu.Lock()
		in1Stats := []xui.ClientTraffic{}
		in2Stats := []xui.ClientTraffic{}
		for _, c := range f.clients {
			st := xui.ClientTraffic{InboundID: c.InboundID, Email: c.Email, Enable: c.Enable, Up: c.Up, Down: c.Down}
			if c.InboundID == 1 {
				in1Stats = append(in1Stats, st)
			} else if c.InboundID == 2 {
				in2Stats = append(in2Stats, st)
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj": []xui.Inbound{
				{ID: 1, Remark: "In1", Enable: true, Port: 18443, Protocol: "vless", ClientStats: in1Stats},
				{ID: 2, Remark: "In2", Enable: true, Port: 28443, Protocol: "vless", ClientStats: in2Stats},
			},
		})

	case r.URL.Path == "/panel/api/clients/add":
		var body struct {
			Client struct {
				Email      string `json:"email"`
				UUID       string `json:"id"`
				Enable     bool   `json:"enable"`
				LimitIP    int    `json:"limitIp"`
				TotalGB    int64  `json:"totalGB"`
				ExpiryTime int64  `json:"expiryTime"`
			} `json:"client"`
			InboundIds []int `json:"inboundIds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		inID := 0
		if len(body.InboundIds) > 0 {
			inID = body.InboundIds[0]
		}
		f.mu.Lock()
		f.clients[body.Client.Email] = &fakeClientState{
			InboundID:  inID,
			Email:      body.Client.Email,
			UUID:       body.Client.UUID,
			Enable:     body.Client.Enable,
			LimitIP:    body.Client.LimitIP,
			TotalGB:    body.Client.TotalGB,
			ExpiryTime: body.Client.ExpiryTime,
		}
		f.addCalls = append(f.addCalls, body.Client.Email)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(r.URL.Path, "/panel/api/clients/update/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/update/")
		var cl struct {
			Enable     bool  `json:"enable"`
			LimitIP    int   `json:"limitIp"`
			TotalGB    int64 `json:"totalGB"`
			ExpiryTime int64 `json:"expiryTime"`
		}
		_ = json.NewDecoder(r.Body).Decode(&cl)
		f.mu.Lock()
		c, ok := f.clients[email]
		if ok {
			c.Enable = cl.Enable
			c.LimitIP = cl.LimitIP
			c.TotalGB = cl.TotalGB
			c.ExpiryTime = cl.ExpiryTime
			f.updateCalls = append(f.updateCalls, email)
		}
		f.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":false,"msg":"client not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(r.URL.Path, "/panel/api/clients/del/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/del/")
		f.mu.Lock()
		_, existed := f.clients[email]
		delete(f.clients, email)
		f.deleteCalls = append(f.deleteCalls, email)
		f.mu.Unlock()
		if !existed {
			_, _ = w.Write([]byte(`{"success":false,"msg":"client not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(r.URL.Path, "/panel/api/clients/resetTraffic/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/resetTraffic/")
		f.mu.Lock()
		if c, ok := f.clients[email]; ok {
			c.Up = 0
			c.Down = 0
		}
		f.resetCalls = append(f.resetCalls, email)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	default:
		http.NotFound(w, r)
	}
}

func TestSyncerQuotaExpiryAndPeriodicReset(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "syncer.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	backend := newFakeXUIBackend()
	ts := httptest.NewServer(backend)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "test-token",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	plan, err := st.CreatePlan(ctx, model.Plan{
		Name:           "双入站测试",
		TrafficLimitGB: 1, // 1 GiB
		ValidDays:      30,
		DeviceLimit:    2,
		ResetCycle:     model.ResetCycleEvery30d,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node1"},
			{InboundID: 2, Remark: "Node2"},
		},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	expFuture := t0.Add(60 * 24 * time.Hour)
	resetAt := t0.Add(30 * 24 * time.Hour)

	// User 1: will exceed traffic across 2 inbounds, then recover on periodic reset
	u1, err := st.CreateUser(ctx, model.User{
		Username:          "alice",
		PasswordHash:      "h",
		Role:              model.RoleMember,
		Status:            model.UserStatusActive,
		PlanID:            &plan.ID,
		SubToken:          "tok_alice",
		ClientUUID:        "uuid-alice",
		XUIEmail:          "alice",
		TrafficLimitBytes: 1000,
		ExpiresAt:         &expFuture,
		NextResetAt:       &resetAt,
	})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}

	// User 2: will expire
	expSoon := t0.Add(24 * time.Hour)
	u2, err := st.CreateUser(ctx, model.User{
		Username:          "bob",
		PasswordHash:      "h",
		Role:              model.RoleMember,
		Status:            model.UserStatusActive,
		PlanID:            &plan.ID,
		SubToken:          "tok_bob",
		ClientUUID:        "uuid-bob",
		XUIEmail:          "bob",
		TrafficLimitBytes: 10000,
		ExpiresAt:         &expSoon,
	})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}

	backend.mu.Lock()
	backend.clients["alice-in1"] = &fakeClientState{InboundID: 1, Email: "alice-in1", UUID: u1.ClientUUID, Enable: true, Up: 400, Down: 300}
	backend.clients["alice-in2"] = &fakeClientState{InboundID: 2, Email: "alice-in2", UUID: u1.ClientUUID, Enable: true, Up: 200, Down: 300} // Sum = 1200 >= 1000!
	backend.clients["bob-in1"] = &fakeClientState{InboundID: 1, Email: "bob-in1", UUID: u2.ClientUUID, Enable: true, Up: 50, Down: 50}
	backend.clients["bob-in2"] = &fakeClientState{InboundID: 2, Email: "bob-in2", UUID: u2.ClientUUID, Enable: true, Up: 50, Down: 50}
	backend.mu.Unlock()

	sy := syncer.New(st, time.Minute, nil)

	// Step 1: Sync at t0 + 2 days -> alice exceeds quota (1200 >= 1000) & bob expires (> 1 day)
	rep, err := sy.SyncOnce(ctx, t0.Add(48*time.Hour))
	if err != nil {
		t.Fatalf("SyncOnce step 1: %v", err)
	}
	if rep.DisabledExceeded != 1 || rep.DisabledExpired != 1 {
		t.Fatalf("expected 1 exceeded & 1 expired, got %+v", rep)
	}

	u1After, _ := st.GetUserByID(ctx, u1.ID)
	if u1After.TrafficUsedBytes != 1200 || u1After.Status != model.UserStatusTrafficExceeded {
		t.Fatalf("alice expected used=1200 & traffic_exceeded, got used=%d status=%s", u1After.TrafficUsedBytes, u1After.Status)
	}
	u2After, _ := st.GetUserByID(ctx, u2.ID)
	if u2After.Status != model.UserStatusExpired {
		t.Fatalf("bob expected expired, got %s", u2After.Status)
	}

	backend.mu.Lock()
	if backend.clients["alice-in1"].Enable || backend.clients["alice-in2"].Enable {
		t.Fatalf("expected alice disabled in both inbounds")
	}
	if backend.clients["bob-in1"].Enable || backend.clients["bob-in2"].Enable {
		t.Fatalf("expected bob disabled in both inbounds")
	}
	backend.mu.Unlock()

	// Step 2: Advance time to resetAt + 1 hour -> alice resets traffic, advances next_reset_at, and re-enables!
	rep2, err := sy.SyncOnce(ctx, resetAt.Add(time.Hour))
	if err != nil {
		t.Fatalf("SyncOnce step 2: %v", err)
	}
	if rep2.ResetUsers != 1 {
		t.Fatalf("expected 1 reset user, got %+v", rep2)
	}

	u1Reset, _ := st.GetUserByID(ctx, u1.ID)
	if u1Reset.Status != model.UserStatusActive || u1Reset.TrafficUsedBytes != 0 {
		t.Fatalf("expected alice active & 0 traffic after periodic reset, got status=%s used=%d", u1Reset.Status, u1Reset.TrafficUsedBytes)
	}
	if u1Reset.NextResetAt == nil || !u1Reset.NextResetAt.After(resetAt) {
		t.Fatalf("expected alice next_reset_at advanced beyond %v, got %v", resetAt, u1Reset.NextResetAt)
	}

	backend.mu.Lock()
	if !backend.clients["alice-in1"].Enable || !backend.clients["alice-in2"].Enable {
		t.Fatalf("expected alice re-enabled in both inbounds after reset")
	}
	if backend.clients["alice-in1"].Up != 0 || backend.clients["alice-in2"].Down != 0 {
		t.Fatalf("expected alice 3x-ui counters zeroed after reset")
	}
	backend.mu.Unlock()
}

func TestSyncerIncrementalTrafficRateAndUpstreamReset(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "rate_syncer.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	backend := newFakeXUIBackend()
	ts := httptest.NewServer(backend)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "test-token",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	const MB int64 = 1024 * 1024
	plan, err := st.CreatePlan(ctx, model.Plan{
		Name:           "增量倍率测试套餐",
		TrafficLimitGB: 1,
		TrafficRate:    1.0,
		ValidDays:      30,
		ResetCycle:     model.ResetCycleEvery30d,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node1"},
		},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	expFuture := t0.Add(60 * 24 * time.Hour)
	resetAt := t0.Add(30 * 24 * time.Hour)
	u, err := st.CreateUser(ctx, model.User{
		Username:          "rate_user",
		PasswordHash:      "h",
		Role:              model.RoleMember,
		Status:            model.UserStatusActive,
		PlanID:            &plan.ID,
		SubToken:          "tok_rate",
		ClientUUID:        "uuid-rate",
		XUIEmail:          "rate_user",
		TrafficLimitBytes: 200 * MB,
		ExpiresAt:         &expFuture,
		NextResetAt:       &resetAt,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	sy := syncer.New(st, time.Minute, nil)
	if err := sy.ProvisionUser(ctx, u, plan); err != nil {
		t.Fatalf("provision user: %v", err)
	}
	backend.mu.Lock()
	if got := backend.clients["rate_user-in1"].TotalGB; got != 0 {
		backend.mu.Unlock()
		t.Fatalf("expected 3x-ui provisioned client TotalGB=0 for portal-managed rate billing, got %d", got)
	}
	// Step 1: 1.0x runs 100MB real traffic
	backend.clients["rate_user-in1"].Down = 100 * MB
	backend.mu.Unlock()

	if _, err := sy.SyncOnce(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatalf("sync 1: %v", err)
	}
	u1, _ := st.GetUserByID(ctx, u.ID)
	if u1.TrafficUsedBytes != 100*MB || u1.RawTrafficDownBytes != 100*MB || u1.Status != model.UserStatusActive {
		t.Fatalf("step 1 mismatch: used=%d rawDown=%d status=%s", u1.TrafficUsedBytes, u1.RawTrafficDownBytes, u1.Status)
	}

	// Step 2: Change plan rate from 1.0x -> 2.0x; historical 100MB MUST NOT be retroactively re-billed!
	plan.TrafficRate = 2.0
	if _, err := st.UpdatePlan(ctx, plan); err != nil {
		t.Fatalf("update plan rate to 2.0: %v", err)
	}
	if _, err := sy.SyncOnce(ctx, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("sync 2: %v", err)
	}
	u2, _ := st.GetUserByID(ctx, u.ID)
	if u2.TrafficUsedBytes != 100*MB || u2.RawTrafficDownBytes != 100*MB {
		t.Fatalf("step 2 (rate change with 0 delta) mismatch: used=%d rawDown=%d", u2.TrafficUsedBytes, u2.RawTrafficDownBytes)
	}

	// Step 3: Run +50MB real traffic (curRaw=150MB) at 2.0x -> billed += 100MB -> used=200MB (hits 200MB limit!)
	backend.mu.Lock()
	backend.clients["rate_user-in1"].Down = 150 * MB
	backend.mu.Unlock()

	rep3, err := sy.SyncOnce(ctx, t0.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("sync 3: %v", err)
	}
	if rep3.DisabledExceeded != 1 {
		t.Fatalf("expected 1 disabled_exceeded, got %+v", rep3)
	}
	u3, _ := st.GetUserByID(ctx, u.ID)
	if u3.TrafficUsedBytes != 200*MB || u3.RawTrafficDownBytes != 150*MB || u3.Status != model.UserStatusTrafficExceeded {
		t.Fatalf("step 3 mismatch: used=%d rawDown=%d status=%s", u3.TrafficUsedBytes, u3.RawTrafficDownBytes, u3.Status)
	}
	backend.mu.Lock()
	if backend.clients["rate_user-in1"].Enable {
		backend.mu.Unlock()
		t.Fatalf("expected client disabled in 3x-ui when billed traffic reached 200MB")
	}
	backend.mu.Unlock()

	// Step 4: Periodic reset zeroes BOTH billed and raw traffic and re-enables user
	rep4, err := sy.SyncOnce(ctx, resetAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("sync 4 (reset): %v", err)
	}
	if rep4.ResetUsers != 1 {
		t.Fatalf("expected 1 reset user, got %+v", rep4)
	}
	u4, _ := st.GetUserByID(ctx, u.ID)
	if u4.TrafficUsedBytes != 0 || u4.TrafficUpBytes != 0 || u4.TrafficDownBytes != 0 ||
		u4.RawTrafficUpBytes != 0 || u4.RawTrafficDownBytes != 0 || u4.Status != model.UserStatusActive {
		t.Fatalf("step 4 reset mismatch: %+v", u4)
	}

	// Step 5: Fractional rate (1.8x) + upstream counter reset recovery
	plan.TrafficRate = 1.8
	if _, err := st.UpdatePlan(ctx, plan); err != nil {
		t.Fatalf("update plan rate to 1.8: %v", err)
	}
	backend.mu.Lock()
	backend.clients["rate_user-in1"].Up = 100
	backend.clients["rate_user-in1"].Down = 200
	backend.mu.Unlock()
	if _, err := sy.SyncOnce(ctx, resetAt.Add(2*time.Minute)); err != nil {
		t.Fatalf("sync 5a: %v", err)
	}
	u5a, _ := st.GetUserByID(ctx, u.ID)
	// 100*1.8=180, 200*1.8=360, total=540
	if u5a.TrafficUpBytes != 180 || u5a.TrafficDownBytes != 360 || u5a.TrafficUsedBytes != 540 ||
		u5a.RawTrafficUpBytes != 100 || u5a.RawTrafficDownBytes != 200 {
		t.Fatalf("step 5a mismatch: %+v", u5a)
	}

	// Upstream counter drops (reset/rebuilt) to up=10, down=20 -> delta = 10, 20 -> billed += 18, 36
	backend.mu.Lock()
	backend.clients["rate_user-in1"].Up = 10
	backend.clients["rate_user-in1"].Down = 20
	backend.mu.Unlock()
	if _, err := sy.SyncOnce(ctx, resetAt.Add(3*time.Minute)); err != nil {
		t.Fatalf("sync 5b: %v", err)
	}
	u5b, _ := st.GetUserByID(ctx, u.ID)
	if u5b.TrafficUpBytes != 198 || u5b.TrafficDownBytes != 396 || u5b.TrafficUsedBytes != 594 ||
		u5b.RawTrafficUpBytes != 10 || u5b.RawTrafficDownBytes != 20 {
		t.Fatalf("step 5b upstream-drop mismatch: %+v", u5b)
	}
}

func TestSyncerPlanChangeBaselinePreventsDoubleBilling(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "plan_switch_syncer.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	backend := newFakeXUIBackend()
	ts := httptest.NewServer(backend)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "test-token",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	const MB int64 = 1024 * 1024
	planA, err := st.CreatePlan(ctx, model.Plan{
		Name:           "单节点1x",
		TrafficLimitGB: 200,
		TrafficRate:    1.0,
		ValidDays:      30,
		DeviceLimit:    3,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1"},
		},
	})
	if err != nil {
		t.Fatalf("create planA: %v", err)
	}
	planB, err := st.CreatePlan(ctx, model.Plan{
		Name:           "双节点2x",
		TrafficLimitGB: 500,
		TrafficRate:    2.0,
		ValidDays:      90,
		DeviceLimit:    5,
		ResetCycle:     model.ResetCycleEvery30d,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1"},
			{InboundID: 2, Remark: "In2"},
		},
	})
	if err != nil {
		t.Fatalf("create planB: %v", err)
	}

	t0 := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	expB := t0.Add(90 * 24 * time.Hour)
	u, err := st.CreateUser(ctx, model.User{
		Username:          "mover",
		PasswordHash:      "h",
		Role:              model.RoleMember,
		Status:            model.UserStatusActive,
		PlanID:            &planB.ID,
		SubToken:          "tok_mover",
		ClientUUID:        "uuid-mover",
		XUIEmail:          "mover",
		TrafficLimitBytes: planB.TrafficLimitBytes(),
		DeviceLimit:       planB.DeviceLimit,
		ExpiresAt:         &expB,
		NextResetAt:       model.ComputeNextReset(t0, planB.ResetCycle),
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	sy := syncer.New(st, time.Minute, nil)
	if err := sy.ProvisionUser(ctx, u, planB); err != nil {
		t.Fatalf("provision on planB: %v", err)
	}

	// Accumulate 10MB on in1 (2up/8down) and 5MB on in2 (1up/4down) at 2.0x => billed = 30MB, raw = 15MB (3up/12down)
	backend.mu.Lock()
	backend.clients["mover-in1"].Up = 2 * MB
	backend.clients["mover-in1"].Down = 8 * MB
	backend.clients["mover-in2"].Up = 1 * MB
	backend.clients["mover-in2"].Down = 4 * MB
	backend.mu.Unlock()

	if _, err := sy.SyncOnce(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatalf("sync on planB: %v", err)
	}
	uSynced, _ := st.GetUserByID(ctx, u.ID)
	if uSynced.TrafficUsedBytes != 30*MB || uSynced.RawTrafficUpBytes != 3*MB || uSynced.RawTrafficDownBytes != 12*MB {
		t.Fatalf("unexpected traffic before switch: %+v", uSynced)
	}

	// Shrink from Plan B [1,2] -> Plan A [1]
	expA := t0.Add(30 * 24 * time.Hour)
	uSwitched := uSynced
	uSwitched.PlanID = &planA.ID
	uSwitched.TrafficLimitBytes = planA.TrafficLimitBytes()
	uSwitched.DeviceLimit = planA.DeviceLimit
	uSwitched.ExpiresAt = &expA
	uSwitched.NextResetAt = model.ComputeNextReset(t0, planA.ResetCycle)

	res, err := sy.SyncUserPlanChangeWithBaseline(ctx, uSwitched, &planB, &planA)
	if err != nil {
		t.Fatalf("SyncUserPlanChangeWithBaseline B->A: %v", err)
	}
	if !res.XUIConfigured || res.RawTrafficUp != 2*MB || res.RawTrafficDown != 8*MB {
		t.Fatalf("expected refreshed raw baseline (2MB up, 8MB down), got %+v", res)
	}
	if _, err := st.UpdateUserAdminFieldsWithRawBaseline(ctx, uSwitched, res.RawTrafficUp, res.RawTrafficDown); err != nil {
		t.Fatalf("save switched user with baseline: %v", err)
	}

	// Verify in2 deleted & in1 updated
	backend.mu.Lock()
	if _, stillExists := backend.clients["mover-in2"]; stillExists {
		backend.mu.Unlock()
		t.Fatalf("expected mover-in2 deleted after shrinking to planA")
	}
	c1 := backend.clients["mover-in1"]
	if c1 == nil || c1.LimitIP != 3 || c1.ExpiryTime != expA.UnixMilli() {
		backend.mu.Unlock()
		t.Fatalf("expected mover-in1 updated to limitIp=3 expiry=%d, got %+v", expA.UnixMilli(), c1)
	}
	// Now generate ONLY +2MB raw traffic on in1 (total in1 = 12MB, which is STILL < old 15MB raw!)
	c1.Up = 2*MB + 512*1024
	c1.Down = 8*MB + 1536*1024
	backend.mu.Unlock()

	if _, err := sy.SyncOnce(ctx, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("sync after shrink to planA: %v", err)
	}
	uAfter, _ := st.GetUserByID(ctx, u.ID)
	// Historical 30MB + 2MB * 1.0x = 32MB (MUST NOT double-bill the 10MB retained on in1!)
	if uAfter.TrafficUsedBytes != 32*MB {
		t.Fatalf("double-billing after inbound removal! expected 32MB, got %d (up=%d down=%d rawUp=%d rawDown=%d)",
			uAfter.TrafficUsedBytes, uAfter.TrafficUpBytes, uAfter.TrafficDownBytes, uAfter.RawTrafficUpBytes, uAfter.RawTrafficDownBytes)
	}
	if uAfter.RawTrafficUpBytes != 2*MB+512*1024 || uAfter.RawTrafficDownBytes != 8*MB+1536*1024 {
		t.Fatalf("unexpected raw baseline after sync: up=%d down=%d", uAfter.RawTrafficUpBytes, uAfter.RawTrafficDownBytes)
	}
}

func TestChaosSyncerHugeDeltaOverflowAndDisabledUserPreservation(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "syncer_chaos.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	backend := newFakeXUIBackend()
	ts := httptest.NewServer(backend)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "test-token",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	plan20x, err := st.CreatePlan(ctx, model.Plan{
		Name:           "极速20x",
		TrafficLimitGB: 100,
		TrafficRate:    20.0,
		ValidDays:      30,
		DeviceLimit:    2,
		ResetCycle:     model.ResetCycleNone,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1"},
		},
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}

	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	expFuture := t0.Add(30 * 24 * time.Hour)
	expPast := t0.Add(-24 * time.Hour)

	const TB int64 = 1024 * 1024 * 1024 * 1024
	const PB int64 = 1024 * TB

	uWhale, err := st.CreateUser(ctx, model.User{
		Username:          "whale_500tb",
		PasswordHash:      "h",
		Role:              model.RoleMember,
		Status:            model.UserStatusActive,
		PlanID:            &plan20x.ID,
		SubToken:          "tok_whale",
		ClientUUID:        "uuid-whale",
		XUIEmail:          "whale_500tb",
		TrafficLimitBytes: 100 * TB,
		ExpiresAt:         &expFuture,
	})
	if err != nil {
		t.Fatalf("create whale: %v", err)
	}

	uDisabled, err := st.CreateUser(ctx, model.User{
		Username:          "banned_expired",
		PasswordHash:      "h",
		Role:              model.RoleMember,
		Status:            model.UserStatusDisabled,
		PlanID:            &plan20x.ID,
		SubToken:          "tok_banned",
		ClientUUID:        "uuid-banned",
		XUIEmail:          "banned_expired",
		TrafficLimitBytes: 100 * TB,
		ExpiresAt:         &expPast,
	})
	if err != nil {
		t.Fatalf("create disabled user: %v", err)
	}

	backend.mu.Lock()
	backend.clients["whale_500tb-in1"] = &fakeClientState{
		InboundID: 1, Email: "whale_500tb-in1", UUID: uWhale.ClientUUID, Enable: true,
		Up:   500 * TB, // 500 TB * 20x = 10,000 TB
		Down: 50 * PB,  // 50 PB * 20x = 1,000 PB (naive delta*200 overflows int64!)
	}
	backend.clients["banned_expired-in1"] = &fakeClientState{
		InboundID: 1, Email: "banned_expired-in1", UUID: uDisabled.ClientUUID, Enable: false,
	}
	backend.mu.Unlock()

	sy := syncer.New(st, time.Minute, nil)
	if _, err := sy.SyncOnce(ctx, t0); err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}

	whaleAfter, _ := st.GetUserByID(ctx, uWhale.ID)
	wantUp := 500 * TB * 20
	wantDown := 50 * PB * 20
	if whaleAfter.TrafficUpBytes != wantUp || whaleAfter.TrafficDownBytes != wantDown || whaleAfter.TrafficUsedBytes != wantUp+wantDown {
		t.Fatalf("large delta billing overflow/mismatch: got up=%d down=%d used=%d, want up=%d down=%d",
			whaleAfter.TrafficUpBytes, whaleAfter.TrafficDownBytes, whaleAfter.TrafficUsedBytes, wantUp, wantDown)
	}
	if whaleAfter.Status != model.UserStatusTrafficExceeded {
		t.Fatalf("expected whale traffic_exceeded, got %s", whaleAfter.Status)
	}

	// Extreme saturation: MaxInt64/2 at 20x must saturate at MaxInt64, never wrap negative
	backend.mu.Lock()
	backend.clients["whale_500tb-in1"].Up = math.MaxInt64 / 2
	backend.mu.Unlock()
	if _, err := sy.SyncOnce(ctx, t0.Add(time.Minute)); err != nil {
		t.Fatalf("SyncOnce saturation: %v", err)
	}
	whaleSat, _ := st.GetUserByID(ctx, uWhale.ID)
	if whaleSat.TrafficUpBytes != math.MaxInt64 || whaleSat.TrafficUsedBytes != math.MaxInt64 {
		t.Fatalf("expected MaxInt64 saturation without negative wrap, got up=%d used=%d", whaleSat.TrafficUpBytes, whaleSat.TrafficUsedBytes)
	}

	// Manually disabled user whose expires_at is in the past MUST remain disabled (never morphed to expired)
	bannedAfter, _ := st.GetUserByID(ctx, uDisabled.ID)
	if bannedAfter.Status != model.UserStatusDisabled {
		t.Fatalf("manually disabled user must remain disabled after expiry sync, got %s", bannedAfter.Status)
	}
}

func TestSyncerMultiCFEndpointsSameInboundDeduplication(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "syncer_multicf.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	backend := newFakeXUIBackend()
	ts := httptest.NewServer(backend)
	defer ts.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    ts.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "test-token",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	// Plan binds inbound 1 THREE times with 3 distinct CF IPs (RFC 5737) + inbound 2 once.
	planMultiCF, err := st.CreatePlan(ctx, model.Plan{
		Name:           "MultiCF-Plan",
		TrafficLimitGB: 10,
		TrafficRate:    1.5,
		ValidDays:      30,
		DeviceLimit:    3,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "US-gRPC-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 1, Remark: "US-gRPC-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 1, Remark: "US-gRPC-03", PublicHost: "198.51.100.3", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 2, Remark: "HK-WS-01", PublicHost: "203.0.113.10", PublicPort: 443, SNI: "ws.example.com", TLSOverride: "tls"},
		},
	})
	if err != nil {
		t.Fatalf("create planMultiCF: %v", err)
	}

	planSingle, err := st.CreatePlan(ctx, model.Plan{
		Name:           "Single-Plan",
		TrafficLimitGB: 20,
		TrafficRate:    1.0,
		ValidDays:      30,
		DeviceLimit:    5,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "US-gRPC-01", PublicHost: "198.51.100.1", PublicPort: 443},
			{InboundID: 1, Remark: "US-gRPC-02", PublicHost: "198.51.100.2", PublicPort: 443},
		},
	})
	if err != nil {
		t.Fatalf("create planSingle: %v", err)
	}

	u, err := st.CreateUser(ctx, model.User{
		Username:          "cfuser",
		PasswordHash:      "hash",
		Role:              model.RoleMember,
		Status:            model.UserStatusActive,
		PlanID:            &planMultiCF.ID,
		SubToken:          "tok-cfuser",
		ClientUUID:        "uuid-cfuser-1",
		XUIEmail:          "cfuser",
		TrafficLimitBytes: planMultiCF.TrafficLimitBytes(),
		DeviceLimit:       3,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	sy := syncer.New(st, time.Minute, nil)

	// 1. ProvisionUser must call AddClient ONCE per unique inbound_id (2 total, NOT 4).
	if err := sy.ProvisionUser(ctx, u, planMultiCF); err != nil {
		t.Fatalf("ProvisionUser: %v", err)
	}
	backend.mu.Lock()
	addCount := len(backend.addCalls)
	backend.mu.Unlock()
	if addCount != 2 {
		t.Fatalf("expected 2 AddClient calls (deduped by inbound_id), got %d: %v", addCount, backend.addCalls)
	}

	// 2. Traffic aggregation must NOT triple-count inbound 1!
	const MB = int64(1024 * 1024)
	backend.mu.Lock()
	backend.clients["cfuser-in1"].Up = 100 * MB
	backend.clients["cfuser-in1"].Down = 200 * MB
	backend.clients["cfuser-in2"].Up = 20 * MB
	backend.clients["cfuser-in2"].Down = 40 * MB
	backend.mu.Unlock()

	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	if _, err := sy.SyncOnce(ctx, t0); err != nil {
		t.Fatalf("SyncOnce: %v", err)
	}
	uAfter, _ := st.GetUserByID(ctx, u.ID)
	// Raw = (100+20)MB up, (200+40)MB down -> at 1.5x = 180MB up, 360MB down, 540MB total
	if uAfter.RawTrafficUpBytes != 120*MB || uAfter.RawTrafficDownBytes != 240*MB {
		t.Fatalf("traffic was over-counted! got raw up=%d down=%d, want up=%d down=%d",
			uAfter.RawTrafficUpBytes, uAfter.RawTrafficDownBytes, 120*MB, 240*MB)
	}
	if uAfter.TrafficUpBytes != 180*MB || uAfter.TrafficDownBytes != 360*MB || uAfter.TrafficUsedBytes != 540*MB {
		t.Fatalf("billed traffic mismatch: got up=%d down=%d used=%d, want 180/360/540 MB",
			uAfter.TrafficUpBytes, uAfter.TrafficDownBytes, uAfter.TrafficUsedBytes)
	}

	// 3. RotateUserUUID must call UpdateClient ONCE per unique inbound_id (2 total, NOT 4).
	backend.mu.Lock()
	backend.updateCalls = nil
	backend.mu.Unlock()
	uRot := uAfter
	uRot.ClientUUID = "uuid-cfuser-2"
	if err := sy.RotateUserUUID(ctx, uRot, "uuid-cfuser-1", planMultiCF); err != nil {
		t.Fatalf("RotateUserUUID: %v", err)
	}
	backend.mu.Lock()
	rotUpdates := len(backend.updateCalls)
	backend.mu.Unlock()
	if rotUpdates != 2 {
		t.Fatalf("expected 2 UpdateClient calls on RotateUserUUID, got %d: %v", rotUpdates, backend.updateCalls)
	}

	// 4. SyncUserPlanChangeWithBaseline (limitIp update + plan migration from MultiCF -> Single):
	// Should update inbound 1 ONCE, delete inbound 2 ONCE, and return deduplicated baseline for inbound 1.
	backend.mu.Lock()
	backend.updateCalls = nil
	backend.deleteCalls = nil
	backend.mu.Unlock()
	uMigrated := uRot
	uMigrated.DeviceLimit = 5
	res, err := sy.SyncUserPlanChangeWithBaseline(ctx, uMigrated, &planMultiCF, &planSingle)
	if err != nil {
		t.Fatalf("SyncUserPlanChangeWithBaseline: %v", err)
	}
	backend.mu.Lock()
	updCnt := len(backend.updateCalls)
	delCnt := len(backend.deleteCalls)
	limitIn1 := backend.clients["cfuser-in1"].LimitIP
	backend.mu.Unlock()
	if updCnt != 1 || delCnt != 1 || limitIn1 != 5 {
		t.Fatalf("expected 1 update + 1 delete + limitIp=5, got upd=%d del=%d limitIp=%d", updCnt, delCnt, limitIn1)
	}
	if res.RawTrafficUp != 100*MB || res.RawTrafficDown != 200*MB {
		t.Fatalf("expected deduped baseline 100/200 MB, got up=%d down=%d", res.RawTrafficUp, res.RawTrafficDown)
	}

	// 5. ResetUserTrafficNow must call ResetClientTraffic ONCE for inbound 1 (even though planSingle binds inbound 1 twice).
	backend.mu.Lock()
	backend.resetCalls = nil
	backend.mu.Unlock()
	if err := sy.ResetUserTrafficNow(ctx, uMigrated, planSingle); err != nil {
		t.Fatalf("ResetUserTrafficNow: %v", err)
	}
	backend.mu.Lock()
	resetCnt := len(backend.resetCalls)
	backend.mu.Unlock()
	if resetCnt != 1 {
		t.Fatalf("expected 1 ResetClientTraffic call, got %d: %v", resetCnt, backend.resetCalls)
	}

	// 6. DeleteUserClients must call DeleteClient ONCE for inbound 1.
	backend.mu.Lock()
	backend.deleteCalls = nil
	backend.mu.Unlock()
	if err := sy.DeleteUserClients(ctx, uMigrated, &planSingle); err != nil {
		t.Fatalf("DeleteUserClients: %v", err)
	}
	backend.mu.Lock()
	finalDelCnt := len(backend.deleteCalls)
	backend.mu.Unlock()
	if finalDelCnt != 1 {
		t.Fatalf("expected 1 DeleteClient call, got %d: %v", finalDelCnt, backend.deleteCalls)
	}
}
