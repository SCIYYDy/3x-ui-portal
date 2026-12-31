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

// ParseNftTableJSON parses the output of `nft -j list table inet portal_ip_guard`.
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

	portSet := make(map[int]struct{})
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

		if setRaw, ok := entry["set"]; ok {
			var st struct {
				Family string            `json:"family"`
				Table  string            `json:"table"`
				Name   string            `json:"name"`
				Elem   []json.RawMessage `json:"elem"`
			}
			if json.Unmarshal(setRaw, &st) == nil && st.Table == TableName && (st.Name == SetNameV4 || st.Name == SetNameV6) {
				state.TablePresent = true
				for _, elemRaw := range st.Elem {
					if ipStr := extractNftElemIP(elemRaw); ipStr != "" {
						state.BlockedIPs[ipStr] = true
					}
				}
			}
		}

		if ruleRaw, ok := entry["rule"]; ok {
			var rule struct {
				Table string            `json:"table"`
				Chain string            `json:"chain"`
				Expr  []json.RawMessage `json:"expr"`
			}
			if json.Unmarshal(ruleRaw, &rule) == nil && rule.Table == TableName && rule.Chain == ChainName {
				for _, exprRaw := range rule.Expr {
					for _, p := range extractNftTCPDports(exprRaw) {
						portSet[p] = struct{}{}
					}
				}
			}
		}
	}

	if len(portSet) > 0 {
		state.TargetPorts = make([]int, 0, len(portSet))
		for p := range portSet {
			state.TargetPorts = append(state.TargetPorts, p)
		}
		sort.Ints(state.TargetPorts)
	}
	return state, nil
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

func extractNftTCPDports(raw json.RawMessage) []int {
	var m struct {
		Match *struct {
			Left struct {
				Payload *struct {
					Protocol string `json:"protocol"`
					Field    string `json:"field"`
				} `json:"payload"`
			} `json:"left"`
			Right json.RawMessage `json:"right"`
		} `json:"match"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Match == nil || m.Match.Left.Payload == nil {
		return nil
	}
	if m.Match.Left.Payload.Protocol != "tcp" || m.Match.Left.Payload.Field != "dport" {
		return nil
	}
	var single int
	if json.Unmarshal(m.Match.Right, &single) == nil && single >= 1 && single <= 65535 {
		return []int{single}
	}
	var setObj struct {
		Set []int `json:"set"`
	}
	if json.Unmarshal(m.Match.Right, &setObj) == nil {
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
