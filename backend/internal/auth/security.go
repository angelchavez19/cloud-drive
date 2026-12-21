package auth

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	minPasswordLength = 8
	maxPasswordLength = 128

	passwordSetupTTL = 5 * time.Minute
)

func normalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func isValidEmail(email string) bool {
	if email == "" || len(email) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return false
	}
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 {
		return false
	}
	domain := email[at+1:]
	return strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

func validatePassword(password string) error {
	if len(password) < minPasswordLength {
		return errors.New("Password must be at least 8 characters long.")
	}
	if len(password) > maxPasswordLength {
		return errors.New("Password must be at most 128 characters long.")
	}

	var hasLower, hasUpper, hasDigit bool
	for _, r := range password {
		switch {
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsDigit(r):
			hasDigit = true
		}
	}

	if !hasLower || !hasUpper || !hasDigit {
		return errors.New("Password must include at least one uppercase letter, one lowercase letter, and one number.")
	}
	return nil
}

// PasswordSetupChallenge represents a short-lived, single-use server-side proof
// that the user just completed a fresh OAuth authentication and is authorized
// to create a password for their OAuth-only account.
type PasswordSetupChallenge struct {
	Sub            string
	Email          string
	Name           string
	Picture        string
	OAuthUsername  string
	ProviderName   string
	ProviderUserID string
	ExpiresAt      time.Time
}

type PasswordSetupRepository interface {
	Issue(ctx context.Context, challenge PasswordSetupChallenge) (string, time.Time, error)
	Peek(ctx context.Context, token, expectedSub, expectedEmail string) (PasswordSetupChallenge, bool)
	Consume(ctx context.Context, token, expectedSub, expectedEmail string) (PasswordSetupChallenge, bool)
	Revoke(ctx context.Context, token string)
}

type RequestRateLimiter interface {
	Allow(ctx context.Context, key string) bool
}

type PasswordSetupStore struct {
	mu      sync.Mutex
	entries map[string]PasswordSetupChallenge
	nowFunc func() time.Time
}

func NewPasswordSetupStore() *PasswordSetupStore {
	return &PasswordSetupStore{
		entries: make(map[string]PasswordSetupChallenge),
		nowFunc: time.Now,
	}
}

func (s *PasswordSetupStore) Issue(_ context.Context, challenge PasswordSetupChallenge) (string, time.Time, error) {
	token, err := generateRandomToken(32)
	if err != nil {
		return "", time.Time{}, err
	}

	now := s.nowFunc()
	expiresAt := now.Add(passwordSetupTTL)
	challenge.ExpiresAt = expiresAt

	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	s.entries[token] = challenge
	return token, expiresAt, nil
}

func (s *PasswordSetupStore) Peek(_ context.Context, token, expectedSub, expectedEmail string) (PasswordSetupChallenge, bool) {
	if token == "" {
		return PasswordSetupChallenge{}, false
	}

	now := s.nowFunc()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)

	entry, ok := s.entries[token]
	if !ok || now.After(entry.ExpiresAt) {
		delete(s.entries, token)
		return PasswordSetupChallenge{}, false
	}
	if !safeEqual(entry.Sub, expectedSub) || !strings.EqualFold(entry.Email, expectedEmail) {
		return PasswordSetupChallenge{}, false
	}
	return entry, true
}

func (s *PasswordSetupStore) Consume(_ context.Context, token, expectedSub, expectedEmail string) (PasswordSetupChallenge, bool) {
	if token == "" {
		return PasswordSetupChallenge{}, false
	}

	now := s.nowFunc()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)

	entry, ok := s.entries[token]
	if !ok || now.After(entry.ExpiresAt) {
		delete(s.entries, token)
		return PasswordSetupChallenge{}, false
	}
	if !safeEqual(entry.Sub, expectedSub) || !strings.EqualFold(entry.Email, expectedEmail) {
		return PasswordSetupChallenge{}, false
	}
	delete(s.entries, token)
	return entry, true
}

func (s *PasswordSetupStore) Revoke(_ context.Context, token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	delete(s.entries, token)
	s.mu.Unlock()
}

func (s *PasswordSetupStore) pruneLocked(now time.Time) {
	for k, v := range s.entries {
		if now.After(v.ExpiresAt) {
			delete(s.entries, k)
		}
	}
}

type rateLimitBucket struct {
	count   int
	resetAt time.Time
}

// RateLimiter provides simple per-key fixed-window rate limiting to mitigate
// credential stuffing and email probing on auth endpoints.
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	buckets map[string]rateLimitBucket
	nowFunc func() time.Time
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		limit:   limit,
		window:  window,
		buckets: make(map[string]rateLimitBucket),
		nowFunc: time.Now,
	}
}

func (rl *RateLimiter) Allow(_ context.Context, key string) bool {
	if rl == nil || rl.limit <= 0 {
		return true
	}

	now := rl.nowFunc()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(rl.buckets) > 4096 {
		for k, b := range rl.buckets {
			if now.After(b.resetAt) {
				delete(rl.buckets, k)
			}
		}
	}

	b, ok := rl.buckets[key]
	if !ok || now.After(b.resetAt) {
		rl.buckets[key] = rateLimitBucket{
			count:   1,
			resetAt: now.Add(rl.window),
		}
		return true
	}

	if b.count >= rl.limit {
		return false
	}

	b.count++
	rl.buckets[key] = b
	return true
}

func clientIP(r *http.Request) string {
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		first, _, _ := strings.Cut(forwarded, ",")
		if ip := strings.TrimSpace(first); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
