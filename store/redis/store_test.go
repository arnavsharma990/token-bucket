package redis

import (
	"context"
	"errors"
	"testing"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
)

func newTestStore(t *testing.T, fake *fakeRedis) *Store {
	t.Helper()
	store := NewStore(StoreConfig{Addr: fake.addr(), Prefix: "tb:", IOTimeout: time.Second})
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestStoreLoadAbsent(t *testing.T) {
	fake := startFakeRedis(t)
	store := newTestStore(t, fake)

	state, ok, err := store.Load(context.Background(), "missing")
	if err != nil || ok || !state.Zero() {
		t.Fatalf("Load = %+v, %v, %v", state, ok, err)
	}
}

func TestStoreCASRoundTrip(t *testing.T) {
	fake := startFakeRedis(t)
	store := newTestStore(t, fake)
	ctx := context.Background()

	first := tokenbucket.State{Level: 4, Count: 1, UpdatedAt: time.Unix(1_700_000_000, 0).UTC()}
	swapped, err := store.CompareAndSwap(ctx, "k", tokenbucket.State{}, false, first, time.Minute)
	if err != nil || !swapped {
		t.Fatalf("initial swap = %v, %v", swapped, err)
	}

	loaded, ok, err := store.Load(ctx, "k")
	if err != nil || !ok {
		t.Fatalf("Load = %+v, %v, %v", loaded, ok, err)
	}
	if !loaded.UpdatedAt.Equal(first.UpdatedAt) || loaded.Level != first.Level {
		t.Fatalf("loaded = %+v, want %+v", loaded, first)
	}

	// Stale expectation loses.
	stale := tokenbucket.State{Level: 3, UpdatedAt: first.UpdatedAt}
	if swapped, _ := store.CompareAndSwap(ctx, "k", stale, true, tokenbucket.State{Level: 9}, 0); swapped {
		t.Fatal("stale swap won")
	}
	// Absent expectation loses against an existing key.
	if swapped, _ := store.CompareAndSwap(ctx, "k", tokenbucket.State{}, false, tokenbucket.State{Level: 9}, 0); swapped {
		t.Fatal("absent swap won")
	}
	// Fresh expectation wins.
	second := tokenbucket.State{Level: 2, UpdatedAt: first.UpdatedAt.Add(time.Second)}
	if swapped, err := store.CompareAndSwap(ctx, "k", loaded, true, second, 0); err != nil || !swapped {
		t.Fatalf("fresh swap = %v, %v", swapped, err)
	}
}

func TestStoreTTL(t *testing.T) {
	fake := startFakeRedis(t)
	store := newTestStore(t, fake)
	ctx := context.Background()

	swapped, err := store.CompareAndSwap(ctx, "ttl", tokenbucket.State{}, false,
		tokenbucket.State{Level: 1, UpdatedAt: time.Now()}, 20*time.Millisecond)
	if err != nil || !swapped {
		t.Fatalf("swap = %v, %v", swapped, err)
	}
	time.Sleep(30 * time.Millisecond)
	if _, ok, _ := store.Load(ctx, "ttl"); ok {
		t.Fatal("expired key still present")
	}
}

func TestStoreDelete(t *testing.T) {
	fake := startFakeRedis(t)
	store := newTestStore(t, fake)
	ctx := context.Background()

	_, _ = store.CompareAndSwap(ctx, "k", tokenbucket.State{}, false, tokenbucket.State{Level: 1}, 0)
	if err := store.Delete(ctx, "k"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok, _ := store.Load(ctx, "k"); ok {
		t.Fatal("key survived delete")
	}
}

func TestStorePrefixIsolation(t *testing.T) {
	fake := startFakeRedis(t)
	client := NewClient(Config{Addr: fake.addr()})
	defer client.Close()
	a := NewStoreWithClient(client, "a:")
	b := NewStoreWithClient(client, "b:")
	ctx := context.Background()

	_, _ = a.CompareAndSwap(ctx, "k", tokenbucket.State{}, false, tokenbucket.State{Level: 1}, 0)
	if _, ok, _ := b.Load(ctx, "k"); ok {
		t.Fatal("prefixes share state")
	}
	if _, ok, _ := a.Load(ctx, "k"); !ok {
		t.Fatal("a lost its state")
	}
}

func TestStoreCorruptState(t *testing.T) {
	fake := startFakeRedis(t)
	client := NewClient(Config{Addr: fake.addr()})
	defer client.Close()
	store := NewStoreWithClient(client, "")
	ctx := context.Background()

	if _, err := client.Do(ctx, "SET", "bad", "not json"); err != nil {
		t.Fatalf("SET: %v", err)
	}
	if _, _, err := store.Load(ctx, "bad"); err == nil {
		t.Fatal("corrupt state accepted")
	}
}

func TestStorePing(t *testing.T) {
	fake := startFakeRedis(t)
	store := newTestStore(t, fake)
	if err := store.Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestLimiterOverRedisStore(t *testing.T) {
	fake := startFakeRedis(t)
	store := newTestStore(t, fake)
	ctx := context.Background()

	limiter, err := tokenbucket.New(store, tokenbucket.Config{Capacity: 3, RefillRate: 0})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for i := 0; i < 3; i++ {
		if res, err := limiter.Allow(ctx, "user:1"); err != nil || !res.Allowed {
			t.Fatalf("request %d = %+v, %v", i, res, err)
		}
	}
	if res, err := limiter.Allow(ctx, "user:1"); err != nil || res.Allowed {
		t.Fatalf("4th request = %+v, %v", res, err)
	}
	if err := limiter.Reset(ctx, "user:1"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if res, _ := limiter.Allow(ctx, "user:1"); !res.Allowed {
		t.Fatal("bucket not reset")
	}

	// A second limiter over the same Redis state sees the same buckets:
	// after the reset and one allow above, two tokens remain.
	other, _ := tokenbucket.New(store, tokenbucket.Config{Capacity: 3, RefillRate: 0})
	for i := 0; i < 2; i++ {
		if res, _ := other.Allow(ctx, "user:1"); !res.Allowed {
			t.Fatalf("shared allow %d denied", i)
		}
	}
	if res, _ := other.Allow(ctx, "user:1"); res.Allowed {
		t.Fatal("shared bucket over-admitted")
	}
}

func TestLimiterRedisContention(t *testing.T) {
	fake := startFakeRedis(t)
	store := newTestStore(t, fake)

	limiter, err := tokenbucket.New(store, tokenbucket.Config{Capacity: 50, RefillRate: 0},
		tokenbucket.WithMaxRetries(1000))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	const workers = 20
	results := make(chan bool, workers)
	for i := 0; i < workers; i++ {
		go func() {
			res, err := limiter.Allow(context.Background(), "shared")
			if err != nil {
				results <- false
				return
			}
			results <- res.Allowed
		}()
	}
	allowed := 0
	for i := 0; i < workers; i++ {
		if <-results {
			allowed++
		}
	}
	if allowed != workers {
		t.Fatalf("allowed = %d, want %d (capacity 50)", allowed, workers)
	}
}

var _ = errors.Is
