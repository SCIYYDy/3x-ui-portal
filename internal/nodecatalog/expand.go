package nodecatalog

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// NodeView matches the GET /api/admin/node-catalog nodes[] contract (plus non-breaking metadata).
type NodeView struct {
	InboundID int                         `json:"inbound_id"`
	Name      string                      `json:"name"`
	Mode      string                      `json:"mode"` // "direct" | "cf_domain" | "cf_pool" | "unconfigured"
	Host      string                      `json:"host"`
	Port      int                         `json:"port"`
	Enabled   bool                        `json:"enabled"`
	Ready     bool                        `json:"ready"`
	Reason    string                      `json:"reason"`
	NodeCount int                         `json:"node_count"`
	Bindings  []model.PlanInboundBinding  `json:"bindings"`
	Protocol  string                      `json:"protocol,omitempty"`
	Network   string                      `json:"network,omitempty"`
	Security  string                      `json:"security,omitempty"`
	Overrides *model.NodeCatalogOverrides `json:"overrides,omitempty"`
	RefCount  int                         `json:"ref_count"`
}

// PoolView matches the GET /api/admin/node-catalog pool contract (plus non-breaking breakdown fields).
type PoolView struct {
	Addresses         []string `json:"addresses"`
	SourceURL         string   `json:"source_url"`
	AutoRefresh       bool     `json:"auto_refresh"`
	IntervalHours     int      `json:"interval_hours"`
	LastSuccessAt     string   `json:"last_success_at,omitempty"`
	LastError         string   `json:"last_error,omitempty"`
	RefCount          int      `json:"ref_count"`
	ManualAddresses   []string `json:"manual_addresses"`
	SourceAddresses   []string `json:"source_addresses"`
	PlanRefCount      int      `json:"plan_ref_count"`
	ProjectionPending bool     `json:"projection_pending,omitempty"`
	ProjectionError   string   `json:"projection_error,omitempty"`
}

// CatalogSnapshot is the full GET /api/admin/node-catalog response payload.
type CatalogSnapshot struct {
	Nodes []NodeView `json:"nodes"`
	Pool  PoolView   `json:"pool"`
}

func defaultInboundDisplayName(in xui.Inbound) string {
	if s := strings.TrimSpace(in.Remark); s != "" {
		return s
	}
	if s := strings.TrimSpace(in.Tag); s != "" {
		return s
	}
	return fmt.Sprintf("Inbound #%d", in.ID)
}

func supportsCFMode(parsed xui.ParsedNode) (bool, string) {
	if parsed.Security == "reality" {
		return false, "REALITY 入站仅支持直连模式，禁止配置为 CF 域名或 CF 地址池"
	}
	if parsed.Protocol == "shadowsocks" || parsed.Protocol == "ss" {
		return false, "Shadowsocks 入站不支持 CF 代理模式，请使用直连模式"
	}
	switch parsed.Network {
	case "ws", "grpc", "xhttp":
		return true, ""
	default:
		return false, fmt.Sprintf("传输方式 %s 不支持 CF 代理模式（仅 ws/grpc/xhttp 支持 CF），请使用直连模式", parsed.Network)
	}
}

func validateOverrideText(val, label string) (string, error) {
	s := strings.TrimSpace(val)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", fmt.Errorf("%s不能包含换行或非法控制字符", label)
	}
	return s, nil
}

// ValidateAndNormalizeEntry validates a NodeCatalogEntry against the backing 3x-ui inbound's
// real capabilities (protocol, network, security, port, path, SNI, Host, gRPC, XHTTP, REALITY, Flow).
func ValidateAndNormalizeEntry(in xui.Inbound, entry model.NodeCatalogEntry) (model.NodeCatalogEntry, error) {
	parsed := xui.ParseInboundNode(in, nil, "", "", "", "")

	mode := strings.ToLower(strings.TrimSpace(entry.Mode))
	switch mode {
	case model.NodeModeDirect, model.NodeModeCFDomain, model.NodeModeCFPool:
	default:
		return model.NodeCatalogEntry{}, errors.New("节点模式仅支持 direct、cf_domain、cf_pool 或 unconfigured")
	}

	name, err := validateOverrideText(entry.Name, "节点名称")
	if err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if name == "" {
		name = defaultInboundDisplayName(in)
	}

	if entry.Port < 0 || entry.Port > 65535 {
		return model.NodeCatalogEntry{}, errors.New("对外端口必须在 0-65535 之间")
	}

	ov := model.NodeCatalogOverrides{}
	if ov.SNI, err = validateOverrideText(entry.Overrides.SNI, "SNI"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if ov.WSHost, err = validateOverrideText(entry.Overrides.WSHost, "WS/XHTTP Host"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if ov.WSPath, err = validateOverrideText(entry.Overrides.WSPath, "WS/XHTTP Path"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if ov.XHTTPHost, err = validateOverrideText(entry.Overrides.XHTTPHost, "XHTTP Host"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if ov.XHTTPPath, err = validateOverrideText(entry.Overrides.XHTTPPath, "XHTTP Path"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if ov.Flow, err = validateOverrideText(entry.Overrides.Flow, "Flow"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if ov.TLSOverride, err = validateOverrideText(entry.Overrides.TLSOverride, "TLS 覆盖"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	ov.TLSOverride = strings.ToLower(ov.TLSOverride)
	if ov.TLSOverride != "" && ov.TLSOverride != "tls" && ov.TLSOverride != "none" {
		return model.NodeCatalogEntry{}, errors.New("TLS 覆盖仅支持留空、tls 或 none")
	}
	if ov.GRPCUserAgent, err = validateOverrideText(entry.Overrides.GRPCUserAgent, "gRPC User-Agent"); err != nil {
		return model.NodeCatalogEntry{}, err
	}
	if ov.GRPCServiceName, err = validateOverrideText(entry.Overrides.GRPCServiceName, "gRPC ServiceName"); err != nil {
		return model.NodeCatalogEntry{}, err
	}

	// Normalize mode-specific host & port and verify protocol/security compatibility.
	var cleanHost string
	effectivePort := entry.Port

	switch mode {
	case model.NodeModeCFDomain, model.NodeModeCFPool:
		if ok, reason := supportsCFMode(parsed); !ok {
			return model.NodeCatalogEntry{}, errors.New(reason)
		}
		cleanHost, err = ValidateDomainHost(entry.Host, "CF 业务域名")
		if err != nil {
			return model.NodeCatalogEntry{}, err
		}
		if effectivePort == 0 {
			effectivePort = 443
		}
	case model.NodeModeDirect:
		cleanHost, err = ValidateDirectHost(entry.Host)
		if err != nil {
			return model.NodeCatalogEntry{}, err
		}
		if effectivePort == 0 {
			effectivePort = in.Port
		}
		if effectivePort < 1 || effectivePort > 65535 {
			return model.NodeCatalogEntry{}, errors.New("直连入站缺少有效端口")
		}
		if parsed.Security == "reality" && ov.TLSOverride != "" {
			return model.NodeCatalogEntry{}, errors.New("REALITY 入站禁止设置 TLS 覆盖，必须保持跟随入站 REALITY 配置")
		}
	}

	// Validate SNI override if explicitly specified.
	if ov.SNI != "" {
		cleanSNI, sniErr := ValidateDomainHost(ov.SNI, "SNI")
		if sniErr != nil {
			return model.NodeCatalogEntry{}, sniErr
		}
		ov.SNI = cleanSNI
	}

	// Validate transport-specific capability overrides.
	switch parsed.Network {
	case "grpc":
		if ov.WSHost != "" || ov.WSPath != "" || ov.XHTTPHost != "" || ov.XHTTPPath != "" {
			return model.NodeCatalogEntry{}, errors.New("gRPC 入站不支持 WS/XHTTP 路径或 Host 覆盖")
		}
		if ov.Flow != "" {
			return model.NodeCatalogEntry{}, errors.New("gRPC 传输入站不支持 Flow 参数")
		}
		effectiveServiceName := ov.GRPCServiceName
		if effectiveServiceName == "" {
			effectiveServiceName = strings.TrimSpace(parsed.GRPCServiceName)
		}
		if effectiveServiceName == "" {
			return model.NodeCatalogEntry{}, errors.New("gRPC 入站缺少 serviceName，请在 3x-ui 入站或覆盖配置中填写")
		}
	case "ws":
		if ov.GRPCServiceName != "" || ov.GRPCUserAgent != "" {
			return model.NodeCatalogEntry{}, errors.New("WS 入站不支持 gRPC 参数覆盖")
		}
		if ov.XHTTPHost != "" || ov.XHTTPPath != "" {
			return model.NodeCatalogEntry{}, errors.New("WS 入站不支持 XHTTP 专用覆盖字段")
		}
		if ov.Flow != "" {
			return model.NodeCatalogEntry{}, errors.New("WS 传输入站不支持 Flow 参数")
		}
		if ov.WSPath != "" {
			if !strings.HasPrefix(ov.WSPath, "/") || hasControlOrWhitespace(ov.WSPath) {
				return model.NodeCatalogEntry{}, errors.New("WS 路径必须以 / 开头且不能包含空白字符")
			}
		}
		if ov.WSHost != "" {
			cleanWSHost, hostErr := ValidateDomainHost(ov.WSHost, "WS Host")
			if hostErr != nil {
				return model.NodeCatalogEntry{}, hostErr
			}
			ov.WSHost = cleanWSHost
		}
	case "xhttp":
		if ov.GRPCServiceName != "" || ov.GRPCUserAgent != "" {
			return model.NodeCatalogEntry{}, errors.New("XHTTP 入站不支持 gRPC 参数覆盖")
		}
		if ov.Flow != "" {
			return model.NodeCatalogEntry{}, errors.New("XHTTP 传输入站不支持 Flow 参数")
		}
		// Unify xhttp_host/xhttp_path aliases with PlanInboundBinding's ws_host/ws_path fields.
		if ov.XHTTPHost != "" && ov.WSHost != "" && !strings.EqualFold(ov.XHTTPHost, ov.WSHost) {
			return model.NodeCatalogEntry{}, errors.New("XHTTP 入站请勿同时提供不一致的 ws_host 与 xhttp_host")
		}
		if ov.XHTTPPath != "" && ov.WSPath != "" && ov.XHTTPPath != ov.WSPath {
			return model.NodeCatalogEntry{}, errors.New("XHTTP 入站请勿同时提供不一致的 ws_path 与 xhttp_path")
		}
		if ov.WSHost == "" && ov.XHTTPHost != "" {
			ov.WSHost = ov.XHTTPHost
		}
		if ov.WSPath == "" && ov.XHTTPPath != "" {
			ov.WSPath = ov.XHTTPPath
		}
		ov.XHTTPHost = ""
		ov.XHTTPPath = ""
		if ov.WSPath != "" {
			if !strings.HasPrefix(ov.WSPath, "/") || hasControlOrWhitespace(ov.WSPath) {
				return model.NodeCatalogEntry{}, errors.New("XHTTP 路径必须以 / 开头且不能包含空白字符")
			}
		}
		if ov.WSHost != "" {
			cleanXH, hostErr := ValidateDomainHost(ov.WSHost, "XHTTP Host")
			if hostErr != nil {
				return model.NodeCatalogEntry{}, hostErr
			}
			ov.WSHost = cleanXH
		}
	case "tcp":
		if ov.WSHost != "" || ov.WSPath != "" || ov.XHTTPHost != "" || ov.XHTTPPath != "" ||
			ov.GRPCServiceName != "" || ov.GRPCUserAgent != "" {
			return model.NodeCatalogEntry{}, errors.New("TCP 入站不支持 WS/XHTTP/gRPC 传输覆盖参数")
		}
		if ov.Flow != "" {
			if parsed.Protocol != "vless" {
				return model.NodeCatalogEntry{}, errors.New("仅 VLESS TCP 入站支持 Flow 参数")
			}
			if hasControlOrWhitespace(ov.Flow) {
				return model.NodeCatalogEntry{}, errors.New("Flow 参数格式无效")
			}
		}
	default:
		if ov.Flow != "" {
			return model.NodeCatalogEntry{}, errors.New("当前传输方式不支持 Flow 参数")
		}
	}

	// REALITY must have a valid SNI (inherited from serverNames or explicit override within serverNames).
	if parsed.Security == "reality" {
		effectiveSNI := ov.SNI
		if effectiveSNI == "" {
			effectiveSNI = strings.TrimSpace(parsed.SNI)
		}
		if effectiveSNI == "" {
			return model.NodeCatalogEntry{}, errors.New("REALITY 入站缺少 serverNames/SNI")
		}
		if ov.SNI != "" && len(parsed.RealityServerNames) > 0 && !matchesRealityServerName(ov.SNI, parsed.RealityServerNames) {
			return model.NodeCatalogEntry{}, errors.New("REALITY 覆盖 SNI 必须位于入站 serverNames 允许列表中")
		}
	}

	// Validate effective TLS SNI on direct TLS override against a bare IP without SNI.
	if mode == model.NodeModeDirect && ov.TLSOverride == "tls" {
		effectiveSNI := ov.SNI
		if effectiveSNI == "" {
			effectiveSNI = strings.TrimSpace(parsed.SNI)
		}
		if effectiveSNI == "" {
			if parsed.Network == "ws" {
				effectiveSNI = firstNonEmpty(ov.WSHost, parsed.WSHost)
			} else if parsed.Network == "xhttp" {
				effectiveSNI = firstNonEmpty(ov.WSHost, parsed.XHTTPHost)
			}
		}
		if effectiveSNI == "" && net.ParseIP(cleanHost) != nil {
			return model.NodeCatalogEntry{}, errors.New("直连模式使用裸 IP 并强制开启 TLS 时必须填写 SNI 域名")
		}
	}

	out := model.NodeCatalogEntry{
		InboundID:      in.ID,
		Name:           name,
		Mode:           mode,
		Host:           cleanHost,
		Port:           effectivePort,
		Overrides:      ov,
		AddressRemarks: copyStringMap(entry.AddressRemarks),
		UpdatedAt:      entry.UpdatedAt,
	}
	return out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func matchesRealityServerName(sni string, allowed []string) bool {
	target := strings.ToLower(strings.TrimSpace(sni))
	for _, cand := range allowed {
		c := strings.ToLower(strings.TrimSpace(cand))
		if c == "" {
			continue
		}
		if c == target {
			return true
		}
		if strings.HasPrefix(c, "*.") && strings.HasSuffix(target, c[1:]) && len(target) > len(c)-1 {
			return true
		}
	}
	return false
}

func copyStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// buildBindingsForValidatedEntry expands a validated entry into authoritative PlanInboundBinding rows.
func buildBindingsForValidatedEntry(in xui.Inbound, entry model.NodeCatalogEntry, pool model.CFPool) ([]model.PlanInboundBinding, string) {
	parsed := xui.ParseInboundNode(in, nil, "", "", "", "")
	ov := entry.Overrides

	// Effective transport fields inherited from inbound + overrides.
	var wsHost, wsPath, grpcServiceName, grpcUserAgent, flow string
	switch parsed.Network {
	case "ws":
		wsPath = firstNonEmpty(ov.WSPath, parsed.WSPath, "/")
		if entry.Mode == model.NodeModeCFDomain || entry.Mode == model.NodeModeCFPool {
			wsHost = firstNonEmpty(ov.WSHost, parsed.WSHost, entry.Host)
		} else {
			wsHost = firstNonEmpty(ov.WSHost, parsed.WSHost)
		}
	case "xhttp":
		wsPath = firstNonEmpty(ov.WSPath, ov.XHTTPPath, parsed.XHTTPPath, "/")
		if entry.Mode == model.NodeModeCFDomain || entry.Mode == model.NodeModeCFPool {
			wsHost = firstNonEmpty(ov.WSHost, ov.XHTTPHost, parsed.XHTTPHost, entry.Host)
		} else {
			wsHost = firstNonEmpty(ov.WSHost, ov.XHTTPHost, parsed.XHTTPHost)
		}
	case "grpc":
		grpcServiceName = firstNonEmpty(ov.GRPCServiceName, parsed.GRPCServiceName)
		grpcUserAgent = strings.TrimSpace(ov.GRPCUserAgent)
	case "tcp":
		if parsed.Protocol == "vless" {
			flow = strings.TrimSpace(ov.Flow)
		}
	}

	switch entry.Mode {
	case model.NodeModeDirect:
		tlsOverride := ov.TLSOverride
		if parsed.Security == "reality" {
			tlsOverride = "" // Strictly never apply CF/TLS override onto REALITY
		}
		effectiveSecurity := parsed.Security
		if tlsOverride == "tls" {
			effectiveSecurity = "tls"
		} else if tlsOverride == "none" {
			effectiveSecurity = "none"
		}
		sni := strings.TrimSpace(ov.SNI)
		if sni == "" {
			sni = strings.TrimSpace(parsed.SNI)
		}
		if sni == "" && effectiveSecurity == "tls" {
			if wsHost != "" {
				sni = wsHost
			} else if net.ParseIP(entry.Host) == nil {
				sni = entry.Host
			}
		}
		b := model.PlanInboundBinding{
			InboundID:       in.ID,
			Remark:          entry.Name,
			PublicHost:      entry.Host,
			PublicPort:      entry.Port,
			SNI:             sni,
			WSHost:          wsHost,
			WSPath:          wsPath,
			Flow:            flow,
			TLSOverride:     tlsOverride,
			GRPCUserAgent:   grpcUserAgent,
			GRPCServiceName: grpcServiceName,
		}
		return []model.PlanInboundBinding{b}, ""

	case model.NodeModeCFDomain:
		tlsOverride := ov.TLSOverride
		if tlsOverride == "" {
			tlsOverride = "tls"
		}
		sni := ""
		if tlsOverride == "tls" {
			sni = firstNonEmpty(ov.SNI, entry.Host)
		}
		b := model.PlanInboundBinding{
			InboundID:       in.ID,
			Remark:          entry.Name,
			PublicHost:      entry.Host,
			PublicPort:      entry.Port,
			SNI:             sni,
			WSHost:          wsHost,
			WSPath:          wsPath,
			TLSOverride:     tlsOverride,
			GRPCUserAgent:   grpcUserAgent,
			GRPCServiceName: grpcServiceName,
		}
		return []model.PlanInboundBinding{b}, ""

	case model.NodeModeCFPool:
		addrs := pool.EffectiveAddresses()
		if len(addrs) == 0 {
			return []model.PlanInboundBinding{}, "CF 地址池为空，请先添加优选地址"
		}
		tlsOverride := ov.TLSOverride
		if tlsOverride == "" {
			tlsOverride = "tls"
		}
		sni := ""
		if tlsOverride == "tls" {
			// Always handshake with business domain (or explicit SNI override), never bare pool IP.
			sni = firstNonEmpty(ov.SNI, entry.Host)
		}
		bindings := make([]model.PlanInboundBinding, 0, len(addrs))
		usedRemarks := make(map[string]struct{}, len(addrs))

		lookupRemark := func(addr string, idx int) string {
			if len(entry.AddressRemarks) > 0 {
				if custom := strings.TrimSpace(entry.AddressRemarks[addr]); custom != "" {
					if _, dup := usedRemarks[custom]; !dup {
						usedRemarks[custom] = struct{}{}
						return custom
					}
				}
				if custom := strings.TrimSpace(entry.AddressRemarks[strings.ToLower(addr)]); custom != "" {
					if _, dup := usedRemarks[custom]; !dup {
						usedRemarks[custom] = struct{}{}
						return custom
					}
				}
			}
			base := entry.Name
			if len(addrs) == 1 {
				if _, dup := usedRemarks[base]; !dup {
					usedRemarks[base] = struct{}{}
					return base
				}
			}
			for n := idx + 1; ; n++ {
				cand := fmt.Sprintf("%s-%02d", base, n)
				if _, dup := usedRemarks[cand]; !dup {
					usedRemarks[cand] = struct{}{}
					return cand
				}
			}
		}

		for i, addr := range addrs {
			bindings = append(bindings, model.PlanInboundBinding{
				InboundID:       in.ID,
				Remark:          lookupRemark(addr, i),
				PublicHost:      addr,
				PublicPort:      entry.Port,
				SNI:             sni,
				WSHost:          wsHost,
				WSPath:          wsPath,
				TLSOverride:     tlsOverride,
				GRPCUserAgent:   grpcUserAgent,
				GRPCServiceName: grpcServiceName,
			})
		}
		return bindings, ""

	default:
		return []model.PlanInboundBinding{}, "尚未配置对外访问方式"
	}
}

// EvaluateNode computes the complete admin status and expanded bindings for a single inbound.
func EvaluateNode(in *xui.Inbound, entry *model.NodeCatalogEntry, pool model.CFPool, refCount int) NodeView {
	if in == nil {
		id := 0
		name := ""
		mode := model.NodeModeUnconfigured
		host := ""
		port := 0
		var ov *model.NodeCatalogOverrides
		if entry != nil {
			id = entry.InboundID
			name = entry.Name
			if entry.Mode != "" {
				mode = entry.Mode
			}
			host = entry.Host
			port = entry.Port
			if !entry.Overrides.IsEmpty() {
				cp := entry.Overrides
				ov = &cp
			}
		}
		if name == "" && id > 0 {
			name = fmt.Sprintf("Inbound #%d", id)
		}
		return NodeView{
			InboundID: id,
			Name:      name,
			Mode:      mode,
			Host:      host,
			Port:      port,
			Enabled:   false,
			Ready:     false,
			Reason:    "3x-ui 入站已删除或不存在",
			NodeCount: 0,
			Bindings:  []model.PlanInboundBinding{},
			Overrides: ov,
			RefCount:  refCount,
		}
	}

	parsed := xui.ParseInboundNode(*in, nil, "", "", "", "")
	if entry == nil || strings.TrimSpace(entry.Mode) == "" || entry.Mode == model.NodeModeUnconfigured {
		reason := "尚未配置对外访问方式"
		if !in.Enable {
			reason = "3x-ui 入站已禁用且尚未配置对外访问方式"
		}
		return NodeView{
			InboundID: in.ID,
			Name:      defaultInboundDisplayName(*in),
			Mode:      model.NodeModeUnconfigured,
			Host:      "",
			Port:      in.Port,
			Enabled:   in.Enable,
			Ready:     false,
			Reason:    reason,
			NodeCount: 0,
			Bindings:  []model.PlanInboundBinding{},
			Protocol:  parsed.Protocol,
			Network:   parsed.Network,
			Security:  parsed.Security,
			RefCount:  refCount,
		}
	}

	var ovPtr *model.NodeCatalogOverrides
	if !entry.Overrides.IsEmpty() {
		cp := entry.Overrides
		ovPtr = &cp
	}

	if !in.Enable {
		displayName := strings.TrimSpace(entry.Name)
		if displayName == "" {
			displayName = defaultInboundDisplayName(*in)
		}
		displayPort := entry.Port
		if displayPort == 0 {
			if entry.Mode == model.NodeModeDirect {
				displayPort = in.Port
			} else {
				displayPort = 443
			}
		}
		return NodeView{
			InboundID: in.ID,
			Name:      displayName,
			Mode:      entry.Mode,
			Host:      entry.Host,
			Port:      displayPort,
			Enabled:   false,
			Ready:     false,
			Reason:    "3x-ui 入站已禁用",
			NodeCount: 0,
			Bindings:  []model.PlanInboundBinding{},
			Protocol:  parsed.Protocol,
			Network:   parsed.Network,
			Security:  parsed.Security,
			Overrides: ovPtr,
			RefCount:  refCount,
		}
	}

	normalized, err := ValidateAndNormalizeEntry(*in, *entry)
	if err != nil {
		displayName := strings.TrimSpace(entry.Name)
		if displayName == "" {
			displayName = defaultInboundDisplayName(*in)
		}
		return NodeView{
			InboundID: in.ID,
			Name:      displayName,
			Mode:      entry.Mode,
			Host:      entry.Host,
			Port:      entry.Port,
			Enabled:   true,
			Ready:     false,
			Reason:    err.Error(),
			NodeCount: 0,
			Bindings:  []model.PlanInboundBinding{},
			Protocol:  parsed.Protocol,
			Network:   parsed.Network,
			Security:  parsed.Security,
			Overrides: ovPtr,
			RefCount:  refCount,
		}
	}

	bindings, unreadyReason := buildBindingsForValidatedEntry(*in, normalized, pool)
	if !normalized.Overrides.IsEmpty() {
		cp := normalized.Overrides
		ovPtr = &cp
	} else {
		ovPtr = nil
	}
	if unreadyReason != "" {
		return NodeView{
			InboundID: in.ID,
			Name:      normalized.Name,
			Mode:      normalized.Mode,
			Host:      normalized.Host,
			Port:      normalized.Port,
			Enabled:   true,
			Ready:     false,
			Reason:    unreadyReason,
			NodeCount: 0,
			Bindings:  []model.PlanInboundBinding{},
			Protocol:  parsed.Protocol,
			Network:   parsed.Network,
			Security:  parsed.Security,
			Overrides: ovPtr,
			RefCount:  refCount,
		}
	}

	return NodeView{
		InboundID: in.ID,
		Name:      normalized.Name,
		Mode:      normalized.Mode,
		Host:      normalized.Host,
		Port:      normalized.Port,
		Enabled:   true,
		Ready:     true,
		Reason:    "",
		NodeCount: len(bindings),
		Bindings:  bindings,
		Protocol:  parsed.Protocol,
		Network:   parsed.Network,
		Security:  parsed.Security,
		Overrides: ovPtr,
		RefCount:  refCount,
	}
}

// CountPoolReferences computes how many active cf_pool nodes and plans reference the shared CF pool.
func CountPoolReferences(catalog model.NodeCatalog, plans []model.Plan, inbounds []xui.Inbound, inboundsKnown bool) (nodeRefCount int, planRefCount int) {
	inMap := make(map[int]bool, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = true
	}

	planNodes := make(map[int]bool)
	cfPoolNodes := make(map[int]bool)
	for id, entry := range catalog.Entries {
		if entry.Mode == model.NodeModeCFPool {
			cfPoolNodes[id] = true
		}
	}
	for _, p := range plans {
		usesPool := false
		for _, nid := range p.NodeIDs {
			planNodes[nid] = true
			if cfPoolNodes[nid] {
				usesPool = true
			}
		}
		if usesPool {
			planRefCount++
		}
	}
	for id := range cfPoolNodes {
		if !inboundsKnown || inMap[id] || planNodes[id] {
			nodeRefCount++
		}
	}
	return nodeRefCount, planRefCount
}

// BuildPoolView constructs the GET /api/admin/node-catalog pool view.
func BuildPoolView(pool model.CFPool, catalog model.NodeCatalog, plans []model.Plan, inbounds []xui.Inbound, inboundsKnown bool) PoolView {
	nodeRefCount, planRefCount := CountPoolReferences(catalog, plans, inbounds, inboundsKnown)
	eff := pool.EffectiveAddresses()
	if eff == nil {
		eff = []string{}
	}
	manual := append([]string(nil), pool.ManualAddresses...)
	if manual == nil {
		manual = []string{}
	}
	remote := append([]string(nil), pool.RemoteAddresses...)
	if remote == nil {
		remote = []string{}
	}
	interval := pool.IntervalHours
	if interval <= 0 {
		interval = model.DefaultCFPoolIntervalHours
	}
	lastSuccess := ""
	if pool.LastSuccessAt != nil && !pool.LastSuccessAt.IsZero() {
		lastSuccess = pool.LastSuccessAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	return PoolView{
		Addresses:       eff,
		SourceURL:       pool.SourceURL,
		AutoRefresh:     pool.AutoRefresh,
		IntervalHours:   interval,
		LastSuccessAt:   lastSuccess,
		LastError:       pool.LastError,
		RefCount:        nodeRefCount,
		ManualAddresses: manual,
		SourceAddresses: remote,
		PlanRefCount:    planRefCount,
	}
}

// BuildSnapshot constructs the full sorted NodeCatalog snapshot for admin display.
func BuildSnapshot(inbounds []xui.Inbound, inboundsKnown bool, catalog model.NodeCatalog, pool model.CFPool, plans []model.Plan) CatalogSnapshot {
	inMap := make(map[int]xui.Inbound, len(inbounds))
	idSet := make(map[int]struct{}, len(inbounds)+len(catalog.Entries))
	for _, in := range inbounds {
		inMap[in.ID] = in
		idSet[in.ID] = struct{}{}
	}

	planRefCounts := make(map[int]int)
	for _, p := range plans {
		seen := make(map[int]struct{}, len(p.NodeIDs))
		for _, nid := range p.NodeIDs {
			if _, dup := seen[nid]; dup {
				continue
			}
			seen[nid] = struct{}{}
			planRefCounts[nid]++
			idSet[nid] = struct{}{}
		}
	}
	for id := range catalog.Entries {
		idSet[id] = struct{}{}
	}

	ids := make([]int, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Ints(ids)

	nodes := make([]NodeView, 0, len(ids))
	for _, id := range ids {
		var inPtr *xui.Inbound
		if in, ok := inMap[id]; ok {
			cp := in
			inPtr = &cp
		}
		var entryPtr *model.NodeCatalogEntry
		if entry, ok := catalog.Entries[id]; ok {
			cp := entry
			entryPtr = &cp
		}
		view := EvaluateNode(inPtr, entryPtr, pool, planRefCounts[id])
		if !inboundsKnown && inPtr == nil {
			view.Reason = "请先配置 3x-ui 连接信息"
		}
		nodes = append(nodes, view)
	}

	return CatalogSnapshot{
		Nodes: nodes,
		Pool:  BuildPoolView(pool, catalog, plans, inbounds, inboundsKnown),
	}
}

// CleanNodeIDs validates and deduplicates node_ids while preserving caller order.
func CleanNodeIDs(ids []int) ([]int, error) {
	out := make([]int, 0, len(ids))
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("无效的入站节点 ID: %d", id)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

// ExpandPlanNodes expands nodeIDs against the catalog, CF pool, and 3x-ui inbounds into standard bindings.
// When requireAllReady is true (create/update/preview validation), any unconfigured, disabled, deleted,
// or unready node returns an actionable error. When false (runtime subscription/probe/dashboard),
// unready/disabled/deleted nodes are omitted so counts and deliveries remain strictly consistent.
func ExpandPlanNodes(nodeIDs []int, catalog model.NodeCatalog, pool model.CFPool, inbounds []xui.Inbound, requireAllReady bool) ([]model.PlanInboundBinding, error) {
	cleanIDs, err := CleanNodeIDs(nodeIDs)
	if err != nil {
		return nil, err
	}
	inMap := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = in
	}

	expanded := make([]model.PlanInboundBinding, 0, len(cleanIDs))
	for _, id := range cleanIDs {
		var inPtr *xui.Inbound
		if in, ok := inMap[id]; ok {
			cp := in
			inPtr = &cp
		}
		var entryPtr *model.NodeCatalogEntry
		if entry, ok := catalog.Entries[id]; ok {
			cp := entry
			entryPtr = &cp
		}
		view := EvaluateNode(inPtr, entryPtr, pool, 0)
		if !view.Ready {
			if requireAllReady {
				return nil, fmt.Errorf("入站 #%d（%s）不可用：%s", id, view.Name, view.Reason)
			}
			continue
		}
		expanded = append(expanded, view.Bindings...)
	}
	return expanded, nil
}

// ResolvePlanBindingsForInbounds is the single source of truth used by subscriptions, member dashboard,
// and node prober to derive the effective PlanInboundBinding list for any plan (new node_ids or legacy).
func ResolvePlanBindingsForInbounds(ctx context.Context, st *store.Store, plan model.Plan, inbounds []xui.Inbound, inboundsKnown bool) []model.PlanInboundBinding {
	if len(plan.NodeIDs) > 0 {
		if !inboundsKnown || st == nil {
			out := make([]model.PlanInboundBinding, len(plan.InboundBindings))
			copy(out, plan.InboundBindings)
			return out
		}
		catalog, err := st.GetNodeCatalog(ctx)
		if err != nil {
			out := make([]model.PlanInboundBinding, len(plan.InboundBindings))
			copy(out, plan.InboundBindings)
			return out
		}
		pool, err := st.GetCFPool(ctx)
		if err != nil {
			out := make([]model.PlanInboundBinding, len(plan.InboundBindings))
			copy(out, plan.InboundBindings)
			return out
		}
		expanded, err := ExpandPlanNodes(plan.NodeIDs, catalog, pool, inbounds, false)
		if err != nil {
			out := make([]model.PlanInboundBinding, len(plan.InboundBindings))
			copy(out, plan.InboundBindings)
			return out
		}
		return expanded
	}

	if !inboundsKnown {
		out := make([]model.PlanInboundBinding, len(plan.InboundBindings))
		copy(out, plan.InboundBindings)
		return out
	}

	inMap := make(map[int]xui.Inbound, len(inbounds))
	for _, in := range inbounds {
		inMap[in.ID] = in
	}
	out := make([]model.PlanInboundBinding, 0, len(plan.InboundBindings))
	for _, b := range plan.InboundBindings {
		in, ok := inMap[b.InboundID]
		if !ok || !in.Enable {
			continue
		}
		out = append(out, b)
	}
	return out
}
