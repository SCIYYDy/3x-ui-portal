//go:build linux

package ipguard_test

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/config"
	"github.com/SCIYYDy/3x-ui-portal/internal/ipguard"
	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

// TestRealNFTEnforcerInIsolatedNetns exercises the real Linux nftables enforcer inside a
// dedicated isolated container network namespace (--network=none, ambient CAP_NET_ADMIN,
// non-root uid=10001). Never runs unless PORTAL_REAL_NFT_NETNS_TEST=1 is explicitly set.
func TestRealNFTEnforcerInIsolatedNetns(t *testing.T) {
	if os.Getenv("PORTAL_REAL_NFT_NETNS_TEST") != "1" {
		t.Skip("set PORTAL_REAL_NFT_NETNS_TEST=1 inside an isolated --network=none container to run")
	}

	ctx := context.Background()
	enforcer := ipguard.NewDefaultEnforcer("nft")

	// 1. Verify non-root ambient CAP_NET_ADMIN probe succeeds.
	if err := enforcer.Probe(ctx); err != nil {
		t.Fatalf("real nft Probe failed (uid=%d): %v", os.Getuid(), err)
	}

	// 2. Create an unrelated table in this isolated netns to verify we NEVER touch other tables.
	otherTable := "table inet unrelated_fw {\n\tchain input {\n\t\ttype filter hook input priority 0; policy accept;\n\t}\n}\n"
	cmdCreateOther := exec.CommandContext(ctx, "nft", "-f", "-")
	cmdCreateOther.Stdin = strings.NewReader(otherTable)
	if out, err := cmdCreateOther.CombinedOutput(); err != nil {
		t.Fatalf("seed unrelated table: %v: %s", err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command("nft", "delete", "table", "inet", "portal_ip_guard").Run()
		_ = exec.Command("nft", "delete", "table", "inet", "unrelated_fw").Run()
	})

	// 3. Load table via real NFTEnforcer: 198.51.100.5 (2s timeout), 203.0.113.8 (permanent), 2001:db8::9 (1h timeout).
	now := time.Now().UTC()
	expShort := now.Add(2 * time.Second)
	exp1h := now.Add(time.Hour)
	err := enforcer.Sync(ctx, []int{8443}, []ipguard.DesiredBan{
		{IP: netip.MustParseAddr("198.51.100.5"), ExpiresAt: &expShort},
		{IP: netip.MustParseAddr("203.0.113.8"), ExpiresAt: nil},
		{IP: netip.MustParseAddr("2001:db8::9"), ExpiresAt: &exp1h},
	}, now)
	if err != nil {
		t.Fatalf("real nft Sync failed: %v", err)
	}

	// 4. Read back real nft -j JSON and strictly verify chain, guards, target ports, and sets.
	ks, err := enforcer.ReadState(ctx)
	if err != nil {
		t.Fatalf("real nft ReadState failed: %v", err)
	}
	if !ipguard.KernelRulesValidForPorts(ks, []int{8443}) {
		t.Fatalf("real kernel table failed strict verification: %+v", ks)
	}
	for _, ip := range []string{"198.51.100.5", "203.0.113.8", "2001:db8::9"} {
		if !ipguard.IsIPEnforcedInKernel(ks, ip, []int{8443}) {
			t.Fatalf("expected %s enforced in real kernel table, got %+v", ip, ks)
		}
	}

	// 5. Real kernel timeout expiration: wait 3s and verify 198.51.100.5 auto-expired inside kernel!
	time.Sleep(3 * time.Second)
	ksAfterExp, err := enforcer.ReadState(ctx)
	if err != nil {
		t.Fatalf("ReadState after kernel timeout: %v", err)
	}
	if ksAfterExp.BlockedIPs["198.51.100.5"] {
		t.Fatalf("expected 2s timeout element 198.51.100.5 to expire in real kernel, still present: %+v", ksAfterExp.BlockedIPs)
	}
	if !ksAfterExp.BlockedIPs["203.0.113.8"] || !ksAfterExp.BlockedIPs["2001:db8::9"] {
		t.Fatalf("expected permanent and 1h elements to remain in real kernel: %+v", ksAfterExp.BlockedIPs)
	}

	// 6. Drive full Manager workflow (manual ban -> corrupt rule detection -> unban -> clean table removal).
	st, err := store.Open(filepath.Join(t.TempDir(), "netns.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()

	mgr := ipguard.New(st, config.Config{
		ListenAddr:         "127.0.0.1:8080",
		IPGuardTargetPorts: []int{8443},
		IPGuardSSHPorts:    []int{22},
		IPGuardNftBin:      "nft",
	}, nil)
	mgr.SetEnforcer(enforcer)

	ban, ov, err := mgr.ManualBan(ctx, "203.0.113.8", "permanent", "隔离容器真实 nft 封禁验证", "admin")
	if err != nil {
		t.Fatalf("Manager.ManualBan failed: %v", err)
	}
	if !ban.KernelEnforced || !ov.Status.Enforcer.InSync || ov.Status.Enforcer.KernelVerifyState != ipguard.KernelVerifyVerified {
		t.Fatalf("expected verified real-kernel ban, got ban=%+v enf=%+v", ban, ov.Status.Enforcer)
	}

	// Corrupt our chain externally (flush input chain so drop rules vanish while IP stays in set)
	// and verify Overview rejects InSync and KernelEnforced (no false positive!).
	if out, err := exec.CommandContext(ctx, "nft", "flush", "chain", "inet", "portal_ip_guard", "input").CombinedOutput(); err != nil {
		t.Fatalf("flush chain to simulate partial rules: %v: %s", err, string(out))
	}
	// Read state directly through ReadState first to verify rule absence is caught!
	ksCorrupt, err := enforcer.ReadState(ctx)
	if err != nil {
		t.Fatalf("ReadState corrupt: %v", err)
	}
	if ipguard.KernelRulesValidForPorts(ksCorrupt, []int{8443}) || ipguard.IsIPEnforcedInKernel(ksCorrupt, "203.0.113.8", []int{8443}) {
		t.Fatalf("flushed input chain with IP still in set must NOT pass verification: %+v", ksCorrupt)
	}

	// Refresh/reconcile repairs our dedicated table cleanly!
	ovRepaired, err := mgr.Refresh(ctx)
	if err != nil || !ovRepaired.Status.Enforcer.InSync || !ovRepaired.Bans[0].KernelEnforced {
		t.Fatalf("expected reconcile to repair table, err=%v enf=%+v", err, ovRepaired.Status.Enforcer)
	}

	// Unban last active IP -> table inet portal_ip_guard must be deleted cleanly!
	unbanned, ovFinal, err := mgr.ManualUnban(ctx, ban.ID, "admin")
	if err != nil {
		t.Fatalf("Manager.ManualUnban failed: %v", err)
	}
	if unbanned.Status != "unbanned" || ovFinal.Status.Enforcer.KernelTablePresent || !ovFinal.Status.Enforcer.InSync {
		t.Fatalf("expected clean table deletion after last unban, got unbanned=%+v enf=%+v", unbanned, ovFinal.Status.Enforcer)
	}

	// 7. Verify unrelated_fw table was NEVER modified or deleted!
	if out, err := exec.CommandContext(ctx, "nft", "list", "table", "inet", "unrelated_fw").CombinedOutput(); err != nil {
		t.Fatalf("unrelated_fw table must remain intact: %v: %s", err, string(out))
	}
}
