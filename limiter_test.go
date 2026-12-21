package tokenbucket

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newTestLimiter(t *testing.T, cfg Config, opts ...Option) (*Limiter, *MemoryStore) {
	t.Helper()
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	t.Cleanup(func() { store.Close() })
	limiter, err := New(store, cfg, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return limiter, store
}

func TestLimiterAllowAndDeny(t *testing.T) {
	limiter, _ := newTestLimiter(t, Config{Capacity: 5, RefillRate: 0})
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		res, err := limiter.Allow(ctx, "user:1")
		if err != nil || !res.Allowed {
			t.Fatalf("request %d: %+v, %v", i, res, err)
		}
	}
	res, err := limiter.Allow(ctx, "user:1")
	if err != nil {
		t.Fatalf("Allow: %v", err)
	}
	if res.Allowed || res.Remaining != 0 {
		t.Fatalf("6th request = %+v, want denied", res)
	}
	// Another key owns a separate bucket.
	if res, _ := limiter.Allow(ctx, "user:2"); !res.Allowed {
		t.Fatal("independent key denied")
	}
}

func TestLimiterCost(t *testing.T) {
	limiter, _ := newTestLimiter(t, Config{Capacity: 10, RefillRate: 0})
	ctx := context.Background()

	res, err := limiter.Consume(ctx, "k", 4)
	if err != nil || !res.Allowed || res.Remaining != 6 {
		t.Fatalf("cost 4 = %+v, %v", res, err)
	}
	res, _ = limiter.Consume(ctx, "k", 7)
	if res.Allowed {
		t.Fatalf("cost 7 with 6 left allowed: %+v", res)
	}
	if _, err := limiter.Consume(ctx, "k", 0); !errors.Is(err, ErrInvalidCost) {
		t.Fatalf("zero cost error = %v", err)
	}
	if _, err := limiter.Consume(ctx, "k", -1); !errors.Is(err, ErrInvalidCost) {
		t.Fatalf("negative cost error = %v", err)
	}
}

func TestLimiterPeekAndReset(t *testing.T) {
	limiter, _ := newTestLimiter(t, Config{Capacity: 2, RefillRate: 0})
	ctx := context.Background()

	peek, err := limiter.Peek(ctx, "k")
	if err != nil {
		t.Fatalf("Peek: %v", err)
	}
	if !peek.Allowed || peek.Remaining != 1 {
		t.Fatalf("peek on fresh bucket = %+v", peek)
	}

	_, _ = limiter.Allow(ctx, "k")
	_, _ = limiter.Allow(ctx, "k")
	if peek, _ = limiter.Peek(ctx, "k"); peek.Allowed {
		t.Fatalf("peek on exhausted bucket = %+v", peek)
	}

	if err := limiter.Reset(ctx, "k"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if res, _ := limiter.Allow(ctx, "k"); !res.Allowed {
		t.Fatal("bucket not reset")
	}
}

func TestLimiterPrefixIsolation(t *testing.T) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	cfg := Config{Capacity: 1, RefillRate: 0}
	a, _ := New(store, cfg, WithPrefix("a/"))
	b, _ := New(store, cfg, WithPrefix("b/"))
	ctx := context.Background()

	if res, _ := a.Allow(ctx, "k"); !res.Allowed {
		t.Fatal("a denied")
	}
	if res, _ := a.Allow(ctx, "k"); res.Allowed {
		t.Fatal("a allowed twice")
	}
	if res, _ := b.Allow(ctx, "k"); !res.Allowed {
		t.Fatal("b affected by a")
	}
}

func TestLimiterOnDecision(t *testing.T) {
	var calls int32
	limiter, _ := newTestLimiter(t, Config{Capacity: 1, RefillRate: 0},
		WithOnDecision(func(string, Result) { atomic.AddInt32(&calls, 1) }))
	ctx := context.Background()
	_, _ = limiter.Allow(ctx, "k")
	_, _ = limiter.Allow(ctx, "k") // denied but still a decision
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("onDecision calls = %d, want 2", got)
	}
}

func TestLimiterConcurrentExactlyCapacityAllowed(t *testing.T) {
	const capacity = 50
	const workers = 200
	limiter, _ := newTestLimiter(t, Config{Capacity: capacity, RefillRate: 0},
		WithMaxRetries(10000))

	var allowed, denied, failures int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := limiter.Allow(context.Background(), "shared")
			switch {
			case err != nil:
				atomic.AddInt32(&failures, 1)
			case res.Allowed:
				atomic.AddInt32(&allowed, 1)
			default:
				atomic.AddInt32(&denied, 1)
			}
		}()
	}
	wg.Wait()

	if failures != 0 {
		t.Fatalf("failures = %d", failures)
	}
	if allowed != capacity {
		t.Fatalf("allowed = %d, want exactly %d", allowed, capacity)
	}
	if denied != workers-capacity {
		t.Fatalf("denied = %d, want %d", denied, workers-capacity)
	}
}

// flakyStore exposes only the Store interface (no Mutator fast path) and
// loses the first N compare-and-swaps.
type flakyStore struct {
	inner *MemoryStore
	fails int32
}

func (f *flakyStore) Load(ctx context.Context, key string) (State, bool, error) {
	return f.inner.Load(ctx, key)
}

func (f *flakyStore) CompareAndSwap(ctx context.Context, key string, old State, oldOK bool, next State, ttl time.Duration) (bool, error) {
	if atomic.AddInt32(&f.fails, -1) >= 0 {
		return false, nil
	}
	return f.inner.CompareAndSwap(ctx, key, old, oldOK, next, ttl)
}

func (f *flakyStore) Delete(ctx context.Context, key string) error {
	return f.inner.Delete(ctx, key)
}

func TestLimiterContention(t *testing.T) {
	base := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer base.Close()
	limiter, err := New(&flakyStore{inner: base, fails: 100},
		Config{Capacity: 10, RefillRate: 1}, WithMaxRetries(3))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := limiter.Allow(context.Background(), "k"); !errors.Is(err, ErrContention) {
		t.Fatalf("err = %v, want ErrContention", err)
	}
}

// errorStore always fails.
type errorStore struct{ err error }

func (e errorStore) Load(context.Context, string) (State, bool, error) { return State{}, false, e.err }
func (e errorStore) CompareAndSwap(context.Context, string, State, bool, State, time.Duration) (bool, error) {
	return false, e.err
}
func (e errorStore) Delete(context.Context, string) error { return e.err }

func TestLimiterStoreError(t *testing.T) {
	boom := errors.New("boom")
	limiter, err := New(errorStore{err: boom}, Config{Capacity: 1, RefillRate: 1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := limiter.Allow(context.Background(), "k"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrap of boom", err)
	}
	if _, err := limiter.Peek(context.Background(), "k"); !errors.Is(err, boom) {
		t.Fatalf("peek err = %v", err)
	}
}

func TestLimiterContextCancelled(t *testing.T) {
	limiter, _ := newTestLimiter(t, Config{Capacity: 1, RefillRate: 1})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := limiter.Allow(ctx, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestNewLimiterErrors(t *testing.T) {
	if _, err := New(nil, Config{Capacity: 1}); !errors.Is(err, ErrNilStore) {
		t.Fatalf("nil store err = %v", err)
	}
	if _, err := New(NewMemoryStore(), Config{Capacity: -1}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("bad config err = %v", err)
	}
}

func TestLimiterAccessors(t *testing.T) {
	limiter, _ := newTestLimiter(t, Config{Capacity: 3, RefillRate: 2},
		WithAlgorithm(GCRA{}), WithTTL(time.Minute), WithPrefix("p/"))
	if limiter.Algorithm().Name() != "gcra" {
		t.Fatalf("algorithm = %s", limiter.Algorithm().Name())
	}
	if limiter.TTL() != time.Minute {
		t.Fatalf("ttl = %v", limiter.TTL())
	}
	if limiter.Config().Capacity != 3 {
		t.Fatalf("config = %+v", limiter.Config())
	}
}

func TestLimiterWithClock(t *testing.T) {
	now := t0
	limiter, _ := newTestLimiter(t, Config{Capacity: 1, RefillRate: 1},
		WithClock(func() time.Time { return now }))
	ctx := context.Background()

	if res, _ := limiter.Allow(ctx, "k"); !res.Allowed {
		t.Fatal("first request denied")
	}
	if res, _ := limiter.Allow(ctx, "k"); res.Allowed {
		t.Fatal("second request allowed")
	}
	now = now.Add(time.Second)
	if res, _ := limiter.Allow(ctx, "k"); !res.Allowed {
		t.Fatal("request after refill denied")
	}
}

// casDeniedStore refuses compare-and-swap to prove the limiter uses the
// Mutator fast path when the store offers one.
type casDeniedStore struct {
	*MemoryStore
}

func (s casDeniedStore) CompareAndSwap(context.Context, string, State, bool, State, time.Duration) (bool, error) {
	return false, errors.New("CAS must not be used")
}

func TestLimiterUsesMutatorFastPath(t *testing.T) {
	base := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer base.Close()

	limiter, err := New(casDeniedStore{MemoryStore: base}, Config{Capacity: 2, RefillRate: 0})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	if res, err := limiter.Allow(ctx, "k"); err != nil || !res.Allowed {
		t.Fatalf("first = %+v, %v", res, err)
	}
	if res, err := limiter.Allow(ctx, "k"); err != nil || !res.Allowed {
		t.Fatalf("second = %+v, %v", res, err)
	}
	if res, err := limiter.Allow(ctx, "k"); err != nil || res.Allowed {
		t.Fatalf("third = %+v, %v", res, err)
	}
}
