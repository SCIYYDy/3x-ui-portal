package ipguard

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Enforcer applies and reads back the dedicated inet portal_ip_guard nftables table.
type Enforcer interface {
	Name() string
	Probe(ctx context.Context) error
	Sync(ctx context.Context, targetPorts []int, bans []DesiredBan, now time.Time) error
	ReadState(ctx context.Context) (KernelState, error)
}

// RenderNftDeleteTable renders an idempotent atomic transaction that removes ONLY
// the dedicated inet portal_ip_guard table without touching any other firewall rules.
func RenderNftDeleteTable() string {
	return fmt.Sprintf("add table %s %s\ndelete table %s %s\n", TableFamily, TableName, TableFamily, TableName)
}

// RenderNftRuleset renders a strictly scoped atomic nftables transaction for table inet portal_ip_guard.
// It ONLY blocks new inbound TCP connections (ct state new) targeting explicitly configured direct
// business TCP ports, while explicitly preserving loopback and established/related connections.
func RenderNftRuleset(targetPorts []int, bans []DesiredBan, now time.Time) (string, error) {
	if len(targetPorts) == 0 {
		return "", fmt.Errorf("%w: 未配置目标业务端口", ErrUnavailable)
	}
	portSet := make(map[int]struct{}, len(targetPorts))
	ports := make([]int, 0, len(targetPorts))
	for _, p := range targetPorts {
		if p < 1 || p > 65535 {
			return "", fmt.Errorf("%w: 无效目标端口 %d", ErrConfigConflict, p)
		}
		if _, ok := portSet[p]; !ok {
			portSet[p] = struct{}{}
			ports = append(ports, p)
		}
	}
	sort.Ints(ports)

	if now.IsZero() {
		now = time.Now().UTC()
	}

	seenIP := make(map[string]struct{}, len(bans))
	var v4Elems []string
	var v6Elems []string

	sortedBans := make([]DesiredBan, 0, len(bans))
	for _, b := range bans {
		addr := b.IP.Unmap()
		if !addr.IsValid() || isForbiddenIP(addr) {
			return "", fmt.Errorf("%w: %s", ErrProtectedIP, b.IP.String())
		}
		key := addr.String()
		if _, dup := seenIP[key]; dup {
			continue
		}
		seenIP[key] = struct{}{}
		sortedBans = append(sortedBans, DesiredBan{IP: addr, ExpiresAt: b.ExpiresAt})
	}
	sort.Slice(sortedBans, func(i, j int) bool {
		return sortedBans[i].IP.String() < sortedBans[j].IP.String()
	})

	for _, b := range sortedBans {
		elem := b.IP.String()
		if b.ExpiresAt != nil {
			rem := int64(math.Ceil(b.ExpiresAt.UTC().Sub(now.UTC()).Seconds()))
			if rem <= 0 {
				continue
			}
			elem = fmt.Sprintf("%s timeout %ds", elem, rem)
		}
		if b.IP.Is4() {
			v4Elems = append(v4Elems, elem)
		} else {
			v6Elems = append(v6Elems, elem)
		}
	}

	// When no active bans remain, cleanly delete our dedicated table so zero hook overhead remains.
	if len(v4Elems) == 0 && len(v6Elems) == 0 {
		return RenderNftDeleteTable(), nil
	}

	var portExpr string
	if len(ports) == 1 {
		portExpr = strconv.Itoa(ports[0])
	} else {
		strs := make([]string, len(ports))
		for i, p := range ports {
			strs[i] = strconv.Itoa(p)
		}
		portExpr = "{ " + strings.Join(strs, ", ") + " }"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("add table %s %s\n", TableFamily, TableName))
	sb.WriteString(fmt.Sprintf("delete table %s %s\n", TableFamily, TableName))
	sb.WriteString(fmt.Sprintf("table %s %s {\n", TableFamily, TableName))

	sb.WriteString(fmt.Sprintf("\tset %s {\n", SetNameV4))
	sb.WriteString("\t\ttype ipv4_addr\n")
	sb.WriteString("\t\tflags timeout\n")
	if len(v4Elems) > 0 {
		sb.WriteString("\t\telements = { " + strings.Join(v4Elems, ", ") + " }\n")
	}
	sb.WriteString("\t}\n\n")

	sb.WriteString(fmt.Sprintf("\tset %s {\n", SetNameV6))
	sb.WriteString("\t\ttype ipv6_addr\n")
	sb.WriteString("\t\tflags timeout\n")
	if len(v6Elems) > 0 {
		sb.WriteString("\t\telements = { " + strings.Join(v6Elems, ", ") + " }\n")
	}
	sb.WriteString("\t}\n\n")

	sb.WriteString(fmt.Sprintf("\tchain %s {\n", ChainName))
	sb.WriteString("\t\ttype filter hook input priority -10; policy accept;\n")
	sb.WriteString("\t\tiifname \"lo\" accept\n")
	sb.WriteString("\t\tct state established,related accept\n")
	sb.WriteString(fmt.Sprintf("\t\tct state new tcp dport %s ip saddr @%s drop\n", portExpr, SetNameV4))
	sb.WriteString(fmt.Sprintf("\t\tct state new tcp dport %s ip6 saddr @%s drop\n", portExpr, SetNameV6))
	sb.WriteString("\t}\n")
	sb.WriteString("}\n")

	return sb.String(), nil
}

// KernelRulesValidForPorts verifies that the live kernel table inet portal_ip_guard has the exact
// expected filter input chain (policy accept), loopback & established/related accept guards, both
// IPv4/IPv6 sets, zero unexpected drop rules, and exact target TCP port drop rules for v4 and v6.
func KernelRulesValidForPorts(ks KernelState, targetPorts []int) bool {
	if len(targetPorts) == 0 {
		return false
	}
	if !ks.TablePresent || !ks.ChainValid || !ks.V4SetPresent || !ks.V6SetPresent {
		return false
	}
	if !ks.LoopbackAcceptPresent || !ks.EstablishedAccept || ks.UnexpectedDropRules > 0 {
		return false
	}
	return intSlicesEqual(ks.V4RulePorts, targetPorts) && intSlicesEqual(ks.V6RulePorts, targetPorts)
}

// IsIPEnforcedInKernel reports whether ipStr is truly enforced by a verified table, chain, ruleset,
// and matching address-family set for targetPorts.
func IsIPEnforcedInKernel(ks KernelState, ipStr string, targetPorts []int) bool {
	if !KernelRulesValidForPorts(ks, targetPorts) {
		return false
	}
	return ks.BlockedIPs[ipStr]
}

// ParseNftTableJSON strictly parses the output of `nft -j list table inet portal_ip_guard`,
// verifying table, chain hook/policy, sets, loopback/established accept guards, and scoped TCP dport drop rules.
func ParseNftTableJSON(raw []byte) (KernelState, error) {
	state := KernelState{
		BlockedIPs: make(map[string]bool),
	}
	if len(raw) == 0 {
		return state, nil
	}

	var doc struct {
		Nftables []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return state, fmt.Errorf("parse nft json: %w", err)
	}

	v4Ports := make(map[int]struct{})
	v6Ports := make(map[int]struct{})
	seenDropRule := false

	for _, entry := range doc.Nftables {
		if tblRaw, ok := entry["table"]; ok {
			var tbl struct {
				Family string `json:"family"`
				Name   string `json:"name"`
			}
			if json.Unmarshal(tblRaw, &tbl) == nil && tbl.Family == TableFamily && tbl.Name == TableName {
				state.TablePresent = true
			}
		}

		if chainRaw, ok := entry["chain"]; ok {
			var ch struct {
				Family string `json:"family"`
				Table  string `json:"table"`
				Name   string `json:"name"`
				Type   string `json:"type"`
				Hook   string `json:"hook"`
				Policy string `json:"policy"`
			}
			if json.Unmarshal(chainRaw, &ch) == nil &&
				ch.Family == TableFamily && ch.Table == TableName && ch.Name == ChainName &&
				ch.Type == "filter" && ch.Hook == "input" && ch.Policy == "accept" {
				state.TablePresent = true
				state.ChainValid = true
			}
		}

		if setRaw, ok := entry["set"]; ok {
			var st struct {
				Family string            `json:"family"`
				Table  string            `json:"table"`
				Name   string            `json:"name"`
				Type   any               `json:"type"`
				Elem   []json.RawMessage `json:"elem"`
			}
			if json.Unmarshal(setRaw, &st) == nil && st.Family == TableFamily && st.Table == TableName {
				if st.Name == SetNameV4 && nftSetTypeIs(st.Type, "ipv4_addr") {
					state.TablePresent = true
					state.V4SetPresent = true
					for _, elemRaw := range st.Elem {
						if ipStr := extractNftElemIP(elemRaw); ipStr != "" {
							if addr, err := netip.ParseAddr(ipStr); err == nil && addr.Is4() {
								state.BlockedIPs[ipStr] = true
							}
						}
					}
				} else if st.Name == SetNameV6 && nftSetTypeIs(st.Type, "ipv6_addr") {
					state.TablePresent = true
					state.V6SetPresent = true
					for _, elemRaw := range st.Elem {
						if ipStr := extractNftElemIP(elemRaw); ipStr != "" {
							if addr, err := netip.ParseAddr(ipStr); err == nil && addr.Is6() {
								state.BlockedIPs[ipStr] = true
							}
						}
					}
				}
			}
		}

		if ruleRaw, ok := entry["rule"]; ok {
			var rule struct {
				Family string            `json:"family"`
				Table  string            `json:"table"`
				Chain  string            `json:"chain"`
				Expr   []json.RawMessage `json:"expr"`
			}
			if json.Unmarshal(ruleRaw, &rule) != nil || rule.Family != TableFamily || rule.Table != TableName || rule.Chain != ChainName {
				continue
			}
			kind, ports := classifyNftInputRule(rule.Expr)
			switch kind {
			case nftRuleLoopbackAccept:
				if !seenDropRule {
					state.LoopbackAcceptPresent = true
				}
			case nftRuleEstablishedAccept:
				if !seenDropRule {
					state.EstablishedAccept = true
				}
			case nftRuleDropV4:
				seenDropRule = true
				for _, p := range ports {
					v4Ports[p] = struct{}{}
				}
			case nftRuleDropV6:
				seenDropRule = true
				for _, p := range ports {
					v6Ports[p] = struct{}{}
				}
			case nftRuleUnexpectedDrop:
				seenDropRule = true
				state.UnexpectedDropRules++
			}
		}
	}

	if len(v4Ports) > 0 {
		state.V4RulePorts = sortedPortKeys(v4Ports)
	}
	if len(v6Ports) > 0 {
		state.V6RulePorts = sortedPortKeys(v6Ports)
	}
	if len(state.V4RulePorts) > 0 && intSlicesEqual(state.V4RulePorts, state.V6RulePorts) {
		state.TargetPorts = append([]int(nil), state.V4RulePorts...)
	}
	return state, nil
}

type nftRuleKind int

const (
	nftRuleOther nftRuleKind = iota
	nftRuleLoopbackAccept
	nftRuleEstablishedAccept
	nftRuleDropV4
	nftRuleDropV6
	nftRuleUnexpectedDrop
)

func nftSetTypeIs(raw any, want string) bool {
	if s, ok := raw.(string); ok {
		return s == want
	}
	return false
}

func sortedPortKeys(m map[int]struct{}) []int {
	out := make([]int, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

func classifyNftInputRule(exprs []json.RawMessage) (nftRuleKind, []int) {
	var (
		hasAccept      bool
		hasDropOrRej   bool
		hasLoMatch     bool
		hasEstRelMatch bool
		hasCTNew       bool
		tcpDports      []int
		saddrV4Set     bool
		saddrV6Set     bool
		unknownMatch   bool
	)

	for _, raw := range exprs {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		if _, ok := obj["accept"]; ok {
			hasAccept = true
			continue
		}
		if _, ok := obj["drop"]; ok {
			hasDropOrRej = true
			continue
		}
		if _, ok := obj["reject"]; ok {
			hasDropOrRej = true
			continue
		}
		matchRaw, ok := obj["match"]
		if !ok {
			continue
		}

		var m struct {
			Op   string `json:"op"`
			Left struct {
				Meta *struct {
					Key string `json:"key"`
				} `json:"meta"`
				CT *struct {
					Key string `json:"key"`
				} `json:"ct"`
				Payload *struct {
					Protocol string `json:"protocol"`
					Field    string `json:"field"`
				} `json:"payload"`
			} `json:"left"`
			Right json.RawMessage `json:"right"`
		}
		if json.Unmarshal(matchRaw, &m) != nil {
			unknownMatch = true
			continue
		}

		switch {
		case m.Left.Meta != nil && m.Left.Meta.Key == "iifname" && m.Op == "==":
			var iface string
			if json.Unmarshal(m.Right, &iface) == nil && iface == "lo" {
				hasLoMatch = true
			} else {
				unknownMatch = true
			}

		case m.Left.CT != nil && m.Left.CT.Key == "state" && (m.Op == "in" || m.Op == "=="):
			states := extractNftStringSet(m.Right)
			if containsAll(states, "established", "related") {
				hasEstRelMatch = true
			} else if len(states) == 1 && states[0] == "new" {
				hasCTNew = true
			} else {
				unknownMatch = true
			}

		case m.Left.Payload != nil && m.Left.Payload.Protocol == "tcp" && m.Left.Payload.Field == "dport" && m.Op == "==":
			ports := extractNftPortValues(m.Right)
			if len(ports) > 0 {
				tcpDports = append(tcpDports, ports...)
			} else {
				unknownMatch = true
			}

		case m.Left.Payload != nil && m.Left.Payload.Protocol == "ip" && m.Left.Payload.Field == "saddr" && m.Op == "==":
			var ref string
			if json.Unmarshal(m.Right, &ref) == nil && ref == "@"+SetNameV4 {
				saddrV4Set = true
			} else {
				unknownMatch = true
			}

		case m.Left.Payload != nil && m.Left.Payload.Protocol == "ip6" && m.Left.Payload.Field == "saddr" && m.Op == "==":
			var ref string
			if json.Unmarshal(m.Right, &ref) == nil && ref == "@"+SetNameV6 {
				saddrV6Set = true
			} else {
				unknownMatch = true
			}

		default:
			unknownMatch = true
		}
	}

	if hasAccept && !hasDropOrRej && !unknownMatch {
		if hasLoMatch {
			return nftRuleLoopbackAccept, nil
		}
		if hasEstRelMatch {
			return nftRuleEstablishedAccept, nil
		}
	}

	if hasDropOrRej {
		if !unknownMatch && hasCTNew && len(tcpDports) > 0 {
			if saddrV4Set && !saddrV6Set {
				return nftRuleDropV4, tcpDports
			}
			if saddrV6Set && !saddrV4Set {
				return nftRuleDropV6, tcpDports
			}
		}
		return nftRuleUnexpectedDrop, nil
	}

	return nftRuleOther, nil
}

func extractNftStringSet(raw json.RawMessage) []string {
	var single string
	if json.Unmarshal(raw, &single) == nil && single != "" {
		return []string{single}
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var setObj struct {
		Set []string `json:"set"`
	}
	if json.Unmarshal(raw, &setObj) == nil {
		return setObj.Set
	}
	return nil
}

func containsAll(list []string, wants ...string) bool {
	set := make(map[string]bool, len(list))
	for _, s := range list {
		set[s] = true
	}
	for _, w := range wants {
		if !set[w] {
			return false
		}
	}
	return true
}

func extractNftElemIP(raw json.RawMessage) string {
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		if addr, err := netip.ParseAddr(strings.TrimSpace(plain)); err == nil {
			return addr.Unmap().String()
		}
	}
	var wrapped struct {
		Elem struct {
			Val any `json:"val"`
		} `json:"elem"`
	}
	if json.Unmarshal(raw, &wrapped) == nil {
		if s, ok := wrapped.Elem.Val.(string); ok {
			if addr, err := netip.ParseAddr(strings.TrimSpace(s)); err == nil {
				return addr.Unmap().String()
			}
		}
	}
	return ""
}

func extractNftPortValues(raw json.RawMessage) []int {
	var single int
	if json.Unmarshal(raw, &single) == nil && single >= 1 && single <= 65535 {
		return []int{single}
	}
	var setObj struct {
		Set []int `json:"set"`
	}
	if json.Unmarshal(raw, &setObj) == nil {
		var out []int
		for _, p := range setObj.Set {
			if p >= 1 && p <= 65535 {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}
