package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
)

func uploadSiteLogoReq(t *testing.T, cli *http.Client, baseURL, filename string, content []byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("Write multipart file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/admin/site-logo", &buf)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("Do upload request: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func TestSiteLogoUploadFormatsSecurityHeadersPermissionsAndDeleteFlow(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.Config{
		DataDir:      tmpDir,
		DBPath:       filepath.Join(tmpDir, "site_logo.db"),
		DownloadsDir: filepath.Join(tmpDir, "downloads"),
		SessionTTL:   6 * time.Hour,
		SyncInterval: time.Minute,
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mockXUI := newE2EMockXUI()
	xuiTS := httptest.NewServer(mockXUI)
	defer xuiTS.Close()

	authMgr := auth.NewManagerWithTTL("site-logo-test-jwt-secret", false, cfg.SessionTTL)
	sy := syncer.New(st, cfg.SyncInterval, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)
	portalTS := httptest.NewServer(srv)
	defer portalTS.Close()

	adminCli := newHTTPClient(t)
	memberCli := newHTTPClient(t)
	anonCli := newHTTPClient(t)

	// Setup admin & 3x-ui & member user for permission check
	resp, raw := doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/setup", map[string]any{
		"site_name": "Tab Logo 门户",
		"username":  "admin",
		"password":  "AdminPass123",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("setup admin failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName: "Tab Logo 门户",
		XUI: model.XUIConfig{
			BaseURL:    xuiTS.URL,
			AuthMode:   model.XUIAuthBearer,
			APIToken:   mockXUI.token,
			APIVersion: model.XUIAPIVersionV3,
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update settings failed (%d): %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/plans", model.Plan{
		Name:           "Default",
		TrafficLimitGB: 10,
		ResetCycle:     "none",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create plan failed (%d): %s", resp.StatusCode, string(raw))
	}
	var planResp struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.Unmarshal(raw, &planResp)

	resp, raw = doJSONReq(t, adminCli, http.MethodPost, portalTS.URL+"/api/admin/invites", map[string]any{
		"plan_id":  planResp.Plan.ID,
		"max_uses": 5,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, string(raw))
	}
	var invResp struct {
		Invites []model.InviteCode `json:"invites"`
	}
	_ = json.Unmarshal(raw, &invResp)

	resp, raw = doJSONReq(t, memberCli, http.MethodPost, portalTS.URL+"/api/auth/register", map[string]any{
		"username":    "member1",
		"password":    "MemberPass123",
		"invite_code": invResp.Invites[0].Code,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register member failed (%d): %s", resp.StatusCode, string(raw))
	}

	// 1. Initial state: no logo -> /favicon.ico returns 204, /api/public/site-logo returns 404, /api/public/site has ""
	rFav, err := anonCli.Get(portalTS.URL + "/favicon.ico")
	if err != nil {
		t.Fatalf("GET /favicon.ico: %v", err)
	}
	rFav.Body.Close()
	if rFav.StatusCode != http.StatusNoContent {
		t.Fatalf("expected /favicon.ico 204 when empty, got %d", rFav.StatusCode)
	}

	rLogo404, err := anonCli.Get(portalTS.URL + "/api/public/site-logo")
	if err != nil {
		t.Fatalf("GET /api/public/site-logo: %v", err)
	}
	rLogo404.Body.Close()
	if rLogo404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected /api/public/site-logo 404 when empty, got %d", rLogo404.StatusCode)
	}

	resp, raw = doJSONReq(t, anonCli, http.MethodGet, portalTS.URL+"/api/public/site", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/public/site failed (%d): %s", resp.StatusCode, string(raw))
	}
	var pubSite struct {
		SiteName    string `json:"site_name"`
		SiteLogoURL string `json:"site_logo_url"`
	}
	_ = json.Unmarshal(raw, &pubSite)
	if pubSite.SiteLogoURL != "" {
		t.Fatalf("expected empty site_logo_url initially, got %q", pubSite.SiteLogoURL)
	}

	// 2. Permission checks: unauthenticated -> 401, non-admin member -> 403
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	icoBytes := []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10, 0x00, 0x00, 0x01, 0x00, 0x20, 0x00}
	webpBytes := []byte{'R', 'I', 'F', 'F', 0x24, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}

	resp, _ = uploadSiteLogoReq(t, anonCli, portalTS.URL, "logo.png", pngBytes)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anon upload, got %d", resp.StatusCode)
	}
	resp, _ = uploadSiteLogoReq(t, memberCli, portalTS.URL, "logo.png", pngBytes)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member upload, got %d", resp.StatusCode)
	}
	resp, _ = doJSONReq(t, memberCli, http.MethodDelete, portalTS.URL+"/api/admin/site-logo", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member delete, got %d", resp.StatusCode)
	}

	// 3. Reject SVG (anti-XSS), spoofed text file, empty file, and >2MB file
	svgPayload := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	for _, tc := range []struct {
		name    string
		fname   string
		payload []byte
	}{
		{"svg with svg ext", "xss.svg", svgPayload},
		{"svg disguised as png", "xss.png", svgPayload},
		{"plain text disguised as ico", "fake.ico", []byte("not an icon at all")},
		{"empty file", "empty.png", []byte{}},
		{"oversized >2MB file", "big.png", append(append([]byte{}, pngBytes...), make([]byte, (2<<20)+100)...)},
	} {
		rBad, badRaw := uploadSiteLogoReq(t, adminCli, portalTS.URL, tc.fname, tc.payload)
		if rBad.StatusCode < 400 || rBad.StatusCode >= 500 {
			t.Fatalf("%s: expected 4xx rejection, got %d (%s)", tc.name, rBad.StatusCode, string(badRaw))
		}
	}

	// 4. Upload PNG / ICO / WebP / JPEG successively -> verify version changes, old files removed, headers & bodies match
	formats := []struct {
		filename    string
		diskName    string
		contentType string
		payload     []byte
	}{
		{"../evil/logo.png", "site-logo.png", "image/png", pngBytes},
		{"favicon.ico", "site-logo.ico", "image/x-icon", icoBytes},
		{"logo.webp", "site-logo.webp", "image/webp", webpBytes},
		{"avatar.jpg", "site-logo.jpg", "image/jpeg", jpegBytes},
	}

	seenVersions := make(map[string]struct{})
	var lastLogoURL string
	for _, f := range formats {
		upResp, upRaw := uploadSiteLogoReq(t, adminCli, portalTS.URL, f.filename, f.payload)
		if upResp.StatusCode != http.StatusOK {
			t.Fatalf("upload %s failed (%d): %s", f.filename, upResp.StatusCode, string(upRaw))
		}
		var out struct {
			SiteLogoURL string `json:"site_logo_url"`
		}
		if err := json.Unmarshal(upRaw, &out); err != nil {
			t.Fatalf("decode upload response: %v", err)
		}
		if !strings.HasPrefix(out.SiteLogoURL, "/api/public/site-logo?v=") {
			t.Fatalf("unexpected site_logo_url: %q", out.SiteLogoURL)
		}
		if _, dup := seenVersions[out.SiteLogoURL]; dup {
			t.Fatalf("expected version stamp to change across uploads, got duplicate %q", out.SiteLogoURL)
		}
		seenVersions[out.SiteLogoURL] = struct{}{}
		lastLogoURL = out.SiteLogoURL

		// Check disk cleanup: only current site-logo.<ext> should exist
		for _, candidate := range []string{"site-logo.png", "site-logo.ico", "site-logo.webp", "site-logo.jpg"} {
			_, statErr := os.Stat(filepath.Join(tmpDir, candidate))
			if candidate == f.diskName && statErr != nil {
				t.Fatalf("expected %s to exist on disk: %v", candidate, statErr)
			}
			if candidate != f.diskName && !os.IsNotExist(statErr) {
				t.Fatalf("expected old file %s to be cleaned up, statErr=%v", candidate, statErr)
			}
		}

		// Check GET /api/public/site-logo?v=...
		logoResp, err := anonCli.Get(portalTS.URL + out.SiteLogoURL)
		if err != nil {
			t.Fatalf("GET %s: %v", out.SiteLogoURL, err)
		}
		logoBody, _ := io.ReadAll(logoResp.Body)
		logoResp.Body.Close()
		if logoResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on %s, got %d", out.SiteLogoURL, logoResp.StatusCode)
		}
		if gotCT := logoResp.Header.Get("Content-Type"); gotCT != f.contentType {
			t.Fatalf("expected Content-Type %q, got %q", f.contentType, gotCT)
		}
		if gotNoSniff := logoResp.Header.Get("X-Content-Type-Options"); gotNoSniff != "nosniff" {
			t.Fatalf("expected nosniff header, got %q", gotNoSniff)
		}
		if gotCSP := logoResp.Header.Get("Content-Security-Policy"); gotCSP != "default-src 'none'; sandbox" {
			t.Fatalf("expected sandbox CSP header, got %q", gotCSP)
		}
		if gotCC := logoResp.Header.Get("Cache-Control"); gotCC != "public, max-age=31536000, immutable" {
			t.Fatalf("expected immutable Cache-Control with ?v=, got %q", gotCC)
		}
		if !bytes.Equal(logoBody, f.payload) {
			t.Fatalf("logo body mismatch for %s", f.filename)
		}

		// Check GET /api/public/site-logo without ?v=
		noVerResp, err := anonCli.Get(portalTS.URL + "/api/public/site-logo")
		if err != nil {
			t.Fatalf("GET /api/public/site-logo without v: %v", err)
		}
		noVerResp.Body.Close()
		if gotCC := noVerResp.Header.Get("Cache-Control"); gotCC != "public, max-age=300" {
			t.Fatalf("expected short Cache-Control without ?v=, got %q", gotCC)
		}

		// Check GET /favicon.ico
		favResp, err := anonCli.Get(portalTS.URL + "/favicon.ico")
		if err != nil {
			t.Fatalf("GET /favicon.ico: %v", err)
		}
		favBody, _ := io.ReadAll(favResp.Body)
		favResp.Body.Close()
		if favResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on /favicon.ico, got %d", favResp.StatusCode)
		}
		if gotCT := favResp.Header.Get("Content-Type"); gotCT != f.contentType {
			t.Fatalf("expected /favicon.ico Content-Type %q, got %q", f.contentType, gotCT)
		}
		if favResp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("expected /favicon.ico nosniff header")
		}
		if favResp.Header.Get("Cache-Control") != "public, max-age=300" {
			t.Fatalf("expected /favicon.ico Cache-Control public, max-age=300, got %q", favResp.Header.Get("Cache-Control"))
		}
		if !bytes.Equal(favBody, f.payload) {
			t.Fatalf("/favicon.ico body mismatch for %s", f.filename)
		}
	}

	// 5. Verify /api/public/site, GET /api/admin/settings, and PUT /api/admin/settings preserve & expose site_logo_url
	resp, raw = doJSONReq(t, anonCli, http.MethodGet, portalTS.URL+"/api/public/site", nil)
	_ = json.Unmarshal(raw, &pubSite)
	if pubSite.SiteLogoURL != lastLogoURL {
		t.Fatalf("expected /api/public/site site_logo_url=%q, got %q", lastLogoURL, pubSite.SiteLogoURL)
	}

	resp, raw = doJSONReq(t, adminCli, http.MethodGet, portalTS.URL+"/api/admin/settings", nil)
	var admSettingsResp struct {
		Settings model.SiteSettings `json:"settings"`
	}
	_ = json.Unmarshal(raw, &admSettingsResp)
	if admSettingsResp.Settings.SiteLogoURL != lastLogoURL {
		t.Fatalf("expected GET /api/admin/settings site_logo_url=%q, got %q", lastLogoURL, admSettingsResp.Settings.SiteLogoURL)
	}

	// PUT /api/admin/settings without site_logo_url (or with spoofed value) must NOT overwrite or lose the uploaded logo
	resp, raw = doJSONReq(t, adminCli, http.MethodPut, portalTS.URL+"/api/admin/settings", model.SiteSettings{
		SiteName:    "更新后的门户名称",
		SiteLogoURL: "/spoofed/evil",
		XUI:         admSettingsResp.Settings.XUI,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/admin/settings failed (%d): %s", resp.StatusCode, string(raw))
	}
	_ = json.Unmarshal(raw, &admSettingsResp)
	if admSettingsResp.Settings.SiteLogoURL != lastLogoURL {
		t.Fatalf("expected PUT /api/admin/settings to preserve site_logo_url=%q, got %q", lastLogoURL, admSettingsResp.Settings.SiteLogoURL)
	}

	// 6. Verify persistence across server restart (new Store + new Server using same DataDir & DBPath)
	portalTS.Close()
	_ = st.Close()

	st2, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()
	authMgr2 := auth.NewManagerWithTTL("site-logo-test-jwt-secret", false, cfg.SessionTTL)
	sy2 := syncer.New(st2, cfg.SyncInterval, nil)
	srv2 := server.New(cfg, st2, authMgr2, sy2, nil, nil)
	portalTS2 := httptest.NewServer(srv2)
	defer portalTS2.Close()

	resp, raw = doJSONReq(t, anonCli, http.MethodGet, portalTS2.URL+"/api/public/site", nil)
	_ = json.Unmarshal(raw, &pubSite)
	if pubSite.SiteLogoURL != lastLogoURL {
		t.Fatalf("expected site_logo_url=%q after restart, got %q", lastLogoURL, pubSite.SiteLogoURL)
	}

	// 7. Delete logo -> /favicon.ico returns 204, /api/public/site-logo returns 404, /api/public/site clears site_logo_url
	resp, raw = doJSONReq(t, adminCli, http.MethodDelete, portalTS2.URL+"/api/admin/site-logo", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE /api/admin/site-logo failed (%d): %s", resp.StatusCode, string(raw))
	}
	var delOut struct {
		SiteLogoURL string `json:"site_logo_url"`
	}
	_ = json.Unmarshal(raw, &delOut)
	if delOut.SiteLogoURL != "" {
		t.Fatalf("expected empty site_logo_url on delete, got %q", delOut.SiteLogoURL)
	}

	rFavAfterDel, err := anonCli.Get(portalTS2.URL + "/favicon.ico")
	if err != nil {
		t.Fatalf("GET /favicon.ico after delete: %v", err)
	}
	rFavAfterDel.Body.Close()
	if rFavAfterDel.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on /favicon.ico after delete, got %d", rFavAfterDel.StatusCode)
	}

	rLogoAfterDel, err := anonCli.Get(portalTS2.URL + "/api/public/site-logo")
	if err != nil {
		t.Fatalf("GET /api/public/site-logo after delete: %v", err)
	}
	rLogoAfterDel.Body.Close()
	if rLogoAfterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on /api/public/site-logo after delete, got %d", rLogoAfterDel.StatusCode)
	}

	resp, raw = doJSONReq(t, anonCli, http.MethodGet, portalTS2.URL+"/api/public/site", nil)
	_ = json.Unmarshal(raw, &pubSite)
	if pubSite.SiteLogoURL != "" {
		t.Fatalf("expected empty site_logo_url in /api/public/site after delete, got %q", pubSite.SiteLogoURL)
	}
}
