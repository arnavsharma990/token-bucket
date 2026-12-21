// Package api exposes the limiter manager over HTTP: JSON endpoints for
// limiter administration, checks, bucket inspection and simulation,
// Prometheus metrics, and the embedded dashboard.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
	"github.com/arnavsharma990/token-bucket/pkg/metrics"
	"github.com/arnavsharma990/token-bucket/pkg/service"
	"github.com/arnavsharma990/token-bucket/web"
)

// Config wires a Server.
type Config struct {
	Manager  *service.Manager
	Registry *metrics.Registry
	Logger   *slog.Logger
	Version  string
	Commit   string
	Started  time.Time
}

// Server implements http.Handler for the API and dashboard.
type Server struct {
	manager  *service.Manager
	registry *metrics.Registry
	logger   *slog.Logger
	version  string
	commit   string
	started  time.Time
	handler  http.Handler
}

// New builds a Server with all routes registered.
func New(cfg Config) *Server {
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	if cfg.Started.IsZero() {
		cfg.Started = time.Now()
	}
	s := &Server{
		manager:  cfg.Manager,
		registry: cfg.Registry,
		logger:   cfg.Logger,
		version:  cfg.Version,
		commit:   cfg.Commit,
		started:  cfg.Started,
	}
	s.handler = s.routes()
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// Handler returns the wrapped handler.
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("GET /api/v1/info", s.handleInfo)
	mux.HandleFunc("GET /api/v1/algorithms", s.handleAlgorithms)

	mux.HandleFunc("GET /api/v1/limiters", s.handleListLimiters)
	mux.HandleFunc("POST /api/v1/limiters", s.handleUpsertLimiter)
	mux.HandleFunc("GET /api/v1/limiters/{name}", s.handleGetLimiter)
	mux.HandleFunc("DELETE /api/v1/limiters/{name}", s.handleRemoveLimiter)
	mux.HandleFunc("POST /api/v1/limiters/{name}/check", s.handleCheck)
	mux.HandleFunc("GET /api/v1/limiters/{name}/peek", s.handlePeek)
	mux.HandleFunc("POST /api/v1/limiters/{name}/reset", s.handleReset)
	mux.HandleFunc("GET /api/v1/limiters/{name}/buckets", s.handleBuckets)

	mux.HandleFunc("GET /api/v1/stats", s.handleStats)
	mux.HandleFunc("GET /api/v1/simulate", s.handleSimulate)
	mux.HandleFunc("GET /metrics", s.handleMetrics)

	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "unknown API endpoint")
	})

	assets, err := fs.Sub(web.Files, ".")
	if err != nil {
		panic(err) // embedded FS is always valid
	}
	mux.Handle("GET /", http.FileServer(http.FS(assets)))

	return s.recoverer(s.cors(s.requestID(s.logging(mux))))
}

/* -------------------------------------------------------------------------- */
/* Handlers                                                                    */
/* -------------------------------------------------------------------------- */

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.version,
		"commit":  s.commit,
		"uptime":  time.Since(s.started).Round(time.Second).String(),
		"mode":    "live",
	})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":       s.version,
		"commit":        s.commit,
		"goVersion":     runtime.Version(),
		"platform":      runtime.GOOS + "/" + runtime.GOARCH,
		"started":       s.started,
		"uptimeSeconds": time.Since(s.started).Seconds(),
	})
}

// AlgorithmInfo describes one algorithm for the dashboard.
type AlgorithmInfo struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	UsesWindow  bool   `json:"usesWindow"`
	UsesRate    bool   `json:"usesRate"`
}

var algorithmInfos = []AlgorithmInfo{
	{Name: "token-bucket", Title: "Token bucket", Description: "Burst up to capacity, then sustained refill. The classic general-purpose choice.", UsesRate: true},
	{Name: "leaky-bucket", Title: "Leaky bucket", Description: "Smooths traffic: requests queue and drain at a constant rate.", UsesRate: true},
	{Name: "fixed-window", Title: "Fixed window", Description: "Counts requests per tumbling window. Cheapest, but bursts can straddle boundaries.", UsesWindow: true},
	{Name: "sliding-window", Title: "Sliding window", Description: "Two weighted counters approximate a true sliding window with constant memory.", UsesWindow: true},
	{Name: "gcra", Title: "GCRA", Description: "Tracks the theoretical arrival time of the next request for the smoothest pacing.", UsesRate: true},
}

func (s *Server) handleAlgorithms(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, algorithmInfos)
}

func (s *Server) handleListLimiters(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.manager.List())
}

func (s *Server) handleUpsertLimiter(w http.ResponseWriter, r *http.Request) {
	var cfg service.LimiterConfig
	if err := decodeJSON(w, r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	info, err := s.manager.Upsert(cfg)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Server) handleGetLimiter(w http.ResponseWriter, r *http.Request) {
	info, ok := s.manager.Get(r.PathValue("name"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "limiter not found")
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleRemoveLimiter(w http.ResponseWriter, r *http.Request) {
	if err := s.manager.Remove(r.PathValue("name")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkRequest is the body of a check or reset call.
type checkRequest struct {
	Key  string  `json:"key"`
	Cost float64 `json:"cost"`
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	var req checkRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Cost == 0 {
		req.Cost = 1
	}
	res, err := s.manager.Check(r.Context(), r.PathValue("name"), req.Key, req.Cost)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePeek(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	res, err := s.manager.Peek(r.Context(), r.PathValue("name"), key)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	var req checkRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := s.manager.Reset(r.Context(), r.PathValue("name"), req.Key); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reset": true, "key": req.Key})
}

func (s *Server) handleBuckets(w http.ResponseWriter, r *http.Request) {
	buckets, err := s.manager.Buckets(r.PathValue("name"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, buckets)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.manager.Stats())
}

// simulateResponse is the payload behind the dashboard chart.
type simulateResponse struct {
	Config  simulateConfig               `json:"config"`
	Steps   []tokenbucket.SimulationStep `json:"steps"`
	Summary simulateSummary              `json:"summary"`
}

type simulateConfig struct {
	Algorithm  string  `json:"algorithm"`
	Capacity   float64 `json:"capacity"`
	RefillRate float64 `json:"refillRate"`
	WindowMS   int64   `json:"windowMs"`
	Requests   int     `json:"requests"`
	IntervalMS int64   `json:"intervalMs"`
	Cost       float64 `json:"cost"`
}

type simulateSummary struct {
	Allowed        int     `json:"allowed"`
	Denied         int     `json:"denied"`
	FinalRemaining float64 `json:"finalRemaining"`
	PeakRetryMS    int64   `json:"peakRetryMs"`
}

func (s *Server) handleSimulate(w http.ResponseWriter, r *http.Request) {
	algorithmName := r.URL.Query().Get("algorithm")
	algo, ok := tokenbucket.AlgorithmByName(algorithmName)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "unknown algorithm")
		return
	}
	capacity := floatParam(r, "capacity", 10)
	refill := floatParam(r, "refillRate", 1)
	windowMS := intParam(r, "windowMs", 1000)
	requests := intParam(r, "requests", 40)
	intervalMS := intParam(r, "intervalMs", 100)
	cost := floatParam(r, "cost", 1)

	cfg := tokenbucket.Config{
		Capacity:   math.Min(capacity, 1e9),
		RefillRate: math.Min(refill, 1e9),
		Window:     time.Duration(clampInt(windowMS, 0, 86_400_000)) * time.Millisecond,
	}
	if err := cfg.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	requests = clampInt(requests, 1, 5000)
	intervalMS = clampInt(intervalMS, 0, 60_000)
	if !(cost > 0) || math.IsInf(cost, 0) {
		cost = 1
	}

	steps := tokenbucket.Simulate(cfg, algo, requests, time.Duration(intervalMS)*time.Millisecond, cost, time.Now())
	summary := simulateSummary{Allowed: 0, Denied: 0}
	for _, step := range steps {
		if step.Allowed {
			summary.Allowed++
		} else {
			summary.Denied++
		}
		summary.FinalRemaining = step.Remaining
		if step.RetryAfterMs > summary.PeakRetryMS {
			summary.PeakRetryMS = step.RetryAfterMs
		}
	}
	writeJSON(w, http.StatusOK, simulateResponse{
		Config: simulateConfig{
			Algorithm: algo.Name(), Capacity: cfg.Capacity, RefillRate: cfg.RefillRate,
			WindowMS: cfg.Window.Milliseconds(), Requests: requests, IntervalMS: int64(intervalMS), Cost: cost,
		},
		Steps:   steps,
		Summary: summary,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	if s.registry == nil {
		fmt.Fprintln(w, "# no metrics registry configured")
		return
	}
	// Refresh derived gauges (bucket count) so a scrape sees live values.
	_ = s.manager.Stats()
	s.registry.WritePrometheus(w)
}

/* -------------------------------------------------------------------------- */
/* Middleware                                                                  */
/* -------------------------------------------------------------------------- */

type ctxKey int

const requestIDKey ctxKey = iota

func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			var buf [8]byte
			if _, err := rand.Read(buf[:]); err == nil {
				id = hex.EncodeToString(buf[:])
			} else {
				id = strconv.FormatInt(time.Now().UnixNano(), 36)
			}
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, id)))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	n, err := sr.ResponseWriter.Write(b)
	sr.bytes += n
	return n, err
}

func (s *Server) logging(next http.Handler) http.Handler {
	if s.logger == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		id, _ := r.Context().Value(requestIDKey).(string)
		s.logger.Info("http",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status),
			slog.Int("bytes", rec.bytes),
			slog.Duration("duration", time.Since(start)),
			slog.String("request_id", id),
		)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Content-Type, X-Request-Id")
		h.Set("Access-Control-Max-Age", "600")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if s.logger != nil {
					s.logger.Error("panic", slog.Any("panic", rec), slog.String("path", r.URL.Path))
				}
				writeError(w, http.StatusInternalServerError, "internal", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

/* -------------------------------------------------------------------------- */
/* Helpers                                                                     */
/* -------------------------------------------------------------------------- */

const maxBodyBytes = 1 << 20

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var body errorBody
	body.Error.Code = code
	body.Error.Message = message
	writeJSON(w, status, body)
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrLimiterNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, service.ErrInvalidLimiter), errors.Is(err, tokenbucket.ErrInvalidCost),
		errors.Is(err, tokenbucket.ErrInvalidConfig):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, tokenbucket.ErrContention):
		writeError(w, http.StatusServiceUnavailable, "contention", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

func intParam(r *http.Request, name string, def int) int {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

func floatParam(r *http.Request, name string, def float64) float64 {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) {
		return def
	}
	return v
}

func clampInt(v, lo, hi int) int { return min(max(v, lo), hi) }
