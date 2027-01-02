package server_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/probe"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestStage2HWIDModesConcurrencyUnbindAndProbeE2E(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:       tmpDir,
		DBPath:        filepath.Join(tmpDir, "portal_stage2.db"),
		DownloadsDir:  filepath.Join(tmpDir, "downloads"),
		SyncInterval:  time.Minute,
		ProbeInterval: 2 * time.Minute,
		TrustProxy:    true,
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	authMgr := auth.NewManager("stage2-e2e-jwt-secret", false)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	pr := probe.New(st, cfg.ProbeInterval, nil)
	pr.SetThresholds(2*time.Second, 1500*time.Millisecond)
	srv := server.New(cfg, st, authMgr, sy, pr, nil)

	currentNow := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	srv.SetNowFunc(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentNow
	})

	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	// Start 1 live local TCP listener and allocate 1 closed port for real node probing
	liveLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen live tcp: %v", err)
	}
	defer liveLn.Close()
	go func() {
		for {
			c, err := liveLn.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	livePort := liveLn.Addr().(*net.TCPAddr).Port

	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc dead port: %v", err)
	}
	deadPort := deadLn.Addr().(*net.TCPAddr).Port
	_ = deadLn.Close()

	mockXUI := newE2EMockXUI()
	mockXUI.inbounds = []xui.Inbound{
		{
			ID:             1,
			Remark:         "Live-Inbound",
			Enable:         true,
			Listen:         "0.0.0.0",
			Port:           livePort,
			Protocol:       "vless",
			StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["cover.example.test"],"shortIds":["ab"],"settings":{"publicKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}}`,
		},
		{
			ID:             2,
			Remark:         "Dead-Inbound",
			Enable:         true,
			Listen:         "127.0.0.1",
			Port:           deadPort,
			Protocol:       "trojan",
			StreamSettings: `{"network":"ws","security":"none"}`,
		},
	}
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	adminCli := newHTTPClient(t)
	memberCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	// Setup admin
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Stage2 门户",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}

	// Save settings (default mode=track, self_unbind_weekly_limit=2)
	saveSettings := func(mode string, weeklyLimit int) {
		t.Helper()
		r, b := doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
			SiteName:              "Stage2 门户",
			PublicBaseURL:         portalTS.URL,
			SubTitle:              "Stage2 订阅",
			SubUpdateInterval:     24,
			HWIDEnforceMode:       mode,
			SelfUnbindWeeklyLimit: weeklyLimit,
			ProbeIntervalSeconds:  60,
			XUI: model.XUIConfig{
				BaseURL:    xuiTS.URL,
				AuthMode:   model.XUIAuthBearer,
				APIToken:   "e2e-v3-bearer-token",
				APIVersion: model.XUIAPIVersionV3,
			},
		})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("save settings(%s, %d) failed (%d): %s", mode, weeklyLimit, r.StatusCode, string(b))
		}
	}
	saveSettings(model.HWIDModeTrack, 2)

	// Create plan with device_limit=2 bound only to Inbound 1 (Inbound 2 stays unbound to test member plan isolation)
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", model.Plan{
		Name:           "双设备套餐",
		TrafficLimitGB: 50,
		ValidDays:      30,
		DeviceLimit:    2,
		ResetCycle:     model.ResetCycleMonthly,
		InboundBindings: []model.PlanInboundBinding{
			{InboundID: 1, Remark: "日本主节点"},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var planResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planResp)

	// Create invite & register member
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     "STAGE2-INV",
		"plan_id":  planResp.Plan.ID,
		"max_uses": 5,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "STAGE2-INV",
		"username":    "member_hwid",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register member failed (%d): %s", resp.StatusCode, string(raw))
	}
	var regResp struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &regResp)
	userID := regResp.User.ID
	subToken := regResp.User.SubToken

	fetchSub := func(token, hwid, modelName string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodGet, portalTS.URL+"/sub/"+token+"?format=v2ray", nil)
		req.Header.Set("User-Agent", "Hiddify/2.5.7")
		req.Header.Set("CF-Connecting-IP", "203.0.113.55")
		if hwid != "" {
			req.Header.Set("x-hwid", hwid) // lowercase to test case-insensitivity
			req.Header.Set("X-Device-Model", modelName)
			req.Header.Set("X-Device-OS", "macOS")
			req.Header.Set("X-Ver-OS", "15.2")
			req.Header.Set("X-App-Version", "2.5.7")
		}
		r, err := anonCli.Do(req)
		if err != nil {
			t.Fatalf("fetch sub: %v", err)
		}
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		return r, string(body)
	}

	// === 1. Mode: track ===
	// Legacy client without X-HWID must be allowed in track mode
	r, _ := fetchSub(subToken, "", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("track mode should allow legacy client without X-HWID, got %d", r.StatusCode)
	}

	// Concurrent race: 20 goroutines with distinct X-HWID competing for device_limit=2
	const raceWorkers = 20
	var ok200 int32
	var deny403 int32
	var wg sync.WaitGroup
	wg.Add(raceWorkers)
	for i := 0; i < raceWorkers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, portalTS.URL+"/sub/"+subToken+"?format=v2ray", nil)
			req.Header.Set("X-HWID", fmt.Sprintf("RACE-HWID-%02d", idx))
			req.Header.Set("X-Device-Model", fmt.Sprintf("Device-%02d", idx))
			req.Header.Set("CF-Connecting-IP", "203.0.113.88")
			res, err := anonCli.Do(req)
			if err != nil {
				return
			}
			_, _ = io.ReadAll(res.Body)
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				atomic.AddInt32(&ok200, 1)
			} else if res.StatusCode == http.StatusForbidden {
				atomic.AddInt32(&deny403, 1)
			}
		}()
	}
	wg.Wait()

	if ok200 != 2 || deny403 != raceWorkers-2 {
		t.Fatalf("concurrent HWID race violated device_limit=2: ok200=%d deny403=%d", ok200, deny403)
	}

	// Member lists bound devices -> strictly 2 devices, IP extracted from CF-Connecting-IP
	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/devices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/member/devices failed (%d): %s", resp.StatusCode, string(raw))
	}
	var devListResp struct {
		Devices               []model.UserDevice `json:"devices"`
		DeviceLimit           int                `json:"device_limit"`
		HWIDEnforceMode       string             `json:"hwid_enforce_mode"`
		SelfUnbindWeeklyLimit int                `json:"self_unbind_weekly_limit"`
		SelfUnbindUsed7d      int                `json:"self_unbind_used_7d"`
		SelfUnbindRemaining7d int                `json:"self_unbind_remaining_7d"`
	}
	_ = json.Unmarshal(raw, &devListResp)
	if len(devListResp.Devices) != 2 || devListResp.DeviceLimit != 2 || devListResp.SelfUnbindRemaining7d != 2 {
		t.Fatalf("unexpected member devices payload: %+v", devListResp)
	}
	if devListResp.Devices[0].LastIP != "203.0.113.88" {
		t.Fatalf("expected CF-Connecting-IP recorded as last_ip, got %q", devListResp.Devices[0].LastIP)
	}

	// Existing HWID succeeds again without consuming another slot
	r, _ = fetchSub(subToken, devListResp.Devices[0].HWID, "Updated-Mac")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("existing HWID should succeed, got %d", r.StatusCode)
	}

	// === 2. Mode: strict ===
	saveSettings(model.HWIDModeStrict, 2)
	r, body := fetchSub(subToken, "", "")
	if r.StatusCode != http.StatusForbidden || !strings.Contains(body, "HWID") {
		t.Fatalf("strict mode must reject missing X-HWID with 403, got %d: %s", r.StatusCode, body)
	}
	// Existing HWID still allowed in strict mode
	r, _ = fetchSub(subToken, devListResp.Devices[0].HWID, "Updated-Mac")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("strict mode should allow already-bound HWID, got %d", r.StatusCode)
	}
	// New 3rd HWID rejected in strict mode
	r, _ = fetchSub(subToken, "NEW-HWID-3", "iPhone-16")
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("strict mode should reject 3rd HWID when limit=2, got %d", r.StatusCode)
	}

	// === 3. Mode: off ===
	saveSettings(model.HWIDModeOff, 2)
	r, _ = fetchSub(subToken, "", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("off mode must allow missing X-HWID, got %d", r.StatusCode)
	}
	r, _ = fetchSub(subToken, "NEW-HWID-OFF-MODE", "Extra-Device")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("off mode must allow extra HWID without blocking, got %d", r.StatusCode)
	}

	// === 4. Member self-unbind + weekly limit + admin force unbind ===
	saveSettings(model.HWIDModeTrack, 2)
	// Member unbinds device #1 (1st of 2 weekly quota)
	resp, raw = doJSONReq(t, memberCli, http.MethodDelete, fmt.Sprintf("%s/api/member/devices/%d", portalTS.URL, devListResp.Devices[0].ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("1st member self-unbind failed (%d): %s", resp.StatusCode, string(raw))
	}
	// Slot freed -> new HWID can now bind!
	r, _ = fetchSub(subToken, "HWID-AFTER-UNBIND-1", "iPad-Pro")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected new HWID to succeed after unbind freed slot, got %d", r.StatusCode)
	}
	// Member unbinds device #2 (2nd of 2 weekly quota)
	resp, raw = doJSONReq(t, memberCli, http.MethodDelete, fmt.Sprintf("%s/api/member/devices/%d", portalTS.URL, devListResp.Devices[1].ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("2nd member self-unbind failed (%d): %s", resp.StatusCode, string(raw))
	}
	// Bind another so user has 2 devices again
	r, _ = fetchSub(subToken, "HWID-AFTER-UNBIND-2", "Linux-Laptop")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 2nd replacement HWID to bind, got %d", r.StatusCode)
	}

	// Fetch current devices -> member tries 3rd self-unbind within 7 days -> must fail with 429
	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/devices", nil)
	_ = json.Unmarshal(raw, &devListResp)
	if devListResp.SelfUnbindRemaining7d != 0 || len(devListResp.Devices) != 2 {
		t.Fatalf("expected remaining=0 and 2 devices, got %+v", devListResp)
	}
	resp, raw = doJSONReq(t, memberCli, http.MethodDelete, fmt.Sprintf("%s/api/member/devices/%d", portalTS.URL, devListResp.Devices[0].ID), nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd member self-unbind, got %d: %s", resp.StatusCode, string(raw))
	}

	// Setting self_unbind_weekly_limit=0 disables member self-unbind with 403
	saveSettings(model.HWIDModeTrack, 0)
	resp, raw = doJSONReq(t, memberCli, http.MethodDelete, fmt.Sprintf("%s/api/member/devices/%d", portalTS.URL, devListResp.Devices[0].ID), nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when self_unbind_weekly_limit=0, got %d: %s", resp.StatusCode, string(raw))
	}
	saveSettings(model.HWIDModeTrack, 2)

	// Admin force-unbind bypasses weekly limit and records actor='admin'
	resp, raw = doJSONReq(t, adminCli, http.MethodDelete, fmt.Sprintf("%s/api/admin/users/%d/devices/%d", portalTS.URL, userID, devListResp.Devices[0].ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin force unbind failed (%d): %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, fmt.Sprintf("%s/api/admin/users/%d/devices", portalTS.URL, userID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"actor":"admin"`) {
		t.Fatalf("expected admin unbind log in GET /api/admin/users/:id/devices, got (%d): %s", resp.StatusCode, string(raw))
	}

	// === 5. Reset subscription automatically clears bound devices ===
	// Currently 1 device remains; bind a 2nd then reset-sub
	r, _ = fetchSub(subToken, "HWID-BEFORE-RESET", "Windows-PC")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("bind before reset-sub failed: %d", r.StatusCode)
	}
	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/member/reset-sub", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member reset-sub failed (%d): %s", resp.StatusCode, string(raw))
	}
	var resetRes struct {
		SubToken       string `json:"sub_token"`
		ClearedDevices int    `json:"cleared_devices"`
	}
	_ = json.Unmarshal(raw, &resetRes)
	if resetRes.ClearedDevices != 2 {
		t.Fatalf("expected cleared_devices=2 on reset-sub, got %d (%s)", resetRes.ClearedDevices, string(raw))
	}

	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/devices", nil)
	_ = json.Unmarshal(raw, &devListResp)
	if len(devListResp.Devices) != 0 {
		t.Fatalf("expected 0 bound devices after reset-sub, got %d", len(devListResp.Devices))
	}

	// Admin clear-all devices test
	r, _ = fetchSub(resetRes.SubToken, "HWID-POST-RESET-1", "Phone-A")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("bind post-reset 1 failed: %d", r.StatusCode)
	}
	r, _ = fetchSub(resetRes.SubToken, "HWID-POST-RESET-2", "Phone-B")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("bind post-reset 2 failed: %d", r.StatusCode)
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodDelete, fmt.Sprintf("%s/api/admin/users/%d/devices", portalTS.URL, userID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"cleared":2`) {
		t.Fatalf("admin clear-all devices failed (%d): %s", resp.StatusCode, string(raw))
	}

	// Admin reset-sub also clears bound devices
	r, _ = fetchSub(resetRes.SubToken, "HWID-ADMIN-RESET-1", "Phone-C")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("bind before admin reset-sub failed: %d", r.StatusCode)
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, fmt.Sprintf("%s/api/admin/users/%d/reset-sub", portalTS.URL, userID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"cleared_devices":1`) {
		t.Fatalf("admin reset-sub should clear 1 device, got (%d): %s", resp.StatusCode, string(raw))
	}

	// === 6. Single-node real-time probing HTTP endpoints + strict member sanitization ===
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/nodes/probe", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admin/nodes/probe failed (%d): %s", resp.StatusCode, string(raw))
	}
	var adminProbeResp struct {
		Nodes []probe.AdminNodeStatus `json:"nodes"`
	}
	_ = json.Unmarshal(raw, &adminProbeResp)
	if len(adminProbeResp.Nodes) != 2 {
		t.Fatalf("expected 2 admin probed nodes (1 bound + 1 unbound enabled), got %d: %s", len(adminProbeResp.Nodes), string(raw))
	}
	var sawLive, sawDead bool
	for _, n := range adminProbeResp.Nodes {
		if n.InboundID == 1 && n.Status == probe.StatusOnline && n.UptimePct == 100 {
			sawLive = true
		}
		if n.InboundID == 2 && n.Status == probe.StatusOffline && n.Error != "" {
			sawDead = true
		}
	}
	if !sawLive || !sawDead {
		t.Fatalf("expected inbound 1 online and inbound 2 offline, got: %+v", adminProbeResp.Nodes)
	}

	// GET /api/admin/nodes/status returns the cached probed results
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/nodes/status", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"status":"online"`) || !strings.Contains(string(raw), `"status":"offline"`) {
		t.Fatalf("GET /api/admin/nodes/status unexpected (%d): %s", resp.StatusCode, string(raw))
	}

	// Member nodes status: must ONLY return Inbound 1 (member's plan) and NEVER leak 127.0.0.1 / ports / target / error
	resp, raw = doJSONReq(t, memberCli, http.MethodGet, portalTS.URL+"/api/member/nodes/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/member/nodes/status failed (%d): %s", resp.StatusCode, string(raw))
	}
	var memberProbeResp struct {
		Nodes []probe.MemberNodeStatus `json:"nodes"`
	}
	_ = json.Unmarshal(raw, &memberProbeResp)
	if len(memberProbeResp.Nodes) != 1 || memberProbeResp.Nodes[0].InboundID != 1 || memberProbeResp.Nodes[0].Status != probe.StatusOnline || memberProbeResp.Nodes[0].ProtocolStatus != model.ProtocolPending || memberProbeResp.Nodes[0].ProbeMode != probe.ProbeModeTCP {
		t.Fatalf("expected 1 online node for member plan, got: %+v", memberProbeResp.Nodes)
	}
	memberRawStr := string(raw)
	for _, secret := range []string{"127.0.0.1", strconv.Itoa(livePort), strconv.Itoa(deadPort), `"target"`, `"error"`, "Dead-Inbound"} {
		if strings.Contains(memberRawStr, secret) {
			t.Fatalf("member node status leaked forbidden data %q: %s", secret, memberRawStr)
		}
	}
}
