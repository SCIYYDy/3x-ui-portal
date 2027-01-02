package sub

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// BuildNodeURI converts a ParsedNode into a standard V2Ray/Xray share URI.
func BuildNodeURI(n xui.ParsedNode) (string, error) {
	if issue := ExportIssue(n, TargetGenericURI); issue != "" {
		return "", errors.New(issue)
	}
	return buildNodeURI(n)
}

func buildNodeURI(n xui.ParsedNode) (string, error) {
	hostPort := formatHostPort(n.Host, n.Port)
	switch strings.ToLower(n.Protocol) {
	case "vless":
		q := url.Values{}
		q.Set("encryption", "none")
		q.Set("type", n.Network)
		q.Set("security", n.Security)
		if n.Flow != "" && n.Network == "tcp" {
			q.Set("flow", n.Flow)
		}
		applyTransportQuery(q, n)
		applySecurityQuery(q, n)
		return fmt.Sprintf("vless://%s@%s?%s#%s",
			url.PathEscape(n.UUID), hostPort, q.Encode(), url.PathEscape(n.Name)), nil

	case "vmess":
		obj := map[string]any{
			"v":    "2",
			"ps":   n.Name,
			"add":  n.Host,
			"port": strconv.Itoa(n.Port),
			"id":   n.UUID,
			"aid":  "0",
			"scy":  "auto",
			"net":  n.Network,
			"type": "none",
		}
		switch n.Network {
		case "ws":
			obj["path"] = n.WSPath
			if n.WSHost != "" {
				obj["host"] = n.WSHost
			}
		case "grpc":
			obj["path"] = n.GRPCServiceName
			if n.GRPCAuthority != "" {
				obj["host"] = n.GRPCAuthority
			}
		case "xhttp":
			obj["path"] = n.XHTTPPath
			if n.XHTTPHost != "" {
				obj["host"] = n.XHTTPHost
			}
		}
		if n.Security == "tls" {
			obj["tls"] = "tls"
			if n.SNI != "" {
				obj["sni"] = n.SNI
			}
			if len(n.ALPN) > 0 {
				obj["alpn"] = strings.Join(n.ALPN, ",")
			}
			if n.Fingerprint != "" {
				obj["fp"] = n.Fingerprint
			}
		}
		raw, err := json.Marshal(obj)
		if err != nil {
			return "", err
		}
		return "vmess://" + base64.StdEncoding.EncodeToString(raw), nil

	case "trojan":
		pw := n.Password
		if pw == "" {
			pw = n.UUID
		}
		q := url.Values{}
		q.Set("type", n.Network)
		q.Set("security", n.Security)
		applyTransportQuery(q, n)
		applySecurityQuery(q, n)
		return fmt.Sprintf("trojan://%s@%s?%s#%s",
			url.PathEscape(pw), hostPort, q.Encode(), url.PathEscape(n.Name)), nil

	case "shadowsocks", "ss":
		method := canonicalSSMethod(n.SSMethod)
		pw := n.Password
		if pw == "" {
			pw = n.UUID
		}
		cred := base64.RawURLEncoding.EncodeToString([]byte(method + ":" + pw))
		return fmt.Sprintf("ss://%s@%s#%s", cred, hostPort, url.PathEscape(n.Name)), nil

	default:
		return "", fmt.Errorf("unsupported protocol: %s", n.Protocol)
	}
}

func applyTransportQuery(q url.Values, n xui.ParsedNode) {
	switch n.Network {
	case "ws":
		if n.WSPath != "" {
			q.Set("path", n.WSPath)
		}
		if n.WSHost != "" {
			q.Set("host", n.WSHost)
		}
	case "grpc":
		if n.GRPCServiceName != "" {
			q.Set("serviceName", n.GRPCServiceName)
		}
		if n.GRPCAuthority != "" {
			q.Set("authority", n.GRPCAuthority)
		}
	case "xhttp":
		if n.XHTTPPath != "" {
			q.Set("path", n.XHTTPPath)
		}
		if n.XHTTPHost != "" {
			q.Set("host", n.XHTTPHost)
		}
		if n.XHTTPMode != "" {
			q.Set("mode", n.XHTTPMode)
		}
	}
}

func applySecurityQuery(q url.Values, n xui.ParsedNode) {
	switch n.Security {
	case "tls":
		if n.SNI != "" {
			q.Set("sni", n.SNI)
		}
		if n.Fingerprint != "" {
			q.Set("fp", n.Fingerprint)
		}
		if len(n.ALPN) > 0 {
			q.Set("alpn", strings.Join(n.ALPN, ","))
		}
	case "reality":
		q.Set("support-x25519mlkem768", "true")
		if n.SNI != "" {
			q.Set("sni", n.SNI)
		}
		if n.Fingerprint != "" {
			q.Set("fp", n.Fingerprint)
		}
		if n.RealityPubKey != "" {
			q.Set("pbk", n.RealityPubKey)
		}
		if n.RealityShort != "" {
			q.Set("sid", n.RealityShort)
		}
		if n.RealitySpider != "" {
			q.Set("spx", n.RealitySpider)
		}
	}
}

func formatHostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// GenerateV2RayBase64 produces standard Base64-encoded V2Ray subscription text.
func GenerateV2RayBase64(nodes []xui.ParsedNode) (string, error) {
	body, _, err := RenderSubscription(nodes, FormatV2Ray, TargetGenericURI, ClashOptions{})
	return body, err
}

func renderV2RayBase64(nodes []xui.ParsedNode) (string, error) {
	lines := make([]string, 0, len(nodes))
	for _, n := range nodes {
		uri, err := buildNodeURI(n)
		if err != nil {
			return "", err
		}
		lines = append(lines, uri)
	}
	raw := strings.Join(lines, "\n")
	return base64.StdEncoding.EncodeToString([]byte(raw)), nil
}

const (
	ClashSelectGroupName   = model.ClashSelectGroupName
	ClashFallbackGroupName = model.ClashFallbackGroupName
)

// RuleProviderSpec describes one ready self-hosted Clash rule-provider to render in YAML.
type RuleProviderSpec struct {
	Name     string // ^[a-z0-9][a-z0-9_-]{0,31}$
	Behavior string // "domain" | "ipcidr" | "classical"
	Target   string // e.g. "DIRECT" | "🚀 节点选择"
	URL      string
	Interval int // seconds, default 86400
}

// ClashRuleTarget describes one valid routing target (proxy-group or Mihomo built-in action).
type ClashRuleTarget struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // "proxy-group" | "action"
}

// ClashOptions controls Clash / Mihomo YAML generation.
type ClashOptions struct {
	CustomRulesTemplate string
	AutoGroupName       string
	AutoURL             string
	AutoInterval        int
	AutoTolerance       int
	AutoTimeout         int
	AutoLazy            bool
	WSEarlyData         bool
	GRPCUserAgent       string
	RulesetMode         string // "managed" | "manual"
	RuleProviders       []RuleProviderSpec
}

// DefaultClashOptions returns sensible defaults compatible with Mihomo / Clash Verge.
func DefaultClashOptions(customRulesTemplate string) ClashOptions {
	return ClashOptions{
		CustomRulesTemplate: customRulesTemplate,
		AutoGroupName:       model.DefaultClashAutoGroupName,
		AutoURL:             model.DefaultClashAutoURL,
		AutoInterval:        model.DefaultClashAutoInterval,
		AutoTolerance:       model.DefaultClashAutoTolerance,
		AutoTimeout:         model.DefaultClashAutoTimeout,
		AutoLazy:            true,
		WSEarlyData:         true,
		GRPCUserAgent:       model.DefaultClashGRPCUserAgent,
		RulesetMode:         model.ClashRulesetModeManual,
	}
}

// ClashOptionsFromSettings constructs ClashOptions from persisted SiteSettings and ready providers.
func ClashOptionsFromSettings(settings model.SiteSettings, readyProviders []RuleProviderSpec) ClashOptions {
	return ClashOptions{
		CustomRulesTemplate: settings.ClashRulesTemplate,
		AutoGroupName:       settings.ClashAutoGroupName,
		AutoURL:             settings.ClashAutoURL,
		AutoInterval:        settings.ClashAutoInterval,
		AutoTolerance:       settings.ClashAutoTolerance,
		AutoTimeout:         settings.ClashAutoTimeout,
		AutoLazy:            settings.ClashAutoLazy,
		WSEarlyData:         settings.ClashWSEarlyData,
		GRPCUserAgent:       settings.ClashGRPCUserAgent,
		RulesetMode:         settings.ClashRulesetMode,
		RuleProviders:       readyProviders,
	}
}

type clashConfig struct {
	MixedPort     int                       `yaml:"mixed-port"`
	AllowLan      bool                      `yaml:"allow-lan"`
	Mode          string                    `yaml:"mode"`
	LogLevel      string                    `yaml:"log-level"`
	UnifiedDelay  bool                      `yaml:"unified-delay"`
	TCPConcurrent bool                      `yaml:"tcp-concurrent"`
	DNS           map[string]any            `yaml:"dns"`
	Proxies       []map[string]any          `yaml:"proxies"`
	ProxyGroups   []map[string]any          `yaml:"proxy-groups"`
	RuleProviders map[string]map[string]any `yaml:"rule-providers,omitempty"`
	Rules         []string                  `yaml:"rules"`
}

func normalizeClashOptions(opts ClashOptions) ClashOptions {
	opts.AutoGroupName = strings.TrimSpace(opts.AutoGroupName)
	if opts.AutoGroupName == "" ||
		opts.AutoGroupName == ClashSelectGroupName ||
		opts.AutoGroupName == ClashFallbackGroupName ||
		strings.EqualFold(opts.AutoGroupName, "DIRECT") ||
		strings.EqualFold(opts.AutoGroupName, "REJECT") {
		opts.AutoGroupName = model.DefaultClashAutoGroupName
	}
	opts.AutoURL = strings.TrimSpace(opts.AutoURL)
	if opts.AutoURL == "" {
		opts.AutoURL = model.DefaultClashAutoURL
	}
	if opts.AutoInterval <= 0 {
		opts.AutoInterval = model.DefaultClashAutoInterval
	} else if opts.AutoInterval < 60 {
		opts.AutoInterval = 60
	} else if opts.AutoInterval > 3600 {
		opts.AutoInterval = 3600
	}
	if opts.AutoTolerance < 0 {
		opts.AutoTolerance = 0
	} else if opts.AutoTolerance > 500 {
		opts.AutoTolerance = 500
	}
	if opts.AutoTimeout <= 0 {
		opts.AutoTimeout = model.DefaultClashAutoTimeout
	} else if opts.AutoTimeout < 500 {
		opts.AutoTimeout = 500
	} else if opts.AutoTimeout > 10000 {
		opts.AutoTimeout = 10000
	}
	opts.GRPCUserAgent = strings.TrimSpace(opts.GRPCUserAgent)
	if opts.GRPCUserAgent == "" {
		opts.GRPCUserAgent = model.DefaultClashGRPCUserAgent
	}
	switch strings.ToLower(strings.TrimSpace(opts.RulesetMode)) {
	case model.ClashRulesetModeManaged:
		opts.RulesetMode = model.ClashRulesetModeManaged
	default:
		opts.RulesetMode = model.ClashRulesetModeManual
	}
	return opts
}

// GenerateClashYAML builds a valid Clash / Mihomo YAML configuration using default options.
func GenerateClashYAML(nodes []xui.ParsedNode, customRulesTemplate string) (string, error) {
	return GenerateClashYAMLWithOptions(nodes, DefaultClashOptions(customRulesTemplate))
}

func buildClashProxyGroups(opts ClashOptions, proxyNames []string) []map[string]any {
	selectList := []string{opts.AutoGroupName}
	selectList = append(selectList, proxyNames...)
	selectList = append(selectList, "DIRECT")

	autoList := append([]string{}, proxyNames...)
	if len(autoList) == 0 {
		autoList = []string{"DIRECT"}
	}

	return []map[string]any{
		{
			"name":    ClashSelectGroupName,
			"type":    "select",
			"proxies": selectList,
		},
		{
			"name":      opts.AutoGroupName,
			"type":      "url-test",
			"url":       opts.AutoURL,
			"interval":  opts.AutoInterval,
			"tolerance": opts.AutoTolerance,
			"timeout":   opts.AutoTimeout,
			"lazy":      opts.AutoLazy,
			"proxies":   autoList,
		},
		{
			"name":    ClashFallbackGroupName,
			"type":    "select",
			"proxies": []string{ClashSelectGroupName, "DIRECT"},
		},
	}
}

// ValidClashRuleTargets derives all valid Mihomo rule targets directly from the real proxy-groups
// built for opts, plus Mihomo's built-in routing actions (DIRECT, REJECT, REJECT-DROP, PASS).
func ValidClashRuleTargets(opts ClashOptions) []ClashRuleTarget {
	opts = normalizeClashOptions(opts)
	groups := buildClashProxyGroups(opts, nil)

	targets := make([]ClashRuleTarget, 0, len(groups)+4)
	seen := make(map[string]struct{}, len(groups)+4)
	for _, g := range groups {
		name, _ := g["name"].(string)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		label := name
		switch name {
		case ClashSelectGroupName:
			label = name + "（主节点选择组）"
		case ClashFallbackGroupName:
			label = name + "（兜底策略组）"
		default:
			if name == opts.AutoGroupName {
				label = name + "（自动测速组）"
			}
		}
		targets = append(targets, ClashRuleTarget{
			Value: name,
			Label: label,
			Kind:  "proxy-group",
		})
	}

	builtins := []ClashRuleTarget{
		{Value: "DIRECT", Label: "DIRECT（直连）", Kind: "action"},
		{Value: "REJECT", Label: "REJECT（拒绝）", Kind: "action"},
		{Value: "REJECT-DROP", Label: "REJECT-DROP（静默丢弃）", Kind: "action"},
		{Value: "PASS", Label: "PASS（跳过继续匹配）", Kind: "action"},
	}
	for _, b := range builtins {
		if _, dup := seen[b.Value]; dup {
			continue
		}
		seen[b.Value] = struct{}{}
		targets = append(targets, b)
	}
	return targets
}

// ValidClashRuleTargetsFromSettings computes valid Clash rule targets from SiteSettings.
func ValidClashRuleTargetsFromSettings(settings model.SiteSettings) []ClashRuleTarget {
	return ValidClashRuleTargets(ClashOptionsFromSettings(settings, nil))
}

// GenerateClashYAMLWithOptions builds a valid Clash / Mihomo YAML configuration with full options.
func GenerateClashYAMLWithOptions(nodes []xui.ParsedNode, opts ClashOptions) (string, error) {
	body, _, err := RenderSubscription(nodes, FormatClash, TargetMihomo, opts)
	return body, err
}

func renderClashYAML(nodes []xui.ParsedNode, opts ClashOptions) (string, error) {
	opts = normalizeClashOptions(opts)

	proxies := make([]map[string]any, 0, len(nodes))
	proxyNames := make([]string, 0, len(nodes))
	usedNames := map[string]int{
		ClashSelectGroupName:   1,
		ClashFallbackGroupName: 1,
		opts.AutoGroupName:     1,
		"DIRECT":               1,
		"REJECT":               1,
		"REJECT-DROP":          1,
		"PASS":                 1,
	}

	for _, n := range nodes {
		name := strings.TrimSpace(n.Name)
		if name == "" {
			name = fmt.Sprintf("Node-%d", n.InboundID)
		}
		if cnt := usedNames[name]; cnt > 0 {
			for {
				cnt++
				candidate := fmt.Sprintf("%s #%d", name, cnt)
				if usedNames[candidate] == 0 {
					usedNames[name] = cnt
					usedNames[candidate] = 1
					name = candidate
					break
				}
			}
		} else {
			usedNames[name] = 1
		}

		p := buildClashProxy(name, n, opts)
		if p == nil {
			continue
		}
		proxies = append(proxies, p)
		proxyNames = append(proxyNames, name)
	}

	groups := buildClashProxyGroups(opts, proxyNames)

	ruleProviders, rules := buildClashRuleProvidersAndRules(opts)

	cfg := clashConfig{
		MixedPort:     7890,
		AllowLan:      false,
		Mode:          "rule",
		LogLevel:      "info",
		UnifiedDelay:  true,
		TCPConcurrent: true,
		DNS: map[string]any{
			"enable":             true,
			"ipv6":               false,
			"enhanced-mode":      "fake-ip",
			"fake-ip-range":      "198.18.0.1/16",
			"default-nameserver": []string{"223.5.5.5", "119.29.29.29"},
			"nameserver":         []string{"https://dns.alidns.com/dns-query", "https://doh.pub/dns-query"},
		},
		Proxies:       proxies,
		ProxyGroups:   groups,
		RuleProviders: ruleProviders,
		Rules:         rules,
	}

	out, err := yaml.Marshal(&cfg)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func buildClashProxy(name string, n xui.ParsedNode, opts ClashOptions) map[string]any {
	switch strings.ToLower(n.Protocol) {
	case "vless":
		p := map[string]any{
			"name":    name,
			"type":    "vless",
			"server":  n.Host,
			"port":    n.Port,
			"uuid":    n.UUID,
			"udp":     true,
			"network": n.Network,
		}
		if n.Flow != "" && n.Network == "tcp" {
			p["flow"] = n.Flow
		}
		applyClashSecurity(p, n)
		applyClashTransport(p, n, opts)
		return p

	case "vmess":
		p := map[string]any{
			"name":    name,
			"type":    "vmess",
			"server":  n.Host,
			"port":    n.Port,
			"uuid":    n.UUID,
			"alterId": 0,
			"cipher":  "auto",
			"udp":     true,
			"network": n.Network,
		}
		applyClashSecurity(p, n)
		applyClashTransport(p, n, opts)
		return p

	case "trojan":
		pw := n.Password
		if pw == "" {
			pw = n.UUID
		}
		p := map[string]any{
			"name":     name,
			"type":     "trojan",
			"server":   n.Host,
			"port":     n.Port,
			"password": pw,
			"udp":      true,
		}
		if n.Network != "" && n.Network != "tcp" {
			p["network"] = n.Network
		}
		if n.SNI != "" {
			p["sni"] = n.SNI
		}
		if n.Fingerprint != "" {
			p["client-fingerprint"] = n.Fingerprint
		}
		alpn := n.ALPN
		if len(alpn) == 0 && n.Network == "grpc" {
			alpn = []string{"h2"}
		}
		if len(alpn) > 0 {
			p["alpn"] = alpn
		}
		applyClashTransport(p, n, opts)
		return p

	case "shadowsocks", "ss":
		method := canonicalSSMethod(n.SSMethod)
		pw := n.Password
		if pw == "" {
			pw = n.UUID
		}
		return map[string]any{
			"name":     name,
			"type":     "ss",
			"server":   n.Host,
			"port":     n.Port,
			"cipher":   method,
			"password": pw,
			"udp":      true,
		}

	default:
		return nil
	}
}

func applyClashSecurity(p map[string]any, n xui.ParsedNode) {
	switch n.Security {
	case "tls":
		p["tls"] = true
		if n.SNI != "" {
			p["servername"] = n.SNI
		}
		if n.Fingerprint != "" {
			p["client-fingerprint"] = n.Fingerprint
		}
		alpn := n.ALPN
		if len(alpn) == 0 && n.Network == "grpc" {
			alpn = []string{"h2"}
		}
		if len(alpn) > 0 {
			p["alpn"] = alpn
		}
	case "reality":
		p["tls"] = true
		if n.SNI != "" {
			p["servername"] = n.SNI
		}
		if n.Fingerprint != "" {
			p["client-fingerprint"] = n.Fingerprint
		}
		ro := map[string]any{}
		if n.RealityPubKey != "" {
			ro["public-key"] = n.RealityPubKey
		}
		if n.RealityShort != "" {
			ro["short-id"] = n.RealityShort
		}
		if len(ro) > 0 {
			ro["support-x25519mlkem768"] = true
			p["reality-opts"] = ro
		}
	default:
		p["tls"] = false
	}
}

func applyClashTransport(p map[string]any, n xui.ParsedNode, opts ClashOptions) {
	switch n.Network {
	case "ws":
		wsOpts := map[string]any{
			"path": n.WSPath,
		}
		if n.WSHost != "" {
			wsOpts["headers"] = map[string]string{"Host": n.WSHost}
		}
		if opts.WSEarlyData {
			wsOpts["max-early-data"] = 2048
			wsOpts["early-data-header-name"] = "Sec-WebSocket-Protocol"
		}
		p["ws-opts"] = wsOpts
	case "grpc":
		grpcOpts := map[string]any{}
		if n.GRPCServiceName != "" {
			grpcOpts["grpc-service-name"] = n.GRPCServiceName
		}
		ua := strings.TrimSpace(n.GRPCUserAgent)
		if ua == "" {
			ua = strings.TrimSpace(opts.GRPCUserAgent)
		}
		if ua == "" {
			ua = model.DefaultClashGRPCUserAgent
		}
		grpcOpts["grpc-user-agent"] = ua
		p["grpc-opts"] = grpcOpts
	case "xhttp":
		xo := map[string]any{
			"path": n.XHTTPPath,
		}
		if n.XHTTPHost != "" {
			xo["host"] = n.XHTTPHost
		}
		if n.XHTTPMode != "" {
			xo["mode"] = n.XHTTPMode
		}
		p["xhttp-opts"] = xo
	}
}

func cleanRuleLinePrefixAndQuotes(line string) string {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "-\t") {
		line = strings.TrimSpace(line[1:])
	}
	if len(line) >= 2 {
		if (line[0] == '\'' && line[len(line)-1] == '\'') || (line[0] == '"' && line[len(line)-1] == '"') {
			line = strings.TrimSpace(line[1 : len(line)-1])
		}
	}
	return line
}

func parseCustomRules(customTemplate string) []string {
	var custom []string
	if strings.TrimSpace(customTemplate) != "" {
		for _, line := range strings.Split(customTemplate, "\n") {
			line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = cleanRuleLinePrefixAndQuotes(line)
			if line != "" {
				custom = append(custom, line)
			}
		}
	}
	return custom
}

func defaultBuiltinClashRules() []string {
	return []string{
		"IP-CIDR,127.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,172.16.0.0/12,DIRECT,no-resolve",
		"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
		"DOMAIN-SUFFIX,local,DIRECT",
		"DOMAIN-SUFFIX,cn,DIRECT",
		"DOMAIN-SUFFIX,baidu.com,DIRECT",
		"DOMAIN-SUFFIX,qq.com,DIRECT",
		"DOMAIN-SUFFIX,weixin.qq.com,DIRECT",
		"DOMAIN-SUFFIX,taobao.com,DIRECT",
		"DOMAIN-SUFFIX,jd.com,DIRECT",
		"DOMAIN-SUFFIX,bilibili.com,DIRECT",
		"DOMAIN-SUFFIX,zhihu.com,DIRECT",
		"DOMAIN-SUFFIX,feishu.cn,DIRECT",
		"DOMAIN-SUFFIX,google.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,googleapis.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,github.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,githubusercontent.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,openai.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,anthropic.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,youtube.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,x.com," + ClashSelectGroupName,
		"DOMAIN-SUFFIX,telegram.org," + ClashSelectGroupName,
		"GEOIP,LAN,DIRECT,no-resolve",
		"GEOIP,CN,DIRECT",
		"MATCH," + ClashFallbackGroupName,
	}
}

func filterCustomRulesForProviders(custom []string, providers map[string]map[string]any) []string {
	if len(custom) == 0 {
		return nil
	}
	out := make([]string, 0, len(custom))
	for _, rule := range custom {
		parts := strings.Split(rule, ",")
		if len(parts) >= 2 && strings.EqualFold(strings.TrimSpace(parts[0]), "RULE-SET") {
			refName := strings.ToLower(strings.TrimSpace(parts[1]))
			if _, ok := providers[refName]; !ok {
				// Skip dangling RULE-SET references whose hosted provider is not yet cached/ready.
				continue
			}
		}
		out = append(out, rule)
	}
	return out
}

func buildClashRuleProvidersAndRules(opts ClashOptions) (map[string]map[string]any, []string) {
	custom := parseCustomRules(opts.CustomRulesTemplate)

	if opts.RulesetMode == model.ClashRulesetModeManaged && len(opts.RuleProviders) > 0 {
		providers := make(map[string]map[string]any, len(opts.RuleProviders))
		providerRules := make([]string, 0, len(opts.RuleProviders))
		seen := make(map[string]struct{}, len(opts.RuleProviders))

		for _, rp := range opts.RuleProviders {
			name := strings.ToLower(strings.TrimSpace(rp.Name))
			if !model.IsValidClashRulesetName(name) || strings.TrimSpace(rp.URL) == "" {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}

			behavior := strings.ToLower(strings.TrimSpace(rp.Behavior))
			if !model.IsValidClashRulesetBehavior(behavior) {
				behavior = model.DefaultClashRulesetBehavior(name)
			}
			target := strings.TrimSpace(rp.Target)
			if target == "" {
				target = model.DefaultClashRulesetTarget(name)
			}
			interval := rp.Interval
			if interval <= 0 {
				interval = 86400
			}
			providers[name] = map[string]any{
				"type":     "http",
				"behavior": behavior,
				"format":   "yaml",
				"url":      strings.TrimSpace(rp.URL),
				"path":     fmt.Sprintf("./ruleset/%s.yaml", name),
				"interval": interval,
			}
			providerRules = append(providerRules, fmt.Sprintf("RULE-SET,%s,%s", name, target))
		}

		if len(providers) > 0 {
			safeCustom := filterCustomRulesForProviders(custom, providers)
			rules := make([]string, 0, len(safeCustom)+len(providerRules)+3)
			rules = append(rules, safeCustom...)
			rules = append(rules, providerRules...)
			rules = append(rules,
				"GEOIP,LAN,DIRECT",
				"GEOIP,CN,DIRECT",
				"MATCH,"+ClashFallbackGroupName,
			)
			return providers, rules
		}
	}

	// Managed mode with no cached rulesets yet: prepend safe custom rules (dropping unready RULE-SET refs)
	// before lightweight built-in fallback.
	if opts.RulesetMode == model.ClashRulesetModeManaged {
		safeCustom := filterCustomRulesForProviders(custom, nil)
		if len(safeCustom) == 0 {
			return nil, defaultBuiltinClashRules()
		}
		hasMatch := false
		for _, rule := range safeCustom {
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(rule)), "MATCH,") {
				hasMatch = true
				break
			}
		}
		if hasMatch {
			return nil, safeCustom
		}
		out := make([]string, 0, len(safeCustom)+len(defaultBuiltinClashRules()))
		out = append(out, safeCustom...)
		out = append(out, defaultBuiltinClashRules()...)
		return nil, out
	}

	// Manual mode: custom rules replace built-in rules when provided.
	if len(custom) > 0 {
		return nil, custom
	}
	return nil, defaultBuiltinClashRules()
}
