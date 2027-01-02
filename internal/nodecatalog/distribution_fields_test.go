package nodecatalog_test

import (
	"context"
	"strings"
	"testing"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestDistributionRequiredFields(t *testing.T) {
	const reality = `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["edge.example.org"],"shortIds":["ab"],"settings":{"publicKey":"sample-public-key"}}}`
	const ws = `{"network":"ws","security":"none","wsSettings":{"path":"/web","headers":{"Host":"edge.example.org"}}}`
	const grpc = `{"network":"grpc","security":"tls","grpcSettings":{"serviceName":"test","authority":"edge.example.org"}}`
	const xhttp = `{"network":"xhttp","security":"tls","xhttpSettings":{"path":"/h","mode":"auto","xPaddingBytes":"100-1000","scMaxBufferedPosts":30}}`
	for _, tc := range []struct {
		name, protocol, settings, stream, mode, tls string
		ready                                       bool
	}{
		{"reality", "vless", "", reality, "direct", "", true},
		{"empty-short-id-explicitly-allowed", "vless", "", strings.Replace(reality, `["ab"]`, `[""]`, 1), "direct", "", true},
		{"missing-pubkey", "vless", "", strings.Replace(reality, "sample-public-key", "", 1), "direct", "", false},
		{"missing-short-ids", "vless", "", strings.Replace(reality, `["ab"]`, `[]`, 1), "direct", "", false},
		{"missing-sni", "vless", "", strings.Replace(reality, `["edge.example.org"]`, `[]`, 1), "direct", "", false},
		{"plain-trojan", "trojan", "", ws, "direct", "", false},
		{"tls-fronted-trojan", "trojan", "", ws, "direct", "tls", true},
		{"cf-trojan", "trojan", "", ws, "cf_pool", "", true},
		{"cf-clear-trojan", "trojan", "", ws, "cf_pool", "none", false},
		{"ws-default", "vmess", "", ws, "cf_domain", "", true},
		{"ws-extra-header", "vmess", "", strings.Replace(ws, `"Host":`, `"X-Route":`, 1), "cf_domain", "", false},
		{"grpc-default", "vless", "", grpc, "cf_pool", "", true},
		{"grpc-multi", "vless", "", strings.Replace(grpc, `"authority":`, `"multiMode":true,"authority":`, 1), "cf_pool", "", false},
		{"grpc-authority-sni-fallback", "vless", "", strings.Replace(grpc, "edge.example.org", "different.example.org", 1), "direct", "", true},
		{"grpc-explicit-sni-mismatch", "vless", "", strings.Replace(grpc, `"grpcSettings":`, `"tlsSettings":{"serverName":"different.example.org"},"grpcSettings":`, 1), "direct", "", false},
		{"vmess-xhttp-auto", "vmess", "", xhttp, "cf_pool", "", true},
		{"vmess-xhttp-mode", "vmess", "", strings.Replace(xhttp, "auto", "stream-one", 1), "cf_pool", "", false},
		{"vless-xhttp-mode", "vless", "", strings.Replace(xhttp, "auto", "stream-one", 1), "direct", "", true},
		{"separate-download", "vless", "", strings.Replace(xhttp, `"path":`, `"downloadSettings":{"address":"other.example.org"},"path":`, 1), "cf_domain", "", false},
		{"tcp-header", "vless", "", `{"network":"tcp","tcpSettings":{"header":{"type":"http"}}}`, "direct", "", false},
		{"finalmask", "vless", "", `{"network":"tcp","finalmask":{"tcp":[{"type":"header"}]}}`, "direct", "", false},
		{"classic-ss", "shadowsocks", `{"method":"aes-256-gcm","password":"single"}`, `{"network":"tcp"}`, "direct", "", true},
		{"ss-missing-method", "shadowsocks", `{}`, `{"network":"tcp"}`, "direct", "", false},
		{"ss-2022", "shadowsocks", `{"method":"2022-blake3-aes-256-gcm"}`, `{"network":"tcp"}`, "direct", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := xui.Inbound{ID: 1, Port: 443, Enable: true, Protocol: tc.protocol, Settings: tc.settings, StreamSettings: tc.stream}
			entry := model.NodeCatalogEntry{InboundID: 1, Mode: tc.mode, Host: "edge.example.org", Overrides: model.NodeCatalogOverrides{TLSOverride: tc.tls}}
			if tc.mode != "direct" && tc.tls == "none" {
				entry.Port = 80
			}
			_, err := nodecatalog.ValidateAndNormalizeEntry(in, entry)
			v := nodecatalog.EvaluateNode(&in, &entry, model.CFPool{ManualAddresses: []string{"198.51.100.12"}}, 0)
			if (err == nil) != tc.ready || v.Ready != tc.ready || (v.NodeCount > 0) != tc.ready || (len(v.Bindings) > 0) != tc.ready {
				t.Fatalf("validated=%v ready=%v nodes=%d reason=%s", err == nil, v.Ready, v.NodeCount, v.Reason)
			}
		})
	}
}

func TestLegacyBindingProjectionExcludesManagementOnlyProtocols(t *testing.T) {
	bindings := []model.PlanInboundBinding{{InboundID: 1, PublicHost: "original.example.org"}, {InboundID: 2}, {InboundID: 3}}
	plan := model.Plan{InboundBindings: bindings}
	inbounds := []xui.Inbound{{ID: 1, Enable: true, Protocol: "vless"}, {ID: 2, Enable: true, Protocol: "http"}, {ID: 3, Enable: true, Protocol: "wireguard"}}
	effective := nodecatalog.ResolvePlanBindingsForInbounds(context.Background(), nil, plan, inbounds, true)
	if len(effective) != 1 || effective[0] != bindings[0] || len(plan.InboundBindings) != 3 {
		t.Fatalf("effective=%+v saved=%+v", effective, plan.InboundBindings)
	}
}
