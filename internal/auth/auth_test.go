package auth_test

import (
	"testing"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/auth"
)

func TestPasswordJWTAndRateLimiter(t *testing.T) {
	hash, err := auth.HashPassword("SecretPass123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if !auth.CheckPassword(hash, "SecretPass123") || auth.CheckPassword(hash, "WrongPass") {
		t.Fatalf("bcrypt check mismatch")
	}

	mgr := auth.NewManager("unit-test-secret", false)
	tok, err := mgr.Sign(42, "alice", "member")
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	claims, err := mgr.Verify(tok)
	if err != nil || claims.UserID != 42 || claims.Username != "alice" || claims.Role != "member" {
		t.Fatalf("verify jwt failed: claims=%+v err=%v", claims, err)
	}
	if _, err := mgr.Verify(tok + "tampered"); err == nil {
		t.Fatalf("expected tampered token to fail")
	}

	rl := auth.NewRateLimiter(2, time.Minute)
	t0 := time.Now()
	if !rl.AllowAt("127.0.0.1", t0) || !rl.AllowAt("127.0.0.1", t0.Add(time.Second)) {
		t.Fatalf("first two requests should be allowed")
	}
	if rl.AllowAt("127.0.0.1", t0.Add(2*time.Second)) {
		t.Fatalf("third request within window should be blocked")
	}
	if !rl.AllowAt("127.0.0.1", t0.Add(61*time.Second)) {
		t.Fatalf("request after window expiry should be allowed")
	}
}
