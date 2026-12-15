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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	_ "modernc.org/sqlite"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
)

type chaosEnv struct {
	t         *testing.T
	tmpDir    string
	cfg       config.Config
	store     *store.Store
	authMgr   *auth.Manager
	syncer    *syncer.Syncer
	srv       *server.Server
	portalTS  *httptest.Server
	mockXUI   *e2eMockXUI
	xuiTS     *httptest.Server
	adminCli  *http.Client
	memberCli *http.Client
	anonCli   *http.Client

	clockMu sync.Mutex
	now     time.Time
}

func newChaosEnv(t *testing.T, start time.Time) *chaosEnv {
	t.Helper()
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "chaos.db"),
		DownloadsDir: filepath.Join(tmpDir, "downloads"),
		SessionTTL:   6 * time.Hour,
		SyncInterval: time.Minute,
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	env := &chaosEnv{
		t:         t,
		tmpDir:    tmpDir,
		cfg:       cfg,
		store:     st,
		now:       start.UTC(),
		adminCli:  newHTTPClient(t),
		memberCli: newHTTPClient(t),
		anonCli:   &http.Client{},
	}
	nowFn := env.nowFn

	env.authMgr = auth.NewManagerWithTTL("chaos-jwt-secret-key", false, cfg.SessionTTL)
	env.authMgr.SetNowFunc(nowFn)
	env.syncer = syncer.New(st, cfg.SyncInterval, nil)
	env.srv = server.New(cfg, st, env.authMgr, env.syncer, nil, nil)
	env.srv.SetNowFunc(nowFn)

	env.portalTS = httptest.NewServer(env.srv)
	t.Cleanup(env.portalTS.Close)

	env.mockXUI = newE2EMockXUI()
	env.xuiTS = httptest.NewServer(env.mockXUI)
	t.Cleanup(env.xuiTS.Close)

	resp, raw := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Chaos QA 门户",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, env.portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:              "Chaos QA 门户",
		PublicBaseURL:         env.portalTS.URL,
		SubTitle:              "ChaosSub",
		SubUpdateInterval:     12,
		HWIDEnforceMode:       model.HWIDModeStrict,
		SelfUnbindWeeklyLimit: 2,
		XUI: model.XUIConfig{
			BaseURL:    env.xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   "e2e-v3-bearer-token",
			APIVersion: model.XUIAPIVersionV3,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings failed (%d): %s", resp.StatusCode, string(raw))
	}
	return env
}

func (e *chaosEnv) nowFn() time.Time {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	return e.now
}

func (e *chaosEnv) setClock(ts time.Time) {
	e.clockMu.Lock()
	e.now = ts.UTC()
	e.clockMu.Unlock()
}

func (e *chaosEnv) createPlan(payload map[string]any) model.Plan {
	e.t.Helper()
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/admin/plans", payload)
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create plan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Plan model.Plan `json:"plan"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatalf("unmarshal plan: %v", err)
	}
	return out.Plan
}

func (e *chaosEnv) createInvite(code string, planID int64, maxUses int) model.InviteCode {
	e.t.Helper()
	resp, raw := doJSONReq(e.t, e.adminCli, http.MethodPost, e.portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     code,
		"plan_id":  planID,
		"max_uses": maxUses,
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Invites []model.InviteCode `json:"invites"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Invites) == 0 {
		e.t.Fatalf("unmarshal invite: %v (%s)", err, string(raw))
	}
	return out.Invites[0]
}

func (e *chaosEnv) registerMember(cli *http.Client, inviteCode, username, password string) (model.User, string, []byte) {
	e.t.Helper()
	resp, raw := doJSONReq(e.t, cli, http.MethodPost, e.portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": inviteCode,
		"username":    username,
		"password":    password,
	})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("register %s failed (%d): %s", username, resp.StatusCode, string(raw))
	}
	var out struct {
		User  model.User `json:"user"`
		Token string     `json:"token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatalf("unmarshal register: %v", err)
	}
	return out.User, out.Token, raw
}

func uploadMultipartFile(t *testing.T, cli *http.Client, url, name, filename string, content []byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", name)
	_ = mw.WriteField("platform", "macos")
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write form content: %v", err)
	}
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, url, &buf)
	if err != nil {
		t.Fatalf("new upload req: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("do upload req: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, raw
}

func assertNoSensitiveBillingFields(t *testing.T, label, body string) {
	t.Helper()
	for _, forbidden := range []string{"raw_traffic_up_bytes", "raw_traffic_down_bytes", "traffic_rate", "password_hash"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("%s leaked forbidden field %q in body: %s", label, forbidden, body)
		}
	}
}

// 1. Auth, 6h Session TTL exact boundary, disabled user enforcement, JWT tampering, and full /api/admin/* RBAC matrix.
func TestChaosAuthSessionTTLDisabledUserAndRBAC(t *testing.T) {
	start := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	env := newChaosEnv(t, start)

	plan := env.createPlan(map[string]any{
		"name":             "RBAC测试套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.5,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "Node1"},
		},
	})
	inv := env.createInvite("RBAC-INV", plan.ID, 5)
	member, memberBearer, regRaw := env.registerMember(env.memberCli, inv.Code, "member_sec", "MemberPass123")
	assertNoSensitiveBillingFields(t, "POST /api/auth/register", string(regRaw))

	// Login response must also hide raw_traffic_* and traffic_rate
	resp, raw := doJSONReq(t, env.memberCli, http.MethodPost, env.portalTS.URL+"/api/auth/login", map[string]any{
		"username": "member_sec",
		"password": "MemberPass123",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member login failed (%d): %s", resp.StatusCode, string(raw))
	}
	assertNoSensitiveBillingFields(t, "POST /api/auth/login", string(raw))

	// /api/auth/me and /api/member/dashboard must never leak raw_traffic_* or traffic_rate
	for _, ep := range []string{"/api/auth/me", "/api/member/dashboard"} {
		r, b := doJSONReq(t, env.memberCli, http.MethodGet, env.portalTS.URL+ep, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("%s failed (%d): %s", ep, r.StatusCode, string(b))
		}
		assertNoSensitiveBillingFields(t, "GET "+ep, string(b))
	}

	// Upload a local installer and bind a device to member_sec before disabling
	upResp, upRaw := uploadMultipartFile(t, env.adminCli, env.portalTS.URL+"/api/admin/downloads", "SecApp", "secapp.dmg", []byte("installer-bytes-123"))
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload installer failed (%d): %s", upResp.StatusCode, string(upRaw))
	}
	var dlCreated struct {
		Download struct {
			ID          int64  `json:"id"`
			DownloadURL string `json:"download_url"`
		} `json:"download"`
	}
	_ = json.Unmarshal(upRaw, &dlCreated)

	subReq, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+member.SubToken, nil)
	subReq.Header.Set("X-HWID", "HWID-BEFORE-BAN")
	subResp, err := env.anonCli.Do(subReq)
	if err != nil {
		t.Fatalf("bind device via sub: %v", err)
	}
	_ = subResp.Body.Close()
	if subResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 sub before ban, got %d", subResp.StatusCode)
	}
	devs, err := env.store.ListUserDevices(context.Background(), member.ID)
	if err != nil || len(devs) != 1 {
		t.Fatalf("expected 1 bound device, got %d (err=%v)", len(devs), err)
	}

	// Admin disables member_sec while member_sec still holds unexpired Cookie + Bearer token!
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, member.ID), map[string]any{
		"status": model.UserStatusDisabled,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable member failed (%d): %s", resp.StatusCode, string(raw))
	}

	// Disabled member MUST be blocked (403) on downloads/file, reset-sub, devices list/unbind, password change, and /sub
	disabledBlocked := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, dlCreated.Download.DownloadURL, nil},
		{http.MethodPost, "/api/member/reset-sub", nil},
		{http.MethodGet, "/api/member/devices", nil},
		{http.MethodDelete, fmt.Sprintf("/api/member/devices/%d", devs[0].ID), nil},
		{http.MethodPost, "/api/auth/password", map[string]any{"old_password": "MemberPass123", "new_password": "NewPass456"}},
	}
	for _, tc := range disabledBlocked {
		// Via session cookie
		rCookie, bCookie := doJSONReq(t, env.memberCli, tc.method, env.portalTS.URL+tc.path, tc.body)
		if rCookie.StatusCode != http.StatusForbidden {
			t.Fatalf("disabled member via cookie %s %s expected 403, got %d: %s", tc.method, tc.path, rCookie.StatusCode, string(bCookie))
		}
		// Via Bearer token
		var bodyReader io.Reader
		if tc.body != nil {
			b, _ := json.Marshal(tc.body)
			bodyReader = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(tc.method, env.portalTS.URL+tc.path, bodyReader)
		req.Header.Set("Authorization", "Bearer "+memberBearer)
		if tc.body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rBearer, err := env.anonCli.Do(req)
		if err != nil {
			t.Fatalf("disabled bearer req %s %s: %v", tc.method, tc.path, err)
		}
		bBearer, _ := io.ReadAll(rBearer.Body)
		_ = rBearer.Body.Close()
		if rBearer.StatusCode != http.StatusForbidden {
			t.Fatalf("disabled member via bearer %s %s expected 403, got %d: %s", tc.method, tc.path, rBearer.StatusCode, string(bBearer))
		}
	}

	// Verify /sub/{token} is 403 for disabled member and device was NOT cleared
	subBanResp, _ := env.anonCli.Get(env.portalTS.URL + "/sub/" + member.SubToken)
	_ = subBanResp.Body.Close()
	if subBanResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on /sub for disabled member, got %d", subBanResp.StatusCode)
	}

	// Re-enable member to test full RBAC matrix and exact 6h TTL boundary
	resp, raw = doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, member.ID), map[string]any{
		"status": model.UserStatusActive,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enable member failed (%d): %s", resp.StatusCode, string(raw))
	}

	// Full /api/admin/* RBAC matrix: normal member MUST get 403 on EVERY admin endpoint!
	adminEndpoints := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/admin/overview", nil},
		{http.MethodGet, "/api/admin/settings", nil},
		{http.MethodPut, "/api/admin/settings", map[string]any{"site_name": "Hacked"}},
		{http.MethodPost, "/api/admin/xui/test", map[string]any{}},
		{http.MethodGet, "/api/admin/xui/inbounds", nil},
		{http.MethodPost, "/api/admin/xui/inbounds", map[string]any{"port": 12345, "protocol": "vless"}},
		{http.MethodPut, "/api/admin/xui/inbounds/1", map[string]any{"port": 12345, "protocol": "vless"}},
		{http.MethodPost, "/api/admin/xui/inbounds/1/enable", map[string]any{"enable": false}},
		{http.MethodPost, "/api/admin/xui/inbounds/1/reset-traffic", nil},
		{http.MethodDelete, "/api/admin/xui/inbounds/1", nil},
		{http.MethodPost, "/api/admin/sync", nil},
		{http.MethodGet, "/api/admin/nodes/status", nil},
		{http.MethodPost, "/api/admin/nodes/probe", nil},
		{http.MethodGet, "/api/admin/plans", nil},
		{http.MethodPost, "/api/admin/plans", map[string]any{"name": "HackPlan"}},
		{http.MethodPut, fmt.Sprintf("/api/admin/plans/%d", plan.ID), map[string]any{"name": "HackPlan"}},
		{http.MethodDelete, fmt.Sprintf("/api/admin/plans/%d", plan.ID), nil},
		{http.MethodGet, "/api/admin/invites", nil},
		{http.MethodPost, "/api/admin/invites", map[string]any{"plan_id": plan.ID}},
		{http.MethodPost, fmt.Sprintf("/api/admin/invites/%d/revoke", inv.ID), nil},
		{http.MethodDelete, fmt.Sprintf("/api/admin/invites/%d", inv.ID), nil},
		{http.MethodGet, fmt.Sprintf("/api/admin/invites/%d/usages", inv.ID), nil},
		{http.MethodGet, "/api/admin/users", nil},
		{http.MethodPut, fmt.Sprintf("/api/admin/users/%d", member.ID), map[string]any{"status": "active"}},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-traffic", member.ID), nil},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-sub", member.ID), nil},
		{http.MethodPost, fmt.Sprintf("/api/admin/users/%d/reset-password", member.ID), map[string]any{"new_password": "hacked123"}},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", member.ID), nil},
		{http.MethodGet, fmt.Sprintf("/api/admin/users/%d/devices", member.ID), nil},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/devices/%d", member.ID, devs[0].ID), nil},
		{http.MethodDelete, fmt.Sprintf("/api/admin/users/%d/devices", member.ID), nil},
		{http.MethodGet, "/api/admin/tutorials", nil},
		{http.MethodPost, "/api/admin/tutorials", map[string]any{"title": "Hack"}},
		{http.MethodPut, "/api/admin/tutorials/1", map[string]any{"title": "Hack"}},
		{http.MethodDelete, "/api/admin/tutorials/1", nil},
		{http.MethodGet, "/api/admin/downloads", nil},
		{http.MethodPost, "/api/admin/downloads", map[string]any{"name": "Hack", "external_url": "https://example.com/x"}},
		{http.MethodPut, fmt.Sprintf("/api/admin/downloads/%d", dlCreated.Download.ID), map[string]any{"name": "Hack"}},
		{http.MethodDelete, fmt.Sprintf("/api/admin/downloads/%d", dlCreated.Download.ID), nil},
		{http.MethodGet, "/api/admin/traffic/summary", nil},
		{http.MethodGet, "/api/admin/traffic/non-node/top", nil},
		{http.MethodPost, "/api/admin/traffic/sample", nil},
	}
	for _, tc := range adminEndpoints {
		r, b := doJSONReq(t, env.memberCli, tc.method, env.portalTS.URL+tc.path, tc.body)
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("RBAC breach! member %s %s expected 403, got %d: %s", tc.method, tc.path, r.StatusCode, string(b))
		}
	}

	// Tampered / malformed JWT attack vectors -> ALL 401
	algNone := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte(`{"uid":1,"username":"admin","role":"admin","exp":4102444800}`)) + "."
	wrongMgr := auth.NewManager("different-secret", false)
	wrongMgr.SetNowFunc(env.nowFn)
	wrongSig, _ := wrongMgr.Sign(1, "admin", "admin")
	noExpTok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, auth.Claims{
		UserID: 1, Username: "admin", Role: "admin",
	}).SignedString([]byte("chaos-jwt-secret-key"))

	badAuthRequests := []struct {
		name   string
		cookie string
		bearer string
	}{
		{"alg=none", "", algNone},
		{"wrong_sig", "", wrongSig},
		{"missing_exp", "", noExpTok},
		{"empty_bearer", "", ""},
		{"corrupt_cookie", "not.a.valid.jwt", ""},
		{"garbage_bearer", "", "eyJhbGciOiJIUzI1NiJ9.corrupt.sig"},
	}
	for _, tc := range badAuthRequests {
		req, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/api/auth/me", nil)
		if tc.cookie != "" {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tc.cookie})
		}
		if tc.bearer != "" || tc.name == "empty_bearer" {
			req.Header.Set("Authorization", "Bearer "+tc.bearer)
		}
		r, err := env.anonCli.Do(req)
		if err != nil {
			t.Fatalf("bad auth req %s: %v", tc.name, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("bad auth %s expected 401, got %d", tc.name, r.StatusCode)
		}
	}

	// Exact 6h TTL boundary: 5h59m59s valid (200), 6h00m01s expired (401)
	env.setClock(start.Add(6*time.Hour - time.Second))
	rValid, _ := doJSONReq(t, env.memberCli, http.MethodGet, env.portalTS.URL+"/api/auth/me", nil)
	if rValid.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 at 5h59m59s, got %d", rValid.StatusCode)
	}
	env.setClock(start.Add(6*time.Hour + time.Second))
	for _, ep := range []string{"/api/auth/me", "/api/member/dashboard", dlCreated.Download.DownloadURL} {
		rExp, _ := doJSONReq(t, env.memberCli, http.MethodGet, env.portalTS.URL+ep, nil)
		if rExp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 at 6h00m01s on %s, got %d", ep, rExp.StatusCode)
		}
	}
}

// 2. Installer download boundaries: unauth 401, path traversal, symlink escape, missing record, empty upload, oversized upload, external mode.
func TestChaosDownloadSecurityPathTraversalSymlinkAndUploadLimits(t *testing.T) {
	start := time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)
	env := newChaosEnv(t, start)
	env.srv.SetMaxUploadBytes(2048) // 2 KiB cap for fast deterministic oversized upload test

	// 2a. Upload 0-byte empty file -> MUST be rejected (400)
	resp, raw := uploadMultipartFile(t, env.adminCli, env.portalTS.URL+"/api/admin/downloads", "EmptyApp", "empty.dmg", []byte{})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for 0-byte upload, got %d: %s", resp.StatusCode, string(raw))
	}

	// 2b. Upload oversized file (4 KiB > 2 KiB limit) -> MUST be rejected (413)
	bigPayload := bytes.Repeat([]byte("A"), 4096)
	resp, raw = uploadMultipartFile(t, env.adminCli, env.portalTS.URL+"/api/admin/downloads", "TooBigApp", "big.dmg", bigPayload)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d: %s", resp.StatusCode, string(raw))
	}

	// 2c. Upload valid file & verify unauth -> 401, auth -> 200
	validBytes := []byte("safe-installer-content")
	resp, raw = uploadMultipartFile(t, env.adminCli, env.portalTS.URL+"/api/admin/downloads", "GoodApp", "good.dmg", validBytes)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("valid upload failed (%d): %s", resp.StatusCode, string(raw))
	}
	var goodDL struct {
		Download model.DownloadItem `json:"download"`
	}
	_ = json.Unmarshal(raw, &goodDL)

	unauthResp, _ := env.anonCli.Get(fmt.Sprintf("%s/api/downloads/%d/file", env.portalTS.URL, goodDL.Download.ID))
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth download, got %d", unauthResp.StatusCode)
	}

	// 2d. Non-existent & invalid IDs
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/downloads/999999/file", http.StatusNotFound},
		{"/api/downloads/0/file", http.StatusBadRequest},
		{"/api/downloads/-5/file", http.StatusBadRequest},
		{"/api/downloads/abc/file", http.StatusBadRequest},
	} {
		r, _ := doJSONReq(t, env.adminCli, http.MethodGet, env.portalTS.URL+tc.path, nil)
		if r.StatusCode != tc.want {
			t.Fatalf("GET %s expected %d, got %d", tc.path, tc.want, r.StatusCode)
		}
	}

	// 2e. Path traversal in DB stored_name -> MUST return 404 (never serve /etc/passwd or parent files!)
	outsideSecret := filepath.Join(env.tmpDir, "outside_secret.txt")
	if err := os.WriteFile(outsideSecret, []byte("TOP_SECRET_DATA"), 0o600); err != nil {
		t.Fatalf("write outside secret: %v", err)
	}
	for i, evilName := range []string{"../../etc/passwd", "../outside_secret.txt", "/etc/passwd", `..\outside_secret.txt`} {
		item, err := env.store.CreateDownload(context.Background(), model.DownloadItem{
			Name:        fmt.Sprintf("Traversal-%d", i),
			StorageMode: model.StorageModeLocal,
			FileName:    "evil.bin",
			StoredName:  evilName,
		})
		if err != nil {
			t.Fatalf("seed traversal download %d: %v", i, err)
		}
		r, body := doJSONReq(t, env.adminCli, http.MethodGet, fmt.Sprintf("%s/api/downloads/%d/file", env.portalTS.URL, item.ID), nil)
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("path traversal %q expected 404, got %d (%s)", evilName, r.StatusCode, string(body))
		}
		if strings.Contains(string(body), "TOP_SECRET_DATA") || strings.Contains(string(body), "root:") {
			t.Fatalf("path traversal %q leaked file contents!", evilName)
		}
	}

	// 2f. Symlink escape inside DownloadsDir pointing to outsideSecret -> MUST return 404!
	if err := os.MkdirAll(env.cfg.DownloadsDir, 0o755); err != nil {
		t.Fatalf("mkdir downloads: %v", err)
	}
	symlinkName := "escape_symlink.dmg"
	symlinkPath := filepath.Join(env.cfg.DownloadsDir, symlinkName)
	if err := os.Symlink(outsideSecret, symlinkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	symItem, err := env.store.CreateDownload(context.Background(), model.DownloadItem{
		Name:        "SymlinkEscape",
		StorageMode: model.StorageModeLocal,
		FileName:    "escape.dmg",
		StoredName:  symlinkName,
	})
	if err != nil {
		t.Fatalf("seed symlink download: %v", err)
	}
	rSym, bodySym := doJSONReq(t, env.adminCli, http.MethodGet, fmt.Sprintf("%s/api/downloads/%d/file", env.portalTS.URL, symItem.ID), nil)
	if rSym.StatusCode != http.StatusNotFound {
		t.Fatalf("symlink escape expected 404, got %d: %s", rSym.StatusCode, string(bodySym))
	}
	if strings.Contains(string(bodySym), "TOP_SECRET_DATA") {
		t.Fatalf("CRITICAL: symlink escape leaked outside secret file!")
	}

	// 2g. External download mode: reject unsafe schemes (javascript:, file://), allow https:// redirect (302)
	for _, badURL := range []string{"javascript:alert(1)", "file:///etc/passwd", "ftp://example.com/a.zip"} {
		r, b := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/downloads", map[string]any{
			"name":         "EvilExt",
			"external_url": badURL,
		})
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for unsafe external_url %q, got %d: %s", badURL, r.StatusCode, string(b))
		}
	}

	rExtCreate, bExtCreate := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/downloads", map[string]any{
		"name":         "ValidExt",
		"external_url": "https://cdn.example.com/app-v1.dmg",
	})
	if rExtCreate.StatusCode != http.StatusCreated {
		t.Fatalf("create valid external download failed (%d): %s", rExtCreate.StatusCode, string(bExtCreate))
	}
	var extDL struct {
		Download model.DownloadItem `json:"download"`
	}
	_ = json.Unmarshal(bExtCreate, &extDL)

	noRedirectCli := &http.Client{
		Jar: env.adminCli.Jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	rRedirect, err := noRedirectCli.Get(fmt.Sprintf("%s/api/downloads/%d/file", env.portalTS.URL, extDL.Download.ID))
	if err != nil {
		t.Fatalf("external download redirect req: %v", err)
	}
	_ = rRedirect.Body.Close()
	if rRedirect.StatusCode != http.StatusFound || rRedirect.Header.Get("Location") != "https://cdn.example.com/app-v1.dmg" {
		t.Fatalf("expected 302 redirect to external URL, got status=%d location=%q", rRedirect.StatusCode, rRedirect.Header.Get("Location"))
	}
}

// 3. Registration/password boundaries, case-insensitive duplicates, old password rejection, and 30-goroutine login brute-force rate limit.
func TestChaosRegisterPasswordBoundariesAndLoginRateLimitStorm(t *testing.T) {
	start := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	env := newChaosEnv(t, start)
	env.srv.SetRateLimits(20, 100, time.Minute) // 20 logins/min, generous reg limit for boundary suite

	plan := env.createPlan(map[string]any{
		"name":             "注册边界套餐",
		"traffic_limit_gb": 20,
		"traffic_rate":     1.0,
		"valid_days":       30,
	})
	inv := env.createInvite("REG-BOUND", plan.ID, 50)

	// Invalid usernames & passwords -> ALL 400 (never 500!)
	badRegs := []struct {
		name     string
		username string
		password string
	}{
		{"too_short_user", "ab", "ValidPass123"},
		{"too_long_user_33", strings.Repeat("a", 33), "ValidPass123"},
		{"spaces_only_user", "     ", "ValidPass123"},
		{"illegal_at_char", "alice@test", "ValidPass123"},
		{"illegal_slash", "alice/bob", "ValidPass123"},
		{"leading_dash", "-alice", "ValidPass123"},
		{"unicode_user", "张三测试用户", "ValidPass123"},
		{"short_password", "gooduser1", "12345"},
		{"spaces_only_password", "gooduser2", "        "},
		{"overlong_password_73b", "gooduser3", strings.Repeat("P", 73)},
		{"overlong_password_128b", "gooduser4", strings.Repeat("X", 128)},
	}
	for _, tc := range badRegs {
		cli := newHTTPClient(t)
		r, b := doJSONReq(t, cli, http.MethodPost, env.portalTS.URL+"/api/auth/register", map[string]any{
			"invite_code": inv.Code,
			"username":    tc.username,
			"password":    tc.password,
		})
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad register case %s expected 400, got %d: %s", tc.name, r.StatusCode, string(b))
		}
	}

	// Leading/trailing whitespace username trimmed & succeeds
	uTrim, _, _ := env.registerMember(env.memberCli, inv.Code, "  TrimUser_01  ", "InitialPass1")
	if uTrim.Username != "TrimUser_01" {
		t.Fatalf("expected trimmed username TrimUser_01, got %q", uTrim.Username)
	}

	// Case-insensitive duplicate usernames ("trimuser_01", "TRIMUSER_01", "Admin") -> 409 Conflict!
	for _, dup := range []string{"trimuser_01", "TRIMUSER_01", "Admin", "ADMIN"} {
		cli := newHTTPClient(t)
		r, b := doJSONReq(t, cli, http.MethodPost, env.portalTS.URL+"/api/auth/register", map[string]any{
			"invite_code": inv.Code,
			"username":    dup,
			"password":    "ValidPass123",
		})
		if r.StatusCode != http.StatusConflict {
			t.Fatalf("case-insensitive duplicate %q expected 409, got %d: %s", dup, r.StatusCode, string(b))
		}
	}

	// Change password: >72 bytes -> 400 (NOT 500!), valid new password succeeds & old password immediately rejected!
	rLongPw, bLongPw := doJSONReq(t, env.memberCli, http.MethodPost, env.portalTS.URL+"/api/auth/password", map[string]any{
		"old_password": "InitialPass1",
		"new_password": strings.Repeat("Z", 80),
	})
	if rLongPw.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for >72-byte change password, got %d: %s", rLongPw.StatusCode, string(bLongPw))
	}

	rChg, bChg := doJSONReq(t, env.memberCli, http.MethodPost, env.portalTS.URL+"/api/auth/password", map[string]any{
		"old_password": "InitialPass1",
		"new_password": "RotatedPass2",
	})
	if rChg.StatusCode != http.StatusOK {
		t.Fatalf("change password failed (%d): %s", rChg.StatusCode, string(bChg))
	}

	// Old password MUST fail (401), new password MUST succeed (200)
	rOldLogin, _ := doJSONReq(t, newHTTPClient(t), http.MethodPost, env.portalTS.URL+"/api/auth/login", map[string]any{
		"username": "TrimUser_01",
		"password": "InitialPass1",
	})
	if rOldLogin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old password after change, got %d", rOldLogin.StatusCode)
	}
	rNewLogin, bNewLogin := doJSONReq(t, newHTTPClient(t), http.MethodPost, env.portalTS.URL+"/api/auth/login", map[string]any{
		"username": "TrimUser_01",
		"password": "RotatedPass2",
	})
	if rNewLogin.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with new password, got %d: %s", rNewLogin.StatusCode, string(bNewLogin))
	}

	// 30 concurrent brute-force login attempts -> rate limiter (20/min) triggers 429 cleanly under -race!
	// Note: 2 logins already ran above in the same minute window, so 18 more pass (401) and 12 get 429.
	var unauthCount, rateLimitedCount, otherCount int32
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(30)
	for i := 0; i < 30; i++ {
		go func() {
			defer wg.Done()
			<-startCh
			body := bytes.NewBufferString(`{"username":"TrimUser_01","password":"WrongPassword"}`)
			req, _ := http.NewRequest(http.MethodPost, env.portalTS.URL+"/api/auth/login", body)
			req.Header.Set("Content-Type", "application/json")
			resp, err := env.anonCli.Do(req)
			if err != nil {
				atomic.AddInt32(&otherCount, 1)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				atomic.AddInt32(&unauthCount, 1)
			case http.StatusTooManyRequests:
				atomic.AddInt32(&rateLimitedCount, 1)
			default:
				atomic.AddInt32(&otherCount, 1)
			}
		}()
	}
	close(startCh)
	wg.Wait()

	if unauthCount != 18 || rateLimitedCount != 12 || otherCount != 0 {
		t.Fatalf("expected 18x 401 and 12x 429 under 30 concurrent logins, got 401=%d 429=%d other=%d",
			unauthCount, rateLimitedCount, otherCount)
	}
}

// 4. Plan multiplier JSON extremes + editing a 2.0x plan without traffic_rate MUST preserve 2.0x!
func TestChaosPlanRateJSONBoundariesAndPartialEditPreservation(t *testing.T) {
	start := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	env := newChaosEnv(t, start)

	// Valid edge rates
	for i, rate := range []float64{1.0, 1.1, 1.2, 1.8, 11.2, 19.9, 20.0} {
		p := env.createPlan(map[string]any{
			"name":             fmt.Sprintf("合法边界_%d", i),
			"traffic_limit_gb": 100,
			"traffic_rate":     rate,
		})
		if p.TrafficRate != rate {
			t.Fatalf("expected traffic_rate=%v, got %v", rate, p.TrafficRate)
		}
	}

	// Invalid numeric rates via JSON
	invalidRates := []float64{0, -1, 0.9, 0.9999, 20.0001, 20.1, 1.25, 1.05}
	for i, rate := range invalidRates {
		r, b := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/plans", map[string]any{
			"name":             fmt.Sprintf("非法数值_%d", i),
			"traffic_limit_gb": 10,
			"traffic_rate":     rate,
		})
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid rate %v expected 400, got %d: %s", rate, r.StatusCode, string(b))
		}
	}

	// Invalid raw JSON payloads: NaN, +Inf, negative limit/days/devices, invalid reset_cycle
	rawBadPayloads := []string{
		`{"name":"BadNaN","traffic_limit_gb":10,"traffic_rate":NaN}`,
		`{"name":"BadInf","traffic_limit_gb":10,"traffic_rate":+Inf}`,
		`{"name":"BadNegGB","traffic_limit_gb":-10,"traffic_rate":1.0}`,
		`{"name":"BadNegDays","traffic_limit_gb":10,"valid_days":-5,"traffic_rate":1.0}`,
		`{"name":"BadNegDev","traffic_limit_gb":10,"device_limit":-1,"traffic_rate":1.0}`,
		`{"name":"BadCycle","traffic_limit_gb":10,"reset_cycle":"daily","traffic_rate":1.0}`,
	}
	for _, rawBody := range rawBadPayloads {
		req, _ := http.NewRequest(http.MethodPost, env.portalTS.URL+"/api/admin/plans", strings.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		resp, err := env.adminCli.Do(req)
		if err != nil {
			t.Fatalf("raw plan req: %v", err)
		}
		out, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad plan payload %s expected 400, got %d: %s", rawBody, resp.StatusCode, string(out))
		}
	}

	// Omitted traffic_rate on CREATE -> defaults to 1.0
	pDefault := env.createPlan(map[string]any{
		"name":             "新建缺省倍率",
		"traffic_limit_gb": 50,
	})
	if pDefault.TrafficRate != 1.0 {
		t.Fatalf("expected omitted rate on create = 1.0, got %v", pDefault.TrafficRate)
	}

	// CRITICAL REGRESSION: Edit a 2.0x plan WITHOUT traffic_rate in JSON -> MUST keep 2.0x (NOT reset to 1.0x!)
	p2x := env.createPlan(map[string]any{
		"name":             "双倍专线",
		"description":      "初始描述",
		"traffic_limit_gb": 200,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1"},
		},
	})
	rEdit, bEdit := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/plans/%d", env.portalTS.URL, p2x.ID), map[string]any{
		"name":             "双倍专线-改名",
		"description":      "更新描述但未传倍率",
		"traffic_limit_gb": 300,
		"valid_days":       30,
		"device_limit":     4,
	})
	if rEdit.StatusCode != http.StatusOK {
		t.Fatalf("edit 2.0x plan without traffic_rate failed (%d): %s", rEdit.StatusCode, string(bEdit))
	}
	var editedOut struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(bEdit, &editedOut)
	if editedOut.Plan.TrafficRate != 2.0 {
		t.Fatalf("CRITICAL REGRESSION: omitting traffic_rate on plan edit reset 2.0x -> %v!", editedOut.Plan.TrafficRate)
	}
	if editedOut.Plan.ResetCycle != model.ResetCycleEvery30d || len(editedOut.Plan.InboundBindings) != 1 {
		t.Fatalf("omitted reset_cycle or inbound_bindings unexpectedly clobbered: %+v", editedOut.Plan)
	}
}

// 5. Extreme plan reassignment chain: unsynced traffic settled at old rate before inbound removal,
// unlimited traffic (0 GB), permanent (valid_days=0), disabled user never unbanned even after expiry+sync+plan switch,
// and zero multiplier/raw leakage across V2Ray/Clash subscriptions & headers.
func TestChaosPlanReassignmentUnsyncedTrafficAndDisabledSafety(t *testing.T) {
	start := time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC)
	env := newChaosEnv(t, start)
	const MB int64 = 1024 * 1024

	planA := env.createPlan(map[string]any{
		"name":             "旧方案2x-单入站1",
		"traffic_limit_gb": 100,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleMonthly,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "in1.example.com", PublicPort: 443},
		},
	})
	planB := env.createPlan(map[string]any{
		"name":             "新方案1.5x-仅入站2",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     3,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 2, Remark: "In2", PublicHost: "in2.example.com", PublicPort: 443},
		},
	})
	planUnlimitedPerm := env.createPlan(map[string]any{
		"name":             "不限流量永久版",
		"traffic_limit_gb": 0,
		"traffic_rate":     3.0,
		"valid_days":       0,
		"device_limit":     5,
		"reset_cycle":      model.ResetCycleNone,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1", PublicHost: "in1.example.com", PublicPort: 443},
			{InboundID: 2, Remark: "In2", PublicHost: "in2.example.com", PublicPort: 443},
		},
	})

	inv := env.createInvite("REASSIGN-CHAOS", planA.ID, 5)
	member, _, _ := env.registerMember(env.memberCli, inv.Code, "unsynced_bob", "MemberPass123")

	// Generate 20 MiB UNSYNCED raw traffic (5 up, 15 down) on Plan A (2.0x, inbound 1) WITHOUT running SyncOnce!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["unsynced_bob-in1"].Up = 5 * MB
	env.mockXUI.clients["unsynced_bob-in1"].Down = 15 * MB
	env.mockXUI.mu.Unlock()

	// Immediately switch Plan A [in1, 2.0x] -> Plan B [in2 only, 1.5x]!
	// Unsynced 20 MiB MUST be settled at Plan A's 2.0x (= 40 MiB billed) BEFORE in1 is deleted!
	rSwitch, bSwitch := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, member.ID), map[string]any{
		"plan_id": planB.ID,
	})
	if rSwitch.StatusCode != http.StatusOK {
		t.Fatalf("switch A->B failed (%d): %s", rSwitch.StatusCode, string(bSwitch))
	}
	uAfterSwitch, _ := env.store.GetUserByID(context.Background(), member.ID)
	if uAfterSwitch.TrafficUpBytes != 10*MB || uAfterSwitch.TrafficDownBytes != 30*MB || uAfterSwitch.TrafficUsedBytes != 40*MB {
		t.Fatalf("unsynced traffic lost or mis-billed on plan switch! expected 10up/30down/40used MB, got %+v", uAfterSwitch)
	}
	if uAfterSwitch.RawTrafficUpBytes != 0 || uAfterSwitch.RawTrafficDownBytes != 0 {
		t.Fatalf("expected fresh 0 raw baseline on new inbound 2, got raw up=%d down=%d", uAfterSwitch.RawTrafficUpBytes, uAfterSwitch.RawTrafficDownBytes)
	}

	// Now generate +10 MiB raw on inbound 2 at Plan B's 1.5x -> billed += 15 MiB -> total billed = 55 MiB!
	env.mockXUI.mu.Lock()
	env.mockXUI.clients["unsynced_bob-in2"].Up = 4 * MB
	env.mockXUI.clients["unsynced_bob-in2"].Down = 6 * MB
	env.mockXUI.mu.Unlock()
	rSync, bSync := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/sync", nil)
	if rSync.StatusCode != http.StatusOK {
		t.Fatalf("sync after switch failed (%d): %s", rSync.StatusCode, string(bSync))
	}
	uAfterPlanBSync, _ := env.store.GetUserByID(context.Background(), member.ID)
	if uAfterPlanBSync.TrafficUsedBytes != 55*MB {
		t.Fatalf("expected 55MB billed (40MB from Plan A + 10MB*1.5 from Plan B), got %d", uAfterPlanBSync.TrafficUsedBytes)
	}

	// Verify V2Ray Base64, Clash YAML, and ALL HTTP headers NEVER leak traffic_rate or raw_traffic
	for _, format := range []string{"v2ray", "clash"} {
		req, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+member.SubToken+"?format="+format, nil)
		req.Header.Set("X-HWID", "SUB-LEAK-CHECK-1")
		subResp, err := env.anonCli.Do(req)
		if err != nil {
			t.Fatalf("fetch sub %s: %v", format, err)
		}
		rawBody, _ := io.ReadAll(subResp.Body)
		_ = subResp.Body.Close()
		if subResp.StatusCode != http.StatusOK {
			t.Fatalf("sub %s expected 200, got %d: %s", format, subResp.StatusCode, string(rawBody))
		}
		checkText := string(rawBody)
		if format == "v2ray" {
			if dec, err := base64.StdEncoding.DecodeString(checkText); err == nil {
				checkText += "\n" + string(dec)
			}
		}
		for k, vals := range subResp.Header {
			checkText += "\n" + k + ":" + strings.Join(vals, ",")
		}
		lower := strings.ToLower(checkText)
		if strings.Contains(lower, "traffic_rate") || strings.Contains(lower, "raw_traffic") {
			t.Fatalf("sub %s leaked rate/raw metadata: %s", format, checkText)
		}
		if subResp.Header.Get("X-Traffic-Used") != strconv.FormatInt(55*MB, 10) {
			t.Fatalf("sub %s X-Traffic-Used=%q, want %d", format, subResp.Header.Get("X-Traffic-Used"), 55*MB)
		}
	}

	// Switch to unlimited (0 GB) & permanent (valid_days=0) plan -> verify X-Traffic-Total=0 & X-Expire-Date=never
	rUnlim, bUnlim := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, member.ID), map[string]any{
		"plan_id": planUnlimitedPerm.ID,
	})
	if rUnlim.StatusCode != http.StatusOK {
		t.Fatalf("switch to unlimited/permanent failed (%d): %s", rUnlim.StatusCode, string(bUnlim))
	}
	reqPerm, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+member.SubToken, nil)
	reqPerm.Header.Set("X-HWID", "SUB-LEAK-CHECK-1")
	subPerm, err := env.anonCli.Do(reqPerm)
	if err != nil {
		t.Fatalf("fetch perm sub: %v", err)
	}
	_ = subPerm.Body.Close()
	if subPerm.StatusCode != http.StatusOK || subPerm.Header.Get("X-Traffic-Total") != "0" || subPerm.Header.Get("X-Expire-Date") != "never" || subPerm.Header.Get("X-Traffic-Reset-Date") != "none" {
		t.Fatalf("unexpected unlimited/permanent sub headers: status=%d total=%q exp=%q reset=%q",
			subPerm.StatusCode, subPerm.Header.Get("X-Traffic-Total"), subPerm.Header.Get("X-Expire-Date"), subPerm.Header.Get("X-Traffic-Reset-Date"))
	}

	// CRITICAL SAFETY: Manually disabled user MUST NEVER be unbanned by expiry+sync+plan-reassignment!
	memberBanned, _, _ := env.registerMember(newHTTPClient(t), inv.Code, "banned_bob", "MemberPass123")
	rBan, bBan := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, memberBanned.ID), map[string]any{
		"status": model.UserStatusDisabled,
	})
	if rBan.StatusCode != http.StatusOK {
		t.Fatalf("ban user failed (%d): %s", rBan.StatusCode, string(bBan))
	}
	// Advance clock past 30-day expiry and run SyncOnce (must NOT convert disabled -> expired!)
	env.setClock(start.Add(35 * 24 * time.Hour))
	// Re-login admin after 35-day clock jump
	rAdmLogin, _ := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/auth/login", map[string]any{
		"username": "admin", "password": "AdminPass123",
	})
	if rAdmLogin.StatusCode != http.StatusOK {
		t.Fatalf("admin re-login failed (%d)", rAdmLogin.StatusCode)
	}
	rSync2, _ := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/admin/sync", nil)
	if rSync2.StatusCode != http.StatusOK {
		t.Fatalf("sync after expiry failed (%d)", rSync2.StatusCode)
	}
	uBannedMid, _ := env.store.GetUserByID(context.Background(), memberBanned.ID)
	if uBannedMid.Status != model.UserStatusDisabled {
		t.Fatalf("REGRESSION: SyncOnce turned manually disabled user into %q!", uBannedMid.Status)
	}
	// Now switch the disabled user to unlimited permanent plan -> MUST STILL STAY DISABLED!
	rBanSwitch, bBanSwitch := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, memberBanned.ID), map[string]any{
		"plan_id": planUnlimitedPerm.ID,
	})
	if rBanSwitch.StatusCode != http.StatusOK {
		t.Fatalf("switch banned user plan failed (%d): %s", rBanSwitch.StatusCode, string(bBanSwitch))
	}
	uBannedFinal, _ := env.store.GetUserByID(context.Background(), memberBanned.ID)
	if uBannedFinal.Status != model.UserStatusDisabled {
		t.Fatalf("CRITICAL: switching plan accidentally unbanned disabled user -> %q!", uBannedFinal.Status)
	}
	env.mockXUI.mu.Lock()
	for _, k := range []string{"banned_bob-in1", "banned_bob-in2"} {
		if cl, ok := env.mockXUI.clients[k]; ok && cl.Enable {
			env.mockXUI.mu.Unlock()
			t.Fatalf("CRITICAL: 3x-ui client %s re-enabled for disabled user after plan switch!", k)
		}
	}
	env.mockXUI.mu.Unlock()

	// Invalid status on PUT /api/admin/users/{id} -> 400 Bad Request
	rBadStatus, _ := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, member.ID), map[string]any{
		"status": "super_invalid_status",
	})
	if rBadStatus.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid user status, got %d", rBadStatus.StatusCode)
	}
}

// 6. 20-round concurrent storm under -race: SyncOnce + ResetTraffic + UpdateUser + MemberResetSub simultaneously!
func TestChaosConcurrentSyncResetUpdateAndResetSubStorm(t *testing.T) {
	start := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)
	env := newChaosEnv(t, start)
	const MB int64 = 1024 * 1024

	plan1 := env.createPlan(map[string]any{
		"name":             "并发风暴套餐A",
		"traffic_limit_gb": 100,
		"traffic_rate":     1.5,
		"valid_days":       30,
		"device_limit":     3,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1"},
		},
	})
	plan2 := env.createPlan(map[string]any{
		"name":             "并发风暴套餐B",
		"traffic_limit_gb": 200,
		"traffic_rate":     2.0,
		"valid_days":       60,
		"device_limit":     5,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "In1"},
			{InboundID: 2, Remark: "In2"},
		},
	})
	inv := env.createInvite("STORM-CONC", plan1.ID, 5)
	member, memberBearer, _ := env.registerMember(env.memberCli, inv.Code, "race_user", "MemberPass123")
	_, adminBearer := func() (model.User, string) {
		r, b := doJSONReq(t, env.adminCli, http.MethodPost, env.portalTS.URL+"/api/auth/login", map[string]any{
			"username": "admin", "password": "AdminPass123",
		})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("admin login: %d", r.StatusCode)
		}
		var out struct {
			User  model.User `json:"user"`
			Token string     `json:"token"`
		}
		_ = json.Unmarshal(b, &out)
		return out.User, out.Token
	}()

	doBearer := func(method, url, bearer string, body any) int {
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, url, rdr)
		req.Header.Set("Authorization", "Bearer "+bearer)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := env.anonCli.Do(req)
		if err != nil {
			t.Errorf("concurrent req %s %s err: %v", method, url, err)
			return 0
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	var badStatus int32
	for round := 0; round < 20; round++ {
		env.mockXUI.mu.Lock()
		if c := env.mockXUI.clients["race_user-in1"]; c != nil {
			c.Up += MB
			c.Down += 2 * MB
		}
		if c := env.mockXUI.clients["race_user-in2"]; c != nil {
			c.Up += MB
			c.Down += MB
		}
		env.mockXUI.mu.Unlock()

		targetPlanID := plan2.ID
		if round%2 == 1 {
			targetPlanID = plan1.ID
		}

		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			if _, err := env.syncer.SyncOnce(context.Background(), env.nowFn()); err != nil {
				atomic.AddInt32(&badStatus, 1)
				t.Errorf("round %d SyncOnce err: %v", round, err)
			}
		}()
		go func() {
			defer wg.Done()
			st := doBearer(http.MethodPost, fmt.Sprintf("%s/api/admin/users/%d/reset-traffic", env.portalTS.URL, member.ID), adminBearer, nil)
			if st != http.StatusOK {
				atomic.AddInt32(&badStatus, 1)
				t.Errorf("round %d reset-traffic status=%d", round, st)
			}
		}()
		go func() {
			defer wg.Done()
			st := doBearer(http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, member.ID), adminBearer, map[string]any{
				"plan_id": targetPlanID,
			})
			if st != http.StatusOK {
				atomic.AddInt32(&badStatus, 1)
				t.Errorf("round %d update-user status=%d", round, st)
			}
		}()
		go func() {
			defer wg.Done()
			st := doBearer(http.MethodPost, env.portalTS.URL+"/api/member/reset-sub", memberBearer, nil)
			if st != http.StatusOK {
				atomic.AddInt32(&badStatus, 1)
				t.Errorf("round %d reset-sub status=%d", round, st)
			}
		}()
		wg.Wait()
	}

	if badStatus != 0 {
		t.Fatalf("concurrent storm encountered %d errors/non-200 responses", badStatus)
	}

	// Quiet check: reset traffic then run SyncOnce -> billed & raw MUST remain strictly 0 (no stale overwrite!)
	if st := doBearer(http.MethodPost, fmt.Sprintf("%s/api/admin/users/%d/reset-traffic", env.portalTS.URL, member.ID), adminBearer, nil); st != http.StatusOK {
		t.Fatalf("final reset-traffic failed: %d", st)
	}
	if _, err := env.syncer.SyncOnce(context.Background(), env.nowFn()); err != nil {
		t.Fatalf("final SyncOnce failed: %v", err)
	}
	finalUser, err := env.store.GetUserByID(context.Background(), member.ID)
	if err != nil {
		t.Fatalf("reload final user: %v", err)
	}
	if finalUser.TrafficUsedBytes != 0 || finalUser.RawTrafficUpBytes != 0 || finalUser.RawTrafficDownBytes != 0 {
		t.Fatalf("stale traffic leaked after final reset + sync: %+v", finalUser)
	}
}

// 7. Invite 50-goroutine storm, HWID 50-goroutine storm (device_limit=2), rolling 7d unbind HTTP boundaries,
// 10-goroutine concurrent unbind storm, and reset-sub old-token 404 + device clear + new UUID & 4 headers verification.
func TestChaosInviteHWIDUnbindAndResetSubStorm(t *testing.T) {
	start := time.Date(2026, 11, 7, 8, 0, 0, 500_000_000, time.UTC) // fractional second to exercise timestamp accuracy!
	env := newChaosEnv(t, start)
	env.srv.SetRateLimits(100, 100, time.Minute) // allow 50 concurrent registration requests from 127.0.0.1

	plan := env.createPlan(map[string]any{
		"name":             "风暴压测套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     1.0,
		"valid_days":       30,
		"device_limit":     2,
		"reset_cycle":      model.ResetCycleEvery30d,
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 1, Remark: "StormNode1", PublicHost: "storm1.example.com", PublicPort: 443},
		},
	})

	// 7a. 50 goroutines competing for 1 max_uses=1 invite via HTTP POST /api/auth/register
	invOne := env.createInvite("HTTP-50-TO-1", plan.ID, 1)
	var regCreated, regRejected, regOther int32
	var winnerUser model.User
	var winnerBearer string
	var winMu sync.Mutex

	startReg := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(50)
	for i := 0; i < 50; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-startReg
			payload, _ := json.Marshal(map[string]any{
				"invite_code": invOne.Code,
				"username":    fmt.Sprintf("racer_%02d", idx),
				"password":    "RacerPass123",
			})
			req, _ := http.NewRequest(http.MethodPost, env.portalTS.URL+"/api/auth/register", bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			resp, err := env.anonCli.Do(req)
			if err != nil {
				atomic.AddInt32(&regOther, 1)
				return
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusCreated:
				atomic.AddInt32(&regCreated, 1)
				var out struct {
					User  model.User `json:"user"`
					Token string     `json:"token"`
				}
				_ = json.Unmarshal(raw, &out)
				winMu.Lock()
				winnerUser = out.User
				winnerBearer = out.Token
				winMu.Unlock()
			case http.StatusBadRequest:
				atomic.AddInt32(&regRejected, 1)
			default:
				atomic.AddInt32(&regOther, 1)
			}
		}()
	}
	close(startReg)
	wg.Wait()

	if regCreated != 1 || regRejected != 49 || regOther != 0 {
		t.Fatalf("50-goroutine invite storm expected 1x 201 and 49x 400 (0 other), got 201=%d 400=%d other=%d",
			regCreated, regRejected, regOther)
	}

	// 7b. 50 goroutines with 50 distinct X-HWID headers hammering /sub/{token} for device_limit=2!
	var subOK, subForbidden, subOther int32
	startSub := make(chan struct{})
	wg.Add(50)
	for i := 0; i < 50; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-startSub
			req, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+winnerUser.SubToken, nil)
			req.Header.Set("X-HWID", fmt.Sprintf("STORM-HWID-%02d", idx))
			req.Header.Set("X-Device-Model", fmt.Sprintf("Phone-%02d", idx))
			resp, err := env.anonCli.Do(req)
			if err != nil {
				atomic.AddInt32(&subOther, 1)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusOK:
				atomic.AddInt32(&subOK, 1)
			case http.StatusForbidden:
				atomic.AddInt32(&subForbidden, 1)
			default:
				atomic.AddInt32(&subOther, 1)
			}
		}()
	}
	close(startSub)
	wg.Wait()

	if subOK != 2 || subForbidden != 48 || subOther != 0 {
		t.Fatalf("50-goroutine HWID storm expected 2x 200 and 48x 403 (0 other), got 200=%d 403=%d other=%d",
			subOK, subForbidden, subOther)
	}
	boundDevs, err := env.store.ListUserDevices(context.Background(), winnerUser.ID)
	if err != nil || len(boundDevs) != 2 {
		t.Fatalf("expected exactly 2 bound devices in DB, got %d (err=%v)", len(boundDevs), err)
	}

	// 7c. Rolling 7-day self-unbind HTTP boundary (-1s rejected, +1s allowed) & 10-goroutine unbind storm
	// Raise device limit temporarily to 12 so we can bind 10 devices and slam concurrent unbinds
	rRaise, _ := doJSONReq(t, env.adminCli, http.MethodPut, fmt.Sprintf("%s/api/admin/users/%d", env.portalTS.URL, winnerUser.ID), map[string]any{
		"device_limit": 12,
	})
	if rRaise.StatusCode != http.StatusOK {
		t.Fatalf("raise device limit failed (%d)", rRaise.StatusCode)
	}
	for i := 0; i < 8; i++ {
		req, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+winnerUser.SubToken, nil)
		req.Header.Set("X-HWID", fmt.Sprintf("UNBIND-STORM-%02d", i))
		resp, _ := env.anonCli.Do(req)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bind unbind-storm device %d failed (%d)", i, resp.StatusCode)
		}
	}
	allDevs, _ := env.store.ListUserDevices(context.Background(), winnerUser.ID)
	if len(allDevs) != 10 {
		t.Fatalf("expected 10 bound devices before concurrent unbind storm, got %d", len(allDevs))
	}

	// 10 concurrent DELETE /api/member/devices/{id} vs weekly_limit=2 -> strictly 2x 200, 8x 429!
	var unbind200, unbind429, unbindOther int32
	startUnbind := make(chan struct{})
	wg.Add(len(allDevs))
	for _, d := range allDevs {
		devID := d.ID
		go func() {
			defer wg.Done()
			<-startUnbind
			req, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/api/member/devices/%d", env.portalTS.URL, devID), nil)
			req.Header.Set("Authorization", "Bearer "+winnerBearer)
			resp, err := env.anonCli.Do(req)
			if err != nil {
				atomic.AddInt32(&unbindOther, 1)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusOK:
				atomic.AddInt32(&unbind200, 1)
			case http.StatusTooManyRequests:
				atomic.AddInt32(&unbind429, 1)
			default:
				atomic.AddInt32(&unbindOther, 1)
			}
		}()
	}
	close(startUnbind)
	wg.Wait()

	if unbind200 != 2 || unbind429 != 8 || unbindOther != 0 {
		t.Fatalf("10-goroutine unbind storm expected 2x 200 and 8x 429 (0 other), got 200=%d 429=%d other=%d",
			unbind200, unbind429, unbindOther)
	}

	remainingDevs, _ := env.store.ListUserDevices(context.Background(), winnerUser.ID)
	if len(remainingDevs) != 8 {
		t.Fatalf("expected 8 devices remaining after 2 unbinds, got %d", len(remainingDevs))
	}

	// Advance clock to start + 7d - 1s (re-sign fresh bearer since 6h TTL passed) -> MUST still get 429!
	env.setClock(start.Add(7*24*time.Hour - time.Second))
	freshBearerBefore, _ := env.authMgr.Sign(winnerUser.ID, winnerUser.Username, winnerUser.Role)
	req7dBefore, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/api/member/devices/%d", env.portalTS.URL, remainingDevs[0].ID), nil)
	req7dBefore.Header.Set("Authorization", "Bearer "+freshBearerBefore)
	resp7dBefore, _ := env.anonCli.Do(req7dBefore)
	_ = resp7dBefore.Body.Close()
	if resp7dBefore.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 at 7d-1s boundary, got %d", resp7dBefore.StatusCode)
	}

	// Advance clock to start + 7d + 1s -> quota released -> MUST get 200!
	env.setClock(start.Add(7*24*time.Hour + time.Second))
	freshBearerAfter, _ := env.authMgr.Sign(winnerUser.ID, winnerUser.Username, winnerUser.Role)
	req7dAfter, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/api/member/devices/%d", env.portalTS.URL, remainingDevs[0].ID), nil)
	req7dAfter.Header.Set("Authorization", "Bearer "+freshBearerAfter)
	resp7dAfter, _ := env.anonCli.Do(req7dAfter)
	_ = resp7dAfter.Body.Close()
	if resp7dAfter.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 at 7d+1s boundary, got %d", resp7dAfter.StatusCode)
	}

	// 7d. POST /api/member/reset-sub -> old sub_token 404, devices cleared, new token returns new UUID + 4 exact headers!
	oldToken := winnerUser.SubToken
	oldUUID := winnerUser.ClientUUID
	reqReset, _ := http.NewRequest(http.MethodPost, env.portalTS.URL+"/api/member/reset-sub", nil)
	reqReset.Header.Set("Authorization", "Bearer "+freshBearerAfter)
	respReset, err := env.anonCli.Do(reqReset)
	if err != nil {
		t.Fatalf("reset-sub req: %v", err)
	}
	rawReset, _ := io.ReadAll(respReset.Body)
	_ = respReset.Body.Close()
	if respReset.StatusCode != http.StatusOK {
		t.Fatalf("reset-sub failed (%d): %s", respReset.StatusCode, string(rawReset))
	}
	var resetOut struct {
		SubToken       string `json:"sub_token"`
		ClientUUID     string `json:"client_uuid"`
		ClearedDevices int    `json:"cleared_devices"`
	}
	_ = json.Unmarshal(rawReset, &resetOut)
	if resetOut.SubToken == "" || resetOut.SubToken == oldToken || resetOut.ClientUUID == "" || resetOut.ClientUUID == oldUUID {
		t.Fatalf("expected rotated token & uuid, got %+v", resetOut)
	}
	if resetOut.ClearedDevices != 7 {
		t.Fatalf("expected 7 remaining devices cleared on reset-sub, got %d", resetOut.ClearedDevices)
	}
	devsAfterReset, _ := env.store.ListUserDevices(context.Background(), winnerUser.ID)
	if len(devsAfterReset) != 0 {
		t.Fatalf("expected 0 devices after reset-sub, got %d", len(devsAfterReset))
	}

	// Old sub_token MUST immediately return 404
	rOldSub, _ := env.anonCli.Get(env.portalTS.URL + "/sub/" + oldToken)
	_ = rOldSub.Body.Close()
	if rOldSub.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for old sub_token after reset-sub, got %d", rOldSub.StatusCode)
	}

	// New sub_token returns 200 with NEW UUID and exact 4 X-Traffic-* / X-Expire-Date headers!
	reqNewSub, _ := http.NewRequest(http.MethodGet, env.portalTS.URL+"/sub/"+resetOut.SubToken+"?format=v2ray", nil)
	reqNewSub.Header.Set("X-HWID", "POST-RESET-HWID-1")
	rNewSub, err := env.anonCli.Do(reqNewSub)
	if err != nil {
		t.Fatalf("fetch new sub: %v", err)
	}
	bNewSub, _ := io.ReadAll(rNewSub.Body)
	_ = rNewSub.Body.Close()
	if rNewSub.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for new sub_token, got %d", rNewSub.StatusCode)
	}
	decodedNewSub, _ := base64.StdEncoding.DecodeString(string(bNewSub))
	if !strings.Contains(string(decodedNewSub), resetOut.ClientUUID) || strings.Contains(string(decodedNewSub), oldUUID) {
		t.Fatalf("expected new UUID %s (not old %s) in new subscription:\n%s", resetOut.ClientUUID, oldUUID, string(decodedNewSub))
	}
	wantExp := start.Add(30 * 24 * time.Hour).Format("2006-01-02")
	wantTotal := strconv.FormatInt(plan.TrafficLimitBytes(), 10)
	if rNewSub.Header.Get("X-Traffic-Used") != "0" ||
		rNewSub.Header.Get("X-Traffic-Total") != wantTotal ||
		rNewSub.Header.Get("X-Traffic-Reset-Date") != wantExp ||
		rNewSub.Header.Get("X-Expire-Date") != wantExp {
		t.Fatalf("unexpected 4 subscription headers after reset-sub: used=%q total=%q reset=%q expire=%q",
			rNewSub.Header.Get("X-Traffic-Used"), rNewSub.Header.Get("X-Traffic-Total"),
			rNewSub.Header.Get("X-Traffic-Reset-Date"), rNewSub.Header.Get("X-Expire-Date"))
	}

	// Also verify SQLite DB has zero corruption / clean queryable state
	rawDB, err := sql.Open("sqlite", env.cfg.DBPath)
	if err != nil {
		t.Fatalf("open sqlite integrity check: %v", err)
	}
	defer rawDB.Close()
	var integrity string
	if err := rawDB.QueryRow(`PRAGMA integrity_check;`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("sqlite integrity_check failed: %q (err=%v)", integrity, err)
	}
}
