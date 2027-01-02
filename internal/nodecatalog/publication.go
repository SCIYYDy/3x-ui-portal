package nodecatalog

import (
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// Endpoint contains only publishable routing fields. ParsedNode also contains credentials.
type Endpoint struct {
	XHTTPMode     string `json:"xhttp_mode,omitempty"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	TransportHost string `json:"transport_host"`
	Path          string `json:"path"`
	ServiceName   string `json:"service_name"`
	Security      string `json:"security"`
	SNI           string `json:"sni"`
	Flow          string `json:"flow"`
}

type ClientCapability struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}

type ClientSupport struct {
	GenericURI ClientCapability `json:"generic_uri"`
	XrayURI    ClientCapability `json:"xray_uri"`
	MihomoYAML ClientCapability `json:"mihomo_yaml"`
	MihomoURI  ClientCapability `json:"mihomo_uri"`
}

type Route struct {
	InboundID      int           `json:"inbound_id"`
	Name           string        `json:"name"`
	Protocol       string        `json:"protocol"`
	Network        string        `json:"network"`
	Origin         Endpoint      `json:"origin"`
	Public         Endpoint      `json:"public"`
	Conditions     []string      `json:"conditions"`
	ProtocolStatus string        `json:"protocol_status"`
	ClientSupport  ClientSupport `json:"client_support"`
}

// ParseOrigin excludes the subscription parser's generated TLS hostname. A listener
// or panel management address is never an inbound certificate name declaration.
func ParseOrigin(in xui.Inbound) xui.ParsedNode {
	n := xui.ParseInboundNode(in, nil, "", "", "", "")
	if n.Security != "reality" {
		var stream struct {
			TLS struct{ ServerName string } `json:"tlsSettings"`
		}
		_ = json.Unmarshal([]byte(in.StreamSettings), &stream)
		n.SNI = strings.TrimSpace(stream.TLS.ServerName)
	}
	return n
}

func directSNI(origin xui.ParsedNode, override, transportHost, publicHost, security string) string {
	if security != "tls" && security != "reality" {
		return ""
	}
	return firstNonEmpty(override, origin.SNI, dnsName(transportHost), dnsName(publicHost))
}

func dnsName(host string) string {
	host = strings.TrimSpace(host)
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	if net.ParseIP(host) != nil {
		return ""
	}
	return host
}

func flowIssue(origin, public xui.ParsedNode) string {
	if public.Flow == "" {
		return ""
	}
	if public.Flow != "xtls-rprx-vision" {
		return "不支持的 VLESS Flow，仅支持 xtls-rprx-vision"
	}
	if public.Protocol != "vless" || public.Network != "tcp" || (public.Security != "tls" && public.Security != "reality") ||
		(origin.Security != "tls" && origin.Security != "reality") {
		return "Vision 需要 VLESS RAW/TCP 且源站与对外入口使用 TLS 或 REALITY"
	}
	return ""
}

func effectiveIssue(origin, public xui.ParsedNode) string {
	if d, reason := distribution(public); d == "unsupported" {
		return reason
	}
	if issue := flowIssue(origin, public); issue != "" {
		return issue
	}
	if origin.Security == "reality" && public.Security != origin.Security {
		return "REALITY 入站不能覆盖为其他安全类型"
	}
	if public.Protocol == "trojan" && public.Security != "tls" {
		return "Trojan 对外入口需要 TLS"
	}
	if public.Network == "grpc" && strings.TrimSpace(public.GRPCServiceName) == "" {
		return "gRPC 对外入口需要 serviceName"
	}
	if public.Network == "ws" || public.Network == "xhttp" {
		path := endpoint(public).Path
		if !strings.HasPrefix(path, "/") || hasControlOrWhitespace(path) {
			return "生效的传输路径必须以 / 开头且不能包含空白字符"
		}
	}
	return ""
}

func clientSupport(n xui.ParsedNode, issue string) ClientSupport {
	generic := ClientCapability{Supported: issue == "", Reason: issue}
	mihomo := generic
	if generic.Supported && n.Network == "xhttp" && (n.Protocol == "vmess" || n.Protocol == "trojan") {
		mihomo = ClientCapability{Reason: fmt.Sprintf("Mihomo 不支持 %s 的 XHTTP 传输", n.Protocol)}
	}
	xray := generic
	if generic.Supported && n.Protocol == "vless" && n.Security == "none" {
		host := strings.Trim(n.Host, "[]")
		ip := net.ParseIP(host)
		if (ip == nil && isValidPublicDomain(host)) || (ip != nil && !ip.IsPrivate() && !ip.IsLoopback()) {
			xray = ClientCapability{Reason: "Xray 拒绝公开地址上的明文 VLESS；需选用兼容的客户端或配置实际 TLS/REALITY"}
		}
	}
	return ClientSupport{GenericURI: generic, XrayURI: xray, MihomoURI: mihomo, MihomoYAML: mihomo}
}

func endpoint(n xui.ParsedNode) Endpoint {
	e := Endpoint{Host: n.Host, Port: n.Port, Security: n.Security, Flow: n.Flow}
	if n.Security == "tls" || n.Security == "reality" {
		e.SNI = n.SNI
	}
	switch n.Network {
	case "ws":
		e.TransportHost, e.Path = n.WSHost, n.WSPath
	case "xhttp":
		e.TransportHost, e.Path, e.XHTTPMode = n.XHTTPHost, n.XHTTPPath, firstNonEmpty(n.XHTTPMode, "auto")
	case "grpc":
		e.TransportHost, e.ServiceName = n.GRPCAuthority, n.GRPCServiceName
	}
	return e
}

func originEndpoint(in xui.Inbound, n xui.ParsedNode) Endpoint {
	e := endpoint(n)
	e.Host = in.Listen
	return e
}

func mappingConditions(network string, origin, public Endpoint) []string {
	conditions := []string{}
	label := func(e Endpoint) string {
		host := e.Host
		if host == "" {
			host = "*"
		}
		if e.Port == 0 && (strings.HasPrefix(host, "/") || strings.HasPrefix(host, "@")) {
			return host
		}
		return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(e.Port))
	}
	loopback := net.ParseIP(strings.Trim(origin.Host, "[]")).IsLoopback() || strings.EqualFold(origin.Host, "localhost")
	if loopback || origin.Port != public.Port || network == "ws" || network == "grpc" || network == "xhttp" {
		conditions = append(conditions, fmt.Sprintf("核对 %s 是否能到达源站 %s；使用前置时需转发到实际监听地址和端口。", label(public), label(origin)))
	}
	if public.Path != "" {
		if origin.Path != public.Path {
			conditions = append(conditions, fmt.Sprintf("前置需将外部路径 %s 重写至源站路径 %s。", public.Path, origin.Path))
		} else {
			conditions = append(conditions, fmt.Sprintf("核对 Host %s 和路径 %s 命中此入站。", firstNonEmpty(public.TransportHost, "（客户端默认）"), public.Path))
		}
	}
	if public.ServiceName != "" {
		if origin.ServiceName != public.ServiceName {
			conditions = append(conditions, fmt.Sprintf("前置需将 gRPC serviceName %q 转发到源站 %q。", public.ServiceName, origin.ServiceName))
		} else {
			conditions = append(conditions, fmt.Sprintf("核对 HTTP/2 前置或直连入口路由到 gRPC 服务 %s。", public.ServiceName))
		}
	}
	if origin.TransportHost != "" && public.TransportHost != "" && !strings.EqualFold(public.TransportHost, origin.TransportHost) {
		conditions = append(conditions, fmt.Sprintf("核对前置是否按 %s 接收请求，并按源站要求转发 Host/authority %s。", public.TransportHost, origin.TransportHost))
	}
	if public.Security == "tls" && public.SNI != "" {
		conditions = append(conditions, fmt.Sprintf("对外 TLS 证书需覆盖 %s。", public.SNI))
	}
	if public.Security != origin.Security {
		conditions = append(conditions, fmt.Sprintf("前置对外使用 %s，回源连接需使用 %s。", public.Security, origin.Security))
	}
	if public.Flow != "" {
		conditions = append(conditions, "核对实际服务端成员的 Flow 与下发值一致；Vision 需要端到端兼容的安全传输。")
	}
	return conditions
}

// DescribeRoute renders the binding with the same upstream parser as a subscription.
// Endpoint-level evidence cannot establish a client's end-to-end protocol status.
func DescribeRoute(in xui.Inbound, binding model.PlanInboundBinding, settings model.SiteSettings) Route {
	origin := ParseOrigin(in)
	n := xui.ParseInboundNode(in, &binding, settings.DefaultPublicHost, settings.XUI.BaseURL, "", "")
	return describeEffectiveRoute(in, origin, n)
}

func describeEffectiveRoute(in xui.Inbound, origin, n xui.ParsedNode) Route {
	o, p := originEndpoint(in, origin), endpoint(n)

	return Route{InboundID: in.ID, Name: n.Name, Protocol: n.Protocol, Network: n.Network, Origin: o, Public: p, Conditions: mappingConditions(n.Network, o, p), ProtocolStatus: model.ProtocolPending, ClientSupport: clientSupport(n, effectiveIssue(origin, n))}
}

// BindingIssue checks existing-format overrides without normalizing or persisting
// a legacy row. Legitimate edge TLS termination and path rewriting remain possible.
func BindingIssue(in xui.Inbound, binding model.PlanInboundBinding, settings model.SiteSettings) string {
	n := xui.ParseInboundNode(in, &binding, settings.DefaultPublicHost, settings.XUI.BaseURL, "", "")
	if n.Security == "reality" && binding.SNI != "" && !matchesRealityServerName(binding.SNI, n.RealityServerNames) {
		return "REALITY 覆盖 SNI 必须位于入站 serverNames 允许列表中"
	}
	return effectiveIssue(ParseOrigin(in), n)
}

// MemberTargetCounts evaluates the actual account-specific parsed nodes. No
// network probe or client credential is needed by the resulting dashboard DTO.
func MemberTargetCounts(bindings []model.PlanInboundBinding, inbounds []xui.Inbound, settings model.SiteSettings, member model.User) map[string]int {
	counts := map[string]int{"generic_uri": 0, "xray_uri": 0, "mihomo_yaml": 0, "mihomo_uri": 0}
	byID := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		byID[in.ID] = in
	}
	for _, b := range bindings {
		in, ok := byID[b.InboundID]
		if !ok {
			return nil
		} // A stored binding alone cannot establish format capability.
		n := xui.ParseInboundNode(in, &b, settings.DefaultPublicHost, settings.XUI.BaseURL, member.ClientUUID, member.XUIEmail)
		c := clientSupport(n, effectiveIssue(ParseOrigin(in), n))
		if c.GenericURI.Supported {
			counts["generic_uri"]++
		}
		if c.XrayURI.Supported {
			counts["xray_uri"]++
		}
		if c.MihomoYAML.Supported {
			counts["mihomo_yaml"]++
		}
		if c.MihomoURI.Supported {
			counts["mihomo_uri"]++
		}
	}
	return counts
}
