package api

import (
	"net/http"
	"sync"
	"time"
)

// securityHeadersMiddleware applies standard OWASP defense-in-depth HTTP response headers.
func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if isSecureRequest(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

type loginRateLimiter struct {
	mu          sync.Mutex
	failures    map[string][]time.Time
	maxAttempts int
	window      time.Duration
}

func newLoginRateLimiter(maxAttempts int, window time.Duration) *loginRateLimiter {
	if maxAttempts <= 0 {
		maxAttempts = 10
	}
	if window <= 0 {
		window = 5 * time.Minute
	}
	return &loginRateLimiter{
		failures:    make(map[string][]time.Time),
		maxAttempts: maxAttempts,
		window:      window,
	}
}

func (l *loginRateLimiter) pruneLocked(key string, now time.Time) []time.Time {
	cutoff := now.Add(-l.window)
	src := l.failures[key]
	if len(src) == 0 {
		return nil
	}
	dst := src[:0]
	for _, ts := range src {
		if ts.After(cutoff) {
			dst = append(dst, ts)
		}
	}
	if len(dst) == 0 {
		delete(l.failures, key)
		return nil
	}
	l.failures[key] = dst
	return dst
}

// Allow returns whether key may attempt login, or seconds until the oldest failure expires.
func (l *loginRateLimiter) Allow(key string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	active := l.pruneLocked(key, now)
	if len(active) < l.maxAttempts {
		return true, 0
	}
	retryAfter := int(active[0].Add(l.window).Sub(now).Seconds()) + 1
	if retryAfter < 1 {
		retryAfter = 1
	}
	return false, retryAfter
}

// RecordFailure records a failed login timestamp and bounds memory growth cleanly.
func (l *loginRateLimiter) RecordFailure(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	active := l.pruneLocked(key, now)
	l.failures[key] = append(active, now)
	if len(l.failures) > 1024 {
		for k := range l.failures {
			_ = l.pruneLocked(k, now)
		}
	}
}

// Reset clears failure history for key after a valid login.
func (l *loginRateLimiter) Reset(key string) {
	l.mu.Lock()
	delete(l.failures, key)
	l.mu.Unlock()
}
