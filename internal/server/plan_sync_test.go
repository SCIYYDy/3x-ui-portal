package server_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type psClient struct {
	InboundID  int
	UUID       string
	Email      string
	Enable     bool
	LimitIP    int
	TotalGB    int64
	ExpiryTime int64
	Flow       string
	Up         int64
	Down       int64
}

type psMockXUI struct {
	mu           sync.Mutex
	token        string
	inbounds     []xui.Inbound
	clients      map[string]*psClient
	listCalls    int
	addCalls     []string
	updateCalls  []string
	deleteCalls  []string
	resetCalls   []string
	failList     bool
	failAddEmail map[string]bool
	failUpdEmail map[string]bool
	failDelEmail map[string]bool
}

func newPSMockXUI() *psMockXUI {
	return &psMockXUI{
		token:        "ps-test-token",
		clients:      make(map[string]*psClient),
		failAddEmail: make(map[string]bool),
		failUpdEmail: make(map[string]bool),
		failDelEmail: make(map[string]bool),
		inbounds: []xui.Inbound{
			{
				ID:             1,
				Remark:         "gRPC-CF",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10001,
				Protocol:       "vless",
				StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-svc"}}`,
			},
			{
				ID:             2,
				Remark:         "WS-CF",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           10002,
				Protocol:       "vless",
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws","host":"ws.example.com"}}`,
			},
			{
				ID:             3,
				Remark:         "REALITY-Direct",
				Enable:         true,
				Listen:         "0.0.0.0",
				Port:           443,
				Protocol:       "vless",
				StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.example.com"],"shortIds":["ab12"],"settings":{"publicKey":"PUBKEY_3","fingerprint":"chrome","spiderX":"/"}}}`,
			},
			{
				ID:             4,
				Remark:         "Disabled-Backup",
				Enable:         false,
				Listen:         "127.0.0.1",
				Port:           10004,
				Protocol:       "vless",
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/bak","host":"bak.example.com"}}`,
			},
		},
	}
}

func (m *psMockXUI) resetCallCounters() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listCalls = 0
	m.addCalls = nil
	m.updateCalls = nil
	m.deleteCalls = nil
	m.resetCalls = nil
}

func (m *psMockXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+m.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	p := r.URL.Path

	switch {
	case p == "/panel/api/inbounds/list" && r.Method == http.MethodGet:
		m.mu.Lock()
		m.listCalls++
		if m.failList {
			m.mu.Unlock()
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"success":false,"msg":"upstream 3x-ui unavailable"}`))
			return
		}
		out := make([]xui.Inbound, len(m.inbounds))
		copy(out, m.inbounds)
		for i := range out {
			var stats []xui.ClientTraffic
			for _, cl := range m.clients {
				if cl.InboundID == out[i].ID {
					stats = append(stats, xui.ClientTraffic{
						InboundID: cl.InboundID,
						Email:     cl.Email,
						Enable:    cl.Enable,
						Up:        cl.Up,
						Down:      cl.Down,
					})
				}
			}
			out[i].ClientStats = stats
		}
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": out})

	case p == "/panel/api/clients/add" && r.Method == http.MethodPost:
		var body struct {
			Client     map[string]any `json:"client"`
			InboundIds []int          `json:"inboundIds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		cl := body.Client
		inID := 0
		if len(body.InboundIds) > 0 {
			inID = body.InboundIds[0]
		}
		email, _ := cl["email"].(string)
		id, _ := cl["id"].(string)
		en, _ := cl["enable"].(bool)
		lip, _ := cl["limitIp"].(float64)
		tgb, _ := cl["totalGB"].(float64)
		exp, _ := cl["expiryTime"].(float64)
		flow, _ := cl["flow"].(string)

		m.mu.Lock()
		if m.failAddEmail[email] {
			m.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"msg":"injected add failure"}`))
			return
		}
		m.clients[email] = &psClient{
			InboundID:  inID,
			UUID:       id,
			Email:      email,
			Enable:     en,
			LimitIP:    int(lip),
			TotalGB:    int64(tgb),
			ExpiryTime: int64(exp),
			Flow:       flow,
		}
		m.addCalls = append(m.addCalls, email)
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(p, "/panel/api/clients/update/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(p, "/panel/api/clients/update/")
		var cl map[string]any
		_ = json.NewDecoder(r.Body).Decode(&cl)
		m.mu.Lock()
		if m.failUpdEmail[email] {
			m.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"msg":"injected update failure"}`))
			return
		}
		existing, ok := m.clients[email]
		if ok {
			if id, ok := cl["id"].(string); ok && id != "" {
				existing.UUID = id
			}
			if en, ok := cl["enable"].(bool); ok {
				existing.Enable = en
			}
			if lip, ok := cl["limitIp"].(float64); ok {
				existing.LimitIP = int(lip)
			}
			if tgb, ok := cl["totalGB"].(float64); ok {
				existing.TotalGB = int64(tgb)
			}
			if exp, ok := cl["expiryTime"].(float64); ok {
				existing.ExpiryTime = int64(exp)
			}
			if flow, ok := cl["flow"].(string); ok {
				existing.Flow = flow
			} else {
				existing.Flow = ""
			}
			m.updateCalls = append(m.updateCalls, email)
		}
		m.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":false,"msg":"client not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(p, "/panel/api/clients/del/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(p, "/panel/api/clients/del/")
		m.mu.Lock()
		if m.failDelEmail[email] {
			m.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"success":false,"msg":"injected delete failure"}`))
			return
		}
		_, existed := m.clients[email]
		delete(m.clients, email)
		m.deleteCalls = append(m.deleteCalls, email)
		m.mu.Unlock()
		if !existed {
			_, _ = w.Write([]byte(`{"success":false,"msg":"client not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(p, "/panel/api/clients/resetTraffic/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(p, "/panel/api/clients/resetTraffic/")
		m.mu.Lock()
		if cl, ok := m.clients[email]; ok {
			cl.Up = 0
			cl.Down = 0
		}
		m.resetCalls = append(m.resetCalls, email)
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	default:
		http.NotFound(w, r)
	}
}

type psEnv struct {
	t        *testing.T
	tmpDir   string
	cfg      config.Config
	store    *store.Store
	authMgr  *auth.Manager
	syncer   *syncer.Syncer
	srv      *server.Server
	portalTS *httptest.Server
	mockXUI  *psMockXUI
	xuiTS    *httptest.Server
	adminCli *http.Client
	anonCli  *http.Client

	clockMu sync.Mutex
	now     time.Time
}

func newPSEnv(t *testing.T, start time.Time) *psEnv {
	t.Helper()
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "plan_sync.db"),
		DownloadsDir: filepath.Join(tmpDir, "downloads"),
		SessionTTL:   24 * time.Hour,
		SyncInterval: time.Minute,
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	env := &psEnv{
		t:        t,
		tmpDir:   tmpDir,
		cfg:      cfg,
		store:    st,
		now:      start.UTC(),
		adminCli: newHTTPClient(t),
		anonCli:  &http.Client{Timeout: 10 * time.Second},
	}
	env.authMgr = auth.NewManagerWithTTL("plan-sync-secret", false, cfg.SessionTTL)
	env.authMgr.SetNowFunc(env.nowFn)
	env.syncer = syncer.New(st, cfg.SyncInterval, nil)
	env.srv = server.New(cfg, st, env.authMgr, env.syncer, nil, nil)
	env.srv.SetNowFunc(env.nowFn)
	env.srv.SetRateLimits(200, 200, time.Minute)

	env.portalTS = httptest.NewServer(env.srv)
	t.Cleanup(env.portalTS.Close)

	env.mockXUI = newPSMockXUI()
	env.xuiTS = httptest.NewServer(env.mockXUI)
	t.Cleanup(env.xuiTS.Close)

	resp, raw := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/setup", map[string]any{
		"site_name": "PlanSync QA",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, env.portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:          "PlanSync QA",
		PublicBaseURL:     env.portalTS.URL,
		SubTitle:          "PlanSyncSub",
		SubUpdateInterval: 12,
		HWIDEnforceMode:   model.HWIDModeTrack,
		XUI: model.XUIConfig{
			BaseURL:    env.xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   env.mockXUI.token,
			APIVersion: model.XUIAPIVersionV3,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings (%d): %s", resp.StatusCode, string(raw))
	}
	return env
}

func (e *psEnv) nowFn() time.Time {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	return e.now
}

func (e *psEnv) setClock(ts time.Time) {
	e.clockMu.Lock()
	e.now = ts.UTC()
	e.clockMu.Unlock()
}

func (e *psEnv) reloginAdmin() {
	e.t.Helper()
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/auth/login", map[string]any{
		"username": "admin",
		"password": "AdminPass123",
	})
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("admin relogin (%d): %s", resp.StatusCode, string(raw))
	}
}

func (e *psEnv) createPlan(payload map[string]any) model.Plan {
	e.t.Helper()
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/admin/plans", payload)
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create plan (%d): %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Plan model.Plan `json:"plan"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatalf("unmarshal plan: %v", err)
	}
	return out.Plan
}

func (e *psEnv) registerMember(planID int64, username string) (model.User, *http.Client) {
	e.t.Helper()
	invCode := fmt.Sprintf("INV-%d-%s", planID, username)
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     invCode,
		"plan_id":  planID,
		"max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create invite %s (%d): %s", invCode, resp.StatusCode, string(raw))
	}
	cli := newHTTPClient(e.t)
	resp, raw = doJSONReq(e.t, cli, http.MethodPost, e.portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": invCode,
		"username":    username,
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("register %s (%d): %s", username, resp.StatusCode, string(raw))
	}
	var out struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.User, cli
}

// 1. AuthZ (401/403), validation (400/404/409), and read-only preview zero-side-effect guarantees.
func TestPlanSync_AuthPreviewValidationAndZeroSideEffects(t *testing.T) {
	start := time.Date(2026, 10, 10, 8, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const GiB int64 = 1024 * 1024 * 1024

	planA := env.createPlan(map[string]any{
		"name":             "标准套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "gRPC-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 2, Remark: "WS-CF-01", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"},
		},
	})
	planB := env.createPlan(map[string]any{
		"name":             "另一套餐",
		"traffic_limit_gb": 200,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     5,
	})

	u1, memberCli := env.registerMember(planA.ID, "preview_u1")
	u2, _ := env.registerMember(planA.ID, "preview_u2")
	_, _ = env.registerMember(planB.ID, "other_plan_user")

	// AuthZ: unauthenticated -> 401, normal member -> 403 on preview & PUT
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID)},
		{http.MethodPut, fmt.Sprintf("/api/admin/plans/%d", planA.ID)},
	} {
		rAnon, _ := doJSONReq(t, env.anonCli, tc.method, env.portalTS.URL+tc.path, map[string]any{"name": "Hack"})
		if rAnon.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anon %s %s expected 401, got %d", tc.method, tc.path, rAnon.StatusCode)
		}
		rMem, _ := doJSONReq(t, memberCli, tc.method, env.portalTS.URL+tc.path, map[string]any{"name": "Hack"})
		if rMem.StatusCode != http.StatusForbidden {
			t.Fatalf("member %s %s expected 403, got %d", tc.method, tc.path, rMem.StatusCode)
		}
	}

	// Bad IDs & validation errors on preview
	for _, tc := range []struct {
		path string
		body map[string]any
		want int
	}{
		{"/api/admin/plans/0/preview", map[string]any{"name": "X"}, http.StatusBadRequest},
		{"/api/admin/plans/abc/preview", map[string]any{"name": "X"}, http.StatusBadRequest},
		{"/api/admin/plans/99999/preview", map[string]any{"name": "X"}, http.StatusNotFound},
		{fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID), map[string]any{"name": ""}, http.StatusBadRequest},
		{fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID), map[string]any{"name": "标准套餐", "traffic_rate": 0.5}, http.StatusBadRequest},
		{fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID), map[string]any{"name": "标准套餐", "reset_cycle": "weekly"}, http.StatusBadRequest},
		{fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID), map[string]any{"name": "标准套餐", "inbound_bindings": []model.PlanInboundBinding{{InboundID: 0}}}, http.StatusBadRequest},
		{fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID), map[string]any{"name": "标准套餐", "inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, PublicPort: 70000}}}, http.StatusBadRequest},
		{fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID), map[string]any{"name": "标准套餐", "inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, TLSOverride: "bogus"}}}, http.StatusBadRequest},
		{fmt.Sprintf("/api/admin/plans/%d/preview", planA.ID), map[string]any{"name": planB.Name}, http.StatusConflict},
	} {
		r, b := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+tc.path, tc.body)
		if r.StatusCode != tc.want {
			t.Fatalf("preview %s expected %d, got %d: %s", tc.path, tc.want, r.StatusCode, string(b))
		}
	}

	// Give u1 20GiB synced + 40GiB UNSYNCED (=60GiB total), and bind 2 HWID devices; customize u2 traffic limit to 250GiB.
	if err := env.store.UpdateUserTrafficWithRaw(context.Background(), u1.ID, 0, 20*GiB, 0, 20*GiB); err != nil {
		t.Fatalf("seed u1 traffic: %v", err)
	}
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["preview_u1-in1"].Down = 60 * GiB // +40GiB unsynced!
	env.mockXUI.mu.Unlock()
	for _, hwid := range []string{"HWID-1", "HWID-2"} {
		_, _, err := env.store.TouchOrBindDevice(context.Background(), store.TouchDeviceParams{
			UserID: u1.ID, HWID: hwid, DeviceLimit: 3, Now: start,
		})
		if err != nil {
			t.Fatalf("bind device: %v", err)
		}
	}
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, u2.ID), map[string]any{
		"traffic_limit_gb": 250,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("customize u2 (%d): %s", resp.StatusCode, string(raw))
	}

	// Reset call counters before preview so we prove ZERO mutating 3x-ui calls!
	env.mockXUI.resetCallCounters()

	previewPayload := map[string]any{
		"name":             "标准套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.0,
		"valid_days":       90,
		"device_limit":     1,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "gRPC-CF-01", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "REALITY", PublicHost: "203.0.113.10", PublicPort: 443},
			{InboundID: 4, Remark: "Disabled-Bak", PublicHost: "198.51.100.4", PublicPort: 443, TLSOverride: "tls"},
		},
	}
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/plans/%d/preview", env.portalTS.URL, planA.ID), previewPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview failed (%d): %s", resp.StatusCode, string(raw))
	}

	var prev struct {
		AffectedUsers     int      `json:"affected_users"`
		OverQuotaUsers    int      `json:"over_quota_users"`
		AddedInboundIDs   []int    `json:"added_inbound_ids"`
		RemovedInboundIDs []int    `json:"removed_inbound_ids"`
		Warnings          []string `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &prev); err != nil {
		t.Fatalf("decode preview: %v (%s)", err, string(raw))
	}
	if prev.AffectedUsers != 2 {
		t.Fatalf("expected affected_users=2 (planA only, excluding planB), got %d", prev.AffectedUsers)
	}
	// u1: 20GiB + 40GiB unsynced = 60GiB >= 50GiB -> over quota; u2: custom 250GiB -> NOT over quota
	if prev.OverQuotaUsers != 1 {
		t.Fatalf("expected over_quota_users=1 (settled u1 >= 50GB), got %d (warnings=%v)", prev.OverQuotaUsers, prev.Warnings)
	}
	if !reflect.DeepEqual(prev.AddedInboundIDs, []int{3, 4}) || !reflect.DeepEqual(prev.RemovedInboundIDs, []int{2}) {
		t.Fatalf("unexpected inbound diffs: added=%v removed=%v", prev.AddedInboundIDs, prev.RemovedInboundIDs)
	}
	joinedWarn := strings.Join(prev.Warnings, "\n")
	for _, mustContain := range []string{"超限", "自定义流量上限", "已绑设备数超过", "禁用状态", "有效天数", "重置周期", "流量倍率", "移除入站"} {
		if !strings.Contains(joinedWarn, mustContain) {
			t.Fatalf("expected preview warning mentioning %q, got:\n%s", mustContain, joinedWarn)
		}
	}

	// Verify ZERO side effects in 3x-ui AND SQLite!
	env.mockXUI.mu.Lock()
	mutCalls := len(env.mockXUI.addCalls) + len(env.mockXUI.updateCalls) + len(env.mockXUI.deleteCalls) + len(env.mockXUI.resetCalls)
	env.mockXUI.mu.Unlock()
	if mutCalls != 0 {
		t.Fatalf("preview MUST NOT call mutating 3x-ui APIs, got %d calls", mutCalls)
	}
	planAfter, _ := env.store.GetPlan(context.Background(), planA.ID)
	u1After, _ := env.store.GetUserByID(context.Background(), u1.ID)
	if planAfter.TrafficLimitGB != 100 || planAfter.TrafficRate != 1.0 || u1After.TrafficLimitBytes != 100*GiB || u1After.Status != model.UserStatusActive {
		t.Fatalf("preview mutated plan or user! plan=%+v u1=%+v", planAfter, u1After)
	}

	// Preview when 3x-ui is unreachable -> still 200 with explicit warning; PUT -> 502 with zero DB mutations!
	env.mockXUI.mu.Lock()
	env.mockXUI.failList = true
	env.mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/plans/%d/preview", env.portalTS.URL, planA.ID), previewPayload)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "无法连接 3x-ui") {
		t.Fatalf("preview under 3x-ui outage expected 200 with warning, got (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planA.ID), previewPayload)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("PUT under 3x-ui outage expected 502 (must NOT fake success!), got (%d): %s", resp.StatusCode, string(raw))
	}
	planAfterOutage, _ := env.store.GetPlan(context.Background(), planA.ID)
	if planAfterOutage.TrafficLimitGB != 100 {
		t.Fatalf("PUT under 3x-ui outage mutated plans table!")
	}
}

// 2. Multi-user sync: isolation, inherited vs explicit/legacy custom quota & device, expiry/credential/device preservation,
// quota downshift/upshift, and disabled/expired non-recovery.
func TestPlanSync_MultiUserIsolationCustomOverridesAndStatusSafety(t *testing.T) {
	start := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const GiB int64 = 1024 * 1024 * 1024

	planA := env.createPlan(map[string]any{
		"name":             "主力套餐A",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 2, Remark: "In2", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"},
		},
	})
	planB := env.createPlan(map[string]any{
		"name":             "隔离套餐B",
		"traffic_limit_gb": 200,
		"traffic_rate":     1.0,
		"valid_days":       60,
		"device_limit":     4,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1-B", PublicHost: "198.51.100.9", PublicPort: 443, TLSOverride: "tls"},
		},
	})

	alice, _ := env.registerMember(planA.ID, "alice_inh")
	bob, _ := env.registerMember(planA.ID, "bob_custom")
	dave, _ := env.registerMember(planA.ID, "dave_over")
	eve, _ := env.registerMember(planA.ID, "eve_dis")
	frank, _ := env.registerMember(planA.ID, "frank_exp")
	otherB, _ := env.registerMember(planB.ID, "other_b")

	// Directly create a legacy custom user (no user_quota_overrides row!) bound to Plan A, plus an unbound user (plan_id=nil)
	expCustom := start.Add(20 * 24 * time.Hour)
	carol, err := env.store.CreateUser(context.Background(), model.User{
		Username: "carol_legacy", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: &planA.ID, SubToken: "tok-carol", ClientUUID: "uuid-carol", XUIEmail: "carol_legacy",
		TrafficLimitBytes: 80 * GiB, // differs from planA's 100GB without override row
		DeviceLimit:       2,        // differs from planA's 3 without override row
		ExpiresAt:         &expCustom,
		NextResetAt:       model.ComputeNextReset(start, model.ResetCycleMonthly),
	})
	if err != nil {
		t.Fatalf("create carol: %v", err)
	}
	if err := env.syncer.ProvisionUser(context.Background(), carol, planA); err != nil {
		t.Fatalf("provision carol: %v", err)
	}
	unbound, err := env.store.CreateUser(context.Background(), model.User{
		Username: "unbound_u", PasswordHash: "h", Role: model.RoleMember, Status: model.UserStatusActive,
		PlanID: nil, SubToken: "tok-unbound", ClientUUID: "uuid-unbound", XUIEmail: "unbound_u",
		TrafficLimitBytes: 100 * GiB, DeviceLimit: 3,
	})
	if err != nil {
		t.Fatalf("create unbound: %v", err)
	}

	// Alice binds 2 HWID devices; record her original expiry, token, UUID.
	for _, hwid := range []string{"ALICE-DEV-1", "ALICE-DEV-2"} {
		req, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+alice.SubToken, nil)
		req.Header.Set("X-HWID", hwid)
		r, err := env.anonCli.Do(req)
		if err != nil || r.StatusCode != http.StatusOK {
			t.Fatalf("bind alice device %s failed: status=%v err=%v", hwid, r, err)
		}
		_ = r.Body.Close()
	}

	// Bob gets explicit custom traffic (250GB) and custom device (5), plus 60GB used.
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, bob.ID), map[string]any{
		"traffic_limit_gb": 250,
		"device_limit":     5,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("customize bob (%d): %s", resp.StatusCode, string(raw))
	}
	_ = env.store.UpdateUserTrafficWithRaw(context.Background(), bob.ID, 0, 60*GiB, 0, 60*GiB)
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["bob_custom-in1"].Down = 60 * GiB
	env.mockXUI.mu.Unlock()

	// Dave has 40GB synced + 15GB UNSYNCED on in2 -> will exceed 50GB when lowered!
	_ = env.store.UpdateUserTrafficWithRaw(context.Background(), dave.ID, 0, 40*GiB, 0, 40*GiB)
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["dave_over-in1"].Down = 40 * GiB
	env.mockXUI.clients["dave_over-in2"].Down = 15 * GiB
	env.mockXUI.mu.Unlock()

	// Eve is manually disabled
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, eve.ID), map[string]any{
		"status": model.UserStatusDisabled,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable eve (%d): %s", resp.StatusCode, string(raw))
	}

	// Frank is expired (expires_at in the past)
	pastExp := start.Add(-48 * time.Hour)
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, frank.ID), map[string]any{
		"status":     model.UserStatusExpired,
		"expires_at": pastExp,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expire frank (%d): %s", resp.StatusCode, string(raw))
	}

	// === Edit 1: Lower Plan A to 50GB, device_limit=1, valid_days=90, inbounds [1, 3] ===
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planA.ID), map[string]any{
		"name":             "主力套餐A",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"valid_days":       90,
		"device_limit":     1,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "In3-REALITY", PublicHost: "203.0.113.10", PublicPort: 443, Flow: "xtls-rprx-vision"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit 1 planA (%d): %s", resp.StatusCode, string(raw))
	}

	ctx := context.Background()
	alice1, _ := env.store.GetUserByID(ctx, alice.ID)
	bob1, _ := env.store.GetUserByID(ctx, bob.ID)
	carol1, _ := env.store.GetUserByID(ctx, carol.ID)
	dave1, _ := env.store.GetUserByID(ctx, dave.ID)
	eve1, _ := env.store.GetUserByID(ctx, eve.ID)
	frank1, _ := env.store.GetUserByID(ctx, frank.ID)
	otherB1, _ := env.store.GetUserByID(ctx, otherB.ID)
	unbound1, _ := env.store.GetUserByID(ctx, unbound.ID)

	// Alice: inherited limits updated (50GB, 1 dev), expiry/credentials/devices preserved!
	if alice1.TrafficLimitBytes != 50*GiB || alice1.DeviceLimit != 1 || alice1.Status != model.UserStatusActive {
		t.Fatalf("alice inherited sync mismatch: %+v", alice1)
	}
	if !alice1.ExpiresAt.Equal(*alice.ExpiresAt) || alice1.SubToken != alice.SubToken || alice1.ClientUUID != alice.ClientUUID {
		t.Fatalf("alice expiry or credentials unexpectedly modified!")
	}
	aliceDevs, _ := env.store.ListUserDevices(ctx, alice.ID)
	if len(aliceDevs) != 2 {
		t.Fatalf("alice existing 2 bound devices must be preserved when device_limit lowered to 1, got %d", len(aliceDevs))
	}
	// Already-bound HWID still works; 3rd NEW HWID rejected (403)!
	reqExisting, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+alice.SubToken, nil)
	reqExisting.Header.Set("X-HWID", "ALICE-DEV-1")
	rEx, _ := env.anonCli.Do(reqExisting)
	_ = rEx.Body.Close()
	if rEx.StatusCode != http.StatusOK {
		t.Fatalf("existing bound HWID should still succeed after device_limit downshift, got %d", rEx.StatusCode)
	}
	reqNew3, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+alice.SubToken, nil)
	reqNew3.Header.Set("X-HWID", "ALICE-DEV-3-NEW")
	rNew3, _ := env.anonCli.Do(reqNew3)
	_ = rNew3.Body.Close()
	if rNew3.StatusCode != http.StatusForbidden {
		t.Fatalf("new 3rd HWID must be blocked when device_limit lowered to 1, got %d", rNew3.StatusCode)
	}

	// Bob: explicit custom 250GB & 5 devices preserved, stays active!
	if bob1.TrafficLimitBytes != 250*GiB || bob1.DeviceLimit != 5 || bob1.Status != model.UserStatusActive {
		t.Fatalf("bob custom limits not preserved: %+v", bob1)
	}

	// Carol: legacy custom 80GB & 2 devices preserved!
	if carol1.TrafficLimitBytes != 80*GiB || carol1.DeviceLimit != 2 {
		t.Fatalf("carol legacy custom limits not preserved: %+v", carol1)
	}

	// Dave: settled 40+15=55GB >= 50GB -> traffic_exceeded & disabled in 3x-ui on BOTH in1 and newly added in3!
	if dave1.TrafficUsedBytes != 55*GiB || dave1.Status != model.UserStatusTrafficExceeded || dave1.RawTrafficDownBytes != 40*GiB {
		t.Fatalf("dave over-quota sync mismatch: used=%d rawDown=%d status=%s", dave1.TrafficUsedBytes, dave1.RawTrafficDownBytes, dave1.Status)
	}

	// Eve & Frank: MUST stay disabled & expired, never recovered!
	if eve1.Status != model.UserStatusDisabled || frank1.Status != model.UserStatusExpired {
		t.Fatalf("disabled/expired status changed! eve=%s frank=%s", eve1.Status, frank1.Status)
	}
	if !frank1.ExpiresAt.Equal(pastExp) {
		t.Fatalf("frank expiry must not be extended by valid_days=90! got %v", frank1.ExpiresAt)
	}

	// Isolation: otherB & unbound strictly untouched!
	if otherB1.TrafficLimitBytes != 200*GiB || otherB1.DeviceLimit != 4 || unbound1.TrafficLimitBytes != 100*GiB || unbound1.DeviceLimit != 3 {
		t.Fatalf("other plan or unbound user was polluted! otherB=%+v unbound=%+v", otherB1, unbound1)
	}

	// Verify 3x-ui client states across all users!
	env.mockXUI.mu.Lock()
	for _, uname := range []string{"alice_inh", "bob_custom", "carol_legacy", "dave_over", "eve_dis", "frank_exp"} {
		if _, hasIn2 := env.mockXUI.clients[uname+"-in2"]; hasIn2 {
			env.mockXUI.mu.Unlock()
			t.Fatalf("%s-in2 was NOT revoked from 3x-ui!", uname)
		}
		if _, hasIn3 := env.mockXUI.clients[uname+"-in3"]; !hasIn3 {
			env.mockXUI.mu.Unlock()
			t.Fatalf("%s-in3 was NOT provisioned in 3x-ui!", uname)
		}
	}
	if env.mockXUI.clients["alice_inh-in1"].LimitIP != 1 || env.mockXUI.clients["alice_inh-in3"].LimitIP != 1 || !env.mockXUI.clients["alice_inh-in3"].Enable {
		env.mockXUI.mu.Unlock()
		t.Fatalf("alice 3x-ui client state mismatch: in1=%+v in3=%+v", env.mockXUI.clients["alice_inh-in1"], env.mockXUI.clients["alice_inh-in3"])
	}
	if env.mockXUI.clients["bob_custom-in3"].LimitIP != 5 || !env.mockXUI.clients["bob_custom-in3"].Enable {
		env.mockXUI.mu.Unlock()
		t.Fatalf("bob custom limitIp not preserved on new inbound: %+v", env.mockXUI.clients["bob_custom-in3"])
	}
	for _, disabledName := range []string{"dave_over", "eve_dis", "frank_exp"} {
		if env.mockXUI.clients[disabledName+"-in1"].Enable || env.mockXUI.clients[disabledName+"-in3"].Enable {
			env.mockXUI.mu.Unlock()
			t.Fatalf("inactive user %s has enabled 3x-ui client! in1=%+v in3=%+v", disabledName, env.mockXUI.clients[disabledName+"-in1"], env.mockXUI.clients[disabledName+"-in3"])
		}
	}
	if _, leaked := env.mockXUI.clients["other_b-in3"]; leaked {
		env.mockXUI.mu.Unlock()
		t.Fatalf("other plan user received planA's inbound 3!")
	}
	env.mockXUI.mu.Unlock()

	// === Edit 2 & 3: Raise Plan A 50GB -> 80GB -> 300GB (verifying Carol's 80GB legacy custom survives 80GB->300GB, Dave recovers, Eve & Frank STAY inactive!) ===
	for _, nextGB := range []float64{80, 300} {
		resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planA.ID), map[string]any{
			"name":             "主力套餐A",
			"traffic_limit_gb": nextGB,
			"traffic_rate":     1.0,
			"valid_days":       365,
			"device_limit":     2,
			"reset_cycle":      model.ResetCycleMonthly,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("edit planA to %.0fGB (%d): %s", nextGB, resp.StatusCode, string(raw))
		}
	}
	alice3, _ := env.store.GetUserByID(ctx, alice.ID)
	carol3, _ := env.store.GetUserByID(ctx, carol.ID)
	dave3, _ := env.store.GetUserByID(ctx, dave.ID)
	eve3, _ := env.store.GetUserByID(ctx, eve.ID)
	frank3, _ := env.store.GetUserByID(ctx, frank.ID)

	if alice3.TrafficLimitBytes != 300*GiB || alice3.DeviceLimit != 2 {
		t.Fatalf("alice expected 300GB/2dev, got %+v", alice3)
	}
	if carol3.TrafficLimitBytes != 80*GiB || carol3.DeviceLimit != 2 {
		t.Fatalf("carol legacy custom 80GB MUST survive plan passing through 80GB->300GB, got %+v", carol3)
	}
	if dave3.Status != model.UserStatusActive || dave3.TrafficLimitBytes != 300*GiB {
		t.Fatalf("dave expected recovered to active at 300GB, got %+v", dave3)
	}
	if eve3.Status != model.UserStatusDisabled || frank3.Status != model.UserStatusExpired {
		t.Fatalf("CRITICAL: eve or frank accidentally recovered! eve=%s frank=%s", eve3.Status, frank3.Status)
	}
	env.mockXUI.mu.Lock()
	if !env.mockXUI.clients["dave_over-in1"].Enable || !env.mockXUI.clients["dave_over-in3"].Enable {
		env.mockXUI.mu.Unlock()
		t.Fatalf("dave must be re-enabled in 3x-ui after quota raised")
	}
	if env.mockXUI.clients["eve_dis-in1"].Enable || env.mockXUI.clients["frank_exp-in1"].Enable {
		env.mockXUI.mu.Unlock()
		t.Fatalf("eve/frank must remain disabled in 3x-ui!")
	}
	env.mockXUI.mu.Unlock()
}

// 3. Reset cycle transitions: recomputed from now on cycle change, untouched when unchanged,
// NEVER immediately zeroing traffic or extending expiry.
func TestPlanSync_ResetCycleTransitionsNoImmediateClearOrFreeExtension(t *testing.T) {
	start := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const MB int64 = 1024 * 1024

	plan := env.createPlan(map[string]any{
		"name":             "周期测试套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}},
	})
	u, _ := env.registerMember(plan.ID, "cycle_u")
	origExp := *u.ExpiresAt
	origReset := *u.NextResetAt

	// Seed 25MB synced traffic and advance clock 10 days (June 25)
	_ = env.store.UpdateUserTrafficWithRaw(context.Background(), u.ID, 5*MB, 20*MB, 5*MB, 20*MB)
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cycle_u-in1"].Up = 5 * MB
	env.mockXUI.clients["cycle_u-in1"].Down = 20 * MB
	env.mockXUI.mu.Unlock()

	t1 := start.Add(10 * 24 * time.Hour) // 2026-06-25
	env.setClock(t1)
	env.reloginAdmin()

	// 3a. Edit description ONLY (reset_cycle unchanged) -> next_reset_at MUST stay origReset!
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "周期测试套餐",
		"description":      "仅修改说明",
		"traffic_limit_gb": 100,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit desc (%d): %s", resp.StatusCode, string(raw))
	}
	u1, _ := env.store.GetUserByID(context.Background(), u.ID)
	if !u1.NextResetAt.Equal(origReset) || !u1.ExpiresAt.Equal(origExp) || u1.TrafficUsedBytes != 25*MB {
		t.Fatalf("unchanged reset_cycle altered schedule/expiry/traffic: %+v", u1)
	}

	// 3b. Switch every_30d -> monthly on June 25 -> next_reset_at = 2026-07-01 00:00 UTC, NO immediate zeroing, NO expiry extension!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "周期测试套餐",
		"traffic_limit_gb": 100,
		"valid_days":       60,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleMonthly,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch to monthly (%d): %s", resp.StatusCode, string(raw))
	}
	wantMonthly := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	u2, _ := env.store.GetUserByID(context.Background(), u.ID)
	if u2.NextResetAt == nil || !u2.NextResetAt.Equal(wantMonthly) || !u2.ExpiresAt.Equal(origExp) || u2.TrafficUsedBytes != 25*MB {
		t.Fatalf("monthly transition mismatch: nextReset=%v exp=%v used=%d", u2.NextResetAt, u2.ExpiresAt, u2.TrafficUsedBytes)
	}
	// Immediate SyncOnce at t1+1m MUST NOT clear traffic!
	if _, err := env.syncer.SyncOnce(context.Background(), t1.Add(time.Minute)); err != nil {
		t.Fatalf("sync after monthly switch: %v", err)
	}
	u2Sync, _ := env.store.GetUserByID(context.Background(), u.ID)
	if u2Sync.TrafficUsedBytes != 25*MB {
		t.Fatalf("changing reset_cycle immediately cleared traffic! got %d", u2Sync.TrafficUsedBytes)
	}

	// 3c. Switch monthly -> none -> next_reset_at = nil, traffic kept, SyncOnce on July 2 does NOT clear!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "周期测试套餐",
		"traffic_limit_gb": 100,
		"valid_days":       60,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleNone,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch to none (%d): %s", resp.StatusCode, string(raw))
	}
	u3, _ := env.store.GetUserByID(context.Background(), u.ID)
	if u3.NextResetAt != nil || u3.TrafficUsedBytes != 25*MB || !u3.ExpiresAt.Equal(origExp) {
		t.Fatalf("none transition mismatch: %+v", u3)
	}
	tJuly2 := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)
	if _, err := env.syncer.SyncOnce(context.Background(), tJuly2); err != nil {
		t.Fatalf("sync on July 2 under none: %v", err)
	}
	u3Sync, _ := env.store.GetUserByID(context.Background(), u.ID)
	if u3Sync.TrafficUsedBytes != 25*MB {
		t.Fatalf("reset_cycle=none unexpectedly cleared traffic on July 2!")
	}

	// 3d. Switch none -> every_30d on July 2 -> next_reset_at = July 2 + 30d (Aug 1), traffic NOT zeroed immediately!
	env.setClock(tJuly2)
	env.reloginAdmin()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "周期测试套餐",
		"traffic_limit_gb": 100,
		"valid_days":       60,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch none->every_30d (%d): %s", resp.StatusCode, string(raw))
	}
	u4, _ := env.store.GetUserByID(context.Background(), u.ID)
	wantEvery30 := tJuly2.Add(30 * 24 * time.Hour)
	if u4.NextResetAt == nil || !u4.NextResetAt.Equal(wantEvery30) || u4.TrafficUsedBytes != 25*MB || !u4.ExpiresAt.Equal(origExp) {
		t.Fatalf("none->every_30d mismatch: nextReset=%v exp=%v used=%d", u4.NextResetAt, u4.ExpiresAt, u4.TrafficUsedBytes)
	}
}

// 4. Same-ID multi-CF endpoints dedup, pure CF IP swap (zero recreate/reset), unsynced settlement on rate/inbound edit,
// pre-existing inbound counter absorption, and legacy partial edit preservation.
func TestPlanSync_MultiCFDedupPureIPSwapAndRateInboundSettlement(t *testing.T) {
	start := time.Date(2026, 10, 20, 8, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const MB int64 = 1024 * 1024

	plan := env.createPlan(map[string]any{
		"name":             "多CF入口套餐",
		"traffic_limit_gb": 200,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "gRPC-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 1, Remark: "gRPC-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 2, Remark: "WS-01", PublicHost: "198.51.100.10", PublicPort: 443, SNI: "ws.example.com", TLSOverride: "tls"},
			{InboundID: 2, Remark: "WS-02", PublicHost: "198.51.100.11", PublicPort: 443, SNI: "ws.example.com", TLSOverride: "tls"},
		},
	})
	u, _ := env.registerMember(plan.ID, "cf_multi")

	// Accumulate 10MB synced on in1 + 10MB synced on in2 at 1.5x -> billed = 30MB, raw = 20MB
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cf_multi-in1"].Down = 10 * MB
	env.mockXUI.clients["cf_multi-in2"].Down = 10 * MB
	env.mockXUI.mu.Unlock()
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(time.Minute)); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Step A: Pure CF IP swap + remove 1 duplicate row of in2 (in2 still bound!) -> one read-only publication check!
	env.mockXUI.resetCallCounters()
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "多CF入口套餐",
		"traffic_limit_gb": 200,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "gRPC-NewIP", PublicHost: "198.51.100.99", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 2, Remark: "WS-OnlyOne", PublicHost: "198.51.100.22", PublicPort: 443, SNI: "ws.example.com", TLSOverride: "tls"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pure IP swap (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if env.mockXUI.listCalls != 1 || len(env.mockXUI.addCalls) != 0 || len(env.mockXUI.updateCalls) != 0 ||
		len(env.mockXUI.deleteCalls) != 0 || len(env.mockXUI.resetCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("validate the changed mappings with one list and zero 3x-ui mutations list=%d add=%v upd=%v del=%v rst=%v",
			env.mockXUI.listCalls, env.mockXUI.addCalls, env.mockXUI.updateCalls, env.mockXUI.deleteCalls, env.mockXUI.resetCalls)
	}
	env.mockXUI.mu.Unlock()
	// Subscription immediately serves new CF IP!
	subResp, err := env.anonCli.Get(env.portalTS.URL + "/sub/" + u.SubToken + "?format=v2ray")
	if err != nil {
		t.Fatalf("fetch sub: %v", err)
	}
	subRaw, _ := io.ReadAll(subResp.Body)
	_ = subResp.Body.Close()
	decSub, _ := base64.StdEncoding.DecodeString(string(subRaw))
	if !strings.Contains(string(decSub), "198.51.100.99") || strings.Contains(string(decSub), "198.51.100.1:") {
		t.Fatalf("subscription did not reflect new CF IP:\n%s", string(decSub))
	}

	// Step B: Unsynced traffic accrues (+4MB on in1 -> 14MB, +6MB on in2 -> 16MB; total unsynced = +10MB at 1.5x = +15MB -> billed=45MB).
	// Also seed pre-existing stale counter 25MB on cf_multi-in3!
	// Edit plan: replace in2 with in3 (bound 3 times for multi-address!) AND raise rate 1.5x -> 2.0x.
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cf_multi-in1"].Down = 14 * MB
	env.mockXUI.clients["cf_multi-in2"].Down = 16 * MB
	env.mockXUI.clients["cf_multi-in3"] = &psClient{InboundID: 3, Email: "cf_multi-in3", UUID: u.ClientUUID, Enable: true, LimitIP: 3, Down: 25 * MB}
	env.mockXUI.mu.Unlock()
	env.mockXUI.resetCallCounters()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "多CF入口套餐",
		"traffic_limit_gb": 200,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "gRPC-A", PublicHost: "198.51.100.99", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "REALITY-A", PublicHost: "203.0.113.10", PublicPort: 443, Flow: "xtls-rprx-vision"},
			{InboundID: 3, Remark: "REALITY-B", PublicHost: "203.0.113.11", PublicPort: 443, Flow: "xtls-rprx-vision"},
			{InboundID: 3, Remark: "REALITY-C", PublicHost: "203.0.113.12", PublicPort: 443},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rate+inbound edit (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if len(env.mockXUI.deleteCalls) != 1 || env.mockXUI.deleteCalls[0] != "cf_multi-in2" {
		env.mockXUI.mu.Unlock()
		t.Fatalf("expected 1 delete call for in2, got %v", env.mockXUI.deleteCalls)
	}
	// in3 already existed so updated ONCE (NOT 3 times!); in1 untouched!
	if len(env.mockXUI.addCalls) != 0 || len(env.mockXUI.updateCalls) != 1 || env.mockXUI.updateCalls[0] != "cf_multi-in3" {
		env.mockXUI.mu.Unlock()
		t.Fatalf("expected 1 deduplicated update on in3 and 0 on in1, got add=%v upd=%v", env.mockXUI.addCalls, env.mockXUI.updateCalls)
	}
	env.mockXUI.mu.Unlock()

	uB, _ := env.store.GetUserByID(context.Background(), u.ID)
	// Settled: 30MB + 10MB*1.5 = 45MB; fresh baseline across [in1=14MB, in3=25MB] = 39MB!
	if uB.TrafficUsedBytes != 45*MB || uB.RawTrafficDownBytes != 39*MB {
		t.Fatalf("settlement/baseline mismatch: used=%d rawDown=%d (want 45MB / 39MB)", uB.TrafficUsedBytes, uB.RawTrafficDownBytes)
	}

	// New traffic: +2MB on in1 (16MB), +3MB on in3 (28MB) -> delta = +5MB @ 2.0x = +10MB -> total = 55MB!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cf_multi-in1"].Down = 16 * MB
	env.mockXUI.clients["cf_multi-in3"].Down = 28 * MB
	env.mockXUI.mu.Unlock()
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(2*time.Minute)); err != nil {
		t.Fatalf("sync after rate+inbound edit: %v", err)
	}
	uB2, _ := env.store.GetUserByID(context.Background(), u.ID)
	if uB2.TrafficUsedBytes != 55*MB || uB2.RawTrafficDownBytes != 44*MB {
		t.Fatalf("post-edit incremental billing mismatch: used=%d rawDown=%d (want 55MB / 44MB)", uB2.TrafficUsedBytes, uB2.RawTrafficDownBytes)
	}

	// Step C: Rate-only change 2.0x -> 3.0x with +4MB unsynced -> settled at 2.0x (+8MB -> 63MB), 0 3x-ui writes!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cf_multi-in1"].Down = 20 * MB // +4MB unsynced
	env.mockXUI.mu.Unlock()
	env.mockXUI.resetCallCounters()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "多CF入口套餐",
		"traffic_limit_gb": 200,
		"traffic_rate":     3.0,
		"valid_days":       30,
		"device_limit":     3,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rate-only edit (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if len(env.mockXUI.addCalls)+len(env.mockXUI.updateCalls)+len(env.mockXUI.deleteCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("rate-only edit must make 0 3x-ui writes!")
	}
	env.mockXUI.mu.Unlock()

	uC, _ := env.store.GetUserByID(context.Background(), u.ID)
	if uC.TrafficUsedBytes != 63*MB || uC.RawTrafficDownBytes != 48*MB {
		t.Fatalf("rate-only settlement mismatch: used=%d rawDown=%d (want 63MB / 48MB)", uC.TrafficUsedBytes, uC.RawTrafficDownBytes)
	}
	// Verify omitted inbound_bindings and reset_cycle were preserved!
	planC, _ := env.store.GetPlan(context.Background(), plan.ID)
	if len(planC.InboundBindings) != 4 || planC.ResetCycle != model.ResetCycleMonthly {
		t.Fatalf("legacy partial edit clobbered omitted fields: %+v", planC)
	}

	// Subsequent +2MB billed at 3.0x (+6MB -> 69MB)
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cf_multi-in3"].Down = 30 * MB
	env.mockXUI.mu.Unlock()
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(3*time.Minute)); err != nil {
		t.Fatalf("sync at 3.0x: %v", err)
	}
	uC2, _ := env.store.GetUserByID(context.Background(), u.ID)
	if uC2.TrafficUsedBytes != 69*MB {
		t.Fatalf("expected 69MB at 3.0x, got %d", uC2.TrafficUsedBytes)
	}
}

// 5. Partial failure recovery, split-window SyncOnce & subscription consistency, retry idempotency, and rollback.
func TestPlanSync_PartialFailureRecoveryRetryRollbackAndIdempotency(t *testing.T) {
	start := time.Date(2026, 10, 25, 8, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const MB int64 = 1024 * 1024

	plan := env.createPlan(map[string]any{
		"name":             "恢复重试套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 2, Remark: "In2", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"},
		},
	})

	alice, _ := env.registerMember(plan.ID, "r_alice")
	bob, _ := env.registerMember(plan.ID, "r_bob")
	charlie, _ := env.registerMember(plan.ID, "r_charlie")

	// Pre-flight check: adding nonexistent inbound #99 MUST fail with 400 and ZERO writes!
	env.mockXUI.resetCallCounters()
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), map[string]any{
		"name":             "恢复重试套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1"},
			{InboundID: 99, Remark: "Missing"},
		},
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "#99") {
		t.Fatalf("missing inbound #99 expected 400 mentioning #99, got (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if len(env.mockXUI.addCalls)+len(env.mockXUI.deleteCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("pre-flight missing inbound must make 0 mutations!")
	}
	env.mockXUI.mu.Unlock()

	// Seed unsynced traffic for all 3 users at 1.0x: each has 5MB on in1 + 5MB on in2 = 10MB
	env.mockXUI.mu.Lock()
	for _, uname := range []string{"r_alice", "r_bob", "r_charlie"} {
		env.mockXUI.clients[uname+"-in1"].Down = 5 * MB
		env.mockXUI.clients[uname+"-in2"].Down = 5 * MB
	}
	// Inject failure on r_bob-in3 AddClient!
	env.mockXUI.failAddEmail["r_bob-in3"] = true
	env.mockXUI.mu.Unlock()

	targetPayload := map[string]any{
		"name":             "恢复重试套餐-新版",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1-New", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "In3-New", PublicHost: "203.0.113.10", PublicPort: 443},
		},
	}

	// Attempt 1: alice succeeds, bob fails on in3 -> MUST return 502 partial_failure, NOT 200!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("partial failure MUST return 502 (never fake 200!), got (%d): %s", resp.StatusCode, string(raw))
	}
	var errBody struct {
		Error string `json:"error"`
		Sync  struct {
			Status        string `json:"status"`
			Retryable     bool   `json:"retryable"`
			AffectedUsers int    `json:"affected_users"`
			SyncedUsers   int    `json:"synced_users"`
			FailedUsers   int    `json:"failed_users"`
			PendingUsers  int    `json:"pending_users"`
			Failures      []struct {
				Username string `json:"username"`
				Error    string `json:"error"`
			} `json:"failures"`
		} `json:"sync"`
	}
	if err := json.Unmarshal(raw, &errBody); err != nil {
		t.Fatalf("decode partial failure body: %v (%s)", err, string(raw))
	}
	if errBody.Sync.Status != "partial_failure" || !errBody.Sync.Retryable ||
		errBody.Sync.SyncedUsers != 1 || errBody.Sync.FailedUsers != 1 || errBody.Sync.PendingUsers != 1 ||
		len(errBody.Sync.Failures) != 1 || errBody.Sync.Failures[0].Username != "r_bob" {
		t.Fatalf("unexpected partial failure payload: %+v", errBody)
	}

	// Verify plans table NOT falsely committed to new name/rate/inbounds!
	planMid, _ := env.store.GetPlan(context.Background(), plan.ID)
	if planMid.Name != "恢复重试套餐" || planMid.TrafficRate != 1.0 {
		t.Fatalf("plans table must not be committed while partial failure exists: %+v", planMid)
	}
	// Verify bob-in2 was NOT deleted when bob-in3 add failed!
	env.mockXUI.mu.Lock()
	if _, ok := env.mockXUI.clients["r_bob-in2"]; !ok {
		env.mockXUI.mu.Unlock()
		t.Fatalf("r_bob-in2 must not be deleted before r_bob-in3 add succeeded!")
	}
	env.mockXUI.mu.Unlock()

	// Mid-failure consistency:
	// 1. Preview warns about incomplete pending sync
	respPrev, rawPrev := doJSONReq(t, env.adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/plans/%d/preview", env.portalTS.URL, plan.ID), targetPayload)
	if respPrev.StatusCode != http.StatusOK || !strings.Contains(string(rawPrev), "未完成的同步记录") {
		t.Fatalf("preview during partial failure should warn about pending sync, got (%d): %s", respPrev.StatusCode, string(rawPrev))
	}
	// 2. Subscriptions match each user's actual 3x-ui clients: alice gets In3-New, bob gets In2!
	subA, _ := env.anonCli.Get(env.portalTS.URL + "/sub/" + alice.SubToken + "?format=v2ray")
	bodyA, _ := io.ReadAll(subA.Body)
	_ = subA.Body.Close()
	decA, _ := base64.StdEncoding.DecodeString(string(bodyA))
	subB, _ := env.anonCli.Get(env.portalTS.URL + "/sub/" + bob.SubToken + "?format=v2ray")
	bodyB, _ := io.ReadAll(subB.Body)
	_ = subB.Body.Close()
	decB, _ := base64.StdEncoding.DecodeString(string(bodyB))
	if !strings.Contains(string(decA), "In3-New") || strings.Contains(string(decA), "In2") {
		t.Fatalf("alice sub during partial failure mismatch:\n%s", string(decA))
	}
	if !strings.Contains(string(decB), "In2") || strings.Contains(string(decB), "In3-New") {
		t.Fatalf("bob sub during partial failure mismatch:\n%s", string(decB))
	}

	// 3. Live traffic accrues during partial-failure window AND SyncOnce runs!
	// alice (+2MB on in1, +3MB on in3 -> +5MB @ 2.0x = +10MB -> 20MB total)
	// bob (+2MB on in1, +2MB on in2 -> total raw=14MB @ 1.0x = 14MB total)
	// charlie (+1MB on in1 -> total raw=11MB @ 1.0x = 11MB total)
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["r_alice-in1"].Down += 2 * MB
	env.mockXUI.clients["r_alice-in3"].Down += 3 * MB
	env.mockXUI.clients["r_bob-in1"].Down += 2 * MB
	env.mockXUI.clients["r_bob-in2"].Down += 2 * MB
	env.mockXUI.clients["r_charlie-in1"].Down += 1 * MB
	env.mockXUI.mu.Unlock()

	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(time.Minute)); err != nil {
		t.Fatalf("SyncOnce during partial failure: %v", err)
	}
	aliceMid, _ := env.store.GetUserByID(context.Background(), alice.ID)
	bobMid, _ := env.store.GetUserByID(context.Background(), bob.ID)
	charlieMid, _ := env.store.GetUserByID(context.Background(), charlie.ID)
	if aliceMid.TrafficUsedBytes != 20*MB || bobMid.TrafficUsedBytes != 14*MB || charlieMid.TrafficUsedBytes != 11*MB {
		t.Fatalf("split-window SyncOnce billing mismatch: alice=%d bob=%d charlie=%d (want 20/14/11 MB)",
			aliceMid.TrafficUsedBytes, bobMid.TrafficUsedBytes, charlieMid.TrafficUsedBytes)
	}

	// Attempt 2 (Retry): clear injected failure, add +1MB unsynced for bob on in2, retry exact same PUT!
	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["r_bob-in3"] = false
	env.mockXUI.clients["r_bob-in2"].Down += 1 * MB // unsynced before retry -> must settle at 1.0x -> bob=15MB!
	env.mockXUI.mu.Unlock()
	env.mockXUI.resetCallCounters()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry PUT failed (%d): %s", resp.StatusCode, string(raw))
	}

	// Verify alice was SKIPPED on retry (0 3x-ui calls for r_alice!), bob & charlie completed cleanly!
	env.mockXUI.mu.Lock()
	for _, call := range append(append(append([]string{}, env.mockXUI.addCalls...), env.mockXUI.updateCalls...), env.mockXUI.deleteCalls...) {
		if strings.HasPrefix(call, "r_alice-") {
			env.mockXUI.mu.Unlock()
			t.Fatalf("retry redundantly mutated already-synced r_alice: %s", call)
		}
	}
	env.mockXUI.mu.Unlock()

	aliceDone, _ := env.store.GetUserByID(context.Background(), alice.ID)
	bobDone, _ := env.store.GetUserByID(context.Background(), bob.ID)
	charlieDone, _ := env.store.GetUserByID(context.Background(), charlie.ID)
	if aliceDone.TrafficUsedBytes != 20*MB || bobDone.TrafficUsedBytes != 15*MB || charlieDone.TrafficUsedBytes != 11*MB {
		t.Fatalf("post-retry billing mismatch: alice=%d bob=%d charlie=%d (want 20/15/11 MB)",
			aliceDone.TrafficUsedBytes, bobDone.TrafficUsedBytes, charlieDone.TrafficUsedBytes)
	}
	planDone, _ := env.store.GetPlan(context.Background(), plan.ID)
	pendingAfter, _ := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if planDone.Name != "恢复重试套餐-新版" || planDone.TrafficRate != 2.0 || pendingAfter != nil {
		t.Fatalf("plan or sync checkpoint not finalized: plan=%+v pending=%+v", planDone, pendingAfter)
	}

	// Idempotent repeat PUT of exact same target -> 200 OK with one read-only publication check!
	env.mockXUI.resetCallCounters()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent repeat PUT failed (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if env.mockXUI.listCalls != 0 || len(env.mockXUI.addCalls)+len(env.mockXUI.updateCalls)+len(env.mockXUI.deleteCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("idempotent repeat PUT should make 0 3x-ui calls!")
	}
	env.mockXUI.mu.Unlock()

	// Rollback recovery test: start new edit adding in2 (inject fail on r_bob-in2), then submit previous targetPayload to roll back alice!
	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["r_bob-in2"] = true
	env.mockXUI.mu.Unlock()
	v3Payload := map[string]any{
		"name":             "恢复重试套餐-V3",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1-New", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 2, Remark: "In2-Back", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "In3-New", PublicHost: "203.0.113.10", PublicPort: 443},
		},
	}
	resp, _ = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), v3Payload)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on V3 partial failure, got %d", resp.StatusCode)
	}
	// Now admin rolls back by submitting targetPayload (even while r_bob-in2 would fail; bob is skipped because bob is already on targetPayload!)
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rollback PUT failed (%d): %s", resp.StatusCode, string(raw))
	}
	pendingRollback, _ := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if pendingRollback != nil {
		t.Fatalf("expected checkpoint cleared after rollback, got %+v", pendingRollback)
	}
	env.mockXUI.mu.Lock()
	if _, hasIn2 := env.mockXUI.clients["r_alice-in2"]; hasIn2 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("r_alice-in2 must be removed on rollback!")
	}
	env.mockXUI.mu.Unlock()
}

// 6. Save-as-new-plan (POST) strict zero impact on existing plan/users, plus single-member plan switch non-regression.
func TestPlanSync_SaveAsNewPlanZeroImpactAndSingleMemberSwitchNoRegression(t *testing.T) {
	start := time.Date(2026, 10, 28, 8, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const MB int64 = 1024 * 1024
	const GiB int64 = 1024 * MB

	origPlan := env.createPlan(map[string]any{
		"name":             "原套餐V1",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
		},
	})
	alice, _ := env.registerMember(origPlan.ID, "saveas_alice")
	bob, _ := env.registerMember(origPlan.ID, "saveas_bob")

	// Seed unsynced traffic on alice
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["saveas_alice-in1"].Down = 10 * MB
	env.mockXUI.mu.Unlock()
	env.mockXUI.resetCallCounters()

	// 6a. Save-as-new with duplicate name -> 409 Conflict, ZERO side effects!
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/plans", map[string]any{
		"id":               origPlan.ID, // ignored by POST
		"name":             "原套餐V1",
		"traffic_limit_gb": 10,
		"traffic_rate":     3.0,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("save-as-new duplicate name expected 409, got (%d): %s", resp.StatusCode, string(raw))
	}

	// 6b. Save-as-new with NEW name (even cloning original id field!) -> 201 Created, one read-only publication check, origPlan & users untouched!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/plans", map[string]any{
		"id":               origPlan.ID, // must NEVER overwrite origPlan!
		"name":             "另存新套餐V2",
		"traffic_limit_gb": 20,
		"traffic_rate":     2.5,
		"valid_days":       90,
		"device_limit":     1,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 2, Remark: "In2-Only", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "In3-Only", PublicHost: "203.0.113.10", PublicPort: 443},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("save-as-new failed (%d): %s", resp.StatusCode, string(raw))
	}
	var newPlanResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &newPlanResp)
	if newPlanResp.Plan.ID == origPlan.ID || newPlanResp.Plan.ID <= 0 {
		t.Fatalf("save-as-new must create a new plan ID, got %d vs orig %d", newPlanResp.Plan.ID, origPlan.ID)
	}

	env.mockXUI.mu.Lock()
	if env.mockXUI.listCalls != 1 || len(env.mockXUI.addCalls)+len(env.mockXUI.updateCalls)+len(env.mockXUI.deleteCalls)+len(env.mockXUI.resetCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("validate the changed mappings with one list and zero 3x-ui mutations")
	}
	env.mockXUI.mu.Unlock()

	origReload, _ := env.store.GetPlan(context.Background(), origPlan.ID)
	aliceReload, _ := env.store.GetUserByID(context.Background(), alice.ID)
	bobReload, _ := env.store.GetUserByID(context.Background(), bob.ID)
	if origReload.TrafficLimitGB != 100 || origReload.TrafficRate != 1.5 || len(origReload.InboundBindings) != 1 {
		t.Fatalf("origPlan was altered by save-as-new: %+v", origReload)
	}
	if *aliceReload.PlanID != origPlan.ID || aliceReload.TrafficLimitBytes != 100*GiB || aliceReload.DeviceLimit != 3 ||
		*bobReload.PlanID != origPlan.ID || bobReload.TrafficLimitBytes != 100*GiB {
		t.Fatalf("original users were altered by save-as-new! alice=%+v bob=%+v", aliceReload, bobReload)
	}

	// 6c. Single-member switch via PUT /api/admin/users/{id}: switch alice to newPlanResp.Plan!
	// First give alice a custom traffic limit on origPlan, then switch to newPlan without override -> must inherit newPlan!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, alice.ID), map[string]any{
		"traffic_limit_gb": 500,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set custom limit on alice (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, alice.ID), map[string]any{
		"plan_id": newPlanResp.Plan.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("single-member plan switch (%d): %s", resp.StatusCode, string(raw))
	}
	aliceSwitched, _ := env.store.GetUserByID(context.Background(), alice.ID)
	// Settled 10MB @ 1.5x = 15MB; inherited newPlan's 20GB, 1 device, 90d expiry, inbounds [2, 3]; bob untouched on origPlan!
	if *aliceSwitched.PlanID != newPlanResp.Plan.ID || aliceSwitched.TrafficUsedBytes != 15*MB ||
		aliceSwitched.TrafficLimitBytes != 20*GiB || aliceSwitched.DeviceLimit != 1 {
		t.Fatalf("single-member switch semantics regressed: %+v", aliceSwitched)
	}
	wantExp90 := start.Add(90 * 24 * time.Hour)
	if aliceSwitched.ExpiresAt == nil || !aliceSwitched.ExpiresAt.Equal(wantExp90) {
		t.Fatalf("single-member switch expected 90d expiry %v, got %v", wantExp90, aliceSwitched.ExpiresAt)
	}
	// Now editing newPlan (20GB -> 40GB) MUST sync alice (override was cleared on plan switch!) and MUST NOT affect bob!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, newPlanResp.Plan.ID), map[string]any{
		"name":             "另存新套餐V2",
		"traffic_limit_gb": 40,
		"traffic_rate":     2.5,
		"valid_days":       90,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit newPlan (%d): %s", resp.StatusCode, string(raw))
	}
	aliceAfterNewEdit, _ := env.store.GetUserByID(context.Background(), alice.ID)
	bobAfterNewEdit, _ := env.store.GetUserByID(context.Background(), bob.ID)
	if aliceAfterNewEdit.TrafficLimitBytes != 40*GiB || aliceAfterNewEdit.DeviceLimit != 2 {
		t.Fatalf("alice should inherit newPlan updates after plan switch, got %+v", aliceAfterNewEdit)
	}
	if bobAfterNewEdit.TrafficLimitBytes != 100*GiB || *bobAfterNewEdit.PlanID != origPlan.ID {
		t.Fatalf("bob on origPlan must remain completely unaffected: %+v", bobAfterNewEdit)
	}
}

// 7. Concurrency storm under -race: simultaneous plan edits, previews, SyncOnce, member updates,
// new member registrations, and subscription fetches.
func TestPlanSync_ConcurrentStormUnderRace(t *testing.T) {
	start := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const MB int64 = 1024 * 1024

	plan := env.createPlan(map[string]any{
		"name":             "并发压测套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
		},
	})
	u1, _ := env.registerMember(plan.ID, "storm_u1")
	u2, _ := env.registerMember(plan.ID, "storm_u2")

	// Multi-use invite for concurrent registrations during plan edits
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     "STORM-REG-MULTI",
		"plan_id":  plan.ID,
		"max_uses": 20,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create multi invite (%d): %s", resp.StatusCode, string(raw))
	}

	// Obtain admin bearer token for concurrent goroutines (http.Client jar is safe, bearer avoids cookie races)
	loginResp, loginRaw := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/auth/login", map[string]any{
		"username": "admin", "password": "AdminPass123",
	})
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("admin login (%d): %s", loginResp.StatusCode, string(loginRaw))
	}
	var loginOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(loginRaw, &loginOut)
	adminBearer := loginOut.Token

	doBearer := func(method, url string, payload any) int {
		var rdr io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			rdr = strings.NewReader(string(b))
		}
		req, _ := http.NewRequest(method, url, rdr)
		req.Header.Set("Authorization", "Bearer "+adminBearer)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		r, err := env.anonCli.Do(req)
		if err != nil {
			t.Errorf("concurrent %s %s err: %v", method, url, err)
			return 0
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		return r.StatusCode
	}

	var badCount int32
	var wg sync.WaitGroup

	// 12 concurrent rounds of plan edits + previews + SyncOnce + user edits + sub pulls + registrations
	for round := 0; round < 12; round++ {
		rIdx := round
		env.mockXUI.mu.Lock()
		for _, cl := range env.mockXUI.clients {
			cl.Down += MB
		}
		env.mockXUI.mu.Unlock()

		bindings := []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
		}
		rate := 1.0
		limitGB := 100.0
		if rIdx%2 == 0 {
			bindings = append(bindings, model.PlanInboundBinding{InboundID: 2, Remark: "In2", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"})
			rate = 2.0
			limitGB = 150.0
		}
		editBody := map[string]any{
			"name":             "并发压测套餐",
			"traffic_limit_gb": limitGB,
			"traffic_rate":     rate,
			"valid_days":       30,
			"device_limit":     3,
			"reset_cycle":      model.ResetCycleMonthly,
			"inbound_bindings": bindings,
		}

		wg.Add(6)
		go func() {
			defer wg.Done()
			if st := doBearer(http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), editBody); st != http.StatusOK {
				atomic.AddInt32(&badCount, 1)
				t.Errorf("round %d PUT plan got %d", rIdx, st)
			}
		}()
		go func() {
			defer wg.Done()
			if st := doBearer(http.MethodPost, fmt.Sprintf("%s/api/admin/plans/%d/preview", env.portalTS.URL, plan.ID), editBody); st != http.StatusOK {
				atomic.AddInt32(&badCount, 1)
				t.Errorf("round %d preview plan got %d", rIdx, st)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := env.syncer.SyncOnce(context.Background(), env.nowFn()); err != nil {
				atomic.AddInt32(&badCount, 1)
				t.Errorf("round %d SyncOnce err: %v", rIdx, err)
			}
		}()
		go func() {
			defer wg.Done()
			if st := doBearer(http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, u2.ID), map[string]any{
				"device_limit": 4 + (rIdx % 2),
			}); st != http.StatusOK {
				atomic.AddInt32(&badCount, 1)
				t.Errorf("round %d PUT user got %d", rIdx, st)
			}
		}()
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+u1.SubToken+"?format=v2ray", nil)
			r, err := env.anonCli.Do(req)
			if err != nil {
				atomic.AddInt32(&badCount, 1)
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			if r.StatusCode != http.StatusOK {
				atomic.AddInt32(&badCount, 1)
				t.Errorf("round %d /sub got %d", rIdx, r.StatusCode)
			}
		}()
		go func() {
			defer wg.Done()
			body, _ := json.Marshal(map[string]any{
				"invite_code": "STORM-REG-MULTI",
				"username":    fmt.Sprintf("storm_new_%02d", rIdx),
				"password":    "MemberPass123",
			})
			req, _ := http.NewRequest(http.MethodPost, env.portalTS.URL+"/api/auth/register", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			r, err := env.anonCli.Do(req)
			if err != nil {
				atomic.AddInt32(&badCount, 1)
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			if r.StatusCode != http.StatusCreated {
				atomic.AddInt32(&badCount, 1)
				t.Errorf("round %d register got %d", rIdx, r.StatusCode)
			}
		}()
		wg.Wait()
	}

	if badCount != 0 {
		t.Fatalf("concurrent storm failed with %d bad responses/errors", badCount)
	}

	// Verify final consistency: EVERY bound user (including all 12 concurrently registered users!)
	// has exact 3x-ui clients matching the final committed plan!
	finalPlan, err := env.store.GetPlan(context.Background(), plan.ID)
	if err != nil {
		t.Fatalf("get final plan: %v", err)
	}
	boundUsers, err := env.store.ListUsersByPlanID(context.Background(), plan.ID)
	if err != nil || len(boundUsers) != 14 {
		t.Fatalf("expected 14 bound users (2 initial + 12 registered), got %d (err=%v)", len(boundUsers), err)
	}
	wantInbounds := make(map[int]bool)
	for _, b := range finalPlan.InboundBindings {
		wantInbounds[b.InboundID] = true
	}
	env.mockXUI.mu.Lock()
	for _, u := range boundUsers {
		for _, inID := range []int{1, 2} {
			email := xui.ClientEmailForInbound(u.XUIEmail, inID)
			_, exists := env.mockXUI.clients[email]
			if exists != wantInbounds[inID] {
				env.mockXUI.mu.Unlock()
				t.Fatalf("consistency drift after concurrent storm! user=%s inbound=%d exists=%v want=%v", u.Username, inID, exists, wantInbounds[inID])
			}
		}
	}
	env.mockXUI.mu.Unlock()

	// Verify SQLite integrity check passes
	rawDB, err := sql.Open("sqlite", env.cfg.DBPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer rawDB.Close()
	var integrity string
	if err := rawDB.QueryRow(`PRAGMA integrity_check;`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("sqlite integrity_check failed: %q (err=%v)", integrity, err)
	}
}

// 8. Additional edge cases: non-null empty JSON arrays on preview, unlimited(0GB)<->limited with custom 0GB,
// empty bindings <-> bound inbounds, Flow-only change, missing legacy retained client self-heal, and 3-way nested partial failure recovery.
func TestPlanSync_AdditionalEdgeCases_UnlimitedEmptyBindingsFlowSelfHealAnd3WayRecovery(t *testing.T) {
	start := time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC)
	env := newPSEnv(t, start)
	const MB int64 = 1024 * 1024
	const GiB int64 = 1024 * MB
	ctx := context.Background()

	// 8a. 0-binding unlimited plan: preview returns non-null [] arrays; editing local fields succeeds even when 3x-ui is down!
	planEmpty := env.createPlan(map[string]any{
		"name":             "无入站不限套餐",
		"traffic_limit_gb": 0,
		"traffic_rate":     1.0,
		"valid_days":       0,
		"device_limit":     0,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{},
	})
	uInh, _ := env.registerMember(planEmpty.ID, "edge_inh")
	uCustomUnlim, _ := env.registerMember(planEmpty.ID, "edge_unlim")

	// Pin uCustomUnlim to explicit custom 0 GB & custom 0 devices (matching current plan default requires explicit custom_* flags)
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, uCustomUnlim.ID), map[string]any{
		"traffic_limit_gb":     0,
		"device_limit":         0,
		"custom_traffic_limit": true,
		"custom_device_limit":  true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pin custom unlimited (%d): %s", resp.StatusCode, string(raw))
	}

	// No-op preview on 0-binding plan with bound users: empty inbound diffs serialize as [], warnings mentions no inbounds
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/plans/%d/preview", env.portalTS.URL, planEmpty.ID), map[string]any{
		"name":             "无入站不限套餐",
		"traffic_limit_gb": 0,
		"traffic_rate":     1.0,
		"valid_days":       0,
		"device_limit":     0,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op preview (%d): %s", resp.StatusCode, string(raw))
	}
	rawStr := string(raw)
	for _, needle := range []string{`"added_inbound_ids":[]`, `"removed_inbound_ids":[]`, `未绑定任何 3x-ui 入站`} {
		if !strings.Contains(rawStr, needle) {
			t.Fatalf("preview missing expected %s, got: %s", needle, rawStr)
		}
	}

	// Even if 3x-ui is offline, editing 0-binding plan from unlimited -> 50GB/2dev works cleanly in SQLite
	env.mockXUI.mu.Lock()
	env.mockXUI.failList = true
	env.mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planEmpty.ID), map[string]any{
		"name":             "无入站不限套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"valid_days":       0,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("0-binding local edit under 3x-ui outage (%d): %s", resp.StatusCode, string(raw))
	}
	uInhAfter, _ := env.store.GetUserByID(ctx, uInh.ID)
	uCustomAfter, _ := env.store.GetUserByID(ctx, uCustomUnlim.ID)
	if uInhAfter.TrafficLimitBytes != 50*GiB || uInhAfter.DeviceLimit != 2 {
		t.Fatalf("inherited user not updated from 0->50GB/2dev: %+v", uInhAfter)
	}
	if uCustomAfter.TrafficLimitBytes != 0 || uCustomAfter.DeviceLimit != 0 {
		t.Fatalf("explicitly pinned custom 0GB/0dev must be preserved: %+v", uCustomAfter)
	}

	// Restore 3x-ui; transition 0 bindings -> [1], then test Flow-only update & missing retained client self-heal, then [1] -> []
	env.mockXUI.mu.Lock()
	env.mockXUI.failList = false
	env.mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planEmpty.ID), map[string]any{
		"name":             "无入站不限套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"valid_days":       0,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, Flow: ""},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("0->[1] edit (%d): %s", resp.StatusCode, string(raw))
	}
	// No-op preview on a bound plan with valid inbounds must serialize ALL empty arrays as [] (never null)
	respNoop, rawNoop := doJSONReq(t, env.adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/plans/%d/preview", env.portalTS.URL, planEmpty.ID), map[string]any{
		"name":             "无入站不限套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"valid_days":       0,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, Flow: ""},
		},
	})
	if respNoop.StatusCode != http.StatusOK {
		t.Fatalf("bound no-op preview (%d): %s", respNoop.StatusCode, string(rawNoop))
	}
	for _, needle := range []string{`"added_inbound_ids":[]`, `"removed_inbound_ids":[]`, `"warnings":[]`} {
		if !strings.Contains(string(rawNoop), needle) {
			t.Fatalf("bound no-op preview must return non-null empty JSON array %s, got: %s", needle, string(rawNoop))
		}
	}
	// Vision requires RAW TLS. This fixture tests member reconciliation after a
	// valid Flow-only plan edit, with one historical member missing upstream.
	env.mockXUI.mu.Lock()
	env.mockXUI.inbounds[0].StreamSettings = `{"network":"tcp","security":"tls"}`
	delete(env.mockXUI.clients, "edge_unlim-in1")
	env.mockXUI.mu.Unlock()
	env.mockXUI.resetCallCounters()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planEmpty.ID), map[string]any{
		"name":             "无入站不限套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"valid_days":       0,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, Flow: "xtls-rprx-vision"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("flow-only edit (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	cInh := env.mockXUI.clients["edge_inh-in1"]
	cUnlim := env.mockXUI.clients["edge_unlim-in1"]
	if cInh == nil || cInh.Flow != "xtls-rprx-vision" || cUnlim == nil || cUnlim.Flow != "xtls-rprx-vision" {
		env.mockXUI.mu.Unlock()
		t.Fatalf("expected Flow updated on edge_inh and self-healed on edge_unlim: inh=%+v unlim=%+v", cInh, cUnlim)
	}
	if len(env.mockXUI.deleteCalls) != 0 || len(env.mockXUI.resetCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("flow-only edit must not delete or reset clients!")
	}
	// Seed 7MB unsynced traffic then clear bindings [1] -> []
	cInh.Down = 7 * MB
	env.mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planEmpty.ID), map[string]any{
		"name":             "无入站不限套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"valid_days":       0,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("[1]->[] edit (%d): %s", resp.StatusCode, string(raw))
	}
	uInhCleared, _ := env.store.GetUserByID(ctx, uInh.ID)
	if uInhCleared.TrafficUsedBytes != 7*MB || uInhCleared.RawTrafficDownBytes != 0 {
		t.Fatalf("[1]->[] must settle 7MB and zero raw baseline: used=%d raw=%d", uInhCleared.TrafficUsedBytes, uInhCleared.RawTrafficDownBytes)
	}

	// 8b. 3-way nested target-change partial failure: P1([1]) -> P2([1,2], 2x) fails on u3 (u1,u2 synced)
	// -> admin changes target to P3([1,3], 3x) which fails on u2 (u1 on P3, u2 on P2, u3 on P1!)
	// -> SyncOnce bills u1@3x[1,3], u2@2x[1,2], u3@1x[1] -> retry P3 succeeds cleanly!
	plan3Way := env.createPlan(map[string]any{
		"name":             "三态恢复套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}},
	})
	w1, _ := env.registerMember(plan3Way.ID, "w_u1")
	w2, _ := env.registerMember(plan3Way.ID, "w_u2")
	w3, _ := env.registerMember(plan3Way.ID, "w_u3")

	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["w_u3-in2"] = true
	env.mockXUI.mu.Unlock()
	p2Body := map[string]any{
		"name":             "三态恢复套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}, {InboundID: 2, Remark: "In2"}},
	}
	resp, _ = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan3Way.ID), p2Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on P1->P2 partial failure, got %d", resp.StatusCode)
	}

	// Now admin changes target to P3([1,3], 3x), inject failure on w_u2-in3 -> w_u1 moves to P3, w_u2 stays P2, w_u3 stays P1!
	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["w_u3-in2"] = false
	env.mockXUI.failAddEmail["w_u2-in3"] = true
	env.mockXUI.mu.Unlock()
	p3Body := map[string]any{
		"name":             "三态恢复套餐-终版",
		"traffic_limit_gb": 100,
		"traffic_rate":     3.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}, {InboundID: 3, Remark: "In3"}},
	}
	resp, _ = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan3Way.ID), p3Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 on nested P3 partial failure, got %d", resp.StatusCode)
	}

	// Accrue 2MB on each user's active inbounds and run SyncOnce while 3 different plan versions coexist!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["w_u1-in3"].Down += 2 * MB // on P3 (3x) -> 6MB
	env.mockXUI.clients["w_u2-in2"].Down += 2 * MB // on P2 (2x) -> 4MB
	env.mockXUI.clients["w_u3-in1"].Down += 2 * MB // on P1 (1x) -> 2MB
	env.mockXUI.mu.Unlock()
	if _, err := env.syncer.SyncOnce(ctx, start.Add(time.Minute)); err != nil {
		t.Fatalf("3-way SyncOnce: %v", err)
	}
	w1Mid, _ := env.store.GetUserByID(ctx, w1.ID)
	w2Mid, _ := env.store.GetUserByID(ctx, w2.ID)
	w3Mid, _ := env.store.GetUserByID(ctx, w3.ID)
	if w1Mid.TrafficUsedBytes != 6*MB || w2Mid.TrafficUsedBytes != 4*MB || w3Mid.TrafficUsedBytes != 2*MB {
		t.Fatalf("3-way split SyncOnce mismatch: w1=%d w2=%d w3=%d (want 6/4/2 MB)",
			w1Mid.TrafficUsedBytes, w2Mid.TrafficUsedBytes, w3Mid.TrafficUsedBytes)
	}

	// Clear failure and retry P3 -> converges cleanly!
	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["w_u2-in3"] = false
	env.mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan3Way.ID), p3Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("3-way P3 retry failed (%d): %s", resp.StatusCode, string(raw))
	}
	cpDone, _ := env.store.GetPlanSyncState(ctx, plan3Way.ID)
	if cpDone != nil {
		t.Fatalf("expected checkpoint deleted after 3-way convergence, got %+v", cpDone)
	}
	env.mockXUI.mu.Lock()
	for _, uname := range []string{"w_u1", "w_u2", "w_u3"} {
		if _, has1 := env.mockXUI.clients[uname+"-in1"]; !has1 {
			env.mockXUI.mu.Unlock()
			t.Fatalf("%s missing in1 after convergence", uname)
		}
		if _, has2 := env.mockXUI.clients[uname+"-in2"]; has2 {
			env.mockXUI.mu.Unlock()
			t.Fatalf("%s still has in2 after convergence", uname)
		}
		if _, has3 := env.mockXUI.clients[uname+"-in3"]; !has3 {
			env.mockXUI.mu.Unlock()
			t.Fatalf("%s missing in3 after convergence", uname)
		}
	}
	env.mockXUI.mu.Unlock()
}
