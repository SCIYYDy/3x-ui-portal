package sub_test

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/sub"
	"github.com/SCIYYDy/3x-ui-portal/internal/xui"
)

func TestValidClashRuleTargetsDynamicAutoGroup(t *testing.T) {
	settings := model.SiteSettings{
		ClashAutoGroupName: "⚡ 自动优选",
		ClashRulesetMode:   model.ClashRulesetModeManaged,
	}
	targets := sub.ValidClashRuleTargetsFromSettings(settings)

	var values []string
	for _, tgt := range targets {
		values = append(values, tgt.Value)
	}
	joined := strings.Join(values, ",")
	for _, want := range []string{sub.ClashSelectGroupName, "⚡ 自动优选", sub.ClashFallbackGroupName, "DIRECT", "REJECT", "REJECT-DROP", "PASS"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected target %q in %v", want, values)
		}
	}
	for _, v := range values {
		if v == "auto" {
			t.Fatalf("stale default auto group should not appear when custom auto group is set: %v", values)
		}
	}

	// Verify targets match the real proxy-groups generated in YAML
	yml, err := sub.GenerateClashYAMLWithOptions(nil, sub.ClashOptionsFromSettings(settings, nil))
	if err != nil {
		t.Fatalf("GenerateClashYAMLWithOptions: %v", err)
	}
	var parsed struct {
		ProxyGroups []struct {
			Name string `yaml:"name"`
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal([]byte(yml), &parsed); err != nil {
		t.Fatalf("unmarshal yaml: %v", err)
	}
	for _, g := range parsed.ProxyGroups {
		found := false
		for _, tgt := range targets {
			if tgt.Kind == "proxy-group" && tgt.Value == g.Name {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("generated proxy-group %q missing from ValidClashRuleTargets: %+v", g.Name, targets)
		}
	}
}

func TestValidateAndNormalizeCustomRulesStrictSyntax(t *testing.T) {
	baseSettings := model.SiteSettings{
		ClashAutoGroupName: "⚡ 自动测速",
		ClashRulesetMode:   model.ClashRulesetModeManaged,
		ClashRulesets: append(model.DefaultClashRulesets(), model.ClashRulesetConfig{
			Name:        "disabled_set",
			Behavior:    "domain",
			Target:      "DIRECT",
			UpstreamURL: "https://rules.example.com/disabled.txt",
			Source:      model.ClashRulesetSourceURL,
			Enabled:     false,
		}),
	}

	// 1. All 17 supported Mihomo types + YAML list prefix & quote stripping + comments preserved
	validTemplate := strings.Join([]string{
		"# Header comment",
		"",
		"- 'domain,example.com,DIRECT'",
		`- "DOMAIN-SUFFIX,+.corp.example.com,🚀 节点选择"`,
		"DOMAIN-KEYWORD,internal,DIRECT",
		"DOMAIN-REGEX,^api-[0-9]+\\.example\\.org$,⚡ 自动测速",
		"GEOSITE,cn,DIRECT",
		"IP-CIDR,198.51.100.0/24,DIRECT,no-resolve",
		"IP-CIDR6,2001:db8::/32,REJECT,no-resolve",
		"SRC-IP-CIDR,192.0.2.0/24,DIRECT",
		"IP-ASN,13335,⚡ 自动测速,no-resolve",
		"GEOIP,CN,DIRECT,no-resolve",
		"DST-PORT,80/443/8000-8080,REJECT-DROP",
		"SRC-PORT,1024-65535,PASS",
		"IN-PORT,7890,DIRECT",
		"PROCESS-NAME,curl,DIRECT",
		"PROCESS-PATH,/usr/bin/curl,DIRECT",
		"RULE-SET,proxy,🚀 节点选择,no-resolve",
		"MATCH,🐟 漏网之鱼",
	}, "\n")

	s := baseSettings
	s.ClashRulesTemplate = validTemplate
	res := sub.ValidateAndNormalizeCustomRules(s)
	if len(res.Errors) != 0 {
		t.Fatalf("expected 0 errors on valid rules, got: %+v", res.Errors)
	}
	if res.ValidRuleCount != 17 || res.DedupRemoved != 0 {
		t.Fatalf("expected 17 valid rules and 0 dedup, got valid=%d dedup=%d", res.ValidRuleCount, res.DedupRemoved)
	}
	if !strings.Contains(res.NormalizedTemplate, "# Header comment") {
		t.Fatalf("expected comments to be preserved in NormalizedTemplate:\n%s", res.NormalizedTemplate)
	}
	if !strings.Contains(res.NormalizedTemplate, "DOMAIN,example.com,DIRECT") {
		t.Fatalf("expected normalized uppercase type and stripped quotes:\n%s", res.NormalizedTemplate)
	}

	// 2. Invalid syntax table
	badCases := []struct {
		name        string
		mode        string
		rule        string
		wantContain string
	}{
		{"unsupported-type", model.ClashRulesetModeManaged, "UNKNOWN-TYPE,a.com,DIRECT", "不支持的规则类型"},
		{"match-too-many-parts", model.ClashRulesetModeManaged, "MATCH,DIRECT,extra", "2 段格式"},
		{"too-few-parts", model.ClashRulesetModeManaged, "DOMAIN-SUFFIX,example.com", "分段数无效"},
		{"no-resolve-on-domain", model.ClashRulesetModeManaged, "DOMAIN-SUFFIX,example.com,DIRECT,no-resolve", "不支持 no-resolve"},
		{"invalid-4th-part", model.ClashRulesetModeManaged, "IP-CIDR,198.51.100.0/24,DIRECT,resolve", "第 4 段仅允许为 no-resolve"},
		{"domain-with-scheme", model.ClashRulesetModeManaged, "DOMAIN,https://example.com,DIRECT", "协议前缀"},
		{"domain-with-path", model.ClashRulesetModeManaged, "DOMAIN-SUFFIX,example.com/a,DIRECT", "斜杠"},
		{"domain-with-port", model.ClashRulesetModeManaged, "DOMAIN,example.com:443,DIRECT", "端口号"},
		{"domain-empty-label", model.ClashRulesetModeManaged, "DOMAIN,a..example.com,DIRECT", "域名标签"},
		{"domain-leading-dash", model.ClashRulesetModeManaged, "DOMAIN,-bad.example.com,DIRECT", "不能以 -"},
		{"keyword-with-space", model.ClashRulesetModeManaged, "DOMAIN-KEYWORD,bad keyword,DIRECT", "空白字符"},
		{"bad-regex", model.ClashRulesetModeManaged, "DOMAIN-REGEX,[unclosed,DIRECT", "正则语法错误"},
		{"ipv6-in-ipcidr", model.ClashRulesetModeManaged, "IP-CIDR,2001:db8::/32,DIRECT", "IPv4 CIDR"},
		{"ipv4-in-ipcidr6", model.ClashRulesetModeManaged, "IP-CIDR6,198.51.100.0/24,DIRECT", "IPv6 CIDR"},
		{"asn-zero", model.ClashRulesetModeManaged, "IP-ASN,0,DIRECT", "正整数"},
		{"geoip-bad-char", model.ClashRulesetModeManaged, "GEOIP,CN$,DIRECT", "无效"},
		{"port-out-of-range", model.ClashRulesetModeManaged, "DST-PORT,70000,DIRECT", "1–65535"},
		{"port-reversed-range", model.ClashRulesetModeManaged, "DST-PORT,443-80,DIRECT", "起始端口不大于结束端口"},
		{"ruleset-missing", model.ClashRulesetModeManaged, "RULE-SET,nonexistent,DIRECT", "不存在"},
		{"ruleset-disabled", model.ClashRulesetModeManaged, "RULE-SET,disabled_set,DIRECT", "未启用"},
		{"ruleset-manual-mode", model.ClashRulesetModeManual, "RULE-SET,proxy,DIRECT", "纯手动模式"},
		{"proxy-typo-hint", model.ClashRulesetModeManaged, "DOMAIN-SUFFIX,example.com,PROXY", sub.ClashSelectGroupName},
		{"unknown-target", model.ClashRulesetModeManaged, "DOMAIN-SUFFIX,example.com,NoSuchGroup", "未知目标策略组"},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseSettings
			cfg.ClashRulesetMode = tc.mode
			cfg.ClashRulesTemplate = tc.rule
			r := sub.ValidateAndNormalizeCustomRules(cfg)
			if len(r.Errors) == 0 {
				t.Fatalf("expected validation error for %q, got none", tc.rule)
			}
			if r.Errors[0].Line != 1 {
				t.Fatalf("expected line=1, got %d", r.Errors[0].Line)
			}
			if !strings.Contains(r.Errors[0].Message, tc.wantContain) {
				t.Fatalf("error %q does not contain %q", r.Errors[0].Message, tc.wantContain)
			}
		})
	}
}

func TestValidateAndNormalizeCustomRulesDedupAndConflict(t *testing.T) {
	settings := model.SiteSettings{
		ClashAutoGroupName: "auto",
		ClashRulesetMode:   model.ClashRulesetModeManaged,
		ClashRulesets:      model.DefaultClashRulesets(),
	}

	// 1. Exact duplicate rules (case-insensitive & YAML prefix variations) -> auto dedup preserving first position
	settings.ClashRulesTemplate = strings.Join([]string{
		"# custom",
		"DOMAIN-SUFFIX,example.com,DIRECT",
		"DOMAIN-SUFFIX,other.example.org,🚀 节点选择",
		"domain-suffix,EXAMPLE.COM,DIRECT",
		"- 'DOMAIN-SUFFIX,example.com,DIRECT'",
	}, "\n")
	res := sub.ValidateAndNormalizeCustomRules(settings)
	if len(res.Errors) != 0 {
		t.Fatalf("expected 0 errors on exact duplicates, got %+v", res.Errors)
	}
	if res.DedupRemoved != 2 || res.ValidRuleCount != 2 {
		t.Fatalf("expected DedupRemoved=2 ValidRuleCount=2, got dedup=%d valid=%d", res.DedupRemoved, res.ValidRuleCount)
	}
	wantNorm := "# custom\nDOMAIN-SUFFIX,example.com,DIRECT\nDOMAIN-SUFFIX,other.example.org,🚀 节点选择"
	if res.NormalizedTemplate != wantNorm {
		t.Fatalf("unexpected normalized template:\ngot:\n%s\nwant:\n%s", res.NormalizedTemplate, wantNorm)
	}

	// 2. Same match condition with different target -> conflict error citing both line numbers
	settings.ClashRulesTemplate = strings.Join([]string{
		"# conflict test",
		"DOMAIN-SUFFIX,a.example.com,DIRECT",
		"DOMAIN-SUFFIX,b.example.com,DIRECT",
		"domain-suffix,A.EXAMPLE.COM,🚀 节点选择",
	}, "\n")
	conflictRes := sub.ValidateAndNormalizeCustomRules(settings)
	if len(conflictRes.Errors) != 1 {
		t.Fatalf("expected 1 conflict error, got %+v", conflictRes.Errors)
	}
	msg := conflictRes.Errors[0].Message
	if !strings.Contains(msg, "第 4 行") || !strings.Contains(msg, "第 2 行") || !strings.Contains(msg, "冲突") {
		t.Fatalf("conflict error should cite both lines 2 and 4: %q", msg)
	}
}

func TestValidateClashRulesetsCustomOrderAndDryRun(t *testing.T) {
	settings := model.SiteSettings{
		ClashAutoGroupName: "⚡ 优选",
		ClashRulesetMode:   model.ClashRulesetModeManaged,
		ClashRulesTemplate: "DOMAIN-SUFFIX,corp.example.com,DIRECT\nRULE-SET,my_classical,⚡ 优选",
		ClashRulesets: []model.ClashRulesetConfig{
			{
				Name:        "my_classical",
				Behavior:    "classical",
				Target:      "⚡ 优选",
				UpstreamURL: "https://rules.example.com/my_classical.txt",
				Source:      model.ClashRulesetSourceURL,
				Enabled:     true,
			},
			{
				Name:        "ads_block",
				Behavior:    "domain",
				Target:      "REJECT",
				Source:      model.ClashRulesetSourceUploaded,
				Enabled:     true,
			},
			{
				Name:        "disabled_one",
				Behavior:    "ipcidr",
				Target:      "DIRECT",
				UpstreamURL: "https://rules.example.com/disabled.txt",
				Source:      model.ClashRulesetSourceURL,
				Enabled:     false,
			},
		},
	}

	if errs := sub.ValidateClashRulesets(settings); len(errs) != 0 {
		t.Fatalf("expected valid custom rulesets, got %+v", errs)
	}
	if valRes := sub.ValidateAndNormalizeCustomRules(settings); len(valRes.Errors) != 0 {
		t.Fatalf("expected valid custom rules referencing custom ruleset, got %+v", valRes.Errors)
	}
	if err := sub.DryRunClashSettings(settings); err != nil {
		t.Fatalf("DryRunClashSettings failed: %v", err)
	}

	// Verify GenerateClashYAMLWithOptions preserves custom order & targets (not hardcoded 5)
	opts := sub.ClashOptionsFromSettings(settings, []sub.RuleProviderSpec{
		{Name: "my_classical", Behavior: "classical", Target: "⚡ 优选", URL: "https://portal.example.com/clash-rules/my_classical.txt", Interval: 86400},
		{Name: "ads_block", Behavior: "domain", Target: "REJECT", URL: "https://portal.example.com/clash-rules/ads_block.txt", Interval: 86400},
	})
	ymlStr, err := sub.GenerateClashYAMLWithOptions([]xui.ParsedNode{{
		InboundID: 1, Name: "Edge-1", Protocol: "vless", Host: "edge.example.com", Port: 443,
		UUID: "11111111-2222-3333-4444-555555555555", Network: "tcp", Security: "tls",
	}}, opts)
	if err != nil {
		t.Fatalf("GenerateClashYAMLWithOptions: %v", err)
	}
	var parsed struct {
		RuleProviders map[string]map[string]any `yaml:"rule-providers"`
		Rules         []string                  `yaml:"rules"`
	}
	if err := yaml.Unmarshal([]byte(ymlStr), &parsed); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	if len(parsed.RuleProviders) != 2 {
		t.Fatalf("expected 2 custom rule-providers, got %d", len(parsed.RuleProviders))
	}
	if parsed.RuleProviders["my_classical"]["behavior"] != "classical" {
		t.Fatalf("expected classical behavior, got %+v", parsed.RuleProviders["my_classical"])
	}
	wantRules := []string{
		"DOMAIN-SUFFIX,corp.example.com,DIRECT",
		"RULE-SET,my_classical,⚡ 优选",
		"RULE-SET,my_classical,⚡ 优选",
		"RULE-SET,ads_block,REJECT",
		"GEOIP,LAN,DIRECT",
		"GEOIP,CN,DIRECT",
		"MATCH," + sub.ClashFallbackGroupName,
	}
	if len(parsed.Rules) != len(wantRules) {
		t.Fatalf("unexpected rules len %d != %d: %v", len(parsed.Rules), len(wantRules), parsed.Rules)
	}
	for i, want := range wantRules {
		if parsed.Rules[i] != want {
			t.Fatalf("rule[%d] = %q, want %q", i, parsed.Rules[i], want)
		}
	}

	// Duplicate ruleset name & invalid name checks
	dupSettings := settings
	dupSettings.ClashRulesets = []model.ClashRulesetConfig{
		{Name: "custom_one", Behavior: "domain", Target: "DIRECT", Source: model.ClashRulesetSourceUploaded, Enabled: true},
		{Name: "CUSTOM_ONE", Behavior: "domain", Target: "DIRECT", Source: model.ClashRulesetSourceUploaded, Enabled: true},
	}
	if errs := sub.ValidateClashRulesets(dupSettings); len(errs) == 0 || !strings.Contains(errs[0].Message, "重复") {
		t.Fatalf("expected duplicate ruleset name error, got %+v", errs)
	}

	badNameSettings := settings
	badNameSettings.ClashRulesets = []model.ClashRulesetConfig{
		{Name: "../escape", Behavior: "domain", Target: "DIRECT", Source: model.ClashRulesetSourceUploaded, Enabled: true},
	}
	if errs := sub.ValidateClashRulesets(badNameSettings); len(errs) == 0 || !strings.Contains(errs[0].Message, "无效") {
		t.Fatalf("expected invalid ruleset name error, got %+v", errs)
	}
}

func TestGenerateClashYAMLSkipsUnreadyCustomRuleSetReferences(t *testing.T) {
	node := xui.ParsedNode{
		InboundID: 1, Name: "Edge-1", Protocol: "vless", Host: "edge.example.com", Port: 443,
		UUID: "11111111-2222-3333-4444-555555555555", Network: "tcp", Security: "tls",
	}

	// Case 1: partial providers ready; custom RULE-SET referencing unsynced "pending_set" must be skipped.
	optsPartial := sub.ClashOptions{
		RulesetMode:         model.ClashRulesetModeManaged,
		CustomRulesTemplate: "DOMAIN-SUFFIX,corp.example.com,DIRECT\nRULE-SET,pending_set," + sub.ClashSelectGroupName + "\nRULE-SET,direct,DIRECT",
		RuleProviders: []sub.RuleProviderSpec{
			{Name: "direct", Behavior: "domain", Target: "DIRECT", URL: "https://portal.example.com/clash-rules/direct.txt", Interval: 86400},
		},
	}
	ymlPartial, err := sub.GenerateClashYAMLWithOptions([]xui.ParsedNode{node}, optsPartial)
	if err != nil {
		t.Fatalf("partial generate: %v", err)
	}
	if strings.Contains(ymlPartial, "RULE-SET,pending_set,") {
		t.Fatalf("expected unready RULE-SET reference pending_set to be skipped, got:\n%s", ymlPartial)
	}
	if !strings.Contains(ymlPartial, "DOMAIN-SUFFIX,corp.example.com,DIRECT") || !strings.Contains(ymlPartial, "RULE-SET,direct,DIRECT") {
		t.Fatalf("expected ready custom rules preserved, got:\n%s", ymlPartial)
	}

	// Case 2: zero providers ready (fallback mode); dangling RULE-SET must be skipped while other custom rules remain.
	optsFallback := sub.ClashOptions{
		RulesetMode:         model.ClashRulesetModeManaged,
		CustomRulesTemplate: "DOMAIN-SUFFIX,corp.example.com,DIRECT\nRULE-SET,pending_set,DIRECT",
	}
	ymlFallback, err := sub.GenerateClashYAMLWithOptions([]xui.ParsedNode{node}, optsFallback)
	if err != nil {
		t.Fatalf("fallback generate: %v", err)
	}
	if strings.Contains(ymlFallback, "RULE-SET,pending_set,") {
		t.Fatalf("expected dangling RULE-SET skipped in fallback mode, got:\n%s", ymlFallback)
	}
	if !strings.Contains(ymlFallback, "DOMAIN-SUFFIX,corp.example.com,DIRECT") {
		t.Fatalf("expected non-RULE-SET custom rule preserved in fallback mode, got:\n%s", ymlFallback)
	}
}
