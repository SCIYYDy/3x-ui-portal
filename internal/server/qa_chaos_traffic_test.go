package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/traffic"
)

type deadlineTrackingRW struct {
	*httptest.ResponseRecorder
	writeDeadlineSet bool
}

func (d *deadlineTrackingRW) SetWriteDeadline(_ time.Time) error {
	d.writeDeadlineSet = true
	return nil
}

func TestChaosTrafficMiddlewareFlusherUnwrapChunkedAndCompress(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:               tmpDir,
		DBPath:                filepath.Join(tmpDir, "mw.db"),
		DownloadsDir:          filepath.Join(tmpDir, "downloads"),
		SessionTTL:            time.Hour,
		TrafficSampleInterval: 300 * time.Second,
		ConntrackMode:         "off",
		TrustProxy:            true,
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	authMgr := auth.NewManagerWithTTL("chaos-secret", false, cfg.SessionTTL)
	srv := New(cfg, st, authMgr, syncer.New(st, time.Minute, nil), nil, nil)

	// 1. Verify byteCountingResponseWriter supports both http.Flusher AND Unwrap() for http.ResponseController.
	var flusherOK, unwrapDeadlineOK bool
	streamingHandler := srv.trafficMetricsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(http.Flusher); ok {
			flusherOK = true
		}
		rc := http.NewResponseController(w)
		if err := rc.SetWriteDeadline(time.Now().Add(time.Second)); err == nil {
			unwrapDeadlineOK = true
		}
		// Read chunked request body
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("chunk-1-"))
		_ = rc.Flush()
		_, _ = w.Write([]byte("chunk-2"))
		_ = rc.Flush()
	}))

	// Send chunked request (ContentLength = -1)
	chunkedBody := strings.Repeat("UPLOAD", 500) // 3000 bytes
	req := httptest.NewRequest(http.MethodPost, "/api/stream-upload", io.NopCloser(strings.NewReader(chunkedBody)))
	req.ContentLength = -1
	req.Header.Set("CF-Connecting-IP", "198.51.100.200")
	rec := &deadlineTrackingRW{ResponseRecorder: httptest.NewRecorder()}
	streamingHandler.ServeHTTP(rec, req)

	if !flusherOK {
		t.Fatalf("byteCountingResponseWriter must implement http.Flusher")
	}
	if !unwrapDeadlineOK || !rec.writeDeadlineSet {
		t.Fatalf("byteCountingResponseWriter must implement Unwrap() so http.ResponseController.SetWriteDeadline works")
	}
	if rec.Body.String() != "chunk-1-chunk-2" {
		t.Fatalf("unexpected streaming body: %q", rec.Body.String())
	}

	items := srv.traffic.Aggregator().Drain()
	if len(items) != 1 {
		t.Fatalf("expected 1 recorded item, got %d: %+v", len(items), items)
	}
	if items[0].SourceIP != "198.51.100.200" || items[0].RxBytes != int64(len(chunkedBody)) || items[0].TxBytes != int64(len("chunk-1-chunk-2")) {
		t.Fatalf("unexpected chunked+streaming accounting: %+v", items[0])
	}

	// 2. Verify middleware ordering with middleware.Compress(5):
	//    trafficMetricsMiddleware wraps Compress(5), so gzip responses record ACTUAL compressed wire bytes!
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Seed a large compressible public response by saving a long site announcement (16 KB of repeated ASCII).
	settings := store.DefaultSiteSettings()
	settings.SiteName = "CompressTest"
	settings.Announcement = strings.Repeat("A", 16*1024)
	if err := st.SaveSiteSettings(context.Background(), settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	rawCli := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	// Identity request
	reqID, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/public/site", nil)
	reqID.Header.Set("Accept-Encoding", "identity")
	reqID.Header.Set("CF-Connecting-IP", "203.0.113.1")
	respID, err := rawCli.Do(reqID)
	if err != nil {
		t.Fatalf("identity request: %v", err)
	}
	bodyID, _ := io.ReadAll(respID.Body)
	_ = respID.Body.Close()

	// Gzip request
	reqGZ, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/public/site", nil)
	reqGZ.Header.Set("Accept-Encoding", "gzip")
	reqGZ.Header.Set("CF-Connecting-IP", "203.0.113.2")
	respGZ, err := rawCli.Do(reqGZ)
	if err != nil {
		t.Fatalf("gzip request: %v", err)
	}
	wireGZ, _ := io.ReadAll(respGZ.Body)
	_ = respGZ.Body.Close()
	if respGZ.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", respGZ.Header.Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(bytes.NewReader(wireGZ))
	if err != nil {
		t.Fatalf("gunzip verify: %v", err)
	}
	plainGZ, _ := io.ReadAll(gr)
	_ = gr.Close()
	if len(plainGZ) != len(bodyID) {
		t.Fatalf("gunzipped length mismatch: %d vs %d", len(plainGZ), len(bodyID))
	}

	var idRecorded, gzRecorded int64
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, it := range srv.traffic.Aggregator().Drain() {
			if it.SourceIP == "203.0.113.1" {
				idRecorded += it.TxBytes
			}
			if it.SourceIP == "203.0.113.2" {
				gzRecorded += it.TxBytes
			}
		}
		if idRecorded > 0 && gzRecorded > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if idRecorded != int64(len(bodyID)) {
		t.Fatalf("identity wire bytes mismatch: recorded=%d actual=%d", idRecorded, len(bodyID))
	}
	if gzRecorded != int64(len(wireGZ)) || gzRecorded >= idRecorded {
		t.Fatalf("gzip wire bytes mismatch: recorded=%d actualWire=%d identity=%d", gzRecorded, len(wireGZ), idRecorded)
	}
}

func TestChaosTrafficAPIInvalidParamsBoundaryValuesDownloadAuthAndConcurrentSample(t *testing.T) {
	const MB int64 = 1024 * 1024
	const KB int64 = 1024

	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:               tmpDir,
		DBPath:                filepath.Join(tmpDir, "chaos_api.db"),
		DownloadsDir:          filepath.Join(tmpDir, "downloads"),
		SessionTTL:            6 * time.Hour,
		TrafficSampleInterval: 300 * time.Second,
		ConntrackMode:         "off",
		TrustProxy:            true,
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)
	authMgr := auth.NewManagerWithTTL("chaos-api-secret", false, cfg.SessionTTL)
	authMgr.SetNowFunc(func() time.Time { return now })
	srv := New(cfg, st, authMgr, syncer.New(st, time.Minute, nil), nil, nil)
	srv.SetNowFunc(func() time.Time { return now })

	ts := httptest.NewServer(srv)
	defer ts.Close()

	newJarCli := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Jar: jar, Timeout: 10 * time.Second}
	}
	adminCli := newJarCli()
	memberCli := newJarCli()

	postJSON := func(cli *http.Client, method, path string, body any) (*http.Response, []byte) {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, ts.URL+path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, raw
	}

	// Setup admin, plan, invite, and register member "charlie".
	resp, raw := postJSON(adminCli, http.MethodPost, "/api/setup", map[string]any{
		"site_name": "ChaosPortal", "username": "admin", "password": "AdminPassword1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = postJSON(adminCli, http.MethodPost, "/api/admin/plans", map[string]any{
		"name": "P", "traffic_limit_gb": 50, "traffic_rate": 1.0, "valid_days": 30,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan (%d): %s", resp.StatusCode, string(raw))
	}
	var planOut struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planOut)

	resp, raw = postJSON(adminCli, http.MethodPost, "/api/admin/invites", map[string]any{
		"code": "CHAOS-INV", "plan_id": planOut.Plan.ID, "max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = postJSON(memberCli, http.MethodPost, "/api/auth/register", map[string]any{
		"invite_code": "CHAOS-INV", "username": "charlie", "password": "MemberPassword1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register charlie (%d): %s", resp.StatusCode, string(raw))
	}

	// 1. Upload installer and have authenticated member "charlie" download it via /api/downloads/{id}/file.
	//    Verify middleware_traffic (which runs BEFORE requireAuth!) captures real actor="charlie", source_ip, and filename!
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("name", "V2RayN")
	_ = mw.WriteField("platform", "windows")
	_ = mw.WriteField("version", "7.1")
	_ = mw.WriteField("storage_mode", "local")
	fw, _ := mw.CreateFormFile("file", "v2rayn-win64.zip")
	dlData := make([]byte, 64*KB)
	for i := range dlData {
		dlData[i] = byte((i*13 + 7) ^ (i >> 2))
	}
	_, _ = fw.Write(dlData)
	_ = mw.Close()

	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/admin/downloads", &mp)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := adminCli.Do(upReq)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	upRaw, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload (%d): %s", upResp.StatusCode, string(upRaw))
	}
	var dlOut struct {
		Download model.DownloadItem `json:"download"`
	}
	_ = json.Unmarshal(upRaw, &dlOut)

	// Clear pre-download aggregator noise, then perform download as charlie.
	_ = srv.traffic.Aggregator().Drain()

	dlReq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/downloads/%d/file", ts.URL, dlOut.Download.ID), nil)
	dlReq.Header.Set("CF-Connecting-IP", "198.51.100.123")
	dlReq.Header.Set("Accept-Encoding", "identity")
	dlResp, err := memberCli.Do(dlReq)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	gotDL, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || int64(len(gotDL)) != 64*KB {
		t.Fatalf("download status=%d len=%d", dlResp.StatusCode, len(gotDL))
	}

	var matchedDL bool
	var dlItems []store.TrafficTopItem
	dlDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(dlDeadline) {
		batch := srv.traffic.Aggregator().Drain()
		dlItems = append(dlItems, batch...)
		for _, it := range batch {
			if it.Category == traffic.CategoryPortalDownload {
				if it.Actor != "charlie" || it.SourceIP != "198.51.100.123" ||
					!strings.Contains(it.Target, "v2rayn-win64.zip") || it.TxBytes != 64*KB {
					t.Fatalf("download attribution mismatch: %+v", it)
				}
				matchedDL = true
			}
		}
		if matchedDL {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !matchedDL {
		t.Fatalf("expected portal_download record for charlie, got %+v", dlItems)
	}

	// 2. Test all invalid parameters on /api/admin/traffic/summary and /api/admin/traffic/non-node/top.
	badRequests := []string{
		"/api/admin/traffic/summary?range=hack",
		"/api/admin/traffic/summary?range=1y",
		"/api/admin/traffic/non-node/top?range=hack",
		"/api/admin/traffic/non-node/top?hour_ts=-1",
		"/api/admin/traffic/non-node/top?hour_ts=0",
		"/api/admin/traffic/non-node/top?hour_ts=notanumber",
		"/api/admin/traffic/non-node/top?limit=-5",
		"/api/admin/traffic/non-node/top?limit=0",
		"/api/admin/traffic/non-node/top?limit=abc",
		"/api/admin/traffic/non-node/top?category=invalid",
		"/api/admin/traffic/non-node/top?category=,,,",
		"/api/admin/traffic/non-node/top?category=portal_web,invalid",
	}
	for _, p := range badRequests {
		r, body := postJSON(adminCli, http.MethodGet, p, nil)
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s expected 400 Bad Request, got %d (%s)", p, r.StatusCode, string(body))
		}
	}

	// Boundary valid parameters: huge hour_ts=99999999999, huge limit=100000 (clamped to 100), range=90d (clamped to 7d).
	resp, raw = postJSON(adminCli, http.MethodGet, "/api/admin/traffic/non-node/top?range=90d&hour_ts=99999999999&limit=100000", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("boundary top query expected 200, got %d: %s", resp.StatusCode, string(raw))
	}
	var boundTop struct {
		Range           string `json:"range"`
		DetailClamped7d bool   `json:"detail_clamped_7d"`
		Items           []any  `json:"items"`
	}
	if err := json.Unmarshal(raw, &boundTop); err != nil {
		t.Fatalf("decode boundary top: %v", err)
	}
	if boundTop.Range != "7d" || !boundTop.DetailClamped7d || boundTop.Items == nil {
		t.Fatalf("unexpected boundary top response: %+v", boundTop)
	}

	// 3. Test nic_total < node_nic (clamped non_node_other == 0, non_node_ratio in [0,1], no NaN/Inf)
	//    AND exact 29% IEEE-754 alert threshold (0.29 * 100 == 28.999999999999996 regression!).
	ctx := context.Background()
	curHour := now.Truncate(time.Hour).Unix()
	prevHour := now.Truncate(time.Hour).Add(-time.Hour).Unix()

	// Hour A: nic_total (10MB) < node_nic (100MB)!
	if err := st.UpsertTrafficHourlyDelta(ctx, store.TrafficHourlyRow{
		HourTS:               prevHour,
		NICRxBytes:           5 * MB,
		NICTxBytes:           5 * MB,
		NodeManagedUpBytes:   25 * MB,
		NodeManagedDownBytes: 25 * MB, // 50MB raw * 2.0 = 100MB NIC > 10MB nic_total!
		SampleCount:          1,
	}); err != nil {
		t.Fatalf("seed nic<node hour: %v", err)
	}

	resp, raw = postJSON(adminCli, http.MethodGet, "/api/admin/traffic/summary?range=24h", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("summary nic<node (%d): %s", resp.StatusCode, string(raw))
	}
	var sumCheck struct {
		Pie trafficPieSummary `json:"pie"`
	}
	if err := json.Unmarshal(raw, &sumCheck); err != nil {
		t.Fatalf("decode summary nic<node: %v", err)
	}
	if sumCheck.Pie.NonNodeOtherBytes != 0 || math.IsNaN(sumCheck.Pie.NonNodeRatio) || math.IsInf(sumCheck.Pie.NonNodeRatio, 0) ||
		sumCheck.Pie.NonNodeRatio < 0 || sumCheck.Pie.NonNodeRatio > 1 {
		t.Fatalf("invalid pie when nic_total < node_nic: %+v", sumCheck.Pie)
	}

	// Now test exact 29% alert threshold: set alert threshold = 29%, min = 1MB; add 90MB NIC + 29MB portal_download so total NIC = 100MB, non_node = 29MB (exactly 0.29!).
	settings, _ := st.GetSiteSettings(ctx)
	settings.TrafficNICFactor = 2.0
	settings.TrafficAlertRatioPercent = 29
	settings.TrafficAlertMinMB = 1
	if err := st.SaveSiteSettings(ctx, settings); err != nil {
		t.Fatalf("save 29%% alert settings: %v", err)
	}
	if err := st.UpsertTrafficHourlyDelta(ctx, store.TrafficHourlyRow{
		HourTS:               curHour,
		NICRxBytes:           45 * MB,
		NICTxBytes:           45 * MB, // total across 24h = 10 + 90 = 100MB
		NodeManagedUpBytes:   15 * MB,
		NodeManagedDownBytes: 15 * MB, // 30MB raw * 2.0 = 60MB; Wait: 90 - 60 - 29 = 1MB non_node_other -> adjust to 30.5MB so non_node_other = 0!
		PortalDownloadBytes:  29 * MB,
		SampleCount:          1,
	}); err != nil {
		t.Fatalf("seed 29%% hour: %v", err)
	}
	// Add 512KB raw (=1MB NIC) to curHour so curHour non_node_other = 90 - 61 - 29 = 0, exact non_node_total = 29MB / 100MB = 0.29!
	if err := st.UpsertTrafficHourlyDelta(ctx, store.TrafficHourlyRow{
		HourTS:             curHour,
		NodeManagedUpBytes: 512 * KB,
		SampleCount:        1,
	}); err != nil {
		t.Fatalf("adjust 29%% hour: %v", err)
	}

	resp, raw = postJSON(adminCli, http.MethodGet, "/api/admin/traffic/summary?range=24h", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("summary 29%% (%d): %s", resp.StatusCode, string(raw))
	}
	if err := json.Unmarshal(raw, &sumCheck); err != nil {
		t.Fatalf("decode summary 29%%: %v", err)
	}
	if sumCheck.Pie.NonNodeRatio != 0.29 || !sumCheck.Pie.Alert {
		t.Fatalf("expected exact 29%% threshold to trigger alert=true (float64 precision regression), got ratio=%v alert=%v pie=%+v",
			sumCheck.Pie.NonNodeRatio, sumCheck.Pie.Alert, sumCheck.Pie)
	}

	// 4. Concurrent manual sample flood (20 goroutines hitting POST /api/admin/traffic/sample simultaneously under -race):
	//    Exactly 1 must run unthrottled and the remaining 19 must be cleanly throttled with 200 OK!
	var wg sync.WaitGroup
	var unthrottledCount atomic.Int32
	var throttledCount atomic.Int32
	errCh := make(chan error, 20)

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/admin/traffic/sample", nil)
			res, err := adminCli.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			b, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				errCh <- fmt.Errorf("status %d: %s", res.StatusCode, string(b))
				return
			}
			var out traffic.ManualSampleResult
			if err := json.Unmarshal(b, &out); err != nil {
				errCh <- err
				return
			}
			if out.Throttled {
				throttledCount.Add(1)
			} else {
				unthrottledCount.Add(1)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if unthrottledCount.Load() != 1 || throttledCount.Load() != 19 {
		t.Fatalf("expected exactly 1 unthrottled and 19 throttled under concurrent manual sample flood, got unthrottled=%d throttled=%d",
			unthrottledCount.Load(), throttledCount.Load())
	}
}
