package server_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/server"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
	"github.com/SCIYYDy/3x-ui-portal/internal/syncer"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

type stubRoundTripper func(*http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestRulesetsHostingETag304GzipAndClashManagedSubscription(t *testing.T) {
	mockXUI := newE2EMockXUI()
	// Add a gRPC inbound for multi-CF testing
	mockXUI.inbounds = append(mockXUI.inbounds, xui.Inbound{
		ID:             3,
		Remark:         "US-gRPC-Origin",
		Enable:         true,
		Listen:         "127.0.0.1",
		Port:           20443,
		Protocol:       "vless",
		StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-main"}}`,
	})
	xuiSrv := httptest.NewServer(mockXUI)
	defer xuiSrv.Close()

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "portal.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		DataDir:      tmp,
		DBPath:       dbPath,
		DownloadsDir: filepath.Join(tmp, "downloads"),
		RulesetsDir:  filepath.Join(tmp, "rulesets"),
		TrustProxy:   true,
	}
	authMgr := auth.NewManager("rulesets-test-secret", false)
	sy := syncer.New(st, time.Minute, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)

	// Stub upstream ruleset downloads via RFC example.com URLs
	srv.Rulesets().SetHTTPClient(&http.Client{
		Transport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
			var body string
			switch {
			case strings.HasSuffix(r.URL.Path, "private.txt"):
				body = "payload:\n  - '+.lan'\n  - '+.local'\n"
			case strings.HasSuffix(r.URL.Path, "direct.txt"):
				body = "payload:\n  - '+.cn'\n  - '+.baidu.com'\n" + strings.Repeat("  - '+.example.cn'\n", 40)
			case strings.HasSuffix(r.URL.Path, "proxy.txt"):
				body = "payload:\n  - '+.example.org'\n  - '+.example.net'\n"
			case strings.HasSuffix(r.URL.Path, "cncidr.txt"):
				body = "payload:\n  - '198.51.100.0/24'\n"
			case strings.HasSuffix(r.URL.Path, "lancidr.txt"):
				body = "payload:\n  - '192.168.0.0/16'\n"
			default:
				return &http.Response{StatusCode: 404, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("not found"))}, nil
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
		}),
	})

	ts := httptest.NewServer(srv)
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	adminCli := &http.Client{Jar: jar}

	// 1. Setup admin
	doReq := func(cli *http.Client, method, path string, body any) *http.Response {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	resp := doReq(adminCli, "POST", "/api/setup", map[string]string{"username": "admin", "password": "Password123!"})
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("setup admin status=%d", resp.StatusCode)
	}

	// 2. Reject SSRF upstream URL when updating settings
	badSettings := store.DefaultSiteSettings()
	badSettings.ClashRulesets[0].UpstreamURL = "http://127.0.0.1:8080/evil.txt"
	resp = doReq(adminCli, "PUT", "/api/admin/settings", badSettings)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on SSRF upstream_url in settings, got %d", resp.StatusCode)
	}

	// 3. Configure valid settings + XUI + custom Clash auto params & profile filename
	goodSettings := store.DefaultSiteSettings()
	goodSettings.PublicBaseURL = "https://portal.example.com"
	goodSettings.ClashProfileName = "team-cf"
	goodSettings.ClashAutoGroupName = "auto"
	goodSettings.ClashAutoInterval = 240
	goodSettings.ClashAutoTolerance = 60
	goodSettings.ClashAutoTimeout = 1800
	goodSettings.ClashAutoLazy = true
	goodSettings.ClashWSEarlyData = true
	goodSettings.ClashRulesetMode = model.ClashRulesetModeManaged
	goodSettings.ClashRulesetSyncHours = 12
	goodSettings.ClashRulesTemplate = "DOMAIN-SUFFIX,corp.example.com,DIRECT"
	for i := range goodSettings.ClashRulesets {
		goodSettings.ClashRulesets[i].UpstreamURL = "https://rules.example.com/" + goodSettings.ClashRulesets[i].Name + ".txt"
	}
	goodSettings.XUI = model.XUIConfig{
		BaseURL:    xuiSrv.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   mockXUI.token,
		APIVersion: model.XUIAPIVersionV3,
	}
	resp = doReq(adminCli, "PUT", "/api/admin/settings", goodSettings)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings status=%d", resp.StatusCode)
	}

	// 4. Create plan with multi-CF bindings on inbound 3 + WS on inbound 1
	planResp := doReq(adminCli, "POST", "/api/admin/plans", map[string]any{
		"name":             "CF-Multi-Plan",
		"traffic_limit_gb": 100,
		"device_limit":     3,
		"reset_cycle":      "monthly",
		"inbound_bindings": []model.PlanInboundBinding{
			{InboundID: 3, Remark: "US-gRPC-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 3, Remark: "US-gRPC-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"},
			{InboundID: 1, Remark: "HK-WS-01", PublicHost: "203.0.113.10", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", TLSOverride: "tls"},
		},
	})
	var planOut struct {
		Plan model.Plan `json:"plan"`
	}
	_ = json.NewDecoder(planResp.Body).Decode(&planOut)
	planResp.Body.Close()
	if planResp.StatusCode != 201 {
		t.Fatalf("create plan status=%d", planResp.StatusCode)
	}

	// Invite + Register member
	invResp := doReq(adminCli, "POST", "/api/admin/invites", map[string]any{"plan_id": planOut.Plan.ID, "max_uses": 5})
	var invOut struct {
		Invites []model.InviteCode `json:"invites"`
	}
	_ = json.NewDecoder(invResp.Body).Decode(&invOut)
	invResp.Body.Close()

	memberJar, _ := cookiejar.New(nil)
	memberCli := &http.Client{Jar: memberJar}
	regResp := doReq(memberCli, "POST", "/api/auth/register", map[string]string{
		"invite_code": invOut.Invites[0].Code,
		"username":    "alice",
		"password":    "AlicePass123!",
	})
	var regOut struct {
		User model.User `json:"user"`
	}
	_ = json.NewDecoder(regResp.Body).Decode(&regOut)
	regResp.Body.Close()
	if regResp.StatusCode != 201 {
		t.Fatalf("register member status=%d", regResp.StatusCode)
	}

	// Verify ProvisionUser deduplicated inbound 3: only 2 clients created (inbound 3 + inbound 1), NOT 3!
	mockXUI.mu.Lock()
	provisionAdds := len(mockXUI.addCalls)
	mockXUI.mu.Unlock()
	if provisionAdds != 2 {
		t.Fatalf("expected 2 AddClient calls on register with multi-CF plan, got %d", provisionAdds)
	}

	// 5. Before syncing rulesets:
	//    - GET /clash-rules/direct.txt returns 404
	//    - GET /sub/{token}?format=clash succeeds gracefully with fallback built-in rules (no rule-providers)
	r404, _ := http.Get(ts.URL + "/clash-rules/direct.txt")
	r404.Body.Close()
	if r404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 before rulesets synced, got %d", r404.StatusCode)
	}

	// Member cannot access admin rulesets API (403)
	rForbid := doReq(memberCli, "GET", "/api/admin/rulesets", nil)
	rForbid.Body.Close()
	if rForbid.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member accessing /api/admin/rulesets, got %d", rForbid.StatusCode)
	}

	subBefore, err := http.Get(ts.URL + "/sub/" + regOut.User.SubToken + "?format=clash")
	if err != nil {
		t.Fatalf("get clash sub before sync: %v", err)
	}
	subBeforeBytes, _ := io.ReadAll(subBefore.Body)
	subBefore.Body.Close()
	if subBefore.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 fallback clash sub, got %d", subBefore.StatusCode)
	}
	if subBefore.Header.Get("Content-Disposition") != "attachment; filename=team-cf.yaml" {
		t.Fatalf("unexpected Content-Disposition: %q", subBefore.Header.Get("Content-Disposition"))
	}
	if strings.Contains(string(subBeforeBytes), "rule-providers:") {
		t.Fatalf("expected no rule-providers before initial sync")
	}

	// 6. Trigger full rulesets sync via admin API
	syncResp := doReq(adminCli, "POST", "/api/admin/rulesets/sync", map[string]string{})
	var syncOut struct {
		Ready   bool `json:"ready"`
		Summary struct {
			Synced []string `json:"synced"`
		} `json:"summary"`
	}
	_ = json.NewDecoder(syncResp.Body).Decode(&syncOut)
	syncResp.Body.Close()
	if syncResp.StatusCode != http.StatusOK || !syncOut.Ready || len(syncOut.Summary.Synced) != 5 {
		t.Fatalf("unexpected sync response status=%d out=%+v", syncResp.StatusCode, syncOut)
	}

	// 7. Public /clash-rules/direct.txt: 200 + headers + ETag + 304 + Gzip + invalid path 404
	rDirect, err := http.Get(ts.URL + "/clash-rules/direct.txt")
	if err != nil {
		t.Fatalf("GET /clash-rules/direct.txt: %v", err)
	}
	directBody, _ := io.ReadAll(rDirect.Body)
	rDirect.Body.Close()
	if rDirect.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /clash-rules/direct.txt, got %d", rDirect.StatusCode)
	}
	if !strings.HasPrefix(rDirect.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("unexpected Content-Type: %q", rDirect.Header.Get("Content-Type"))
	}
	if rDirect.Header.Get("Cache-Control") != "public, max-age=3600" {
		t.Fatalf("unexpected Cache-Control: %q", rDirect.Header.Get("Cache-Control"))
	}
	etag := rDirect.Header.Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag")
	}

	// Conditional GET -> 304 Not Modified
	req304, _ := http.NewRequest(http.MethodGet, ts.URL+"/clash-rules/direct.txt", nil)
	req304.Header.Set("If-None-Match", etag)
	r304, err := http.DefaultClient.Do(req304)
	if err != nil {
		t.Fatalf("conditional GET: %v", err)
	}
	r304Body, _ := io.ReadAll(r304.Body)
	r304.Body.Close()
	if r304.StatusCode != http.StatusNotModified || len(r304Body) != 0 {
		t.Fatalf("expected 304 with empty body, got status=%d bodyLen=%d", r304.StatusCode, len(r304Body))
	}

	// Gzip compression check (disable auto-decompression on transport)
	rawCli := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	reqGzip, _ := http.NewRequest(http.MethodGet, ts.URL+"/clash-rules/direct.txt", nil)
	reqGzip.Header.Set("Accept-Encoding", "gzip")
	rGzip, err := rawCli.Do(reqGzip)
	if err != nil {
		t.Fatalf("gzip GET: %v", err)
	}
	defer rGzip.Body.Close()
	if rGzip.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip, got %q", rGzip.Header.Get("Content-Encoding"))
	}
	gzReader, err := gzip.NewReader(rGzip.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	unzipped, _ := io.ReadAll(gzReader)
	_ = gzReader.Close()
	if !bytes.Equal(unzipped, directBody) {
		t.Fatalf("gzipped response body mismatch")
	}

	// Unknown / traversal path under /clash-rules/ must return 404 (not SPA HTML)
	rBad, _ := http.Get(ts.URL + "/clash-rules/unknown.txt")
	rBad.Body.Close()
	if rBad.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown ruleset, got %d", rBad.StatusCode)
	}

	// 8. Upload override + Restore via admin API
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	part, _ := mw.CreateFormFile("file", "proxy.txt")
	_, _ = part.Write([]byte("+.uploaded.example.com\n"))
	_ = mw.Close()
	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/admin/rulesets/proxy/upload", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := adminCli.Do(upReq)
	if err != nil {
		t.Fatalf("upload ruleset: %v", err)
	}
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on upload, got %d", upResp.StatusCode)
	}
	rProxy, _ := http.Get(ts.URL + "/clash-rules/proxy.txt")
	proxyBody, _ := io.ReadAll(rProxy.Body)
	rProxy.Body.Close()
	if !strings.Contains(string(proxyBody), "+.uploaded.example.com") {
		t.Fatalf("expected uploaded proxy content, got: %q", string(proxyBody))
	}

	resResp := doReq(adminCli, "POST", "/api/admin/rulesets/proxy/restore", map[string]bool{"sync": true})
	resResp.Body.Close()
	if resResp.StatusCode != http.StatusOK {
		t.Fatalf("restore ruleset status=%d", resResp.StatusCode)
	}

	// 9. Now GET /sub/{token}?format=clash MUST render full managed rule-providers + 3 proxies (2 CF gRPC + 1 WS)
	subAfter, err := http.Get(ts.URL + "/sub/" + regOut.User.SubToken + "?format=clash")
	if err != nil {
		t.Fatalf("get clash sub after sync: %v", err)
	}
	subAfterBytes, _ := io.ReadAll(subAfter.Body)
	subAfter.Body.Close()
	if subAfter.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 clash sub, got %d", subAfter.StatusCode)
	}

	var parsed struct {
		DNS           map[string]any            `yaml:"dns"`
		Proxies       []map[string]any          `yaml:"proxies"`
		ProxyGroups   []map[string]any          `yaml:"proxy-groups"`
		RuleProviders map[string]map[string]any `yaml:"rule-providers"`
		Rules         []string                  `yaml:"rules"`
	}
	if err := yaml.Unmarshal(subAfterBytes, &parsed); err != nil {
		t.Fatalf("unmarshal clash yaml: %v\n%s", err, string(subAfterBytes))
	}
	if len(parsed.Proxies) != 3 {
		t.Fatalf("expected 3 proxies (2 CF gRPC + 1 WS), got %d", len(parsed.Proxies))
	}
	if len(parsed.RuleProviders) != 5 {
		t.Fatalf("expected 5 rule-providers, got %d", len(parsed.RuleProviders))
	}
	if parsed.RuleProviders["direct"]["url"] != "https://portal.example.com/clash-rules/direct.txt" {
		t.Fatalf("unexpected direct rule-provider url: %+v", parsed.RuleProviders["direct"])
	}
	if parsed.RuleProviders["direct"]["interval"] != 12*3600 {
		t.Fatalf("expected provider interval 43200s, got %+v", parsed.RuleProviders["direct"]["interval"])
	}
	if len(parsed.Rules) != 9 || parsed.Rules[0] != "DOMAIN-SUFFIX,corp.example.com,DIRECT" ||
		parsed.Rules[1] != "RULE-SET,private,DIRECT" ||
		parsed.Rules[3] != "RULE-SET,proxy,"+sub.ClashSelectGroupName ||
		parsed.Rules[8] != "MATCH,"+sub.ClashFallbackGroupName {
		t.Fatalf("unexpected managed rules: %v", parsed.Rules)
	}
}

func TestAdminSettingsDynamicTargetsValidationDedupAndCustomRulesetFlow(t *testing.T) {
	mockXUI := newE2EMockXUI()
	xuiSrv := httptest.NewServer(mockXUI)
	defer xuiSrv.Close()

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "portal.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := config.Config{
		DataDir:      tmp,
		DBPath:       dbPath,
		DownloadsDir: filepath.Join(tmp, "downloads"),
		RulesetsDir:  filepath.Join(tmp, "rulesets"),
		TrustProxy:   true,
	}
	authMgr := auth.NewManager("rules-val-secret", false)
	sy := syncer.New(st, time.Minute, nil)
	srv := server.New(cfg, st, authMgr, sy, nil, nil)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	jar, _ := cookiejar.New(nil)
	adminCli := &http.Client{Jar: jar}

	doReq := func(method, path string, body any) *http.Response {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, r)
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := adminCli.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	resp := doReq("POST", "/api/setup", map[string]string{"username": "admin", "password": "Password123!"})
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("setup status=%d", resp.StatusCode)
	}

	// 1. GET /api/admin/settings returns valid_rule_targets dynamically
	getResp := doReq("GET", "/api/admin/settings", nil)
	var getOut struct {
		Settings         model.SiteSettings    `json:"settings"`
		ValidRuleTargets []sub.ClashRuleTarget `json:"valid_rule_targets"`
	}
	_ = json.NewDecoder(getResp.Body).Decode(&getOut)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || len(getOut.ValidRuleTargets) < 6 {
		t.Fatalf("unexpected GET settings: status=%d targets=%+v", getResp.StatusCode, getOut.ValidRuleTargets)
	}

	// 2. Reject invalid Mihomo rules (PROXY typo + conflict) with 400 and structured rule_errors
	badCfg := getOut.Settings
	badCfg.ClashRulesTemplate = "DOMAIN-SUFFIX,a.example.com,PROXY\nDOMAIN-SUFFIX,b.example.com,DIRECT\nDOMAIN-SUFFIX,b.example.com," + sub.ClashSelectGroupName
	badResp := doReq("PUT", "/api/admin/settings", badCfg)
	var badOut struct {
		Error      string                    `json:"error"`
		RuleErrors []sub.RuleValidationError `json:"rule_errors"`
	}
	_ = json.NewDecoder(badResp.Body).Decode(&badOut)
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest || len(badOut.RuleErrors) != 2 {
		t.Fatalf("expected 400 with 2 rule_errors, got status=%d out=%+v", badResp.StatusCode, badOut)
	}
	if !strings.Contains(badOut.RuleErrors[0].Message, sub.ClashSelectGroupName) {
		t.Fatalf("expected PROXY error to hint select group, got %q", badOut.RuleErrors[0].Message)
	}

	// 3. Same save changes clash_auto_group_name to "⚡ 极速自动", uses it in custom rule + custom ruleset,
	//    and includes an exact duplicate rule -> 200, dedup_removed=1, updated valid_rule_targets!
	goodCfg := getOut.Settings
	goodCfg.PublicBaseURL = "https://portal.example.com"
	goodCfg.ClashAutoGroupName = "⚡ 极速自动"
	goodCfg.ClashRulesetMode = model.ClashRulesetModeManaged
	goodCfg.ClashRulesets = append([]model.ClashRulesetConfig{
		{
			Name:     "custom_ai",
			Behavior: "domain",
			Target:   "⚡ 极速自动",
			Source:   model.ClashRulesetSourceUploaded,
			Enabled:  true,
		},
	}, goodCfg.ClashRulesets...)
	goodCfg.ClashRulesTemplate = strings.Join([]string{
		"DOMAIN-SUFFIX,api.example.org,⚡ 极速自动",
		"- 'domain-suffix,API.EXAMPLE.ORG,⚡ 极速自动'",
		"RULE-SET,custom_ai,⚡ 极速自动",
	}, "\n")
	goodCfg.XUI = model.XUIConfig{
		BaseURL:    xuiSrv.URL,
		AuthMode:   model.XUIAuthBearer,
		APIToken:   mockXUI.token,
		APIVersion: model.XUIAPIVersionV3,
	}

	putResp := doReq("PUT", "/api/admin/settings", goodCfg)
	var putOut struct {
		Settings          model.SiteSettings    `json:"settings"`
		ValidRuleTargets  []sub.ClashRuleTarget `json:"valid_rule_targets"`
		RulesDedupRemoved int                   `json:"rules_dedup_removed"`
	}
	_ = json.NewDecoder(putResp.Body).Decode(&putOut)
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid candidate save, got %d", putResp.StatusCode)
	}
	if putOut.RulesDedupRemoved != 1 {
		t.Fatalf("expected rules_dedup_removed=1, got %d", putOut.RulesDedupRemoved)
	}
	hasNewAuto := false
	for _, tgt := range putOut.ValidRuleTargets {
		if tgt.Value == "⚡ 极速自动" {
			hasNewAuto = true
			break
		}
	}
	if !hasNewAuto {
		t.Fatalf("expected updated valid_rule_targets to contain ⚡ 极速自动: %+v", putOut.ValidRuleTargets)
	}

	// 4. Upload custom_ai ruleset -> verify public /clash-rules/custom_ai.txt returns 200
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	part, _ := mw.CreateFormFile("file", "custom_ai.txt")
	_, _ = part.Write([]byte("+.ai.example.org\n+.llm.example.net\n"))
	_ = mw.Close()
	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/admin/rulesets/custom_ai/upload", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := adminCli.Do(upReq)
	if err != nil {
		t.Fatalf("upload custom_ai: %v", err)
	}
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("upload custom_ai status=%d", upResp.StatusCode)
	}

	pubResp, err := http.Get(ts.URL + "/clash-rules/custom_ai.txt")
	if err != nil {
		t.Fatalf("GET /clash-rules/custom_ai.txt: %v", err)
	}
	pubBody, _ := io.ReadAll(pubResp.Body)
	pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusOK || !strings.Contains(string(pubBody), "+.ai.example.org") {
		t.Fatalf("unexpected public custom_ai response: status=%d body=%q", pubResp.StatusCode, string(pubBody))
	}

	// 5. Deleting custom_ai while still referenced by RULE-SET in custom rules MUST be blocked (400)
	delBlocked := doReq("DELETE", "/api/admin/rulesets/custom_ai", nil)
	delBlocked.Body.Close()
	if delBlocked.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when deleting ruleset referenced by custom rules, got %d", delBlocked.StatusCode)
	}

	// Remove RULE-SET reference, then DELETE custom_ai succeeds and removes disk cache -> 404 on public endpoint
	cleanCfg := putOut.Settings
	cleanCfg.ClashRulesTemplate = "DOMAIN-SUFFIX,api.example.org,⚡ 极速自动"
	cleanResp := doReq("PUT", "/api/admin/settings", cleanCfg)
	cleanResp.Body.Close()
	if cleanResp.StatusCode != http.StatusOK {
		t.Fatalf("update settings removing reference status=%d", cleanResp.StatusCode)
	}

	delOK := doReq("DELETE", "/api/admin/rulesets/custom_ai", nil)
	delOK.Body.Close()
	if delOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on DELETE custom_ai, got %d", delOK.StatusCode)
	}

	pubAfterDel, _ := http.Get(ts.URL + "/clash-rules/custom_ai.txt")
	pubAfterDel.Body.Close()
	if pubAfterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for deleted custom_ai ruleset, got %d", pubAfterDel.StatusCode)
	}
}
