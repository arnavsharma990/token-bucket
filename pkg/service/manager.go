// Package service is the domain layer behind the HTTP API: a manager of
// named, independently configured limiters sharing one store.
package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
	"github.com/arnavsharma990/token-bucket/pkg/metrics"
)

// Errors returned by the manager.
var (
	// ErrLimiterNotFound reports an unknown limiter name.
	ErrLimiterNotFound = errors.New("service: limiter not found")
	// ErrInvalidLimiter reports a malformed limiter configuration.
	ErrInvalidLimiter = errors.New("service: invalid limiter")
)

// namePattern keeps limiter names safe for store key prefixes and URLs.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_-]{0,63}$`)

// LimiterConfig is the user-facing configuration of a named limiter.
type LimiterConfig struct {
	Name       string  `json:"name"`
	Algorithm  string  `json:"algorithm"`
	Capacity   float64 `json:"capacity"`
	RefillRate float64 `json:"refillRate"`
	WindowMS   int64   `json:"windowMs"`
	TTLMS      int64   `json:"ttlMs"`
}

// validate converts the view into library types.
func (c LimiterConfig) validate() (tokenbucket.Config, tokenbucket.Algorithm, error) {
	if !namePattern.MatchString(c.Name) {
		return tokenbucket.Config{}, nil, fmt.Errorf("%w: name must match %s", ErrInvalidLimiter, namePattern)
	}
	algo, ok := tokenbucket.AlgorithmByName(c.Algorithm)
	if !ok {
		return tokenbucket.Config{}, nil, fmt.Errorf("%w: unknown algorithm %q", ErrInvalidLimiter, c.Algorithm)
	}
	cfg := tokenbucket.Config{
		Capacity:   c.Capacity,
		RefillRate: c.RefillRate,
		Window:     time.Duration(c.WindowMS) * time.Millisecond,
	}
	if err := cfg.Validate(); err != nil {
		return tokenbucket.Config{}, nil, fmt.Errorf("%w: %v", ErrInvalidLimiter, err)
	}
	if c.TTLMS < 0 {
		return tokenbucket.Config{}, nil, fmt.Errorf("%w: ttlMs must be non-negative", ErrInvalidLimiter)
	}
	return cfg, algo, nil
}

// LimiterInfo is the JSON view of a managed limiter.
type LimiterInfo struct {
	LimiterConfig
	CreatedAt time.Time `json:"createdAt"`
	Requests  uint64    `json:"requests"`
	Allowed   uint64    `json:"allowed"`
	Denied    uint64    `json:"denied"`
	Errors    uint64    `json:"errors"`
	Buckets   int       `json:"buckets"`
}

// CheckResult is the outcome of a check or peek.
type CheckResult struct {
	Limiter      string  `json:"limiter"`
	Key          string  `json:"key"`
	Algorithm    string  `json:"algorithm"`
	Allowed      bool    `json:"allowed"`
	Remaining    float64 `json:"remaining"`
	Limit        float64 `json:"limit"`
	Cost         float64 `json:"cost"`
	RetryAfterMS int64   `json:"retryAfterMs"`
	ResetAfterMS int64   `json:"resetAfterMs"`
}

// BucketView is one live bucket of a limiter.
type BucketView struct {
	Key       string    `json:"key"`
	Level     float64   `json:"level"`
	Count     float64   `json:"count"`
	PrevCount float64   `json:"prevCount"`
	UpdatedAt time.Time `json:"updatedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// ManagerStats aggregates all limiters.
type ManagerStats struct {
	Limiters   int      `json:"limiters"`
	Buckets    int      `json:"buckets"`
	Requests   uint64   `json:"requests"`
	Allowed    uint64   `json:"allowed"`
	Denied     uint64   `json:"denied"`
	Errors     uint64   `json:"errors"`
	Algorithms []string `json:"algorithms"`
}

// counters are per-limiter totals.
type counters struct {
	requests atomic.Uint64
	allowed  atomic.Uint64
	denied   atomic.Uint64
	errors   atomic.Uint64
}

// entry is one managed limiter.
type entry struct {
	cfg       LimiterConfig
	limiter   *tokenbucket.Limiter
	createdAt time.Time
	counts    *counters
}

// Manager owns named limiters on top of one shared store.
type Manager struct {
	mu      sync.RWMutex
	store   *tokenbucket.MemoryStore
	entries map[string]*entry
	metrics *metrics.Registry

	requests *metrics.Counter
	allowed  *metrics.Counter
	denied   *metrics.Counter
	errors   *metrics.Counter
	gauges   *metrics.Gauge
}

// NewManager returns an empty manager backed by store.
func NewManager(store *tokenbucket.MemoryStore, registry *metrics.Registry) *Manager {
	m := &Manager{store: store, entries: make(map[string]*entry), metrics: registry}
	if registry != nil {
		m.requests = registry.Counter("ratelimit_requests_total", "Limiter checks")
		m.allowed = registry.Counter("ratelimit_allowed_total", "Requests allowed")
		m.denied = registry.Counter("ratelimit_denied_total", "Requests denied")
		m.errors = registry.Counter("ratelimit_errors_total", "Limiter errors")
		m.gauges = registry.Gauge("ratelimit_buckets", "Live buckets across all limiters")
	}
	return m
}

// Upsert creates or reconfigures a named limiter. Existing buckets for the
// limiter are dropped so the new configuration starts clean; lifetime
// counters are preserved.
func (m *Manager) Upsert(cfg LimiterConfig) (LimiterInfo, error) {
	ringCfg, algo, err := cfg.validate()
	if err != nil {
		return LimiterInfo{}, err
	}
	ttl := time.Duration(cfg.TTLMS) * time.Millisecond
	opts := []tokenbucket.Option{
		tokenbucket.WithAlgorithm(algo),
		tokenbucket.WithPrefix(cfg.Name + "/"),
	}
	if ttl > 0 {
		opts = append(opts, tokenbucket.WithTTL(ttl))
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Drop old buckets for this name so stale state never outlives a
	// config change.
	prefix := cfg.Name + "/"
	for _, bucket := range m.store.Entries() {
		if len(bucket.Key) >= len(prefix) && bucket.Key[:len(prefix)] == prefix {
			_ = m.store.Delete(context.Background(), bucket.Key)
		}
	}

	limiter, err := tokenbucket.New(m.store, ringCfg, opts...)
	if err != nil {
		return LimiterInfo{}, fmt.Errorf("%w: %v", ErrInvalidLimiter, err)
	}

	counts := &counters{}
	createdAt := time.Now()
	if old, ok := m.entries[cfg.Name]; ok {
		counts.requests.Store(old.counts.requests.Load())
		counts.allowed.Store(old.counts.allowed.Load())
		counts.denied.Store(old.counts.denied.Load())
		counts.errors.Store(old.counts.errors.Load())
		createdAt = old.createdAt
	}
	m.entries[cfg.Name] = &entry{cfg: cfg, limiter: limiter, createdAt: createdAt, counts: counts}
	m.syncGaugesLocked()
	return m.infoLocked(m.entries[cfg.Name]), nil
}

// Remove deletes a limiter and its buckets.
func (m *Manager) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.entries[name]; !ok {
		return fmt.Errorf("%w: %s", ErrLimiterNotFound, name)
	}
	delete(m.entries, name)
	for _, bucket := range m.store.Entries() {
		prefix := name + "/"
		if len(bucket.Key) >= len(prefix) && bucket.Key[:len(prefix)] == prefix {
			_ = m.store.Delete(context.Background(), bucket.Key)
		}
	}
	m.syncGaugesLocked()
	return nil
}

// List returns every limiter sorted by name.
func (m *Manager) List() []LimiterInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]LimiterInfo, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, m.infoLocked(e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns one limiter's info.
func (m *Manager) Get(name string) (LimiterInfo, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[name]
	if !ok {
		return LimiterInfo{}, false
	}
	return m.infoLocked(e), true
}

// limiter resolves a limiter by name.
func (m *Manager) limiter(name string) (*entry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrLimiterNotFound, name)
	}
	return e, nil
}

// Check consumes cost from key on the named limiter.
func (m *Manager) Check(ctx context.Context, name, key string, cost float64) (CheckResult, error) {
	e, err := m.limiter(name)
	if err != nil {
		return CheckResult{}, err
	}
	res, err := e.limiter.Consume(ctx, key, cost)
	e.counts.requests.Add(1)
	if m.requests != nil {
		m.requests.Inc()
	}
	if err != nil {
		e.counts.errors.Add(1)
		if m.errors != nil {
			m.errors.Inc()
		}
		return CheckResult{}, err
	}
	if res.Allowed {
		e.counts.allowed.Add(1)
		if m.allowed != nil {
			m.allowed.Inc()
		}
	} else {
		e.counts.denied.Add(1)
		if m.denied != nil {
			m.denied.Inc()
		}
	}
	return checkResult(name, key, e.cfg.Algorithm, res), nil
}

// Peek reports the decision a unit-cost check would make without consuming.
func (m *Manager) Peek(ctx context.Context, name, key string) (CheckResult, error) {
	e, err := m.limiter(name)
	if err != nil {
		return CheckResult{}, err
	}
	res, err := e.limiter.Peek(ctx, key)
	if err != nil {
		return CheckResult{}, err
	}
	return checkResult(name, key, e.cfg.Algorithm, res), nil
}

// Reset deletes one bucket of a limiter.
func (m *Manager) Reset(ctx context.Context, name, key string) error {
	e, err := m.limiter(name)
	if err != nil {
		return err
	}
	return e.limiter.Reset(ctx, key)
}

// Buckets lists the live buckets of a limiter, sorted by key.
func (m *Manager) Buckets(name string) ([]BucketView, error) {
	if _, err := m.limiter(name); err != nil {
		return nil, err
	}
	prefix := name + "/"
	out := make([]BucketView, 0)
	for _, bucket := range m.store.Entries() {
		if len(bucket.Key) < len(prefix) || bucket.Key[:len(prefix)] != prefix {
			continue
		}
		out = append(out, BucketView{
			Key:       bucket.Key[len(prefix):],
			Level:     bucket.State.Level,
			Count:     bucket.State.Count,
			PrevCount: bucket.State.PrevCount,
			UpdatedAt: bucket.State.UpdatedAt,
			ExpiresAt: bucket.ExpiresAt,
		})
	}
	return out, nil
}

// Stats aggregates counters and bucket counts.
func (m *Manager) Stats() ManagerStats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	m.syncGaugesLocked()
	stats := ManagerStats{Limiters: len(m.entries), Buckets: m.store.Len()}
	names := make([]string, 0, len(m.entries))
	for _, e := range m.entries {
		stats.Requests += e.counts.requests.Load()
		stats.Allowed += e.counts.allowed.Load()
		stats.Denied += e.counts.denied.Load()
		stats.Errors += e.counts.errors.Load()
		names = append(names, e.cfg.Algorithm)
	}
	sort.Strings(names)
	stats.Algorithms = names
	return stats
}

// infoLocked builds a LimiterInfo. Callers hold at least a read lock.
func (m *Manager) infoLocked(e *entry) LimiterInfo {
	info := LimiterInfo{
		LimiterConfig: e.cfg,
		CreatedAt:     e.createdAt,
		Requests:      e.counts.requests.Load(),
		Allowed:       e.counts.allowed.Load(),
		Denied:        e.counts.denied.Load(),
		Errors:        e.counts.errors.Load(),
	}
	prefix := e.cfg.Name + "/"
	for _, bucket := range m.store.Entries() {
		if len(bucket.Key) >= len(prefix) && bucket.Key[:len(prefix)] == prefix {
			info.Buckets++
		}
	}
	return info
}

// syncGaugesLocked refreshes aggregate gauges. Callers hold the write lock or
// a read lock with no mutations.
func (m *Manager) syncGaugesLocked() {
	if m.gauges != nil {
		m.gauges.Set(float64(m.store.Len()))
	}
}

// checkResult converts a library result into the API view.
func checkResult(name, key, algorithm string, res tokenbucket.Result) CheckResult {
	return CheckResult{
		Limiter:      name,
		Key:          key,
		Algorithm:    algorithm,
		Allowed:      res.Allowed,
		Remaining:    res.Remaining,
		Limit:        res.Limit,
		Cost:         res.Cost,
		RetryAfterMS: durationMS(res.RetryAfter),
		ResetAfterMS: durationMS(res.ResetAfter),
	}
}

// durationMS renders a duration as milliseconds, -1 for Never.
func durationMS(d time.Duration) int64 {
	if d == tokenbucket.Never {
		return -1
	}
	return d.Milliseconds()
}
