package honeypot_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/honeypot"
)

func TestLoadStatusStatesAndSecurity(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)

	t.Run("not_configured when file missing", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "honeypot-status.json")
		res := honeypot.LoadStatus(p, now, "", 0)
		if res.State != honeypot.StateNotConfigured {
			t.Fatalf("expected not_configured, got %q (%s)", res.State, res.Message)
		}
		if res.SetupGuide.ScriptRepoPath != "scripts/honeypot-nft.sh" {
			t.Fatalf("unexpected setup guide script path: %+v", res.SetupGuide)
		}
		if res.SetupGuide.ExpectedStatusPath != p {
			t.Fatalf("expected setup guide path %q, got %q", p, res.SetupGuide.ExpectedStatusPath)
		}
	})

	t.Run("active with sorting, filtering and limit", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "honeypot-status.json")
		snap := honeypot.Snapshot{
			SchemaVersion:         1,
			Enabled:               true,
			GeneratedAt:           now.Add(-3 * time.Minute).Format(time.RFC3339),
			HostHostname:          "hk-edge-01",
			NFTTable:              "inet xui_honeypot",
			BanTimeoutSeconds:     86400,
			MaxEntries:            65536,
			ExportIntervalSeconds: 300,
			BaitPorts: []honeypot.BaitPortStat{
				{Port: 3306, Proto: "tcp", Service: "MySQL", Hits: 10, Bytes: 600},
				{Port: 22, Proto: "tcp", Service: "SSH", Hits: 80, Bytes: 4800},
				{Port: 2053, Proto: "tcp", Service: "3x-ui", Hits: 10, Bytes: 600},
			},
			WhitelistCount:      18,
			CFWhitelistEnabled:  true,
			ActiveBanCount:      4,
			DroppedPacketsTotal: 250,
			DroppedBytesTotal:   15000,
			BannedIPs: []honeypot.BannedIP{
				{IP: "198.51.100.10", Family: "ipv4", TimeoutSeconds: 86400, ExpiresInSeconds: 50000, Hits: 5, Bytes: 300},
				{IP: "203.0.113.99", Family: "ipv4", TimeoutSeconds: 86400, ExpiresInSeconds: 80000, Hits: 50, Bytes: 3000},
				{IP: "2001:db8:bad::2", Family: "ipv6", TimeoutSeconds: 86400, ExpiresInSeconds: 70000, Hits: 50, Bytes: 4000},
				{IP: "198.51.100.11", Family: "ipv4", TimeoutSeconds: 86400, ExpiresInSeconds: 60000, Hits: 5, Bytes: 300},
			},
		}
		raw, _ := json.Marshal(snap)
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}

		res := honeypot.LoadStatus(p, now, "", 50)
		if res.State != honeypot.StateActive {
			t.Fatalf("expected active, got %q (msg=%q warn=%q)", res.State, res.Message, res.Warning)
		}
		if len(res.BaitPorts) != 3 || res.BaitPorts[0].Port != 22 || res.BaitPorts[1].Port != 2053 || res.BaitPorts[2].Port != 3306 {
			t.Fatalf("unexpected bait port sort order: %+v", res.BaitPorts)
		}
		if res.TotalMatchedIPs != 4 || len(res.BannedIPs) != 4 {
			t.Fatalf("expected 4 banned IPs, got total=%d len=%d", res.TotalMatchedIPs, len(res.BannedIPs))
		}
		// Tie on hits=50 broken by expires_in_seconds desc: 203.0.113.99 (80000) > 2001:db8:bad::2 (70000)
		if res.BannedIPs[0].IP != "203.0.113.99" || res.BannedIPs[1].IP != "2001:db8:bad::2" {
			t.Fatalf("unexpected banned IP sort order: %+v", res.BannedIPs)
		}
		// Tie on hits=5 broken by expires_in_seconds desc: 198.51.100.11 (60000) > 198.51.100.10 (50000)
		if res.BannedIPs[2].IP != "198.51.100.11" || res.BannedIPs[3].IP != "198.51.100.10" {
			t.Fatalf("unexpected tie-break order: %+v", res.BannedIPs)
		}

		// Filter by IP substring & limit=1
		filtered := honeypot.LoadStatus(p, now, "198.51.100", 1)
		if filtered.TotalMatchedIPs != 2 || len(filtered.BannedIPs) != 1 || filtered.BannedIPs[0].IP != "198.51.100.11" {
			t.Fatalf("unexpected filtered result: total=%d items=%+v", filtered.TotalMatchedIPs, filtered.BannedIPs)
		}
	})

	t.Run("stale threshold uses max(20m, 3*export_interval)", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "honeypot-status.json")
		writeSnap := func(gen time.Time, interval int) {
			snap := honeypot.Snapshot{
				SchemaVersion:         1,
				Enabled:               true,
				GeneratedAt:           gen.Format(time.RFC3339),
				NFTTable:              "inet xui_honeypot",
				ExportIntervalSeconds: interval,
			}
			raw, _ := json.Marshal(snap)
			if err := os.WriteFile(p, raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}

		// 300s interval -> 3*300s = 15m < 20m -> threshold is 20m. Age 25m -> stale.
		writeSnap(now.Add(-25*time.Minute), 300)
		res := honeypot.LoadStatus(p, now, "", 50)
		if res.State != honeypot.StateStale || res.Warning == "" {
			t.Fatalf("expected stale with warning, got state=%q warn=%q", res.State, res.Warning)
		}

		// 900s interval -> 3*900s = 45m > 20m -> age 30m should still be active!
		writeSnap(now.Add(-30*time.Minute), 900)
		res = honeypot.LoadStatus(p, now, "", 50)
		if res.State != honeypot.StateActive {
			t.Fatalf("expected active under 3*900s=45m window, got %q", res.State)
		}

		// Age 46m under 900s interval -> stale.
		writeSnap(now.Add(-46*time.Minute), 900)
		res = honeypot.LoadStatus(p, now, "", 50)
		if res.State != honeypot.StateStale {
			t.Fatalf("expected stale past 45m window, got %q", res.State)
		}
	})

	t.Run("invalid on malformed json and bad schema", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "honeypot-status.json")

		if err := os.WriteFile(p, []byte("{bad-json"), 0o644); err != nil {
			t.Fatal(err)
		}
		if res := honeypot.LoadStatus(p, now, "", 50); res.State != honeypot.StateInvalid {
			t.Fatalf("expected invalid for bad json, got %q", res.State)
		}

		if err := os.WriteFile(p, []byte(`{"schema_version":99,"enabled":true,"generated_at":"2026-12-15T18:00:00Z","nft_table":"inet xui_honeypot"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if res := honeypot.LoadStatus(p, now, "", 50); res.State != honeypot.StateInvalid {
			t.Fatalf("expected invalid for schema_version=99, got %q", res.State)
		}
	})

	t.Run("invalid when file exceeds 2 MiB", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "honeypot-status.json")
		oversized := bytes.Repeat([]byte(" "), honeypot.MaxSnapshotBytes+10)
		if err := os.WriteFile(p, oversized, 0o644); err != nil {
			t.Fatal(err)
		}
		res := honeypot.LoadStatus(p, now, "", 50)
		if res.State != honeypot.StateInvalid || !strings.Contains(res.Message, "2 MiB") {
			t.Fatalf("expected invalid 2 MiB error, got state=%q msg=%q", res.State, res.Message)
		}
	})

	t.Run("invalid when path is symlink or directory", func(t *testing.T) {
		dir := t.TempDir()
		realFile := filepath.Join(dir, "real.json")
		if err := os.WriteFile(realFile, []byte(`{"schema_version":1,"enabled":true,"generated_at":"2026-12-15T18:00:00Z","nft_table":"inet xui_honeypot"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, "link.json")
		if err := os.Symlink(realFile, linkPath); err != nil {
			t.Skipf("symlink unsupported in environment: %v", err)
		}
		res := honeypot.LoadStatus(linkPath, now, "", 50)
		if res.State != honeypot.StateInvalid || !strings.Contains(res.Message, "符号链接") {
			t.Fatalf("expected symlink rejection, got state=%q msg=%q", res.State, res.Message)
		}

		dirRes := honeypot.LoadStatus(dir, now, "", 50)
		if dirRes.State != honeypot.StateInvalid {
			t.Fatalf("expected directory rejection, got state=%q", dirRes.State)
		}
	})
}

func TestScriptExportParsedByGoReader(t *testing.T) {
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "scripts", "honeypot-nft.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(scriptPath); err != nil {
		t.Fatalf("missing honeypot script at %s: %v", scriptPath, err)
	}

	tmpDir := t.TempDir()
	fixturePath := filepath.Join(tmpDir, "nft.json")
	fixture := `{
  "nftables": [
    {"table": {"family": "inet", "name": "xui_honeypot"}},
    {"counter": {"family": "inet", "name": "blocked_v4", "table": "xui_honeypot", "packets": 120, "bytes": 7200}},
    {"counter": {"family": "inet", "name": "blocked_v6", "table": "xui_honeypot", "packets": 30, "bytes": 2400}},
    {"counter": {"family": "inet", "name": "bait_tcp_22", "table": "xui_honeypot", "packets": 66, "bytes": 3960}},
    {"counter": {"family": "inet", "name": "bait_tcp_2053", "table": "xui_honeypot", "packets": 12, "bytes": 720}},
    {"set": {"family": "inet", "name": "whitelist_v4", "table": "xui_honeypot", "elem": ["198.51.100.1", {"prefix": {"addr": "103.21.244.0", "len": 22}}]}},
    {"set": {"family": "inet", "name": "blacklist_v4", "table": "xui_honeypot", "timeout": 86400, "size": 65536, "elem": [
      {"elem": {"val": "203.0.113.10", "timeout": 86400, "expires": 80000, "counter": {"packets": 35, "bytes": 2100}}},
      {"elem": {"val": "203.0.113.11", "timeout": 86400, "expires": 50000}}
    ]}},
    {"set": {"family": "inet", "name": "blacklist_v6", "table": "xui_honeypot", "timeout": 86400, "size": 65536, "elem": [
      {"elem": {"val": "2001:db8:cafe::1", "timeout": 86400, "expires": 70000, "counter": {"packets": 42, "bytes": 3360}}}
    ]}}
  ]
}`
	if err := os.WriteFile(fixturePath, []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}

	mockNFT := filepath.Join(tmpDir, "mock-nft.sh")
	mockScript := "#!/usr/bin/env bash\ncat '" + fixturePath + "'\n"
	if err := os.WriteFile(mockNFT, []byte(mockScript), 0o755); err != nil {
		t.Fatal(err)
	}

	statusOut := filepath.Join(tmpDir, "honeypot-status.json")
	cmd := exec.Command("bash", scriptPath, "export", "--status-file", statusOut, "--quiet")
	cmd.Env = append(os.Environ(),
		"HONEYPOT_NFT_CMD="+mockNFT,
		"HONEYPOT_CONF_FILE="+filepath.Join(tmpDir, "missing.conf"),
		"HONEYPOT_HOSTNAME=go-bridge-host",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("script export failed: %v\noutput: %s", err, string(out))
	}

	res := honeypot.LoadStatus(statusOut, time.Now().UTC(), "", 50)
	if res.State != honeypot.StateActive {
		t.Fatalf("expected active from script export, got %q (msg=%q warn=%q)", res.State, res.Message, res.Warning)
	}
	if res.HostHostname != "go-bridge-host" || res.NFTTable != "inet xui_honeypot" {
		t.Fatalf("unexpected host/table: %+v", res)
	}
	if res.ActiveBanCount != 3 || res.WhitelistCount != 2 {
		t.Fatalf("unexpected counts: active=%d wl=%d", res.ActiveBanCount, res.WhitelistCount)
	}
	if res.DroppedPacketsTotal != 228 || res.DroppedBytesTotal != 14280 {
		t.Fatalf("unexpected totals: pkts=%d bytes=%d", res.DroppedPacketsTotal, res.DroppedBytesTotal)
	}
	if len(res.BannedIPs) != 3 || res.BannedIPs[0].IP != "2001:db8:cafe::1" || res.BannedIPs[2].IP != "203.0.113.11" || res.BannedIPs[2].Hits != 0 {
		t.Fatalf("unexpected banned IPs parsed from script export: %+v", res.BannedIPs)
	}
}
