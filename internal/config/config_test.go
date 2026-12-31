package config_test

import (
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/config"
)

func TestSessionTTLHoursConfig(t *testing.T) {
	t.Run("default 6 hours", func(t *testing.T) {
		t.Setenv("PORTAL_SESSION_TTL_HOURS", "")
		cfg := config.Load()
		if cfg.SessionTTL != 6*time.Hour {
			t.Fatalf("expected default SessionTTL=6h, got %v", cfg.SessionTTL)
		}
	})

	t.Run("custom valid value", func(t *testing.T) {
		t.Setenv("PORTAL_SESSION_TTL_HOURS", "12")
		cfg := config.Load()
		if cfg.SessionTTL != 12*time.Hour {
			t.Fatalf("expected SessionTTL=12h, got %v", cfg.SessionTTL)
		}
	})

	t.Run("lower bound clamped to 1h", func(t *testing.T) {
		for _, raw := range []string{"0", "-3"} {
			t.Setenv("PORTAL_SESSION_TTL_HOURS", raw)
			cfg := config.Load()
			if cfg.SessionTTL != 1*time.Hour {
				t.Fatalf("raw=%q: expected SessionTTL=1h, got %v", raw, cfg.SessionTTL)
			}
		}
	})

	t.Run("upper bound clamped to 720h", func(t *testing.T) {
		t.Setenv("PORTAL_SESSION_TTL_HOURS", "1000")
		cfg := config.Load()
		if cfg.SessionTTL != 720*time.Hour {
			t.Fatalf("expected SessionTTL=720h, got %v", cfg.SessionTTL)
		}
	})

	t.Run("invalid string falls back to 6h", func(t *testing.T) {
		t.Setenv("PORTAL_SESSION_TTL_HOURS", "not-a-number")
		cfg := config.Load()
		if cfg.SessionTTL != 6*time.Hour {
			t.Fatalf("expected fallback SessionTTL=6h, got %v", cfg.SessionTTL)
		}
	})
}

func TestTrafficMonitorConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		t.Setenv("PORTAL_TRAFFIC_SAMPLE_INTERVAL", "")
		t.Setenv("PORTAL_ACCESS_LOG_PATH", "")
		t.Setenv("PORTAL_CONNTRACK_MODE", "")
		cfg := config.Load()
		if cfg.TrafficSampleInterval != 300*time.Second || cfg.TrafficSampleIntervalSet {
			t.Fatalf("unexpected default interval: %v set=%v", cfg.TrafficSampleInterval, cfg.TrafficSampleIntervalSet)
		}
		if cfg.AccessLogPath != "" {
			t.Fatalf("expected empty AccessLogPath, got %q", cfg.AccessLogPath)
		}
		if cfg.ConntrackMode != "auto" {
			t.Fatalf("expected default ConntrackMode=auto, got %q", cfg.ConntrackMode)
		}
	})

	t.Run("custom and bounds", func(t *testing.T) {
		t.Setenv("PORTAL_TRAFFIC_SAMPLE_INTERVAL", "10")
		t.Setenv("PORTAL_ACCESS_LOG_PATH", " /var/log/nginx/access.log ")
		t.Setenv("PORTAL_CONNTRACK_MODE", "OFF")
		cfg := config.Load()
		if cfg.TrafficSampleInterval != 30*time.Second || !cfg.TrafficSampleIntervalSet {
			t.Fatalf("expected clamped 30s set=true, got %v set=%v", cfg.TrafficSampleInterval, cfg.TrafficSampleIntervalSet)
		}
		if cfg.AccessLogPath != "/var/log/nginx/access.log" {
			t.Fatalf("unexpected AccessLogPath: %q", cfg.AccessLogPath)
		}
		if cfg.ConntrackMode != "off" {
			t.Fatalf("expected ConntrackMode=off, got %q", cfg.ConntrackMode)
		}
	})

	t.Run("invalid conntrack mode falls back to auto", func(t *testing.T) {
		t.Setenv("PORTAL_CONNTRACK_MODE", "bogus")
		cfg := config.Load()
		if cfg.ConntrackMode != "auto" {
			t.Fatalf("expected fallback auto, got %q", cfg.ConntrackMode)
		}
	})
}

func TestIPGuardConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		t.Setenv("PORTAL_IP_GUARD_LOG_PATH", "")
		t.Setenv("PORTAL_IP_GUARD_TARGET_PORTS", "")
		t.Setenv("PORTAL_IP_GUARD_SSH_PORTS", "")
		t.Setenv("PORTAL_IP_GUARD_PROTECTED_PORTS", "")
		t.Setenv("PORTAL_IP_GUARD_SCAN_INTERVAL", "")
		t.Setenv("PORTAL_IP_GUARD_NFT_BIN", "")
		cfg := config.Load()
		if cfg.IPGuardLogPath != "" {
			t.Fatalf("expected empty IPGuardLogPath, got %q", cfg.IPGuardLogPath)
		}
		if len(cfg.IPGuardTargetPorts) != 0 || len(cfg.IPGuardInvalidTargetPorts) != 0 {
			t.Fatalf("expected empty target ports, got valid=%v invalid=%v", cfg.IPGuardTargetPorts, cfg.IPGuardInvalidTargetPorts)
		}
		if len(cfg.IPGuardSSHPorts) != 1 || cfg.IPGuardSSHPorts[0] != 22 {
			t.Fatalf("expected default SSH ports [22], got %v", cfg.IPGuardSSHPorts)
		}
		if cfg.IPGuardScanInterval != 30*time.Second {
			t.Fatalf("expected default scan interval 30s, got %v", cfg.IPGuardScanInterval)
		}
		if cfg.IPGuardNftBin != "nft" {
			t.Fatalf("expected default nft bin 'nft', got %q", cfg.IPGuardNftBin)
		}
	})

	t.Run("custom ports, invalid token preservation, and lower bound", func(t *testing.T) {
		t.Setenv("PORTAL_IP_GUARD_LOG_PATH", " /var/log/portal-ip-guard/ufw.log ")
		t.Setenv("PORTAL_IP_GUARD_TARGET_PORTS", "8443, 8443, badport, 70000")
		t.Setenv("PORTAL_IP_GUARD_SSH_PORTS", "22222, <YOUR_SSH_PORT>, 0")
		t.Setenv("PORTAL_IP_GUARD_PROTECTED_PORTS", "9090, 9091, invalid-prot, 65536")
		t.Setenv("PORTAL_IP_GUARD_SCAN_INTERVAL", "2")
		t.Setenv("PORTAL_IP_GUARD_NFT_BIN", "/usr/sbin/nft")
		cfg := config.Load()
		if cfg.IPGuardLogPath != "/var/log/portal-ip-guard/ufw.log" {
			t.Fatalf("unexpected log path %q", cfg.IPGuardLogPath)
		}
		if len(cfg.IPGuardTargetPorts) != 1 || cfg.IPGuardTargetPorts[0] != 8443 {
			t.Fatalf("expected [8443], got %v", cfg.IPGuardTargetPorts)
		}
		if len(cfg.IPGuardInvalidTargetPorts) != 2 {
			t.Fatalf("expected 2 invalid target tokens, got %v", cfg.IPGuardInvalidTargetPorts)
		}
		if len(cfg.IPGuardSSHPorts) != 2 || cfg.IPGuardSSHPorts[0] != 22 || cfg.IPGuardSSHPorts[1] != 22222 {
			t.Fatalf("expected SSH ports [22 22222], got %v", cfg.IPGuardSSHPorts)
		}
		if len(cfg.IPGuardInvalidSSHPorts) != 2 || cfg.IPGuardInvalidSSHPorts[0] != "<YOUR_SSH_PORT>" || cfg.IPGuardInvalidSSHPorts[1] != "0" {
			t.Fatalf("expected 2 invalid SSH tokens, got %v", cfg.IPGuardInvalidSSHPorts)
		}
		if len(cfg.IPGuardProtectedPorts) != 2 || cfg.IPGuardProtectedPorts[0] != 9090 || cfg.IPGuardProtectedPorts[1] != 9091 {
			t.Fatalf("expected protected ports [9090 9091], got %v", cfg.IPGuardProtectedPorts)
		}
		if len(cfg.IPGuardInvalidProtectedPorts) != 2 || cfg.IPGuardInvalidProtectedPorts[0] != "invalid-prot" || cfg.IPGuardInvalidProtectedPorts[1] != "65536" {
			t.Fatalf("expected 2 invalid protected tokens, got %v", cfg.IPGuardInvalidProtectedPorts)
		}
		if cfg.IPGuardScanInterval != 5*time.Second {
			t.Fatalf("expected scan interval clamped to 5s, got %v", cfg.IPGuardScanInterval)
		}
		if cfg.IPGuardNftBin != "/usr/sbin/nft" {
			t.Fatalf("expected custom nft bin, got %q", cfg.IPGuardNftBin)
		}
	})
}
