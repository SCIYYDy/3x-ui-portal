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
// It validates every rendered nftables script and records kernel state without touching host networking.
type FakeEnforcer struct {
	mu           sync.Mutex
	probeErr     error
	syncErr      error
	readErr      error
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
	ips := make(map[string]bool, len(f.blocked))
	for ip := range f.blocked {
		ips[ip] = true
	}
	return ipguard.KernelState{
		TablePresent: f.tablePresent,
		TargetPorts:  append([]int(nil), f.targetPorts...),
		BlockedIPs:   ips,
	}, nil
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
	// 0x20FB=8443, 0x1F90=8080, 0x0016=22 are LISTEN (0A); 0x01BB=443 here is ESTABLISHED (01)
	if !ports[8443] || !ports[8080] || !ports[22] {
		t.Fatalf("expected 8443, 8080, 22 in listening ports, got %v", ports)
	}
	if ports[443] {
		t.Fatalf("expected non-LISTEN port 443 not to be included, got %v", ports)
	}
}

func TestRenderNftRulesetAndParseJSON(t *testing.T) {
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

	mustContain := []string{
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
	}
	for _, want := range mustContain {
		if !strings.Contains(script, want) {
			t.Fatalf("rendered nft script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "192.0.2.99") {
		t.Fatalf("expired IP should not appear in nft script:\n%s", script)
	}

	// Empty active bans -> cleanly delete dedicated table only.
	delScript, err := ipguard.RenderNftRuleset([]int{8443}, nil, now)
	if err != nil {
		t.Fatalf("render empty ruleset: %v", err)
	}
	if delScript != ipguard.RenderNftDeleteTable() {
		t.Fatalf("expected delete table script, got:\n%s", delScript)
	}

	// Forbidden IP rejected.
	if _, err := ipguard.RenderNftRuleset([]int{8443}, []ipguard.DesiredBan{{IP: netip.MustParseAddr("127.0.0.1")}}, now); !errors.Is(err, ipguard.ErrProtectedIP) {
		t.Fatalf("expected ErrProtectedIP for loopback, got %v", err)
	}

	// Parse nft -j list table JSON with both timeout-wrapped and plain permanent elements.
	sampleJSON := `{
		"nftables": [
			{"metainfo": {"version": "1.1.1"}},
			{"table": {"family": "inet", "name": "portal_ip_guard"}},
			{"set": {"family": "inet", "table": "portal_ip_guard", "name": "blocked_v4", "elem": [
				{"elem": {"val": "198.51.100.5", "timeout": 3600, "expires": 3590}},
				"203.0.113.8"
			]}},
			{"set": {"family": "inet", "table": "portal_ip_guard", "name": "blocked_v6", "elem": [
				{"elem": {"val": "2001:db8::9", "timeout": 3600, "expires": 3590}}
			]}},
			{"rule": {"table": "portal_ip_guard", "chain": "input", "expr": [
				{"match": {"left": {"payload": {"protocol": "tcp", "field": "dport"}}, "right": 8443}}
			]}}
		]
	}`
	ks, err := ipguard.ParseNftTableJSON([]byte(sampleJSON))
	if err != nil {
		t.Fatalf("parse nft json: %v", err)
	}
	if !ks.TablePresent || len(ks.BlockedIPs) != 3 || !ks.BlockedIPs["198.51.100.5"] || !ks.BlockedIPs["203.0.113.8"] || !ks.BlockedIPs["2001:db8::9"] {
		t.Fatalf("unexpected parsed kernel state: %+v", ks)
	}
	if len(ks.TargetPorts) != 1 || ks.TargetPorts[0] != 8443 {
		t.Fatalf("expected target port [8443], got %v", ks.TargetPorts)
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
	mgr.SetListeningTCPPortsFunc(func() map[int]bool { return map[int]bool{9443: true} })
	mgr.SetActiveInboundPortFunc(func(port int) bool { return port == 18443 })

	if err := mgr.Init(ctx); err != nil {
		t.Fatalf("init: %v", err)
	}

	// Default auto-ban switch MUST be OFF.
	ov, err := mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if ov.Config.AutoBanEnabled {
		t.Fatal("expected auto_ban_enabled default false")
	}

	// 1. Excluded ports (SSH 22/22222, CF 443, Portal 8080, XUI 2053, target 8443, active inbound 18443, listening 9443)
	// plus non-TCP/ALLOW/own-ban-prefix must NEVER count toward anomalies or bans.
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

	// 2. Single-port retry storm (50 hits to port 23 across two consecutive windows) -> NOT suspicious, NOT banned.
	// 3. 9 distinct ports with duplicates (15 hits across 9 ports) -> NOT suspicious.
	// 4. 10 distinct ports in W1 only -> marked suspicious, NOT banned even with switch ON.
	// 5. Two consecutive windows >=10 while switch is STILL OFF -> NOT auto-banned!
	var w1Lines []string
	// Single-port retry IP (.10)
	for i := 0; i < 25; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.10", 23, 41000+i))
	}
	// 9 distinct ports with duplicates IP (.11)
	for i := 0; i < 15; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.11", 2001+(i%9), 42000+i))
	}
	// Single window 10 ports IP (.12)
	for i := 0; i < 10; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.12", 3001+i, 43000+i))
	}
	// Pre-switch two-window scanner IP (.13)
	for i := 0; i < 10; i++ {
		w1Lines = append(w1Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.13", 4001+i, 44000+i))
	}
	appendLines(t, logPath, w1Lines)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick w1: %v", err)
	}

	// Advance to W2 [10:05, 10:10) while auto-ban switch is STILL OFF.
	curTime = time.Date(2026, 12, 31, 10, 6, 0, 0, time.UTC)
	var w2OffLines []string
	for i := 0; i < 25; i++ {
		w2OffLines = append(w2OffLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.10", 23, 45000+i))
	}
	for i := 0; i < 10; i++ {
		w2OffLines = append(w2OffLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.13", 4101+i, 46000+i))
	}
	appendLines(t, logPath, w2OffLines)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick w2 (off): %v", err)
	}

	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("expected 0 bans while auto-ban switch is OFF, got %d", ov.Summary.ActiveBanCount)
	}
	// Only .12 and .13 reached >=10 distinct ports in a 5m window -> today_suspicious_count == 2.
	if ov.Summary.TodaySuspiciousCount != 2 {
		t.Fatalf("expected today_suspicious_count=2 (.12 and .13), got %d", ov.Summary.TodaySuspiciousCount)
	}

	// Now turn auto-ban ON at 10:07:00. Existing pre-switch .13 MUST NOT be retroactively auto-banned on refresh!
	curTime = time.Date(2026, 12, 31, 10, 7, 0, 0, time.UTC)
	ov, err = mgr.SetAutoBanEnabled(ctx, true)
	if err != nil {
		t.Fatalf("enable auto-ban: %v", err)
	}
	ov, _ = mgr.Refresh(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("enabling auto-ban must not retroactively ban pre-switch evidence, got %d bans", ov.Summary.ActiveBanCount)
	}

	// Non-consecutive windows test: .12 had 10 ports in W1 [10:00,10:05), 0 in W2 [10:05,10:10), now 10 in W3 [10:10,10:15).
	// Also test W2=9 ports + W3=10 ports for .14 -> must NOT auto-ban!
	// Also test W2=12 ports + W3=15 ports for .15 -> MUST auto-ban for 1h with exact counts (12, 15) and saved times!
	curTime = time.Date(2026, 12, 31, 10, 8, 0, 0, time.UTC) // still W2 [10:05, 10:10)
	var w2OnLines []string
	// .14: only 9 distinct ports in W2
	for i := 0; i < 9; i++ {
		w2OnLines = append(w2OnLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.14", 5001+i, 47000+i))
	}
	// .15: 12 distinct ports in W2 (plus duplicate hit on 6001)
	for i := 0; i < 12; i++ {
		w2OnLines = append(w2OnLines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.15", 6001+i, 48000+i))
	}
	w2OnLines = append(w2OnLines, makeUFWBlockLine(curTime.Add(20*time.Second), "198.51.100.15", 6001, 48999))
	appendLines(t, logPath, w2OnLines)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick w2 (on): %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("single window for .15 must only mark suspicious, not ban; got %d bans", ov.Summary.ActiveBanCount)
	}

	// Advance to W3 [10:10, 10:15)
	curTime = time.Date(2026, 12, 31, 10, 11, 0, 0, time.UTC)
	var w3Lines []string
	// .12 non-consecutive (W1 + W3, skipped W2) -> 10 ports in W3
	for i := 0; i < 10; i++ {
		w3Lines = append(w3Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.12", 3101+i, 49000+i))
	}
	// .14 only 9 in W2, 10 in W3 -> must NOT ban
	for i := 0; i < 10; i++ {
		w3Lines = append(w3Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.14", 5101+i, 50000+i))
	}
	// .15: 15 distinct ports in W3 -> MUST trigger auto-ban 1h!
	for i := 0; i < 15; i++ {
		w3Lines = append(w3Lines, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.15", 6101+i, 51000+i))
	}
	appendLines(t, logPath, w3Lines)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick w3: %v", err)
	}

	ov, err = mgr.Overview(ctx)
	if err != nil {
		t.Fatalf("overview after w3: %v", err)
	}
	if ov.Summary.ActiveBanCount != 1 || ov.Summary.TodayAutoBanCount != 1 {
		t.Fatalf("expected exactly 1 active auto-ban (.15), got active=%d todayAuto=%d bans=%+v",
			ov.Summary.ActiveBanCount, ov.Summary.TodayAutoBanCount, ov.Bans)
	}
	ban := ov.Bans[0]
	if ban.IP != "198.51.100.15" || ban.Source != "auto" || ban.DurationKey != "1h" || !ban.KernelEnforced {
		t.Fatalf("unexpected auto-ban record: %+v", ban)
	}
	if ban.TriggerWindow1Ports != 12 || ban.TriggerWindow2Ports != 15 {
		t.Fatalf("expected trigger counts 12 and 15, got %d and %d", ban.TriggerWindow1Ports, ban.TriggerWindow2Ports)
	}
	if ban.TriggerWindow1Start == nil || ban.TriggerWindow1End == nil || ban.TriggerWindow2Start == nil || ban.TriggerWindow2End == nil {
		t.Fatalf("expected saved trigger window timestamps, got %+v", ban)
	}
	if !strings.Contains(ban.Reason, "12") || !strings.Contains(ban.Reason, "15") {
		t.Fatalf("expected auto-ban reason to contain actual port counts 12 and 15, got %q", ban.Reason)
	}
	if ban.ExpiresAt == nil || !ban.ExpiresAt.Equal(curTime.Add(time.Hour)) {
		t.Fatalf("expected 1h auto-ban expiry %v, got %v", curTime.Add(time.Hour), ban.ExpiresAt)
	}
	if !strings.Contains(fake.LastScript(), "tcp dport 8443 ip saddr @blocked_v4 drop") {
		t.Fatalf("expected nftables rule strictly scoped to port 8443:\n%s", fake.LastScript())
	}
}

func TestColdStartHistoricalLogsRotationAndRestartDedup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "portal.db")
	logPath := filepath.Join(dir, "ufw.log")

	curTime := time.Date(2026, 12, 31, 12, 10, 0, 0, time.UTC)

	// Pre-populate historical logs BEFORE first Manager starts (2 consecutive windows of 10 ports each!).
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
	mgr1.SetNowFunc(func() time.Time { return curTime })
	if err := mgr1.Init(ctx); err != nil {
		t.Fatalf("init mgr1: %v", err)
	}
	if _, err := mgr1.SetAutoBanEnabled(ctx, true); err != nil {
		t.Fatalf("enable auto ban: %v", err)
	}
	if err := mgr1.Tick(ctx); err != nil {
		t.Fatalf("tick mgr1: %v", err)
	}
	ov, _ := mgr1.Overview(ctx)
	if len(ov.Anomalies) != 0 || ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("cold start MUST skip pre-existing historical logs; got anomalies=%d bans=%d", len(ov.Anomalies), ov.Summary.ActiveBanCount)
	}

	// Appending stale historical-timestamp lines (from 40 minutes ago) must NEVER trigger a new auto-ban.
	var staleLines []string
	for i := 0; i < 10; i++ {
		staleLines = append(staleLines, makeUFWBlockLine(curTime.Add(-40*time.Minute+time.Duration(i)*time.Second), "198.51.100.51", 7201+i, 42000+i))
		staleLines = append(staleLines, makeUFWBlockLine(curTime.Add(-35*time.Minute+time.Duration(i)*time.Second), "198.51.100.51", 7301+i, 43000+i))
	}
	appendLines(t, logPath, staleLines)
	if err := mgr1.Tick(ctx); err != nil {
		t.Fatalf("tick stale: %v", err)
	}
	ov, _ = mgr1.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("historical-timestamp logs must NEVER trigger new auto-ban, got %d bans", ov.Summary.ActiveBanCount)
	}

	// Live events in current window [12:10, 12:15), then simulate logrotate (new inode) + replay of old line + restart!
	live1 := makeUFWBlockLine(curTime.Add(5*time.Second), "198.51.100.52", 8001, 44001)
	live2 := makeUFWBlockLine(curTime.Add(6*time.Second), "198.51.100.52", 8002, 44002)
	appendLines(t, logPath, []string{live1, live2})
	if err := mgr1.Tick(ctx); err != nil {
		t.Fatalf("tick live: %v", err)
	}

	// Simulate restart: close store1, open store2, create new Manager on same DB + log file.
	_ = st1.Close()
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer st2.Close()

	mgr2 := ipguard.New(st2, cfg, nil)
	mgr2.SetEnforcer(fake1)
	mgr2.SetNowFunc(func() time.Time { return curTime.Add(10 * time.Second) })
	if err := mgr2.Init(ctx); err != nil {
		t.Fatalf("init mgr2: %v", err)
	}
	// Tick with no new lines -> hit count must remain 2 (not re-read!).
	if err := mgr2.Tick(ctx); err != nil {
		t.Fatalf("tick mgr2 after restart: %v", err)
	}
	det, err := mgr2.GetIPDetail(ctx, "198.51.100.52")
	if err != nil || det.Anomaly == nil || det.Anomaly.HitCount != 2 {
		t.Fatalf("expected hit_count=2 after restart (no re-read), got %+v err=%v", det.Anomaly, err)
	}

	// Simulate log rotation (rename old file + create new file containing replayed live2 + brand-new live3).
	if err := os.Rename(logPath, logPath+".1"); err != nil {
		t.Fatalf("rename for rotation: %v", err)
	}
	live3 := makeUFWBlockLine(curTime.Add(15*time.Second), "198.51.100.52", 8003, 44003)
	appendLines(t, logPath, []string{live2, live3})
	if err := mgr2.Tick(ctx); err != nil {
		t.Fatalf("tick after rotation: %v", err)
	}
	det, err = mgr2.GetIPDetail(ctx, "198.51.100.52")
	if err != nil || det.Anomaly == nil || det.Anomaly.HitCount != 3 || det.Anomaly.DistinctPortCount != 3 {
		t.Fatalf("expected replayed line deduplicated across rotation (hits=3, ports=3), got %+v err=%v", det.Anomaly, err)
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
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick auto ban: %v", err)
	}
	ov, _ := mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 1 {
		t.Fatalf("expected 1 active auto-ban, got %d", ov.Summary.ActiveBanCount)
	}
	autoBanID := ov.Bans[0].ID

	// Manually unban at 14:07:00 -> must remove from kernel, preserve original auto reason, and NOT immediately re-ban!
	curTime = time.Date(2026, 12, 31, 14, 7, 0, 0, time.UTC)
	unbanned, ov, err := mgr.ManualUnban(ctx, autoBanID, "ops-admin")
	if err != nil {
		t.Fatalf("manual unban: %v", err)
	}
	if unbanned.Status != "unbanned" || unbanned.UnbannedBy != "ops-admin" || unbanned.TriggerWindow1Ports != 11 || unbanned.TriggerWindow2Ports != 13 {
		t.Fatalf("expected preserved auto-ban metadata after unban, got %+v", unbanned)
	}
	if ov.Summary.ActiveBanCount != 0 || ov.Status.Enforcer.KernelTablePresent {
		t.Fatalf("expected 0 active bans and deleted kernel table after unban, got active=%d present=%v",
			ov.Summary.ActiveBanCount, ov.Status.Enforcer.KernelTablePresent)
	}

	// Next tick with no new logs -> must NOT re-ban!
	curTime = time.Date(2026, 12, 31, 14, 7, 30, 0, time.UTC)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick after unban: %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("manual unban must NOT re-ban from old evidence, got %d active bans", ov.Summary.ActiveBanCount)
	}

	// Even 10 new closed-port hits inside W2 [14:05,14:10) after unban -> only 1 post-unban window -> must NOT re-ban!
	curTime = time.Date(2026, 12, 31, 14, 8, 0, 0, time.UTC)
	var postUnbanW2 []string
	for i := 0; i < 10; i++ {
		postUnbanW2 = append(postUnbanW2, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.77", 9201+i, 42000+i))
	}
	appendLines(t, logPath, postUnbanW2)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick post-unban w2: %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("single post-unban window must NOT immediately re-ban, got %d bans", ov.Summary.ActiveBanCount)
	}

	// Two fresh consecutive post-unban windows (W2 already >=10 post-unban + W3 [14:10,14:15) >=10 post-unban) -> legitimately re-bans!
	curTime = time.Date(2026, 12, 31, 14, 11, 0, 0, time.UTC)
	var postUnbanW3 []string
	for i := 0; i < 10; i++ {
		postUnbanW3 = append(postUnbanW3, makeUFWBlockLine(curTime.Add(time.Duration(i)*time.Second), "198.51.100.77", 9301+i, 43000+i))
	}
	appendLines(t, logPath, postUnbanW3)
	if err := mgr.Tick(ctx); err != nil {
		t.Fatalf("tick post-unban w3: %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 1 {
		t.Fatalf("two consecutive post-unban windows should auto-ban again, got %d", ov.Summary.ActiveBanCount)
	}

	// Manual ban on same IP escalates auto-ban to 24h manual ban; plus test 7d and permanent bans on other IPs.
	man24, _, err := mgr.ManualBan(ctx, "198.51.100.77", "24h", "人工确认持续扫描，升级封禁 24 小时", "alice")
	if err != nil {
		t.Fatalf("manual ban 24h: %v", err)
	}
	if man24.Source != "manual" || man24.CreatedBy != "alice" || man24.Reason != "人工确认持续扫描，升级封禁 24 小时" {
		t.Fatalf("unexpected manual ban: %+v", man24)
	}
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.78", "7d", "7天人工封禁测试", "bob"); err != nil {
		t.Fatalf("manual ban 7d: %v", err)
	}
	perm, _, err := mgr.ManualBan(ctx, "2001:db8::79", "permanent", "恶意永久封禁", "alice")
	if err != nil {
		t.Fatalf("manual ban permanent: %v", err)
	}
	if perm.ExpiresAt != nil {
		t.Fatalf("expected nil expires_at for permanent ban, got %v", perm.ExpiresAt)
	}

	// Check IP detail history stats for .77 (2 auto + 1 manual = 3 total).
	det, err := mgr.GetIPDetail(ctx, "198.51.100.77")
	if err != nil {
		t.Fatalf("get detail: %v", err)
	}
	if det.BanStats.TotalCount != 3 || det.BanStats.AutoCount != 2 || det.BanStats.ManualCount != 1 {
		t.Fatalf("unexpected ban stats: %+v", det.BanStats)
	}

	// Advance clock by 25 hours -> 24h ban expires, 7d and permanent remain active, expired reason retained!
	curTime = curTime.Add(25 * time.Hour)
	ov, err = mgr.Refresh(ctx)
	if err != nil {
		t.Fatalf("refresh after 25h: %v", err)
	}
	if ov.Summary.ActiveBanCount != 2 {
		t.Fatalf("expected 2 active bans (7d + permanent), got %d", ov.Summary.ActiveBanCount)
	}
	var foundExpired bool
	for _, b := range ov.Bans {
		if b.ID == man24.ID {
			foundExpired = true
			if b.Status != "expired" || b.Reason != "人工确认持续扫描，升级封禁 24 小时" || b.CreatedBy != "alice" {
				t.Fatalf("expired manual ban must retain reason and operator: %+v", b)
			}
		}
	}
	if !foundExpired {
		t.Fatal("expired manual ban missing from ban history list")
	}

	// Advance clock by 8 more days -> 7d ban expires, anomalies >7d pruned, permanent ban stays active, ban history retained!
	curTime = curTime.Add(8 * 24 * time.Hour)
	ov, err = mgr.Refresh(ctx)
	if err != nil {
		t.Fatalf("refresh after 8d: %v", err)
	}
	if ov.Summary.ActiveBanCount != 1 || ov.Bans[0].IP != "2001:db8::79" {
		t.Fatalf("expected only permanent ban active after 8d, got active=%d", ov.Summary.ActiveBanCount)
	}
	if len(ov.Anomalies) != 0 {
		t.Fatalf("expected anomalies older than 7d to be pruned, got %d", len(ov.Anomalies))
	}
	if len(ov.Bans) < 4 {
		t.Fatalf("expected ban history retained after anomaly pruning, got %d bans", len(ov.Bans))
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
	mgr.SetNowFunc(func() time.Time { return curTime })
	_ = mgr.Init(ctx)

	// 1. Missing CAP_NET_ADMIN / probe failure -> unavailable, manual ban rejected, no fake DB row!
	fake.SetProbeErr(errors.New("缺少 CAP_NET_ADMIN 权限"))
	ov, err := mgr.Overview(ctx)
	if err != nil || ov.Status.Enforcer.Available {
		t.Fatalf("expected unavailable status on probe err, got ov=%+v err=%v", ov.Status.Enforcer, err)
	}
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.90", "1h", "test", "admin"); !errors.Is(err, ipguard.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable on probe error, got %v", err)
	}

	// 2. Transient Sync failure on ban -> returns ErrKernelSync and leaves 0 active DB rows!
	fake.SetProbeErr(nil)
	fake.SetSyncErr(errors.New("netlink EBUSY"))
	if _, _, err := mgr.ManualBan(ctx, "198.51.100.90", "1h", "test", "admin"); !errors.Is(err, ipguard.ErrKernelSync) {
		t.Fatalf("expected ErrKernelSync on sync failure, got %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 0 {
		t.Fatalf("failed kernel write must NOT create fake active DB ban, got %d", ov.Summary.ActiveBanCount)
	}

	// 3. Recovery -> manual ban succeeds & syncs cleanly.
	fake.SetSyncErr(nil)
	ban, ov, err := mgr.ManualBan(ctx, "198.51.100.90", "24h", "确认扫描源", "admin")
	if err != nil || !ban.KernelEnforced || !ov.Status.Enforcer.InSync {
		t.Fatalf("expected successful synced manual ban after recovery, ban=%+v err=%v", ban, err)
	}

	// 4. Transient Sync failure during unban -> MUST NOT falsely mark ban unbanned in DB!
	fake.SetSyncErr(errors.New("netlink EPERM"))
	if _, _, err := mgr.ManualUnban(ctx, ban.ID, "admin"); !errors.Is(err, ipguard.ErrKernelSync) {
		t.Fatalf("expected ErrKernelSync on unban failure, got %v", err)
	}
	ov, _ = mgr.Overview(ctx)
	if ov.Summary.ActiveBanCount != 1 {
		t.Fatalf("failed kernel unban must keep ban active in DB, got %d", ov.Summary.ActiveBanCount)
	}

	// 5. External kernel drift (table wiped externally) -> next Refresh restores kernel table & in_sync=true!
	fake.SetSyncErr(nil)
	fake.SimulateExternalTableFlush()
	ov, err = mgr.Refresh(ctx)
	if err != nil {
		t.Fatalf("refresh after drift: %v", err)
	}
	if !ov.Status.Enforcer.KernelTablePresent || !ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelActiveCount != 1 {
		t.Fatalf("expected drift recovery to restore kernel table, got %+v", ov.Status.Enforcer)
	}

	// 6. Concurrent operations under -race.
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
	if err != nil {
		t.Fatalf("final refresh after concurrency: %v", err)
	}
	if !ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelActiveCount != ov.Summary.ActiveBanCount {
		t.Fatalf("expected kernel and DB in sync after concurrent ops: %+v", ov.Status.Enforcer)
	}
}
