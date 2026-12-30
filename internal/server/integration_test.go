package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type e2eClient struct {
	InboundID  int
	UUID       string
	Email      string
	Enable     bool
	LimitIP    int
	TotalGB    int64
	ExpiryTime int64
	Up         int64
	Down       int64
}

type e2eMockXUI struct {
	mu          sync.Mutex
	token       string
	inbounds    []xui.Inbound
	clients     map[string]*e2eClient
	addCalls    []string
	updateCalls []string
	deleteCalls []string
}

func newE2EMockXUI() *e2eMockXUI {
	return &e2eMockXUI{
		token:   "e2e-v3-bearer-token",
		clients: make(map[string]*e2eClient),
		inbounds: []xui.Inbound{
			{
				ID:             1,
				Remark:         "Local-WS-Backend",
				Enable:         true,
				Listen:         "127.0.0.1",
				Port:           18443,
				Protocol:       "vless",
				StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws-path","host":"ws.example.com"}}`,
			},
			{
				ID:             2,
				Remark:         "US-REALITY-Backend",
				Enable:         true,
				Listen:         "0.0.0.0",
				Port:           443,
				Protocol:       "vless",
				StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.example.com"],"shortIds":["abcd"],"settings":{"publicKey":"E2E_PUBKEY_123","fingerprint":"chrome","spiderX":"/"}}}`,
			},
		},
	}
}

func (m *e2eMockXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+m.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	p := r.URL.Path

	switch {
	case p == "/panel/api/inbounds/list" && r.Method == http.MethodGet:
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
		m.mu.Lock()
		m.clients[email] = &e2eClient{
			InboundID:  inID,
			UUID:       id,
			Email:      email,
			Enable:     en,
			LimitIP:    int(lip),
			TotalGB:    int64(tgb),
			ExpiryTime: int64(exp),
		}
		m.addCalls = append(m.addCalls, email)
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(p, "/panel/api/clients/update/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(p, "/panel/api/clients/update/")
		var cl map[string]any
		_ = json.NewDecoder(r.Body).Decode(&cl)
		m.mu.Lock()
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
		_, existed := m.clients[email]
		delete(m.clients, email)
		m.deleteCalls = append(m.deleteCalls, email)
		m.mu.Unlock()
		if !existed {
			_, _ = w.Write([]byte(`{"success":false,"msg":"client not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true}`))

	case strings.HasPrefix(p, "/panel/api/clients/traffic/") && r.Method == http.MethodGet:
		email := strings.TrimPrefix(p, "/panel/api/clients/traffic/")
		m.mu.Lock()
		cl, ok := m.clients[email]
		m.mu.Unlock()
		if !ok {
			_, _ = w.Write([]byte(`{"success":true,"obj":null}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj":     xui.ClientTraffic{InboundID: cl.InboundID, Email: cl.Email, Enable: cl.Enable, Up: cl.Up, Down: cl.Down},
		})

	case strings.HasPrefix(p, "/panel/api/clients/resetTraffic/") && r.Method == http.MethodPost:
		email := strings.TrimPrefix(p, "/panel/api/clients/resetTraffic/")
		m.mu.Lock()
		if cl, ok := m.clients[email]; ok {
			cl.Up = 0
			cl.Down = 0
		}
		m.mu.Unlock()
		_, _ = w.Write([]byte(`{"success":true}`))

	default:
		http.NotFound(w, r)
	}
}

func newHTTPClient(t *testing.T) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 10 * time.Second}
}

func doJSONReq(t *testing.T, cli *http.Client, method, url string, payload any) (*http.Response, []byte) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, raw
}

func TestEndToEndPortalFlow(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "portal.db"),
		DownloadsDir: filepath.Join(tmpDir, "downloads"),
		SyncInterval: time.Minute,
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	authMgr := auth.NewManager("e2e-test-jwt-secret-key", false)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)

	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	mockXUI := newE2EMockXUI()
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	adminCli := newHTTPClient(t)
	memberCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	// 0. Health check
	resp, _ := doJSONReq(t, anonCli, http.MethodGet, portalTS.URL+"/healthz", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", resp.StatusCode)
	}

	// 1. Setup initial admin & ensure second setup fails with 403
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "测试团队门户",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, _ = doJSONReq(t, anonCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"username": "hacker",
		"password": "Password123",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected second /api/setup 403, got %d", resp.StatusCode)
	}

	// 2. Configure Mock 3x-ui & test connection
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:          "测试团队门户",
		Announcement:      "欢迎测试",
		PublicBaseURL:     portalTS.URL,
		SubTitle:          "测试订阅",
		SubUpdateInterval: 12,
		XUI: model.XUIConfig{
			BaseURL:    xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   "e2e-v3-bearer-token",
			APIVersion: model.XUIAPIVersionAuto,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/xui/test", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"connected":true`) {
		t.Fatalf("xui test failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 3. Create multi-inbound zero-payment plan with CF public host/port override
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", model.Plan{
		Name:           "研发双节点套餐",
		Description:    "含 CF 优选 WS 与 US REALITY",
		TrafficLimitGB: 0.001, // ~1 MiB so we can simulate exceeding easily
		ValidDays:      30,
		DeviceLimit:    3,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{
				InboundID:   1,
				Remark:      "香港 CF 优选",
				PublicHost:  "edge.example.com",
				PublicPort:  443,
				SNI:         "ws.example.com",
				WSHost:      "ws.example.com",
				TLSOverride: "tls",
			},
			{
				InboundID:  2,
				Remark:     "美国 REALITY",
				PublicHost: "us.example.com",
				PublicPort: 443,
				Flow:       "xtls-rprx-vision",
			},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var planResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planResp)

	// 4. Generate 1-use invite code
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code":        "TEAM-E2E-1",
		"plan_id":     planResp.Plan.ID,
		"max_uses":    1,
		"expire_days": 7,
		"note":        "E2E 成员邀请",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 5. Member registers with invite code -> auto-provisions both inbounds in Mock 3x-ui
	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "TEAM-E2E-1",
		"username":    "alice_e2e",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("member register failed (%d): %s", resp.StatusCode, string(raw))
	}
	var regResp struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &regResp)
	oldSubToken := regResp.User.SubToken
	oldUUID := regResp.User.ClientUUID

	mockXUI.mu.Lock()
	c1, ok1 := mockXUI.clients["alice_e2e-in1"]
	c2, ok2 := mockXUI.clients["alice_e2e-in2"]
	mockXUI.mu.Unlock()
	if !ok1 || !ok2 || c1.LimitIP != 3 || c2.LimitIP != 3 {
		t.Fatalf("expected Mock 3x-ui clients provisioned on both inbounds with limitIp=3, got in1=%+v in2=%+v", c1, c2)
	}

	// Second registration with same 1-use invite code must fail
	resp, _ = doJSONReq(t, anonCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "TEAM-E2E-1",
		"username":    "bob_e2e",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on exhausted invite, got %d", resp.StatusCode)
	}

	// 6. Fetch V2Ray Base64 & Clash YAML subscriptions
	reqV2, _ := http.NewRequest(http.MethodGet, portalTS.URL+"/sub/"+oldSubToken, nil)
	reqV2.Header.Set("User-Agent", "Shadowrocket/2100")
	respV2, err := anonCli.Do(reqV2)
	if err != nil {
		t.Fatalf("fetch v2ray sub: %v", err)
	}
	v2Body, _ := io.ReadAll(respV2.Body)
	_ = respV2.Body.Close()
	if respV2.StatusCode != http.StatusOK {
		t.Fatalf("expected v2ray sub 200, got %d: %s", respV2.StatusCode, string(v2Body))
	}
	if respV2.Header.Get("Subscription-Userinfo") == "" || respV2.Header.Get("Profile-Title") == "" {
		t.Fatalf("missing subscription headers: %+v", respV2.Header)
	}
	decodedV2, err := base64.StdEncoding.DecodeString(string(v2Body))
	if err != nil {
		t.Fatalf("decode v2ray base64: %v", err)
	}
	if !strings.Contains(string(decodedV2), "edge.example.com:443") || strings.Contains(string(decodedV2), "127.0.0.1:18443") {
		t.Fatalf("expected overridden public host in v2ray sub, got:\n%s", string(decodedV2))
	}

	reqClash, _ := http.NewRequest(http.MethodGet, portalTS.URL+"/sub/"+oldSubToken, nil)
	reqClash.Header.Set("User-Agent", "clash-verge/v2.2.0")
	respClash, err := anonCli.Do(reqClash)
	if err != nil {
		t.Fatalf("fetch clash sub: %v", err)
	}
	clashBody, _ := io.ReadAll(respClash.Body)
	_ = respClash.Body.Close()
	if respClash.StatusCode != http.StatusOK {
		t.Fatalf("expected clash sub 200, got %d", respClash.StatusCode)
	}
	var clashDoc map[string]any
	if err := yaml.Unmarshal(clashBody, &clashDoc); err != nil {
		t.Fatalf("invalid clash yaml: %v", err)
	}
	proxies, _ := clashDoc["proxies"].([]any)
	if len(proxies) != 2 {
		t.Fatalf("expected 2 proxies in clash yaml, got %d", len(proxies))
	}

	// 7. Simulate traffic exceeding limit across 2 inbounds -> trigger sync -> verify auto-disable & 403 sub
	mockXUI.mu.Lock()
	mockXUI.clients["alice_e2e-in1"].Down = 800 * 1024
	mockXUI.clients["alice_e2e-in2"].Down = 800 * 1024 // total 1.6 MiB > 1 MiB
	mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/sync", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin sync failed (%d): %s", resp.StatusCode, string(raw))
	}
	mockXUI.mu.Lock()
	if mockXUI.clients["alice_e2e-in1"].Enable || mockXUI.clients["alice_e2e-in2"].Enable {
		t.Fatalf("expected alice clients disabled in Mock 3x-ui after exceeding traffic")
	}
	mockXUI.mu.Unlock()

	respSubBlocked, _ := anonCli.Get(portalTS.URL + "/sub/" + oldSubToken)
	_ = respSubBlocked.Body.Close()
	if respSubBlocked.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for exceeded user sub, got %d", respSubBlocked.StatusCode)
	}

	// 8. Admin resets user traffic -> recovers to active
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/users/%d/reset-traffic", portalTS.URL, regResp.User.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin reset-traffic failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 9. Member resets subscription -> old token returns 404, new token returns 200 with rotated UUID
	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/member/reset-sub", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member reset-sub failed (%d): %s", resp.StatusCode, string(raw))
	}
	var resetResp struct {
		SubToken   string `json:"sub_token"`
		ClientUUID string `json:"client_uuid"`
	}
	_ = json.Unmarshal(raw, &resetResp)
	if resetResp.SubToken == oldSubToken || resetResp.ClientUUID == oldUUID {
		t.Fatalf("expected rotated token & uuid")
	}

	respOld, _ := anonCli.Get(portalTS.URL + "/sub/" + oldSubToken)
	_ = respOld.Body.Close()
	if respOld.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on old sub token after reset, got %d", respOld.StatusCode)
	}

	respNew, _ := anonCli.Get(portalTS.URL + "/sub/" + resetResp.SubToken + "?format=v2ray")
	newB64, _ := io.ReadAll(respNew.Body)
	_ = respNew.Body.Close()
	if respNew.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on new sub token, got %d", respNew.StatusCode)
	}
	newDecoded, _ := base64.StdEncoding.DecodeString(string(newB64))
	if !strings.Contains(string(newDecoded), resetResp.ClientUUID) {
		t.Fatalf("expected new UUID %s in rotated subscription, got:\n%s", resetResp.ClientUUID, string(newDecoded))
	}

	// 10. Admin uploads local installer -> unauthenticated rejected (401), authenticated member/admin downloads exact file + SHA256
	sampleBytes := []byte("mock-clash-verge-installer-binary-payload-v1.0.0")
	sum := sha256.Sum256(sampleBytes)
	expectedHash := hex.EncodeToString(sum[:])

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("name", "Clash Verge Rev")
	_ = mw.WriteField("platform", "windows")
	_ = mw.WriteField("version", "v2.2.3")
	_ = mw.WriteField("description", "Windows 64位本地托管安装包")
	fw, _ := mw.CreateFormFile("file", "../evil/Clash.Verge_2.2.3_x64-setup.exe")
	_, _ = fw.Write(sampleBytes)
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
		t.Fatalf("expected 201 upload, got %d: %s", upResp.StatusCode, string(upRaw))
	}
	var dlResp struct {
		Download struct {
			ID          int64  `json:"id"`
			SHA256      string `json:"sha256"`
			DownloadURL string `json:"download_url"`
		} `json:"download"`
	}
	_ = json.Unmarshal(upRaw, &dlResp)
	if dlResp.Download.SHA256 != expectedHash {
		t.Fatalf("expected sha256 %s, got %s", expectedHash, dlResp.Download.SHA256)
	}

	// Unauthenticated download MUST be rejected with 401
	unauthDlResp, err := anonCli.Get(portalTS.URL + dlResp.Download.DownloadURL)
	if err != nil {
		t.Fatalf("unauth download req: %v", err)
	}
	_ = unauthDlResp.Body.Close()
	if unauthDlResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated installer download, got %d", unauthDlResp.StatusCode)
	}

	// Logged-in member downloads via HttpOnly session cookie
	dlGetResp, err := memberCli.Get(portalTS.URL + dlResp.Download.DownloadURL)
	if err != nil {
		t.Fatalf("authenticated member download: %v", err)
	}
	dlBytes, _ := io.ReadAll(dlGetResp.Body)
	_ = dlGetResp.Body.Close()
	if dlGetResp.StatusCode != http.StatusOK || !bytes.Equal(dlBytes, sampleBytes) {
		t.Fatalf("authenticated member download mismatch: status=%d len=%d", dlGetResp.StatusCode, len(dlBytes))
	}
	if dlGetResp.Header.Get("X-Content-SHA256") != expectedHash {
		t.Fatalf("expected X-Content-SHA256=%s, got %q", expectedHash, dlGetResp.Header.Get("X-Content-SHA256"))
	}

	// Logged-in admin downloads via HttpOnly session cookie
	adminDlResp, err := adminCli.Get(portalTS.URL + dlResp.Download.DownloadURL)
	if err != nil {
		t.Fatalf("authenticated admin download: %v", err)
	}
	adminDlBytes, _ := io.ReadAll(adminDlResp.Body)
	_ = adminDlResp.Body.Close()
	if adminDlResp.StatusCode != http.StatusOK || !bytes.Equal(adminDlBytes, sampleBytes) {
		t.Fatalf("authenticated admin download mismatch: status=%d len=%d", adminDlResp.StatusCode, len(adminDlBytes))
	}

	// 11. Fresh instance starts with zero hardcoded tutorials; admin authors tutorials on demand
	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/tutorials", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list tutorials failed (%d): %s", resp.StatusCode, string(raw))
	}
	var emptyTutResp struct {
		Tutorials []model.Tutorial `json:"tutorials"`
	}
	if err := json.Unmarshal(raw, &emptyTutResp); err != nil {
		t.Fatalf("decode empty tutorials: %v", err)
	}
	if len(emptyTutResp.Tutorials) != 0 {
		t.Fatalf("expected 0 pre-seeded tutorials on fresh instance, got %d: %s", len(emptyTutResp.Tutorials), string(raw))
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/tutorials", map[string]any{
		"title":      "Windows 快速上手：Clash Mi",
		"platform":   "windows",
		"content":    "推荐下载 Clash Mi，并在订阅配置中开启 X-HWID 开关后刷新一次订阅。",
		"sort_order": 10,
		"published":  true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("admin create tutorial failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/tutorials", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member list tutorials after create failed (%d): %s", resp.StatusCode, string(raw))
	}
	var memberTutResp struct {
		Tutorials []model.Tutorial `json:"tutorials"`
	}
	if err := json.Unmarshal(raw, &memberTutResp); err != nil {
		t.Fatalf("decode member tutorials: %v", err)
	}
	if len(memberTutResp.Tutorials) != 1 || !strings.Contains(memberTutResp.Tutorials[0].Content, "X-HWID") {
		t.Fatalf("expected 1 admin-created Clash Mi tutorial, got %+v", memberTutResp.Tutorials)
	}
}
