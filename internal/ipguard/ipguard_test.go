package ipguard_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/ipguard"
	"github.com/SCIYYDy/3x-ui-portal/internal/model"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

// FakeEnforcer is an isolated, concurrency-safe in-memory rule execution double.
// It validates rendered nftables scripts and supports injecting read failures, corrupted rules,
// and residual tables without touching host networking.
type FakeEnforcer struct {
	mu           sync.Mutex
	probeErr     error
	syncErr      error
	readErr      error
	overrideKS   *ipguard.KernelState
	tablePresent bool
	targetPorts  []int
	blocked      map[string]*time.Time
	syncCalls    int
	lastScript   string
	allScripts   []string
}

func NewFakeEnforcer() *FakeEnforcer {
	return &FakeEnforcer{
		blocked: make(map[string]*time.Time),
	}
}

func (f *FakeEnforcer) Name() string { return "fake-nftables" }

func (f *FakeEnforcer) SetProbeErr(err error) {
	f.mu.Lock()
	f.probeErr = err
	f.mu.Unlock()
}

func (f *FakeEnforcer) SetSyncErr(err error) {
	f.mu.Lock()
	f.syncErr = err
	f.mu.Unlock()
}

func (f *FakeEnforcer) SetReadErr(err error) {
	f.mu.Lock()
	f.readErr = err
	f.mu.Unlock()
}

// SetOverrideKernelState forces ReadState to return an arbitrary (e.g. corrupted/partial) kernel state.
func (f *FakeEnforcer) SetOverrideKernelState(ks *ipguard.KernelState) {
	f.mu.Lock()
	f.overrideKS = ks
	f.mu.Unlock()
}

// SeedResidualTable simulates a table already left in the kernel before Portal started or config changed.
func (f *FakeEnforcer) SeedResidualTable(targetPorts []int, ips ...string) {
	f.mu.Lock()
	f.tablePresent = true
	f.targetPorts = append([]int(nil), targetPorts...)
	f.blocked = make(map[string]*time.Time, len(ips))
	for _, ip := range ips {
		f.blocked[ip] = nil
	}
	f.mu.Unlock()
}

// SimulateExternalTableFlush mimics an external flush/reboot wiping table inet portal_ip_guard.
func (f *FakeEnforcer) SimulateExternalTableFlush() {
	f.mu.Lock()
	f.tablePresent = false
	f.targetPorts = nil
	f.blocked = make(map[string]*time.Time)
	f.mu.Unlock()
}

func (f *FakeEnforcer) SyncCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.syncCalls
}

func (f *FakeEnforcer) LastScript() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastScript
}

func (f *FakeEnforcer) Probe(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probeErr
}

func (f *FakeEnforcer) Sync(_ context.Context, targetPorts []int, bans []ipguard.DesiredBan, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncCalls++
	if f.syncErr != nil {
		return f.syncErr
	}
	script, err := ipguard.RenderNftRuleset(targetPorts, bans, now)
	if err != nil {
		return err
	}
	f.lastScript = script
	f.allScripts = append(f.allScripts, script)

	nextBlocked := make(map[string]*time.Time)
	for _, b := range bans {
		if b.ExpiresAt != nil && !b.ExpiresAt.After(now) {
			continue
		}
		var cp *time.Time
		if b.ExpiresAt != nil {
			t := *b.ExpiresAt
			cp = &t
		}
		nextBlocked[b.IP.Unmap().String()] = cp
	}
	if len(nextBlocked) == 0 {
		f.tablePresent = false
		f.targetPorts = nil
		f.blocked = make(map[string]*time.Time)
		return nil
	}
	f.tablePresent = true
	f.targetPorts = append([]int(nil), targetPorts...)
	f.blocked = nextBlocked
	return nil
}

func (f *FakeEnforcer) ReadState(context.Context) (ipguard.KernelState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return ipguard.KernelState{BlockedIPs: make(map[string]bool)}, f.readErr
	}
	if f.overrideKS != nil {
		cp := *f.overrideKS
		cp.BlockedIPs = make(map[string]bool, len(f.overrideKS.BlockedIPs))
		for k, v := range f.overrideKS.BlockedIPs {
			cp.BlockedIPs[k] = v
		}
		return cp, nil
	}
	ips := make(map[string]bool, len(f.blocked))
	for ip := range f.blocked {
		ips[ip] = true
	}
	if !f.tablePresent {
		return ipguard.KernelState{
			TablePresent: false,
			BlockedIPs:   make(map[string]bool),
		}, nil
	}
	ports := append([]int(nil), f.targetPorts...)
	return ipguard.KernelState{
		TablePresent:          true,
		ChainValid:            true,
		V4SetPresent:          true,
		V6SetPresent:          true,
		LoopbackAcceptPresent: true,
		EstablishedAccept:     true,
		V4RulePorts:           ports,
		V6RulePorts:           append([]int(nil), f.targetPorts...),
		TargetPorts:           append([]int(nil), f.targetPorts...),
		BlockedIPs:            ips,
	}, nil
}

func okListeningPorts(ports ...int) func() (map[int]bool, error) {
	return func() (map[int]bool, error) {
		m := make(map[int]bool, len(ports))
		for _, p := range ports {
			m[p] = true
		}
		return m, nil
	}
}

func openTempStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "portal.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func appendLines(t *testing.T, path string, lines []string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open log file: %v", err)
	}
	defer f.Close()
	for _, line := range lines {
		if _, err := f.WriteString(line + "\n"); err != nil {
			t.Fatalf("write log line: %v", err)
		}
	}
}

func makeUFWBlockLine(ts time.Time, srcIP string, dpt int, spt int) string {
	return fmt.Sprintf(
		"%s vps kernel: [12345.678901] [UFW BLOCK] IN=eth0 OUT= MAC=00:11:22:33:44:55 SRC=%s DST=203.0.113.10 LEN=60 TOS=0x00 PREC=0x00 TTL=54 ID=%d DF PROTO=TCP SPT=%d DPT=%d WINDOW=64240 RES=0x00 SYN URGP=0",
		ts.UTC().Format(time.RFC3339), srcIP, 1000+dpt+spt, spt, dpt,
	)
}

func TestParseFirewallRejectLineAndExclusions(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)

	t.Run("valid ISO8601 UFW BLOCK IPv4", func(t *testing.T) {
		line := "2026-01-01T00:04:30.123456+00:00 vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.42 DST=203.0.113.10 PROTO=TCP SPT=54321 DPT=23 SYN"
		ev, ok := ipguard.ParseFirewallRejectLine(line, now)
		if !ok {
			t.Fatal("expected valid UFW BLOCK line to parse")
		}
		if ev.SourceIP != "198.51.100.42" || ev.DstPort != 23 || ev.Timestamp.Minute() != 4 {
			t.Fatalf("unexpected event: %+v", ev)
		}
	})

	t.Run("valid BSD syslog year rollover Dec 31 read on Jan 1", func(t *testing.T) {
		line := "Dec 31 23:59:50 vps kernel: [123.45] [UFW BLOCK] IN=ens3 OUT= SRC=2001:db8::99 DST=2001:db8::1 PROTO=TCP SPT=40000 DPT=3389 SYN"
		ev, ok := ipguard.ParseFirewallRejectLine(line, now)
		if !ok {
			t.Fatal("expected BSD syslog IPv6 line to parse")
		}
		if ev.Timestamp.Year() != 2025 || ev.Timestamp.Month() != time.December || ev.Timestamp.Day() != 31 {
			t.Fatalf("expected Dec 31 2025 rollover, got %v", ev.Timestamp)
		}
		if ev.SourceIP != "2001:db8::99" || ev.DstPort != 3389 {
			t.Fatalf("unexpected IPv6 event: %+v", ev)
		}
	})

	t.Run("valid custom nft drop marker", func(t *testing.T) {
		line := "2026-01-01T00:04:00Z host kernel: [NFT DROP] IN=eth0 OUT= SRC=192.0.2.7 DST=203.0.113.10 PROTO=TCP SPT=11111 DPT=6379 SYN"
		ev, ok := ipguard.ParseFirewallRejectLine(line, now)
		if !ok || ev.SourceIP != "192.0.2.7" || ev.DstPort != 6379 {
			t.Fatalf("expected nft drop line to parse, got ok=%v ev=%+v", ok, ev)
		}
	})

	excludedLines := []struct {
		name string
		line string
	}{
		{"UFW ALLOW", "2026-01-01T00:04:00Z vps kernel: [UFW ALLOW] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"UFW AUDIT", "2026-01-01T00:04:00Z vps kernel: [UFW AUDIT] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"own ban prefix underscore", "2026-01-01T00:04:00Z vps kernel: [PORTAL_IP_GUARD DROP] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=8443 SYN"},
		{"own ban prefix hyphen", "2026-01-01T00:04:00Z vps kernel: [PORTAL-IP-GUARD BLOCK] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=8443 SYN"},
		{"UDP traffic", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=UDP SPT=1234 DPT=53"},
		{"ICMP traffic", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=ICMP TYPE=8 CODE=0"},
		{"outbound non-empty OUT", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT=eth1 SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"empty IN", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN= OUT=eth0 SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"loopback iface", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=lo OUT= SRC=198.51.100.1 DST=127.0.0.1 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"loopback SRC IPv4", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=127.0.0.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"loopback SRC IPv6", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=::1 DST=2001:db8::1 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"link-local SRC", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=169.254.1.10 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"multicast SRC", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=224.0.0.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"self SRC==DST", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=203.0.113.10 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"missing timestamp", "[UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"no deny marker", "2026-01-01T00:04:00Z vps kernel: IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=23 SYN"},
		{"invalid DPT", "2026-01-01T00:04:00Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=1234 DPT=70000 SYN"},
	}

	for _, tc := range excludedLines {
		t.Run("exclude "+tc.name, func(t *testing.T) {
			if ev, ok := ipguard.ParseFirewallRejectLine(tc.line, now); ok {
				t.Fatalf("expected %s to be excluded, got %+v", tc.name, ev)
			}
		})
	}
}

func TestParseProcNetTCPListeningPorts(t *testing.T) {
	sample := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:20FB 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12345 1 00000000 100 0 0 10 0
   1: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000 10001        0 12346 1 00000000 100 0 0 10 0
   2: 00000000:01BB 0A000002:C350 01 00000000:00000000 00:00000000 00000000     0        0 12347 1 00000000 100 0 0 10 0
   3: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12348 1 00000000 100 0 0 10 0
`
	ports := ipguard.ParseProcNetTCPListeningPorts(strings.NewReader(sample))
	if !ports[8443] || !ports[8080] || !ports[22] {
		t.Fatalf("expected 8443, 8080, 22 in listening ports, got %v", ports)
	}
	if ports[443] {
		t.Fatalf("expected non-LISTEN port 443 not to be included, got %v", ports)
	}
}

func TestRealNftJSONCompatibilityAndStrictRuleVerification(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	exp1h := now.Add(time.Hour)
	expiredPast := now.Add(-time.Minute)

	script, err := ipguard.RenderNftRuleset(
		[]int{8443},
		[]ipguard.DesiredBan{
			{IP: netip.MustParseAddr("198.51.100.5"), ExpiresAt: &exp1h},
			{IP: netip.MustParseAddr("203.0.113.8"), ExpiresAt: nil},
			{IP: netip.MustParseAddr("2001:db8::9"), ExpiresAt: &exp1h},
			{IP: netip.MustParseAddr("192.0.2.99"), ExpiresAt: &expiredPast},
		},
		now,
	)
	if err != nil {
		t.Fatalf("render ruleset: %v", err)
	}
	for _, want := range []string{
		"add table inet portal_ip_guard",
		"delete table inet portal_ip_guard",
		"table inet portal_ip_guard {",
		"type filter hook input priority -10; policy accept;",
		`iifname "lo" accept`,
		"ct state established,related accept",
		"ct state new tcp dport 8443 ip saddr @blocked_v4 drop",
		"ct state new tcp dport 8443 ip6 saddr @blocked_v6 drop",
		"198.51.100.5 timeout 3600s",
		"203.0.113.8",
		"2001:db8::9 timeout 3600s",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("rendered nft script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "192.0.2.99") {
		t.Fatalf("expired IP should not appear in nft script:\n%s", script)
	}

	// Empty active bans -> cleanly delete dedicated table only.
	if delScript, err := ipguard.RenderNftRuleset([]int{8443}, nil, now); err != nil || delScript != ipguard.RenderNftDeleteTable() {
		t.Fatalf("expected delete table script, err=%v got:\n%s", err, delScript)
	}

	// Forbidden IP rejected.
	if _, err := ipguard.RenderNftRuleset([]int{8443}, []ipguard.DesiredBan{{IP: netip.MustParseAddr("127.0.0.1")}}, now); !errors.Is(err, ipguard.ErrProtectedIP) {
		t.Fatalf("expected ErrProtectedIP for loopback, got %v", err)
	}

	// Real nftables v1.1.1 single-port JSON captured verbatim from isolated Alpine 3.21 container.
	realSinglePortJSON := `{"nftables": [{"metainfo": {"version": "1.1.1", "release_name": "Commodore Bullmoose #2", "json_schema_version": 1}}, {"table": {"family": "inet", "name": "portal_ip_guard", "handle": 2}}, {"chain": {"family": "inet", "table": "portal_ip_guard", "name": "input", "handle": 1, "type": "filter", "hook": "input", "prio": -10, "policy": "accept"}}, {"set": {"family": "inet", "name": "blocked_v4", "table": "portal_ip_guard", "type": "ipv4_addr", "handle": 2, "flags": ["timeout"], "elem": [{"elem": {"val": "198.51.100.5", "timeout": 3600, "expires": 3599}}, "203.0.113.8"]}}, {"set": {"family": "inet", "name": "blocked_v6", "table": "portal_ip_guard", "type": "ipv6_addr", "handle": 3, "flags": ["timeout"], "elem": [{"elem": {"val": "2001:db8::9", "timeout": 3600, "expires": 3599}}]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 4, "expr": [{"match": {"op": "==", "left": {"meta": {"key": "iifname"}}, "right": "lo"}}, {"accept": null}]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 5, "expr": [{"match": {"op": "in", "left": {"ct": {"key": "state"}}, "right": ["established", "related"]}}, {"accept": null}]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 6, "expr": [{"match": {"op": "in", "left": {"ct": {"key": "state"}}, "right": "new"}}, {"match": {"op": "==", "left": {"payload": {"protocol": "tcp", "field": "dport"}}, "right": 8443}}, {"match": {"op": "==", "left": {"payload": {"protocol": "ip", "field": "saddr"}}, "right": "@blocked_v4"}}, {"drop": null}]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 7, "expr": [{"match": {"op": "in", "left": {"ct": {"key": "state"}}, "right": "new"}}, {"match": {"op": "==", "left": {"payload": {"protocol": "tcp", "field": "dport"}}, "right": 8443}}, {"match": {"op": "==", "left": {"payload": {"protocol": "ip6", "field": "saddr"}}, "right": "@blocked_v6"}}, {"drop": null}]}}]}`
	ks1, err := ipguard.ParseNftTableJSON([]byte(realSinglePortJSON))
	if err != nil {
		t.Fatalf("parse real single-port nft json: %v", err)
	}
	if !ipguard.KernelRulesValidForPorts(ks1, []int{8443}) {
		t.Fatalf("expected valid kernel rules for [8443], got %+v", ks1)
	}
	if !ipguard.IsIPEnforcedInKernel(ks1, "198.51.100.5", []int{8443}) ||
		!ipguard.IsIPEnforcedInKernel(ks1, "203.0.113.8", []int{8443}) ||
		!ipguard.IsIPEnforcedInKernel(ks1, "2001:db8::9", []int{8443}) {
		t.Fatalf("expected all 3 IPs enforced, got %+v", ks1)
	}
	if ipguard.KernelRulesValidForPorts(ks1, []int{9443}) || ipguard.IsIPEnforcedInKernel(ks1, "198.51.100.5", []int{9443}) {
		t.Fatal("mismatched target port [9443] must NOT pass verification")
	}

	// Real nftables v1.1.1 multi-port JSON captured verbatim from isolated Alpine 3.21 container.
	realMultiPortJSON := `{"nftables": [{"metainfo": {"version": "1.1.1", "release_name": "Commodore Bullmoose #2", "json_schema_version": 1}}, {"table": {"family": "inet", "name": "portal_ip_guard", "handle": 3}}, {"chain": {"family": "inet", "table": "portal_ip_guard", "name": "input", "handle": 1, "type": "filter", "hook": "input", "prio": -10, "policy": "accept"}}, {"set": {"family": "inet", "name": "blocked_v4", "table": "portal_ip_guard", "type": "ipv4_addr", "handle": 2, "flags": ["timeout"], "elem": [{"elem": {"val": "198.51.100.5", "timeout": 2, "expires": 1}}]}}, {"set": {"family": "inet", "name": "blocked_v6", "table": "portal_ip_guard", "type": "ipv6_addr", "handle": 3, "flags": ["timeout"]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 4, "expr": [{"match": {"op": "==", "left": {"meta": {"key": "iifname"}}, "right": "lo"}}, {"accept": null}]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 5, "expr": [{"match": {"op": "in", "left": {"ct": {"key": "state"}}, "right": ["established", "related"]}}, {"accept": null}]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 7, "expr": [{"match": {"op": "in", "left": {"ct": {"key": "state"}}, "right": "new"}}, {"match": {"op": "==", "left": {"payload": {"protocol": "tcp", "field": "dport"}}, "right": {"set": [8443, 9443]}}}, {"match": {"op": "==", "left": {"payload": {"protocol": "ip", "field": "saddr"}}, "right": "@blocked_v4"}}, {"drop": null}]}}, {"rule": {"family": "inet", "table": "portal_ip_guard", "chain": "input", "handle": 9, "expr": [{"match": {"op": "in", "left": {"ct": {"key": "state"}}, "right": "new"}}, {"match": {"op": "==", "left": {"payload": {"protocol": "tcp", "field": "dport"}}, "right": {"set": [8443, 9443]}}}, {"match": {"op": "==", "left": {"payload": {"protocol": "ip6", "field": "saddr"}}, "right": "@blocked_v6"}}, {"drop": null}]}}]}`
	ksMulti, err := ipguard.ParseNftTableJSON([]byte(realMultiPortJSON))
	if err != nil {
		t.Fatalf("parse real multi-port nft json: %v", err)
	}
	if !ipguard.KernelRulesValidForPorts(ksMulti, []int{8443, 9443}) {
		t.Fatalf("expected valid multi-port rules [8443 9443], got %+v", ksMulti)
	}

	// Corrupted/incomplete kernel states MUST NOT pass verification even when IP is in set!
	corruptCases := []struct {
		name string
		json string
	}{
		{
			name: "IP in set but chain and drop rules completely missing (empty TargetPorts)",
			json: `{"nftables":[{"table":{"family":"inet","name":"portal_ip_guard"}},{"set":{"family":"inet","table":"portal_ip_guard","name":"blocked_v4","type":"ipv4_addr","elem":["198.51.100.5"]}},{"set":{"family":"inet","table":"portal_ip_guard","name":"blocked_v6","type":"ipv6_addr"}}]}`,
		},
		{
			name: "missing loopback accept guard",
			json: strings.ReplaceAll(realSinglePortJSON, `"right": "lo"`, `"right": "eth99"`),
		},
		{
			name: "wrong chain policy drop",
			json: strings.ReplaceAll(realSinglePortJSON, `"policy": "accept"`, `"policy": "drop"`),
		},
		{
			name: "missing v6 drop rule",
			json: strings.ReplaceAll(realSinglePortJSON, `"@blocked_v6"`, `"@other_set"`),
		},
	}
	for _, cc := range corruptCases {
		t.Run("reject corrupt: "+cc.name, func(t *testing.T) {
			ks, err := ipguard.ParseNftTableJSON([]byte(cc.json))
			if err != nil {
				t.Fatalf("parse json: %v", err)
			}
			if ipguard.KernelRulesValidForPorts(ks, []int{8443}) {
				t.Fatalf("corrupt state %s must NOT validate: %+v", cc.name, ks)
			}
			if ipguard.IsIPEnforcedInKernel(ks, "198.51.100.5", []int{8443}) {
				t.Fatalf("corrupt state %s must NOT mark IP enforced", cc.name)
			}
		})
	}
}

func TestKernelReadFailurePermissionLossAndResidualTable(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	logPath := filepath.Join(t.TempDir(), "ufw.log")
	appendLines(t, logPath, nil)

	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	fake := NewFakeEnforcer()
	mgr := ipguard.New(st, config.Config{
		ListenAddr:         ":8080",
		IPGuardLogPath:     logPath,
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
	}, nil)
	mgr.SetEnforcer(fake)
	mgr.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 443, 22))
	mgr.SetNowFunc(func() time.Time { return now })
	_ = mgr.Init(ctx)

	// 1. Sync succeeds, but immediate ReadState fails -> MUST NOT mark KernelEnforced or InSync!
	fake.SetReadErr(errors.New("netlink EPERM on read"))
	ban, ov, err := mgr.ManualBan(ctx, "198.51.100.5", "1h", "测试回读失败", "admin")
	if err != nil {
		t.Fatalf("expected ban write to persist with unverified state, got err: %v", err)
	}
	if ban.KernelEnforced {
		t.Fatal("ReadState failure after Sync MUST NOT report KernelEnforced=true")
	}
	if ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelVerifyState != ipguard.KernelVerifyUnverified || ov.Status.Enforcer.LastReadError == "" {
		t.Fatalf("expected unverified status with LastReadError, got %+v", ov.Status.Enforcer)
	}

	// 2. ReadState returns incomplete table (IP in set, but drop rules missing -> empty ports) -> MUST NOT report InSync or KernelEnforced!
	fake.SetReadErr(nil)
	fake.SetOverrideKernelState(&ipguard.KernelState{
		TablePresent: true,
		ChainValid:   true,
		V4SetPresent: true,
		V6SetPresent: true,
		BlockedIPs:   map[string]bool{"198.51.100.5": true},
	})
	ov, _ = mgr.Overview(ctx)
	if ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelVerifyState != ipguard.KernelVerifyMismatch {
		t.Fatalf("empty/missing drop rules must NOT be InSync, got %+v", ov.Status.Enforcer)
	}
	if ov.Bans[0].KernelEnforced {
		t.Fatal("IP in set without verified drop rules must NOT report KernelEnforced=true")
	}

	// 3. Recover full rules -> verified! Then lose CAP_NET_ADMIN -> stale KernelEnforced MUST be cleared immediately!
	fake.SetOverrideKernelState(nil)
	ov, _ = mgr.Refresh(ctx)
	if !ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelVerifyState != ipguard.KernelVerifyVerified || !ov.Bans[0].KernelEnforced {
		t.Fatalf("expected verified after recovery, got enf=%+v ban=%+v", ov.Status.Enforcer, ov.Bans[0])
	}

	fake.SetProbeErr(errors.New("缺少 CAP_NET_ADMIN 权限"))
	fake.SetReadErr(errors.New("缺少 CAP_NET_ADMIN 权限"))
	ov, _ = mgr.Overview(ctx)
	if ov.Status.Enforcer.Available || ov.Status.Enforcer.InSync || ov.Bans[0].KernelEnforced || ov.Status.Enforcer.KernelActiveCount != 0 {
		t.Fatalf("permission loss must clear stale kernel judgment immediately, got enf=%+v ban=%+v", ov.Status.Enforcer, ov.Bans[0])
	}

	// 4. Residual table under unconfigured/conflicted target ports -> ZERO writes AND explicit residual warning!
	st2 := openTempStore(t)
	fake2 := NewFakeEnforcer()
	fake2.SeedResidualTable([]int{8443}, "198.51.100.55")
	mgrConflict := ipguard.New(st2, config.Config{
		ListenAddr:         ":8080",
		IPGuardTargetPorts: []int{443}, // conflicts with CF 443!
		IPGuardSSHPorts:    []int{22},
	}, nil)
	mgrConflict.SetEnforcer(fake2)
	mgrConflict.SetListeningTCPPortsFunc(okListeningPorts(443, 8080, 22))
	mgrConflict.SetNowFunc(func() time.Time { return now })

	ov2, err := mgrConflict.Overview(ctx)
	if err != nil {
		t.Fatalf("overview under conflict: %v", err)
	}
	if fake2.SyncCalls() != 0 {
		t.Fatalf("conflicted config must perform ZERO writes, got %d", fake2.SyncCalls())
	}
	if !ov2.Status.Enforcer.ResidualTable || ov2.Status.Enforcer.KernelVerifyState != ipguard.KernelVerifyResidual || !ov2.Status.Enforcer.KernelTablePresent {
		t.Fatalf("expected residual table detection, got %+v", ov2.Status.Enforcer)
	}
	if !strings.Contains(ov2.Status.Enforcer.Error, "nft delete table inet portal_ip_guard") {
		t.Fatalf("expected explicit manual cleanup command in residual error, got %q", ov2.Status.Enforcer.Error)
	}
}

func TestListeningPortsFailureBlocksAutoBan(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	logPath := filepath.Join(t.TempDir(), "ufw.log")
	appendLines(t, logPath, nil)

	curTime := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	fake := NewFakeEnforcer()
	mgr := ipguard.New(st, config.Config{
		ListenAddr:         ":8080",
		IPGuardLogPath:     logPath,
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
	}, nil)
	mgr.SetEnforcer(fake)
	mgr.SetNowFunc(func() time.Time { return curTime })
	mgr.SetListeningTCPPortsFunc(func() (map[int]bool, error) {
		return nil, errors.New("open /proc/net/tcp: permission denied")
	})
	_ = mgr.Init(ctx)

	// Cannot enable auto-ban when listening-port discovery fails.
	if _, err := mgr.SetAutoBanEnabled(ctx, true); !errors.Is(err, ipguard.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable when listening ports unreadable, got %v", err)
	}

	// Even if auto_ban_enabled was already persisted as true before /proc became unreadable,
	// scanning logs MUST NOT assume empty listening ports or trigger auto-ban!
	enabledAt := curTime
	_ = st.SaveIPGuardConfig(ctx, store.IPGuardConfig{AutoBanEnabled: true, AutoBanEnabledAt: &enabledAt})
	var lines []string
	for i := 0; i < 12; i++ {
		lines = append(lines, makeUFWBlockLine(curTime.Add(time.Minute+time.Duration(i)*time.Second), "198.51.100.33", 5001+i, 40000+i))
	}
	curTime = curTime.Add(6 * time.Minute)
	for i := 0; i < 12; i++ {
		lines = append(lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.33", 5101+i, 41000+i))
	}
	appendLines(t, logPath, lines)

	_ = mgr.Tick(ctx)
	ov, _ := mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 || ov.Status.ListeningPortsAvailable || ov.Status.ListeningPortsError == "" || ov.Config.AutoBanEffective {
		t.Fatalf("listening port failure must block auto-ban and report honestly, got summary=%+v status=%+v cfg=%+v",
			ov.Summary, ov.Status, ov.Config)
	}
}

func TestProtectedPortConflictAndUnconfiguredForbidsWrites(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name           string
		targetPorts    []int
		invalidPorts   []string
		sshPorts       []int
		protectedPorts []int
		listenAddr     string
		xuiURL         string
		wantConflict   bool
		wantErr        error
	}{
		{
			name:        "unconfigured target ports",
			targetPorts: nil,
			sshPorts:    []int{22},
			listenAddr:  ":8080",
			wantErr:     ipguard.ErrUnavailable,
		},
		{
			name:         "invalid target port token",
			targetPorts:  []int{8443},
			invalidPorts: []string{"notaport"},
			sshPorts:     []int{22},
			listenAddr:   ":8080",
			wantConflict: true,
			wantErr:      ipguard.ErrConfigConflict,
		},
		{
			name:         "conflict with default SSH 22",
			targetPorts:  []int{8443, 22},
			sshPorts:     []int{22},
			listenAddr:   ":8080",
			wantConflict: true,
			wantErr:      ipguard.ErrConfigConflict,
		},
		{
			name:         "conflict with custom SSH port 22222",
			targetPorts:  []int{22222},
			sshPorts:     []int{22, 22222},
			listenAddr:   ":8080",
			wantConflict: true,
			wantErr:      ipguard.ErrConfigConflict,
		},
		{
			name:         "conflict with CF origin 443",
			targetPorts:  []int{443},
			sshPorts:     []int{22},
			listenAddr:   ":8080",
			wantConflict: true,
			wantErr:      ipguard.ErrConfigConflict,
		},
		{
			name:         "conflict with Portal listen port 8080",
			targetPorts:  []int{8080},
			sshPorts:     []int{22},
			listenAddr:   "127.0.0.1:8080",
			wantConflict: true,
			wantErr:      ipguard.ErrConfigConflict,
		},
		{
			name:         "conflict with 3x-ui panel port from DB settings",
			targetPorts:  []int{2053},
			sshPorts:     []int{22},
			listenAddr:   ":8080",
			xuiURL:       "http://127.0.0.1:2053/panel-xyz",
			wantConflict: true,
			wantErr:      ipguard.ErrConfigConflict,
		},
		{
			name:           "conflict with extra protected port",
			targetPorts:    []int{9090},
			sshPorts:       []int{22},
			protectedPorts: []int{9090},
			listenAddr:     ":8080",
			wantConflict:   true,
			wantErr:        ipguard.ErrConfigConflict,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := openTempStore(t)
			if tc.xuiURL != "" {
				s, _ := st.GetSiteSettings(ctx)
				s.XUI = model.XUIConfig{BaseURL: tc.xuiURL, AuthMode: model.XUIAuthBearer}
				if err := st.SaveSiteSettings(ctx, s); err != nil {
					t.Fatalf("save settings: %v", err)
				}
			}
			logPath := filepath.Join(t.TempDir(), "ufw.log")
			appendLines(t, logPath, nil)

			fake := NewFakeEnforcer()
			mgr := ipguard.New(st, config.Config{
				ListenAddr:                tc.listenAddr,
				IPGuardLogPath:            logPath,
				IPGuardTargetPorts:        tc.targetPorts,
				IPGuardInvalidTargetPorts: tc.invalidPorts,
				IPGuardSSHPorts:           tc.sshPorts,
				IPGuardProtectedPorts:     tc.protectedPorts,
			}, nil)
			mgr.SetEnforcer(fake)
			mgr.SetListeningTCPPortsFunc(okListeningPorts(22, 443, 8080))
			mgr.SetNowFunc(func() time.Time { return now })

			ov, err := mgr.Overview(ctx)
			if err != nil {
				t.Fatalf("overview should degrade gracefully, got err: %v", err)
			}
			if ov.Status.Enforcer.Available {
				t.Fatalf("expected enforcer unavailable for %s", tc.name)
			}
			if ov.Status.Enforcer.ConfigConflict != tc.wantConflict {
				t.Fatalf("expected conflict=%v, got %v (err=%s)", tc.wantConflict, ov.Status.Enforcer.ConfigConflict, ov.Status.Enforcer.Error)
			}

			if _, _, err := mgr.ManualBan(ctx, "198.51.100.5", "1h", "test reason", "admin"); !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected ManualBan error %v, got %v", tc.wantErr, err)
			}
			if _, err := mgr.SetAutoBanEnabled(ctx, true); !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected SetAutoBanEnabled error %v, got %v", tc.wantErr, err)
			}
			if fake.SyncCalls() != 0 {
				t.Fatalf("expected ZERO firewall writes when unconfigured/conflicted, got %d", fake.SyncCalls())
			}
		})
	}
}

func TestDetectionBoundariesAndExclusions(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	logPath := filepath.Join(t.TempDir(), "ufw.log")
	appendLines(t, logPath, nil)

	curTime := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	fake := NewFakeEnforcer()
	mgr := ipguard.New(st, config.Config{
		ListenAddr:         "127.0.0.1:8080",
		XUIBaseURL:         "http://127.0.0.1:2053/p",
		IPGuardLogPath:     logPath,
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22, 22222},
	}, nil)
	mgr.SetEnforcer(fake)
	mgr.SetNowFunc(func() time.Time { return curTime })
	mgr.SetListeningTCPPortsFunc(okListeningPorts(9443, 8443, 8080, 443, 22, 22222))
	mgr.SetActiveInboundPortFunc(func(port int) bool { return port == 18443 })

	if err := mgr.Init(ctx); err != nil {
		t.Fatalf("init: %v", err)
	}

	ov, err := mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if ov.Config.AutoBanEnabled {
		t.Fatal("expected auto_ban_enabled default false")
	}

	// 1. Excluded ports & non-target logs must never count.
	curTime = time.Date(2026, 12, 31, 10, 1, 0, 0, time.UTC)
	var noiseLines []string
	for idx, p := range []int{22, 22222, 443, 8080, 2053, 8443, 18443, 9443} {
		noiseLines = append(noiseLines, makeUFWBlockLine(curTime.Add(time.Duration(idx)*time.Second), "198.51.100.1", p, 40000+idx))
	}
	noiseLines = append(noiseLines,
		"2026-12-31T10:01:20Z vps kernel: [UFW BLOCK] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=UDP SPT=50000 DPT=53",
		"2026-12-31T10:01:21Z vps kernel: [UFW ALLOW] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=50001 DPT=1001 SYN",
		"2026-12-31T10:01:22Z vps kernel: [PORTAL_IP_GUARD DROP] IN=eth0 OUT= SRC=198.51.100.1 DST=203.0.113.10 PROTO=TCP SPT=50002 DPT=1002 SYN",
	)
	appendLines(t, logPath, noiseLines)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick noise: %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if len(ov.Anomalies) != 0 {
		t.Fatalf("expected 0 anomalies from excluded/non-target logs, got %+v", ov.Anomalies)
	}

	// 2-5. Single-port retry, 9-port dupes, single-window 10 ports, and pre-switch 2-window scanner.
	var w1Lines []string
	for i := 0; i < 25; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.10", 23, 41000+i))
	}
	for i := 0; i < 15; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.11", 2001+(i%9), 42000+i))
	}
	for i := 0; i < 10; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.12", 3001+i, 43000+i))
	}
	for i := 0; i < 10; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.13", 4001+i, 44000+i))
	}
	appendLines(t, logPath, w1Lines)
	_ = mgr.Tick(ctx)

	curTime = time.Date(2026, 12, 31, 10, 6, 0, 0, time.UTC)
	var w2OffLines []string
	for i := 0; i < 25; i++ {
		w2OffLines = append(w2OffLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.10", 23, 45000+i))
	}
	for i := 0; i < 10; i++ {
		w2OffLines = append(w2OffLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.13", 4101+i, 46000+i))
	}
	appendLines(t, logPath, w2OffLines)
	_ = mgr.Tick(ctx)

	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 || ov.Summary.TodaySuspiciousCount != 2 {
		t.Fatalf("unexpected pre-switch summary: %+v", ov.Summary)
	}

	// Turn auto-ban ON at 10:07:00.
	// Neither refresh NOR a stray packet + replay of pre-switch evidence for .13 may trigger an auto-ban!
	curTime = time.Date(2026, 12, 31, 10, 7, 0, 0, time.UTC)
	if _, err := mgr.SetAutoBanEnabled(ctx, true); err != nil {
		t.Fatalf("enable auto-ban: %v", err)
	}
	curTime = time.Date(2026, 12, 31, 10, 7, 30, 0, time.UTC)
	appendLines(t, logPath, []string{
		makeUFWBlockLine(time.Date(2026, 12, 31, 10, 6, 5, 0, time.UTC), "198.51.100.13", 4101, 46999), // replayed pre-switch
		makeUFWBlockLine(curTime, "198.51.100.13", 4999, 47000),                                        // single post-switch hit
	})
	ov, _ = mgr.Refresh(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("pre-switch evidence + stray hit/replay MUST NOT trigger auto-ban, got %d bans", ov.Summary.ActiveBanCount)
	}

	// Fresh post-switch consecutive windows: .14 (9+10, no ban), .12 (non-consecutive W1+W3, no ban), .15 (12+15, ban 1h!).
	curTime = time.Date(2026, 12, 31, 10, 8, 0, 0, time.UTC)
	var w2OnLines []string
	for i := 0; i < 9; i++ {
		w2OnLines = append(w2OnLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.14", 5001+i, 47100+i))
	}
	for i := 0; i < 12; i++ {
		w2OnLines = append(w2OnLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.15", 6001+i, 48000+i))
	}
	w2OnLines = append(w2OnLines, makeUFWBlockLine(curTime.Add(20*time.Second), "198.51.100.15", 6001, 48999))
	appendLines(t, logPath, w2OnLines)
	_ = mgr.Tick(ctx)
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("single post-switch window must only mark suspicious, got %d bans", ov.Summary.ActiveBanCount)
	}

	curTime = time.Date(2026, 12, 31, 10, 11, 0, 0, time.UTC)
	var w3Lines []string
	for i := 0; i < 10; i++ {
		w3Lines = append(w3Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.12", 3101+i, 49000+i))
	}
	for i := 0; i < 10; i++ {
		w3Lines = append(w3Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.14", 5101+i, 50000+i))
	}
	for i := 0; i < 15; i++ {
		w3Lines = append(w3Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.15", 6101+i, 51000+i))
	}
	appendLines(t, logPath, w3Lines)
	_ = mgr.Tick(ctx)

	ov, err = mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("overview after w3: %v", err)
	}
	if ov.Summary.ActiveBanCount != 1 || ov.Summary.TodayAutoBanCount != 1 {
		t.Fatalf("expected exactly 1 active auto-ban (.15), got active=%d todayAuto=%d", ov.Summary.ActiveBanCount, ov.Summary.TodayAutoBanCount)
	}
	ban := ov.Bans[0]
	if ban.IP != "198.51.100.15" || ban.TriggerWindow1Ports != 12 || ban.TriggerWindow2Ports != 15 || !ban.KernelEnforced {
		t.Fatalf("unexpected auto-ban: %+v", ban)
	}
	if !strings.Contains(ban.Reason, "12") || !strings.Contains(ban.Reason, "15") {
		t.Fatalf("expected actual counts in reason, got %q", ban.Reason)
	}
}

func TestColdStartHistoricalLogsRotationCursorAtomicityAndRestartDedup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "portal.db")
	logPath := filepath.Join(dir, "ufw.log")

	curTime := time.Date(2026, 12, 31, 12, 10, 0, 0, time.UTC)

	// Verify LogTailer.ReadNewLines does NOT mutate in-memory offset until CommitState.
	tailTestFile := filepath.Join(dir, "tail-atomicity.log")
	appendLines(t, tailTestFile, []string{"line-old"})
	tl := ipguard.NewLogTailer(tailTestFile)
	initSt, err := tl.PrepareSkipExisting()
	if err != nil {
		t.Fatalf("PrepareSkipExisting: %v", err)
	}
	tl.CommitState(initSt)
	appendLines(t, tailTestFile, []string{"line-1", "line-2"})
	lines1, nextSt, _, err := tl.ReadNewLines()
	if err != nil || len(lines1) != 2 {
		t.Fatalf("expected 2 unread lines, got %v err=%v", lines1, err)
	}
	// Do NOT call CommitState (simulating DB write failure) -> next ReadNewLines MUST return the same 2 lines!
	linesRetry, _, _, err := tl.ReadNewLines()
	if err != nil || len(linesRetry) != 2 {
		t.Fatalf("uncommitted cursor must re-read same 2 lines on retry, got %v err=%v", linesRetry, err)
	}
	tl.CommitState(nextSt)
	linesAfterCommit, _, _, err := tl.ReadNewLines()
	if err != nil || len(linesAfterCommit) != 0 {
		t.Fatalf("committed cursor must read 0 lines, got %v err=%v", linesAfterCommit, err)
	}

	// Pre-populate historical logs BEFORE first Manager starts.
	var preExisting []string
	for i := 0; i < 10; i++ {
		preExisting = append(preExisting, makeUFWBlockLine(curTime.Add(-9*time.Minute+time.Duration(i)*time.Second), "198.51.100.50", 7001+i, 40000+i))
		preExisting = append(preExisting, makeUFWBlockLine(curTime.Add(-4*time.Minute+time.Duration(i)*time.Second), "198.51.100.50", 7101+i, 41000+i))
	}
	appendLines(t, logPath, preExisting)

	st1, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	fake1 := NewFakeEnforcer()
	cfg := config.Config{
		ListenAddr:         ":8080",
		IPGuardLogPath:     logPath,
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
	}
	mgr1 := ipguard.New(st1, cfg, nil)
	mgr1.SetEnforcer(fake1)
	mgr1.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
	mgr1.SetNowFunc(func() time.Time { return curTime })
	_ = mgr1.Init(ctx)
	_, _ = mgr1.SetAutoBanEnabled(ctx, true)
	_ = mgr1.Tick(ctx)

	ov, _ := mgr1.Overview(ctx)
	if len(ov.Anomalies) != 0 || ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("cold start must skip pre-existing historical logs; anomalies=%d bans=%d", len(ov.Anomalies), ov.Summary.ActiveBanCount)
	}

	// Live events + restart + rotation replay dedup.
	live1 := makeUFWBlockLine(curTime.Add(5*time.Second), "198.51.100.52", 8001, 44001)
	live2 := makeUFWBlockLine(curTime.Add(6*time.Second), "198.51.100.52", 8002, 44002)
	appendLines(t, logPath, []string{live1, live2})
	_ = mgr1.Tick(ctx)
	_ = st1.Close()

	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer st2.Close()

	mgr2 := ipguard.New(st2, cfg, nil)
	mgr2.SetEnforcer(fake1)
	mgr2.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
	mgr2.SetNowFunc(func() time.Time { return curTime.Add(10 * time.Second) })
	_ = mgr2.Init(ctx)
	_ = mgr2.Tick(ctx)

	det, err := mgr2.GetIPDetail(ctx, "198.51.100.52")
	if err != nil || det.Anomaly == nil || det.Anomaly.HitCount != 2 {
		t.Fatalf("expected hit_count=2 after restart, got %+v err=%v", det.Anomaly, err)
	}

	if err := os.Rename(logPath, logPath+".1"); err != nil {
		t.Fatalf("rename for rotation: %v", err)
	}
	live3 := makeUFWBlockLine(curTime.Add(15*time.Second), "198.51.100.52", 8003, 44003)
	appendLines(t, logPath, []string{live2, live3})
	_ = mgr2.Tick(ctx)
	det, _ = mgr2.GetIPDetail(ctx, "198.51.100.52")
	if det.Anomaly == nil || det.Anomaly.HitCount != 3 || det.Anomaly.DistinctPortCount != 3 {
		t.Fatalf("expected rotation replay dedup (hits=3, ports=3), got %+v", det.Anomaly)
	}
}

func TestSevenDayPruneActiveIPAccuracyAndZeroIdleWrites(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	logPath := filepath.Join(t.TempDir(), "ufw.log")
	appendLines(t, logPath, nil)

	day0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	curTime := day0
	fake := NewFakeEnforcer()
	mgr := ipguard.New(st, config.Config{
		ListenAddr:         ":8080",
		IPGuardLogPath:     logPath,
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
	}, nil)
	mgr.SetEnforcer(fake)
	mgr.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
	mgr.SetNowFunc(func() time.Time { return curTime })
	_ = mgr.Init(ctx)

	// Day 0: IP .60 hits 10 distinct closed ports (port 23 hit twice -> 11 total hits, suspicious = true!).
	var day0Lines []string
	for i := 0; i < 10; i++ {
		day0Lines = append(day0Lines, makeUFWBlockLine(day0.Add(time.Duration(i)*time.Second), "198.51.100.60", 23+i, 40000+i))
	}
	day0Lines = append(day0Lines, makeUFWBlockLine(day0.Add(30*time.Second), "198.51.100.60", 23, 40099))
	appendLines(t, logPath, day0Lines)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("day0 tick: %v", err)
	}
	det0, _ := mgr.GetIPDetail(ctx, "198.51.100.60")
	if det0.Anomaly == nil || det0.Anomaly.HitCount != 11 || !det0.Anomaly.Suspicious || det0.Anomaly.LastSuspiciousAt == nil {
		t.Fatalf("expected day0 suspicious anomaly (11 hits), got %+v", det0.Anomaly)
	}

	// Day 8 (past 7-day retention): IP .60 hits only 2 ports (port 23 once, port 80 once).
	day8 := day0.Add(8 * 24 * time.Hour)
	curTime = day8
	appendLines(t, logPath, []string{
		makeUFWBlockLine(day8.Add(10*time.Second), "198.51.100.60", 23, 41001),
		makeUFWBlockLine(day8.Add(20*time.Second), "198.51.100.60", 80, 41002),
	})
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("day8 tick: %v", err)
	}

	det8, err := mgr.GetIPDetail(ctx, "198.51.100.60")
	if err != nil || det8.Anomaly == nil {
		t.Fatalf("expected still-active anomaly after 7d prune, got %+v err=%v", det8.Anomaly, err)
	}
	if det8.Anomaly.HitCount != 2 || det8.Anomaly.DistinctPortCount != 2 {
		t.Fatalf("expected recomputed 7d hit_count=2 distinct_port_count=2, got %+v", det8.Anomaly)
	}
	if !det8.Anomaly.FirstSeenAt.Equal(day8.Add(10*time.Second)) || !det8.Anomaly.LastSeenAt.Equal(day8.Add(20*time.Second)) {
		t.Fatalf("expected first/last seen recomputed strictly within 7d window, got first=%v last=%v",
			det8.Anomaly.FirstSeenAt, det8.Anomaly.LastSeenAt)
	}
	if det8.Anomaly.Suspicious || det8.Anomaly.LastSuspiciousAt != nil {
		t.Fatalf("expected suspicious=false and last_suspicious_at=nil after day0 suspicious window expired, got %+v", det8.Anomaly)
	}
	if len(det8.Ports) != 2 {
		t.Fatalf("expected 2 per-port rows within 7d window, got %+v", det8.Ports)
	}
	for _, p := range det8.Ports {
		if p.HitCount != 1 || p.FirstSeenAt.Before(day8) {
			t.Fatalf("expected per-port stats recomputed within 7d window, got %+v", p)
		}
	}

	// Verify idle Tick (nothing expired, no new log bytes) does not run full-table rewrite.
	n, err := st.PruneIPGuardAnomalies(ctx, day8.Add(-ipguard.AnomalyRetention), ipguard.MinDistinctPorts, day8)
	if err != nil || n != 0 {
		t.Fatalf("expected 0 pruned on idle second prune, got n=%d err=%v", n, err)
	}
}

func TestOver200BansAllActiveReachableAndExactCounts(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	now := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)

	// Seed 215 active bans and 125 historical (unbanned) bans directly in SQLite.
	var oldestActiveID int64
	for i := 0; i < 215; i++ {
		ip := fmt.Sprintf("198.51.%d.%d", i/250, (i%250)+1)
		exp := now.Add(24 * time.Hour)
		created, err := st.CreateIPGuardBan(ctx, store.IPGuardBanRow{
			IP:          ip,
			Source:      store.IPGuardBanSourceManual,
			Status:      store.IPGuardBanStatusActive,
			DurationKey: ipguard.Duration24H,
			Reason:      fmt.Sprintf("active ban #%d", i+1),
			CreatedBy:   "admin",
			CreatedAt:   now.Add(time.Duration(i) * time.Second),
			ExpiresAt:   &exp,
		}, false, 0)
		if err != nil {
			t.Fatalf("seed active ban %d: %v", i, err)
		}
		if i == 0 {
			oldestActiveID = created.ID
		}
	}
	for i := 0; i < 125; i++ {
		ip := fmt.Sprintf("203.0.%d.%d", i/250, (i%250)+1)
		exp := now.Add(time.Hour)
		created, err := st.CreateIPGuardBan(ctx, store.IPGuardBanRow{
			IP:          ip,
			Source:      store.IPGuardBanSourceManual,
			Status:      store.IPGuardBanStatusActive,
			DurationKey: ipguard.Duration1H,
			Reason:      fmt.Sprintf("history ban #%d", i+1),
			CreatedBy:   "admin",
			CreatedAt:   now.Add(-time.Hour + time.Duration(i)*time.Second),
			ExpiresAt:   &exp,
		}, false, 0)
		if err != nil {
			t.Fatalf("seed history ban %d: %v", i, err)
		}
		if _, err := st.MarkIPGuardBanUnbanned(ctx, created.ID, "admin", now.Add(-30*time.Minute)); err != nil {
			t.Fatalf("mark unbanned %d: %v", i, err)
		}
	}

	fake := NewFakeEnforcer()
	mgr := ipguard.New(st, config.Config{
		ListenAddr:         ":8080",
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
	}, nil)
	mgr.SetEnforcer(fake)
	mgr.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
	mgr.SetNowFunc(func() time.Time { return now.Add(5 * time.Minute) })
	_ = mgr.Init(ctx)

	ov, err := mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if ov.Summary.ActiveBanCount != 215 || ov.Summary.HistoryBanCount != 125 {
		t.Fatalf("expected exact counts active=215 history=125, got %+v", ov.Summary)
	}
	if !ov.HasMoreHistory {
		t.Fatal("expected HasMoreHistory=true when 125 history bans > 100 default page")
	}

	// Verify ALL 215 active bans (including the oldest one beyond 200) are present in ov.Bans!
	activeSeen := 0
	foundOldest := false
	for _, b := range ov.Bans {
		if b.Status == store.IPGuardBanStatusActive {
			activeSeen++
			if b.ID == oldestActiveID {
				foundOldest = true
			}
		}
	}
	if activeSeen != 215 || !foundOldest {
		t.Fatalf("expected all 215 active bans including oldest id=%d in overview, got activeSeen=%d foundOldest=%v",
			oldestActiveID, activeSeen, foundOldest)
	}

	// Verify remaining 25 historical bans are reachable via ListBans pagination!
	page2, err := mgr.ListBans(ctx, "history", 100, 100, "")
	if err != nil {
		t.Fatalf("ListBans page 2: %v", err)
	}
	if page2.Total != 125 || len(page2.Items) != 25 || page2.HasMore {
		t.Fatalf("expected 25 remaining history items (total=125, hasMore=false), got len=%d total=%d hasMore=%v",
			len(page2.Items), page2.Total, page2.HasMore)
	}

	// Verify oldest active ban (#1, beyond 200) can be reliably unbanned!
	unbanned, ovAfter, err := mgr.ManualUnban(ctx, oldestActiveID, "admin")
	if err != nil {
		t.Fatalf("unban oldest active ban: %v", err)
	}
	if unbanned.Status != store.IPGuardBanStatusUnbanned || ovAfter.Summary.ActiveBanCount != 214 || ovAfter.Summary.HistoryBanCount != 126 {
		t.Fatalf("unexpected state after unbanning oldest active ban: unbanned=%+v summary=%+v", unbanned, ovAfter.Summary)
	}
}

func TestManualBanUnbanAntiRebanExpiryAndHistoryRetention(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	logPath := filepath.Join(t.TempDir(), "ufw.log")
	appendLines(t, logPath, nil)

	curTime := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	fake := NewFakeEnforcer()
	mgr := ipguard.New(st, config.Config{
		ListenAddr:         ":8080",
		IPGuardLogPath:     logPath,
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
	}, nil)
	mgr.SetEnforcer(fake)
	mgr.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
	mgr.SetNowFunc(func() time.Time { return curTime })
	_ = mgr.Init(ctx)
	if _, err := mgr.SetAutoBanEnabled(ctx, true); err != nil {
		t.Fatalf("enable auto ban: %v", err)
	}

	// Input validation checks.
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.0/24", "1h", "cidr", "admin"); !errors.Is(err, ipguard.ErrInvalidIP) {
		t.Fatalf("expected ErrInvalidIP for CIDR, got %v", err)
	}
	if _, _, err := mgr.ManualBan(ctx, "127.0.0.1", "1h", "loopback", "admin"); !errors.Is(err, ipguard.ErrProtectedIP) {
		t.Fatalf("expected ErrProtectedIP for loopback, got %v", err)
	}
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.88", "2h", "bad dur", "admin"); !errors.Is(err, ipguard.ErrInvalidDuration) {
		t.Fatalf("expected ErrInvalidDuration for 2h, got %v", err)
	}
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.88", "1h", "   ", "admin"); !errors.Is(err, ipguard.ErrEmptyReason) {
		t.Fatalf("expected ErrEmptyReason for whitespace reason, got %v", err)
	}

	// Trigger auto-ban for 198.51.100.77 across W1 [14:00,14:05) and W2 [14:05,14:10).
	var lines []string
	for i := 0; i < 11; i++ {
		lines = append(lines, makeUFWBlockLine(curTime.Add(time.Minute+time.Duration(i)*time.Second), "198.51.100.77", 9001+i, 40000+i))
	}
	curTime = time.Date(2026, 12, 31, 14, 6, 0, 0, time.UTC)
	for i := 0; i < 13; i++ {
		lines = append(lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.77", 9101+i, 41000+i))
	}
	appendLines(t, logPath, lines)
	_ = mgr.Tick(ctx)
	ov, _ := mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 1 {
		t.Fatalf("expected 1 active auto-ban, got %d", ov.Summary.ActiveBanCount)
	}
	autoBanID := ov.Bans[0].ID

	// Manually unban at 14:07:00 -> replay of pre-unban logs + single post-unban hit MUST NOT re-ban!
	curTime = time.Date(2026, 12, 31, 14, 7, 0, 0, time.UTC)
	unbanned, ov, err := mgr.ManualUnban(ctx, autoBanID, "ops-admin")
	if err != nil {
		t.Fatalf("manual unban: %v", err)
	}
	if unbanned.Status != "unbanned" || unbanned.UnbannedBy != "ops-admin" || unbanned.TriggerWindow1Ports != 11 || unbanned.TriggerWindow2Ports != 13 {
		t.Fatalf("expected preserved auto-ban metadata after unban, got %+v", unbanned)
	}

	curTime = time.Date(2026, 12, 31, 14, 7, 30, 0, time.UTC)
	appendLines(t, logPath, []string{
		makeUFWBlockLine(time.Date(2026, 12, 31, 14, 6, 5, 0, time.UTC), "198.51.100.77", 9101, 41999),
		makeUFWBlockLine(curTime, "198.51.100.77", 9999, 42000),
	})
	_ = mgr.Tick(ctx)
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("manual unban + replay/stray hit must NOT re-ban, got %d active bans", ov.Summary.ActiveBanCount)
	}

	// Single post-unban window (10 ports in W2 after unban) -> still NOT re-banned.
	curTime = time.Date(2026, 12, 31, 14, 8, 0, 0, time.UTC)
	var postUnbanW2 []string
	for i := 0; i < 10; i++ {
		postUnbanW2 = append(postUnbanW2, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.77", 9201+i, 42100+i))
	}
	appendLines(t, logPath, postUnbanW2)
	_ = mgr.Tick(ctx)
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("single post-unban window must NOT immediately re-ban, got %d", ov.Summary.ActiveBanCount)
	}

	// Two fresh consecutive post-unban windows (W2 + W3) -> legitimately re-bans!
	curTime = time.Date(2026, 12, 31, 14, 11, 0, 0, time.UTC)
	var postUnbanW3 []string
	for i := 0; i < 10; i++ {
		postUnbanW3 = append(postUnbanW3, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.77", 9301+i, 43000+i))
	}
	appendLines(t, logPath, postUnbanW3)
	_ = mgr.Tick(ctx)
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 1 {
		t.Fatalf("two consecutive post-unban windows should auto-ban again, got %d", ov.Summary.ActiveBanCount)
	}

	// Escalate to 24h manual ban, add 7d and permanent bans, verify expiry & history retention.
	man24, _, err := mgr.ManualBan(ctx, "198.51.100.77", "24h", "人工确认持续扫描，升级封禁 24 小时", "alice")
	if err != nil {
		t.Fatalf("manual ban 24h: %v", err)
	}
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.78", "7d", "7天人工封禁测试", "bob"); err != nil {
		t.Fatalf("manual ban 7d: %v", err)
	}
	if _, _, err := mgr.ManualBan(ctx, "2001:db8::79", "permanent", "恶意永久封禁", "alice"); err != nil {
		t.Fatalf("manual ban permanent: %v", err)
	}

	curTime = curTime.Add(25 * time.Hour)
	ov, _ = mgr.Refresh(ctx)
	if ov.Summary.ActiveBanCount != 2 {
		t.Fatalf("expected 2 active bans (7d + permanent), got %d", ov.Summary.ActiveBanCount)
	}
	var foundExpired bool
	for _, b := range ov.Bans {
		if b.ID == man24.ID && b.Status == "expired" && b.Reason == "人工确认持续扫描，升级封禁 24 小时" && b.CreatedBy == "alice" {
			foundExpired = true
		}
	}
	if !foundExpired {
		t.Fatal("expired manual ban reason/operator must be retained")
	}

	curTime = curTime.Add(8 * 24 * time.Hour)
	ov, _ = mgr.Refresh(ctx)
	if ov.Summary.ActiveBanCount != 1 || len(ov.Anomalies) != 0 || ov.Summary.HistoryBanCount < 4 {
		t.Fatalf("expected 7d anomaly prune with permanent ban & ban history kept: summary=%+v", ov.Summary)
	}
}

func TestDegradationFailureRecoveryDriftAndConcurrency(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	logPath := filepath.Join(t.TempDir(), "ufw.log")
	appendLines(t, logPath, nil)

	curTime := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	fake := NewFakeEnforcer()
	mgr := ipguard.New(st, config.Config{
		ListenAddr:         ":8080",
		IPGuardLogPath:     logPath,
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
	}, nil)
	mgr.SetEnforcer(fake)
	mgr.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
	mgr.SetNowFunc(func() time.Time { return curTime })
	_ = mgr.Init(ctx)

	fake.SetProbeErr(errors.New("缺少 CAP_NET_ADMIN 权限"))
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.90", "1h", "test", "admin"); !errors.Is(err, ipguard.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable on probe error, got %v", err)
	}

	fake.SetProbeErr(nil)
	fake.SetSyncErr(errors.New("netlink EBUSY"))
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.90", "1h", "test", "admin"); !errors.Is(err, ipguard.ErrKernelSync) {
		t.Fatalf("expected ErrKernelSync on sync failure, got %v", err)
	}
	ov, _ := mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("failed kernel write must NOT create fake active DB ban, got %d", ov.Summary.ActiveBanCount)
	}

	fake.SetSyncErr(nil)
	ban, ov, err := mgr.ManualBan(ctx, "198.51.100.90", "24h", "确认扫描源", "admin")
	if err != nil || !ban.KernelEnforced || !ov.Status.Enforcer.InSync {
		t.Fatalf("expected verified manual ban after recovery, ban=%+v err=%v", ban, err)
	}

	fake.SetSyncErr(errors.New("netlink EPERM"))
	if _, _, err := mgr.ManualUnban(ctx, ban.ID, "admin"); !errors.Is(err, ipguard.ErrKernelSync) {
		t.Fatalf("expected ErrKernelSync on unban failure, got %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 1 {
		t.Fatalf("failed kernel unban must keep ban active in DB, got %d", ov.Summary.ActiveBanCount)
	}

	fake.SetSyncErr(nil)
	fake.SimulateExternalTableFlush()
	ov, err = mgr.Refresh(ctx)
	if err != nil || !ov.Status.Enforcer.KernelTablePresent || !ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelActiveCount != 1 {
		t.Fatalf("expected drift recovery, err=%v enf=%+v", err, ov.Status.Enforcer)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip := fmt.Sprintf("198.51.100.%d", 100+idx)
			_, _, _ = mgr.ManualBan(ctx, ip, "1h", "并发封禁测试", "admin")
			_, _ = mgr.Overview(ctx)
			_, _ = mgr.GetIPDetail(ctx, ip)
			_ = mgr.Tick(ctx)
		}()
	}
	wg.Wait()

	ov, err = mgr.Refresh(ctx)
	if err != nil || !ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelActiveCount != ov.Summary.ActiveBanCount {
		t.Fatalf("expected kernel and DB in sync after concurrent ops: err=%v enf=%+v", err, ov.Status.Enforcer)
	}
}

func TestInvalidSSHAndProtectedPortsBlockAllWrites(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		cfg       config.Config
		wantSubstr string
	}{
		{
			name: "invalid ssh port placeholder",
			cfg: config.Config{
				ListenAddr:             ":8080",
				IPGuardTargetPorts:     []int{8443},
				IPGuardSSHPorts:        []int{22},
				IPGuardInvalidSSHPorts: []string{"<YOUR_SSH_PORT>"},
			},
			wantSubstr: "PORTAL_IP_GUARD_SSH_PORTS",
		},
		{
			name: "invalid protected port token",
			cfg: config.Config{
				ListenAddr:                   ":8080",
				IPGuardTargetPorts:           []int{8443},
				IPGuardSSHPorts:              []int{22},
				IPGuardInvalidProtectedPorts: []string{"70000", "abc"},
			},
			wantSubstr: "PORTAL_IP_GUARD_PROTECTED_PORTS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := openTempStore(t)
			logPath := filepath.Join(t.TempDir(), "ufw.log")
			appendLines(t, logPath, nil)
			tc.cfg.IPGuardLogPath = logPath

			fake := NewFakeEnforcer()
			mgr := ipguard.New(st, tc.cfg, nil)
			mgr.SetEnforcer(fake)
			mgr.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
			_ = mgr.Init(ctx)

			ov, err := mgr.Overview(ctx)
			if err != nil {
				t.Fatalf("overview: %v", err)
			}
			if ov.Status.Enforcer.Available {
				t.Fatalf("expected enforcer unavailable on invalid port config: %+v", ov.Status.Enforcer)
			}
			if !ov.Status.Enforcer.ConfigConflict {
				t.Fatalf("expected ConfigConflict=true on invalid port config: %+v", ov.Status.Enforcer)
			}
			if !strings.Contains(ov.Status.Enforcer.Error, tc.wantSubstr) {
				t.Fatalf("expected error to mention %s, got %q", tc.wantSubstr, ov.Status.Enforcer.Error)
			}
			if _, _, err := mgr.ManualBan(ctx, "198.51.100.88", "1h", "test", "admin"); !errors.Is(err, ipguard.ErrConfigConflict) {
				t.Fatalf("expected ErrConfigConflict on ManualBan, got %v", err)
			}
			if _, err := mgr.SetAutoBanEnabled(ctx, true); !errors.Is(err, ipguard.ErrConfigConflict) {
				t.Fatalf("expected ErrConfigConflict on SetAutoBanEnabled, got %v", err)
			}
			if fake.SyncCalls() != 0 {
				t.Fatalf("expected ZERO nft writes on invalid port config, got sync=%d", fake.SyncCalls())
			}
		})
	}
}

func TestCursorLoadErrorPausesWithoutOverwritingEOFAndRecovers(t *testing.T) {
	ctx := context.Background()
	st := openTempStore(t)
	logPath := filepath.Join(t.TempDir(), "ufw.log")
	appendLines(t, logPath, nil)

	curTime := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)
	newMgr := func() *ipguard.Manager {
		fake := NewFakeEnforcer()
		m := ipguard.New(st, config.Config{
			ListenAddr:         ":8080",
			IPGuardLogPath:     logPath,
			IPGuardTargetPorts: []int{8443},
			IPGuardSSHPorts:    []int{22},
		}, nil)
		m.SetEnforcer(fake)
		m.SetListeningTCPPortsFunc(okListeningPorts(8443, 8080, 22))
		m.SetNowFunc(func() time.Time { return curTime })
		return m
	}

	// 1. Initial run ingests 3 ports and persists cursor at offset X.
	mgr1 := newMgr()
	if err := mgr1.Init(ctx); err != nil {
		t.Fatalf("mgr1 init: %v", err)
	}
	appendLines(t, logPath, []string{
		makeUFWBlockLine(curTime, "198.51.100.77", 30001, 51001),
		makeUFWBlockLine(curTime.Add(1*time.Second), "198.51.100.77", 30002, 51002),
		makeUFWBlockLine(curTime.Add(2*time.Second), "198.51.100.77", 30003, 51003),
	})
	if err := mgr1.Tick(ctx); err != nil {
		t.Fatalf("mgr1 tick: %v", err)
	}
	savedCursor, ok, err := st.GetIPGuardLogCursor(ctx)
	if err != nil || !ok || savedCursor.Offset <= 0 {
		t.Fatalf("expected persisted cursor > 0, got cur=%+v ok=%v err=%v", savedCursor, ok, err)
	}

	// 2. While restarting, 5 more lines are appended to the log file.
	curTime = curTime.Add(10 * time.Second)
	appendLines(t, logPath, []string{
		makeUFWBlockLine(curTime, "198.51.100.77", 30004, 51004),
		makeUFWBlockLine(curTime.Add(1*time.Second), "198.51.100.77", 30005, 51005),
		makeUFWBlockLine(curTime.Add(2*time.Second), "198.51.100.77", 30006, 51006),
		makeUFWBlockLine(curTime.Add(3*time.Second), "198.51.100.77", 30007, 51007),
		makeUFWBlockLine(curTime.Add(4*time.Second), "198.51.100.77", 30008, 51008),
	})

	// 3. New manager fails to read persisted cursor (transient DB error):
	//    MUST pause, surface unavailable log source, and NEVER overwrite stored cursor with EOF!
	mgr2 := newMgr()
	mgr2.SetLoadCursorFunc(func(context.Context) (store.IPGuardLogCursor, bool, error) {
		return store.IPGuardLogCursor{}, false, errors.New("sqlite database is locked")
	})
	_ = mgr2.Init(ctx)
	_ = mgr2.Tick(ctx)

	ov, err := mgr2.Overview(ctx)
	if err != nil {
		t.Fatalf("mgr2 overview: %v", err)
	}
	if ov.Status.LogSource.Available {
		t.Fatalf("expected log_source.available=false when cursor load fails: %+v", ov.Status.LogSource)
	}
	if !strings.Contains(ov.Status.LogSource.Error, "读取已保存的日志游标失败") {
		t.Fatalf("expected cursor load error surfaced, got %q", ov.Status.LogSource.Error)
	}
	if _, err := mgr2.SetAutoBanEnabled(ctx, true); !errors.Is(err, ipguard.ErrUnavailable) {
		t.Fatalf("expected SetAutoBanEnabled rejected while cursor load fails, got %v", err)
	}

	// Verify DB cursor offset was NOT overwritten with EOF!
	afterFailCursor, ok, err := st.GetIPGuardLogCursor(ctx)
	if err != nil || !ok {
		t.Fatalf("read cursor after failure: ok=%v err=%v", ok, err)
	}
	if afterFailCursor.Offset != savedCursor.Offset {
		t.Fatalf("persisted cursor MUST NOT be overwritten with EOF: want offset=%d, got=%d", savedCursor.Offset, afterFailCursor.Offset)
	}

	// 4. Cursor store recovers -> next tick MUST resume from old offset and capture all 5 lines with zero loss!
	mgr2.SetLoadCursorFunc(nil)
	if err := mgr2.Tick(ctx); err != nil {
		t.Fatalf("mgr2 recovery tick: %v", err)
	}
	ov, err = mgr2.Overview(ctx)
	if err != nil {
		t.Fatalf("mgr2 recovery overview: %v", err)
	}
	if !ov.Status.LogSource.Available || ov.Status.LogSource.Error != "" {
		t.Fatalf("expected log_source recovered, got %+v", ov.Status.LogSource)
	}
	detail, err := mgr2.GetIPDetail(ctx, "198.51.100.77")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail.Anomaly == nil || detail.Anomaly.DistinctPortCount != 8 || detail.Anomaly.HitCount != 8 {
		t.Fatalf("expected all 8 ports (no missed events, no duplicates) after cursor recovery, got %+v", detail.Anomaly)
	}
}
