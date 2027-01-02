package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"path/filepath"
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

type hookMockXUI struct {
	mu           sync.Mutex
	token        string
	inbounds     []xui.Inbound
	clients      map[string]*psClient
	listCalls    int
	addCalls     []string
	updateCalls  []string
	deleteCalls  []string
	failAddEmail map[string]bool
	failUpdEmail map[string]bool
	failDelEmail map[string]bool

	onBeforeAdd    func(ctx context.Context, email string)
	onBeforeUpdate func(email string)
	onBeforeDelete func(ctx context.Context, email string)
	onAfterDelete  func(ctx context.Context, email string)
	onBeforeList   func(call int)
	onAfterList    func(call int)
}

func newHookMockXUI() *hookMockXUI {
	return &hookMockXUI{
		token:        "hook-test-token",
		clients:      make(map[string]*psClient),
		failAddEmail: make(map[string]bool),
		failUpdEmail: make(map[string]bool),
		failDelEmail: make(map[string]bool),
		inbounds: []xui.Inbound{
			{ID: 1, Remark: "In1", Enable: true, Listen: "127.0.0.1", Port: 10001, Protocol: "vless", StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"s1"}}`},
			{ID: 2, Remark: "In2", Enable: true, Listen: "127.0.0.1", Port: 10002, Protocol: "vless", StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/w2","host":"w2.example.com"}}`},
			{ID: 3, Remark: "In3", Enable: true, Listen: "127.0.0.1", Port: 10003, Protocol: "vless", StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/w3","host":"w3.example.com"}}`},
			{ID: 4, Remark: "In4", Enable: true, Listen: "127.0.0.1", Port: 10004, Protocol: "vless", StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/w4","host":"w4.example.com"}}`},
			{ID: 5, Remark: "In5", Enable: true, Listen: "127.0.0.1", Port: 10005, Protocol: "vless", StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/w5","host":"w5.example.com"}}`},
		},
	}
}

func (m *hookMockXUI) resetCalls() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listCalls = 0
	m.addCalls = nil
	m.updateCalls = nil
	m.deleteCalls = nil
}

func (m *hookMockXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
		call := m.listCalls
		cb := m.onBeforeList
		afterCb := m.onAfterList
		m.mu.Unlock()
		if cb != nil {
			cb(call)
		}
		m.mu.Lock()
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
		if afterCb != nil {
			afterCb(call)
		}

	case p == "/panel/api/clients/add" && r.Method == http.MethodPost:
		var body struct {
			Client     map[string]any `json:"client"`
			InboundIds []int          `json:"inboundIds"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.Copy(io.Discard, r.Body)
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
		cb := m.onBeforeAdd
		m.mu.Unlock()
		if cb != nil {
			cb(r.Context(), email)
			if r.Context().Err() != nil {
				return
			}
		}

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
		cb := m.onBeforeUpdate
		m.mu.Unlock()
		if cb != nil {
			cb(email)
		}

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
		_, _ = io.Copy(io.Discard, r.Body)
		email := strings.TrimPrefix(p, "/panel/api/clients/del/")
		m.mu.Lock()
		cb := m.onBeforeDelete
		afterCb := m.onAfterDelete
		m.mu.Unlock()
		if cb != nil {
			cb(r.Context(), email)
			if r.Context().Err() != nil {
				return
			}
		}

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
		if afterCb != nil {
			afterCb(r.Context(), email)
			if r.Context().Err() != nil {
				return
			}
		}
		if !existed {
			_, _ = w.Write([]byte(`{"success":false,"msg":"client not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	default:
		http.NotFound(w, r)
	}
}

type relEnv struct {
	t          *testing.T
	tmpDir     string
	cfg        config.Config
	store      *store.Store
	authMgr    *auth.Manager
	syncer     *syncer.Syncer
	srv        *server.Server
	portalTS   *httptest.Server
	mockXUI    *hookMockXUI
	xuiTS      *httptest.Server
	adminCli   *http.Client
	adminToken string
	anonCli    *http.Client

	clockMu sync.Mutex
	now     time.Time
}

func newRelEnv(t *testing.T, start time.Time) *relEnv {
	t.Helper()
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "reliability.db"),
		DownloadsDir: filepath.Join(tmpDir, "downloads"),
		SessionTTL:   24 * time.Hour,
		SyncInterval: time.Minute,
	}
	env := &relEnv{
		t:        t,
		tmpDir:   tmpDir,
		cfg:      cfg,
		now:      start.UTC(),
		adminCli: newHTTPClient(t),
		anonCli:  &http.Client{Timeout: 10 * time.Second},
		mockXUI:  newHookMockXUI(),
	}
	env.xuiTS = httptest.NewServer(env.mockXUI)
	t.Cleanup(env.xuiTS.Close)

	env.openPortal()

	resp, raw := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Reliability QA",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin (%d): %s", resp.StatusCode, string(raw))
	}
	var setupOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(raw, &setupOut)
	env.adminToken = setupOut.Token

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, env.portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:          "Reliability QA",
		PublicBaseURL:     env.portalTS.URL,
		SubTitle:          "RelSub",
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

func (e *relEnv) openPortal() {
	e.t.Helper()
	st, err := store.Open(e.cfg.DBPath)
	if err != nil {
		e.t.Fatalf("open store: %v", err)
	}
	e.store = st
	e.authMgr = auth.NewManagerWithTTL("rel-secret", false, e.cfg.SessionTTL)
	e.authMgr.SetNowFunc(e.nowFn)
	e.syncer = syncer.New(st, e.cfg.SyncInterval, nil)
	e.srv = server.New(e.cfg, st, e.authMgr, e.syncer, nil, nil)
	e.srv.SetNowFunc(e.nowFn)
	e.srv.SetRateLimits(500, 500, time.Minute)
	e.portalTS = httptest.NewServer(e.srv)
	e.t.Cleanup(func() {
		if e.portalTS != nil {
			e.portalTS.Close()
		}
		if e.store != nil {
			_ = e.store.Close()
		}
	})
}

func (e *relEnv) restartPortal() {
	e.t.Helper()
	if e.portalTS != nil {
		e.portalTS.Close()
		e.portalTS = nil
	}
	if e.store != nil {
		_ = e.store.Close()
		e.store = nil
	}
	st, err := store.Open(e.cfg.DBPath)
	if err != nil {
		e.t.Fatalf("reopen store: %v", err)
	}
	e.store = st
	e.authMgr = auth.NewManagerWithTTL("rel-secret", false, e.cfg.SessionTTL)
	e.authMgr.SetNowFunc(e.nowFn)
	e.syncer = syncer.New(st, e.cfg.SyncInterval, nil)
	e.srv = server.New(e.cfg, st, e.authMgr, e.syncer, nil, nil)
	e.srv.SetNowFunc(e.nowFn)
	e.srv.SetRateLimits(500, 500, time.Minute)
	e.portalTS = httptest.NewServer(e.srv)
	e.adminCli = newHTTPClient(e.t)
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/auth/login", map[string]any{
		"username": "admin", "password": "AdminPass123",
	})
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("relogin admin after restart (%d): %s", resp.StatusCode, string(raw))
	}
	var loginOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(raw, &loginOut)
	e.adminToken = loginOut.Token
}

func (e *relEnv) nowFn() time.Time {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	return e.now
}

func (e *relEnv) createPlan(payload map[string]any) model.Plan {
	e.t.Helper()
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/admin/plans", payload)
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create plan (%d): %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.Plan
}

func (e *relEnv) registerMember(planID int64, username string) model.User {
	e.t.Helper()
	invCode := fmt.Sprintf("INV-%d-%s", planID, username)
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/admin/invites", map[string]any{
		"code": invCode, "plan_id": planID, "max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create invite (%d): %s", resp.StatusCode, string(raw))
	}
	cli := newHTTPClient(e.t)
	resp, raw = doJSONReq(e.t, cli, http.MethodPost, e.portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": invCode, "username": username, "password": "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("register %s (%d): %s", username, resp.StatusCode, string(raw))
	}
	var out struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.User
}

func (e *relEnv) fetchSubDecoded(subToken string) (int, string) {
	e.t.Helper()
	resp, err := e.anonCli.Get(e.portalTS.URL + "/sub/" + subToken + "?format=v2ray")
	if err != nil {
		e.t.Fatalf("fetch sub: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, string(raw)
	}
	dec, _ := base64.StdEncoding.DecodeString(string(raw))
	return resp.StatusCode, string(dec)
}

func (e *relEnv) execRawSQL(query string) {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.cfg.DBPath)
	if err != nil {
		e.t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		e.t.Fatalf("exec raw sql %q: %v", query, err)
	}
}

// 1. Mid-request context cancellation + immediate per-user durability (crash/restart simulation)
// + reopen DB, SyncOnce, subscription, and idempotent retry (covering both inbound+rate and late cancel after Phase 4).
func TestPlanSync_CancelAndCrashMidSyncDurabilityReopenAndRetry(t *testing.T) {
	start := time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC)
	env := newRelEnv(t, start)
	const MB int64 = 1024 * 1024

	plan := env.createPlan(map[string]any{
		"name":             "断流持久套餐",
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
	u1 := env.registerMember(plan.ID, "cancel_u1")
	u2 := env.registerMember(plan.ID, "cancel_u2")

	// Seed 10MB unsynced on both u1 and u2 (5MB in1 + 5MB in2 at 1.0x)
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cancel_u1-in1"].Down = 5 * MB
	env.mockXUI.clients["cancel_u1-in2"].Down = 5 * MB
	env.mockXUI.clients["cancel_u2-in1"].Down = 5 * MB
	env.mockXUI.clients["cancel_u2-in2"].Down = 5 * MB
	env.mockXUI.mu.Unlock()

	targetPayload := map[string]any{
		"name":             "断流持久套餐-新版",
		"traffic_limit_gb": 60,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "In3-New", PublicHost: "203.0.113.3", PublicPort: 443},
		},
	}

	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()

	var observedMidCrashRowCount int
	var observedMidCrashSyncedJSON string
	env.mockXUI.mu.Lock()
	env.mockXUI.onBeforeAdd = func(xuiReqCtx context.Context, email string) {
		if email == "cancel_u2-in3" {
			// At this exact moment, u1 has ALREADY completed 3x-ui + atomic DB commit!
			// Inspect disk directly (simulating a hard process crash / restart right here).
			rawDB, err := sql.Open("sqlite", env.cfg.DBPath)
			if err == nil {
				_ = rawDB.QueryRow(`SELECT COUNT(*) FROM plan_sync_state WHERE plan_id = ?`, plan.ID).Scan(&observedMidCrashRowCount)
				_ = rawDB.QueryRow(`SELECT synced_user_ids_json FROM plan_sync_state WHERE plan_id = ?`, plan.ID).Scan(&observedMidCrashSyncedJSON)
				_ = rawDB.Close()
			}
			// Cancel the HTTP request context mid-flight on member 2 and wait deterministically
			// for the server to observe the client abort so ServeHTTP never races a 200 OK reply.
			cancelReq()
			<-xuiReqCtx.Done()
		}
	}
	env.mockXUI.mu.Unlock()

	bodyBytes, _ := json.Marshal(targetPayload)
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/plans/%d", plan.ID), bytes.NewReader(bodyBytes))
	req = req.WithContext(reqCtx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+env.adminToken)
	rec := httptest.NewRecorder()
	env.srv.ServeHTTP(rec, req)

	env.mockXUI.mu.Lock()
	env.mockXUI.onBeforeAdd = nil
	env.mockXUI.mu.Unlock()

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("canceled mid-sync PUT expected 504, got (%d): %s", rec.Code, rec.Body.String())
	}
	if observedMidCrashRowCount != 1 || !strings.Contains(observedMidCrashSyncedJSON, fmt.Sprintf("%d", u1.ID)) {
		t.Fatalf("PER-USER DURABILITY BUG: before u2 started 3x-ui, plan_sync_state count=%d synced=%q (want 1 containing u1=%d)",
			observedMidCrashRowCount, observedMidCrashSyncedJSON, u1.ID)
	}

	// Simulate full service restart (close & reopen SQLite)
	env.restartPortal()

	// Verify checkpoint survived cancellation AND DB reopen!
	cp, err := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if err != nil || cp == nil || !cp.HasSyncedUser(u1.ID) {
		t.Fatalf("CHECKPOINT LOST AFTER CANCEL+REOPEN: cp=%+v err=%v", cp, err)
	}

	// Verify u1 subscription serves In3-New (NOT deleted In2), u2 serves In2!
	st1, sub1 := env.fetchSubDecoded(u1.SubToken)
	st2, sub2 := env.fetchSubDecoded(u2.SubToken)
	if st1 != http.StatusOK || !strings.Contains(sub1, "In3-New") || strings.Contains(sub1, "In2") {
		t.Fatalf("u1 sub after cancel+reopen wrong (%d): %s", st1, sub1)
	}
	if st2 != http.StatusOK || !strings.Contains(sub2, "In2") || strings.Contains(sub2, "In3-New") {
		t.Fatalf("u2 sub after cancel+reopen wrong (%d): %s", st2, sub2)
	}

	// Accrue traffic and run SyncOnce after DB reopen:
	// u1: settled 10MB, raw baseline 5MB (in1=5, in3=0); add +2MB in1 + +3MB in3 -> +5MB @ 2.0x = +10MB -> used=20MB!
	// u2: unsynced 10MB + 2MB in1 + 2MB in2 = 14MB @ 1.0x -> used=14MB!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["cancel_u1-in1"].Down += 2 * MB
	env.mockXUI.clients["cancel_u1-in3"].Down += 3 * MB
	env.mockXUI.clients["cancel_u2-in1"].Down += 2 * MB
	env.mockXUI.clients["cancel_u2-in2"].Down += 2 * MB
	env.mockXUI.mu.Unlock()

	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(time.Minute)); err != nil {
		t.Fatalf("SyncOnce after reopen: %v", err)
	}
	u1Mid, _ := env.store.GetUserByID(context.Background(), u1.ID)
	u2Mid, _ := env.store.GetUserByID(context.Background(), u2.ID)
	if u1Mid.TrafficUsedBytes != 20*MB || u2Mid.TrafficUsedBytes != 14*MB {
		t.Fatalf("post-reopen SyncOnce billing wrong (double bill or wrong rate!): u1=%d u2=%d (want 20MB / 14MB)",
			u1Mid.TrafficUsedBytes, u2Mid.TrafficUsedBytes)
	}

	// Retry original PUT: u1 MUST be skipped (0 3x-ui calls for cancel_u1), u2 completes cleanly, zero duplicate creation!
	env.mockXUI.resetCalls()
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry PUT after cancel+reopen failed (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	for _, c := range append(append(append([]string{}, env.mockXUI.addCalls...), env.mockXUI.updateCalls...), env.mockXUI.deleteCalls...) {
		if strings.HasPrefix(c, "cancel_u1-") {
			env.mockXUI.mu.Unlock()
			t.Fatalf("retry redundantly touched already-synced cancel_u1: %s", c)
		}
	}
	env.mockXUI.mu.Unlock()
	cpAfter, err := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if err != nil || cpAfter != nil {
		t.Fatalf("checkpoint not cleared after retry: cp=%+v err=%v", cpAfter, err)
	}
	u1Final, _ := env.store.GetUserByID(context.Background(), u1.ID)
	u2Final, _ := env.store.GetUserByID(context.Background(), u2.ID)
	if u1Final.TrafficUsedBytes != 20*MB || u2Final.TrafficUsedBytes != 14*MB {
		t.Fatalf("post-retry traffic mismatch: u1=%d u2=%d (want 20MB/14MB)", u1Final.TrafficUsedBytes, u2Final.TrafficUsedBytes)
	}

	// 1b. Late request cancellation right AFTER u1 finishes Phase 4 ListInbounds (before u1 DB commit & before u2 starts):
	// durableDBContext MUST still commit u1 + checkpoint, then stop cleanly before touching u2!
	v3Payload := map[string]any{
		"name":             "断流持久套餐-V3",
		"traffic_limit_gb": 60,
		"traffic_rate":     3.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 4, Remark: "In4-V3", PublicHost: "203.0.113.4", PublicPort: 443},
		},
	}
	env.mockXUI.resetCalls()
	reqCtx2, cancelReq2 := context.WithCancel(context.Background())
	defer cancelReq2()
	// Only trace this PUT. After u1's add and delete, its next panel request
	// refreshes the raw baseline. Cancel when that HTTP/1 response reaches EOF,
	// before ListInbounds returns to the handler and the user transaction starts.
	var refreshingU1 atomic.Bool
	reqCtx2 = httptrace.WithClientTrace(reqCtx2, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) {
			env.mockXUI.mu.Lock()
			defer env.mockXUI.mu.Unlock()
			_, added := env.mockXUI.clients["cancel_u1-in4"]
			_, old := env.mockXUI.clients["cancel_u1-in3"]
			refreshingU1.Store(added && !old)
		},
		PutIdleConn: func(err error) {
			if err == nil && refreshingU1.Load() {
				cancelReq2()
			}
		},
	})

	v3Bytes, _ := json.Marshal(v3Payload)
	req2 := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/plans/%d", plan.ID), bytes.NewReader(v3Bytes))
	req2 = req2.WithContext(reqCtx2)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer "+env.adminToken)
	rec2 := httptest.NewRecorder()
	env.srv.ServeHTTP(rec2, req2)

	env.mockXUI.mu.Lock()
	u2Touched := false
	for _, c := range append(append([]string{}, env.mockXUI.addCalls...), env.mockXUI.deleteCalls...) {
		if strings.HasPrefix(c, "cancel_u2-") {
			u2Touched = true
		}
	}
	env.mockXUI.mu.Unlock()

	if rec2.Code != http.StatusGatewayTimeout {
		t.Fatalf("late cancel expected 504, got (%d): %s", rec2.Code, rec2.Body.String())
	}
	if u2Touched {
		t.Fatalf("expected u2 not to be mutated after ctx canceled right after u1 Phase 4")
	}
	env.restartPortal()
	cpLate, err := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if err != nil || cpLate == nil || !cpLate.HasSyncedUser(u1.ID) || cpLate.HasSyncedUser(u2.ID) {
		t.Fatalf("late cancel must reliably persist u1's completion via durableDBContext: cp=%+v err=%v", cpLate, err)
	}
	// Retry V3 converges cleanly!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), v3Payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry V3 after late cancel failed (%d): %s", resp.StatusCode, string(raw))
	}
}

// 2. Checkpoint write/update/read/delete errors must be visible, never fake 200 OK, never blindly claim retryable=true,
// and remain recoverable once DB fault is cleared.
func TestPlanSync_CheckpointReadWriteDeleteErrorsVisibleAndRecoverable(t *testing.T) {
	start := time.Date(2026, 11, 11, 8, 0, 0, 0, time.UTC)
	env := newRelEnv(t, start)

	plan := env.createPlan(map[string]any{
		"name":             "检查点错误套餐",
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
	u1 := env.registerMember(plan.ID, "cp_u1")
	_ = env.registerMember(plan.ID, "cp_u2")

	targetPayload := map[string]any{
		"name":             "检查点错误套餐-新版",
		"traffic_limit_gb": 80,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "In3", PublicHost: "203.0.113.3", PublicPort: 443},
		},
	}

	// 2a. Pre-add checkpoint WRITE failure (trigger blocks INSERT into plan_sync_state):
	// MUST return 500, MUST NOT claim retryable=true, and MUST abort BEFORE mutating 3x-ui!
	env.mockXUI.resetCalls()
	env.execRawSQL(`CREATE TRIGGER block_cp_insert BEFORE INSERT ON plan_sync_state BEGIN SELECT RAISE(ABORT, 'injected checkpoint write failure'); END;`)
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	env.execRawSQL(`DROP TRIGGER block_cp_insert;`)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("checkpoint write failure MUST return 500 (not %d): %s", resp.StatusCode, string(raw))
	}
	var bodyWrite struct {
		Error string `json:"error"`
		Sync  struct {
			Retryable       bool   `json:"retryable"`
			CheckpointError string `json:"checkpoint_error"`
		} `json:"sync"`
	}
	_ = json.Unmarshal(raw, &bodyWrite)
	if bodyWrite.Sync.Retryable || bodyWrite.Sync.CheckpointError == "" {
		t.Fatalf("checkpoint write failure must set retryable=false and checkpoint_error: %s", string(raw))
	}
	env.mockXUI.mu.Lock()
	if len(env.mockXUI.addCalls)+len(env.mockXUI.deleteCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("pre-add checkpoint failure must abort BEFORE touching 3x-ui! add=%v del=%v", env.mockXUI.addCalls, env.mockXUI.deleteCalls)
	}
	env.mockXUI.mu.Unlock()

	// 2b. Mid-sync checkpoint UPDATE failure AFTER u1 succeeded and while updating final failure checkpoint for u2:
	// First let u1 succeed & u2 fail normally, then test UPDATE failure during CommitPlanSyncUserCompletion!
	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["cp_u2-in3"] = true
	env.mockXUI.onBeforeAdd = func(_ context.Context, email string) {
		if email == "cp_u2-in3" {
			// u1 is already committed; now break UPDATE on plan_sync_state before u2's checkpoint write!
			env.execRawSQL(`CREATE TRIGGER block_cp_update BEFORE UPDATE ON plan_sync_state BEGIN SELECT RAISE(ABORT, 'injected checkpoint update failure'); END;`)
		}
	}
	env.mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	env.mockXUI.mu.Lock()
	env.mockXUI.onBeforeAdd = nil
	env.mockXUI.mu.Unlock()
	env.execRawSQL(`DROP TRIGGER IF EXISTS block_cp_update;`)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("checkpoint update failure MUST return 500 (not %d): %s", resp.StatusCode, string(raw))
	}
	_ = json.Unmarshal(raw, &bodyWrite)
	if bodyWrite.Sync.Retryable || bodyWrite.Sync.CheckpointError == "" {
		t.Fatalf("checkpoint update failure must set retryable=false and checkpoint_error: %s", string(raw))
	}
	// Crucially, u1's earlier atomic commit STILL survived on disk!
	cpAfterUpdFail, err := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if err != nil || cpAfterUpdFail == nil || !cpAfterUpdFail.HasSyncedUser(u1.ID) {
		t.Fatalf("u1's earlier atomic checkpoint must still exist after u2 checkpoint update error: cp=%+v err=%v", cpAfterUpdFail, err)
	}

	// 2c. Checkpoint DELETE failure during final commit (trigger blocks DELETE on plan_sync_state):
	// Clear u2 failure and block DELETE on final commit -> MUST return 500 (never fake 200 OK!) and roll back plan publish!
	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["cp_u2-in3"] = false
	env.mockXUI.mu.Unlock()
	env.execRawSQL(`CREATE TRIGGER block_cp_delete BEFORE DELETE ON plan_sync_state BEGIN SELECT RAISE(ABORT, 'injected checkpoint delete failure'); END;`)

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	env.execRawSQL(`DROP TRIGGER block_cp_delete;`)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("FAKE SUCCESS BUG: DeletePlanSyncState failed yet PUT returned %d: %s", resp.StatusCode, string(raw))
	}
	var bodyDel struct {
		Sync struct {
			Retryable       bool   `json:"retryable"`
			CheckpointError string `json:"checkpoint_error"`
		} `json:"sync"`
	}
	_ = json.Unmarshal(raw, &bodyDel)
	if bodyDel.Sync.Retryable || bodyDel.Sync.CheckpointError == "" {
		t.Fatalf("final commit checkpoint delete failure must set retryable=false and checkpoint_error: %s", string(raw))
	}
	// Plan publish and checkpoint deletion MUST stay atomic: plans table MUST still be BasePlan while checkpoint remains!
	planMid, _ := env.store.GetPlan(context.Background(), plan.ID)
	cpMid, _ := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if planMid.Name != "检查点错误套餐" || cpMid == nil || len(cpMid.SyncedUserIDs) != 2 {
		t.Fatalf("NON-ATOMIC PUBLISH/CLEANUP BUG: plan.Name=%q cp=%+v (must keep old plan + intact 2-user checkpoint)", planMid.Name, cpMid)
	}

	// 2d. Checkpoint READ failure (corrupt base_plan_json) MUST be visible across /sub, preview, PUT plan, PUT user, and SyncOnce!
	env.execRawSQL(fmt.Sprintf(`UPDATE plan_sync_state SET base_plan_json = '{corrupt' WHERE plan_id = %d;`, plan.ID))
	subStatus, subBody := env.fetchSubDecoded(u1.SubToken)
	if subStatus != http.StatusInternalServerError {
		t.Fatalf("SILENT CHECKPOINT READ ERROR BUG: /sub returned %d despite corrupt plan_sync_state: %s", subStatus, subBody)
	}
	respPrev, _ := doJSONReq(t, env.adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/plans/%d/preview", env.portalTS.URL, plan.ID), targetPayload)
	if respPrev.StatusCode != http.StatusInternalServerError {
		t.Fatalf("preview with corrupt checkpoint expected 500, got %d", respPrev.StatusCode)
	}
	respUser, _ := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, u1.ID), map[string]any{"status": model.UserStatusDisabled})
	if respUser.StatusCode != http.StatusInternalServerError {
		t.Fatalf("admin user update with corrupt checkpoint expected 500, got %d", respUser.StatusCode)
	}
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(time.Minute)); err == nil {
		t.Fatalf("SyncOnce must return error when plan_sync_state is corrupted")
	}
	if lastRep := env.syncer.LastReport(); lastRep == nil || len(lastRep.Errors) == 0 {
		t.Fatalf("SyncOnce LastReport must record checkpoint read error: %+v", lastRep)
	}

	// 2e. Restore valid checkpoint and verify retry recovers cleanly to 200 OK with ZERO redundant 3x-ui calls!
	if err := env.store.SavePlanSyncState(context.Background(), *cpMid); err != nil {
		t.Fatalf("restore valid checkpoint: %v", err)
	}
	env.mockXUI.resetCalls()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recovery retry after DB fix failed (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if len(env.mockXUI.addCalls)+len(env.mockXUI.updateCalls)+len(env.mockXUI.deleteCalls) != 0 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("recovery retry after final-commit failure must make 0 3x-ui writes! add=%v upd=%v del=%v",
			env.mockXUI.addCalls, env.mockXUI.updateCalls, env.mockXUI.deleteCalls)
	}
	env.mockXUI.mu.Unlock()
	planFinal, _ := env.store.GetPlan(context.Background(), plan.ID)
	cpFinal, _ := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if planFinal.Name != "检查点错误套餐-新版" || cpFinal != nil {
		t.Fatalf("recovery retry did not finalize plan/checkpoint: plan=%+v cp=%+v", planFinal, cpFinal)
	}

	// 2f. 0-user fast path MUST also refuse fake 200 OK if deleting a stale checkpoint fails!
	emptyPlan := env.createPlan(map[string]any{
		"name":             "空成员检查点套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"device_limit":     2,
	})
	_ = env.store.SavePlanSyncState(context.Background(), store.PlanSyncState{
		PlanID:     emptyPlan.ID,
		BasePlan:   emptyPlan,
		TargetPlan: emptyPlan,
		LastError:  "stale",
		UpdatedAt:  start,
	})
	env.execRawSQL(`CREATE TRIGGER block_empty_cp_delete BEFORE DELETE ON plan_sync_state BEGIN SELECT RAISE(ABORT, 'blocked empty delete'); END;`)
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, emptyPlan.ID), map[string]any{
		"name":             "空成员检查点套餐-改名",
		"traffic_limit_gb": 60,
		"traffic_rate":     1.0,
		"device_limit":     2,
	})
	env.execRawSQL(`DROP TRIGGER block_empty_cp_delete;`)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("0-user fast path with blocked checkpoint delete must return 500, got (%d): %s", resp.StatusCode, string(raw))
	}
	emptyReload, _ := env.store.GetPlan(context.Background(), emptyPlan.ID)
	if emptyReload.Name != "空成员检查点套餐" {
		t.Fatalf("0-user fast path must roll back plan update when checkpoint delete fails, got %+v", emptyReload)
	}
}

// 3. Single member adding & removing MULTIPLE inbounds failing mid-add and mid-delete,
// verifying immediate add-phase cleanup, residual tracking when cleanup fails, reopen DB,
// BOTH rollback to original plan AND retry leave zero residual inbounds and zero mis-billing.
func TestPlanSync_SingleMemberMultiInboundMidAddAndMidDeleteRollbackAndRetry(t *testing.T) {
	start := time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC)
	env := newRelEnv(t, start)
	const MB int64 = 1024 * 1024

	origBindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
		{InboundID: 2, Remark: "In2", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"},
		{InboundID: 3, Remark: "In3", PublicHost: "198.51.100.3", PublicPort: 443, TLSOverride: "tls"},
	}
	newBindings := []model.PlanInboundBinding{
		{InboundID: 1, Remark: "In1", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
		{InboundID: 4, Remark: "In4", PublicHost: "198.51.100.4", PublicPort: 443, TLSOverride: "tls"},
		{InboundID: 5, Remark: "In5", PublicHost: "198.51.100.5", PublicPort: 443, TLSOverride: "tls"},
	}
	origPayload := map[string]any{
		"name":             "多入站单成员套餐",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": origBindings,
	}
	targetPayload := map[string]any{
		"name":             "多入站单成员套餐-新",
		"traffic_limit_gb": 80,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     1,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": newBindings,
	}

	plan := env.createPlan(origPayload)
	alice := env.registerMember(plan.ID, "multi_alice")

	// Seed 10MB in1, 5MB in2, 3MB in3 (18MB unsynced at 1.0x)
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["multi_alice-in1"].Down = 10 * MB
	env.mockXUI.clients["multi_alice-in2"].Down = 5 * MB
	env.mockXUI.clients["multi_alice-in3"].Down = 3 * MB
	// 3a. Mid-ADD failure with reachable cleanup: in4 added, in5 FAILS -> immediate cleanup deletes in4!
	env.mockXUI.failAddEmail["multi_alice-in5"] = true
	env.mockXUI.mu.Unlock()

	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("mid-add failure (3a) expected 502, got (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if _, leaked := env.mockXUI.clients["multi_alice-in4"]; leaked {
		env.mockXUI.mu.Unlock()
		t.Fatalf("immediate add-phase cleanup should have deleted freshly added multi_alice-in4!")
	}
	// 3b. Mid-ADD failure where cleanup delete ALSO fails (e.g. 3x-ui outage right after in4 add):
	env.mockXUI.failDelEmail["multi_alice-in4"] = true
	env.mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("mid-add failure (3b) expected 502, got (%d): %s", resp.StatusCode, string(raw))
	}
	// Reopen DB to verify residual inbound checkpoint survives restart!
	env.restartPortal()
	env.mockXUI.mu.Lock()
	env.mockXUI.failAddEmail["multi_alice-in5"] = false
	env.mockXUI.failDelEmail["multi_alice-in4"] = false
	env.mockXUI.mu.Unlock()

	// Roll back to origPayload -> MUST delete residual multi_alice-in4 without touching traffic!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), origPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rollback after mid-add failure failed (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	if _, leaked := env.mockXUI.clients["multi_alice-in4"]; leaked {
		env.mockXUI.mu.Unlock()
		t.Fatalf("RESIDUAL INBOUND BUG: multi_alice-in4 leaked in 3x-ui after mid-add failure + rollback!")
	}
	env.mockXUI.mu.Unlock()

	// 3c. Mid-DELETE failure: in4 & in5 added, in1 updated to limitIp=1, in2 deleted, in3 delete FAILS!
	env.mockXUI.mu.Lock()
	env.mockXUI.failDelEmail["multi_alice-in3"] = true
	env.mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("mid-delete failure expected 502, got (%d): %s", resp.StatusCode, string(raw))
	}
	// Reopen DB during mid-delete window!
	env.restartPortal()

	// Verify /sub during mid-delete serves ONLY active [In1, In3] (NOT deleted In2, NOT unbilled In4/In5)!
	subSt, subDec := env.fetchSubDecoded(alice.SubToken)
	if subSt != http.StatusOK || !strings.Contains(subDec, "In1") || !strings.Contains(subDec, "In3") ||
		strings.Contains(subDec, "In2") || strings.Contains(subDec, "In4") || strings.Contains(subDec, "In5") {
		t.Fatalf("sub during mid-delete window wrong (%d): %s", subSt, subDec)
	}

	// Verify SyncOnce during mid-delete window (+1MB on in1 -> 11MB, +1MB on in3 -> 4MB => +2MB @ 1.0x -> 20MB total, zero double bill!)
	// Also seed 50MB stale counter on residual in4 to prove it causes ZERO billing jump!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["multi_alice-in1"].Down += 1 * MB
	env.mockXUI.clients["multi_alice-in3"].Down += 1 * MB
	env.mockXUI.clients["multi_alice-in4"].Down = 50 * MB
	env.mockXUI.mu.Unlock()
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(time.Minute)); err != nil {
		t.Fatalf("SyncOnce during mid-delete failure: %v", err)
	}
	uMid, _ := env.store.GetUserByID(context.Background(), alice.ID)
	if uMid.TrafficUsedBytes != 20*MB || uMid.RawTrafficDownBytes != 15*MB {
		t.Fatalf("mid-delete SyncOnce billing mismatch: used=%d raw=%d (want 20MB/15MB)", uMid.TrafficUsedBytes, uMid.RawTrafficDownBytes)
	}

	// Now ROLL BACK to origPayload after mid-delete failure!
	// MUST: re-add in2, restore in1 limitIp=3, DELETE residual in4 & in5 (without deducting in4's 50MB!), preserve 20MB billed!
	env.mockXUI.mu.Lock()
	env.mockXUI.failDelEmail["multi_alice-in3"] = false
	env.mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), origPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rollback after mid-delete failure failed (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	_, has1 := env.mockXUI.clients["multi_alice-in1"]
	_, has2 := env.mockXUI.clients["multi_alice-in2"]
	_, has3 := env.mockXUI.clients["multi_alice-in3"]
	_, has4 := env.mockXUI.clients["multi_alice-in4"]
	_, has5 := env.mockXUI.clients["multi_alice-in5"]
	lip1 := 0
	if c1 := env.mockXUI.clients["multi_alice-in1"]; c1 != nil {
		lip1 = c1.LimitIP
	}
	env.mockXUI.mu.Unlock()
	if !has1 || !has2 || !has3 || has4 || has5 || lip1 != 3 {
		t.Fatalf("MID-DELETE ROLLBACK BUG: inbounds=[1:%v 2:%v 3:%v 4:%v 5:%v] in1.limitIp=%d (want 1,2,3 true; 4,5 false; limitIp=3)",
			has1, has2, has3, has4, has5, lip1)
	}
	// Verify post-rollback traffic billing: +3MB on restored in2 @ 1.0x -> used=23MB!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["multi_alice-in2"].Down += 3 * MB
	env.mockXUI.mu.Unlock()
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(2*time.Minute)); err != nil {
		t.Fatalf("SyncOnce after mid-delete rollback: %v", err)
	}
	uPostRb, _ := env.store.GetUserByID(context.Background(), alice.ID)
	if uPostRb.TrafficUsedBytes != 23*MB {
		t.Fatalf("post-rollback billing wrong: used=%d (want 23MB)", uPostRb.TrafficUsedBytes)
	}

	// 3d. Mid-DELETE failure (via request cancel after 3x-ui deleted in3, before 200 OK reply)
	// followed by DB reopen and RETRY of targetPayload!
	// Waiting deterministically on <-xuiReqCtx.Done() ensures ServeHTTP never races a 200 OK reply
	// against context cancellation while exercising ReconcilePendingDeleteForUser on an already-deleted inbound.
	reqCtx3, cancelReq3 := context.WithCancel(context.Background())
	defer cancelReq3()
	env.mockXUI.mu.Lock()
	env.mockXUI.onAfterDelete = func(xuiReqCtx context.Context, email string) {
		if email == "multi_alice-in3" {
			cancelReq3()
			<-xuiReqCtx.Done()
		}
	}
	env.mockXUI.mu.Unlock()
	targetBytes, _ := json.Marshal(targetPayload)
	req3 := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/admin/plans/%d", plan.ID), bytes.NewReader(targetBytes))
	req3 = req3.WithContext(reqCtx3)
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Authorization", "Bearer "+env.adminToken)
	rec3 := httptest.NewRecorder()
	env.srv.ServeHTTP(rec3, req3)
	env.mockXUI.mu.Lock()
	env.mockXUI.onAfterDelete = nil
	env.mockXUI.mu.Unlock()
	if rec3.Code != http.StatusGatewayTimeout {
		t.Fatalf("mid-delete cancel expected 504, got (%d): %s", rec3.Code, rec3.Body.String())
	}

	env.restartPortal()
	cpMid3d, err := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if err != nil || cpMid3d == nil || cpMid3d.UserPendingDeletes[alice.ID].InboundID != 3 {
		t.Fatalf("mid-delete cancel must persist pending delete for inbound 3 across restart: cp=%+v err=%v", cpMid3d, err)
	}
	planMid3d, err := env.store.GetPlan(context.Background(), plan.ID)
	if err != nil || planMid3d.Name != "多入站单成员套餐" {
		t.Fatalf("mid-delete cancel must not prematurely publish target plan: plan=%+v err=%v", planMid3d, err)
	}
	env.mockXUI.mu.Lock()
	if _, stillHasIn3 := env.mockXUI.clients["multi_alice-in3"]; stillHasIn3 {
		env.mockXUI.mu.Unlock()
		t.Fatalf("expected 3x-ui to have deleted multi_alice-in3 before canceled reply")
	}
	env.mockXUI.clients["multi_alice-in1"].Down += 2 * MB // +2MB @ 1.0x -> 25MB
	env.mockXUI.mu.Unlock()
	env.mockXUI.resetCalls()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, plan.ID), targetPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry targetPayload after mid-delete cancel+reopen failed (%d): %s", resp.StatusCode, string(raw))
	}
	// in4 & in5 already existed from attempt 1 -> must use UpdateClient (0 duplicate AddClient calls!)
	// in3 was already deleted in 3x-ui -> ReconcilePendingDeleteForUser resolves it without redundant DeleteClient!
	env.mockXUI.mu.Lock()
	if len(env.mockXUI.addCalls) != 0 || len(env.mockXUI.deleteCalls) != 0 {
		addC := append([]string(nil), env.mockXUI.addCalls...)
		delC := append([]string(nil), env.mockXUI.deleteCalls...)
		env.mockXUI.mu.Unlock()
		t.Fatalf("retry after mid-delete cancel must not duplicate-create or re-delete, got addCalls=%v deleteCalls=%v", addC, delC)
	}
	_, fHas1 := env.mockXUI.clients["multi_alice-in1"]
	_, fHas2 := env.mockXUI.clients["multi_alice-in2"]
	_, fHas3 := env.mockXUI.clients["multi_alice-in3"]
	_, fHas4 := env.mockXUI.clients["multi_alice-in4"]
	_, fHas5 := env.mockXUI.clients["multi_alice-in5"]
	env.mockXUI.clients["multi_alice-in4"].Down += 4 * MB // +4MB @ 2.0x -> +8MB -> 33MB
	env.mockXUI.mu.Unlock()
	if !fHas1 || fHas2 || fHas3 || !fHas4 || !fHas5 {
		t.Fatalf("final 3x-ui inbounds after mid-delete retry wrong: [1:%v 2:%v 3:%v 4:%v 5:%v]", fHas1, fHas2, fHas3, fHas4, fHas5)
	}
	cpDone3d, err := env.store.GetPlanSyncState(context.Background(), plan.ID)
	if err != nil || cpDone3d != nil {
		t.Fatalf("checkpoint must be cleared after mid-delete retry convergence: cp=%+v err=%v", cpDone3d, err)
	}
	planDone3d, err := env.store.GetPlan(context.Background(), plan.ID)
	if err != nil || planDone3d.Name != "多入站单成员套餐-新" || planDone3d.TrafficLimitGB != 80 ||
		planDone3d.TrafficRate != 2.0 || planDone3d.DeviceLimit != 1 || len(planDone3d.InboundBindings) != 3 {
		t.Fatalf("final plan state after mid-delete retry wrong: plan=%+v err=%v", planDone3d, err)
	}
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(3*time.Minute)); err != nil {
		t.Fatalf("SyncOnce after mid-delete retry: %v", err)
	}
	uDone, _ := env.store.GetUserByID(context.Background(), alice.ID)
	if uDone.TrafficUsedBytes != 33*MB {
		t.Fatalf("post-retry billing wrong: used=%d (want 33MB)", uDone.TrafficUsedBytes)
	}
}

// 4. Part 2a: Editing unrelated fields while carrying unchanged default quota/device MUST NOT
// permanently mark an inheriting member as custom, while preserving intentional custom values
// and supporting explicit restore/pin semantics.
func TestPlanSync_UnchangedDefaultPayloadDoesNotPinCustomOverride(t *testing.T) {
	start := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	env := newRelEnv(t, start)
	const GiB int64 = 1024 * 1024 * 1024

	planA := env.createPlan(map[string]any{
		"name":             "默认继承保护套餐A",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}},
	})
	planB := env.createPlan(map[string]any{
		"name":             "切换目标套餐B",
		"traffic_limit_gb": 150,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     4,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}},
	})

	inhUser := env.registerMember(planA.ID, "inh_status_edit")
	customUser := env.registerMember(planA.ID, "custom_keep")
	unlimCustomUser := env.registerMember(planA.ID, "custom_unlim")
	switchDefaultUser := env.registerMember(planA.ID, "switch_full_form")

	// Admin edits inhUser status while carrying unchanged default traffic_limit_gb=100 & device_limit=3!
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, inhUser.ID), map[string]any{
		"status":           model.UserStatusDisabled,
		"traffic_limit_gb": 100,
		"device_limit":     3,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable inhUser (%d): %s", resp.StatusCode, string(raw))
	}
	// Re-enable inhUser while carrying unchanged defaults & extend_days
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, inhUser.ID), map[string]any{
		"status":           model.UserStatusActive,
		"extend_days":      10,
		"traffic_limit_gb": 100,
		"device_limit":     3,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enable inhUser (%d): %s", resp.StatusCode, string(raw))
	}

	// Admin intentionally sets customUser traffic_limit_gb=250 while leaving device_limit=3 unchanged!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, customUser.ID), map[string]any{
		"status":           model.UserStatusActive,
		"traffic_limit_gb": 250,
		"device_limit":     3,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("customize customUser (%d): %s", resp.StatusCode, string(raw))
	}

	// Admin intentionally sets unlimCustomUser to 0GB unlimited on a 100GB plan (NO custom_* flags needed!)
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, unlimCustomUser.ID), map[string]any{
		"traffic_limit_gb": 0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("customize unlimCustomUser (%d): %s", resp.StatusCode, string(raw))
	}

	// Edit Plan A: 100GB -> 250GB -> 300GB (passing through customUser's 250GB!) and 3 -> 5 devices
	// Also toggle customUser status carrying 250GB while Plan A is at 250GB to confirm existing custom stays pinned!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planA.ID), map[string]any{
		"name":             "默认继承保护套餐A",
		"traffic_limit_gb": 250,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     5,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update planA to 250GB (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, customUser.ID), map[string]any{
		"status":           model.UserStatusDisabled,
		"traffic_limit_gb": 250,
		"device_limit":     5,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status edit on already-custom user (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planA.ID), map[string]any{
		"name":             "默认继承保护套餐A",
		"traffic_limit_gb": 300,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     6,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update planA to 300GB (%d): %s", resp.StatusCode, string(raw))
	}

	inhAfter, _ := env.store.GetUserByID(context.Background(), inhUser.ID)
	customAfter, _ := env.store.GetUserByID(context.Background(), customUser.ID)
	unlimAfter, _ := env.store.GetUserByID(context.Background(), unlimCustomUser.ID)
	if inhAfter.TrafficLimitBytes != 300*GiB || inhAfter.DeviceLimit != 6 {
		t.Fatalf("PERMANENT CUSTOM PIN BUG: inhUser expected 300GB / 6 dev, got %dGB / %d dev",
			inhAfter.TrafficLimitBytes/GiB, inhAfter.DeviceLimit)
	}
	if customAfter.TrafficLimitBytes != 250*GiB || customAfter.DeviceLimit != 6 {
		t.Fatalf("customUser expected preserved custom 250GB + inherited 6 dev, got %dGB / %d dev",
			customAfter.TrafficLimitBytes/GiB, customAfter.DeviceLimit)
	}
	if unlimAfter.TrafficLimitBytes != 0 || unlimAfter.DeviceLimit != 6 {
		t.Fatalf("unlimCustomUser expected preserved custom 0GB + inherited 6 dev, got %dGB / %d dev",
			unlimAfter.TrafficLimitBytes/GiB, unlimAfter.DeviceLimit)
	}

	// Explicit restore inheritance on same plan via apply_plan_defaults=true:
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, customUser.ID), map[string]any{
		"apply_plan_defaults": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore inheritance (%d): %s", resp.StatusCode, string(raw))
	}
	customRestored, _ := env.store.GetUserByID(context.Background(), customUser.ID)
	if customRestored.TrafficLimitBytes != 300*GiB {
		t.Fatalf("expected customUser restored to 300GB, got %dGB", customRestored.TrafficLimitBytes/GiB)
	}

	// Switching plan with full-form payload carrying new plan's unchanged default quota/device -> MUST inherit Plan B!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, switchDefaultUser.ID), map[string]any{
		"plan_id":             planB.ID,
		"apply_plan_defaults": true,
		"traffic_limit_gb":    150,
		"device_limit":        4,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch planB with full-form defaults (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planB.ID), map[string]any{
		"name":             "切换目标套餐B",
		"traffic_limit_gb": 180,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     7,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "In1"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update planB (%d): %s", resp.StatusCode, string(raw))
	}
	swAfter, _ := env.store.GetUserByID(context.Background(), switchDefaultUser.ID)
	if swAfter.TrafficLimitBytes != 180*GiB || swAfter.DeviceLimit != 7 {
		t.Fatalf("switchDefaultUser must inherit Plan B updates after switching with default payload, got %dGB / %d dev",
			swAfter.TrafficLimitBytes/GiB, swAfter.DeviceLimit)
	}
}

// 5. Part 2b: Moving a synced member OUT to another plan and BACK during partial failure
// MUST NOT inherit stale plan_sync_state progress; editing same plan with plan_id in body
// during partial failure MUST NOT revert user's 3x-ui inbounds to BasePlan; moving out or
// deleting a user with residual inbounds cleans up 3x-ui and scrubs plan_sync_state.
func TestPlanSync_MoveOutAndBackDuringPartialFailureDoesNotInheritStaleProgress(t *testing.T) {
	start := time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)
	env := newRelEnv(t, start)
	const MB int64 = 1024 * 1024

	planA := env.createPlan(map[string]any{
		"name":             "部分失败套餐A",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1-A", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 2, Remark: "In2-A", PublicHost: "198.51.100.2", PublicPort: 443, TLSOverride: "tls"},
		},
	})
	planB := env.createPlan(map[string]any{
		"name":             "中转套餐B",
		"traffic_limit_gb": 150,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     4,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 4, Remark: "In4-B", PublicHost: "198.51.100.4", PublicPort: 443, TLSOverride: "tls"},
		},
	})

	alice := env.registerMember(planA.ID, "move_alice")
	bob := env.registerMember(planA.ID, "move_bob")
	dave := env.registerMember(planA.ID, "move_dave")
	charlie := env.registerMember(planA.ID, "move_charlie")

	// Start editing Plan A [1,2]@1x -> A' [1,3]@2x; alice, bob, dave succeed; charlie fails on in3 (leaving residual in3 if mid-delete)!
	env.mockXUI.mu.Lock()
	env.mockXUI.failDelEmail["move_charlie-in2"] = true // charlie adds in3 then fails deleting in2 -> residual in3!
	env.mockXUI.mu.Unlock()
	targetA := map[string]any{
		"name":             "部分失败套餐A-新版",
		"traffic_limit_gb": 80,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1-A", PublicHost: "198.51.100.1", PublicPort: 443, TLSOverride: "tls"},
			{InboundID: 3, Remark: "In3-A-New", PublicHost: "203.0.113.3", PublicPort: 443},
		},
	}
	resp, raw := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planA.ID), targetA)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 partial failure, got (%d): %s", resp.StatusCode, string(raw))
	}

	// 5a. Same-plan edit for synced bob carrying plan_id=planA.ID + status=disabled MUST keep bob on A' ([1,3]), NOT revert to BasePlan [1,2]!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, bob.ID), map[string]any{
		"plan_id": planA.ID,
		"status":  model.UserStatusDisabled,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same-plan status edit for bob (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	_, bobHasIn2 := env.mockXUI.clients["move_bob-in2"]
	_, bobHasIn3 := env.mockXUI.clients["move_bob-in3"]
	env.mockXUI.mu.Unlock()
	if bobHasIn2 || !bobHasIn3 {
		t.Fatalf("SAME-PLAN EDIT REVERT BUG: editing bob with plan_id=planA.ID reverted bob in 3x-ui to BasePlan! hasIn2=%v hasIn3=%v", bobHasIn2, bobHasIn3)
	}

	// 5b. Delete synced dave during partial failure -> scrubs dave from plan_sync_state!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodDelete, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, dave.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete synced dave (%d): %s", resp.StatusCode, string(raw))
	}
	cpAfterDel, _ := env.store.GetPlanSyncState(context.Background(), planA.ID)
	if cpAfterDel == nil || cpAfterDel.HasUserProgress(dave.ID) {
		t.Fatalf("deleted user dave must be scrubbed from plan_sync_state: %+v", cpAfterDel)
	}

	// 5c. Move synced alice OUT to Plan B, then BACK to Plan A during the partial failure!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, alice.ID), map[string]any{
		"plan_id": planB.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move alice A->B (%d): %s", resp.StatusCode, string(raw))
	}
	cpAfterOut, _ := env.store.GetPlanSyncState(context.Background(), planA.ID)
	if cpAfterOut == nil || cpAfterOut.HasUserProgress(alice.ID) {
		t.Fatalf("alice moving out of Plan A must be scrubbed from plan_sync_state: %+v", cpAfterOut)
	}
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, alice.ID), map[string]any{
		"plan_id": planA.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move alice B->A (%d): %s", resp.StatusCode, string(raw))
	}

	// Alice was provisioned on BasePlan A ([1,2]@1.0x). Verify:
	// 1. Sub serves BasePlan A (In2-A, NOT In3-A-New)!
	subStatus, subAlice := env.fetchSubDecoded(alice.SubToken)
	if subStatus != http.StatusOK || !strings.Contains(subAlice, "In2-A") || strings.Contains(subAlice, "In3-A-New") {
		t.Fatalf("STALE SYNC PROGRESS IN SUB BUG: alice moved back to Plan A gets wrong sub (%d): %s", subStatus, subAlice)
	}
	// 2. SyncOnce bills alice at BasePlan A (1.0x on [1,2]), NOT 2.0x on [1,3]!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["move_alice-in1"].Down += 4 * MB
	env.mockXUI.clients["move_alice-in2"].Down += 6 * MB
	env.mockXUI.mu.Unlock()
	if _, err := env.syncer.SyncOnce(context.Background(), start.Add(time.Minute)); err != nil {
		t.Fatalf("SyncOnce after alice moved back: %v", err)
	}
	aliceAfterSync, _ := env.store.GetUserByID(context.Background(), alice.ID)
	if aliceAfterSync.TrafficUsedBytes != 10*MB {
		t.Fatalf("STALE SYNC PROGRESS BILLING BUG: alice expected 10MB @ 1.0x on BasePlan A, got %d", aliceAfterSync.TrafficUsedBytes)
	}

	// 5d. Move charlie (who has residual in3 in 3x-ui!) OUT to Plan B -> MUST delete residual move_charlie-in3 without mis-billing it!
	env.mockXUI.mu.Lock()
	env.mockXUI.failDelEmail["move_charlie-in2"] = false
	env.mockXUI.clients["move_charlie-in3"].Down = 50 * MB // residual unbilled counter!
	env.mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, charlie.ID), map[string]any{
		"plan_id": planB.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move charlie with residual in3 to Plan B (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	_, charlieHasIn3 := env.mockXUI.clients["move_charlie-in3"]
	_, charlieHasIn4 := env.mockXUI.clients["move_charlie-in4"]
	env.mockXUI.mu.Unlock()
	if charlieHasIn3 || !charlieHasIn4 {
		t.Fatalf("moving charlie out of partially-failed plan must delete residual in3 and add in4: has3=%v has4=%v", charlieHasIn3, charlieHasIn4)
	}
	charlieAfterMove, _ := env.store.GetUserByID(context.Background(), charlie.ID)
	if charlieAfterMove.TrafficUsedBytes != 0 {
		t.Fatalf("residual unbilled in3 counter must NOT be billed when moving charlie out: used=%d", charlieAfterMove.TrafficUsedBytes)
	}

	// 5e. Retry PUT Plan A -> MUST migrate moved-back alice cleanly to A' ([1,3]@2x) and skip already-synced bob!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, planA.ID), targetA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry Plan A failed (%d): %s", resp.StatusCode, string(raw))
	}
	env.mockXUI.mu.Lock()
	_, aliceHasIn2 := env.mockXUI.clients["move_alice-in2"]
	_, aliceHasIn3 := env.mockXUI.clients["move_alice-in3"]
	env.mockXUI.mu.Unlock()
	if aliceHasIn2 || !aliceHasIn3 {
		t.Fatalf("STALE SYNC PROGRESS SKIP BUG: retry Plan A skipped moved-back alice! hasIn2=%v hasIn3=%v", aliceHasIn2, aliceHasIn3)
	}
	cpDone, _ := env.store.GetPlanSyncState(context.Background(), planA.ID)
	if cpDone != nil {
		t.Fatalf("expected checkpoint cleared after convergence, got %+v", cpDone)
	}
}
