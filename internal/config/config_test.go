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
