package nodecatalog

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/rulesets"
)

const (
	// MaxCFPoolFetchBytes caps remote CF preferred-address downloads at 256 KiB.
	MaxCFPoolFetchBytes = 256 << 10
)

var (
	ErrInvalidAddress         = errors.New("地址格式无效")
	ErrInternalAddress        = errors.New("禁止使用内网、回环、保留或本地监听地址")
	ErrCloudflareRangeBlocked = errors.New("禁止将普通 Cloudflare 全网段（CIDR 或官方 IP 段列表）作为优选名单")
	ErrInvalidSourceURL       = errors.New("CF 地址池远端来源地址无效")
	ErrSourceHTTPSRequired    = errors.New("CF 地址池远端来源仅支持 HTTPS 协议")
	ErrSourceCredsForbidden   = errors.New("CF 地址池远端来源禁止包含用户名或密码凭据")
	ErrInvalidSourceContent   = errors.New("远端来源内容不合规，已保留上次可用版本")
	ErrEmptySourceResult      = errors.New("远端来源未返回任何可用优选地址，已保留上次可用版本")
	ErrTooManyAddresses       = fmt.Errorf("优选地址数量不能超过 %d 条", model.MaxCFPoolAddresses)
	ErrResponseTooLarge       = errors.New("远端来源响应超过 256 KiB 体积限制，已保留上次可用版本")
	ErrTooManyRedirects       = errors.New("远端来源重定向次数过多，已保留上次可用版本")
	ErrRateLimited            = errors.New("刷新过于频繁，请稍后再试")
	ErrPoolReferenced         = errors.New("当前 CF 地址池正被节点配置引用，无法清空")
	ErrCFPoolSourceChanged    = errors.New("远端来源在刷新期间已变更，已忽略旧来源结果")
)

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 {
			return true
		}
		// CGNAT 100.64.0.0/10
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
		// IETF Protocol Assignments 192.0.0.0/24
		if ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0 {
			return true
		}
		// Benchmarking / Clash fake-ip 198.18.0.0/15
		if ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
			return true
		}
		// Reserved / broadcast 240.0.0.0/4
		if ip4[0] >= 240 {
			return true
		}
	}
	return false
}

func isInternalDomainName(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return true
	}
	if h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") ||
		strings.HasSuffix(h, ".lan") ||
		strings.HasSuffix(h, ".home.arpa") {
		return true
	}
	return false
}

func isValidPublicDomain(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	if isInternalDomainName(h) {
		return false
	}
	if strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") || !strings.Contains(h, ".") {
		return false
	}
	labels := strings.Split(h, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
				continue
			}
			return false
		}
	}
	// Reject all-numeric final label (catches malformed dotted-quad strings like 1.2.3.999).
	tld := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

func stripIPv6Brackets(raw string) (string, bool) {
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		inner := raw[1 : len(raw)-1]
		if ip := net.ParseIP(inner); ip != nil && ip.To4() == nil {
			return ip.String(), true
		}
	}
	return raw, false
}

func hasControlOrWhitespace(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validatePublicHostOrIP(raw string, label string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: %s不能为空", ErrInvalidAddress, label)
	}
	if hasControlOrWhitespace(s) {
		return "", fmt.Errorf("%w: %s不能包含空白或控制字符", ErrInvalidAddress, label)
	}
	if strings.Contains(s, "://") {
		return "", fmt.Errorf("%w: %s请勿包含协议头（如 https://）", ErrInvalidAddress, label)
	}
	if strings.Contains(s, "/") {
		return "", fmt.Errorf("%w: %s不能包含网段掩码（CIDR）或路径", ErrCloudflareRangeBlocked, label)
	}
	if strings.ContainsAny(s, "?#@\\,;") {
		return "", fmt.Errorf("%w: %s包含非法字符", ErrInvalidAddress, label)
	}

	unwrapped, wasBracketedIPv6 := stripIPv6Brackets(s)
	if wasBracketedIPv6 {
		ip := net.ParseIP(unwrapped)
		if isBlockedIP(ip) {
			return "", fmt.Errorf("%w: %s不允许填写内网或本地监听地址", ErrInternalAddress, label)
		}
		return ip.String(), nil
	}
	if ip := net.ParseIP(s); ip != nil {
		if isBlockedIP(ip) {
			return "", fmt.Errorf("%w: %s不允许填写内网、回环或本地监听地址", ErrInternalAddress, label)
		}
		return ip.String(), nil
	}
	if strings.Contains(s, ":") {
		return "", fmt.Errorf("%w: %s请勿附带端口，请在端口字段单独配置", ErrInvalidAddress, label)
	}
	if isInternalDomainName(s) {
		return "", fmt.Errorf("%w: %s不允许填写本地或内网域名", ErrInternalAddress, label)
	}
	if !isValidPublicDomain(s) {
		return "", fmt.Errorf("%w: %s必须是有效的公网 IP 或完整域名", ErrInvalidAddress, label)
	}
	return strings.ToLower(s), nil
}

// ValidateCFAddress validates and normalizes one Cloudflare preferred IP or domain entry.
func ValidateCFAddress(raw string) (string, error) {
	return validatePublicHostOrIP(raw, "CF 优选地址")
}

// ValidateDirectHost validates and normalizes a direct-mode external host or IP.
func ValidateDirectHost(raw string) (string, error) {
	return validatePublicHostOrIP(raw, "直连对外地址")
}

// ValidateDomainHost validates and normalizes a business domain name (IP literals are rejected).
func ValidateDomainHost(raw string, label string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: %s不能为空", ErrInvalidAddress, label)
	}
	if hasControlOrWhitespace(s) || strings.Contains(s, "://") || strings.Contains(s, "/") || strings.ContainsAny(s, "?#@\\,;") {
		return "", fmt.Errorf("%w: %s格式无效", ErrInvalidAddress, label)
	}
	if unwrapped, ok := stripIPv6Brackets(s); ok && net.ParseIP(unwrapped) != nil {
		return "", fmt.Errorf("%w: %s必须填写域名，不能填写 IP 地址", ErrInvalidAddress, label)
	}
	if net.ParseIP(s) != nil {
		return "", fmt.Errorf("%w: %s必须填写域名，不能填写 IP 地址", ErrInvalidAddress, label)
	}
	if strings.Contains(s, ":") {
		return "", fmt.Errorf("%w: %s请勿包含端口", ErrInvalidAddress, label)
	}
	if isInternalDomainName(s) {
		return "", fmt.Errorf("%w: %s不允许使用内网或本地域名", ErrInternalAddress, label)
	}
	if !isValidPublicDomain(s) {
		return "", fmt.Errorf("%w: %s必须是有效的公网域名", ErrInvalidAddress, label)
	}
	return strings.ToLower(s), nil
}

// NormalizeManualCFAddresses validates, normalizes, and deduplicates manual/batch CF pool entries.
func NormalizeManualCFAddresses(inputs []string) ([]string, error) {
	out := make([]string, 0, len(inputs))
	seen := make(map[string]struct{}, len(inputs))
	for _, raw := range inputs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		addr, err := ValidateCFAddress(trimmed)
		if err != nil {
			return nil, err
		}
		key := strings.ToLower(addr)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, addr)
		if len(out) > model.MaxCFPoolAddresses {
			return nil, ErrTooManyAddresses
		}
	}
	return out, nil
}

// isCloudflareOfficialRangeURL blocks official Cloudflare full IP-range endpoints.
func isCloudflareOfficialRangeURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	p := strings.ToLower(strings.TrimRight(strings.TrimSpace(u.Path), "/"))
	switch host {
	case "cloudflare.com", "www.cloudflare.com":
		return p == "/ips-v4" || p == "/ips-v6" || p == "/ips" ||
			strings.HasPrefix(p, "/ips-v4/") || strings.HasPrefix(p, "/ips-v6/")
	case "api.cloudflare.com":
		return p == "/client/v4/ips" || strings.HasSuffix(p, "/ips")
	default:
		return false
	}
}

// ValidateCFPoolSourceURL validates an optional trusted HTTPS remote CF preferred-address source URL.
func ValidateCFPoolSourceURL(rawURL string) error {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return fmt.Errorf("%w: 来源地址不能为空", ErrInvalidSourceURL)
	}
	if hasControlOrWhitespace(s) {
		return fmt.Errorf("%w: 来源地址不能包含空白或控制字符", ErrInvalidSourceURL)
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: 请填写合法的 HTTPS URL", ErrInvalidSourceURL)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return ErrSourceHTTPSRequired
	}
	if u.User != nil {
		return ErrSourceCredsForbidden
	}
	if err := rulesets.ValidateUpstreamURLSyntax(s); err != nil {
		return err
	}
	if isCloudflareOfficialRangeURL(u) {
		return ErrCloudflareRangeBlocked
	}
	return nil
}

// SanitizeURLForError returns a safe URL string stripped of credentials, query parameters, and fragments.
func SanitizeURLForError(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return "(invalid-url)"
	}
	clean := url.URL{
		Scheme: strings.ToLower(u.Scheme),
		Host:   u.Host,
		Path:   u.Path,
	}
	return clean.String()
}

// ParseRemoteCFAddresses strictly extracts only valid public preferred CF IP/domain addresses
// from remote plain-text responses, rejecting HTML/JSON/binary/CIDR/internal/garbage payloads.
func ParseRemoteCFAddresses(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return nil, ErrEmptySourceResult
	}
	if len(raw) > MaxCFPoolFetchBytes {
		return nil, ErrResponseTooLarge
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, fmt.Errorf("%w: 检测到非法二进制内容", ErrInvalidSourceContent)
	}

	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	trimmedAll := bytes.TrimSpace(cleaned)
	if len(trimmedAll) == 0 {
		return nil, ErrEmptySourceResult
	}

	sampleLen := len(trimmedAll)
	if sampleLen > 4096 {
		sampleLen = 4096
	}
	lowerSample := strings.ToLower(string(trimmedAll[:sampleLen]))
	for _, badPrefix := range []string{"<!doctype", "<html", "<head", "<body", "<title", "<script", "<style", "<?xml", "{", "["} {
		if strings.HasPrefix(lowerSample, badPrefix) {
			return nil, fmt.Errorf("%w: 检测到 HTML/JSON/XML 响应而非纯地址列表", ErrInvalidSourceContent)
		}
	}
	for _, htmlTag := range []string{"<html", "</html>", "<body", "</body>", "<!doctype html", "<title>", "<script"} {
		if strings.Contains(lowerSample, htmlTag) {
			return nil, fmt.Errorf("%w: 检测到 HTML 标签", ErrInvalidSourceContent)
		}
	}

	scanner := bufio.NewScanner(bytes.NewReader(cleaned))
	scanner.Buffer(make([]byte, 16*1024), 64*1024)

	out := make([]string, 0, 16)
	seen := make(map[string]struct{}, 16)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Strip inline remark/comment completely: parse addresses ONLY, never adopt remote remarks.
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
			if line == "" {
				continue
			}
		}
		if strings.ContainsAny(line, "<>{}") || strings.Contains(line, "://") {
			return nil, fmt.Errorf("%w: 包含非法结构或 URL 内容", ErrInvalidSourceContent)
		}
		if strings.Contains(line, "/") {
			return nil, ErrCloudflareRangeBlocked
		}
		// Allow plain CSV rows like "198.51.100.1,42ms" by extracting only the first address column.
		token := line
		if commaIdx := strings.IndexByte(line, ','); commaIdx >= 0 {
			token = strings.TrimSpace(line[:commaIdx])
		}
		addr, err := ValidateCFAddress(token)
		if err != nil {
			if errors.Is(err, ErrCloudflareRangeBlocked) {
				return nil, ErrCloudflareRangeBlocked
			}
			if errors.Is(err, ErrInternalAddress) {
				return nil, fmt.Errorf("%w: 包含内网或保留地址", ErrInvalidSourceContent)
			}
			return nil, fmt.Errorf("%w: 存在非法的地址行", ErrInvalidSourceContent)
		}
		key := strings.ToLower(addr)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, addr)
		if len(out) > model.MaxCFPoolAddresses {
			return nil, fmt.Errorf("%w: 远端列表超过 %d 条上限，疑似非优选名单", ErrInvalidSourceContent, model.MaxCFPoolAddresses)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("%w: 读取内容失败", ErrInvalidSourceContent)
	}
	if len(out) == 0 {
		return nil, ErrEmptySourceResult
	}
	return out, nil
}

// ValidateLegacyBindings performs non-breaking sanity validation on legacy PlanInboundBinding rows
// while preserving full compatibility with existing unmigrated plans (including empty PublicHost fallback).
func ValidateLegacyBindings(bindings []model.PlanInboundBinding) error {
	for i, b := range bindings {
		if b.InboundID < 1 {
			return fmt.Errorf("第 %d 条绑定入站 ID 必须大于 0", i+1)
		}
		if b.PublicPort < 0 || b.PublicPort > 65535 {
			return fmt.Errorf("第 %d 条绑定的对外端口必须在 0-65535 之间", i+1)
		}
		tlsVal := strings.ToLower(strings.TrimSpace(b.TLSOverride))
		if tlsVal != "" && tlsVal != "tls" && tlsVal != "none" {
			return fmt.Errorf("第 %d 条绑定的 TLS 覆盖仅支持留空、tls 或 none", i+1)
		}
		host := strings.TrimSpace(b.PublicHost)
		if host != "" {
			if hasControlOrWhitespace(host) || strings.Contains(host, "://") || strings.Contains(host, "/") {
				return fmt.Errorf("第 %d 条绑定的对外主机格式无效，请勿包含协议头、路径或空白字符", i+1)
			}
			if _, isBracketedV6 := stripIPv6Brackets(host); !isBracketedV6 && net.ParseIP(host) == nil && strings.Contains(host, ":") {
				return fmt.Errorf("第 %d 条绑定的对外主机请勿附带端口，请填写到对外端口字段", i+1)
			}
		}
	}
	return nil
}
