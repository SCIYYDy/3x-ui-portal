package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
)

func TestStageAAuthTTLDownloadAuthRateBillingAndHeadersE2E(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "stage_a.db"),
		DownloadsDir: filepath.Join(tmpDir, "downloads"),
		SessionTTL:   6 * time.Hour,
		SyncInterval: time.Minute,
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var clockMu sync.Mutex
	currentNow := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return currentNow
	}
	setClock := func(ts time.Time) {
		clockMu.Lock()
		currentNow = ts
		clockMu.Unlock()
	}

	authMgr := auth.NewManagerWithTTL("stage-a-e2e-jwt-secret", false, cfg.SessionTTL)
	authMgr.SetNowFunc(nowFn)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)
	srv.SetNowFunc(nowFn)

	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	mockXUI := newE2EMockXUI()
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	adminCli := newHTTPClient(t)
	memberCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	// 1. Setup admin & configure 3x-ui
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Stage A 门户",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}
	// Verify 6h session cookie Max-Age=21600
	var sawSessionCookie bool
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			sawSessionCookie = true
			if c.MaxAge != 21600 || !c.HttpOnly {
				t.Fatalf("expected portal_session MaxAge=21600 HttpOnly=true, got %+v", c)
			}
		}
	}
	if !sawSessionCookie {
		t.Fatalf("expected portal_session cookie on /api/setup")
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:          "Stage A 门户",
		PublicBaseURL:     portalTS.URL,
		SubTitle:          "StageA订阅",
		SubUpdateInterval: 12,
		XUI: model.XUIConfig{
			BaseURL:    xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   "e2e-v3-bearer-token",
			APIVersion: model.XUIAPIVersionV3,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 2. Plan traffic_rate boundary validation tests
	// 2a. Omitted traffic_rate defaults to 1.0
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", map[string]any{
		"name":             "默认倍率套餐",
		"traffic_limit_gb": 10,
		"valid_days":       30,
		"reset_cycle":      model.ResetCycleMonthly,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create default-rate plan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var defaultPlanResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &defaultPlanResp)
	if defaultPlanResp.Plan.TrafficRate != 1.0 {
		t.Fatalf("expected omitted traffic_rate to default to 1.0, got %v", defaultPlanResp.Plan.TrafficRate)
	}

	// 2b. Valid boundary values
	for i, rate := range []float64{1, 1.2, 1.8, 4, 11.2, 20} {
		resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", map[string]any{
			"name":             fmt.Sprintf("合法倍率_%d", i),
			"traffic_limit_gb": 10,
			"traffic_rate":     rate,
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("expected valid rate %v to succeed (201), got %d: %s", rate, resp.StatusCode, string(raw))
		}
	}

	// 2c. Invalid values MUST return 400 Bad Request
	for i, rate := range []float64{0, 0.9, 20.1, 1.25, -1} {
		resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", map[string]any{
			"name":             fmt.Sprintf("非法倍率_%d", i),
			"traffic_limit_gb": 10,
			"traffic_rate":     rate,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected invalid rate %v to fail with 400, got %d: %s", rate, resp.StatusCode, string(raw))
		}
	}

	// 3. Create E2E billing plan (1.0x initially, bound to inbound 1) & register member
	const MB int64 = 1024 * 1024
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", map[string]any{
		"name":             "增量倍率E2E套餐",
		"traffic_limit_gb": 10,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node1"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create e2e plan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var e2ePlanResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &e2ePlanResp)
	planID := e2ePlanResp.Plan.ID

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     "STAGE-A-INV",
		"plan_id":  planID,
		"max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "STAGE-A-INV",
		"username":    "alice_rate",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register member failed (%d): %s", resp.StatusCode, string(raw))
	}
	if strings.Contains(string(raw), "raw_traffic_") || strings.Contains(string(raw), "traffic_rate") {
		t.Fatalf("register response leaked raw traffic or rate: %s", string(raw))
	}
	var regResp struct {
		User  model.User `json:"user"`
		Token string     `json:"token"`
	}
	_ = json.Unmarshal(raw, &regResp)
	memberID := regResp.User.ID
	subToken := regResp.User.SubToken
	memberBearer := regResp.Token

	// Lower member's traffic limit to 200 MiB for clean E2E verification
	limit200MB := 200 * MB
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", portalTS.URL, memberID), map[string]any{
		"traffic_limit_bytes": limit200MB,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update member limit failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 4. Incremental billing E2E:
	// 4a. At 1.0x, run 100 MiB real traffic
	mockXUI.mu.Lock()
	mockXUI.clients["alice_rate-in1"].Up = 20 * MB
	mockXUI.clients["alice_rate-in1"].Down = 80 * MB
	mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync 1 failed (%d): %s", resp.StatusCode, string(raw))
	}

	// Verify subscription headers at 100 MiB used (still active)
	subResp, err := anonCli.Get(portalTS.URL + "/sub/" + subToken + "?format=v2ray")
	if err != nil {
		t.Fatalf("fetch sub 1: %v", err)
	}
	_, _ = io.ReadAll(subResp.Body)
	_ = subResp.Body.Close()
	if subResp.StatusCode != http.StatusOK {
		t.Fatalf("expected sub 200, got %d", subResp.StatusCode)
	}
	wantExpireDate := currentNow.Add(30 * 24 * time.Hour).Format("2006-01-02")
	wantResetDate := currentNow.Add(30 * 24 * time.Hour).Format("2006-01-02")
	if got := subResp.Header.Get("X-Traffic-Used"); got != strconv.FormatInt(100*MB, 10) {
		t.Fatalf("expected X-Traffic-Used=%d, got %q", 100*MB, got)
	}
	if got := subResp.Header.Get("X-Traffic-Total"); got != strconv.FormatInt(limit200MB, 10) {
		t.Fatalf("expected X-Traffic-Total=%d, got %q", limit200MB, got)
	}
	if got := subResp.Header.Get("X-Traffic-Reset-Date"); got != wantResetDate {
		t.Fatalf("expected X-Traffic-Reset-Date=%q, got %q", wantResetDate, got)
	}
	if got := subResp.Header.Get("X-Expire-Date"); got != wantExpireDate {
		t.Fatalf("expected X-Expire-Date=%q, got %q", wantExpireDate, got)
	}
	if got := subResp.Header.Get("Subscription-Userinfo"); !strings.Contains(got, fmt.Sprintf("upload=%d; download=%d; total=%d;", 20*MB, 80*MB, limit200MB)) {
		t.Fatalf("unexpected Subscription-Userinfo: %q", got)
	}

	// 4b. Change plan rate to 2.0x -> sync -> billed MUST remain 100 MiB
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", portalTS.URL, planID), map[string]any{
		"name":             "增量倍率E2E套餐",
		"traffic_limit_gb": 10,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node1"},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update plan rate to 2.0 failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, _ = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync 2 failed (%d)", resp.StatusCode)
	}

	// Verify member dashboard shows 100 MiB and NEVER exposes traffic_rate or raw_traffic_*
	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/dashboard", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member dashboard failed (%d): %s", resp.StatusCode, string(raw))
	}
	dashStr := string(raw)
	for _, forbidden := range []string{"traffic_rate", "raw_traffic_up_bytes", "raw_traffic_down_bytes"} {
		if strings.Contains(dashStr, forbidden) {
			t.Fatalf("member dashboard leaked forbidden field %q: %s", forbidden, dashStr)
		}
	}
	var dashResp struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &dashResp)
	if dashResp.User.TrafficUsedBytes != 100*MB {
		t.Fatalf("expected billed traffic unchanged at 100MB after rate change, got %d", dashResp.User.TrafficUsedBytes)
	}

	// Also verify /api/auth/me hides raw_traffic_*
	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/auth/me", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth me failed (%d): %s", resp.StatusCode, string(raw))
	}
	if strings.Contains(string(raw), "raw_traffic_") {
		t.Fatalf("/api/auth/me leaked raw traffic fields: %s", string(raw))
	}

	// 4c. Run +50 MiB real traffic (total raw = 150 MiB: up=30MB, down=120MB) at 2.0x -> billed becomes 200 MiB (up=40MB, down=160MB) -> auto-disabled!
	mockXUI.mu.Lock()
	mockXUI.clients["alice_rate-in1"].Up = 30 * MB
	mockXUI.clients["alice_rate-in1"].Down = 120 * MB
	mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync 3 failed (%d): %s", resp.StatusCode, string(raw))
	}

	// Admin user list shows billed=200MB AND raw=150MB, status=traffic_exceeded
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/users", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin list users failed (%d): %s", resp.StatusCode, string(raw))
	}
	var adminUsersResp struct {
		Users []model.User `json:"users"`
	}
	_ = json.Unmarshal(raw, &adminUsersResp)
	var aliceAdmin *model.User
	for i := range adminUsersResp.Users {
		if adminUsersResp.Users[i].ID == memberID {
			aliceAdmin = &adminUsersResp.Users[i]
			break
		}
	}
	if aliceAdmin == nil {
		t.Fatalf("alice_rate not found in admin users")
	}
	if aliceAdmin.TrafficUpBytes != 40*MB || aliceAdmin.TrafficDownBytes != 160*MB || aliceAdmin.TrafficUsedBytes != 200*MB {
		t.Fatalf("expected billed up=40MB down=160MB used=200MB, got %+v", aliceAdmin)
	}
	if aliceAdmin.RawTrafficUpBytes != 30*MB || aliceAdmin.RawTrafficDownBytes != 120*MB {
		t.Fatalf("expected raw up=30MB down=120MB, got %+v", aliceAdmin)
	}
	if aliceAdmin.Status != model.UserStatusTrafficExceeded {
		t.Fatalf("expected traffic_exceeded status, got %s", aliceAdmin.Status)
	}

	// 4d. Admin manual reset clears both billed & raw
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/users/%d/reset-traffic", portalTS.URL, memberID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin reset-traffic failed (%d): %s", resp.StatusCode, string(raw))
	}
	var resetUserResp struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &resetUserResp)
	if resetUserResp.User.TrafficUsedBytes != 0 || resetUserResp.User.RawTrafficUpBytes != 0 || resetUserResp.User.RawTrafficDownBytes != 0 || resetUserResp.User.Status != model.UserStatusActive {
		t.Fatalf("expected all billed & raw counters zeroed and active after reset, got %+v", resetUserResp.User)
	}

	// Verify subscription header reflects billed traffic with 2.0x multiplier and never leaks rate/raw
	mockXUI.mu.Lock()
	mockXUI.clients["alice_rate-in1"].Up = 10 * MB
	mockXUI.clients["alice_rate-in1"].Down = 20 * MB
	mockXUI.mu.Unlock()
	resp, _ = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync after reset failed (%d)", resp.StatusCode)
	}
	subResp2, err := anonCli.Get(portalTS.URL + "/sub/" + subToken + "?format=v2ray")
	if err != nil {
		t.Fatalf("fetch sub 2: %v", err)
	}
	_, _ = io.ReadAll(subResp2.Body)
	_ = subResp2.Body.Close()
	if subResp2.StatusCode != http.StatusOK {
		t.Fatalf("expected sub 200 after reset, got %d", subResp2.StatusCode)
	}
	// Raw = 10MB up + 20MB down; at 2.0x -> Billed = 20MB up + 40MB down = 60MB total
	if got := subResp2.Header.Get("X-Traffic-Used"); got != strconv.FormatInt(60*MB, 10) {
		t.Fatalf("expected billed X-Traffic-Used=%d (2.0x of 30MB), got %q", 60*MB, got)
	}
	if got := subResp2.Header.Get("Subscription-Userinfo"); !strings.Contains(got, fmt.Sprintf("upload=%d; download=%d; total=%d;", 20*MB, 40*MB, limit200MB)) {
		t.Fatalf("expected billed Subscription-Userinfo, got %q", got)
	}

	// 5. Download endpoint auth test (unauth=401, cookie=200, bearer=200)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("name", "AuthTestInstaller")
	_ = mw.WriteField("platform", "macos")
	fw, _ := mw.CreateFormFile("file", "client.dmg")
	payload := []byte("installer-binary-auth-check")
	_, _ = fw.Write(payload)
	_ = mw.Close()

	upReq, _ := http.NewRequest(http.MethodPost, portalTS.URL+"/api/admin/downloads", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := adminCli.Do(upReq)
	if err != nil {
		t.Fatalf("upload installer: %v", err)
	}
	upRaw, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload failed (%d): %s", upResp.StatusCode, string(upRaw))
	}
	var dlItem struct {
		Download struct {
			DownloadURL string `json:"download_url"`
		} `json:"download"`
	}
	_ = json.Unmarshal(upRaw, &dlItem)

	// Unauthenticated -> 401
	rUnauth, _ := anonCli.Get(portalTS.URL + dlItem.Download.DownloadURL)
	_ = rUnauth.Body.Close()
	if rUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated download, got %d", rUnauth.StatusCode)
	}

	// Bearer token -> 200
	bearerReq, _ := http.NewRequest(http.MethodGet, portalTS.URL+dlItem.Download.DownloadURL, nil)
	bearerReq.Header.Set("Authorization", "Bearer "+memberBearer)
	rBearer, err := anonCli.Do(bearerReq)
	if err != nil {
		t.Fatalf("bearer download: %v", err)
	}
	bearerBytes, _ := io.ReadAll(rBearer.Body)
	_ = rBearer.Body.Close()
	if rBearer.StatusCode != http.StatusOK || !bytes.Equal(bearerBytes, payload) {
		t.Fatalf("expected 200 exact payload with Bearer token, got status=%d len=%d", rBearer.StatusCode, len(bearerBytes))
	}

	// 6. 6h session TTL expiration -> 401 on protected endpoints
	// Advance to +5h59m -> still valid (200)
	setClock(currentNow.Add(6*time.Hour - time.Minute))
	resp, _ = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/auth/me", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected member session valid at 5h59m, got %d", resp.StatusCode)
	}

	// Advance past 6h (+2m => 6h01m) -> 401 Unauthorized on /api/auth/me, /api/member/dashboard, and /api/downloads/{id}/file
	setClock(currentNow.Add(2 * time.Minute))
	resp, _ = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/auth/me", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/auth/me after 6h TTL, got %d", resp.StatusCode)
	}
	resp, _ = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/dashboard", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/member/dashboard after 6h TTL, got %d", resp.StatusCode)
	}
	rExpDl, _ := memberCli.Get(portalTS.URL + dlItem.Download.DownloadURL)
	_ = rExpDl.Body.Close()
	if rExpDl.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on installer download after 6h TTL, got %d", rExpDl.StatusCode)
	}
}

func TestLegacyUpgradeFirstSyncDoesNotDoubleBill(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "legacy_sync.db")

	// Build a legacy DB without traffic_rate_x10 / raw_traffic_* and with pre-existing 100 MiB traffic
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	legacySQL := `
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at DATETIME NOT NULL);
CREATE TABLE plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, description TEXT NOT NULL DEFAULT '',
	traffic_limit_gb REAL NOT NULL DEFAULT 0, valid_days INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0, reset_cycle TEXT NOT NULL DEFAULT 'monthly',
	inbound_bindings_json TEXT NOT NULL DEFAULT '[]', created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
);
CREATE TABLE users (
	id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'member', status TEXT NOT NULL DEFAULT 'active',
	plan_id INTEGER REFERENCES plans(id) ON DELETE SET NULL, sub_token TEXT NOT NULL UNIQUE,
	client_uuid TEXT NOT NULL, xui_email TEXT NOT NULL UNIQUE,
	traffic_limit_bytes INTEGER NOT NULL DEFAULT 0, traffic_used_bytes INTEGER NOT NULL DEFAULT 0,
	traffic_up_bytes INTEGER NOT NULL DEFAULT 0, traffic_down_bytes INTEGER NOT NULL DEFAULT 0,
	device_limit INTEGER NOT NULL DEFAULT 0, devices_json TEXT NOT NULL DEFAULT '[]',
	expires_at DATETIME, next_reset_at DATETIME, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL
);
`
	if _, err := rawDB.Exec(legacySQL); err != nil {
		t.Fatalf("init legacy schema: %v", err)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	const MB int64 = 1024 * 1024
	if _, err := rawDB.Exec(`INSERT INTO plans(name, traffic_limit_gb, valid_days, device_limit, reset_cycle, inbound_bindings_json, created_at, updated_at) VALUES('旧套餐', 100, 30, 2, 'monthly', '[{"inbound_id":1,"remark":"Node1"}]', ?, ?)`, nowStr, nowStr); err != nil {
		t.Fatalf("insert plan: %v", err)
	}
	if _, err := rawDB.Exec(`
		INSERT INTO users(username, password_hash, role, status, plan_id, sub_token, client_uuid, xui_email,
			traffic_limit_bytes, traffic_used_bytes, traffic_up_bytes, traffic_down_bytes, device_limit, created_at, updated_at)
		VALUES('old_member', 'h', 'member', 'active', 1, 'tok_old', 'uuid-old', 'old_member', ?, ?, ?, ?, 2, ?, ?)
	`, 100*1024*MB, 100*MB, 30*MB, 70*MB, nowStr, nowStr); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	_ = rawDB.Close()

	// Upgrade via store.Open
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open upgrade: %v", err)
	}
	defer st.Close()

	mockXUI := newE2EMockXUI()
	mockXUI.clients["old_member-in1"] = &e2eClient{
		InboundID: 1,
		UUID:      "uuid-old",
		Email:     "old_member-in1",
		Enable:    true,
		Up:        30 * MB,
		Down:      70 * MB,
	}
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	settings := store.DefaultSiteSettings()
	settings.XUI = model.XUIConfig{
		BaseURL:    xuiTS.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   "e2e-v3-bearer-token",
		APIVersion: model.XUIAPIVersionV3,
	}
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	sy := syncer.New(st, time.Minute, nil)
	if _, err := sy.SyncOnce(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("first sync after upgrade: %v", err)
	}

	u, err := st.GetUserByUsername(ctx, "old_member")
	if err != nil {
		t.Fatalf("reload old_member: %v", err)
	}
	// Historical 100 MiB MUST NOT be double-billed to 200 MiB!
	if u.TrafficUpBytes != 30*MB || u.TrafficDownBytes != 70*MB || u.TrafficUsedBytes != 100*MB {
		t.Fatalf("double-billing detected on first sync after upgrade: %+v", u)
	}
	if u.RawTrafficUpBytes != 30*MB || u.RawTrafficDownBytes != 70*MB {
		t.Fatalf("raw traffic mismatch after upgrade sync: %+v", u)
	}
}
