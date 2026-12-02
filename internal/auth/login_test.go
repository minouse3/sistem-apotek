package auth

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestLoginLimiterBlocksAndResets(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	limiter := newLoginLimiter()
	limiter.now = func() time.Time { return now }

	for i := 0; i < maxFailuresPerAccount; i++ {
		if wait := limiter.check("127.0.0.1", "pemilik"); wait != 0 {
			t.Fatalf("attempt %d unexpectedly blocked: %v", i+1, wait)
		}
		limiter.recordFailure("127.0.0.1", "pemilik")
	}

	if wait := limiter.check("127.0.0.1", "pemilik"); wait <= 0 {
		t.Fatal("expected account to be rate-limited after threshold failures")
	}
	if wait := limiter.check("127.0.0.1", "staf"); wait != 0 {
		t.Fatalf("different username on same IP should not be blocked yet, got %v", wait)
	}

	limiter.reset("127.0.0.1", "pemilik")
	if wait := limiter.check("127.0.0.1", "pemilik"); wait != 0 {
		t.Fatalf("expected reset to clear per-account lock, got %v", wait)
	}

	for i := 0; i < maxFailuresPerAccount; i++ {
		limiter.recordFailure("127.0.0.1", "pemilik")
	}
	now = now.Add(loginWindow + time.Second)
	if wait := limiter.check("127.0.0.1", "pemilik"); wait != 0 {
		t.Fatalf("expected window expiration to unblock account, got %v", wait)
	}
}

func TestTokenHashUsesSessionSecretWhenConfigured(t *testing.T) {
	plain := New(nil, nil, false)
	hmacSvc := New(nil, nil, false, "test-secret-key")
	if plain.tokenHash("abc") == hmacSvc.tokenHash("abc") {
		t.Fatal("expected SESSION_SECRET to change token hash via HMAC")
	}

	req := httptest.NewRequest("GET", "/", nil)
	if got := hmacSvc.CurrentTokenHash(req); got != "" {
		t.Fatalf("expected empty token hash without cookie, got %q", got)
	}
}
