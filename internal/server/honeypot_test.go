package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/honeypot"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
)

func TestAdminHoneypotStatusAPI(t *testing.T) {
	tmpDir := t.TempDir()
	statusPath := filepath.Join(tmpDir, "honeypot-status.json")
	cfg := config.Config{
		DataDir:               tmpDir,
		DBPath:                filepath.Join(tmpDir, "honeypot_api.db"),
		DownloadsDir:          filepath.Join(tmpDir, "downloads"),
		HoneypotStatusPath:    statusPath,
		SessionTTL:            6 * time.Hour,
		SyncInterval:          time.Minute,
		TrafficSampleInterval: 300 * time.Second,
		ConntrackMode:         "off",
		TrustProxy:            true,
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var clockMu sync.Mutex
	curNow := time.Date(2026, 12, 15, 18, 30, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}

	authMgr := auth.NewManagerWithTTL("honeypot-jwt-secret", false, cfg.SessionTTL)
	authMgr.SetNowFunc(nowFn)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)
	srv.SetNowFunc(nowFn)

	ts := httptest.NewServer(srv)
	defer ts.Close()

	adminCli := newHTTPClient(t)
	memberCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	// Setup admin
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, ts.URL+"/api/setup", map[string]any{
		"site_name": "Honeypot Portal",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin (%d): %s", resp.StatusCode, string(raw))
	}

	// Create plan, invite, and register normal member
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, ts.URL+"/api/admin/plans", map[string]any{
		"name":             "基础套餐",
		"traffic_limit_gb": 10,
		"valid_days":       30,
		"inbound_bindings": []model.PlanInboundBinding{},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan (%d): %s", resp.StatusCode, string(raw))
	}
	var planResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planResp)

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, ts.URL+"/api/admin/invites", map[string]any{
		"code":     "HP-INV-01",
		"plan_id":  planResp.Plan.ID,
		"max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, memberCli, http.MethodPost, ts.URL+"/api/auth/register", map[string]any{
		"invite_code": "HP-INV-01",
		"username":    "alice",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register member (%d): %s", resp.StatusCode, string(raw))
	}

	// 1. AuthZ checks: 401 unauthenticated, 403 member, 200 admin
	resp, _ = doJSONReq(t, anonCli, http.MethodGet, ts.URL+"/api/admin/honeypot/status", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated user, got %d", resp.StatusCode)
	}

	resp, _ = doJSONReq(t, memberCli, http.MethodGet, ts.URL+"/api/admin/honeypot/status", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member user, got %d", resp.StatusCode)
	}

	// 2. Admin sees not_configured when snapshot is absent
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, ts.URL+"/api/admin/honeypot/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %d: %s", resp.StatusCode, string(raw))
	}
	var hp honeypot.StatusResponse
	if err := json.Unmarshal(raw, &hp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if hp.State != honeypot.StateNotConfigured {
		t.Fatalf("expected not_configured, got %q", hp.State)
	}
	if hp.SetupGuide.ScriptRepoPath != "scripts/honeypot-nft.sh" || hp.StatusPath != statusPath {
		t.Fatalf("unexpected setup guide: %+v", hp.SetupGuide)
	}

	// 3. Write valid fresh snapshot -> admin sees active + filtering & limit work
	snap := honeypot.Snapshot{
		SchemaVersion:         1,
		Enabled:               true,
		GeneratedAt:           curNow.Add(-2 * time.Minute).Format(time.RFC3339),
		HostHostname:          "edge-sg-01",
		NFTTable:              "inet xui_honeypot",
		BanTimeoutSeconds:     86400,
		MaxEntries:            65536,
		ExportIntervalSeconds: 300,
		BaitPorts: []honeypot.BaitPortStat{
			{Port: 22, Proto: "tcp", Service: "SSH", Hits: 88, Bytes: 5280},
			{Port: 3306, Proto: "tcp", Service: "MySQL", Hits: 12, Bytes: 720},
		},
		WhitelistCount:      15,
		CFWhitelistEnabled:  true,
		ActiveBanCount:      2,
		DroppedPacketsTotal: 340,
		DroppedBytesTotal:   20400,
		BannedIPs: []honeypot.BannedIP{
			{IP: "203.0.113.45", Family: "ipv4", TimeoutSeconds: 86400, ExpiresInSeconds: 81000, Hits: 30, Bytes: 1800},
			{IP: "2001:db8:bad::7", Family: "ipv6", TimeoutSeconds: 86400, ExpiresInSeconds: 70000, Hits: 90, Bytes: 7200},
		},
	}
	snapBytes, _ := json.Marshal(snap)
	if err := os.WriteFile(statusPath, snapBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodGet, ts.URL+"/api/admin/honeypot/status?q=2001:db8&limit=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, string(raw))
	}
	hp = honeypot.StatusResponse{}
	if err := json.Unmarshal(raw, &hp); err != nil {
		t.Fatalf("unmarshal active response: %v", err)
	}
	if hp.State != honeypot.StateActive || hp.ActiveBanCount != 2 || hp.TotalMatchedIPs != 1 || len(hp.BannedIPs) != 1 || hp.BannedIPs[0].IP != "2001:db8:bad::7" {
		t.Fatalf("unexpected active filtered response: %+v", hp)
	}

	// 4. Advance clock by 30m -> admin sees stale with warning
	clockMu.Lock()
	curNow = curNow.Add(30 * time.Minute)
	clockMu.Unlock()

	resp, raw = doJSONReq(t, adminCli, http.MethodGet, ts.URL+"/api/admin/honeypot/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for stale, got %d", resp.StatusCode)
	}
	hp = honeypot.StatusResponse{}
	_ = json.Unmarshal(raw, &hp)
	if hp.State != honeypot.StateStale || hp.Warning == "" {
		t.Fatalf("expected stale with warning, got state=%q warn=%q", hp.State, hp.Warning)
	}

	// 5. Corrupt snapshot -> admin gets 200 with state=invalid (never 500!)
	if err := os.WriteFile(statusPath, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, ts.URL+"/api/admin/honeypot/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with invalid state, got %d: %s", resp.StatusCode, string(raw))
	}
	hp = honeypot.StatusResponse{}
	_ = json.Unmarshal(raw, &hp)
	if hp.State != honeypot.StateInvalid || hp.Message == "" {
		t.Fatalf("expected invalid with friendly message, got state=%q msg=%q", hp.State, hp.Message)
	}
}
