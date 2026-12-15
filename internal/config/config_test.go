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

func TestHoneypotStatusPathConfig(t *testing.T) {
	t.Run("default under data dir", func(t *testing.T) {
		t.Setenv("PORTAL_DATA_DIR", "/var/lib/3x-ui-portal")
		t.Setenv("PORTAL_HONEYPOT_STATUS_PATH", "")
		cfg := config.Load()
		want := "/var/lib/3x-ui-portal/honeypot-status.json"
		if cfg.HoneypotStatusPath != want {
			t.Fatalf("expected default HoneypotStatusPath=%q, got %q", want, cfg.HoneypotStatusPath)
		}
	})

	t.Run("custom override", func(t *testing.T) {
		t.Setenv("PORTAL_DATA_DIR", "/data")
		t.Setenv("PORTAL_HONEYPOT_STATUS_PATH", " /var/lib/3x-ui-portal-honeypot/honeypot-status.json ")
		cfg := config.Load()
		want := "/var/lib/3x-ui-portal-honeypot/honeypot-status.json"
		if cfg.HoneypotStatusPath != want {
			t.Fatalf("expected custom HoneypotStatusPath=%q, got %q", want, cfg.HoneypotStatusPath)
		}
	})
}
