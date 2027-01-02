package sub_test

import (
	"encoding/base64"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestGenerateV2RayAndClashWithProtocolsAndOverrides(t *testing.T) {
	inWS := xui.Inbound{
		ID:             1,
		Remark:         "Local-WS",
		Enable:         true,
		Listen:         "127.0.0.1",
		Port:           18443,
		Protocol:       "vless",
		StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ray-ws","host":"origin.example.com"}}`,
	}
	inGRPC := xui.Inbound{
		ID:             2,
		Remark:         "JP-gRPC",
		Enable:         true,
		Listen:         "0.0.0.0",
		Port:           443,
		Protocol:       "vless",
		StreamSettings: `{"network":"grpc","security":"tls","tlsSettings":{"serverName":"grpc.example.com","settings":{"fingerprint":"chrome"}},"grpcSettings":{"serviceName":"grpc-svc"}}`,
	}
	inXHTTP := xui.Inbound{
		ID:             3,
		Remark:         "SG-XHTTP",
		Enable:         true,
		Listen:         "0.0.0.0",
		Port:           443,
		Protocol:       "vless",
		StreamSettings: `{"network":"xhttp","security":"tls","tlsSettings":{"serverName":"xhttp.example.com"},"xhttpSettings":{"path":"/xhttp-path","host":"xhttp.example.com","mode":"auto"}}`,
	}
	inReality := xui.Inbound{
		ID:             4,
		Remark:         "US-REALITY",
		Enable:         true,
		Listen:         "0.0.0.0",
		Port:           443,
		Protocol:       "vless",
		StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.example.com"],"shortIds":["1a2b3c"],"settings":{"publicKey":"PUBKEY_PLACEHOLDER_123","fingerprint":"chrome","spiderX":"/"}}}`,
	}
	inVMess := xui.Inbound{
		ID:             5,
		Remark:         "TW-VMess",
		Enable:         true,
		Listen:         "0.0.0.0",
		Port:           8443,
		Protocol:       "vmess",
		StreamSettings: `{"network":"ws","security":"tls","tlsSettings":{"serverName":"vmess.example.com"},"wsSettings":{"path":"/vm"}}`,
	}
	inTrojan := xui.Inbound{
		ID:             6,
		Remark:         "KR-Trojan",
		Enable:         true,
		Listen:         "0.0.0.0",
		Port:           443,
		Protocol:       "trojan",
		StreamSettings: `{"network":"tcp","security":"tls","tlsSettings":{"serverName":"trojan.example.com"}}`,
	}
	inSS := xui.Inbound{
		ID:             7,
		Remark:         "EU-SS",
		Enable:         true,
		Listen:         "0.0.0.0",
		Port:           9443,
		Protocol:       "shadowsocks",
		Settings:       `{"method":"aes-256-gcm","password":""}`,
		StreamSettings: `{"network":"tcp","security":"none"}`,
	}

	userUUID := "11111111-2222-3333-4444-555555555555"
	// Override Local-WS (127.0.0.1:18443, security=none) -> Cloudflare edge.example.com:443 with TLS
	wsBinding := &model.PlanInboundBinding{
		InboundID:   1,
		Remark:      "香港 CF 优选",
		PublicHost:  "cf.example.com",
		PublicPort:  443,
		SNI:         "edge.example.com",
		WSHost:      "edge.example.com",
		TLSOverride: "tls",
	}
	realityBinding := &model.PlanInboundBinding{
		InboundID:  4,
		Remark:     "美国 REALITY",
		PublicHost: "us.example.com",
		PublicPort: 443,
		Flow:       "xtls-rprx-vision",
	}

	nodes := []xui.ParsedNode{
		xui.ParseInboundNode(inWS, wsBinding, "default.example.com", "http://127.0.0.1:2053", userUUID, "alice"),
		xui.ParseInboundNode(inGRPC, nil, "jp.example.com", "http://127.0.0.1:2053", userUUID, "alice"),
		xui.ParseInboundNode(inXHTTP, nil, "sg.example.com", "http://127.0.0.1:2053", userUUID, "alice"),
		xui.ParseInboundNode(inReality, realityBinding, "default.example.com", "http://127.0.0.1:2053", userUUID, "alice"),
		xui.ParseInboundNode(inVMess, nil, "tw.example.com", "http://127.0.0.1:2053", userUUID, "alice"),
		xui.ParseInboundNode(inTrojan, nil, "kr.example.com", "http://127.0.0.1:2053", userUUID, "alice"),
		xui.ParseInboundNode(inSS, nil, "eu.example.com", "http://127.0.0.1:2053", userUUID, "alice"),
	}

	// 1. Validate V2Ray Base64 output
	b64, err := sub.GenerateV2RayBase64(nodes)
	if err != nil {
		t.Fatalf("GenerateV2RayBase64: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 URIs, got %d:\n%s", len(lines), string(decoded))
	}

	// Verify CF-overridden VLESS-WS URI never leaks 127.0.0.1:18443
	if strings.Contains(lines[0], "127.0.0.1") || strings.Contains(lines[0], "18443") {
		t.Fatalf("override failed, raw local listen leaked: %s", lines[0])
	}
	uWS, err := url.Parse(lines[0])
	if err != nil {
		t.Fatalf("parse vless-ws uri: %v", err)
	}
	if uWS.Hostname() != "cf.example.com" || uWS.Port() != "443" {
		t.Fatalf("expected cf.example.com:443, got %s", uWS.Host)
	}
	if uWS.Query().Get("security") != "tls" || uWS.Query().Get("sni") != "edge.example.com" || uWS.Query().Get("host") != "edge.example.com" || uWS.Query().Get("path") != "/ray-ws" {
		t.Fatalf("unexpected vless-ws query params: %s", uWS.RawQuery)
	}

	// Verify gRPC, XHTTP, REALITY
	uGRPC, _ := url.Parse(lines[1])
	if uGRPC.Query().Get("type") != "grpc" || uGRPC.Query().Get("serviceName") != "grpc-svc" {
		t.Fatalf("unexpected grpc uri: %s", lines[1])
	}
	uXHTTP, _ := url.Parse(lines[2])
	if uXHTTP.Query().Get("type") != "xhttp" || uXHTTP.Query().Get("path") != "/xhttp-path" {
		t.Fatalf("unexpected xhttp uri: %s", lines[2])
	}
	uReality, _ := url.Parse(lines[3])
	if uReality.Query().Get("security") != "reality" || uReality.Query().Get("pbk") != "PUBKEY_PLACEHOLDER_123" || uReality.Query().Get("flow") != "xtls-rprx-vision" {
		t.Fatalf("unexpected reality uri: %s", lines[3])
	}
	if strings.Contains(lines[3], "mlkem") || strings.Contains(lines[3], "support-x25519mlkem768") {
		t.Fatalf("v2ray reality uri must not contain clash mlkem parameter: %s", lines[3])
	}
	if !strings.HasPrefix(lines[4], "vmess://") || !strings.HasPrefix(lines[5], "trojan://") || !strings.HasPrefix(lines[6], "ss://") {
		t.Fatalf("expected vmess, trojan, ss URIs in lines 4..6: %v", lines[4:])
	}

	// 2. Validate Clash YAML output
	ymlStr, err := sub.GenerateClashYAML(nodes, "")
	if err != nil {
		t.Fatalf("GenerateClashYAML: %v", err)
	}
	var parsed struct {
		Mode        string           `yaml:"mode"`
		Proxies     []map[string]any `yaml:"proxies"`
		ProxyGroups []map[string]any `yaml:"proxy-groups"`
		Rules       []string         `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(ymlStr), &parsed); err != nil {
		t.Fatalf("yaml.Unmarshal failed: %v\n%s", err, ymlStr)
	}
	if len(parsed.Proxies) != 7 {
		t.Fatalf("expected 7 clash proxies, got %d", len(parsed.Proxies))
	}
	if parsed.Proxies[0]["server"] != "cf.example.com" || parsed.Proxies[0]["port"] != 443 || parsed.Proxies[0]["tls"] != true {
		t.Fatalf("unexpected clash proxy[0]: %+v", parsed.Proxies[0])
	}
	if parsed.Proxies[3]["flow"] != "xtls-rprx-vision" {
		t.Fatalf("expected reality flow in clash proxy[3]: %+v", parsed.Proxies[3])
	}
	realityOpts, _ := parsed.Proxies[3]["reality-opts"].(map[string]any)
	if realityOpts["public-key"] != "PUBKEY_PLACEHOLDER_123" || realityOpts["short-id"] != "1a2b3c" || realityOpts["support-x25519mlkem768"] != true {
		t.Fatalf("unexpected reality-opts in clash proxy[3]: %+v", realityOpts)
	}
	for i, px := range parsed.Proxies {
		if i == 3 {
			continue
		}
		if _, hasRO := px["reality-opts"]; hasRO {
			t.Fatalf("non-reality proxy[%d] must not include reality-opts: %+v", i, px)
		}
	}
	if len(parsed.ProxyGroups) < 2 {
		t.Fatalf("expected proxy-groups with select and url-test")
	}
	hasAuto := false
	for _, g := range parsed.ProxyGroups {
		if g["type"] == "url-test" {
			hasAuto = true
		}
	}
	if !hasAuto {
		t.Fatalf("expected url-test group in clash yaml")
	}
	if len(parsed.Rules) < 5 {
		t.Fatalf("expected default split rules in clash yaml")
	}
}

func TestDetectFormatAndSubscriptionHeaders(t *testing.T) {
	cases := []struct {
		q, ua, want string
	}{
		{"", "clash-verge/v2.0.0", sub.FormatClash},
		{"", "Mihomo/1.18", sub.FormatClash},
		{"", "FlClash/0.8", sub.FormatClash},
		{"", "Stash/2.5", sub.FormatClash},
		{"", "Shadowrocket/2000", sub.FormatV2Ray},
		{"", "v2rayN/6.40", sub.FormatV2Ray},
		{"clash", "curl/8.0", sub.FormatClash},
		{"v2ray", "clash-verge/v2.0.0", sub.FormatV2Ray},
	}
	for _, tc := range cases {
		if got := sub.DetectFormat(tc.q, tc.ua); got != tc.want {
			t.Errorf("DetectFormat(%q, %q) = %q, want %q", tc.q, tc.ua, got, tc.want)
		}
	}

	exp := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	resetAt := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	u := model.User{
		TrafficUpBytes:      100,
		TrafficDownBytes:    200,
		TrafficUsedBytes:    300,
		RawTrafficUpBytes:   50,
		RawTrafficDownBytes: 100,
		TrafficLimitBytes:   1000,
		ExpiresAt:           &exp,
		NextResetAt:         &resetAt,
	}
	rec := httptest.NewRecorder()
	sub.WriteSubscriptionHeaders(rec, u, model.SiteSettings{
		SiteName:          "团队门户",
		SubTitle:          "团队订阅",
		SubUpdateInterval: 12,
	}, sub.FormatClash)

	ui := rec.Header().Get("Subscription-Userinfo")
	wantUI := "upload=100; download=200; total=1000; expire=" + "1798761600"
	if ui != wantUI {
		t.Fatalf("unexpected Subscription-Userinfo: got %q, want %q", ui, wantUI)
	}
	if rec.Header().Get("X-Traffic-Used") != "300" {
		t.Fatalf("expected X-Traffic-Used=300, got %q", rec.Header().Get("X-Traffic-Used"))
	}
	if rec.Header().Get("X-Traffic-Total") != "1000" {
		t.Fatalf("expected X-Traffic-Total=1000, got %q", rec.Header().Get("X-Traffic-Total"))
	}
	if rec.Header().Get("X-Traffic-Reset-Date") != "2026-07-01" {
		t.Fatalf("expected X-Traffic-Reset-Date=2026-07-01, got %q", rec.Header().Get("X-Traffic-Reset-Date"))
	}
	if rec.Header().Get("X-Expire-Date") != "2027-01-01" {
		t.Fatalf("expected X-Expire-Date=2027-01-01, got %q", rec.Header().Get("X-Expire-Date"))
	}
	if !strings.HasPrefix(rec.Header().Get("Profile-Title"), "base64:") {
		t.Fatalf("expected base64 Profile-Title, got %q", rec.Header().Get("Profile-Title"))
	}
	if rec.Header().Get("Profile-Update-Interval") != "12" {
		t.Fatalf("expected Profile-Update-Interval=12, got %q", rec.Header().Get("Profile-Update-Interval"))
	}
	// Ensure no header leaks rate or raw traffic
	for k, vals := range rec.Header() {
		lk := strings.ToLower(k)
		lv := strings.ToLower(strings.Join(vals, ","))
		if strings.Contains(lk, "rate") || strings.Contains(lk, "raw") || strings.Contains(lv, "rate") || strings.Contains(lv, "raw") {
			t.Fatalf("subscription header leaked rate/raw info: %s: %v", k, vals)
		}
	}

	// Unlimited / no-reset / never-expire fallback headers
	recNever := httptest.NewRecorder()
	sub.WriteSubscriptionHeaders(recNever, model.User{
		TrafficUpBytes:    0,
		TrafficDownBytes:  0,
		TrafficUsedBytes:  0,
		TrafficLimitBytes: 0,
	}, model.SiteSettings{}, sub.FormatV2Ray)
	if recNever.Header().Get("X-Traffic-Total") != "0" {
		t.Fatalf("expected X-Traffic-Total=0, got %q", recNever.Header().Get("X-Traffic-Total"))
	}
	if recNever.Header().Get("X-Traffic-Reset-Date") != "none" {
		t.Fatalf("expected X-Traffic-Reset-Date=none, got %q", recNever.Header().Get("X-Traffic-Reset-Date"))
	}
	if recNever.Header().Get("X-Expire-Date") != "never" {
		t.Fatalf("expected X-Expire-Date=never, got %q", recNever.Header().Get("X-Expire-Date"))
	}
}

func TestClashCoreFixesAutoGroupAndManagedRulesets(t *testing.T) {
	inGRPC := xui.Inbound{
		ID:             1,
		Remark:         "US-gRPC",
		Enable:         true,
		Listen:         "127.0.0.1",
		Port:           20443,
		Protocol:       "vless",
		StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"origin-svc"}}`,
	}
	inWS := xui.Inbound{
		ID:             2,
		Remark:         "HK-WS",
		Enable:         true,
		Listen:         "127.0.0.1",
		Port:           20444,
		Protocol:       "vless",
		StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws-path","host":"ws.example.com"}}`,
	}

	userUUID := "11111111-2222-3333-4444-555555555555"
	// Same inbound_id=1 bound to 3 different CF endpoints (RFC 5737 TEST-NET-2)
	b1 := &model.PlanInboundBinding{
		InboundID:   1,
		Remark:      "US-gRPC-01",
		PublicHost:  "198.51.100.1",
		PublicPort:  443,
		SNI:         "edge.example.com",
		TLSOverride: "tls",
	}
	b2 := &model.PlanInboundBinding{
		InboundID:       1,
		Remark:          "US-gRPC-02",
		PublicHost:      "198.51.100.2",
		PublicPort:      443,
		SNI:             "edge.example.com",
		TLSOverride:     "tls",
		GRPCUserAgent:   "CustomBrowserUA/2.0",
		GRPCServiceName: "override-svc",
	}
	b3 := &model.PlanInboundBinding{
		InboundID:   1,
		Remark:      "auto", // intentionally collides with auto group name to verify rename protection
		PublicHost:  "198.51.100.3",
		PublicPort:  443,
		SNI:         "edge.example.com",
		TLSOverride: "tls",
	}
	bWS := &model.PlanInboundBinding{
		InboundID:   2,
		Remark:      "HK-WS-CF",
		PublicHost:  "203.0.113.10",
		PublicPort:  443,
		SNI:         "ws.example.com",
		WSHost:      "ws.example.com",
		TLSOverride: "tls",
	}

	nodes := []xui.ParsedNode{
		xui.ParseInboundNode(inGRPC, b1, "", "", userUUID, "alice"),
		xui.ParseInboundNode(inGRPC, b2, "", "", userUUID, "alice"),
		xui.ParseInboundNode(inGRPC, b3, "", "", userUUID, "alice"),
		xui.ParseInboundNode(inWS, bWS, "", "", userUUID, "alice"),
	}

	opts := sub.ClashOptions{
		CustomRulesTemplate: "DOMAIN-SUFFIX,corp.example.com,DIRECT\n# comment\n- DOMAIN-SUFFIX,ai.example.org," + sub.ClashSelectGroupName,
		AutoGroupName:       "auto",
		AutoURL:             "https://www.gstatic.com/generate_204",
		AutoInterval:        180,
		AutoTolerance:       80,
		AutoTimeout:         2500,
		AutoLazy:            true,
		WSEarlyData:         true,
		GRPCUserAgent:       "GlobalChromeUA/134.0",
		RulesetMode:         model.ClashRulesetModeManaged,
		RuleProviders: []sub.RuleProviderSpec{
			{Name: "private", Behavior: "domain", URL: "https://portal.example.com/clash-rules/private.txt", Interval: 86400},
			{Name: "direct", Behavior: "domain", URL: "https://portal.example.com/clash-rules/direct.txt", Interval: 86400},
			{Name: "proxy", Behavior: "domain", URL: "https://portal.example.com/clash-rules/proxy.txt", Interval: 86400},
			{Name: "cncidr", Behavior: "ipcidr", URL: "https://portal.example.com/clash-rules/cncidr.txt", Interval: 86400},
			{Name: "lancidr", Behavior: "ipcidr", URL: "https://portal.example.com/clash-rules/lancidr.txt", Interval: 86400},
		},
	}

	ymlStr, err := sub.GenerateClashYAMLWithOptions(nodes, opts)
	if err != nil {
		t.Fatalf("GenerateClashYAMLWithOptions: %v", err)
	}

	var parsed struct {
		DNS           map[string]any            `yaml:"dns"`
		Proxies       []map[string]any          `yaml:"proxies"`
		ProxyGroups   []map[string]any          `yaml:"proxy-groups"`
		RuleProviders map[string]map[string]any `yaml:"rule-providers"`
		Rules         []string                  `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(ymlStr), &parsed); err != nil {
		t.Fatalf("yaml.Unmarshal: %v\n%s", err, ymlStr)
	}

	// 1. DNS fix: no fallback, domestic DoH + bootstrap UDP
	if _, hasFallback := parsed.DNS["fallback"]; hasFallback {
		t.Fatalf("expected no dns.fallback in Clash YAML, got: %+v", parsed.DNS)
	}
	if parsed.DNS["enable"] != true || parsed.DNS["ipv6"] != false || parsed.DNS["enhanced-mode"] != "fake-ip" {
		t.Fatalf("unexpected dns base flags: %+v", parsed.DNS)
	}
	if len(toStrSlice(parsed.DNS["default-nameserver"])) != 2 {
		t.Fatalf("expected 2 default-nameserver entries, got: %+v", parsed.DNS["default-nameserver"])
	}
	ns := toStrSlice(parsed.DNS["nameserver"])
	if len(ns) != 2 || !strings.HasPrefix(ns[0], "https://") || !strings.HasPrefix(ns[1], "https://") {
		t.Fatalf("expected 2 domestic DoH nameservers, got: %+v", ns)
	}

	// 2. gRPC over CF: default global UA + alpn:[h2], per-binding UA & serviceName override
	if len(parsed.Proxies) != 4 {
		t.Fatalf("expected 4 proxies, got %d", len(parsed.Proxies))
	}
	p0 := parsed.Proxies[0]
	grpc0, _ := p0["grpc-opts"].(map[string]any)
	if grpc0["grpc-service-name"] != "origin-svc" || grpc0["grpc-user-agent"] != "GlobalChromeUA/134.0" {
		t.Fatalf("unexpected proxy[0] grpc-opts: %+v", grpc0)
	}
	alpn0 := toStrSlice(p0["alpn"])
	if len(alpn0) != 1 || alpn0[0] != "h2" {
		t.Fatalf("expected proxy[0] alpn=[h2], got %+v", alpn0)
	}

	p1 := parsed.Proxies[1]
	grpc1, _ := p1["grpc-opts"].(map[string]any)
	if grpc1["grpc-service-name"] != "override-svc" || grpc1["grpc-user-agent"] != "CustomBrowserUA/2.0" {
		t.Fatalf("unexpected proxy[1] overridden grpc-opts: %+v", grpc1)
	}

	// Proxy named "auto" must have been renamed so it does not collide with proxy-group "auto".
	if parsed.Proxies[2]["name"] == "auto" {
		t.Fatalf("expected proxy colliding with auto group name to be renamed")
	}

	// 3. WS 0-RTT Early Data
	p3 := parsed.Proxies[3]
	ws3, _ := p3["ws-opts"].(map[string]any)
	if ws3["max-early-data"] != 2048 || ws3["early-data-header-name"] != "Sec-WebSocket-Protocol" {
		t.Fatalf("expected WS 0-RTT early data opts, got: %+v", ws3)
	}

	// Verify WS 0-RTT switch off omits early data keys
	optsNoED := opts
	optsNoED.WSEarlyData = false
	ymlNoED, err := sub.GenerateClashYAMLWithOptions(nodes, optsNoED)
	if err != nil {
		t.Fatalf("GenerateClashYAMLWithOptions(WSEarlyData=false): %v", err)
	}
	if strings.Contains(ymlNoED, "max-early-data") || strings.Contains(ymlNoED, "early-data-header-name") {
		t.Fatalf("expected no early-data keys when WSEarlyData=false")
	}

	// 4. Proxy groups consistency & configurable auto parameters
	if len(parsed.ProxyGroups) != 3 {
		t.Fatalf("expected 3 proxy-groups, got %d", len(parsed.ProxyGroups))
	}
	selGroup := parsed.ProxyGroups[0]
	autoGroup := parsed.ProxyGroups[1]
	fallbackGroup := parsed.ProxyGroups[2]

	selProxies := toStrSlice(selGroup["proxies"])
	if selGroup["name"] != sub.ClashSelectGroupName || len(selProxies) != 6 || selProxies[0] != "auto" || selProxies[len(selProxies)-1] != "DIRECT" {
		t.Fatalf("unexpected select group: %+v", selGroup)
	}
	if autoGroup["name"] != "auto" || autoGroup["type"] != "url-test" ||
		autoGroup["interval"] != 180 || autoGroup["tolerance"] != 80 ||
		autoGroup["timeout"] != 2500 || autoGroup["lazy"] != true {
		t.Fatalf("unexpected auto group: %+v", autoGroup)
	}
	if len(toStrSlice(autoGroup["proxies"])) != 4 {
		t.Fatalf("expected all 4 proxies in auto group, got: %+v", autoGroup["proxies"])
	}
	if fallbackGroup["name"] != sub.ClashFallbackGroupName {
		t.Fatalf("unexpected fallback group: %+v", fallbackGroup)
	}

	// 5. Rule providers & exact rule ordering
	if len(parsed.RuleProviders) != 5 {
		t.Fatalf("expected 5 rule-providers, got %d", len(parsed.RuleProviders))
	}
	wantRules := []string{
		"DOMAIN-SUFFIX,corp.example.com,DIRECT",
		"DOMAIN-SUFFIX,ai.example.org," + sub.ClashSelectGroupName,
		"RULE-SET,private,DIRECT",
		"RULE-SET,direct,DIRECT",
		"RULE-SET,proxy," + sub.ClashSelectGroupName,
		"RULE-SET,cncidr,DIRECT",
		"RULE-SET,lancidr,DIRECT",
		"GEOIP,LAN,DIRECT",
		"GEOIP,CN,DIRECT",
		"MATCH," + sub.ClashFallbackGroupName,
	}
	if len(parsed.Rules) != len(wantRules) {
		t.Fatalf("expected %d rules, got %d: %v", len(wantRules), len(parsed.Rules), parsed.Rules)
	}
	for i, want := range wantRules {
		if parsed.Rules[i] != want {
			t.Fatalf("rule[%d] = %q, want %q", i, parsed.Rules[i], want)
		}
	}

	// 6. Managed mode fallback when no providers are cached yet
	optsEmpty := opts
	optsEmpty.RuleProviders = nil
	ymlFallback, err := sub.GenerateClashYAMLWithOptions(nodes, optsEmpty)
	if err != nil {
		t.Fatalf("GenerateClashYAMLWithOptions(fallback): %v", err)
	}
	if strings.Contains(ymlFallback, "rule-providers:") {
		t.Fatalf("expected no rule-providers in fallback mode")
	}
	if !strings.Contains(ymlFallback, "DOMAIN-SUFFIX,corp.example.com,DIRECT") || !strings.Contains(ymlFallback, "GEOIP,CN,DIRECT") {
		t.Fatalf("expected custom prefix + builtin fallback rules")
	}
}

func TestSubscriptionFilenameSanitizationAndHeaders(t *testing.T) {
	cases := []struct {
		profileName string
		siteName    string
		wantCD      string
	}{
		{"my-team_sub.yaml", "Site", "attachment; filename=my-team_sub.yaml"},
		{"", "3x-ui 团队门户", "attachment; filename=3x-ui.yaml"},
		{"", "纯中文站点", "attachment; filename=portal-clash.yaml"},
		{"\"evil\"; filename=bad\r\nX-Inject: 1", "Site", "attachment; filename=evil-filenamebad.yaml"},
		{"../../etc/passwd", "Site", "attachment; filename=etcpasswd.yaml"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		sub.WriteSubscriptionHeaders(rec, model.User{}, model.SiteSettings{
			SiteName:         tc.siteName,
			ClashProfileName: tc.profileName,
		}, sub.FormatClash)
		got := rec.Header().Get("Content-Disposition")
		if got != tc.wantCD {
			t.Errorf("Content-Disposition(%q, %q) = %q, want %q", tc.profileName, tc.siteName, got, tc.wantCD)
		}
		if strings.ContainsAny(got, "\"\r\n\\") {
			t.Errorf("Content-Disposition contains forbidden chars: %q", got)
		}
	}
}

func toStrSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestGenerateClashYAMLMihomoBinaryCheck(t *testing.T) {
	if os.Getenv("MIHOMO_VALIDATE") != "1" {
		t.Skip("set MIHOMO_VALIDATE=1 to run external verge-mihomo kernel validation")
	}
	mihomoBin := "/Applications/Clash Verge.app/Contents/MacOS/verge-mihomo"
	if _, err := os.Stat(mihomoBin); err != nil {
		t.Skipf("verge-mihomo binary not found at %s", mihomoBin)
	}

	inGRPC := xui.Inbound{
		ID: 1, Remark: "US-gRPC", Enable: true, Listen: "127.0.0.1", Port: 20443, Protocol: "vless",
		StreamSettings: `{"network":"grpc","security":"none","grpcSettings":{"serviceName":"grpc-main"}}`,
	}
	inWS := xui.Inbound{
		ID: 2, Remark: "HK-WS", Enable: true, Listen: "127.0.0.1", Port: 20444, Protocol: "vless",
		StreamSettings: `{"network":"ws","security":"none","wsSettings":{"path":"/ws-path","host":"ws.example.com"}}`,
	}
	inReality := xui.Inbound{
		ID: 3, Remark: "US-REALITY", Enable: true, Listen: "0.0.0.0", Port: 443, Protocol: "vless",
		StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.example.com"],"shortIds":["1a2b"],"settings":{"publicKey":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","fingerprint":"chrome","spiderX":"/"}}}`,
	}
	inTrojan := xui.Inbound{
		ID: 4, Remark: "JP-Trojan-gRPC", Enable: true, Listen: "0.0.0.0", Port: 443, Protocol: "trojan",
		StreamSettings: `{"network":"grpc","security":"tls","tlsSettings":{"serverName":"tj.example.com"},"grpcSettings":{"serviceName":"tj-grpc"}}`,
	}
	uid := "11111111-2222-3333-4444-555555555555"
	nodes := []xui.ParsedNode{
		xui.ParseInboundNode(inGRPC, &model.PlanInboundBinding{InboundID: 1, Remark: "US-gRPC-01", PublicHost: "198.51.100.1", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"}, "", "", uid, "alice"),
		xui.ParseInboundNode(inGRPC, &model.PlanInboundBinding{InboundID: 1, Remark: "US-gRPC-02", PublicHost: "198.51.100.2", PublicPort: 443, SNI: "edge.example.com", TLSOverride: "tls"}, "", "", uid, "alice"),
		xui.ParseInboundNode(inWS, &model.PlanInboundBinding{InboundID: 2, Remark: "HK-WS-01", PublicHost: "203.0.113.10", PublicPort: 443, SNI: "ws.example.com", WSHost: "ws.example.com", TLSOverride: "tls"}, "", "", uid, "alice"),
		xui.ParseInboundNode(inReality, &model.PlanInboundBinding{InboundID: 3, Remark: "US-REALITY-01", PublicHost: "198.51.100.20", PublicPort: 443, Flow: "xtls-rprx-vision"}, "", "", uid, "alice"),
		xui.ParseInboundNode(inTrojan, nil, "jp.example.com", "", uid, "alice"),
	}

	opts := sub.ClashOptionsFromSettings(model.SiteSettings{
		ClashRulesTemplate:    "DOMAIN-SUFFIX,corp.example.com,DIRECT",
		ClashAutoGroupName:    "auto",
		ClashAutoURL:          model.DefaultClashAutoURL,
		ClashAutoInterval:     300,
		ClashAutoTolerance:    80,
		ClashAutoTimeout:      2000,
		ClashAutoLazy:         true,
		ClashWSEarlyData:      true,
		ClashGRPCUserAgent:    model.DefaultClashGRPCUserAgent,
		ClashRulesetMode:      model.ClashRulesetModeManaged,
		ClashRulesetSyncHours: 24,
	}, []sub.RuleProviderSpec{
		{Name: "private", Behavior: "domain", URL: "https://portal.example.com/clash-rules/private.txt", Interval: 86400},
		{Name: "direct", Behavior: "domain", URL: "https://portal.example.com/clash-rules/direct.txt", Interval: 86400},
		{Name: "proxy", Behavior: "domain", URL: "https://portal.example.com/clash-rules/proxy.txt", Interval: 86400},
		{Name: "cncidr", Behavior: "ipcidr", URL: "https://portal.example.com/clash-rules/cncidr.txt", Interval: 86400},
		{Name: "lancidr", Behavior: "ipcidr", URL: "https://portal.example.com/clash-rules/lancidr.txt", Interval: 86400},
	})

	yml, err := sub.GenerateClashYAMLWithOptions(nodes, opts)
	if err != nil {
		t.Fatalf("GenerateClashYAMLWithOptions: %v", err)
	}

	homeDir := t.TempDir()
	if mmdbPath := os.Getenv("MIHOMO_TEST_MMDB"); mmdbPath != "" {
		db, err := os.ReadFile(mmdbPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(homeDir, "Country.mmdb"), db, 0600); err != nil {
			t.Fatal(err)
		}
	}
	rulesetDir := filepath.Join(homeDir, "ruleset")
	if err := os.MkdirAll(rulesetDir, 0o755); err != nil {
		t.Fatalf("mkdir ruleset: %v", err)
	}
	seedFiles := map[string]string{
		"private.yaml": "payload:\n  - '+.lan'\n  - '+.local'\n",
		"direct.yaml":  "payload:\n  - '+.cn'\n  - '+.baidu.com'\n",
		"proxy.yaml":   "payload:\n  - '+.example.org'\n",
		"cncidr.yaml":  "payload:\n  - '198.51.100.0/24'\n",
		"lancidr.yaml": "payload:\n  - '192.168.0.0/16'\n",
	}
	for fn, body := range seedFiles {
		if err := os.WriteFile(filepath.Join(rulesetDir, fn), []byte(body), 0o644); err != nil {
			t.Fatalf("seed %s: %v", fn, err)
		}
	}
	if !strings.Contains(yml, "support-x25519mlkem768: true") {
		t.Fatalf("expected support-x25519mlkem768: true in generated REALITY Clash YAML:\n%s", yml)
	}
	cfgPath := filepath.Join(homeDir, "generated-clash.yaml")
	if err := os.WriteFile(cfgPath, []byte(yml), 0o644); err != nil {
		t.Fatalf("write generated yaml: %v", err)
	}

	cmd := exec.Command(mihomoBin, "-d", homeDir, "-t", "-f", cfgPath)
	out, err := cmd.CombinedOutput()
	t.Logf("verge-mihomo output:\n%s", string(out))
	if err != nil {
		t.Fatalf("verge-mihomo validation failed: %v\nYAML:\n%s", err, yml)
	}
}

func TestClashRealityMLKEM768Compatibility(t *testing.T) {
	uid := "11111111-2222-3333-4444-555555555555"
	cases := []struct {
		name        string
		stream      string
		wantRO      bool
		wantPubKey  string
		wantShortID string
	}{
		{
			name:       "pubkey-only",
			stream:     `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.example.com"],"settings":{"publicKey":"PUBKEY_ONLY_123","fingerprint":"chrome"}}}`,
			wantRO:     true,
			wantPubKey: "PUBKEY_ONLY_123",
		},
		{
			name:        "shortid-only",
			stream:      `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.example.com"],"shortIds":["ab12cd"]}}`,
			wantRO:      true,
			wantShortID: "ab12cd",
		},
		{
			name:   "empty-reality-opts",
			stream: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["www.example.com"]}}`,
			wantRO: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := xui.Inbound{
				ID:             1,
				Remark:         tc.name,
				Enable:         true,
				Listen:         "0.0.0.0",
				Port:           443,
				Protocol:       "vless",
				StreamSettings: tc.stream,
			}
			node := xui.ParseInboundNode(in, nil, "edge.example.com", "", uid, "alice")

			yml, err := sub.GenerateClashYAML([]xui.ParsedNode{node}, "")
			if err != nil {
				t.Fatalf("GenerateClashYAML: %v", err)
			}
			var parsed struct {
				Proxies []map[string]any `yaml:"proxies"`
			}
			if err := yaml.Unmarshal([]byte(yml), &parsed); err != nil {
				t.Fatalf("yaml.Unmarshal: %v", err)
			}
			if len(parsed.Proxies) != 1 {
				t.Fatalf("expected 1 proxy, got %d", len(parsed.Proxies))
			}
			ro, hasRO := parsed.Proxies[0]["reality-opts"].(map[string]any)
			if hasRO != tc.wantRO {
				t.Fatalf("has reality-opts = %v, want %v (proxy=%+v)", hasRO, tc.wantRO, parsed.Proxies[0])
			}
			if tc.wantRO {
				if ro["support-x25519mlkem768"] != true {
					t.Fatalf("expected support-x25519mlkem768=true, got %#v", ro["support-x25519mlkem768"])
				}
				if tc.wantPubKey != "" && ro["public-key"] != tc.wantPubKey {
					t.Fatalf("expected public-key=%q, got %#v", tc.wantPubKey, ro["public-key"])
				}
				if tc.wantShortID != "" && ro["short-id"] != tc.wantShortID {
					t.Fatalf("expected short-id=%q, got %#v", tc.wantShortID, ro["short-id"])
				}
			}

			// Verify V2Ray Base64 output remains unaffected
			b64, err := sub.GenerateV2RayBase64([]xui.ParsedNode{node})
			if err != nil {
				t.Fatalf("GenerateV2RayBase64: %v", err)
			}
			rawURI, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				t.Fatalf("decode v2ray base64: %v", err)
			}
			if strings.Contains(string(rawURI), "mlkem") || strings.Contains(string(rawURI), "support-x25519mlkem768") {
				t.Fatalf("v2ray URI unexpectedly modified: %s", string(rawURI))
			}
		})
	}
}

func TestClassicShadowsocksMemberCredentialInBothFormats(t *testing.T) {
	for _, row := range []struct{ settings, pw, method string }{
		{`{"method":"aes-256-gcm","password":"server-fixture","clients":[{"email":"member-in1","password":"member-fixture","method":"aes-128-gcm"}]}`, "member-fixture", "aes-128-gcm"},
		{`{"method":"aes-256-gcm","password":"server-fixture","clients":[{"email":"member-in1"}]}`, "server-fixture", "aes-256-gcm"},
	} {
		in := xui.Inbound{ID: 1, Port: 443, Protocol: "shadowsocks", Settings: row.settings}
		n := xui.ParseInboundNode(in, nil, "edge.example.org", "", "member-uuid", "member")
		uri, err := sub.BuildNodeURI(n)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(uri)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(u.User.Username())
		if err != nil || string(raw) != row.method+":"+row.pw {
			t.Fatal("URI credential differs from member readback")
		}
		y, err := sub.GenerateClashYAML([]xui.ParsedNode{n}, "")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Proxies []struct{ Cipher, Password string }
		}
		if err = yaml.Unmarshal([]byte(y), &doc); err != nil || len(doc.Proxies) != 1 || doc.Proxies[0].Cipher != row.method || doc.Proxies[0].Password != row.pw {
			t.Fatal("Clash credential differs from member readback")
		}
	}
}
