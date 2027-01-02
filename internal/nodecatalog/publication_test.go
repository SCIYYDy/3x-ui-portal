package nodecatalog_test

import (
	"encoding/json"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
	"strings"
	"testing"
)

func TestPublicationEndpointsAndConditions(t *testing.T) {
	for _, tc := range []struct {
		name, listen, proto, stream string
		overrides                   model.NodeCatalogOverrides
		sni, path, service          string
		ready, mihomo               bool
	}{
		{"loopback", "127.0.0.1", "vless", `{"network":"tcp","security":"tls"}`, model.NodeCatalogOverrides{}, "member.example.org", "", "", true, true},
		{"wildcard", "0.0.0.0", "vless", `{"network":"tcp","security":"tls"}`, model.NodeCatalogOverrides{}, "member.example.org", "", "", true, true},
		{"blank", "", "vless", `{"network":"tcp","security":"tls"}`, model.NodeCatalogOverrides{}, "member.example.org", "", "", true, true},
		{"declared-name", "::", "vmess", `{"network":"ws","security":"tls","tlsSettings":{"serverName":"cert.example.org"},"wsSettings":{"host":"ws.example.org"}}`, model.NodeCatalogOverrides{}, "cert.example.org", "/", "", true, true},
		{"overridden-name", "::1", "vmess", `{"network":"ws","security":"tls","tlsSettings":{"serverName":"cert.example.org"}}`, model.NodeCatalogOverrides{WSPath: "/r", SNI: "front.example.org"}, "front.example.org", "/r", "", true, true},
		{"effective-host", "::1", "vless", `{"network":"ws","security":"tls","wsSettings":{"host":"old.example.org","path":"/origin"}}`, model.NodeCatalogOverrides{WSHost: "new.example.org", WSPath: "/edge"}, "new.example.org", "/edge", "", true, true},
		{"xhttp-generic", "127.0.0.1", "vmess", `{"network":"xhttp","security":"none","xhttpSettings":{"path":"/"}}`, model.NodeCatalogOverrides{TLSOverride: "tls", XHTTPHost: "generic.example.org", XHTTPPath: "/front"}, "generic.example.org", "/front", "", true, false},
		{"trojan-xhttp", "127.0.0.1", "trojan", `{"network":"xhttp","xhttpSettings":{"mode":"stream-up"}}`, model.NodeCatalogOverrides{TLSOverride: "tls"}, "member.example.org", "/", "", true, false},
		{"grpc-rewrite", "127.0.0.1", "vless", `{"network":"grpc","security":"tls","grpcSettings":{"serviceName":"origin","authority":"grpc.example.org"}}`, model.NodeCatalogOverrides{GRPCServiceName: "front"}, "grpc.example.org", "", "front", true, true},
		{"grpc-independent-authority", "127.0.0.1", "vless", `{"network":"grpc","security":"tls","tlsSettings":{"serverName":"tls.example.org"},"grpcSettings":{"serviceName":"service","authority":"grpc.example.org"}}`, model.NodeCatalogOverrides{}, "tls.example.org", "", "service", true, false},
		{"vision-raw", "127.0.0.1", "vless", `{"network":"raw","security":"tls"}`, model.NodeCatalogOverrides{Flow: "xtls-rprx-vision"}, "member.example.org", "", "", true, true},
		{"vision-plain", "127.0.0.1", "vless", `{"network":"raw","security":"none"}`, model.NodeCatalogOverrides{Flow: "xtls-rprx-vision"}, "", "", "", false, false},
		{"vision-plain-front", "127.0.0.1", "vless", `{"network":"raw","security":"none"}`, model.NodeCatalogOverrides{Flow: "xtls-rprx-vision", TLSOverride: "tls"}, "", "", "", false, false},
		{"vision-plain-override", "127.0.0.1", "vless", `{"network":"raw","security":"tls"}`, model.NodeCatalogOverrides{Flow: "xtls-rprx-vision", TLSOverride: "none"}, "", "", "", false, false},
		{"unknown-flow", "127.0.0.1", "vless", `{"network":"raw","security":"tls"}`, model.NodeCatalogOverrides{Flow: "bogus"}, "", "", "", false, false},
		{"invalid-inherited-path", "127.0.0.1", "vless", `{"network":"ws","wsSettings":{"path":"bad path"}}`, model.NodeCatalogOverrides{}, "", "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := xui.Inbound{ID: 11, Port: 35001, Listen: tc.listen, Protocol: tc.proto, Enable: true, StreamSettings: tc.stream, Settings: `{"clients":[{"password":"test-secret-not-for-preview"}]}`}
			e := model.NodeCatalogEntry{InboundID: in.ID, Name: tc.name, Mode: "direct", Host: "member.example.org", Port: 443, Overrides: tc.overrides}
			v := nodecatalog.EvaluateNode(&in, &e, model.CFPool{}, 0)
			if v.Ready != tc.ready || v.ClientSupport.XrayURI.Supported != tc.ready || v.ClientSupport.MihomoYAML.Supported != tc.mihomo || v.ClientSupport.MihomoURI.Supported != tc.mihomo {
				t.Fatalf("ready=%t support=%+v reason=%s", v.Ready, v.ClientSupport, v.Reason)
			}
			if v.Origin == nil || v.Origin.Host != tc.listen || v.Origin.Port != in.Port {
				t.Fatalf("wrong origin: %+v", v.Origin)
			}
			raw, _ := json.Marshal(v)
			if strings.Contains(string(raw), "test-secret-not-for-preview") {
				t.Fatal("credential in publication view")
			}
			if !v.Ready {
				if v.Reason == "" || len(v.Routes) != 0 || len(v.Bindings) != 0 {
					t.Fatal("invalid combination published")
				}
				return
			}
			r := v.Routes[0]
			if r.ProtocolStatus != model.ProtocolPending || len(r.Conditions) == 0 || r.Public.Host != e.Host || r.Public.Port != 443 || r.Public.SNI != tc.sni || r.Public.Path != tc.path || r.Public.ServiceName != tc.service || r.Public.Flow != tc.overrides.Flow || v.Bindings[0].SNI != tc.sni {
				t.Fatalf("wrong route: %+v", r)
			}
		})
	}
}

func TestPlainVLESSClientScope(t *testing.T) {
	in := xui.Inbound{ID: 1, Enable: true, Protocol: "vless", Port: 41023, Listen: "127.0.0.1"}
	e := model.NodeCatalogEntry{Mode: "direct", Host: "edge.example.org"}
	v := nodecatalog.EvaluateNode(&in, &e, model.CFPool{}, 0)
	if !v.Ready || !v.ClientSupport.GenericURI.Supported || !v.ClientSupport.MihomoURI.Supported || v.ClientSupport.XrayURI.Supported || v.ClientSupport.XrayURI.Reason == "" {
		t.Fatalf("wrong public cleartext capabilities: %+v", v)
	}
}

func TestMemberTargetCounts(t *testing.T) {
	a := xui.Inbound{ID: 1, Enable: true, Protocol: "vmess", StreamSettings: `{"network":"xhttp"}`}
	b := xui.Inbound{ID: 2, Enable: true, Protocol: "vless", StreamSettings: `{"network":"tcp"}`}
	rows := []model.PlanInboundBinding{{InboundID: 1, PublicHost: "one.example.org"}, {InboundID: 2, PublicHost: "two.example.org"}}
	counts := nodecatalog.MemberTargetCounts(nodecatalog.SubscriptionNodes(model.Plan{InboundBindings: rows}, nil, []xui.Inbound{a, b}, model.SiteSettings{}, model.User{}))
	if counts["generic_uri"] != 2 || counts["xray_uri"] != 1 || counts["mihomo_yaml"] != 1 || counts["mihomo_uri"] != 1 {
		t.Fatal(counts)
	}
}

func TestMixedPoolAdvertisesEveryAvailableTarget(t *testing.T) {
	in := xui.Inbound{ID: 1, Protocol: "vless", Enable: true, Port: 8443, StreamSettings: `{"network":"ws","security":"none"}`}
	entry := model.NodeCatalogEntry{InboundID: 1, Mode: "cf_pool", Host: "origin.example.org", Port: 80, Overrides: model.NodeCatalogOverrides{TLSOverride: "none"}}
	for _, addresses := range [][]string{{"local.test", "public.example.org"}, {"public.example.org", "local.test"}} {
		view := nodecatalog.EvaluateNode(&in, &entry, model.CFPool{ManualAddresses: addresses}, 0)
		if !view.Ready || !view.ClientSupport.XrayURI.Supported || len(view.Routes) != 2 {
			t.Fatalf("pool: %+v", view)
		}
		for _, route := range view.Routes {
			if route.ClientSupport.XrayURI.Supported != (route.Public.Host == "local.test") || !route.ClientSupport.GenericURI.Supported {
				t.Fatalf("route: %+v", route)
			}
		}
	}
}
