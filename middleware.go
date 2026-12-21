package tokenbucket

import (
	"encoding/json"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// KeyFunc derives the bucket key from an HTTP request.
type KeyFunc func(*http.Request) string

// KeyByIP keys on the connecting address (no proxy headers - safe by
// default).
func KeyByIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// KeyByForwardedFor keys on the first X-Forwarded-For hop, falling back to
// the connecting address. Only use it behind a trusted proxy that overwrites
// the header.
func KeyByForwardedFor(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" {
			return first
		}
	}
	return KeyByIP(r)
}

// KeyByHeader keys on an arbitrary request header.
func KeyByHeader(name string) KeyFunc {
	return func(r *http.Request) string { return r.Header.Get(name) }
}

// KeyByPath keys on the request path.
func KeyByPath(r *http.Request) string { return r.URL.Path }

// KeyByMethodPath keys on method and path.
func KeyByMethodPath(r *http.Request) string { return r.Method + " " + r.URL.Path }

// CompositeKey joins several key functions with "|".
func CompositeKey(fns ...KeyFunc) KeyFunc {
	return func(r *http.Request) string {
		parts := make([]string, len(fns))
		for i, fn := range fns {
			parts[i] = fn(r)
		}
		return strings.Join(parts, "|")
	}
}

// MiddlewareOption customises RateLimit.
type MiddlewareOption func(*middlewareConfig)

type middlewareConfig struct {
	keyFunc  KeyFunc
	costFunc func(*http.Request) float64
	skip     func(*http.Request) bool
	reject   func(http.ResponseWriter, *http.Request, Result)
	onError  func(http.ResponseWriter, *http.Request, error)
	failOpen bool
	headers  bool
}

// WithKeyFunc sets the bucket key derivation (default KeyByIP).
func WithKeyFunc(fn KeyFunc) MiddlewareOption {
	return func(c *middlewareConfig) {
		if fn != nil {
			c.keyFunc = fn
		}
	}
}

// WithCostFunc sets the per-request cost (default 1).
func WithCostFunc(fn func(*http.Request) float64) MiddlewareOption {
	return func(c *middlewareConfig) { c.costFunc = fn }
}

// WithSkip bypasses rate limiting for matching requests (health checks,
// static assets, ...).
func WithSkip(fn func(*http.Request) bool) MiddlewareOption {
	return func(c *middlewareConfig) { c.skip = fn }
}

// WithRejectHandler replaces the default 429 response.
func WithRejectHandler(fn func(http.ResponseWriter, *http.Request, Result)) MiddlewareOption {
	return func(c *middlewareConfig) { c.reject = fn }
}

// WithErrorHandler replaces the default 503 response for store failures.
func WithErrorHandler(fn func(http.ResponseWriter, *http.Request, error)) MiddlewareOption {
	return func(c *middlewareConfig) { c.onError = fn }
}

// WithFailOpen lets requests through when the store fails. The default is
// fail-closed (503), which is safer for abuse protection.
func WithFailOpen(open bool) MiddlewareOption {
	return func(c *middlewareConfig) { c.failOpen = open }
}

// WithRateLimitHeaders toggles RateLimit-* / Retry-After headers (default
// on).
func WithRateLimitHeaders(enabled bool) MiddlewareOption {
	return func(c *middlewareConfig) { c.headers = enabled }
}

// RateLimit returns net/http middleware enforcing limiter. Requests beyond
// the limit receive 429 with Retry-After; store failures receive 503 unless
// fail-open is configured.
func RateLimit(limiter *Limiter, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	cfg := middlewareConfig{
		keyFunc:  KeyByIP,
		costFunc: func(*http.Request) float64 { return 1 },
		reject:   defaultReject,
		onError:  defaultError,
		headers:  true,
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.skip != nil && cfg.skip(r) {
				next.ServeHTTP(w, r)
				return
			}
			key := cfg.keyFunc(r)
			cost := cfg.costFunc(r)
			if !positiveFinite(cost) {
				cost = 1
			}

			res, err := limiter.Consume(r.Context(), key, cost)
			if err != nil {
				if cfg.failOpen {
					next.ServeHTTP(w, r)
					return
				}
				cfg.onError(w, r, err)
				return
			}
			if cfg.headers {
				WriteRateLimitHeaders(w, res)
			}
			if !res.Allowed {
				cfg.reject(w, r, res)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// WriteRateLimitHeaders sets the IETF RateLimit-* headers (draft
// rate-limit-headers) from a decision.
func WriteRateLimitHeaders(w http.ResponseWriter, res Result) {
	h := w.Header()
	h.Set("RateLimit-Limit", strconv.FormatInt(int64(math.Floor(res.Limit)), 10))
	h.Set("RateLimit-Remaining", strconv.FormatInt(int64(math.Max(0, math.Floor(res.Remaining))), 10))
	h.Set("RateLimit-Reset", strconv.Itoa(res.ResetAfterSeconds()))
}

func defaultReject(w http.ResponseWriter, _ *http.Request, res Result) {
	w.Header().Set("Retry-After", strconv.Itoa(res.RetryAfterSeconds()))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":        "rate limit exceeded",
		"retryAfterMs": durationMillis(res.RetryAfter),
		"limit":        res.Limit,
		"remaining":    math.Max(0, res.Remaining),
	})
}

func defaultError(w http.ResponseWriter, _ *http.Request, _ error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "rate limiter unavailable"})
}

// durationMillis renders a duration as milliseconds, -1 for Never.
func durationMillis(d time.Duration) int64 {
	if d == Never {
		return -1
	}
	return d.Milliseconds()
}
