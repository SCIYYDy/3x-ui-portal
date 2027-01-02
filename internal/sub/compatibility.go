package sub

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// Targets describe export profiles. GenericURI describes the share format,
// not the capabilities of an unidentified app downloading that format.
const (
	TargetGenericURI    = "generic-uri"
	TargetXray          = "xray"
	TargetMihomo        = "mihomo"
	targetClassicClash  = "classic-clash"
	targetUnverifiedApp = "unverified-app"
)

var ErrNoCompatibleNodes = errors.New("当前订阅没有适用于所选目标的节点")

// ExportTarget selects the node profile independently of the requested encoding.
// In particular, a Mihomo provider can fetch format=v2ray from the same URL.
func ExportTarget(queryFormat, userAgent string) string {
	switch strings.ToLower(strings.TrimSpace(queryFormat)) {
	case "xray":
		return TargetXray
	case "mihomo-uri":
		return TargetMihomo
	}
	ua := strings.ToLower(userAgent)
	switch {
	case strings.Contains(ua, "mihomo"), strings.Contains(ua, "clash.meta"), strings.Contains(ua, "clashmeta"),
		strings.Contains(ua, "clash-verge"), strings.Contains(ua, "clash verge"),
		strings.Contains(ua, "flclash"), strings.Contains(ua, "clashmi"):
		return TargetMihomo
	case ua == "clash", strings.HasPrefix(ua, "clash/"):
		return targetClassicClash
	case strings.Contains(ua, "stash"), strings.Contains(ua, "shadowrocket"),
		strings.Contains(ua, "sing-box"), strings.Contains(ua, "hiddify"),
		strings.Contains(ua, "clash"), strings.Contains(ua, "verge"):
		return targetUnverifiedApp
	case DetectFormat(queryFormat, userAgent) == FormatClash:
		return TargetMihomo // the requested YAML dialect, even for manual downloads
	case ua == "xray", strings.HasPrefix(ua, "xray/"), strings.HasPrefix(ua, "xray-core/"):
		return TargetXray
	case strings.EqualFold(strings.TrimSpace(queryFormat), "shadowrocket"):
		return targetUnverifiedApp
	default:
		return TargetGenericURI
	}
}

// ExportIssue checks the effective public binding. This deliberately does not
// predict front-end routing or whether the member can reach the endpoint.
func ExportIssue(n xui.ParsedNode, target string) string {
	switch target {
	case TargetGenericURI, TargetXray, TargetMihomo, targetClassicClash, targetUnverifiedApp:
	default:
		return "客户端能力未经验证"
	}
	if n.SubscriptionIssue != "" {
		return n.SubscriptionIssue
	}
	if n.RequiresVLESSEncryption {
		return "当前订阅仅支持 VLESS encryption=none"
	}
	switch n.Security {
	case "none", "tls", "reality":
	default:
		return "订阅不支持该传输安全类型"
	}
	switch n.Protocol {
	case "vless":
		if target == TargetXray && n.Security == "none" && !xrayPrivateEndpoint(n.Host) {
			return "Xray 26.12.22 不接受公网地址上的明文 VLESS"
		}
	case "vmess":
	case "trojan":
		if n.Security != "tls" {
			return "Trojan 订阅需要对外 TLS"
		}
	case "shadowsocks", "ss":
		if n.Security != "none" || n.Network != "tcp" {
			return "Shadowsocks 订阅仅支持原生 TCP"
		}
		switch canonicalSSMethod(n.SSMethod) {
		case "aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305":
		default:
			return "订阅需要已支持的经典 Shadowsocks AEAD 方法"
		}
	default:
		return "订阅不支持该协议"
	}
	if n.Security == "reality" {
		if n.Protocol != "vless" || n.Network == "ws" {
			return "REALITY 订阅仅支持 VLESS RAW、gRPC、XHTTP"
		}
		if n.SNI == "" || n.RealityPubKey == "" || (n.RealityShort == "" && len(n.RealityShortIDs) == 0) {
			return "REALITY 订阅需要 SNI、publicKey 和 shortIds"
		}
	}
	if n.Flow != "" && (n.Flow != "xtls-rprx-vision" || n.Protocol != "vless" || n.Network != "tcp" || n.Security == "none") {
		return "当前 Flow 仅支持 VLESS RAW + TLS/REALITY 的 xtls-rprx-vision"
	}
	if n.Network == "ws" || n.Network == "xhttp" {
		path := n.WSPath
		if n.Network == "xhttp" {
			path = n.XHTTPPath
		}
		if path != "" && (!strings.HasPrefix(path, "/") || strings.IndexFunc(path, func(r rune) bool { return r <= 0x20 || r == 0x7f }) >= 0) {
			return "生效的传输路径必须以 / 开头且不能包含空白字符"
		}
	}
	switch n.Network {
	case "tcp":
	case "ws":
		if n.Security == "tls" && len(n.ALPN) > 0 && !slices.Contains(n.ALPN, "http/1.1") {
			return "WebSocket TLS 需要 http/1.1"
		}
	case "grpc":
		if n.GRPCServiceName == "" {
			return "gRPC 订阅缺少 serviceName"
		}
		if n.Security == "tls" && len(n.ALPN) > 0 && !slices.Contains(n.ALPN, "h2") {
			return "gRPC TLS 需要 h2"
		}
		if target == TargetMihomo && n.GRPCAuthority != "" {
			authority := n.SNI
			if authority == "" || n.Security == "none" {
				authority = n.Host
			}
			if !strings.EqualFold(authority, n.GRPCAuthority) {
				return "Mihomo gRPC 无法导出独立 authority"
			}
		}
	case "xhttp":
		switch n.XHTTPMode {
		case "", "auto", "packet-up", "stream-up", "stream-one":
		default:
			return "未知 XHTTP mode"
		}
		if target == TargetMihomo && n.Protocol != "vless" {
			return "Mihomo 不支持 " + strings.ToUpper(n.Protocol) + " 的 XHTTP 传输"
		}
		if n.Protocol == "vmess" && n.XHTTPMode != "" && n.XHTTPMode != "auto" {
			return "VMess URI 无法导出非默认 XHTTP mode"
		}
	default:
		return "订阅不支持该传输"
	}
	if target == targetClassicClash && n.Protocol == "vless" {
		return "此组合需要支持该协议和传输的内核"
	}
	if (target == targetClassicClash || target == targetUnverifiedApp) && n.Network == "xhttp" {
		return "此客户端的 XHTTP 能力未经验证"
	}
	return ""
}

// The Xray client checks the configured address before DNS. Its private
// endpoint exception includes local-use domain suffixes and single-label names.
func xrayPrivateEndpoint(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		addr = addr.Unmap()
		return addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast()
	}
	if host == "" || strings.ContainsAny(host, ":/") {
		return false
	}
	if !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".local", ".localhost", ".localdomain", ".lan", ".internal", ".test", ".example", ".invalid", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return host == "home.arpa"
}

func canonicalSSMethod(method string) string {
	if method == "chacha20-poly1305" {
		return "chacha20-ietf-poly1305"
	}
	return method
}

// RenderSubscription filters once, before generating either nodes or groups.
// An empty assignment retains the existing empty-profile behavior. A populated
// assignment with no matching node must not silently turn into direct traffic.
func RenderSubscription(nodes []xui.ParsedNode, format, target string, opts ClashOptions) (body string, skipped int, err error) {
	accepted := make([]xui.ParsedNode, 0, len(nodes))
	var firstIssue string
	for _, n := range nodes {
		issue := ExportIssue(n, target)
		if issue == "" && format == FormatClash && target != TargetMihomo {
			issue = ExportIssue(n, TargetMihomo)
		}
		if issue != "" {
			if firstIssue == "" {
				firstIssue = issue
			}
			skipped++
			continue
		}
		accepted = append(accepted, n)
	}
	if skipped > 0 && len(accepted) == 0 {
		return "", skipped, fmt.Errorf("%w（%s）：%s", ErrNoCompatibleNodes, target, firstIssue)
	}
	if format == FormatClash {
		body, err = renderClashYAML(accepted, opts)
	} else {
		body, err = renderV2RayBase64(accepted)
	}
	return body, skipped, err
}
