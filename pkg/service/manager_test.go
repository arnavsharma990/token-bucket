package service

import (
	"context"
	"errors"
	"testing"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
	"github.com/arnavsharma990/token-bucket/pkg/metrics"
)

func newTestManager(t *testing.T) (*Manager, *tokenbucket.MemoryStore) {
	t.Helper()
	store := tokenbucket.NewMemoryStore(tokenbucket.WithMemoryJanitorInterval(0))
	t.Cleanup(func() { store.Close() })
	return NewManager(store, metrics.NewRegistry()), store
}

func validConfig(name string) LimiterConfig {
	return LimiterConfig{
		Name:       name,
		Algorithm:  "token-bucket",
		Capacity:   5,
		RefillRate: 0,
		WindowMS:   1000,
		TTLMS:      60000,
	}
}

func TestUpsertAndGet(t *testing.T) {
	m, _ := newTestManager(t)

	info, err := m.Upsert(validConfig("api"))
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if info.Name != "api" || info.Capacity != 5 || info.CreatedAt.IsZero() {
		t.Fatalf("info = %+v", info)
	}

	got, ok := m.Get("api")
	if !ok || got.Name != "api" {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
	if _, ok := m.Get("missing"); ok {
		t.Fatal("missing limiter found")
	}

	list := m.List()
	if len(list) != 1 || list[0].Name != "api" {
		t.Fatalf("List = %+v", list)
	}
}

func TestUpsertValidation(t *testing.T) {
	m, _ := newTestManager(t)

	cases := []LimiterConfig{
		{Name: "", Algorithm: "token-bucket", Capacity: 1},
		{Name: "bad name!", Algorithm: "token-bucket", Capacity: 1},
		{Name: "ok", Algorithm: "nope", Capacity: 1},
		{Name: "ok", Algorithm: "token-bucket", Capacity: 0},
		{Name: "ok", Algorithm: "token-bucket", Capacity: 1, RefillRate: -1},
		{Name: "ok", Algorithm: "token-bucket", Capacity: 1, TTLMS: -5},
	}
	for _, cfg := range cases {
		if _, err := m.Upsert(cfg); !errors.Is(err, ErrInvalidLimiter) {
			t.Fatalf("Upsert(%+v) = %v, want ErrInvalidLimiter", cfg, err)
		}
	}
}

func TestCheckAllowedDeniedCounters(t *testing.T) {
	m, _ := newTestManager(t)
	if _, err := m.Upsert(validConfig("api")); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		res, err := m.Check(ctx, "api", "user:1", 1)
		if err != nil || !res.Allowed {
			t.Fatalf("check %d = %+v, %v", i, res, err)
		}
	}
	res, err := m.Check(ctx, "api", "user:1", 1)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if res.Allowed || res.RetryAfterMS != -1 {
		t.Fatalf("6th check = %+v (want denied with retryAfterMs -1 = never)", res)
	}

	info, _ := m.Get("api")
	if info.Requests != 6 || info.Allowed != 5 || info.Denied != 1 {
		t.Fatalf("counters = %+v", info)
	}

	if _, err := m.Check(ctx, "missing", "k", 1); !errors.Is(err, ErrLimiterNotFound) {
		t.Fatalf("missing limiter err = %v", err)
	}
	if _, err := m.Check(ctx, "api", "k", 0); !errors.Is(err, tokenbucket.ErrInvalidCost) {
		t.Fatalf("zero cost err = %v", err)
	}
}

func TestPeekDoesNotConsume(t *testing.T) {
	m, _ := newTestManager(t)
	_, _ = m.Upsert(validConfig("api"))
	ctx := context.Background()

	peek, err := m.Peek(ctx, "api", "k")
	if err != nil {
		t.Fatalf("Peek: %v", err)
	}
	if !peek.Allowed {
		t.Fatalf("peek = %+v", peek)
	}
	if res, _ := m.Check(ctx, "api", "k", 1); !res.Allowed {
		t.Fatal("peek consumed capacity")
	}
	info, _ := m.Get("api")
	if info.Requests != 1 {
		t.Fatalf("peek counted as request: %+v", info)
	}
}

func TestResetClearsBucket(t *testing.T) {
	m, _ := newTestManager(t)
	_, _ = m.Upsert(validConfig("api"))
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		_, _ = m.Check(ctx, "api", "k", 1)
	}
	if res, _ := m.Check(ctx, "api", "k", 1); res.Allowed {
		t.Fatal("bucket not exhausted")
	}
	if err := m.Reset(ctx, "api", "k"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if res, _ := m.Check(ctx, "api", "k", 1); !res.Allowed {
		t.Fatal("bucket not reset")
	}
	if err := m.Reset(ctx, "missing", "k"); !errors.Is(err, ErrLimiterNotFound) {
		t.Fatalf("reset missing = %v", err)
	}
}

func TestBucketsAreNamespaced(t *testing.T) {
	m, _ := newTestManager(t)
	_, _ = m.Upsert(validConfig("a"))
	_, _ = m.Upsert(validConfig("b"))
	ctx := context.Background()

	_, _ = m.Check(ctx, "a", "x", 1)
	_, _ = m.Check(ctx, "a", "y", 1)
	_, _ = m.Check(ctx, "b", "x", 1)

	buckets, err := m.Buckets("a")
	if err != nil {
		t.Fatalf("Buckets: %v", err)
	}
	if len(buckets) != 2 || buckets[0].Key != "x" || buckets[1].Key != "y" {
		t.Fatalf("buckets = %+v", buckets)
	}
	if buckets[0].Level != 4 {
		t.Fatalf("level = %v, want 4", buckets[0].Level)
	}
	if _, err := m.Buckets("missing"); !errors.Is(err, ErrLimiterNotFound) {
		t.Fatalf("missing buckets = %v", err)
	}
}

func TestUpsertReplacesConfigAndClearsBuckets(t *testing.T) {
	m, _ := newTestManager(t)
	ctx := context.Background()
	_, _ = m.Upsert(validConfig("api"))
	_, _ = m.Check(ctx, "api", "k", 1)

	info, _ := m.Get("api")
	cfg := validConfig("api")
	cfg.Capacity = 50
	updated, err := m.Upsert(cfg)
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if updated.Capacity != 50 {
		t.Fatalf("capacity = %v", updated.Capacity)
	}
	if updated.Requests != info.Requests {
		t.Fatalf("counters not preserved: %d vs %d", updated.Requests, info.Requests)
	}
	if updated.Buckets != 0 {
		t.Fatalf("buckets not cleared: %d", updated.Buckets)
	}
	if !updated.CreatedAt.Equal(info.CreatedAt) {
		t.Fatalf("createdAt changed: %v vs %v", updated.CreatedAt, info.CreatedAt)
	}
}

func TestRemoveLimiter(t *testing.T) {
	m, store := newTestManager(t)
	_, _ = m.Upsert(validConfig("api"))
	ctx := context.Background()
	_, _ = m.Check(ctx, "api", "k", 1)

	if err := m.Remove("api"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("buckets left behind: %d", store.Len())
	}
	if err := m.Remove("api"); !errors.Is(err, ErrLimiterNotFound) {
		t.Fatalf("second remove = %v", err)
	}
}

func TestStats(t *testing.T) {
	m, _ := newTestManager(t)
	_, _ = m.Upsert(validConfig("a"))
	_, _ = m.Upsert(validConfig("b"))
	ctx := context.Background()
	_, _ = m.Check(ctx, "a", "k", 1)
	_, _ = m.Check(ctx, "a", "k", 1)
	_, _ = m.Check(ctx, "b", "k", 1)

	stats := m.Stats()
	if stats.Limiters != 2 || stats.Buckets != 2 || stats.Requests != 3 || stats.Allowed != 3 {
		t.Fatalf("stats = %+v", stats)
	}
	if len(stats.Algorithms) != 2 {
		t.Fatalf("algorithms = %v", stats.Algorithms)
	}
}

func TestUpsertOtherAlgorithms(t *testing.T) {
	m, _ := newTestManager(t)
	ctx := context.Background()

	cfg := LimiterConfig{Name: "win", Algorithm: "fixed-window", Capacity: 2, WindowMS: 1000}
	if _, err := m.Upsert(cfg); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if res, _ := m.Check(ctx, "win", "k", 1); !res.Allowed {
		t.Fatalf("first = %+v", res)
	}
	if res, _ := m.Check(ctx, "win", "k", 1); !res.Allowed {
		t.Fatalf("second = %+v", res)
	}
	if res, _ := m.Check(ctx, "win", "k", 1); res.Allowed {
		t.Fatalf("third = %+v, want denied", res)
	}
}

func TestCheckWithTTLExpiry(t *testing.T) {
	m, _ := newTestManager(t)
	cfg := validConfig("ttl")
	cfg.Capacity = 1
	cfg.TTLMS = 1
	_, _ = m.Upsert(cfg)
	ctx := context.Background()

	if res, _ := m.Check(ctx, "ttl", "k", 1); !res.Allowed {
		t.Fatal("first denied")
	}
	if res, _ := m.Check(ctx, "ttl", "k", 1); res.Allowed {
		t.Fatal("second allowed")
	}
	time.Sleep(10 * time.Millisecond)
	if res, _ := m.Check(ctx, "ttl", "k", 1); !res.Allowed {
		t.Fatal("request after TTL expiry denied")
	}
}
