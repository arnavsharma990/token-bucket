package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
	"github.com/arnavsharma990/token-bucket/pkg/metrics"
	"github.com/arnavsharma990/token-bucket/pkg/service"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	store := tokenbucket.NewMemoryStore(tokenbucket.WithMemoryJanitorInterval(0))
	t.Cleanup(func() { store.Close() })
	registry := metrics.NewRegistry()
	manager := service.NewManager(store, registry)
	if _, err := manager.Upsert(service.LimiterConfig{
		Name: "api", Algorithm: "token-bucket", Capacity: 3, RefillRate: 0, TTLMS: 60000,
	}); err != nil {
		t.Fatalf("seed limiter: %v", err)
	}
	return New(Config{
		Manager:  manager,
		Registry: registry,
		Version:  "test",
		Commit:   "deadbeef",
		Started:  time.Now().Add(-time.Minute),
	})
}

func do(t *testing.T, srv *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func decodeInto(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
}

func TestHealthInfoAlgorithms(t *testing.T) {
	srv := newTestServer(t)

	rec := do(t, srv, http.MethodGet, "/api/v1/health", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("health: %d, request id %q", rec.Code, rec.Header().Get("X-Request-Id"))
	}
	var health map[string]any
	decodeInto(t, rec, &health)
	if health["status"] != "ok" || health["version"] != "test" {
		t.Fatalf("health = %v", health)
	}

	rec = do(t, srv, http.MethodGet, "/api/v1/info", nil)
	var info map[string]any
	decodeInto(t, rec, &info)
	if info["goVersion"] == "" || info["platform"] == "" {
		t.Fatalf("info = %v", info)
	}

	rec = do(t, srv, http.MethodGet, "/api/v1/algorithms", nil)
	var algos []struct {
		Name       string `json:"name"`
		UsesWindow bool   `json:"usesWindow"`
	}
	decodeInto(t, rec, &algos)
	if len(algos) != 5 {
		t.Fatalf("algorithms = %+v", algos)
	}
	foundWindow := false
	for _, a := range algos {
		if a.Name == "fixed-window" && a.UsesWindow {
			foundWindow = true
		}
	}
	if !foundWindow {
		t.Fatalf("fixed-window missing or not windowed: %+v", algos)
	}
}

func TestLimiterEndpoints(t *testing.T) {
	srv := newTestServer(t)

	rec := do(t, srv, http.MethodGet, "/api/v1/limiters", nil)
	var list []map[string]any
	decodeInto(t, rec, &list)
	if len(list) != 1 || list[0]["name"] != "api" {
		t.Fatalf("list = %v", list)
	}

	rec = do(t, srv, http.MethodPost, "/api/v1/limiters", map[string]any{
		"name": "web", "algorithm": "fixed-window", "capacity": 2, "windowMs": 1000,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	decodeInto(t, rec, &created)
	if created["name"] != "web" || created["algorithm"] != "fixed-window" {
		t.Fatalf("created = %v", created)
	}

	rec = do(t, srv, http.MethodGet, "/api/v1/limiters/web", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}
	rec = do(t, srv, http.MethodGet, "/api/v1/limiters/nope", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing get status = %d", rec.Code)
	}

	rec = do(t, srv, http.MethodPost, "/api/v1/limiters", map[string]any{"name": "bad!", "algorithm": "nope"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid create status = %d", rec.Code)
	}

	rec = do(t, srv, http.MethodDelete, "/api/v1/limiters/web", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rec.Code)
	}
	rec = do(t, srv, http.MethodDelete, "/api/v1/limiters/web", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete status = %d", rec.Code)
	}
}

func TestCheckPeekResetBuckets(t *testing.T) {
	srv := newTestServer(t)

	check := func() map[string]any {
		rec := do(t, srv, http.MethodPost, "/api/v1/limiters/api/check", map[string]any{"key": "user:1"})
		if rec.Code != http.StatusOK {
			t.Fatalf("check status = %d: %s", rec.Code, rec.Body.String())
		}
		var res map[string]any
		decodeInto(t, rec, &res)
		return res
	}

	for i := 0; i < 3; i++ {
		if res := check(); res["allowed"] != true {
			t.Fatalf("check %d = %v", i, res)
		}
	}
	if res := check(); res["allowed"] != false {
		t.Fatalf("4th check = %v", res)
	}

	rec := do(t, srv, http.MethodGet, "/api/v1/limiters/api/peek?key=user:1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("peek status = %d", rec.Code)
	}
	var peek map[string]any
	decodeInto(t, rec, &peek)
	if peek["allowed"] != false {
		t.Fatalf("peek = %v", peek)
	}

	rec = do(t, srv, http.MethodGet, "/api/v1/limiters/api/buckets", nil)
	var buckets []map[string]any
	decodeInto(t, rec, &buckets)
	if len(buckets) != 1 || buckets[0]["key"] != "user:1" {
		t.Fatalf("buckets = %v", buckets)
	}

	rec = do(t, srv, http.MethodPost, "/api/v1/limiters/api/reset", map[string]any{"key": "user:1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("reset status = %d", rec.Code)
	}
	if res := check(); res["allowed"] != true {
		t.Fatalf("after reset = %v", res)
	}

	rec = do(t, srv, http.MethodPost, "/api/v1/limiters/nope/check", map[string]any{"key": "k"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("check on missing limiter = %d", rec.Code)
	}
	rec = do(t, srv, http.MethodPost, "/api/v1/limiters/api/check", map[string]any{"key": "k", "cost": -1})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative cost = %d", rec.Code)
	}
	rec = do(t, srv, http.MethodPost, "/api/v1/limiters/api/check", "not json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body = %d", rec.Code)
	}
}

func TestStats(t *testing.T) {
	srv := newTestServer(t)
	do(t, srv, http.MethodPost, "/api/v1/limiters/api/check", map[string]any{"key": "k"})

	rec := do(t, srv, http.MethodGet, "/api/v1/stats", nil)
	var stats map[string]any
	decodeInto(t, rec, &stats)
	if stats["limiters"].(float64) != 1 || stats["requests"].(float64) != 1 {
		t.Fatalf("stats = %v", stats)
	}
}

func TestSimulateEndpoint(t *testing.T) {
	srv := newTestServer(t)

	rec := do(t, srv, http.MethodGet, "/api/v1/simulate", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("default simulate status = %d: %s", rec.Code, rec.Body.String())
	}
	var sim struct {
		Config map[string]any `json:"config"`
		Steps  []struct {
			Allowed   bool    `json:"allowed"`
			Remaining float64 `json:"remaining"`
		} `json:"steps"`
		Summary struct {
			Allowed int `json:"allowed"`
			Denied  int `json:"denied"`
		} `json:"summary"`
	}
	decodeInto(t, rec, &sim)
	if len(sim.Steps) != 40 || sim.Summary.Allowed+sim.Summary.Denied != 40 {
		t.Fatalf("sim = %+v", sim)
	}
	if sim.Config["algorithm"] != "token-bucket" {
		t.Fatalf("config = %v", sim.Config)
	}

	rec = do(t, srv, http.MethodGet, "/api/v1/simulate?algorithm=fixed-window&capacity=2&windowMs=1000&requests=5&intervalMs=0", nil)
	decodeInto(t, rec, &sim)
	if sim.Summary.Allowed != 2 || sim.Summary.Denied != 3 {
		t.Fatalf("fixed window sim = %+v", sim.Summary)
	}

	rec = do(t, srv, http.MethodGet, "/api/v1/simulate?algorithm=nope", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown algorithm status = %d", rec.Code)
	}
	rec = do(t, srv, http.MethodGet, "/api/v1/simulate?capacity=0", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("zero capacity status = %d", rec.Code)
	}
	rec = do(t, srv, http.MethodGet, "/api/v1/simulate?requests=999999", nil)
	decodeInto(t, rec, &sim)
	if len(sim.Steps) != 5000 {
		t.Fatalf("steps not clamped: %d", len(sim.Steps))
	}
}

func TestMetrics(t *testing.T) {
	srv := newTestServer(t)
	do(t, srv, http.MethodPost, "/api/v1/limiters/api/check", map[string]any{"key": "k"})

	rec := do(t, srv, http.MethodGet, "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"ratelimit_requests_total 1", "ratelimit_allowed_total 1", "ratelimit_buckets 1"} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type = %q", ct)
	}
}

func TestMetricsWithoutRegistry(t *testing.T) {
	store := tokenbucket.NewMemoryStore(tokenbucket.WithMemoryJanitorInterval(0))
	defer store.Close()
	srv := New(Config{Manager: service.NewManager(store, nil)})
	rec := do(t, srv, http.MethodGet, "/metrics", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "no metrics registry") {
		t.Fatalf("metrics = %d %q", rec.Code, rec.Body.String())
	}
}

func TestDashboardServed(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, http.MethodGet, "/", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "token bucket") {
		t.Fatalf("dashboard: %d", rec.Code)
	}
	for _, asset := range []string{"/styles.css", "/app.js", "/favicon.svg"} {
		if rec := do(t, srv, http.MethodGet, asset, nil); rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", asset, rec.Code)
		}
	}
}

func TestUnknownAPIRoute(t *testing.T) {
	srv := newTestServer(t)
	rec := do(t, srv, http.MethodGet, "/api/v1/nope", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	var body map[string]any
	decodeInto(t, rec, &body)
	errObj, _ := body["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "not_found" {
		t.Fatalf("body = %v", body)
	}
}

func TestMethodNotAllowed(t *testing.T) {
	srv := newTestServer(t)
	if rec := do(t, srv, http.MethodPost, "/api/v1/health", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestCORSPreflight(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/limiters", nil)
	req.Header.Set("Origin", "https://example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("allow-origin = %q", got)
	}
}

func TestRequestIDPassthrough(t *testing.T) {
	srv := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Header.Set("X-Request-Id", "abc123")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-Id"); got != "abc123" {
		t.Fatalf("request id = %q", got)
	}
}

func TestRecoverer(t *testing.T) {
	srv := New(Config{Manager: service.NewManager(tokenbucket.NewMemoryStore(), nil)})
	panicky := srv.recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	panicky.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestLogging(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	store := tokenbucket.NewMemoryStore(tokenbucket.WithMemoryJanitorInterval(0))
	defer store.Close()
	srv := New(Config{Manager: service.NewManager(store, nil), Logger: logger})
	do(t, srv, http.MethodGet, "/api/v1/health", nil)
	if !strings.Contains(buf.String(), `"path":"/api/v1/health"`) || !strings.Contains(buf.String(), `"status":200`) {
		t.Fatalf("log = %s", buf.String())
	}
}
