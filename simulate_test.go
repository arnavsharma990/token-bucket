package tokenbucket

import (
	"testing"
	"time"
)

func TestSimulateTokenBucket(t *testing.T) {
	cfg := Config{Capacity: 5, RefillRate: 1}
	steps := Simulate(cfg, TokenBucket{}, 10, 0, 1, t0)
	if len(steps) != 10 {
		t.Fatalf("steps = %d", len(steps))
	}
	allowed := 0
	for i, step := range steps {
		if step.Index != i || step.AtMs != 0 {
			t.Fatalf("step %d = %+v", i, step)
		}
		if step.Allowed {
			allowed++
		}
	}
	if allowed != 5 {
		t.Fatalf("allowed = %d, want 5", allowed)
	}
	if steps[5].Allowed || steps[5].RetryAfterMs != 1000 {
		t.Fatalf("denied step = %+v", steps[5])
	}
}

func TestSimulateSpacing(t *testing.T) {
	cfg := Config{Capacity: 2, RefillRate: 1}
	steps := Simulate(cfg, TokenBucket{}, 4, 500*time.Millisecond, 1, t0)
	if steps[2].AtMs != 1000 {
		t.Fatalf("AtMs = %d, want 1000", steps[2].AtMs)
	}
	// At 1s the bucket has refilled one token, so request 3 is allowed.
	if !steps[2].Allowed {
		t.Fatalf("step 2 denied: %+v", steps[2])
	}
}

func TestSimulateEdgeCases(t *testing.T) {
	cfg := Config{Capacity: 2, RefillRate: 1}
	if got := Simulate(cfg, TokenBucket{}, 0, time.Second, 1, t0); got != nil {
		t.Fatalf("zero requests = %v", got)
	}
	if got := Simulate(cfg, nil, 5, time.Second, 1, t0); got != nil {
		t.Fatalf("nil algorithm = %v", got)
	}
	// Invalid cost falls back to 1.
	steps := Simulate(cfg, TokenBucket{}, 1, time.Second, -5, t0)
	if len(steps) != 1 || steps[0].AtMs != 0 {
		t.Fatalf("steps = %+v", steps)
	}
}
