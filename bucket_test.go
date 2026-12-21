package tokenbucket

import (
	"math"
	"testing"
	"time"
)

var t0 = time.Unix(1_700_000_000, 0)

func TestConfigValidate(t *testing.T) {
	valid := Config{Capacity: 10, RefillRate: 2}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	for _, bad := range []Config{
		{Capacity: 0, RefillRate: 1},
		{Capacity: -1, RefillRate: 1},
		{Capacity: math.NaN(), RefillRate: 1},
		{Capacity: math.Inf(1), RefillRate: 1},
		{Capacity: 1, RefillRate: -1},
		{Capacity: 1, RefillRate: math.NaN()},
		{Capacity: 1, RefillRate: 1, Window: -time.Second},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("invalid config accepted: %+v", bad)
		}
	}
}

func TestWindowDefault(t *testing.T) {
	if got := (Config{}).window(); got != time.Second {
		t.Fatalf("window() = %v, want 1s", got)
	}
	if got := (Config{Window: time.Minute}).window(); got != time.Minute {
		t.Fatalf("window() = %v, want 1m", got)
	}
}

func TestResultSecondsHelpers(t *testing.T) {
	res := Result{RetryAfter: 1500 * time.Millisecond, ResetAfter: 2 * time.Second}
	if got := res.RetryAfterSeconds(); got != 2 {
		t.Fatalf("RetryAfterSeconds = %d, want 2", got)
	}
	if got := res.ResetAfterSeconds(); got != 2 {
		t.Fatalf("ResetAfterSeconds = %d, want 2", got)
	}
	if got := (Result{}).RetryAfterSeconds(); got != 0 {
		t.Fatalf("zero RetryAfterSeconds = %d", got)
	}
	if got := (Result{RetryAfter: Never}).RetryAfterSeconds(); got != 86400 {
		t.Fatalf("Never RetryAfterSeconds = %d, want cap 86400", got)
	}
}

func TestStateZero(t *testing.T) {
	if !(State{}).Zero() {
		t.Fatal("zero state not zero")
	}
	if (State{UpdatedAt: t0}).Zero() {
		t.Fatal("state with time reported zero")
	}
}

func TestDurationForUnits(t *testing.T) {
	if got := durationForUnits(2, 1); got != 500*time.Millisecond {
		t.Fatalf("durationForUnits(2,1) = %v", got)
	}
	if got := durationForUnits(0, 1); got != 0 {
		t.Fatalf("zero rate = %v, want 0", got)
	}
	if got := durationForUnits(1, 0); got != 0 {
		t.Fatalf("zero units = %v, want 0", got)
	}
}

func TestElapsedSecondsNeverNegative(t *testing.T) {
	if got := elapsedSeconds(t0, t0.Add(-time.Hour)); got != 0 {
		t.Fatalf("elapsed = %v, want 0", got)
	}
	if got := elapsedSeconds(t0, t0.Add(2*time.Second)); got != 2 {
		t.Fatalf("elapsed = %v, want 2", got)
	}
}
