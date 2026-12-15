package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type stageBMockXUI struct {
	mu       sync.Mutex
	nicRx    int64
	nicTx    int64
	inbounds []xui.Inbound
}

func (m *stageBMockXUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/panel/api/server/status":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj": map[string]any{
				"netTraffic": map[string]any{
					"recv": m.nicRx,
					"sent": m.nicTx,
				},
			},
		})
	case "/panel/api/inbounds/list":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"obj":     m.inbounds,
		})
	case "/panel/api/clients/add":
		_, _ = w.Write([]byte(`{"success":true,"msg":"added"}`))
	default:
		if strings.HasPrefix(r.URL.Path, "/panel/api/clients/traffic/") {
			_, _ = w.Write([]byte(`{"success":true,"obj":null}`))
			return
		}
		http.NotFound(w, r)
	}
}

func TestStageBTrafficMonitorAPIsMiddlewareAndE2E(t *testing.T) {
	const KB int64 = 1024
	const MB int64 = 1024 * 1024

	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:               tmpDir,
		DBPath:                filepath.Join(tmpDir, "stage_b.db"),
		DownloadsDir:          filepath.Join(tmpDir, "downloads"),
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
	curNow := time.Date(2026, 12, 15, 14, 10, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		curNow = curNow.Add(d)
		clockMu.Unlock()
	}

	authMgr := auth.NewManagerWithTTL("stage-b-jwt-secret", false, cfg.SessionTTL)
	authMgr.SetNowFunc(nowFn)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)
	srv.SetNowFunc(nowFn)

	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	mockXUI := &stageBMockXUI{
		nicRx: 500 * MB,
		nicTx: 500 * MB,
		inbounds: []xui.Inbound{
			{
				ID:       1,
				Remark:   "HK-Main",
				Protocol: "vless",
				Port:     443,
				Enable:   true,
				Settings: `{"clients":[]}`,
				StreamSettings: `{"network":"ws","security":"tls"}`,
				ClientStats: []xui.ClientTraffic{
					{InboundID: 1, Email: "bob-in1", Enable: true, Up: 0, Down: 0},
					{InboundID: 1, Email: "rogue-user", Enable: true, Up: 0, Down: 0},
				},
			},
		},
	}
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	adminCli := newHTTPClient(t)
	memberCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	// 1. Setup admin & configure 3x-ui + traffic monitor alert thresholds
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Stage B 门户",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:                     "Stage B 门户",
		PublicBaseURL:                portalTS.URL,
		TrafficSampleIntervalSeconds: 180,
		TrafficNICFactor:             2.0,
		TrafficAlertRatioPercent:     25,
		TrafficAlertMinMB:            1, // 1 MB threshold so test triggers alert cleanly
		XUI: model.XUIConfig{
			BaseURL:    xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   "stage-b-token",
			APIVersion: model.XUIAPIVersionV3,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings (%d): %s", resp.StatusCode, string(raw))
	}
	var setResp struct {
		Settings model.SiteSettings `json:"settings"`
	}
	_ = json.Unmarshal(raw, &setResp)
	if setResp.Settings.TrafficSampleIntervalSeconds != 180 || setResp.Settings.TrafficNICFactor != 2.0 ||
		setResp.Settings.TrafficAlertRatioPercent != 25 || setResp.Settings.TrafficAlertMinMB != 1 {
		t.Fatalf("unexpected saved traffic settings: %+v", setResp.Settings)
	}

	// 2. Create 2.0x rate plan, invite, and register member "bob"
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", map[string]any{
		"name":             "2x测试套餐",
		"traffic_limit_gb": 50,
		"traffic_rate":     2.0,
		"valid_days":       30,
		"inbound_bindings": []model.PlanInboundBinding{{InboundID: 1, Remark: "HK-Main"}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan (%d): %s", resp.StatusCode, string(raw))
	}
	var planResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planResp)

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"code":     "STAGE-B-INV",
		"plan_id":  planResp.Plan.ID,
		"max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"invite_code": "STAGE-B-INV",
		"username":    "bob",
		"password":    "MemberPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register bob (%d): %s", resp.StatusCode, string(raw))
	}
	var regResp struct {
		User model.User `json:"user"`
	}
	_ = json.Unmarshal(raw, &regResp)
	subToken := regResp.User.SubToken

	// 3. AuthZ checks: anon -> 401, member -> 403 on all 3 admin traffic endpoints
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/admin/traffic/summary?range=24h"},
		{http.MethodGet, "/api/admin/traffic/non-node/top?range=24h&category=source_ip"},
		{http.MethodPost, "/api/admin/traffic/sample"},
	} {
		rAnon, _ := doJSONReq(t, anonCli, tc.method, portalTS.URL+tc.path, nil)
		if rAnon.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anon %s %s expected 401, got %d", tc.method, tc.path, rAnon.StatusCode)
		}
		rMem, _ := doJSONReq(t, memberCli, tc.method, portalTS.URL+tc.path, nil)
		if rMem.StatusCode != http.StatusForbidden {
			t.Fatalf("member %s %s expected 403, got %d", tc.method, tc.path, rMem.StatusCode)
		}
	}

	// 4. Upload a 256 KB local installer so bob can download it through byte-counting middleware
	var mpBuf bytes.Buffer
	mpWriter := multipart.NewWriter(&mpBuf)
	_ = mpWriter.WriteField("name", "ClashVerge")
	_ = mpWriter.WriteField("platform", "macos")
	_ = mpWriter.WriteField("version", "1.0.0")
	_ = mpWriter.WriteField("storage_mode", "local")
	fw, err := mpWriter.CreateFormFile("file", "clash-verge.dmg")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	// Use incompressible-ish pseudo-random bytes so gzip doesn't collapse size to tiny bytes.
	payload256KB := make([]byte, 256*KB)
	for i := range payload256KB {
		payload256KB[i] = byte((i*31 + 17) ^ (i >> 3))
	}
	_, _ = fw.Write(payload256KB)
	_ = mpWriter.Close()

	upReq, _ := http.NewRequest(http.MethodPost, portalTS.URL+"/api/admin/downloads", &mpBuf)
	upReq.Header.Set("Content-Type", mpWriter.FormDataContentType())
	upResp, err := adminCli.Do(upReq)
	if err != nil {
		t.Fatalf("upload download: %v", err)
	}
	upRaw, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload download (%d): %s", upResp.StatusCode, string(upRaw))
	}
	var dlCreateResp struct {
		Download model.DownloadItem `json:"download"`
	}
	_ = json.Unmarshal(upRaw, &dlCreateResp)

	// 5. Initial baseline sample via POST /api/admin/traffic/sample
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/traffic/sample", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sample 1 (%d): %s", resp.StatusCode, string(raw))
	}

	// Verify 15s cooldown throttling on immediate second trigger
	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/traffic/sample", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sample throttled (%d): %s", resp.StatusCode, string(raw))
	}
	var throttleResp struct {
		Throttled            bool `json:"throttled"`
		CooldownRemainingSec int  `json:"cooldown_remaining_seconds"`
	}
	_ = json.Unmarshal(raw, &throttleResp)
	if !throttleResp.Throttled || throttleResp.CooldownRemainingSec <= 0 {
		t.Fatalf("expected cooldown throttling, got %+v (%s)", throttleResp, string(raw))
	}

	// 6. Generate real Layer 1 + Layer 2 traffic:
	// - Bob downloads the 256KB installer with CF-Connecting-IP: 198.51.100.77
	dlReq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/downloads/%d/file", portalTS.URL, dlCreateResp.Download.ID), nil)
	dlReq.Header.Set("CF-Connecting-IP", "198.51.100.77")
	dlReq.Header.Set("Accept-Encoding", "identity")
	dlResp, err := memberCli.Do(dlReq)
	if err != nil {
		t.Fatalf("download file: %v", err)
	}
	dlBody, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || int64(len(dlBody)) != 256*KB {
		t.Fatalf("expected 200 with 256KB body, got status=%d len=%d", dlResp.StatusCode, len(dlBody))
	}

	// - Bob fetches subscription with X-Forwarded-For: 203.0.113.55, 10.0.0.1
	subReq, _ := http.NewRequest(http.MethodGet, portalTS.URL+"/sub/"+subToken+"?format=v2ray", nil)
	subReq.Header.Set("X-Forwarded-For", "203.0.113.55, 10.0.0.1")
	subReq.Header.Set("Accept-Encoding", "identity")
	subResp, err := anonCli.Do(subReq)
	if err != nil {
		t.Fatalf("fetch sub: %v", err)
	}
	_, _ = io.ReadAll(subResp.Body)
	_ = subResp.Body.Close()
	if subResp.StatusCode != http.StatusOK {
		t.Fatalf("expected sub 200, got %d", subResp.StatusCode)
	}

	// - Advance clock by 20s (past 15s cooldown) and bump 3x-ui + NIC counters:
	//   bob raw = 2 MB (at nic_factor=2.0 -> 4 MB NIC), rogue-user raw = 1 MB (-> 2 MB NIC),
	//   NIC delta = +10 MB total -> non_node_total ≈ 4 MB (40% >= 25% & >= 1 MB -> alert = true!).
	advanceClock(20 * time.Second)
	mockXUI.mu.Lock()
	mockXUI.nicRx += 5 * MB
	mockXUI.nicTx += 5 * MB
	mockXUI.inbounds[0].ClientStats[0].Up += 512 * KB
	mockXUI.inbounds[0].ClientStats[0].Down += 1536 * KB // total 2 MB raw
	mockXUI.inbounds[0].ClientStats[1].Up += 256 * KB
	mockXUI.inbounds[0].ClientStats[1].Down += 768 * KB // total 1 MB raw unmanaged
	mockXUI.mu.Unlock()

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/traffic/sample", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sample 2 (%d): %s", resp.StatusCode, string(raw))
	}

	// 7. Verify GET /api/admin/traffic/summary?range=24h
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/traffic/summary?range=24h", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("summary 24h (%d): %s", resp.StatusCode, string(raw))
	}
	var sum24 struct {
		Range       string  `json:"range"`
		Granularity string  `json:"granularity"`
		NICFactor   float64 `json:"nic_factor"`
		Pie         struct {
			NodeManagedNICBytes   int64   `json:"node_managed_nic_bytes"`
			NodeUnmanagedNICBytes int64   `json:"node_unmanaged_nic_bytes"`
			NonNodeTotalBytes     int64   `json:"non_node_total_bytes"`
			NICTotalBytes         int64   `json:"nic_total_bytes"`
			NodeManagedRawBytes   int64   `json:"node_managed_raw_bytes"`
			PortalDownloadBytes   int64   `json:"portal_download_bytes"`
			NonNodeRatio          float64 `json:"non_node_ratio"`
			Alert                 bool    `json:"alert"`
		} `json:"pie"`
		Series    []map[string]any `json:"series"`
		Collector struct {
			NICSource       string   `json:"nic_source"`
			IntervalSeconds int      `json:"interval_seconds"`
			Layers          []string `json:"layers"`
		} `json:"collector"`
	}
	if err := json.Unmarshal(raw, &sum24); err != nil {
		t.Fatalf("decode summary 24h: %v", err)
	}
	if sum24.Granularity != "hour" || len(sum24.Series) != 24 {
		t.Fatalf("expected 24 hourly points, got gran=%q len=%d", sum24.Granularity, len(sum24.Series))
	}
	if sum24.Pie.NICTotalBytes != 10*MB || sum24.Pie.NodeManagedRawBytes != 2*MB ||
		sum24.Pie.NodeManagedNICBytes != 4*MB || sum24.Pie.NodeUnmanagedNICBytes != 2*MB {
		t.Fatalf("unexpected pie breakdown: %+v", sum24.Pie)
	}
	if sum24.Pie.PortalDownloadBytes != 256*KB {
		t.Fatalf("expected portal_download_bytes=256KB (%d), got %d", 256*KB, sum24.Pie.PortalDownloadBytes)
	}
	if !sum24.Pie.Alert || sum24.Pie.NonNodeRatio < 0.39 {
		t.Fatalf("expected alert=true and non_node_ratio~0.4, got %+v", sum24.Pie)
	}
	if sum24.Collector.NICSource != "3x-ui" || sum24.Collector.IntervalSeconds != 180 {
		t.Fatalf("unexpected collector metadata: %+v", sum24.Collector)
	}

	// 8. Verify GET /api/admin/traffic/non-node/top with category=source_ip, unmanaged_inbound, and hour_ts filter
	curHourTS := nowFn().Truncate(time.Hour).Unix()
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, fmt.Sprintf("%s/api/admin/traffic/non-node/top?range=24h&hour_ts=%d&category=source_ip", portalTS.URL, curHourTS), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("top source_ip (%d): %s", resp.StatusCode, string(raw))
	}
	if strings.Contains(string(raw), subToken) {
		t.Fatalf("top items leaked secret subToken!")
	}
	var topIPResp struct {
		HourTS int64 `json:"hour_ts"`
		Items  []struct {
			SourceIP   string   `json:"source_ip"`
			Actor      string   `json:"actor"`
			Target     string   `json:"target"`
			TxBytes    int64    `json:"tx_bytes"`
			Categories []string `json:"categories"`
		} `json:"items"`
	}
	_ = json.Unmarshal(raw, &topIPResp)
	if topIPResp.HourTS != curHourTS {
		t.Fatalf("expected hour_ts=%d, got %d", curHourTS, topIPResp.HourTS)
	}
	var sawCFDownloader, sawXFFSub bool
	for _, it := range topIPResp.Items {
		if it.SourceIP == "198.51.100.77" && strings.Contains(it.Actor, "bob") && it.TxBytes == 256*KB {
			sawCFDownloader = true
		}
		if it.SourceIP == "203.0.113.55" && strings.Contains(it.Actor, "bob") && strings.Contains(it.Target, "/sub") {
			sawXFFSub = true
		}
	}
	if !sawCFDownloader || !sawXFFSub {
		t.Fatalf("expected CF downloader IP + XFF sub IP with actor=bob, got %+v", topIPResp.Items)
	}

	// Check unmanaged_inbound category returns rogue-user
	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/traffic/non-node/top?range=24h&category=unmanaged_inbound", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("top unmanaged (%d): %s", resp.StatusCode, string(raw))
	}
	if !strings.Contains(string(raw), "rogue-user") {
		t.Fatalf("expected rogue-user in unmanaged_inbound top, got %s", string(raw))
	}

	// 9. Seed an older (>7d) hourly row, compact it into traffic_daily, and verify range=30d returns day granularity stitching both!
	oldHour := nowFn().Truncate(time.Hour).Add(-12 * 24 * time.Hour).Unix()
	if err := st.UpsertTrafficHourlyDelta(context.Background(), store.TrafficHourlyRow{
		HourTS:            oldHour,
		NICRxBytes:        20 * MB,
		NICTxBytes:        20 * MB,
		NonNodeOtherBytes: 40 * MB,
		SampleCount:       1,
	}); err != nil {
		t.Fatalf("seed old hour: %v", err)
	}
	if err := st.CompactTrafficHistory(context.Background(), nowFn()); err != nil {
		t.Fatalf("compact history: %v", err)
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/traffic/summary?range=30d", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("summary 30d (%d): %s", resp.StatusCode, string(raw))
	}
	var sum30 struct {
		Granularity string `json:"granularity"`
		Pie         struct {
			NICTotalBytes int64 `json:"nic_total_bytes"`
		} `json:"pie"`
		Series []any `json:"series"`
	}
	_ = json.Unmarshal(raw, &sum30)
	if sum30.Granularity != "day" || len(sum30.Series) != 30 {
		t.Fatalf("expected 30 daily points, got gran=%q len=%d", sum30.Granularity, len(sum30.Series))
	}
	// Total NIC across 30d = 40 MB archived (12 days ago) + 10 MB today = 50 MB!
	if sum30.Pie.NICTotalBytes != 50*MB {
		t.Fatalf("expected 30d seamless stitched NIC total=50MB (%d), got %d", 50*MB, sum30.Pie.NICTotalBytes)
	}
}
