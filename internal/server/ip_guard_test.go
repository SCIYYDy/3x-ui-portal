package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/ipguard"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
)

type apiFakeEnforcer struct {
	mu           sync.Mutex
	tablePresent bool
	targetPorts  []int
	blocked      map[string]bool
	probeErr     error
	syncCalls    int
}

func newAPIFakeEnforcer() *apiFakeEnforcer {
	return &apiFakeEnforcer{blocked: make(map[string]bool)}
}

func (f *apiFakeEnforcer) Name() string { return "fake-nftables" }

func (f *apiFakeEnforcer) Probe(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probeErr
}

func (f *apiFakeEnforcer) Sync(_ context.Context, targetPorts []int, bans []ipguard.DesiredBan, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncCalls++
	if _, err := ipguard.RenderNftRuleset(targetPorts, bans, now); err != nil {
		return err
	}
	next := make(map[string]bool)
	for _, b := range bans {
		if b.ExpiresAt != nil && !b.ExpiresAt.After(now) {
			continue
		}
		next[b.IP.Unmap().String()] = true
	}
	if len(next) == 0 {
		f.tablePresent = false
		f.targetPorts = nil
		f.blocked = make(map[string]bool)
		return nil
	}
	f.tablePresent = true
	f.targetPorts = append([]int(nil), targetPorts...)
	f.blocked = next
	return nil
}

func (f *apiFakeEnforcer) ReadState(context.Context) (ipguard.KernelState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.tablePresent {
		return ipguard.KernelState{
			TablePresent: false,
			BlockedIPs:   make(map[string]bool),
		}, nil
	}
	cp := make(map[string]bool, len(f.blocked))
	for k, v := range f.blocked {
		cp[k] = v
	}
	return ipguard.KernelState{
		TablePresent:          true,
		ChainValid:            true,
		V4SetPresent:          true,
		V6SetPresent:          true,
		LoopbackAcceptPresent: true,
		EstablishedAccept:     true,
		V4RulePorts:           append([]int(nil), f.targetPorts...),
		V6RulePorts:           append([]int(nil), f.targetPorts...),
		TargetPorts:           append([]int(nil), f.targetPorts...),
		BlockedIPs:            cp,
	}, nil
}

func setupIPGuardTestServer(t *testing.T, targetPorts []int, sshPorts []int) (*server.Server, *httptest.Server, string, *apiFakeEnforcer, *time.Time, string, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "portal.db")
	logPath := filepath.Join(dir, "ufw.log")
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		t.Fatalf("create temp log: %v", err)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	authMgr := auth.NewManager("test-ip-guard-jwt-secret", false)
	cfg := config.Config{
		ListenAddr:          "127.0.0.1:8080",
		DataDir:             dir,
		DBPath:              dbPath,
		DownloadsDir:        filepath.Join(dir, "downloads"),
		IPGuardLogPath:      logPath,
		IPGuardTargetPorts:  targetPorts,
		IPGuardSSHPorts:     sshPorts,
		IPGuardScanInterval: 30 * time.Second,
	}

	sy := syncer.New(st, time.Minute, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)

	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	authMgr.SetNowFunc(func() time.Time { return now })
	srv.SetNowFunc(func() time.Time { return now })

	fake := newAPIFakeEnforcer()
	srv.IPGuard().SetEnforcer(fake)
	srv.IPGuard().SetListeningTCPPortsFunc(func() (map[int]bool, error) {
		return map[int]bool{22: true, 443: true, 8080: true, 8443: true}, nil
	})
	_ = srv.IPGuard().Init(context.Background())

	ctx := context.Background()
	adminHash, _ := auth.HashPassword("admin123456")
	adminUser, err := st.CreateUser(ctx, model.User{
		Username:     "admin",
		PasswordHash: adminHash,
		Role:         model.RoleAdmin,
		Status:       model.UserStatusActive,
		SubToken:     "admin-sub-token",
		ClientUUID:   "admin-uuid",
		XUIEmail:     "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	memberHash, _ := auth.HashPassword("member123456")
	memberUser, err := st.CreateUser(ctx, model.User{
		Username:     "alice",
		PasswordHash: memberHash,
		Role:         model.RoleMember,
		Status:       model.UserStatusActive,
		SubToken:     "alice-sub-token",
		ClientUUID:   "alice-uuid",
		XUIEmail:     "alice",
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}

	adminToken, _ := authMgr.Sign(adminUser.ID, adminUser.Username, adminUser.Role)
	memberToken, _ := authMgr.Sign(memberUser.ID, memberUser.Username, memberUser.Role)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, ts, logPath, fake, &now, adminToken, memberToken
}

func doIPGuardReq(t *testing.T, baseURL, method, path, token string, body any) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, err := http.NewRequest(method, baseURL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, path, err)
	}
	return resp
}

func TestIPGuardAdminPermissionsAndFullWorkflow(t *testing.T) {
	_, ts, logPath, fake, nowPtr, adminToken, memberToken := setupIPGuardTestServer(t, []int{8443}, []int{22})

	endpoints := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/admin/ip-guard/overview", nil},
		{http.MethodGet, "/api/admin/ip-guard/bans?status=history&limit=50&offset=0", nil},
		{http.MethodGet, "/api/admin/ip-guard/anomalies?limit=50&offset=0", nil},
		{http.MethodPost, "/api/admin/ip-guard/refresh", nil},
		{http.MethodPut, "/api/admin/ip-guard/config", map[string]any{"auto_ban_enabled": true}},
		{http.MethodPost, "/api/admin/ip-guard/bans", map[string]any{"ip": "198.51.100.5", "duration": "1h", "reason": "test"}},
		{http.MethodPost, "/api/admin/ip-guard/bans/1/unban", nil},
		{http.MethodGet, "/api/admin/ip-guard/ips/198.51.100.5", nil},
	}

	// 1. Unauthenticated -> 401; Member -> 403 on every IP Guard endpoint.
	for _, ep := range endpoints {
		r1 := doIPGuardReq(t, ts.URL, ep.method, ep.path, "", ep.body)
		_ = r1.Body.Close()
		if r1.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s unauthenticated: want 401, got %d", ep.method, ep.path, r1.StatusCode)
		}

		r2 := doIPGuardReq(t, ts.URL, ep.method, ep.path, memberToken, ep.body)
		_ = r2.Body.Close()
		if r2.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s member: want 403, got %d", ep.method, ep.path, r2.StatusCode)
		}
	}

	// 2. Admin overview defaults: auto_ban_enabled == false.
	resp := doIPGuardReq(t, ts.URL, http.MethodGet, "/api/admin/ip-guard/overview", adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview status=%d", resp.StatusCode)
	}
	var ov ipguard.OverviewResponse
	_ = json.NewDecoder(resp.Body).Decode(&ov)
	_ = resp.Body.Close()
	if ov.Config.AutoBanEnabled || !ov.Status.Enforcer.Available || !ov.Status.LogSource.Available {
		t.Fatalf("unexpected initial overview: cfg=%+v status=%+v", ov.Config, ov.Status)
	}

	// 3. Enable auto-ban switch and inject two consecutive 5-min windows (10 and 14 ports) for 198.51.100.66.
	resp = doIPGuardReq(t, ts.URL, http.MethodPut, "/api/admin/ip-guard/config", adminToken, map[string]any{"auto_ban_enabled": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable auto-ban status=%d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	var logBuf strings.Builder
	for i := 0; i < 10; i++ {
		ts1 := nowPtr.Add(time.Minute + time.Duration(i)*time.Second).UTC().Format(time.RFC3339)
		fmt.Fprintf(&logBuf, "%s vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.66 DST=203.0.113.10 PROTO=TCP SPT=%d DPT=%d SYN\n", ts1, 40000+i, 3001+i)
	}
	*nowPtr = nowPtr.Add(6 * time.Minute)
	for i := 0; i < 14; i++ {
		ts2 := nowPtr.Add(time.Duration(i) * time.Second).UTC().Format(time.RFC3339)
		fmt.Fprintf(&logBuf, "%s vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.66 DST=203.0.113.10 PROTO=TCP SPT=%d DPT=%d SYN\n", ts2, 41000+i, 3101+i)
	}
	if err := os.WriteFile(logPath, []byte(logBuf.String()), 0o644); err != nil {
		t.Fatalf("write synthetic logs: %v", err)
	}

	resp = doIPGuardReq(t, ts.URL, http.MethodPost, "/api/admin/ip-guard/refresh", adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh status=%d", resp.StatusCode)
	}
	_ = json.NewDecoder(resp.Body).Decode(&ov)
	_ = resp.Body.Close()
	if ov.Summary.ActiveBanCount != 1 || ov.Summary.TodayAutoBanCount != 1 || ov.Bans[0].TriggerWindow1Ports != 10 || ov.Bans[0].TriggerWindow2Ports != 14 {
		t.Fatalf("expected auto-ban with 10 & 14 ports, got summary=%+v bans=%+v", ov.Summary, ov.Bans)
	}
	autoBanID := ov.Bans[0].ID

	// 4. Fetch IP detail for 198.51.100.66.
	resp = doIPGuardReq(t, ts.URL, http.MethodGet, "/api/admin/ip-guard/ips/198.51.100.66", adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ip detail status=%d", resp.StatusCode)
	}
	var detail ipguard.IPDetailResponse
	_ = json.NewDecoder(resp.Body).Decode(&detail)
	_ = resp.Body.Close()
	if len(detail.Ports) != 24 || detail.BanStats.AutoCount != 1 || detail.ActiveBan == nil {
		t.Fatalf("unexpected ip detail: ports=%d stats=%+v active=%+v", len(detail.Ports), detail.BanStats, detail.ActiveBan)
	}

	// 5. Manual ban validation & IPv6 support.
	resp = doIPGuardReq(t, ts.URL, http.MethodPost, "/api/admin/ip-guard/bans", adminToken, map[string]any{
		"ip": "2001:db8::88", "duration": "7d", "reason": "  ",
	})
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty reason should return 400, got %d", resp.StatusCode)
	}

	resp = doIPGuardReq(t, ts.URL, http.MethodPost, "/api/admin/ip-guard/bans", adminToken, map[string]any{
		"ip": "2001:db8::88", "duration": "permanent", "reason": "手动永久封禁恶意扫描器",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("manual IPv6 ban want 201, got %d", resp.StatusCode)
	}
	var banRes struct {
		Ban      ipguard.BanDTO           `json:"ban"`
		Overview ipguard.OverviewResponse `json:"overview"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&banRes)
	_ = resp.Body.Close()
	if banRes.Ban.CreatedBy != "admin" || banRes.Ban.Source != "manual" || !banRes.Ban.KernelEnforced {
		t.Fatalf("unexpected manual ban response: %+v", banRes.Ban)
	}

	// IPv6 detail lookup works via URL path.
	resp = doIPGuardReq(t, ts.URL, http.MethodGet, "/api/admin/ip-guard/ips/2001%3Adb8%3A%3A88", adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("IPv6 detail lookup want 200, got %d", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// 6. Unban the auto-banned IP -> preserves history reason and does not re-ban on refresh.
	*nowPtr = nowPtr.Add(time.Minute)
	resp = doIPGuardReq(t, ts.URL, http.MethodPost, fmt.Sprintf("/api/admin/ip-guard/bans/%d/unban", autoBanID), adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unban want 200, got %d", resp.StatusCode)
	}
	_ = json.NewDecoder(resp.Body).Decode(&banRes)
	_ = resp.Body.Close()
	if banRes.Ban.Status != "unbanned" || banRes.Ban.UnbannedBy != "admin" {
		t.Fatalf("unexpected unban response: %+v", banRes.Ban)
	}

	resp = doIPGuardReq(t, ts.URL, http.MethodPost, "/api/admin/ip-guard/refresh", adminToken, nil)
	_ = json.NewDecoder(resp.Body).Decode(&ov)
	_ = resp.Body.Close()
	if ov.Summary.ActiveBanCount != 1 || fake.syncCalls == 0 {
		t.Fatalf("expected only IPv6 manual ban active (no re-ban of unbanned IP), got active=%d", ov.Summary.ActiveBanCount)
	}

	// 7. Paginated history endpoint returns the unbanned record accurately.
	resp = doIPGuardReq(t, ts.URL, http.MethodGet, "/api/admin/ip-guard/bans?status=history&limit=10&offset=0&q=198.51.100.66", adminToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /bans history status=%d", resp.StatusCode)
	}
	var histPage ipguard.BanListPageResponse
	_ = json.NewDecoder(resp.Body).Decode(&histPage)
	_ = resp.Body.Close()
	if histPage.Total != 1 || len(histPage.Items) != 1 || histPage.Items[0].Status != "unbanned" {
		t.Fatalf("unexpected history page: %+v", histPage)
	}
}

func TestIPGuardPortConflictBlocksWritesWithoutBlockingPortal(t *testing.T) {
	// Target port 443 conflicts with protected Cloudflare origin 443.
	_, ts, _, fake, _, adminToken, _ := setupIPGuardTestServer(t, []int{443}, []int{22})

	// Portal healthz and overview remain 100% available.
	rHealth := doIPGuardReq(t, ts.URL, http.MethodGet, "/healthz", "", nil)
	_ = rHealth.Body.Close()
	if rHealth.StatusCode != http.StatusOK {
		t.Fatalf("/healthz must stay 200 despite IP guard conflict, got %d", rHealth.StatusCode)
	}

	// Attempting manual ban or enabling auto-ban returns 409 Conflict with zero firewall writes.
	rBan := doIPGuardReq(t, ts.URL, http.MethodPost, "/api/admin/ip-guard/bans", adminToken, map[string]any{
		"ip": "198.51.100.5", "duration": "1h", "reason": "should be blocked",
	})
	_ = rBan.Body.Close()
	if rBan.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on protected port conflict, got %d", rBan.StatusCode)
	}

	rCfg := doIPGuardReq(t, ts.URL, http.MethodPut, "/api/admin/ip-guard/config", adminToken, map[string]any{
		"auto_ban_enabled": true,
	})
	_ = rCfg.Body.Close()
	if rCfg.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on auto-ban enable with port conflict, got %d", rCfg.StatusCode)
	}

	if fake.syncCalls != 0 {
		t.Fatalf("expected 0 enforcer writes under conflict, got %d", fake.syncCalls)
	}
}
