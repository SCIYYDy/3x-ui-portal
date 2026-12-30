package sub

import (
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

// RuleValidationError describes a single validation issue on a custom rule line or ruleset entry.
type RuleValidationError struct {
	Line    int    `json:"line"`
	Raw     string `json:"raw,omitempty"`
	Message string `json:"message"`
}

// RuleValidationResult captures normalized rules, dedup count, and validation errors.
type RuleValidationResult struct {
	NormalizedTemplate string                `json:"normalized_template"`
	ValidRuleCount     int                   `json:"valid_rule_count"`
	DedupRemoved       int                   `json:"dedup_removed"`
	Errors             []RuleValidationError `json:"errors,omitempty"`
}

var (
	allowedMihomoRuleTypes = map[string]bool{
		"DOMAIN":         true,
		"DOMAIN-SUFFIX":  true,
		"DOMAIN-KEYWORD": true,
		"DOMAIN-REGEX":   true,
		"GEOSITE":        true,
		"IP-CIDR":        true,
		"IP-CIDR6":       true,
		"SRC-IP-CIDR":    true,
		"IP-ASN":         true,
		"GEOIP":          true,
		"DST-PORT":       true,
		"SRC-PORT":       true,
		"IN-PORT":        true,
		"PROCESS-NAME":   true,
		"PROCESS-PATH":   true,
		"RULE-SET":       true,
		"MATCH":          true,
	}

	noResolveAllowedTypes = map[string]bool{
		"IP-CIDR":     true,
		"IP-CIDR6":    true,
		"SRC-IP-CIDR": true,
		"IP-ASN":      true,
		"GEOIP":       true,
		"RULE-SET":    true,
	}

	geoIdentRe = regexp.MustCompile(`^[A-Za-z0-9_!-]+$`)
)

// ValidateClashRulesets validates candidate hosted rulesets (names, uniqueness, behavior, target, source).
func ValidateClashRulesets(settings model.SiteSettings) []RuleValidationError {
	targets := ValidClashRuleTargetsFromSettings(settings)
	validTargets, targetNames := targetLookup(targets)

	seen := make(map[string]int, len(settings.ClashRulesets))
	var errs []RuleValidationError

	for i, rs := range settings.ClashRulesets {
		idx := i + 1
		rawName := strings.TrimSpace(rs.Name)
		lowerName := strings.ToLower(rawName)
		if lowerName == "" || !model.IsValidClashRulesetName(lowerName) {
			errs = append(errs, RuleValidationError{
				Line:    0,
				Raw:     rawName,
				Message: fmt.Sprintf("第 %d 个托管规则集名称 %q 无效（仅支持小写字母、数字、-、_，首字符为字母或数字，最长 32 位）", idx, rawName),
			})
			continue
		}
		if prevIdx, dup := seen[lowerName]; dup {
			errs = append(errs, RuleValidationError{
				Line:    0,
				Raw:     lowerName,
				Message: fmt.Sprintf("托管规则集名称 %q 重复（第 %d 项与第 %d 项重名）", lowerName, prevIdx, idx),
			})
			continue
		}
		seen[lowerName] = idx

		behavior := strings.ToLower(strings.TrimSpace(rs.Behavior))
		if !model.IsValidClashRulesetBehavior(behavior) {
			errs = append(errs, RuleValidationError{
				Line:    0,
				Raw:     lowerName,
				Message: fmt.Sprintf("托管规则集 %q 的行为类型 %q 无效（仅支持 domain / ipcidr / classical）", lowerName, rs.Behavior),
			})
		}

		target := strings.TrimSpace(rs.Target)
		if target == "" {
			target = model.DefaultClashRulesetTarget(lowerName)
		}
		if !validTargets[target] {
			errs = append(errs, RuleValidationError{
				Line:    0,
				Raw:     lowerName,
				Message: fmt.Sprintf("托管规则集 %q 的目标策略组错误：%s", lowerName, formatInvalidTargetMessage(target, targetNames)),
			})
		}

		source := strings.ToLower(strings.TrimSpace(rs.Source))
		if source != "" && source != model.ClashRulesetSourceURL && source != model.ClashRulesetSourceUploaded {
			errs = append(errs, RuleValidationError{
				Line:    0,
				Raw:     lowerName,
				Message: fmt.Sprintf("托管规则集 %q 的来源方式 %q 无效（仅支持 url / uploaded）", lowerName, rs.Source),
			})
		}
		if source != model.ClashRulesetSourceUploaded && strings.TrimSpace(rs.UpstreamURL) == "" {
			errs = append(errs, RuleValidationError{
				Line:    0,
				Raw:     lowerName,
				Message: fmt.Sprintf("托管规则集 %q 为地址同步模式，上游 URL 不能为空", lowerName),
			})
		}
	}

	return errs
}

// ValidateAndNormalizeCustomRules strictly validates Mihomo custom rules against candidate SiteSettings,
// removes exact duplicates (keeping first occurrence), and rejects conflicting rules.
func ValidateAndNormalizeCustomRules(settings model.SiteSettings) RuleValidationResult {
	targets := ValidClashRuleTargetsFromSettings(settings)
	validTargets, targetNames := targetLookup(targets)

	mode := strings.ToLower(strings.TrimSpace(settings.ClashRulesetMode))
	if mode != model.ClashRulesetModeManual {
		mode = model.ClashRulesetModeManaged
	}

	rulesetsByName := make(map[string]model.ClashRulesetConfig, len(settings.ClashRulesets))
	for _, rs := range settings.ClashRulesets {
		name := strings.ToLower(strings.TrimSpace(rs.Name))
		if model.IsValidClashRulesetName(name) {
			if _, exists := rulesetsByName[name]; !exists {
				rulesetsByName[name] = rs
			}
		}
	}

	type seenEntry struct {
		firstLine int
		target    string
		noResolve bool
		fullKey   string
	}
	seenCond := make(map[string]seenEntry)

	rawLines := strings.Split(settings.ClashRulesTemplate, "\n")
	outLines := make([]string, 0, len(rawLines))
	var res RuleValidationResult

	for idx, rawLine := range rawLines {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			outLines = append(outLines, strings.TrimSuffix(rawLine, "\r"))
			continue
		}

		cleaned := cleanRuleLinePrefixAndQuotes(trimmed)
		if cleaned == "" {
			continue
		}

		parts := strings.Split(cleaned, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}

		ruleType := strings.ToUpper(parts[0])
		if !allowedMihomoRuleTypes[ruleType] {
			res.Errors = append(res.Errors, RuleValidationError{
				Line:    lineNo,
				Raw:     trimmed,
				Message: fmt.Sprintf("第 %d 行：不支持的规则类型 %q", lineNo, parts[0]),
			})
			continue
		}

		if ruleType == "MATCH" {
			if len(parts) != 2 || parts[1] == "" {
				res.Errors = append(res.Errors, RuleValidationError{
					Line:    lineNo,
					Raw:     trimmed,
					Message: fmt.Sprintf("第 %d 行：MATCH 规则必须为 2 段格式（MATCH,目标策略组）", lineNo),
				})
				continue
			}
			target := parts[1]
			if !validTargets[target] {
				res.Errors = append(res.Errors, RuleValidationError{
					Line:    lineNo,
					Raw:     trimmed,
					Message: fmt.Sprintf("第 %d 行：%s", lineNo, formatInvalidTargetMessage(target, targetNames)),
				})
				continue
			}

			condKey := "MATCH"
			fullKey := "MATCH," + target
			if prev, exists := seenCond[condKey]; exists {
				if prev.fullKey == fullKey {
					res.DedupRemoved++
					continue
				}
				res.Errors = append(res.Errors, RuleValidationError{
					Line:    lineNo,
					Raw:     trimmed,
					Message: fmt.Sprintf("第 %d 行与第 %d 行匹配条件冲突（MATCH 目标分别为 %q 与 %q），请保留其一", lineNo, prev.firstLine, prev.target, target),
				})
				continue
			}
			seenCond[condKey] = seenEntry{
				firstLine: lineNo,
				target:    target,
				fullKey:   fullKey,
			}
			outLines = append(outLines, fullKey)
			res.ValidRuleCount++
			continue
		}

		// Non-MATCH rules: 3 or 4 segments
		if len(parts) < 3 || len(parts) > 4 {
			res.Errors = append(res.Errors, RuleValidationError{
				Line:    lineNo,
				Raw:     trimmed,
				Message: fmt.Sprintf("第 %d 行：规则分段数无效（应为 3 段 TYPE,VALUE,TARGET 或 4 段含 no-resolve，当前 %d 段）", lineNo, len(parts)),
			})
			continue
		}

		val := parts[1]
		target := parts[2]
		hasNoResolve := false
		if len(parts) == 4 {
			opt := strings.ToLower(parts[3])
			if opt != "no-resolve" {
				res.Errors = append(res.Errors, RuleValidationError{
					Line:    lineNo,
					Raw:     trimmed,
					Message: fmt.Sprintf("第 %d 行：第 4 段仅允许为 no-resolve，不能为 %q", lineNo, parts[3]),
				})
				continue
			}
			if !noResolveAllowedTypes[ruleType] {
				res.Errors = append(res.Errors, RuleValidationError{
					Line:    lineNo,
					Raw:     trimmed,
					Message: fmt.Sprintf("第 %d 行：规则类型 %s 不支持 no-resolve 参数", lineNo, ruleType),
				})
				continue
			}
			hasNoResolve = true
		}

		normValForKey, canonicalVal, valErr := validateRuleValue(ruleType, val, mode, rulesetsByName)
		if valErr != "" {
			res.Errors = append(res.Errors, RuleValidationError{
				Line:    lineNo,
				Raw:     trimmed,
				Message: fmt.Sprintf("第 %d 行：%s", lineNo, valErr),
			})
			continue
		}

		if !validTargets[target] {
			res.Errors = append(res.Errors, RuleValidationError{
				Line:    lineNo,
				Raw:     trimmed,
				Message: fmt.Sprintf("第 %d 行：%s", lineNo, formatInvalidTargetMessage(target, targetNames)),
			})
			continue
		}

		condKey := ruleType + "," + normValForKey
		canonicalLine := ruleType + "," + canonicalVal + "," + target
		fullKey := condKey + "," + target
		if hasNoResolve {
			canonicalLine += ",no-resolve"
			fullKey += ",no-resolve"
		}

		if prev, exists := seenCond[condKey]; exists {
			if prev.fullKey == fullKey {
				res.DedupRemoved++
				continue
			}
			if prev.target != target {
				res.Errors = append(res.Errors, RuleValidationError{
					Line:    lineNo,
					Raw:     trimmed,
					Message: fmt.Sprintf("第 %d 行与第 %d 行匹配条件冲突（目标分别为 %q 与 %q），请保留其一", lineNo, prev.firstLine, prev.target, target),
				})
			} else {
				res.Errors = append(res.Errors, RuleValidationError{
					Line:    lineNo,
					Raw:     trimmed,
					Message: fmt.Sprintf("第 %d 行与第 %d 行匹配条件重复但 no-resolve 选项不一致，请保留其一", lineNo, prev.firstLine),
				})
			}
			continue
		}

		seenCond[condKey] = seenEntry{
			firstLine: lineNo,
			target:    target,
			noResolve: hasNoResolve,
			fullKey:   fullKey,
		}
		outLines = append(outLines, canonicalLine)
		res.ValidRuleCount++
	}

	res.NormalizedTemplate = strings.Join(outLines, "\n")
	return res
}

// DryRunClashSettings generates a complete Clash YAML with a mock node and all enabled hosted rulesets
// from candidate settings, parses it with yaml.v3, and verifies that every rule target exists in
// proxy-groups or built-in actions and every RULE-SET exists in rule-providers.
func DryRunClashSettings(settings model.SiteSettings) error {
	mockNode := xui.ParsedNode{
		InboundID: 1,
		Name:      "dryrun-node",
		Protocol:  "vless",
		Host:      "edge.example.com",
		Port:      443,
		UUID:      "00000000-0000-0000-0000-000000000001",
		Network:   "tcp",
		Security:  "tls",
		SNI:       "edge.example.com",
	}

	var providers []RuleProviderSpec
	if strings.EqualFold(strings.TrimSpace(settings.ClashRulesetMode), model.ClashRulesetModeManaged) ||
		strings.TrimSpace(settings.ClashRulesetMode) == "" {
		intervalSec := 86400
		if settings.ClashRulesetSyncHours > 0 {
			intervalSec = settings.ClashRulesetSyncHours * 3600
		}
		for _, rs := range settings.ClashRulesets {
			if !rs.Enabled {
				continue
			}
			name := strings.ToLower(strings.TrimSpace(rs.Name))
			if !model.IsValidClashRulesetName(name) {
				continue
			}
			providers = append(providers, RuleProviderSpec{
				Name:     name,
				Behavior: rs.Behavior,
				Target:   rs.Target,
				URL:      fmt.Sprintf("https://portal.example.com/clash-rules/%s.txt", name),
				Interval: intervalSec,
			})
		}
	}

	opts := ClashOptionsFromSettings(settings, providers)
	ymlStr, err := GenerateClashYAMLWithOptions([]xui.ParsedNode{mockNode}, opts)
	if err != nil {
		return fmt.Errorf("Clash YAML 干跑生成失败: %w", err)
	}

	var parsed struct {
		ProxyGroups []struct {
			Name string `yaml:"name"`
		} `yaml:"proxy-groups"`
		RuleProviders map[string]any `yaml:"rule-providers"`
		Rules         []string       `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(ymlStr), &parsed); err != nil {
		return fmt.Errorf("Clash YAML 干跑解析失败: %w", err)
	}

	validTargets := map[string]bool{
		"DIRECT":      true,
		"REJECT":      true,
		"REJECT-DROP": true,
		"PASS":        true,
	}
	for _, g := range parsed.ProxyGroups {
		if g.Name != "" {
			validTargets[g.Name] = true
		}
	}

	for i, rule := range parsed.Rules {
		parts := strings.Split(rule, ",")
		for j := range parts {
			parts[j] = strings.TrimSpace(parts[j])
		}
		if len(parts) < 2 {
			return fmt.Errorf("Clash YAML 干跑校验失败：第 %d 条规则格式非法 (%q)", i+1, rule)
		}
		rType := strings.ToUpper(parts[0])
		if rType == "MATCH" {
			if !validTargets[parts[1]] {
				return fmt.Errorf("Clash YAML 干跑校验失败：MATCH 目标 %q 不在 proxy-groups 或内置动作中", parts[1])
			}
			continue
		}
		if len(parts) < 3 {
			return fmt.Errorf("Clash YAML 干跑校验失败：第 %d 条规则缺少目标策略组 (%q)", i+1, rule)
		}
		if !validTargets[parts[2]] {
			return fmt.Errorf("Clash YAML 干跑校验失败：规则 %q 的目标 %q 不在 proxy-groups 或内置动作中", rule, parts[2])
		}
		if rType == "RULE-SET" {
			if _, ok := parsed.RuleProviders[parts[1]]; !ok {
				return fmt.Errorf("Clash YAML 干跑校验失败：规则 %q 引用的规则集 %q 不在 rule-providers 中", rule, parts[1])
			}
		}
	}
	return nil
}

func targetLookup(targets []ClashRuleTarget) (map[string]bool, []string) {
	m := make(map[string]bool, len(targets))
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		m[t.Value] = true
		names = append(names, t.Value)
	}
	return m, names
}

func formatInvalidTargetMessage(target string, validNames []string) string {
	if strings.EqualFold(target, "PROXY") {
		return fmt.Sprintf("目标策略组 %q 在当前订阅中不存在，请改为 %q（可选：%s）", target, ClashSelectGroupName, strings.Join(validNames, " / "))
	}
	return fmt.Sprintf("未知目标策略组 %q（可选：%s）", target, strings.Join(validNames, " / "))
}

func validateRuleValue(ruleType, val, mode string, rulesetsByName map[string]model.ClashRulesetConfig) (normKey string, canonicalVal string, errMsg string) {
	if val == "" {
		return "", "", fmt.Sprintf("%s 匹配值不能为空", ruleType)
	}
	if hasControlChar(val) {
		return "", "", fmt.Sprintf("%s 匹配值包含非法控制字符", ruleType)
	}

	switch ruleType {
	case "DOMAIN", "DOMAIN-SUFFIX":
		if msg := validateDomainMatchValue(ruleType, val); msg != "" {
			return "", "", msg
		}
		return strings.ToLower(val), val, ""

	case "DOMAIN-KEYWORD":
		if hasWhitespace(val) {
			return "", "", "DOMAIN-KEYWORD 匹配值不能包含空白字符"
		}
		return strings.ToLower(val), val, ""

	case "DOMAIN-REGEX":
		if _, err := regexp.Compile(val); err != nil {
			return "", "", fmt.Sprintf("DOMAIN-REGEX 正则语法错误：%v", err)
		}
		return val, val, ""

	case "IP-CIDR", "SRC-IP-CIDR":
		p, err := netip.ParsePrefix(val)
		if err != nil || !p.Addr().Is4() {
			return "", "", fmt.Sprintf("%s 必须为合法 IPv4 CIDR（例如 192.168.0.0/16）", ruleType)
		}
		return p.String(), val, ""

	case "IP-CIDR6":
		p, err := netip.ParsePrefix(val)
		if err != nil || !p.Addr().Is6() {
			return "", "", "IP-CIDR6 必须为合法 IPv6 CIDR（例如 fd00::/8）"
		}
		return p.String(), val, ""

	case "IP-ASN":
		n, err := strconv.ParseUint(val, 10, 32)
		if err != nil || n == 0 {
			return "", "", "IP-ASN 必须为正整数"
		}
		canon := strconv.FormatUint(n, 10)
		return canon, canon, ""

	case "GEOIP", "GEOSITE":
		if !geoIdentRe.MatchString(val) {
			return "", "", fmt.Sprintf("%s 标识 %q 无效（仅允许字母、数字、_、!、-）", ruleType, val)
		}
		return strings.ToLower(val), val, ""

	case "DST-PORT", "SRC-PORT", "IN-PORT":
		if msg := validatePortSpec(val); msg != "" {
			return "", "", fmt.Sprintf("%s %s", ruleType, msg)
		}
		return val, val, ""

	case "PROCESS-NAME", "PROCESS-PATH":
		return val, val, ""

	case "RULE-SET":
		lower := strings.ToLower(val)
		if mode != model.ClashRulesetModeManaged {
			return "", "", fmt.Sprintf("纯手动模式下无法引用 RULE-SET %q，请切换为托管模式", val)
		}
		rs, ok := rulesetsByName[lower]
		if !ok {
			return "", "", fmt.Sprintf("RULE-SET 引用的规则集 %q 不存在于当前托管规则集列表中", val)
		}
		if !rs.Enabled {
			return "", "", fmt.Sprintf("RULE-SET 引用的规则集 %q 当前未启用，请先启用该规则集或移除此规则", lower)
		}
		return lower, lower, ""

	default:
		return "", "", fmt.Sprintf("不支持的规则类型 %q", ruleType)
	}
}

func validateDomainMatchValue(ruleType, val string) string {
	if hasWhitespace(val) {
		return fmt.Sprintf("%s 不能包含空白字符", ruleType)
	}
	lower := strings.ToLower(val)
	if strings.Contains(lower, "://") || strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") {
		return fmt.Sprintf("%s 不能包含协议前缀（如 http:// 或 https://）", ruleType)
	}
	if strings.Contains(val, "/") {
		return fmt.Sprintf("%s 不能包含路径斜杠 /", ruleType)
	}
	if strings.Contains(val, ":") {
		return fmt.Sprintf("%s 不能包含端口号或冒号 :", ruleType)
	}

	host := val
	if strings.HasPrefix(host, "+.") || strings.HasPrefix(host, "*.") {
		host = host[2:]
	} else if strings.HasPrefix(host, ".") {
		host = host[1:]
	}
	if host == "" || len(host) > 253 {
		return fmt.Sprintf("%s 域名格式无效", ruleType)
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return fmt.Sprintf("%s 域名标签长度无效（%q）", ruleType, val)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Sprintf("%s 域名标签不能以 - 开头或结尾（%q）", ruleType, val)
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '*' {
				continue
			}
			return fmt.Sprintf("%s 域名包含非法字符 %q", ruleType, string(r))
		}
	}
	return ""
}

func validatePortSpec(val string) string {
	segments := strings.Split(val, "/")
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			return "端口表达式包含空段"
		}
		if strings.Contains(seg, "-") {
			bounds := strings.Split(seg, "-")
			if len(bounds) != 2 {
				return fmt.Sprintf("端口区间 %q 格式无效", seg)
			}
			a, errA := strconv.Atoi(bounds[0])
			b, errB := strconv.Atoi(bounds[1])
			if errA != nil || errB != nil || a < 1 || b > 65535 || a > b {
				return fmt.Sprintf("端口区间 %q 必须在 1–65535 且起始端口不大于结束端口", seg)
			}
		} else {
			p, err := strconv.Atoi(seg)
			if err != nil || p < 1 || p > 65535 {
				return fmt.Sprintf("端口 %q 必须在 1–65535 之间", seg)
			}
		}
	}
	return ""
}

func hasWhitespace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
