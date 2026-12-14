package syncer_test

import (
	"context"
	"encoding/json"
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
	InboundID int
	Email     string
	UUID      string
	Enable    bool
	Up        int64
	Down      int64
}

type fakeXUIBackend struct {
	mu      sync.Mutex
	clients map[string]*fakeClientState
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

	case strings.HasPrefix(r.URL.Path, "/panel/api/clients/update/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/update/")
		var body struct {
			Settings string `json:"settings"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var set struct {
			Clients []struct {
				Enable bool `json:"enable"`
			} `json:"clients"`
		}
		_ = json.Unmarshal([]byte(body.Settings), &set)
		f.mu.Lock()
		if c, ok := f.clients[email]; ok && len(set.Clients) > 0 {
			c.Enable = set.Clients[0].Enable
		}
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(r.URL.Path, "/panel/api/clients/resetTraffic/"):
		email := strings.TrimPrefix(r.URL.Path, "/panel/api/clients/resetTraffic/")
		f.mu.Lock()
		if c, ok := f.clients[email]; ok {
			c.Up = 0
			c.Down = 0
		}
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
