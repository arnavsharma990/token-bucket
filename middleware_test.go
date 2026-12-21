package tokenbucket

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func middlewareLimiter(t *testing.T) *Limiter {
	t.Helper()
	limiter, _ := newTestLimiter(t, Config{Capacity: 2, RefillRate: 0})
	return limiter
}

func TestRateLimitAllowsAndRejects(t *testing.T) {
	limiter := middlewareLimiter(t)
	handler := RateLimit(limiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))

	serve := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "192.0.2.1:1234"
		handler.ServeHTTP(rec, req)
		return rec
	}

	rec := serve()
	if rec.Code != http.StatusOK {
		t.Fatalf("first status = %d", rec.Code)
	}
	if got := rec.Header().Get("RateLimit-Limit"); got != "2" {
		t.Fatalf("limit header = %q", got)
	}
	if got := rec.Header().Get("RateLimit-Remaining"); got != "1" {
		t.Fatalf("remaining header = %q", got)
	}

	serve()
	rec = serve()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got == "" || got == "0" {
		t.Fatalf("retry-after = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if body["error"] != "rate limit exceeded" {
		t.Fatalf("body = %v", body)
	}
}

func TestRateLimitPerKey(t *testing.T) {
	limiter := middlewareLimiter(t)
	handler := RateLimit(limiter, WithKeyFunc(func(r *http.Request) string {
		return r.Header.Get("X-Api-Key")
	}))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	call := func(key string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Api-Key", key)
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	call("a")
	call("a")
	if code := call("a"); code != http.StatusTooManyRequests {
		t.Fatalf("third call for a = %d", code)
	}
	if code := call("b"); code != http.StatusOK {
		t.Fatalf("first call for b = %d", code)
	}
}

func TestRateLimitOptions(t *testing.T) {
	limiter := middlewareLimiter(t)
	var skipped, rejected, forwarded bool

	handler := RateLimit(limiter,
		WithSkip(func(r *http.Request) bool {
			skipped = r.URL.Path == "/health"
			return skipped
		}),
		WithRejectHandler(func(w http.ResponseWriter, _ *http.Request, res Result) {
			rejected = true
			w.WriteHeader(http.StatusTeapot)
		}),
		WithRateLimitHeaders(false),
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = true
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK || !skipped || !forwarded {
		t.Fatalf("skip: code=%d skipped=%v forwarded=%v", rec.Code, skipped, forwarded)
	}
	if rec.Header().Get("RateLimit-Limit") != "" {
		t.Fatal("headers not disabled")
	}

	forwarded = false
	for i := 0; i < 3; i++ {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api", nil))
	}
	if !rejected || rec.Code != http.StatusTeapot {
		t.Fatalf("custom reject: rejected=%v code=%d", rejected, rec.Code)
	}
}

func TestRateLimitCostFunc(t *testing.T) {
	limiter := middlewareLimiter(t) // capacity 2
	handler := RateLimit(limiter, WithCostFunc(func(*http.Request) float64 { return 2 }))(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("first status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", rec.Code)
	}
}

func TestRateLimitStoreFailure(t *testing.T) {
	store := errorStore{err: errors.New("store down")}
	limiter, err := New(store, Config{Capacity: 1, RefillRate: 1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Fail closed by default.
	handler := RateLimit(limiter)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("fail-closed status = %d, want 503", rec.Code)
	}

	// Fail open lets the request through.
	handler = RateLimit(limiter, WithFailOpen(true))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("fail-open status = %d, want 204", rec.Code)
	}
}

func TestRateLimitCustomErrorHandler(t *testing.T) {
	store := errorStore{err: errors.New("store down")}
	limiter, _ := New(store, Config{Capacity: 1, RefillRate: 1})
	called := false
	handler := RateLimit(limiter, WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, _ error) {
		called = true
		w.WriteHeader(http.StatusBadGateway)
	}))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !called || rec.Code != http.StatusBadGateway {
		t.Fatalf("custom error handler: called=%v code=%d", called, rec.Code)
	}
}

func TestKeyFunctions(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/a/b", nil)
	req.RemoteAddr = "10.0.0.1:9999"
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.1")
	req.Header.Set("X-Tenant", "acme")

	if got := KeyByIP(req); got != "10.0.0.1" {
		t.Fatalf("KeyByIP = %q", got)
	}
	if got := KeyByForwardedFor(req); got != "203.0.113.7" {
		t.Fatalf("KeyByForwardedFor = %q", got)
	}
	if got := KeyByHeader("X-Tenant")(req); got != "acme" {
		t.Fatalf("KeyByHeader = %q", got)
	}
	if got := KeyByPath(req); got != "/a/b" {
		t.Fatalf("KeyByPath = %q", got)
	}
	if got := KeyByMethodPath(req); got != "GET /a/b" {
		t.Fatalf("KeyByMethodPath = %q", got)
	}
	if got := CompositeKey(KeyByIP, KeyByPath)(req); got != "10.0.0.1|/a/b" {
		t.Fatalf("CompositeKey = %q", got)
	}
}

func TestWriteRateLimitHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteRateLimitHeaders(rec, Result{Limit: 10.9, Remaining: 3.2, ResetAfter: 1500 * time.Millisecond})
	h := rec.Header()
	if h.Get("RateLimit-Limit") != "10" || h.Get("RateLimit-Remaining") != "3" || h.Get("RateLimit-Reset") != "2" {
		t.Fatalf("headers = %v", h)
	}

	rec = httptest.NewRecorder()
	WriteRateLimitHeaders(rec, Result{Limit: 10, Remaining: -1})
	if got := rec.Header().Get("RateLimit-Remaining"); got != "0" {
		t.Fatalf("negative remaining header = %q", got)
	}
}

func TestRateLimitInvalidCostFallsBackToOne(t *testing.T) {
	limiter := middlewareLimiter(t)
	handler := RateLimit(limiter, WithCostFunc(func(*http.Request) float64 { return -3 }))(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}
