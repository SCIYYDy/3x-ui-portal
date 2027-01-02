package xui_test

import (
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
	"testing"
)

func TestTLSServerNameComesFromPublication(t *testing.T) {
	const raw = `{"network":"tcp","security":"tls"}`
	for _, listen := range []string{"", "::", "::1", "0.0.0.0", "127.0.0.1", "127.23.1.1", "localhost", "192.0.2.10", "listener.example"} {
		in := xui.Inbound{Listen: listen, Protocol: "vless", StreamSettings: raw}
		b := model.PlanInboundBinding{PublicHost: "edge.example"}
		n := xui.ParseInboundNode(in, nil, "", "https://panel.example:2053", "", "")
		if n.ExplicitSNI != "" || n.SNI != "" {
			t.Errorf("listen %q became origin SNI %q", listen, n.SNI)
		}
		n = xui.ParseInboundNode(in, &b, "", "", "", "")
		if n.ExplicitSNI != "" || n.SNI != b.PublicHost {
			t.Errorf("listen %q, effective SNI %q", listen, n.SNI)
		}
	}
	for _, r := range []struct {
		stream                    string
		bind                      model.PlanInboundBinding
		wantOrigin, wantEffective string
	}{
		{`{"network":"ws","security":"tls","tlsSettings":{"serverName":"cert.example"},"wsSettings":{"host":"origin.example"}}`, model.PlanInboundBinding{PublicHost: "front.example", WSHost: "route.example"}, "cert.example", "cert.example"},
		{`{"network":"ws","security":"tls","tlsSettings":{"serverName":"cert.example"}}`, model.PlanInboundBinding{PublicHost: "front.example", SNI: "legacy.example"}, "cert.example", "legacy.example"},
		{`{"network":"ws","security":"none","wsSettings":{"headers":{"Host":"origin.example:8443"}}}`, model.PlanInboundBinding{TLSOverride: "tls", PublicHost: "192.0.2.3"}, "", "origin.example"},
		{`{"network":"xhttp","security":"tls","xhttpSettings":{"host":"old.example"}}`, model.PlanInboundBinding{PublicHost: "192.0.2.3", WSHost: "route.example"}, "", "route.example"},
		{`{"network":"grpc","security":"tls","grpcSettings":{"authority":"grpc.example:443"}}`, model.PlanInboundBinding{PublicHost: "front.example"}, "", "grpc.example"},
		{`{"network":"tcp","security":"tls","wsSettings":{"host":"stale.example"},"realitySettings":{"serverNames":["stale.example"]}}`, model.PlanInboundBinding{PublicHost: "front.example"}, "", "front.example"},
		{`{"network":"tcp","security":"none","tlsSettings":{"serverName":"inactive.example"}}`, model.PlanInboundBinding{TLSOverride: "tls", PublicHost: "outside.example"}, "", "outside.example"},
		{raw, model.PlanInboundBinding{PublicHost: "192.0.2.3"}, "", ""},
		{raw, model.PlanInboundBinding{PublicHost: "192.0.2.3", SNI: "explicit.example"}, "", "explicit.example"},
	} {
		n := xui.ParseInboundNode(xui.Inbound{Listen: "::1", Protocol: "vless", StreamSettings: r.stream}, &r.bind, "", "https://panel.example", "", "")
		if n.SNI != r.wantEffective || n.ExplicitSNI != r.wantOrigin {
			t.Errorf("got SNI %q (origin %q), want %q (%q)", n.SNI, n.ExplicitSNI, r.wantEffective, r.wantOrigin)
		}
	}
}

func TestRejectConflictingSecurityOrMemberFlow(t *testing.T) {
	in := xui.Inbound{ID: 1, Protocol: "vless", StreamSettings: `{"network":"tcp","security":"reality","realitySettings":{"serverNames":["cover.test"],"shortIds":["ab"],"settings":{"publicKey":"fixture"}}}`, Settings: `{"clients":[{"id":"fixture","flow":""}]}`}
	for _, tc := range []struct {
		bind    model.PlanInboundBinding
		invalid bool
	}{
		{model.PlanInboundBinding{Flow: "xtls-rprx-vision"}, true},
		{model.PlanInboundBinding{TLSOverride: "tls"}, true},
		{model.PlanInboundBinding{PublicHost: "front.example"}, false},
		{model.PlanInboundBinding{SNI: "other.test"}, true},
		{model.PlanInboundBinding{SNI: "cover.test"}, false},
	} {
		n := xui.ParseInboundNode(in, &tc.bind, "", "", "fixture", "")
		if (n.SubscriptionIssue != "") != tc.invalid {
			t.Fatalf("binding %+v issue %q", tc.bind, n.SubscriptionIssue)
		}
	}
}
