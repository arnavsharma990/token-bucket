package tokenbucket

import (
	"context"
	"testing"
	"time"
)

func BenchmarkAllowMemory(b *testing.B) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	limiter, err := New(store, Config{Capacity: 1e9, RefillRate: 1e9})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := limiter.Allow(ctx, "user:42"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAllowMemoryParallel(b *testing.B) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	limiter, err := New(store, Config{Capacity: 1e9, RefillRate: 1e9})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := limiter.Allow(ctx, "user:42"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkAllowManyKeys(b *testing.B) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	limiter, err := New(store, Config{Capacity: 1e6, RefillRate: 1e6})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	keys := make([]string, 1024)
	for i := range keys {
		keys[i] = "user:" + string(rune('a'+i%26)) + itoaBench(i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := limiter.Allow(ctx, keys[i%len(keys)]); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAlgorithms(b *testing.B) {
	cfg := Config{Capacity: 1000, RefillRate: 500, Window: time.Second}
	for _, algo := range Algorithms() {
		b.Run(algo.Name(), func(b *testing.B) {
			state := algo.InitialState(cfg, t0)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				state, _ = algo.Consume(cfg, state, t0, 1)
			}
		})
	}
}

func BenchmarkMemoryStoreCAS(b *testing.B) {
	store := NewMemoryStore(WithMemoryJanitorInterval(0))
	defer store.Close()
	ctx := context.Background()

	state := State{Level: 0, UpdatedAt: t0}
	ok := false
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		next := State{Level: float64(i), UpdatedAt: t0}
		swapped, err := store.CompareAndSwap(ctx, "k", state, ok, next, time.Minute)
		if err != nil {
			b.Fatal(err)
		}
		if swapped {
			state, ok = next, true
		}
	}
}

func itoaBench(i int) string {
	if i == 0 {
		return "0"
	}
	var buf [8]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[pos:])
}
