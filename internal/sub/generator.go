package sub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// BuildNodeURI converts a ParsedNode into a standard V2Ray/Xray share URI.
func BuildNodeURI(n xui.ParsedNode) (string, error) {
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
		method := n.SSMethod
		if method == "" {
			method = "aes-256-gcm"
		}
		pw := n.Password
		if pw == "" {
			pw = n.UUID
		}
		if n.SSServerPW != "" && pw != "" && !strings.Contains(pw, ":") {
			pw = n.SSServerPW + ":" + pw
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
		if n.AllowInsecure {
			q.Set("allowInsecure", "1")
		}
	case "reality":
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
	lines := make([]string, 0, len(nodes))
	for _, n := range nodes {
		uri, err := BuildNodeURI(n)
		if err != nil {
			continue
		}
		lines = append(lines, uri)
	}
	raw := strings.Join(lines, "\n")
	return base64.StdEncoding.EncodeToString([]byte(raw)), nil
}

type clashConfig struct {
	MixedPort          int              `yaml:"mixed-port"`
	AllowLan           bool             `yaml:"allow-lan"`
	Mode               string           `yaml:"mode"`
	LogLevel           string           `yaml:"log-level"`
	UnifiedDelay       bool             `yaml:"unified-delay"`
	TCPConcurrent      bool             `yaml:"tcp-concurrent"`
	DNS                map[string]any   `yaml:"dns"`
	Proxies            []map[string]any `yaml:"proxies"`
	ProxyGroups        []map[string]any `yaml:"proxy-groups"`
	Rules              []string         `yaml:"rules"`
}

// GenerateClashYAML builds a valid Clash / Mihomo YAML configuration.
func GenerateClashYAML(nodes []xui.ParsedNode, customRulesTemplate string) (string, error) {
	proxies := make([]map[string]any, 0, len(nodes))
	proxyNames := make([]string, 0, len(nodes))
	usedNames := make(map[string]int)

	for _, n := range nodes {
		name := n.Name
		if name == "" {
			name = fmt.Sprintf("Node-%d", n.InboundID)
		}
		if cnt := usedNames[name]; cnt > 0 {
			usedNames[name] = cnt + 1
			name = fmt.Sprintf("%s #%d", name, cnt+1)
		} else {
			usedNames[name] = 1
		}

		p := buildClashProxy(name, n)
		if p == nil {
			continue
		}
		proxies = append(proxies, p)
		proxyNames = append(proxyNames, name)
	}

	selectList := []string{"♻️ 自动测速"}
	selectList = append(selectList, proxyNames...)
	selectList = append(selectList, "DIRECT")

	autoList := append([]string{}, proxyNames...)
	if len(autoList) == 0 {
		autoList = []string{"DIRECT"}
	}

	groups := []map[string]any{
		{
			"name":    "🚀 节点选择",
			"type":    "select",
			"proxies": selectList,
		},
		{
			"name":      "♻️ 自动测速",
			"type":      "url-test",
			"url":       "https://www.gstatic.com/generate_204",
			"interval":  300,
			"tolerance": 50,
			"proxies":   autoList,
		},
		{
			"name":    "🐟 漏网之鱼",
			"type":    "select",
			"proxies": []string{"🚀 节点选择", "DIRECT"},
		},
	}

	rules := buildClashRules(customRulesTemplate)

	cfg := clashConfig{
		MixedPort:     7890,
		AllowLan:      false,
		Mode:          "rule",
		LogLevel:      "info",
		UnifiedDelay:  true,
		TCPConcurrent: true,
		DNS: map[string]any{
			"enable":        true,
			"ipv6":          false,
			"enhanced-mode": "fake-ip",
			"nameserver":    []string{"223.5.5.5", "119.29.29.29"},
			"fallback":      []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"},
		},
		Proxies:     proxies,
		ProxyGroups: groups,
		Rules:       rules,
	}

	out, err := yaml.Marshal(&cfg)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func buildClashProxy(name string, n xui.ParsedNode) map[string]any {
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
		applyClashTransport(p, n)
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
		applyClashTransport(p, n)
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
		if n.AllowInsecure {
			p["skip-cert-verify"] = true
		}
		applyClashTransport(p, n)
		return p

	case "shadowsocks", "ss":
		method := n.SSMethod
		if method == "" {
			method = "aes-256-gcm"
		}
		pw := n.Password
		if pw == "" {
			pw = n.UUID
		}
		if n.SSServerPW != "" && pw != "" && !strings.Contains(pw, ":") {
			pw = n.SSServerPW + ":" + pw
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
		if len(n.ALPN) > 0 {
			p["alpn"] = n.ALPN
		}
		if n.AllowInsecure {
			p["skip-cert-verify"] = true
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
			p["reality-opts"] = ro
		}
	default:
		p["tls"] = false
	}
}

func applyClashTransport(p map[string]any, n xui.ParsedNode) {
	switch n.Network {
	case "ws":
		wsOpts := map[string]any{
			"path": n.WSPath,
		}
		if n.WSHost != "" {
			wsOpts["headers"] = map[string]string{"Host": n.WSHost}
		}
		p["ws-opts"] = wsOpts
	case "grpc":
		if n.GRPCServiceName != "" {
			p["grpc-opts"] = map[string]any{
				"grpc-service-name": n.GRPCServiceName,
			}
		}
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

func buildClashRules(customTemplate string) []string {
	var custom []string
	if strings.TrimSpace(customTemplate) != "" {
		for _, line := range strings.Split(customTemplate, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "- ")
			line = strings.TrimSpace(line)
			if line != "" {
				custom = append(custom, line)
			}
		}
	}
	if len(custom) > 0 {
		return custom
	}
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
		"DOMAIN-SUFFIX,google.com,🚀 节点选择",
		"DOMAIN-SUFFIX,googleapis.com,🚀 节点选择",
		"DOMAIN-SUFFIX,github.com,🚀 节点选择",
		"DOMAIN-SUFFIX,githubusercontent.com,🚀 节点选择",
		"DOMAIN-SUFFIX,openai.com,🚀 节点选择",
		"DOMAIN-SUFFIX,anthropic.com,🚀 节点选择",
		"DOMAIN-SUFFIX,youtube.com,🚀 节点选择",
		"DOMAIN-SUFFIX,x.com,🚀 节点选择",
		"DOMAIN-SUFFIX,telegram.org,🚀 节点选择",
		"GEOIP,LAN,DIRECT,no-resolve",
		"GEOIP,CN,DIRECT",
		"MATCH,🐟 漏网之鱼",
	}
}
