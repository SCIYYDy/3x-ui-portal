package server

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/SCIYYDy/3x-ui-portal/internal/nodecatalog"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// Shared with the Vue form. The empty network denotes a protocol with no
// selectable Xray transport, including independently served protocols.
//
//go:embed inbound_combinations.json
var combinationJSON []byte
var inboundCombinations = func() map[string]map[string][]string {
	var options map[string]map[string][]string
	if err := json.Unmarshal(combinationJSON, &options); err != nil {
		panic(err)
	}
	return options
}()

type inboundObject = map[string]any

func readObject(raw string) (inboundObject, error) {
	obj := inboundObject{}
	if raw == "" {
		return obj, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if !json.Valid([]byte(raw)) || dec.Decode(&obj) != nil || obj == nil {
		return nil, errors.New("需要 JSON 对象")
	}
	return obj, nil
}

func textField(obj inboundObject, key string) string {
	s, _ := obj[key].(string)
	return strings.TrimSpace(s)
}

func objField(obj inboundObject, key string) inboundObject {
	field, _ := obj[key].(map[string]any)
	return field
}

// Traffic counters change independently of configuration. Compare only the
// editable fields before applying a form opened against an earlier snapshot.
func inboundRevision(in xui.Inbound) string {
	settings, _ := readObject(in.Settings)
	delete(settings, "clients")
	delete(settings, "peers")
	values := []any{in.Protocol, in.Remark, in.Listen, in.Port, in.Enable, in.Total, in.ExpiryTime,
		settings, in.StreamSettings, in.Sniffing, in.PanelOptions}
	data, _ := json.Marshal(values)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func prepareInbound(req adminInboundRequest, existing *xui.Inbound) (xui.InboundMutation, error) {
	var mut xui.InboundMutation
	var err error
	if _, known := inboundCombinations[req.Protocol]; known && req.RawSettings != "" && !req.Native {
		switch req.Protocol {
		case "vless", "vmess", "shadowsocks", "trojan":
			req.Native = req.Network == "xdrive" || req.Network == "httpupgrade" || req.Network == "kcp"
		default:
			req.Native = true
		}
	}
	if !req.Native {
		// The original flat request is still accepted for its four protocols.
		// Validate the resulting wire values, including any raw overrides.
		if req.Protocol == "shadowsocks" && req.RawSettings == "" && strings.TrimSpace(req.SSPassword) == "" {
			if existing != nil {
				settings, _ := readObject(existing.Settings)
				req.SSPassword = textField(settings, "password")
				if req.SSMethod == "" {
					req.SSMethod = textField(settings, "method")
				}
			} else {
				size := 32
				if req.SSMethod == "2022-blake3-aes-128-gcm" {
					size = 16
				}
				secret := make([]byte, size)
				if _, err := rand.Read(secret); err != nil {
					return mut, err
				}
				req.SSPassword = base64.StdEncoding.EncodeToString(secret)
			}
		}
		mut, err = buildInboundMutation(req, true, existing == nil)
		if err != nil {
			return mut, err
		}
		if existing != nil && existing.Protocol == mut.Protocol {
			mut.Settings = mergeLegacyObject(existing.Settings, mut.Settings, req.RawSettings != "", false)
			mut.StreamSettings = mergeLegacyObject(existing.StreamSettings, mut.StreamSettings, req.RawStreamSettings != "", true)
			if req.RawSniffing == "" {
				mut.Sniffing = existing.Sniffing
			}
		}
	} else {
		enable := true
		if existing != nil {
			enable = existing.Enable
		}
		if req.Enable != nil {
			enable = *req.Enable
		}
		mut = xui.InboundMutation{Protocol: req.Protocol, Port: req.Port, Remark: strings.TrimSpace(req.Remark),
			Enable: enable, Listen: strings.TrimSpace(req.Listen), Total: req.Total, ExpiryTime: req.ExpiryTime,
			Settings: req.RawSettings, StreamSettings: req.RawStreamSettings, Sniffing: req.RawSniffing,
			PanelOptions: xui.InboundPanelOptions(req.PanelOptions)}
		if len(mut.PanelOptions) != len(req.PanelOptions) {
			return mut, errors.New("不支持的面板参数")
		}
		if existing == nil && mut.Sniffing == "" && xui.InboundSupportsSniffing(mut.Protocol) {
			mut.Sniffing = `{"enabled":false}`
		}
		if existing != nil {
			if existing.Protocol != mut.Protocol {
				return mut, errors.New("已有入站的协议不能修改")
			}
			if req.RawSettings == "" {
				mut.Settings = existing.Settings
			}
			if req.RawStreamSettings == "" {
				mut.StreamSettings = existing.StreamSettings
			}
			if req.RawSniffing == "" {
				mut.Sniffing = existing.Sniffing
			}
		}
	}
	minPort := 1
	if strings.HasPrefix(mut.Listen, "/") || strings.HasPrefix(mut.Listen, "@") ||
		(existing != nil && existing.Port == 0 && strings.TrimSpace(existing.Listen) == mut.Listen && existing.Protocol == mut.Protocol) {
		minPort = 0
	}
	if mut.Port < minPort || mut.Port > 65535 {
		return mut, fmt.Errorf("监听端口必须为 %d 至 65535 的整数", minPort)
	}
	if mut.Total < 0 {
		return mut, errors.New("总流量不能为负")
	}
	// An advanced edit may omit the stored REALITY client version. Validate
	// the merged wire document, since serializing that merge can also change
	// the order of case-insensitive JSON fields.
	if existing != nil && req.RawStreamSettings != "" {
		mut.StreamSettings = xui.MergeInboundStreamSettingsPreservingReality(existing.StreamSettings, mut.StreamSettings)
	}
	if err := validateXHTTPDownload(mut.StreamSettings); err != nil {
		return mut, err
	}
	if existing != nil && req.Native && req.RawSettings == "" && req.RawStreamSettings == "" && req.RawSniffing == "" {
		return mut, nil
	}
	settings, err := readObject(mut.Settings)
	if err != nil {
		return mut, fmt.Errorf("settings: %w", err)
	}
	stream, err := readObject(mut.StreamSettings)
	if err != nil {
		return mut, fmt.Errorf("streamSettings: %w", err)
	}
	if _, err = readObject(mut.Sniffing); err != nil {
		return mut, fmt.Errorf("sniffing: %w", err)
	}
	if !xui.InboundSupportsSniffing(mut.Protocol) {
		mut.Sniffing = ""
	}
	if existing == nil {
		for _, key := range []string{"clients", "peers"} {
			if v, ok := settings[key]; ok {
				list, ok := v.([]any)
				if !ok || len(list) != 0 {
					return mut, errors.New("创建入站时请留空 clients 和 peers")
				}
			}
		}
	}
	if err = checkInboundStream(mut.Protocol, settings, stream, req.Native); err != nil {
		return mut, err
	}
	if req.Native && (existing == nil || req.RawSettings != "") {
		if err = checkProtocolSettings(mut.Protocol, settings, existing == nil); err != nil {
			return mut, err
		}
		b, err := json.Marshal(settings)
		if err != nil {
			return mut, err
		}
		mut.Settings = string(b)
	}
	return mut, nil
}

func mergeLegacyObject(oldRaw, newRaw string, override, stream bool) string {
	if override {
		return newRaw
	}
	old, err := readObject(oldRaw)
	if err != nil {
		return newRaw
	}
	next, err := readObject(newRaw)
	if err != nil {
		return newRaw
	}
	if stream {
		// The flat request supplies network. Older panel snapshots also use method.
		if method := textField(old, "method"); method != "" {
			if method != textField(next, "network") {
				delete(old, method+"Settings")
			}
			delete(old, "method")
		}
		for _, key := range []string{"network", "security"} {
			if v := textField(old, key); v != "" && v != textField(next, key) {
				delete(old, v+"Settings")
			}
		}
	}
	var merge func(inboundObject, inboundObject)
	merge = func(target, patch inboundObject) {
		for k, v := range patch {
			if a, b := objField(target, k), objField(patch, k); a != nil && b != nil {
				merge(a, b)
				continue
			}
			if k == "certificates" {
				prior, _ := target[k].([]any)
				next, _ := v.([]any)
				if len(prior) > 0 && len(next) <= 1 {
					if len(next) == 0 {
						continue
					}
					first, ok := prior[0].(map[string]any)
					fields, valid := next[0].(map[string]any)
					if ok && valid {
						merge(first, fields)
						continue
					}
				}
			}
			if _, exists := target[k]; exists && k == "fallbacks" {
				continue
			}
			target[k] = v
		}
	}
	merge(old, next)
	b, _ := json.Marshal(old)
	return string(b)
}

func validateXHTTPDownload(raw string) error {
	if raw == "" {
		return nil
	}
	// Decode the same wire fields as Xray, including case-insensitive JSON
	// names and the older splithttpSettings alias. Both can appear in advanced JSON.
	type xhttpConfig struct {
		Mode             string           `json:"mode"`
		Extra            json.RawMessage  `json:"extra"`
		DownloadSettings *json.RawMessage `json:"downloadSettings"`
	}
	var stream struct {
		XHTTP     *xhttpConfig `json:"xhttpSettings"`
		SplitHTTP *xhttpConfig `json:"splithttpSettings"`
	}
	if err := json.Unmarshal([]byte(raw), &stream); err != nil {
		return fmt.Errorf("streamSettings: %w", err)
	}
	cfg := stream.XHTTP
	if cfg == nil {
		cfg = stream.SplitHTTP
	}
	if cfg == nil {
		return nil
	}
	download := cfg.DownloadSettings
	if cfg.Extra != nil {
		// extra replaces the outer transport options except host, path and mode.
		var wrapped xhttpConfig
		if err := json.Unmarshal(cfg.Extra, &wrapped); err != nil {
			return errors.New("xhttpSettings.extra 需要 JSON 对象或 null")
		}
		download = wrapped.DownloadSettings
	}
	if cfg.Mode == "stream-one" && download != nil {
		return errors.New("xhttpSettings.downloadSettings 与 stream-one 不兼容")
	}
	return nil
}

func checkInboundStream(protocol string, settings, stream inboundObject, native bool) error {
	options, ok := inboundCombinations[protocol]
	if !ok {
		return fmt.Errorf("未知的入站协议 %q", protocol)
	}
	network := textField(stream, "network")
	if method := textField(stream, "method"); method != "" {
		if network != "" && network != method {
			return errors.New("network 与 method 不一致")
		}
		network = method
	}
	security := textField(stream, "security")
	if security == "" {
		security = "none"
	}
	switch network {
	case "raw":
		network = "tcp"
	case "splithttp":
		network = "xhttp"
	}
	if !slices.Contains(options[network], security) {
		return fmt.Errorf("协议 %s 不支持传输 %q 与安全模式 %s 的组合", protocol, network, security)
	}
	if protocol == "shadowsocks" && security == "reality" && textField(settings, "network") != "tcp" {
		return errors.New("Shadowsocks REALITY 仅支持 TCP")
	}
	for _, k := range []string{"tcp", "ws", "grpc", "xhttp", "httpupgrade", "kcp", "xdrive", "masque", "hysteria", "tls", "reality"} {
		if _, present := stream[k+"Settings"]; present && k != network && k != security {
			return fmt.Errorf("请移除当前组合未使用的 %sSettings", k)
		}
	}
	if network == "xdrive" {
		if decryption := textField(settings, "decryption"); decryption == "" || decryption == "none" {
			return errors.New("XDRIVE 需要启用 VLESS 加密并提供 decryption")
		}
		xd := objField(stream, "xdriveSettings")
		switch textField(xd, "service") {
		case "local", "google-drive":
			if textField(xd, "remoteFolder") == "" {
				return errors.New("XDRIVE 需要存储目录或共享目录 ID")
			}
			if textField(xd, "service") == "google-drive" {
				items, _ := xd["secrets"].([]any)
				if len(items) != 3 {
					return errors.New("Google Drive 需要三项存储凭据")
				}
			}
		case "template", "s3":
			if objField(xd, textField(xd, "service")) == nil {
				return errors.New("缺少 XDRIVE 存储配置")
			}
		default:
			return errors.New("未知的 XDRIVE 存储服务")
		}
	}
	if network == "" && protocol != "tunnel" && protocol != "wireguard" && len(stream) != 0 {
		return errors.New("此协议使用原生服务，不接受 streamSettings")
	}
	if security == "tls" {
		certs, _ := objField(stream, "tlsSettings")["certificates"].([]any)
		serverCert := false
		for _, c := range certs {
			cert, _ := c.(map[string]any)
			verify := textField(cert, "usage") == "verify"
			file := textField(cert, "certificateFile") != "" && (verify || textField(cert, "keyFile") != "")
			inline := hasStrings(cert["certificate"]) && (verify || hasStrings(cert["key"]))
			if !file && !inline {
				return errors.New("TLS 证书与私钥必须成对提供，支持路径和 PEM 行数组")
			}
			serverCert = serverCert || !verify
		}
		if !serverCert {
			return errors.New("TLS 需要服务端证书")
		}
	}
	if security == "reality" && native {
		r := objField(stream, "realitySettings")
		k, err := base64.RawURLEncoding.DecodeString(textField(r, "privateKey"))
		if err != nil || len(k) != 32 || !hasStrings(r["serverNames"]) {
			return errors.New("REALITY 需要 32 字节私钥和 serverNames")
		}
		target := textField(r, "target")
		if target == "" {
			target = textField(r, "dest")
		}
		if !strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "@") {
			port := target
			if strings.Contains(target, ":") {
				_, port, err = net.SplitHostPort(target)
			}
			n, e := strconv.Atoi(port)
			if err != nil || e != nil || n < 1 || n > 65535 {
				return errors.New("REALITY 目标需要有效端口或 Unix 套接字")
			}
		}
		ids, ok := r["shortIds"].([]any)
		if !ok || len(ids) == 0 {
			return errors.New("REALITY 需要 shortIds")
		}
		for _, id := range ids {
			s, ok := id.(string)
			_, err := hex.DecodeString(s)
			if !ok || err != nil || len(s) > 16 {
				return errors.New("Short ID 必须是最多 8 字节的十六进制")
			}
		}
	}
	if fallbacks, ok := settings["fallbacks"].([]any); ok && len(fallbacks) > 0 && (network != "tcp" || security == "none" || (protocol != "vless" && protocol != "trojan") || (protocol == "vless" && textField(settings, "decryption") != "none")) {
		return errors.New("fallbacks 需要未启用 VLESS 加密的 TCP TLS 或 REALITY 入站")
	}
	return nil
}

func hasStrings(v any) bool {
	values, ok := v.([]any)
	if !ok {
		return false
	}
	for _, v := range values {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

func checkProtocolSettings(protocol string, s inboundObject, creating bool) error {
	switch protocol {
	case "vless":
		if textField(s, "decryption") == "" {
			return errors.New("VLESS 需要 decryption")
		}
	case "hysteria":
		if fmt.Sprint(s["version"]) != "2" {
			return errors.New("Hysteria 需要 version 2")
		}
	case "shadowsocks":
		method, pw := textField(s, "method"), textField(s, "password")
		if method == "" || pw == "" {
			return errors.New("Shadowsocks 需要加密方式和服务端密码")
		}
		if !slices.Contains([]string{"aes-128-gcm", "aes-256-gcm", "chacha20-poly1305", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305", "2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm"}, method) {
			return errors.New("此加密方式不适用于 Shadowsocks 入站")
		}
		if strings.HasPrefix(method, "2022-") {
			size := 32
			if method == "2022-blake3-aes-128-gcm" {
				size = 16
			}
			key, err := base64.StdEncoding.DecodeString(pw)
			if err != nil || len(key) != size {
				return fmt.Errorf("此 Shadowsocks 方式需要 %d 字节的 Base64 密钥", size)
			}
		}
	case "wireguard", "amneziawg":
		server, key := s, "secretKey"
		if protocol == "amneziawg" {
			server = objField(s, "server")
			key = "privateKey"
		}
		if server == nil {
			// 3x-ui generates the complete server identity and obfuscation defaults.
			if protocol == "amneziawg" && creating {
				return nil
			}
			return errors.New("缺少服务端设置 server")
		}
		value := textField(server, key)
		if creating && value == "" {
			pair, err := ecdh.X25519().GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			server[key] = base64.StdEncoding.EncodeToString(pair.Bytes())
			value = textField(server, key)
		}
		raw, err := base64.StdEncoding.DecodeString(value)
		if err != nil || len(raw) != 32 {
			return errors.New("服务端 WireGuard 私钥需要 32 字节 Base64")
		}
		if protocol == "amneziawg" {
			priv, err := ecdh.X25519().NewPrivateKey(raw)
			if err != nil {
				return err
			}
			server["publicKey"] = base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())
		}
	case "mtproto":
		if textField(s, "fakeTlsDomain") == "" {
			return errors.New("MTProto 需要 Fake TLS 域名")
		}
	case "tuic":
		server := objField(s, "server")
		if server == nil {
			server = s
		} // Older TUIC rows store server fields at the top level.
		if textField(server, "certificate") == "" || textField(server, "private_key") == "" {
			return errors.New("TUIC 需要服务端证书和私钥（路径或 PEM）")
		}
	case "mixed", "http":
		if protocol == "mixed" && textField(s, "auth") != "noauth" && textField(s, "auth") != "password" {
			return errors.New("Mixed 需要选择认证方式")
		}
		accounts, ok := s["accounts"].([]any)
		if !ok || (protocol == "mixed" && textField(s, "auth") == "password" && len(accounts) == 0) {
			return errors.New("请配置代理账号")
		}
		for _, v := range accounts {
			a, _ := v.(map[string]any)
			if textField(a, "user") == "" || textField(a, "pass") == "" {
				return errors.New("代理账号需要用户名和密码")
			}
		}
	case "tun":
		if textField(s, "name") == "" {
			return errors.New("TUN 需要接口名称")
		}
	case "masque":
		if !hasStrings(s["address"]) {
			return errors.New("MASQUE 需要隧道地址前缀")
		}
	}
	return nil
}

// Portal edits preserve the panel's members. A transport edit must not silently
// turn a valid Vision client or a published Flow mapping into plaintext Vision.
func (s *Server) checkInboundFlowChange(ctx context.Context, in xui.Inbound, mut xui.InboundMutation) error {
	if in.Protocol != "vless" {
		return nil
	}
	candidate := in
	candidate.Settings = xui.MergeInboundSettingsPreservingClients(in.Settings, mut.Settings)
	candidate.StreamSettings = mut.StreamSettings
	next := nodecatalog.ParseOrigin(candidate)
	prev := nodecatalog.ParseOrigin(in)
	if next.RequiresVLESSEncryption || (next.Network == "tcp" && (next.Security == "tls" || next.Security == "reality")) ||
		(next.Network == prev.Network && next.Security == prev.Security && next.RequiresVLESSEncryption == prev.RequiresVLESSEncryption) {
		return nil
	}
	const reason = "此入站已有 Vision 成员或已发布的 Flow；请先调整对应配置，再修改 RAW/TCP 或 TLS/REALITY"
	var members struct{ Clients []struct{ Flow string } }
	if err := json.Unmarshal([]byte(candidate.Settings), &members); err == nil {
		for _, client := range members.Clients {
			if client.Flow == "xtls-rprx-vision" {
				return errors.New(reason)
			}
		}
	}
	catalog, err := s.store.GetNodeCatalog(ctx)
	if err != nil {
		return fmt.Errorf("读取节点配置失败: %w", err)
	}
	if catalog.Entries[in.ID].Overrides.Flow != "" {
		return errors.New(reason)
	}
	plans, err := s.store.ListPlans(ctx)
	if err != nil {
		return fmt.Errorf("读取套餐配置失败: %w", err)
	}
	for _, plan := range plans {
		for _, b := range plan.InboundBindings {
			if b.InboundID == in.ID && b.Flow != "" {
				return errors.New(reason)
			}
		}
	}
	return nil
}
