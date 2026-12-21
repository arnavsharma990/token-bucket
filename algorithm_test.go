package tokenbucket

import (
	"testing"
	"time"
)

func consumeN(a Algorithm, cfg Config, s State, now time.Time, n int, cost float64) (State, Result) {
	var res Result
	for i := 0; i < n; i++ {
		s, res = a.Consume(cfg, s, now, cost)
	}
	return s, res
}

/* ------------------------------ token bucket ------------------------------ */

func TestTokenBucketBurstAndRefill(t *testing.T) {
	cfg := Config{Capacity: 10, RefillRate: 2}
	a := TokenBucket{}
	now := t0
	s := a.InitialState(cfg, now)
	if s.Level != 10 {
		t.Fatalf("initial level = %v, want 10", s.Level)
	}

	s, res := consumeN(a, cfg, s, now, 10, 1)
	if !res.Allowed || res.Remaining != 0 {
		t.Fatalf("after burst: %+v (level %v)", res, s.Level)
	}

	s, res = a.Consume(cfg, s, now, 1)
	if res.Allowed {
		t.Fatal("11th request allowed")
	}
	if res.RetryAfter != 500*time.Millisecond {
		t.Fatalf("retryAfter = %v, want 500ms", res.RetryAfter)
	}
	if res.Remaining != 0 {
		t.Fatalf("remaining = %v", res.Remaining)
	}

	now = now.Add(500 * time.Millisecond)
	if _, res = a.Consume(cfg, s, now, 1); !res.Allowed {
		t.Fatalf("request after refill denied: %+v", res)
	}
}

func TestTokenBucketClockBackwards(t *testing.T) {
	cfg := Config{Capacity: 5, RefillRate: 1}
	a := TokenBucket{}
	s := a.InitialState(cfg, t0)
	s, _ = a.Consume(cfg, s, t0, 3) // 2 tokens left

	s, res := a.Consume(cfg, s, t0.Add(-time.Second), 1)
	if !res.Allowed || s.Level != 1 {
		t.Fatalf("backwards clock: level = %v, res = %+v", s.Level, res)
	}
	if !s.UpdatedAt.Equal(t0) {
		t.Fatalf("updatedAt moved backwards: %v", s.UpdatedAt)
	}
}

func TestTokenBucketZeroRefill(t *testing.T) {
	cfg := Config{Capacity: 2, RefillRate: 0}
	a := TokenBucket{}
	s := a.InitialState(cfg, t0)
	s, _ = consumeN(a, cfg, s, t0, 2, 1)

	_, res := a.Consume(cfg, s, t0.Add(time.Hour), 1)
	if res.Allowed {
		t.Fatal("request allowed without refill")
	}
	if res.RetryAfter != Never {
		t.Fatalf("retryAfter = %v, want Never", res.RetryAfter)
	}
}

func TestTokenBucketCostAboveCapacity(t *testing.T) {
	cfg := Config{Capacity: 5, RefillRate: 1}
	a := TokenBucket{}
	s := a.InitialState(cfg, t0)

	_, res := a.Consume(cfg, s, t0, 6)
	if res.Allowed {
		t.Fatal("cost above capacity allowed")
	}
	if res.RetryAfter != Never {
		t.Fatalf("retryAfter = %v, want Never", res.RetryAfter)
	}
}

func TestTokenBucketPeekDoesNotConsume(t *testing.T) {
	cfg := Config{Capacity: 2, RefillRate: 1}
	a := TokenBucket{}
	s := a.InitialState(cfg, t0)

	peek := a.Peek(cfg, s, t0)
	if !peek.Allowed || peek.Remaining != 1 {
		t.Fatalf("peek = %+v", peek)
	}
	if _, res := a.Consume(cfg, s, t0, 1); !res.Allowed || s.Level != 2 {
		t.Fatalf("peek mutated state: %+v", res)
	}
}

/* ------------------------------ leaky bucket ------------------------------ */

func TestLeakyBucket(t *testing.T) {
	cfg := Config{Capacity: 3, RefillRate: 1}
	a := LeakyBucket{}
	now := t0
	s := a.InitialState(cfg, now)
	if s.Level != 0 {
		t.Fatalf("initial level = %v, want 0", s.Level)
	}

	s, res := consumeN(a, cfg, s, now, 3, 1)
	if !res.Allowed || res.Remaining != 0 {
		t.Fatalf("after fill: %+v", res)
	}
	s, res = a.Consume(cfg, s, now, 1)
	if res.Allowed {
		t.Fatal("overflow allowed")
	}
	if res.RetryAfter != time.Second {
		t.Fatalf("retryAfter = %v, want 1s", res.RetryAfter)
	}

	now = now.Add(time.Second)
	if _, res = a.Consume(cfg, s, now, 1); !res.Allowed {
		t.Fatalf("after drain denied: %+v", res)
	}
}

func TestLeakyBucketNeverNegativeLevel(t *testing.T) {
	cfg := Config{Capacity: 2, RefillRate: 10}
	a := LeakyBucket{}
	s := a.InitialState(cfg, t0)
	s, _ = a.Consume(cfg, s, t0, 1)
	s, _ = a.Consume(cfg, s, t0.Add(time.Hour), 1)
	if s.Level != 1 {
		t.Fatalf("level = %v, want 1", s.Level)
	}
}

/* ------------------------------- fixed window ----------------------------- */

func TestFixedWindow(t *testing.T) {
	cfg := Config{Capacity: 5, Window: time.Second}
	a := FixedWindow{}
	start := t0.Truncate(time.Second)
	s := a.InitialState(cfg, start)

	s, res := consumeN(a, cfg, s, start, 5, 1)
	if !res.Allowed || res.Remaining != 0 {
		t.Fatalf("after limit: %+v", res)
	}
	s, res = a.Consume(cfg, s, start.Add(500*time.Millisecond), 1)
	if res.Allowed {
		t.Fatal("over limit allowed")
	}
	if res.RetryAfter != 500*time.Millisecond {
		t.Fatalf("retryAfter = %v, want 500ms", res.RetryAfter)
	}

	s, res = a.Consume(cfg, s, start.Add(time.Second), 1)
	if !res.Allowed || res.Remaining != 4 {
		t.Fatalf("new window: %+v", res)
	}
}

func TestFixedWindowResetsFromInitialWindow(t *testing.T) {
	cfg := Config{Capacity: 2, Window: time.Minute}
	a := FixedWindow{}
	start := t0.Truncate(time.Minute)
	s := a.InitialState(cfg, start)
	s, _ = consumeN(a, cfg, s, start, 2, 1)

	// Three windows later the counter must reset.
	if _, res := a.Consume(cfg, s, start.Add(3*time.Minute+time.Second), 1); !res.Allowed {
		t.Fatalf("window not reset: %+v", res)
	}
}

/* ----------------------------- sliding window ----------------------------- */

func TestSlidingWindowSmoothsBoundary(t *testing.T) {
	cfg := Config{Capacity: 4, Window: time.Second}
	a := SlidingWindow{}
	start := t0.Truncate(time.Second)
	s := a.InitialState(cfg, start)

	s, _ = consumeN(a, cfg, s, start, 4, 1)

	// The window rolls: the previous count carries over at full weight.
	s, res := a.Consume(cfg, s, start.Add(time.Second), 1)
	if res.Allowed {
		t.Fatalf("request at window boundary allowed: %+v", res)
	}

	// Half a window later the previous count weighs 0.5, so 2 units are
	// estimated used and 2 remain.
	if _, res := a.Consume(cfg, s, start.Add(1500*time.Millisecond), 3); res.Allowed {
		t.Fatalf("3 units allowed at half window, want deny: %+v", res)
	}
	if _, res := a.Consume(cfg, s, start.Add(1500*time.Millisecond), 2); !res.Allowed {
		t.Fatalf("2 units denied at half window: %+v", res)
	}
}

func TestSlidingWindowSkipsMultipleWindows(t *testing.T) {
	cfg := Config{Capacity: 2, Window: time.Second}
	a := SlidingWindow{}
	start := t0.Truncate(time.Second)
	s := a.InitialState(cfg, start)
	s, _ = consumeN(a, cfg, s, start, 2, 1)

	// Two windows later the previous window is stale and must be dropped.
	if _, res := a.Consume(cfg, s, start.Add(2*time.Second), 2); !res.Allowed {
		t.Fatalf("stale previous window not dropped: %+v", res)
	}
}

/* ----------------------------------- GCRA --------------------------------- */

func TestGCRABurst(t *testing.T) {
	cfg := Config{Capacity: 5, RefillRate: 2} // emission 500ms, burst 5
	a := GCRA{}
	now := t0
	s := a.InitialState(cfg, now)

	s, res := consumeN(a, cfg, s, now, 5, 1)
	if !res.Allowed {
		t.Fatalf("5th request denied: %+v", res)
	}
	s, res = a.Consume(cfg, s, now, 1)
	if res.Allowed {
		t.Fatal("6th request allowed")
	}
	if res.RetryAfter != 500*time.Millisecond {
		t.Fatalf("retryAfter = %v, want 500ms", res.RetryAfter)
	}

	now = now.Add(500 * time.Millisecond)
	if _, res = a.Consume(cfg, s, now, 1); !res.Allowed {
		t.Fatalf("request after emission interval denied: %+v", res)
	}
}

func TestGCRAZeroRate(t *testing.T) {
	cfg := Config{Capacity: 5, RefillRate: 0}
	a := GCRA{}
	s := a.InitialState(cfg, t0)
	_, res := a.Consume(cfg, s, t0, 1)
	if res.Allowed || res.RetryAfter != Never {
		t.Fatalf("zero rate: %+v", res)
	}
}

func TestGCRACost(t *testing.T) {
	cfg := Config{Capacity: 4, RefillRate: 1}
	a := GCRA{}
	s := a.InitialState(cfg, t0)
	s, res := a.Consume(cfg, s, t0, 2)
	if !res.Allowed {
		t.Fatalf("cost 2 denied: %+v", res)
	}
	if res.Remaining != 2 {
		t.Fatalf("remaining = %v, want 2", res.Remaining)
	}
}

/* ---------------------------------- registry ------------------------------ */

func TestAlgorithmRegistry(t *testing.T) {
	names := []string{"token-bucket", "leaky-bucket", "fixed-window", "sliding-window", "gcra"}
	for _, name := range names {
		a, ok := AlgorithmByName(name)
		if !ok || a.Name() != name {
			t.Fatalf("AlgorithmByName(%q) = %v, %v", name, a, ok)
		}
	}
	if _, ok := AlgorithmByName("nope"); ok {
		t.Fatal("unknown algorithm resolved")
	}
	if a, ok := AlgorithmByName(""); !ok || a.Name() != "token-bucket" {
		t.Fatal("empty name should select token bucket")
	}
	if got := len(Algorithms()); got != len(names) {
		t.Fatalf("Algorithms() = %d, want %d", got, len(names))
	}
}

func TestAlgorithmsDeterministic(t *testing.T) {
	cfg := Config{Capacity: 7.5, RefillRate: 3.25, Window: 2 * time.Second}
	now := t0.Add(123 * time.Millisecond)
	for _, a := range Algorithms() {
		s := a.InitialState(cfg, now)
		s1, r1 := a.Consume(cfg, s, now, 1.5)
		s2, r2 := a.Consume(cfg, s, now, 1.5)
		if s1 != s2 || r1 != r2 {
			t.Fatalf("%s is not deterministic", a.Name())
		}
	}
}
