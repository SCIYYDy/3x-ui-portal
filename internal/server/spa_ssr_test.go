package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/webui"
)

func newSPATestHarness(t *testing.T, customFS fstest.MapFS) (*server.Server, *store.Store, *httptest.Server) {
	t.Helper()
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "spa_ssr.db"),
		DownloadsDir: filepath.Join(tmpDir, "downloads"),
		SessionTTL:   6 * time.Hour,
		SyncInterval: time.Minute,
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	authMgr := auth.NewManagerWithTTL("spa-ssr-test-jwt-secret", false, cfg.SessionTTL)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)
	if customFS != nil {
		srv.SetSPAFS(customFS)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, st, ts
}

func getHTMLBody(t *testing.T, cli *http.Client, targetURL string) (*http.Response, string) {
	t.Helper()
	resp, err := cli.Get(targetURL)
	if err != nil {
		t.Fatalf("GET %s: %v", targetURL, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s: %v", targetURL, err)
	}
	return resp, string(raw)
}

func TestSPAHTMLInjection_DefaultTitleXSSFaviconAndStaticAssets(t *testing.T) {
	mockDist := fstest.MapFS{
		"index.html": {
			Data: []byte(`<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <link id="portal-favicon" rel="icon" href="/favicon.ico" />
    <title>Portal</title>
    <script type="module" crossorigin src="/assets/app-12345.js"></script>
    <link rel="stylesheet" crossorigin href="/assets/app-12345.css">
  </head>
  <body><div id="app"></div></body>
</html>`),
		},
		"assets/app-12345.js": {
			Data: []byte(`console.log("asset-ok");`),
		},
		"assets/app-12345.css": {
			Data: []byte(`body { margin: 0; }`),
		},
	}

	_, _, ts := newSPATestHarness(t, mockDist)
	adminCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	// 1. Before any site_name is configured: neutral title "Portal", no "3x-ui", default /favicon.ico, no-store
	for _, route := range []string{"/", "/index.html", "/dashboard", "/admin/settings", "/login"} {
		resp, body := getHTMLBody(t, anonCli, ts.URL+route)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", route, resp.StatusCode)
		}
		if gotCT := resp.Header.Get("Content-Type"); !strings.HasPrefix(gotCT, "text/html; charset=utf-8") {
			t.Fatalf("GET %s: expected text/html; charset=utf-8, got %q", route, gotCT)
		}
		if gotCC := resp.Header.Get("Cache-Control"); gotCC != "no-store" {
			t.Fatalf("GET %s: expected Cache-Control no-store, got %q", route, gotCC)
		}
		if !strings.Contains(body, "<title>Portal</title>") {
			t.Fatalf("GET %s: expected neutral <title>Portal</title>, got:\n%s", route, body)
		}
		if strings.Contains(strings.ToLower(body), "3x-ui") {
			t.Fatalf("GET %s: unconfigured HTML must not expose 3x-ui keyword, got:\n%s", route, body)
		}
		if !strings.Contains(body, `<link id="portal-favicon" rel="icon" href="/favicon.ico" />`) {
			t.Fatalf("GET %s: expected default favicon link, got:\n%s", route, body)
		}
	}

	// 2. Setup admin without overriding site_name -> still neutral, no 3x-ui
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, ts.URL+"/api/setup", map[string]any{
		"username": "admin",
		"password": "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 3. Configure custom site_name -> reflected immediately across / and SPA subroutes
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, ts.URL+"/api/admin/settings", model.SiteSettings{
		SiteName: "Aurora Relay",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update settings failed (%d): %s", resp.StatusCode, string(raw))
	}
	for _, route := range []string{"/", "/dashboard", "/admin/settings"} {
		rHTML, body := getHTMLBody(t, anonCli, ts.URL+route)
		if rHTML.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", route, rHTML.StatusCode)
		}
		if rHTML.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s: expected Cache-Control no-store", route)
		}
		if !strings.Contains(body, "<title>Aurora Relay</title>") {
			t.Fatalf("GET %s: expected <title>Aurora Relay</title>, got:\n%s", route, body)
		}
	}

	// 4. XSS payload & special regex chars ($1, $&) in site_name must be escaped and not trigger regex expansion
	xssName := `</title><script>alert(1)</script>"& $1 $&`
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, ts.URL+"/api/admin/settings", model.SiteSettings{
		SiteName: xssName,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update settings xss failed (%d): %s", resp.StatusCode, string(raw))
	}
	_, xssBody := getHTMLBody(t, anonCli, ts.URL+"/admin/settings")
	wantEscaped := "<title>&lt;/title&gt;&lt;script&gt;alert(1)&lt;/script&gt;&#34;&amp; $1 $&amp;</title>"
	if !strings.Contains(xssBody, wantEscaped) {
		t.Fatalf("expected escaped title %q in HTML, got:\n%s", wantEscaped, xssBody)
	}
	if strings.Contains(xssBody, "<script>alert(1)</script>") {
		t.Fatalf("unescaped script payload injected into HTML:\n%s", xssBody)
	}

	// 5. Empty site_name reverts to neutral default "Portal" without exposing 3x-ui
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, ts.URL+"/api/admin/settings", model.SiteSettings{
		SiteName: "",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear site_name failed (%d): %s", resp.StatusCode, string(raw))
	}
	_, emptyBody := getHTMLBody(t, anonCli, ts.URL+"/")
	if !strings.Contains(emptyBody, "<title>Portal</title>") {
		t.Fatalf("expected <title>Portal</title> when site_name cleared, got:\n%s", emptyBody)
	}
	if strings.Contains(strings.ToLower(emptyBody), "3x-ui") {
		t.Fatalf("cleared site_name HTML must not contain 3x-ui:\n%s", emptyBody)
	}

	// 6. Upload custom PNG logo -> #portal-favicon injects /api/public/site-logo?v=... with type="image/png"
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	upResp, upRaw := uploadSiteLogoReq(t, adminCli, ts.URL, "logo.png", pngBytes)
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("upload png logo failed (%d): %s", upResp.StatusCode, string(upRaw))
	}
	var upOut struct {
		SiteLogoURL string `json:"site_logo_url"`
	}
	if err := json.Unmarshal(upRaw, &upOut); err != nil {
		t.Fatalf("decode upload out: %v", err)
	}
	_, logoHTML := getHTMLBody(t, anonCli, ts.URL+"/dashboard")
	wantFavicon := `<link id="portal-favicon" rel="icon" type="image/png" href="` + upOut.SiteLogoURL + `" />`
	if !strings.Contains(logoHTML, wantFavicon) {
		t.Fatalf("expected injected favicon %q, got:\n%s", wantFavicon, logoHTML)
	}

	// 7. Delete custom logo -> #portal-favicon reverts to /favicon.ico
	resp, raw = doJSONReq(t, adminCli, http.MethodDelete, ts.URL+"/api/admin/site-logo", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete site logo failed (%d): %s", resp.StatusCode, string(raw))
	}
	_, revertedHTML := getHTMLBody(t, anonCli, ts.URL+"/dashboard")
	if !strings.Contains(revertedHTML, `<link id="portal-favicon" rel="icon" href="/favicon.ico" />`) {
		t.Fatalf("expected reverted default favicon after delete, got:\n%s", revertedHTML)
	}
	if strings.Contains(revertedHTML, "/api/public/site-logo") {
		t.Fatalf("did not expect site-logo URL after delete, got:\n%s", revertedHTML)
	}

	// 8. Static /assets/* files are served normally without HTML injection or Cache-Control: no-store
	assetResp, assetBody := getHTMLBody(t, anonCli, ts.URL+"/assets/app-12345.js")
	if assetResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/app-12345.js: expected 200, got %d", assetResp.StatusCode)
	}
	if assetBody != `console.log("asset-ok");` {
		t.Fatalf("unexpected static JS body: %q", assetBody)
	}
	if assetResp.Header.Get("Cache-Control") == "no-store" {
		t.Fatalf("static asset should not inherit HTML Cache-Control: no-store")
	}

	// Missing /assets/* returns 404, not SPA HTML
	missingAssetResp, _ := getHTMLBody(t, anonCli, ts.URL+"/assets/does-not-exist.js")
	if missingAssetResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing /assets/*, got %d", missingAssetResp.StatusCode)
	}

	// Unknown /api/* returns 404 JSON, not SPA HTML
	api404Resp, api404Body := getHTMLBody(t, anonCli, ts.URL+"/api/does-not-exist")
	if api404Resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api/*, got %d", api404Resp.StatusCode)
	}
	if !strings.Contains(api404Body, "接口不存在") {
		t.Fatalf("expected JSON 404 body for /api/*, got %q", api404Body)
	}
}

func TestSPAHTMLInjection_DegradesSafelyOnStoreErrorAndMissingDist(t *testing.T) {
	// Empty distFS (no index.html built yet) + closed DB (store read failure) -> still returns 200 with neutral title, no 500, no 3x-ui
	_, st, ts := newSPATestHarness(t, fstest.MapFS{})
	anonCli := newHTTPClient(t)

	// Force store read errors by closing the SQLite connection
	_ = st.Close()

	resp, body := getHTMLBody(t, anonCli, ts.URL+"/admin/settings")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected graceful 200 fallback on store error, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on fallback HTML")
	}
	if !strings.Contains(body, "<title>Portal</title>") {
		t.Fatalf("expected fallback <title>Portal</title>, got:\n%s", body)
	}
	if !strings.Contains(body, `<link id="portal-favicon" rel="icon" href="/favicon.ico" />`) {
		t.Fatalf("expected default favicon on fallback HTML, got:\n%s", body)
	}
	if strings.Contains(strings.ToLower(body), "3x-ui") {
		t.Fatalf("fallback HTML must not expose 3x-ui keyword, got:\n%s", body)
	}
}

func TestSPAHTMLInjection_WithEmbeddedDistFS(t *testing.T) {
	distFS, err := webui.DistFS()
	if err != nil {
		t.Skip("embedded distFS unavailable")
	}
	f, err := distFS.Open("index.html")
	if err != nil {
		t.Skip("frontend dist/index.html not built yet; skipping embedded dist check")
	}
	_ = f.Close()

	_, _, ts := newSPATestHarness(t, nil)
	adminCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	resp, raw := doJSONReq(t, adminCli, http.MethodPost, ts.URL+"/api/setup", map[string]any{
		"site_name": "Edge Portal",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup failed (%d): %s", resp.StatusCode, string(raw))
	}

	rIndex, body := getHTMLBody(t, anonCli, ts.URL+"/")
	if rIndex.StatusCode != http.StatusOK || rIndex.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected 200 + no-store on /, got %d / %q", rIndex.StatusCode, rIndex.Header.Get("Cache-Control"))
	}
	if !strings.Contains(body, "<title>Edge Portal</title>") {
		t.Fatalf("expected <title>Edge Portal</title> in real Vite index.html, got:\n%s", body)
	}

	assetRe := regexp.MustCompile(`/assets/[^"'\s>]+\.js`)
	assetPath := assetRe.FindString(body)
	if assetPath == "" {
		t.Fatalf("expected built JS asset path in index.html, got:\n%s", body)
	}
	rAsset, err := anonCli.Get(ts.URL + assetPath)
	if err != nil {
		t.Fatalf("GET %s: %v", assetPath, err)
	}
	rAsset.Body.Close()
	if rAsset.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on built asset %s, got %d", assetPath, rAsset.StatusCode)
	}
	if rAsset.Header.Get("Cache-Control") == "no-store" {
		t.Fatalf("built static asset %s should not have Cache-Control: no-store", assetPath)
	}
}
