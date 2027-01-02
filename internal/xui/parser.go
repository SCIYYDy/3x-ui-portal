package xui

import (
	"encoding/json"
	"net"
	"net/url"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

// ParsedNode represents a clean, resolved proxy node ready for V2Ray URI & Clash YAML generation.
type ParsedNode struct {
	SubscriptionIssue       string
	RequiresVLESSEncryption bool
	InboundID               int
	Name                    string
	Protocol                string // vless | vmess | trojan | shadowsocks
	Host                    string
	Port                    int
	UUID                    string
	Password                string // trojan password or shadowsocks password
	SSMethod                string // shadowsocks cipher method
	SSServerPW              string // shadowsocks 2022 multi-user server password if present
	Flow                    string

	Network         string // tcp | ws | grpc | xhttp
	WSPath          string
	WSHost          string
	GRPCServiceName string
	GRPCAuthority   string
	GRPCUserAgent   string
	XHTTPPath       string
	XHTTPHost       string
	XHTTPMode       string

	Security            string // none | tls | reality
	SNI                 string
	ExplicitSNI         string // server name declared by this inbound, before binding overrides or defaults
	CertFile            string
	KeyFile             string
	Fingerprint         string
	ALPN                []string
	RealityDest         string
	RealityServerNames  []string
	RealityPrivateKey   string
	RealityPubKey       string
	RealityShort        string
	RealityShortIDs     []string
	RealitySpider       string
	RealityMinClientVer string
	SettingsClients     int
}

type rawInboundSettings struct {
	Decryption string `json:"decryption"`
	Encryption string `json:"encryption"`
	Method     string `json:"method"`
	Password   string `json:"password"`
	Clients    []struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Flow     string `json:"flow"`
		Method   string `json:"method"`
	} `json:"clients"`
}

type rawStreamSettings struct {
	FinalMask   map[string]any `json:"finalmask"`
	TCPSettings *struct {
		Header struct {
			Type string `json:"type"`
		} `json:"header"`
	} `json:"tcpSettings"`
	RAWSettings *struct {
		Header struct {
			Type string `json:"type"`
		} `json:"header"`
	} `json:"rawSettings"`
	Method      string `json:"method"`
	Network     string `json:"network"`
	Security    string `json:"security"`
	TLSSettings *struct {
		ServerName   string   `json:"serverName"`
		ALPN         []string `json:"alpn"`
		Certificates []struct {
			CertificateFile string `json:"certificateFile"`
			KeyFile         string `json:"keyFile"`
		} `json:"certificates"`
		Settings *struct {
			Fingerprint string `json:"fingerprint"`
		} `json:"settings"`
	} `json:"tlsSettings"`
	RealitySettings *struct {
		Dest         string   `json:"dest"`
		Target       string   `json:"target"`
		ServerNames  []string `json:"serverNames"`
		PrivateKey   string   `json:"privateKey"`
		ShortIDs     []string `json:"shortIds"`
		MLDSASeed    string   `json:"mldsa65Seed"`
		MinClientVer string   `json:"minClientVer"`
		Settings     *struct {
			PublicKey   string `json:"publicKey"`
			MLDSAVerify string `json:"mldsa65Verify"`
			Fingerprint string `json:"fingerprint"`
			SpiderX     string `json:"spiderX"`
			ServerName  string `json:"serverName"`
		} `json:"settings"`
	} `json:"realitySettings"`
	WSSettings *struct {
		Path    string            `json:"path"`
		Host    string            `json:"host"`
		Headers map[string]string `json:"headers"`
	} `json:"wsSettings"`
	GRPCSettings *struct {
		ServiceName string `json:"serviceName"`
		Authority   string `json:"authority"`
		MultiMode   bool   `json:"multiMode"`
	} `json:"grpcSettings"`
	XHTTPSettings     map[string]any `json:"xhttpSettings"`
	SplitHTTPSettings map[string]any `json:"splithttpSettings"`
}

// ParseInboundNode combines a 3x-ui inbound definition, optional plan binding overrides,
// fallback default public host, panel base URL host, and user credentials into a ParsedNode.
func ParseInboundNode(
	in Inbound,
	binding *model.PlanInboundBinding,
	defaultPublicHost string,
	panelBaseURL string,
	userUUID string,
	userEmail string,
) ParsedNode {
	var rawSet rawInboundSettings
	var settingsErr, streamErr error
	if in.Settings != "" {
		settingsErr = json.Unmarshal([]byte(in.Settings), &rawSet)
	}
	var rawStream rawStreamSettings
	if in.StreamSettings != "" {
		streamErr = json.Unmarshal([]byte(in.StreamSettings), &rawStream)
	}

	proto := strings.ToLower(strings.TrimSpace(in.Protocol))
	if rawStream.Method != "" {
		rawStream.Network = rawStream.Method
	}
	network := normalizeNetwork(rawStream.Network)
	security := strings.ToLower(strings.TrimSpace(rawStream.Security))
	if security == "" {
		security = "none"
	}

	node := ParsedNode{
		RequiresVLESSEncryption: proto == "vless" && ((rawSet.Decryption != "" && rawSet.Decryption != "none") || (rawSet.Encryption != "" && rawSet.Encryption != "none")),
		InboundID:               in.ID,
		Name:                    strings.TrimSpace(in.Remark),
		Protocol:                proto,
		Host:                    resolveBaseHost(in.Listen, defaultPublicHost, panelBaseURL),
		Port:                    in.Port,
		UUID:                    userUUID,
		Password:                userUUID,
		SSMethod:                rawSet.Method,
		SSServerPW:              rawSet.Password,
		Network:                 network,
		Security:                security,
		SettingsClients:         len(rawSet.Clients),
	}
	if node.Name == "" {
		node.Name = in.Tag
	}
	if node.Name == "" {
		node.Name = "Node"
	}

	// Find per-client flow/password if already present in inbound settings.
	memberFound := false
	inEmail := ClientEmailForInbound(userEmail, in.ID)
	for _, cl := range rawSet.Clients {
		if (userEmail != "" && (cl.Email == inEmail || cl.Email == userEmail)) || (userUUID != "" && cl.ID == userUUID) {
			memberFound = true
			if cl.Flow != "" {
				node.Flow = cl.Flow
			}
			if cl.Password != "" {
				node.Password = cl.Password
			} else if (proto == "ss" || proto == "shadowsocks") && !strings.HasPrefix(rawSet.Method, "2022-") && rawSet.Password != "" {
				node.Password = rawSet.Password
			}
			if (proto == "ss" || proto == "shadowsocks") && cl.Method != "" && !strings.HasPrefix(rawSet.Method, "2022-") {
				node.SSMethod = cl.Method
			}
			break
		}
	}

	// Transport details
	if rawStream.WSSettings != nil {
		node.WSPath = rawStream.WSSettings.Path
		node.WSHost = rawStream.WSSettings.Host
		if node.WSHost == "" && rawStream.WSSettings.Headers != nil {
			for k, v := range rawStream.WSSettings.Headers {
				if strings.EqualFold(k, "host") && v != "" {
					node.WSHost = v
					break
				}
			}
		}
	}
	if rawStream.GRPCSettings != nil {
		node.GRPCServiceName = rawStream.GRPCSettings.ServiceName
		node.GRPCAuthority = rawStream.GRPCSettings.Authority
	}
	xh := rawStream.XHTTPSettings
	if xh == nil {
		xh = rawStream.SplitHTTPSettings
	}
	node.XHTTPPath, _ = xh["path"].(string)
	node.XHTTPHost, _ = xh["host"].(string)
	node.XHTTPMode, _ = xh["mode"].(string)
	node.SubscriptionIssue = rawStream.subscriptionIssue(network, xh)
	if settingsErr != nil || streamErr != nil {
		node.SubscriptionIssue = "无法解析入站协议或传输参数"
	}

	// Security details
	if security == "tls" && rawStream.TLSSettings != nil {
		node.SNI = strings.TrimSpace(rawStream.TLSSettings.ServerName)
		node.ALPN = rawStream.TLSSettings.ALPN
		if len(rawStream.TLSSettings.Certificates) > 0 {
			node.CertFile = rawStream.TLSSettings.Certificates[0].CertificateFile
			node.KeyFile = rawStream.TLSSettings.Certificates[0].KeyFile
		}
		if rawStream.TLSSettings.Settings != nil {
			node.Fingerprint = rawStream.TLSSettings.Settings.Fingerprint
		}
	}
	if security == "reality" && rawStream.RealitySettings != nil {
		node.RealityDest = strings.TrimSpace(rawStream.RealitySettings.Dest)
		if node.RealityDest == "" {
			node.RealityDest = strings.TrimSpace(rawStream.RealitySettings.Target)
		}
		node.RealityPrivateKey = strings.TrimSpace(rawStream.RealitySettings.PrivateKey)
		node.RealityMinClientVer = strings.TrimSpace(rawStream.RealitySettings.MinClientVer)
		if len(rawStream.RealitySettings.ServerNames) > 0 {
			node.RealityServerNames = append([]string(nil), rawStream.RealitySettings.ServerNames...)
			node.SNI = rawStream.RealitySettings.ServerNames[0]
		}
		if len(rawStream.RealitySettings.ShortIDs) > 0 {
			node.RealityShortIDs = append([]string(nil), rawStream.RealitySettings.ShortIDs...)
			node.RealityShort = rawStream.RealitySettings.ShortIDs[0]
		}
		if rawStream.RealitySettings.Settings != nil {
			node.RealityPubKey = rawStream.RealitySettings.Settings.PublicKey
			node.Fingerprint = rawStream.RealitySettings.Settings.Fingerprint
			node.RealitySpider = rawStream.RealitySettings.Settings.SpiderX
			if node.SNI == "" && rawStream.RealitySettings.Settings.ServerName != "" {
				node.SNI = rawStream.RealitySettings.Settings.ServerName
			}
		}
		if node.Fingerprint == "" {
			node.Fingerprint = "chrome"
		}
	}

	node.ExplicitSNI = strings.TrimSpace(node.SNI)
	node.SNI = node.ExplicitSNI

	// Apply plan binding public overrides (CF preferred host / Nginx 443 reverse proxy, etc.)
	if binding != nil {
		if strings.TrimSpace(binding.Remark) != "" {
			node.Name = strings.TrimSpace(binding.Remark)
		}
		if strings.TrimSpace(binding.PublicHost) != "" {
			node.Host = strings.TrimSpace(binding.PublicHost)
		}
		if binding.PublicPort > 0 {
			node.Port = binding.PublicPort
		}
		if strings.TrimSpace(binding.SNI) != "" {
			node.SNI = strings.TrimSpace(binding.SNI)
			if security == "reality" && node.SNI != node.ExplicitSNI && !matchesRealityServerName(node.SNI, node.RealityServerNames) {
				node.SubscriptionIssue = "REALITY 覆盖 SNI 必须位于入站 serverNames 允许列表中"
			}
		}
		if strings.TrimSpace(binding.WSHost) != "" {
			if node.Network == "xhttp" {
				node.XHTTPHost = strings.TrimSpace(binding.WSHost)
			} else {
				node.WSHost = strings.TrimSpace(binding.WSHost)
			}
		}
		if strings.TrimSpace(binding.WSPath) != "" {
			if node.Network == "xhttp" {
				node.XHTTPPath = strings.TrimSpace(binding.WSPath)
			} else {
				node.WSPath = strings.TrimSpace(binding.WSPath)
			}
		}
		if strings.TrimSpace(binding.Flow) != "" {
			requested := strings.TrimSpace(binding.Flow)
			if memberFound && node.Flow != requested {
				node.SubscriptionIssue = "绑定 Flow 与入站成员实际 Flow 不一致"
			}
			node.Flow = requested
		}
		if strings.TrimSpace(binding.GRPCAuthority) != "" {
			node.GRPCAuthority = strings.TrimSpace(binding.GRPCAuthority)
		}
		if strings.TrimSpace(binding.GRPCServiceName) != "" {
			node.GRPCServiceName = strings.TrimSpace(binding.GRPCServiceName)
		}
		if strings.TrimSpace(binding.GRPCUserAgent) != "" {
			node.GRPCUserAgent = strings.TrimSpace(binding.GRPCUserAgent)
		}
		switch strings.ToLower(strings.TrimSpace(binding.TLSOverride)) {
		case "tls":
			node.Security = "tls"
		case "none":
			node.Security = "none"
		}
	}

	if security == "reality" && node.Security != security {
		node.SubscriptionIssue = "REALITY 入站不能覆盖为另一种传输安全类型"
	}
	if node.Flow != "" && security == "none" {
		node.SubscriptionIssue = "Vision 需要源站 RAW + TLS/REALITY"
	}

	// A listener or panel address is a dialing fallback, never an inferred certificate name.
	if node.Security == "tls" && node.SNI == "" && (binding != nil || defaultPublicHost != "") {
		switch node.Network {
		case "ws":
			node.SNI = TLSNameFromHost(node.WSHost)
		case "xhttp":
			node.SNI = TLSNameFromHost(node.XHTTPHost)
		case "grpc":
			node.SNI = TLSNameFromHost(node.GRPCAuthority)
		}
		if node.SNI == "" {
			host := defaultPublicHost
			if binding != nil && strings.TrimSpace(binding.PublicHost) != "" {
				host = binding.PublicHost
			}
			node.SNI = TLSNameFromHost(host)
		}
	}
	if node.Network == "ws" && node.WSPath == "" {
		node.WSPath = "/"
	}
	if node.Network == "xhttp" && node.XHTTPPath == "" {
		node.XHTTPPath = "/"
	}

	return node
}

// TLSNameFromHost extracts the DNS name from a public host or transport authority.
// An IP endpoint without an explicit server name uses ordinary IP SAN verification.
func TLSNameFromHost(host string) string {
	host = strings.TrimSpace(host)
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if net.ParseIP(strings.Trim(host, "[]")) != nil || strings.ContainsAny(host, "*/:") {
		return ""
	}
	return host
}

func normalizeNetwork(net string) string {
	switch strings.ToLower(strings.TrimSpace(net)) {
	case "", "tcp", "raw":
		return "tcp"
	case "ws", "websocket":
		return "ws"
	case "grpc":
		return "grpc"
	case "xhttp", "splithttp":
		return "xhttp"
	default:
		return strings.ToLower(strings.TrimSpace(net))
	}
}

func resolveBaseHost(listen, defaultPublicHost, panelBaseURL string) string {
	if h := strings.TrimSpace(defaultPublicHost); h != "" {
		return h
	}
	l := strings.TrimSpace(listen)
	if l != "" && l != "0.0.0.0" && l != "::" && l != "127.0.0.1" && l != "::1" && l != "localhost" {
		return l
	}
	if u, err := url.Parse(panelBaseURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if l != "" {
		return l
	}
	return "127.0.0.1"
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
