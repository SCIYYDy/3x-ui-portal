package server_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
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

func TestAdminReassignUserPlanFullSyncAndIncrementalBillingE2E(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "plan_reassign.db"),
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
	currentNow := time.Date(2026, 10, 10, 8, 0, 0, 0, time.UTC)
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

	authMgr := auth.NewManagerWithTTL("plan-reassign-jwt-secret", false, cfg.SessionTTL)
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

	const MB int64 = 1024 * 1024
	const GB int64 = 1024 * 1024 * 1024

	// 1. Setup admin & 3x-ui settings
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "套餐切换 E2E 门户",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:          "套餐切换 E2E 门户",
		PublicBaseURL:     portalTS.URL,
		SubTitle:          "PlanSwitchSub",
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

	// 2. Create Plan A (200GB / 3 devices / monthly / 1.0x / valid 30d / inbound [1]),
	//    Plan B (500GB / 5 devices / every_30d / 2.0x / valid 90d / inbound [1, 2]),
	//    Plan Perm (300GB / 4 devices / none / 1.5x / valid 0=permanent / inbound [1]),
	//    Plan Tiny (0.05GB ~51.2MB / 1 device / none / 1.0x / valid 30d / inbound [1]) for exceed/recovery check.
	createPlan := func(payload map[string]any) model.Plan {
		r, b := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", payload)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create plan failed (%d): %s", r.StatusCode, string(b))
		}
		var out struct {
			Plan model.Plan `json:"plan"`
		}
		_ = json.Unmarshal(b, &out)
		return out.Plan
	}

	planA := createPlan(map[string]any{
		"name":             "标准团队版",
		"traffic_limit_gb": 200,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node-A1", PublicHost: "node1.example.com", PublicPort: 443},
		},
	})
	planB := createPlan(map[string]any{
		"name":             "高频专线版",
		"traffic_limit_gb": 500,
		"traffic_rate":     2.0,
		"valid_days":       90,
		"device_limit":     5,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node-B1", PublicHost: "node1.example.com", PublicPort: 443},
			{InboundID: 2, Remark: "Node-B2", PublicHost: "node2.example.com", PublicPort: 443},
		},
	})
	planPerm := createPlan(map[string]any{
		"name":             "长期内部版",
		"traffic_limit_gb": 300,
		"traffic_rate":     1.5,
		"valid_days":       0,
		"device_limit":     4,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node-P1", PublicHost: "node1.example.com", PublicPort: 443},
		},
	})
	planTiny := createPlan(map[string]any{
		"name":             "小额测试版",
		"traffic_limit_gb": 0.05, // ~51.2 MiB
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     1,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node-T1", PublicHost: "node1.example.com", PublicPort: 443},
		},
	})

	// 3. Register member on Plan A
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     "REASSIGN-INV",
		"plan_id":  planA.ID,
		"max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "REASSIGN-INV",
		"username":    "bob_plan",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register member failed (%d): %s", resp.StatusCode, string(raw))
	}
	var regResp struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &regResp)
	memberID := regResp.User.ID
	subToken := regResp.User.SubToken

	// Run 10 MiB raw traffic on inbound 1 at Plan A (1.0x) -> billed = 10 MiB
	mockXUI.mu.Lock()
	mockXUI.clients["bob_plan-in1"].Up = 2 * MB
	mockXUI.clients["bob_plan-in1"].Down = 8 * MB
	mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync 1 failed (%d): %s", resp.StatusCode, string(raw))
	}

	type dashPayload struct {
		User struct {
			Status            string     `json:"status"`
			PlanName          string     `json:"plan_name"`
			TrafficLimitBytes int64      `json:"traffic_limit_bytes"`
			TrafficUsedBytes  int64      `json:"traffic_used_bytes"`
			DeviceLimit       int        `json:"device_limit"`
			ExpiresAt         *time.Time `json:"expires_at"`
			NextResetAt       *time.Time `json:"next_reset_at"`
		} `json:"user"`
		Plan struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"plan"`
		NodeCount int `json:"node_count"`
	}
	fetchDashboard := func() dashPayload {
		r, b := doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/dashboard", nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("dashboard failed (%d): %s", r.StatusCode, string(b))
		}
		var d dashPayload
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatalf("unmarshal dashboard: %v", err)
		}
		return d
	}
	fetchSub := func() (*http.Response, string) {
		r, err := anonCli.Get(portalTS.URL + "/sub/" + subToken + "?format=v2ray")
		if err != nil {
			t.Fatalf("fetch sub: %v", err)
		}
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		decoded, _ := base64.StdEncoding.DecodeString(string(b))
		return r, string(decoded)
	}

	// 4. Switch Plan A -> Plan B (500GB / 5 devices / every_30d / 2.0x / 90d / inbounds [1,2])
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", portalTS.URL, memberID), map[string]any{
		"plan_id":             planB.ID,
		"apply_plan_defaults": true,
		"apply_plan_expiry":   true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch A->B failed (%d): %s", resp.StatusCode, string(raw))
	}

	wantExpB := nowFn().Add(90 * 24 * time.Hour)
	wantResetB := model.ComputeNextReset(nowFn(), model.ResetCycleEvery30d)

	dashB := fetchDashboard()
	if dashB.Plan.Name != "高频专线版" ||
		dashB.User.TrafficLimitBytes != 500*GB ||
		dashB.User.DeviceLimit != 5 ||
		dashB.User.TrafficUsedBytes != 10*MB ||
		dashB.NodeCount != 2 {
		t.Fatalf("dashboard after A->B mismatch: %+v", dashB)
	}
	if dashB.User.NextResetAt == nil || !dashB.User.NextResetAt.Equal(*wantResetB) {
		t.Fatalf("expected next_reset_at=%v after A->B, got %v", wantResetB, dashB.User.NextResetAt)
	}
	if dashB.User.ExpiresAt == nil || !dashB.User.ExpiresAt.Equal(wantExpB) {
		t.Fatalf("expected expires_at=%v after A->B, got %v", wantExpB, dashB.User.ExpiresAt)
	}

	// Check /api/member/nodes/status reflects 2 nodes immediately
	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/nodes/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member nodes status failed (%d): %s", resp.StatusCode, string(raw))
	}
	var nodesStatusB struct {
		Nodes []struct {
			InboundID int    `json:"inbound_id"`
			Name      string `json:"name"`
		} `json:"nodes"`
	}
	_ = json.Unmarshal(raw, &nodesStatusB)
	if len(nodesStatusB.Nodes) != 2 {
		t.Fatalf("expected 2 nodes in /api/member/nodes/status after A->B, got %+v", nodesStatusB.Nodes)
	}

	// Check /sub/{token} headers & decoded node list reflect Plan B immediately
	subRespB, subDecodedB := fetchSub()
	if subRespB.StatusCode != http.StatusOK {
		t.Fatalf("expected sub 200 after A->B, got %d", subRespB.StatusCode)
	}
	if got := subRespB.Header.Get("X-Traffic-Total"); got != strconv.FormatInt(500*GB, 10) {
		t.Fatalf("expected X-Traffic-Total=%d, got %q", 500*GB, got)
	}
	if got := subRespB.Header.Get("X-Traffic-Reset-Date"); got != wantResetB.Format("2006-01-02") {
		t.Fatalf("expected X-Traffic-Reset-Date=%s, got %q", wantResetB.Format("2006-01-02"), got)
	}
	if got := subRespB.Header.Get("X-Expire-Date"); got != wantExpB.Format("2006-01-02") {
		t.Fatalf("expected X-Expire-Date=%s, got %q", wantExpB.Format("2006-01-02"), got)
	}
	if got := subRespB.Header.Get("Subscription-Userinfo"); !strings.Contains(got, fmt.Sprintf("total=%d; expire=%d", 500*GB, wantExpB.Unix())) {
		t.Fatalf("unexpected Subscription-Userinfo after A->B: %q", got)
	}
	if !strings.Contains(subDecodedB, "node1.example.com:443") || !strings.Contains(subDecodedB, "node2.example.com:443") {
		t.Fatalf("expected both node1 and node2 in subscription after A->B, got:\n%s", subDecodedB)
	}

	// Check Mock 3x-ui: inbound 1 updated (LimitIP=5, ExpiryTime=wantExpB), inbound 2 added (LimitIP=5, ExpiryTime=wantExpB)
	mockXUI.mu.Lock()
	c1B, ok1B := mockXUI.clients["bob_plan-in1"]
	c2B, ok2B := mockXUI.clients["bob_plan-in2"]
	mockXUI.mu.Unlock()
	if !ok1B || !ok2B {
		t.Fatalf("expected both in1 and in2 clients in mock 3x-ui after A->B, got ok1=%v ok2=%v", ok1B, ok2B)
	}
	if c1B.LimitIP != 5 || c1B.ExpiryTime != wantExpB.UnixMilli() || !c1B.Enable {
		t.Fatalf("expected in1 updated to limitIp=5 expiry=%d enable=true, got %+v", wantExpB.UnixMilli(), c1B)
	}
	if c2B.LimitIP != 5 || c2B.ExpiryTime != wantExpB.UnixMilli() || !c2B.Enable || c2B.TotalGB != 0 {
		t.Fatalf("expected in2 added with limitIp=5 expiry=%d enable=true totalGB=0, got %+v", wantExpB.UnixMilli(), c2B)
	}

	// 5. Generate +20 MiB raw traffic on Plan B (2.0x): +5 MiB on in1 (up=+1, down=+4) & +15 MiB on in2 (up=+5, down=+10)
	//    Total raw on in1 = 15 MiB (up=3, down=12), on in2 = 15 MiB (up=5, down=10) => combined raw = 30 MiB.
	//    Billed delta = 20 MiB * 2.0 = 40 MiB => billed used = 10 + 40 = 50 MiB.
	mockXUI.mu.Lock()
	mockXUI.clients["bob_plan-in1"].Up = 3 * MB
	mockXUI.clients["bob_plan-in1"].Down = 12 * MB
	mockXUI.clients["bob_plan-in2"].Up = 5 * MB
	mockXUI.clients["bob_plan-in2"].Down = 10 * MB
	mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync on Plan B failed (%d): %s", resp.StatusCode, string(raw))
	}
	dashBAfterTraffic := fetchDashboard()
	if dashBAfterTraffic.User.TrafficUsedBytes != 50*MB {
		t.Fatalf("expected 50MB billed after +20MB at 2.0x, got %d", dashBAfterTraffic.User.TrafficUsedBytes)
	}

	// 6. Advance clock 1 day (and re-login since SessionTTL is 6h) and switch BACK Plan B -> Plan A
	//    (200GB / 3 devices / monthly / 1.0x / 30d / inbound [1] only)
	setClock(nowFn().Add(24 * time.Hour))
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/auth/login", map[string]any{
		"username": "admin",
		"password": "AdminPass123",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin re-login failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/login", map[string]any{
		"username": "bob_plan",
		"password": "MemberPass123",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member re-login failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", portalTS.URL, memberID), map[string]any{
		"plan_id": planA.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch B->A failed (%d): %s", resp.StatusCode, string(raw))
	}

	wantExpA := nowFn().Add(30 * 24 * time.Hour)
	wantResetA := model.ComputeNextReset(nowFn(), model.ResetCycleMonthly)

	dashA := fetchDashboard()
	if dashA.Plan.Name != "标准团队版" ||
		dashA.User.TrafficLimitBytes != 200*GB ||
		dashA.User.DeviceLimit != 3 ||
		dashA.User.TrafficUsedBytes != 50*MB ||
		dashA.NodeCount != 1 {
		t.Fatalf("dashboard after B->A mismatch: %+v", dashA)
	}
	if dashA.User.NextResetAt == nil || !dashA.User.NextResetAt.Equal(*wantResetA) {
		t.Fatalf("expected next_reset_at=%v after B->A, got %v", wantResetA, dashA.User.NextResetAt)
	}
	if dashA.User.ExpiresAt == nil || !dashA.User.ExpiresAt.Equal(wantExpA) {
		t.Fatalf("expected expires_at=%v after B->A, got %v", wantExpA, dashA.User.ExpiresAt)
	}

	// Verify /sub/{token} updated to Plan A & removed Node-B2
	subRespA, subDecodedA := fetchSub()
	if subRespA.StatusCode != http.StatusOK {
		t.Fatalf("expected sub 200 after B->A, got %d", subRespA.StatusCode)
	}
	if got := subRespA.Header.Get("X-Traffic-Total"); got != strconv.FormatInt(200*GB, 10) {
		t.Fatalf("expected X-Traffic-Total=%d after B->A, got %q", 200*GB, got)
	}
	if got := subRespA.Header.Get("X-Traffic-Reset-Date"); got != wantResetA.Format("2006-01-02") {
		t.Fatalf("expected X-Traffic-Reset-Date=%s after B->A, got %q", wantResetA.Format("2006-01-02"), got)
	}
	if got := subRespA.Header.Get("X-Expire-Date"); got != wantExpA.Format("2006-01-02") {
		t.Fatalf("expected X-Expire-Date=%s after B->A, got %q", wantExpA.Format("2006-01-02"), got)
	}
	if !strings.Contains(subDecodedA, "node1.example.com:443") || strings.Contains(subDecodedA, "node2.example.com:443") {
		t.Fatalf("expected ONLY node1 in subscription after B->A, got:\n%s", subDecodedA)
	}

	// Verify Mock 3x-ui: bob_plan-in2 DELETED, bob_plan-in1 updated to LimitIP=3, ExpiryTime=wantExpA
	mockXUI.mu.Lock()
	c1A, ok1A := mockXUI.clients["bob_plan-in1"]
	_, ok2A := mockXUI.clients["bob_plan-in2"]
	mockXUI.mu.Unlock()
	if !ok1A || ok2A {
		t.Fatalf("expected in1 retained and in2 deleted in mock 3x-ui after B->A, got ok1=%v ok2=%v", ok1A, ok2A)
	}
	if c1A.LimitIP != 3 || c1A.ExpiryTime != wantExpA.UnixMilli() || !c1A.Enable {
		t.Fatalf("expected in1 updated to limitIp=3 expiry=%d enable=true, got %+v", wantExpA.UnixMilli(), c1A)
	}

	// Verify DB raw baseline was reset to inbound 1's actual raw traffic (up=3MB, down=12MB = 15MB, NOT old 30MB!)
	bobDB, err := st.GetUserByID(context.Background(), memberID)
	if err != nil {
		t.Fatalf("get user from db: %v", err)
	}
	if bobDB.RawTrafficUpBytes != 3*MB || bobDB.RawTrafficDownBytes != 12*MB || bobDB.TrafficUsedBytes != 50*MB {
		t.Fatalf("expected raw baseline (3MB up, 12MB down) and billed 50MB after B->A, got %+v", bobDB)
	}

	// 7. CRITICAL incremental billing check after inbound shrink:
	//    First add +5 MiB on in1 (in1 total = 20 MiB, STILL < old combined raw 30 MiB!).
	//    If raw baseline had not been refreshed, syncer would treat 20 < 30 as reset and double-bill +20 MiB!
	mockXUI.mu.Lock()
	mockXUI.clients["bob_plan-in1"].Up = 4 * MB
	mockXUI.clients["bob_plan-in1"].Down = 16 * MB
	mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync after B->A (+5MB) failed (%d): %s", resp.StatusCode, string(raw))
	}
	dashAfter5 := fetchDashboard()
	if dashAfter5.User.TrafficUsedBytes != 55*MB {
		t.Fatalf("double-billing regression! expected 55MB (50+5*1.0x), got %d", dashAfter5.User.TrafficUsedBytes)
	}

	//    Add another +15 MiB on in1 (total +20 MiB since switch) -> billed = 55 + 15 = 70 MiB at 1.0x
	mockXUI.mu.Lock()
	mockXUI.clients["bob_plan-in1"].Up = 8 * MB
	mockXUI.clients["bob_plan-in1"].Down = 27 * MB
	mockXUI.mu.Unlock()
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sync after B->A (+15MB) failed (%d): %s", resp.StatusCode, string(raw))
	}
	dashAfter20 := fetchDashboard()
	if dashAfter20.User.TrafficUsedBytes != 70*MB {
		t.Fatalf("expected 70MB (50+20*1.0x), got %d", dashAfter20.User.TrafficUsedBytes)
	}

	// 8. Downgrade to Plan Tiny (~51.2 MiB limit while used=70 MiB) -> immediately traffic_exceeded & disabled in 3x-ui;
	//    then upgrade to Plan Perm (300 GiB, permanent) -> immediately recovers to active & enabled in 3x-ui with ExpiresAt=nil!
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", portalTS.URL, memberID), map[string]any{
		"plan_id": planTiny.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch to planTiny failed (%d): %s", resp.StatusCode, string(raw))
	}
	dashTiny := fetchDashboard()
	if dashTiny.User.Status != model.UserStatusTrafficExceeded {
		t.Fatalf("expected immediate traffic_exceeded when downgrading below used traffic, got %s", dashTiny.User.Status)
	}
	mockXUI.mu.Lock()
	if mockXUI.clients["bob_plan-in1"].Enable {
		mockXUI.mu.Unlock()
		t.Fatalf("expected 3x-ui client disabled immediately when downgraded into traffic_exceeded")
	}
	mockXUI.mu.Unlock()

	// Upgrade to permanent Plan Perm -> recovers to active, clears expiry, re-enables 3x-ui client
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", portalTS.URL, memberID), map[string]any{
		"plan_id": planPerm.ID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch to planPerm failed (%d): %s", resp.StatusCode, string(raw))
	}
	dashPerm := fetchDashboard()
	if dashPerm.User.Status != model.UserStatusActive || dashPerm.User.ExpiresAt != nil || dashPerm.User.NextResetAt != nil {
		t.Fatalf("expected active + permanent (nil expiry & reset) on planPerm, got %+v", dashPerm.User)
	}
	subRespPerm, _ := fetchSub()
	if subRespPerm.StatusCode != http.StatusOK || subRespPerm.Header.Get("X-Expire-Date") != "never" || subRespPerm.Header.Get("X-Traffic-Reset-Date") != "none" {
		t.Fatalf("expected sub 200 with X-Expire-Date=never X-Traffic-Reset-Date=none, got status=%d exp=%q reset=%q",
			subRespPerm.StatusCode, subRespPerm.Header.Get("X-Expire-Date"), subRespPerm.Header.Get("X-Traffic-Reset-Date"))
	}
	mockXUI.mu.Lock()
	if !mockXUI.clients["bob_plan-in1"].Enable || mockXUI.clients["bob_plan-in1"].ExpiryTime != 0 {
		mockXUI.mu.Unlock()
		t.Fatalf("expected 3x-ui client re-enabled with expiryTime=0 on planPerm, got %+v", mockXUI.clients["bob_plan-in1"])
	}
	mockXUI.mu.Unlock()

	// 9. Explicit manual override during plan switch (Plan Perm -> Plan B with manual traffic_limit_gb=350 & device_limit=8)
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", portalTS.URL, memberID), map[string]any{
		"plan_id":             planB.ID,
		"apply_plan_defaults": true,
		"apply_plan_expiry":   true,
		"traffic_limit_gb":    350,
		"device_limit":        8,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("switch with manual overrides failed (%d): %s", resp.StatusCode, string(raw))
	}
	dashOverride := fetchDashboard()
	if dashOverride.Plan.Name != "高频专线版" ||
		dashOverride.NodeCount != 2 ||
		dashOverride.User.TrafficLimitBytes != 350*GB ||
		dashOverride.User.DeviceLimit != 8 ||
		dashOverride.User.ExpiresAt == nil {
		t.Fatalf("manual override during plan switch mismatch: %+v", dashOverride)
	}
	mockXUI.mu.Lock()
	if mockXUI.clients["bob_plan-in1"].LimitIP != 8 || mockXUI.clients["bob_plan-in2"].LimitIP != 8 {
		mockXUI.mu.Unlock()
		t.Fatalf("expected manual device_limit=8 synced to both 3x-ui inbounds, got in1=%+v in2=%+v",
			mockXUI.clients["bob_plan-in1"], mockXUI.clients["bob_plan-in2"])
	}
	mockXUI.mu.Unlock()
}
