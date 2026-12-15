package auth_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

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

func TestSessionTTL6HoursCookieAndExpiry(t *testing.T) {
	mgr := auth.NewManager("ttl-test-secret", false)
	if mgr.TokenTTL() != 6*time.Hour {
		t.Fatalf("expected default TokenTTL=6h, got %v", mgr.TokenTTL())
	}

	// Fallback when ttl <= 0
	mgrFallback := auth.NewManagerWithTTL("ttl-test-secret", false, 0)
	if mgrFallback.TokenTTL() != 6*time.Hour {
		t.Fatalf("expected fallback TokenTTL=6h for 0, got %v", mgrFallback.TokenTTL())
	}
	mgrNeg := auth.NewManagerWithTTL("ttl-test-secret", false, -time.Hour)
	if mgrNeg.TokenTTL() != 6*time.Hour {
		t.Fatalf("expected fallback TokenTTL=6h for negative, got %v", mgrNeg.TokenTTL())
	}

	// Custom TTL
	mgrCustom := auth.NewManagerWithTTL("ttl-test-secret", true, 2*time.Hour)
	if mgrCustom.TokenTTL() != 2*time.Hour {
		t.Fatalf("expected custom TokenTTL=2h, got %v", mgrCustom.TokenTTL())
	}

	// Deterministic 6h JWT expiration check
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	mgr.SetNowFunc(func() time.Time { return now })

	tok, err := mgr.Sign(7, "bob", "member")
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	claims, err := mgr.Verify(tok)
	if err != nil {
		t.Fatalf("verify at t0: %v", err)
	}
	if got := claims.ExpiresAt.Time.Sub(claims.IssuedAt.Time); got != 6*time.Hour {
		t.Fatalf("expected JWT exp-iat = 6h, got %v", got)
	}

	// Verify SetSessionCookie MaxAge matches 6h (21600 seconds)
	rec := httptest.NewRecorder()
	mgr.SetSessionCookie(rec, tok)
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != auth.SessionCookieName || cookies[0].MaxAge != 21600 || !cookies[0].HttpOnly {
		t.Fatalf("unexpected session cookie: %+v", cookies)
	}

	// Still valid at +5h59m59s
	now = now.Add(6*time.Hour - time.Second)
	if _, err := mgr.Verify(tok); err != nil {
		t.Fatalf("expected token valid before 6h expiry, got %v", err)
	}

	// Expired at +6h0m1s
	now = now.Add(2 * time.Second)
	if _, err := mgr.Verify(tok); err == nil {
		t.Fatalf("expected token expired after 6h")
	}
}

func TestChaosJWTTamperingAndConcurrentRateLimiter(t *testing.T) {
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	mgr := auth.NewManager("super-secret-key", false)
	mgr.SetNowFunc(func() time.Time { return now })

	// 1. alg=none unsigned JWT MUST be rejected
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"uid":1,"username":"admin","role":"admin","exp":4102444800}`))
	algNoneTok := header + "." + payload + "."
	if _, err := mgr.Verify(algNoneTok); err == nil {
		t.Fatalf("expected alg=none JWT to be rejected")
	}

	// 2. HS384 / HS512 signed with the SAME secret MUST be rejected (strict HS256)
	hs512Tok, err := jwt.NewWithClaims(jwt.SigningMethodHS512, auth.Claims{
		UserID:   1,
		Username: "admin",
		Role:     "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	}).SignedString([]byte("super-secret-key"))
	if err != nil {
		t.Fatalf("sign hs512: %v", err)
	}
	if _, err := mgr.Verify(hs512Tok); err == nil {
		t.Fatalf("expected HS512 JWT to be rejected under strict HS256")
	}

	// 3. Valid secret but missing exp claim MUST be rejected
	noExpTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, auth.Claims{
		UserID:   1,
		Username: "admin",
		Role:     "admin",
	}).SignedString([]byte("super-secret-key"))
	if err != nil {
		t.Fatalf("sign no-exp: %v", err)
	}
	if _, err := mgr.Verify(noExpTok); err == nil {
		t.Fatalf("expected JWT without exp claim to be rejected")
	}

	// 4. Signed with wrong secret MUST be rejected
	otherMgr := auth.NewManager("wrong-secret-key", false)
	otherMgr.SetNowFunc(func() time.Time { return now })
	wrongSigTok, _ := otherMgr.Sign(1, "admin", "admin")
	if _, err := mgr.Verify(wrongSigTok); err == nil {
		t.Fatalf("expected wrong-signature JWT to be rejected")
	}

	// 5. ReadTokenFromRequest trims whitespace-only cookie and falls back to Bearer
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "   "})
	req.Header.Set("Authorization", "Bearer valid-bearer-tok")
	if got := auth.ReadTokenFromRequest(req); got != "valid-bearer-tok" {
		t.Fatalf("expected fallback to Bearer token when cookie is whitespace, got %q", got)
	}

	// 6. High-concurrency rate limiter: 30 goroutines vs limit=20 -> 20 allowed, 10 denied, zero races
	rl := auth.NewRateLimiter(20, time.Minute)
	var allowed, denied int32
	var wg sync.WaitGroup
	wg.Add(30)
	for i := 0; i < 30; i++ {
		go func() {
			defer wg.Done()
			if rl.AllowAt("198.51.100.7", now) {
				atomic.AddInt32(&allowed, 1)
			} else {
				atomic.AddInt32(&denied, 1)
			}
		}()
	}
	wg.Wait()
	if allowed != 20 || denied != 10 {
		t.Fatalf("expected 20 allowed and 10 denied, got allowed=%d denied=%d", allowed, denied)
	}
}
