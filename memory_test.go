package tokenbucket

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemoryStoreLoadSwapDelete(t *testing.T) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	ctx := context.Background()

	if _, ok, err := store.Load(ctx, "k"); err != nil || ok {
		t.Fatalf("fresh load: ok=%v err=%v", ok, err)
	}

	state := State{Level: 5, UpdatedAt: t0}
	swapped, err := store.CompareAndSwap(ctx, "k", State{}, false, state, time.Minute)
	if err != nil || !swapped {
		t.Fatalf("initial swap: %v, %v", swapped, err)
	}

	loaded, ok, err := store.Load(ctx, "k")
	if err != nil || !ok || loaded != state {
		t.Fatalf("load: %+v ok=%v err=%v", loaded, ok, err)
	}

	// Stale old state must lose.
	if swapped, _ := store.CompareAndSwap(ctx, "k", State{Level: 4, UpdatedAt: t0}, true, State{Level: 1, UpdatedAt: t0}, 0); swapped {
		t.Fatal("stale swap won")
	}
	// Absent expectation must lose when the key exists.
	if swapped, _ := store.CompareAndSwap(ctx, "k", State{}, false, State{Level: 1, UpdatedAt: t0}, 0); swapped {
		t.Fatal("absent swap won on existing key")
	}
	// Correct expectation wins.
	if swapped, _ := store.CompareAndSwap(ctx, "k", loaded, true, State{Level: 1, UpdatedAt: t0.Add(time.Second)}, 0); !swapped {
		t.Fatal("fresh swap lost")
	}

	if err := store.Delete(ctx, "k"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok, _ := store.Load(ctx, "k"); ok {
		t.Fatal("key survived delete")
	}
}

func TestMemoryStoreTTL(t *testing.T) {
	now := t0
	store := NewMemoryStore(
		WithMemoryJanitorInterval(0),
		WithMemoryClock(func() time.Time { return now }),
	)
	defer store.Close()
	ctx := context.Background()

	if swapped, _ := store.CompareAndSwap(ctx, "k", State{}, false, State{Level: 1, UpdatedAt: now}, time.Minute); !swapped {
		t.Fatal("swap failed")
	}
	if _, ok, _ := store.Load(ctx, "k"); !ok {
		t.Fatal("live key missing")
	}
	now = now.Add(time.Minute + time.Second)
	if _, ok, _ := store.Load(ctx, "k"); ok {
		t.Fatal("expired key still visible")
	}
	// An expired key counts as absent for CAS.
	if swapped, _ := store.CompareAndSwap(ctx, "k", State{}, false, State{Level: 2, UpdatedAt: now}, 0); !swapped {
		t.Fatal("swap over expired key failed")
	}
}

func TestMemoryStoreFallbackTTL(t *testing.T) {
	now := t0
	store := NewMemoryStore(
		WithMemoryJanitorInterval(0),
		WithMemoryTTL(time.Second),
		WithMemoryClock(func() time.Time { return now }),
	)
	defer store.Close()
	ctx := context.Background()
	store.CompareAndSwap(ctx, "k", State{}, false, State{Level: 1, UpdatedAt: now}, 0)
	now = now.Add(2 * time.Second)
	if _, ok, _ := store.Load(ctx, "k"); ok {
		t.Fatal("fallback TTL not applied")
	}
}

func TestMemoryStoreEntriesAndPurge(t *testing.T) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	ctx := context.Background()

	for _, key := range []string{"c", "a", "b"} {
		store.CompareAndSwap(ctx, key, State{}, false, State{Level: 1, UpdatedAt: t0}, 0)
	}
	entries := store.Entries()
	if len(entries) != 3 || entries[0].Key != "a" || entries[2].Key != "c" {
		t.Fatalf("entries = %+v", entries)
	}
	if store.Len() != 3 {
		t.Fatalf("len = %d", store.Len())
	}
	store.Purge()
	if store.Len() != 0 {
		t.Fatalf("entries after purge = %d", store.Len())
	}
}

func TestMemoryStoreShardDistribution(t *testing.T) {
	store := NewMemoryStore(WithMemoryShards(8), WithMemoryJanitorInterval(0))
	defer store.Close()

	seen := map[*memoryShard]bool{}
	for i := 0; i < 500; i++ {
		seen[store.shardFor("user:"+itoaBench(i))] = true
	}
	if len(seen) != 8 {
		t.Fatalf("keys landed on %d/8 shards", len(seen))
	}
	if len(store.shards) != 8 {
		t.Fatalf("shards = %d", len(store.shards))
	}
	// Non-power-of-two requests round up.
	store2 := NewMemoryStore(WithMemoryShards(7), WithMemoryJanitorInterval(0))
	defer store2.Close()
	if len(store2.shards) != 8 {
		t.Fatalf("shards = %d, want 8", len(store2.shards))
	}
}

func TestMemoryStoreJanitor(t *testing.T) {
	store := NewMemoryStore(
		WithMemoryJanitorInterval(5*time.Millisecond),
		WithMemoryTTL(10*time.Millisecond),
	)
	defer store.Close()
	ctx := context.Background()

	store.CompareAndSwap(ctx, "k", State{}, false, State{Level: 1, UpdatedAt: time.Now()}, 10*time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.Len() == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("janitor did not evict expired entries")
}

func TestMemoryStoreClose(t *testing.T) {
	store := NewMemoryStore(WithMemoryJanitorInterval(time.Hour))
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	ctx := context.Background()
	if _, _, err := store.Load(ctx, "k"); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("load after close = %v", err)
	}
	if _, err := store.CompareAndSwap(ctx, "k", State{}, false, State{}, 0); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("swap after close = %v", err)
	}
	if err := store.Delete(ctx, "k"); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("delete after close = %v", err)
	}
}

func TestMemoryStoreConcurrent(t *testing.T) {
	store := NewMemoryStore()
	defer store.Close()
	ctx := context.Background()

	done := make(chan error, 64)
	for i := 0; i < 64; i++ {
		go func(i int) {
			key := string(rune('a' + i%8))
			for j := 0; j < 100; j++ {
				state, ok, err := store.Load(ctx, key)
				if err != nil {
					done <- err
					return
				}
				if !ok {
					state = State{UpdatedAt: t0}
				}
				state.Level++
				if _, err := store.CompareAndSwap(ctx, key, state, ok, state, time.Minute); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}(i)
	}
	for i := 0; i < 64; i++ {
		if err := <-done; err != nil {
			t.Fatalf("worker: %v", err)
		}
	}
}

func TestMemoryStoreUpdate(t *testing.T) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	ctx := context.Background()

	res, err := store.Update(ctx, "k", time.Minute, func(prev State, ok bool) (State, Result) {
		if ok {
			t.Fatalf("fresh key reported existing: %+v", prev)
		}
		return State{Level: 3, UpdatedAt: t0}, Result{Allowed: true, Remaining: 3}
	})
	if err != nil || !res.Allowed || res.Remaining != 3 {
		t.Fatalf("update = %+v, %v", res, err)
	}

	_, err = store.Update(ctx, "k", time.Minute, func(prev State, ok bool) (State, Result) {
		if !ok || prev.Level != 3 {
			t.Fatalf("prev = %+v, ok = %v", prev, ok)
		}
		return State{Level: 2, UpdatedAt: t0}, Result{Allowed: true, Remaining: 2}
	})
	if err != nil {
		t.Fatalf("second update: %v", err)
	}
	if entry, ok, _ := store.Load(ctx, "k"); !ok || entry.Level != 2 {
		t.Fatalf("stored = %+v, %v", entry, ok)
	}

	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := store.Update(ctx, "k", 0, func(prev State, ok bool) (State, Result) {
		return prev, Result{}
	}); !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("update after close = %v", err)
	}
}
