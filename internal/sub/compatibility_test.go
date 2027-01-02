package sub_test

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestCompatibleSubscriptionUsesClientAndEncoding(t *testing.T) {
	vm := xui.ParsedNode{Name: "VMess-XHTTP", Protocol: "vmess", Network: "xhttp", XHTTPMode: "auto", Security: "tls", Host: "front.test", Port: 443, UUID: "synthetic"}
	tj := vm
	tj.Name, tj.Protocol, tj.XHTTPMode = "Trojan-XHTTP", "trojan", "stream-up"
	vless := vm
	vless.Name, vless.Protocol = "VLESS-XHTTP", "vless"
	nodes := []xui.ParsedNode{vm, tj, vless}
	for _, tc := range []struct {
		query, ua, format, target string
		count                     int
	}{
		{"", "Mihomo/1.19.35", sub.FormatClash, sub.TargetMihomo, 1},
		{"v2ray", "Clash.Meta/1.19.35", sub.FormatV2Ray, sub.TargetMihomo, 1},
		{"yaml", "manual", sub.FormatClash, sub.TargetMihomo, 1},
		{"base64", "manual", sub.FormatV2Ray, sub.TargetGenericURI, 3},
		{"", "Unknown/1.0", sub.FormatV2Ray, sub.TargetGenericURI, 3},
		{"mihomo-uri", "manual", sub.FormatV2Ray, sub.TargetMihomo, 1},
		{"xray", "Mihomo/1.19.35", sub.FormatV2Ray, sub.TargetXray, 3},
		{"xray", "Xray/26", sub.FormatV2Ray, sub.TargetXray, 3},
	} {
		format := sub.DetectFormat(tc.query, tc.ua)
		target := sub.ExportTarget(tc.query, tc.ua)
		body, dropped, err := sub.RenderSubscription(nodes, format, target, sub.DefaultClashOptions(""))
		if err != nil || format != tc.format || target != tc.target || dropped != len(nodes)-tc.count {
			t.Fatalf("%s/%s: format=%s target=%s dropped=%d error=%v", tc.query, tc.ua, format, target, dropped, err)
		}
		if format == sub.FormatV2Ray {
			raw, err := base64.StdEncoding.DecodeString(body)
			if err != nil || len(strings.Split(string(raw), "\n")) != tc.count || !strings.Contains(string(raw), "vless://") || (tc.count == 3) != strings.Contains(string(raw), "vmess://") || (tc.count == 3) != strings.Contains(string(raw), "trojan://") {
				t.Fatal("URI set does not match target")
			}
			continue
		}
		var doc struct {
			Proxies []struct{ Name string }
			Groups  []struct {
				Name    string
				Proxies []string
			} `yaml:"proxy-groups"`
		}
		if err := yaml.Unmarshal([]byte(body), &doc); err != nil || len(doc.Proxies) != 1 || doc.Proxies[0].Name != vless.Name || len(doc.Groups) != 3 {
			t.Fatalf("unexpected YAML profile: %+v", doc)
		}
		for _, group := range doc.Groups {
			for _, name := range group.Proxies {
				if name == vm.Name || name == tj.Name {
					t.Fatalf("%s references omitted node %s", group.Name, name)
				}
			}
		}
	}
	for _, format := range []string{sub.FormatClash, sub.FormatV2Ray} {
		body, dropped, err := sub.RenderSubscription(nodes[:2], format, sub.TargetMihomo, sub.DefaultClashOptions(""))
		if !errors.Is(err, sub.ErrNoCompatibleNodes) || body != "" || dropped != 2 {
			t.Fatalf("all-incompatible response: %d %v", dropped, err)
		}
		body, dropped, err = sub.RenderSubscription(nil, format, sub.TargetMihomo, sub.DefaultClashOptions(""))
		if err != nil || dropped != 0 || (format == sub.FormatClash) != strings.Contains(body, "DIRECT") {
			t.Fatalf("empty plan response: %v", err)
		}
	}
	for _, mode := range []string{"auto", "packet-up", "stream-up", "stream-one", "future"} {
		for _, n := range nodes {
			n.XHTTPMode = mode
			want := mode != "future" && (n.Protocol != "vmess" || mode == "auto")
			if (sub.ExportIssue(n, sub.TargetGenericURI) == "") != want ||
				(sub.ExportIssue(n, sub.TargetMihomo) == "") != (mode != "future" && n.Protocol == "vless") {
				t.Fatalf("unexpected capability: %s/%s", n.Protocol, mode)
			}
		}
	}
	if sub.ExportIssue(vless, "unknown") == "" {
		t.Fatal("unknown target accepted")
	}
}

func TestClassicSSAliasPreservesPassword(t *testing.T) {
	n := xui.ParsedNode{Protocol: "ss", Security: "none", Network: "tcp", SSMethod: "chacha20-poly1305", Password: "member:secret", Host: "origin.test", Port: 1234}
	u, err := sub.BuildNodeURI(n)
	if err != nil || !strings.Contains(u, base64.RawURLEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:member:secret"))) {
		t.Fatal("SS URI changed the member identity or retained the alias")
	}
	y, err := sub.GenerateClashYAML([]xui.ParsedNode{n}, "")
	if err != nil || !strings.Contains(y, "cipher: chacha20-ietf-poly1305") || !strings.Contains(y, "password: member:secret") {
		t.Fatal("SS YAML differs from the URI")
	}
}

func TestXrayPublicPlainVLESS(t *testing.T) {
	n := xui.ParsedNode{Protocol: "vless", Network: "ws", Security: "none"}
	for _, tc := range []struct {
		host    string
		allowed bool
	}{
		{"edge.example.org", false}, {"192.0.2.1", false}, {"[2001:db8::1]", false}, {"0.0.0.0", false}, {"::", false},
		{"127.1.2.3", true}, {"172.16.4.2", true}, {"[::1]", true}, {"fd00::5", true}, {"relay", true}, {"relay.test", true}, {"Relay.LOCAL.", true},
	} {
		n.Host = tc.host
		if (sub.ExportIssue(n, sub.TargetXray) == "") != tc.allowed || sub.ExportIssue(n, sub.TargetMihomo) != "" || sub.ExportIssue(n, sub.TargetGenericURI) != "" {
			t.Fatalf("unexpected URI compatibility for %s", tc.host)
		}
	}
}

func TestDoNotPublishInsecureTLS(t *testing.T) {
	for _, proto := range []string{"vless", "vmess", "trojan"} {
		in := xui.Inbound{ID: 1, Protocol: proto, Port: 443, StreamSettings: `{"network":"ws","security":"tls","tlsSettings":{"serverName":"cert.example","settings":{"allowInsecure":true}}}`}
		n := xui.ParseInboundNode(in, nil, "edge.example", "", "fixture", "")
		uri, err := sub.BuildNodeURI(n)
		if err != nil {
			t.Fatal(err)
		}
		if proto == "vmess" {
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, "vmess://"))
			if err != nil {
				t.Fatal(err)
			}
			uri = string(raw)
		}
		y, err := sub.GenerateClashYAML([]xui.ParsedNode{n}, "")
		if err != nil || strings.Contains(uri, "allowInsecure") || strings.Contains(y, "skip-cert-verify") {
			t.Fatalf("%s disables certificate validation", proto)
		}
	}
}

func TestRejectInvalidLegacyTransportPath(t *testing.T) {
	for _, net := range []string{"ws", "xhttp"} {
		n := xui.ParsedNode{Network: net, Protocol: "vless", Security: "tls", WSPath: "/invalid path", XHTTPPath: "missing-slash"}
		for _, target := range []string{sub.TargetGenericURI, sub.TargetXray, sub.TargetMihomo} {
			if !strings.Contains(sub.ExportIssue(n, target), "路径") {
				t.Fatalf("%s accepted %s", target, net)
			}
		}
	}
}
