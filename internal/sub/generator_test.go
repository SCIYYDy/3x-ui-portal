package sub_test

import (
	"encoding/base64"
	"net/http/httptest"
	"net/url"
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
