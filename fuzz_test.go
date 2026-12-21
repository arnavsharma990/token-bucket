package tokenbucket

import (
	"context"
	"math"
	"testing"
	"time"
)

// FuzzConsume checks invariants that must hold for every algorithm on
// arbitrary (but validated) configuration and time deltas, including clocks
// that jump backwards.
func FuzzConsume(f *testing.F) {
	f.Add(uint16(10), float64(5), float64(1), int64(0), uint8(0))
	f.Add(uint16(1), float64(0), float64(1), int64(-1000), uint8(4))
	f.Add(uint16(1000), float64(0.5), float64(3.5), int64(250), uint8(2))

	f.Fuzz(func(t *testing.T, rawCap uint16, rate, cost float64, deltaMs int64, algoIdx uint8) {
		capacity := float64(rawCap%2000) + 1
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
			return
		}
		rate = math.Mod(rate, 1e6)
		if math.IsNaN(cost) || math.IsInf(cost, 0) || cost <= 0 {
			return
		}
		cost = math.Min(cost, 1e6)

		algoList := Algorithms()
		algo := algoList[int(algoIdx)%len(algoList)]
		cfg := Config{
			Capacity:   capacity,
			RefillRate: rate,
			Window:     time.Duration(absInt64(deltaMs)%60000) * time.Millisecond,
		}
		now := t0
		state := algo.InitialState(cfg, now)

		for i := 0; i < 8; i++ {
			now = now.Add(time.Duration(deltaMs) * time.Millisecond)
			next, res := algo.Consume(cfg, state, now, cost)

			if math.IsNaN(res.Remaining) || res.Remaining < 0 || res.Remaining > capacity {
				t.Fatalf("%s: remaining %v out of [0, %v], delta %d", algo.Name(), res.Remaining, capacity, deltaMs)
			}
			if res.RetryAfter < 0 {
				t.Fatalf("%s: negative retryAfter %v", algo.Name(), res.RetryAfter)
			}
			if res.Allowed && res.Remaining > capacity-cost {
				t.Fatalf("%s: allowed but remaining %v > capacity-cost %v", algo.Name(), res.Remaining, capacity-cost)
			}
			if math.IsNaN(next.Level) || math.IsInf(next.Level, 0) {
				t.Fatalf("%s: non-finite level %v", algo.Name(), next.Level)
			}
			// Peek must agree with a dry run of a unit-cost request.
			_, unit := algo.Consume(cfg, state, now, 1)
			peek := algo.Peek(cfg, state, now)
			if peek.Allowed != unit.Allowed || peek.Remaining != unit.Remaining {
				t.Fatalf("%s: peek %+v, unit dry run %+v", algo.Name(), peek, unit)
			}
			state = next
		}
	})
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// FuzzLimiterMemory exercises the full limiter/store path: every request
// must return a decision or an error, never both, and a bucket must never
// over-admit.
func FuzzLimiterMemory(f *testing.F) {
	f.Add("user:1", float64(1), float64(5), float64(2), uint8(0))
	f.Add("", float64(2), float64(1), float64(0), uint8(1))

	f.Fuzz(func(t *testing.T, key string, cost, capacity, rate float64, algoIdx uint8) {
		if math.IsNaN(cost) || cost <= 0 || math.IsInf(cost, 0) ||
			math.IsNaN(capacity) || capacity <= 0 || math.IsInf(capacity, 0) ||
			math.IsNaN(rate) || rate < 0 || math.IsInf(rate, 0) {
			return
		}
		capacity = math.Mod(capacity, 1000) + 1
		rate = math.Mod(rate, 100)
		cost = math.Min(cost, capacity)

		store := NewMemoryStore(WithMemoryJanitorInterval(0))
		defer store.Close()
		algoList := Algorithms()
		limiter, err := New(store, Config{Capacity: capacity, RefillRate: rate},
			WithAlgorithm(algoList[int(algoIdx)%len(algoList)]), WithMaxRetries(100))
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		allowed := 0.0
		for i := 0; i < 20; i++ {
			res, err := limiter.Consume(context.Background(), key, cost)
			if err != nil {
				t.Fatalf("Consume: %v", err)
			}
			if res.Allowed {
				allowed += cost
			}
		}
		// With zero elapsed time and zero refill no algorithm may admit
		// more than capacity plus a burst allowance.
		if rate == 0 && allowed > capacity*2 {
			t.Fatalf("admitted %v units with capacity %v and no refill", allowed, capacity)
		}
	})
}

// FuzzMemoryStore checks CAS linearisability on one key under arbitrary
// interleavings expressed by the fuzz input.
func FuzzMemoryStore(f *testing.F) {
	f.Add(uint8(3), uint8(5))

	f.Fuzz(func(t *testing.T, ops uint8, seed uint8) {
		store := NewMemoryStore(WithMemoryJanitorInterval(0))
		defer store.Close()
		ctx := context.Background()

		state := State{Level: 0, UpdatedAt: t0}
		ok := false
		for i := 0; i < int(ops); i++ {
			if seed%2 == 0 {
				next := State{Level: state.Level + 1, UpdatedAt: t0}
				swapped, err := store.CompareAndSwap(ctx, "k", state, ok, next, time.Minute)
				if err != nil {
					t.Fatalf("swap: %v", err)
				}
				if swapped {
					state, ok = next, true
				}
			} else {
				loaded, exists, err := store.Load(ctx, "k")
				if err != nil {
					t.Fatalf("load: %v", err)
				}
				if exists != ok || (exists && loaded != state) {
					t.Fatalf("load = %+v,%v; want %+v,%v", loaded, exists, state, ok)
				}
				if exists {
					state = loaded
				}
			}
			seed = seed*5 + 1
		}
	})
}
