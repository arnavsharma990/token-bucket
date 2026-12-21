package tokenbucket

import (
	"math"
	"time"
)

// GCRA is the Generic Cell Rate Algorithm (the "leaky bucket as meter" used by
// Redis-based limiters): it tracks the Theoretical Arrival Time of the next
// conforming request and allows bursts up to Capacity. It is the smoothest of
// the algorithms - no window boundary effects - at the cost of two parameters
// (emission interval and burst tolerance) derived from RefillRate and
// Capacity.
type GCRA struct{}

// Name implements Algorithm.
func (GCRA) Name() string { return "gcra" }

// InitialState implements Algorithm: an empty TAT.
func (GCRA) InitialState(_ Config, now time.Time) State {
	return State{Level: 0, UpdatedAt: now}
}

// Consume implements Algorithm.
func (GCRA) Consume(cfg Config, s State, now time.Time, cost float64) (State, Result) {
	if s.Zero() {
		s = GCRA{}.InitialState(cfg, now)
	}
	res := Result{Limit: cfg.Capacity, Cost: cost}
	if cfg.RefillRate <= 0 {
		res.RetryAfter = Never
		return s, res
	}

	emission := 1 / cfg.RefillRate                     // seconds per unit
	tolerance := (cfg.Capacity - 1) * emission         // burst tolerance, seconds
	tat := s.UpdatedAt.Add(secondsToDuration(s.Level)) // theoretical arrival time
	if tat.Before(now) {
		tat = now
	}

	if cost > cfg.Capacity {
		res.RetryAfter = Never
		return s, res
	}

	windowEnd := now.Add(secondsToDuration(tolerance))
	if !tat.After(windowEnd) {
		next := tat.Add(secondsToDuration(emission * cost))
		s.Level = next.Sub(now).Seconds()
		s.UpdatedAt = now
		res.Allowed = true
		res.Remaining = math.Max(0, math.Floor((tolerance-(next.Sub(now)).Seconds())/emission)+1)
	} else {
		res.Remaining = 0
		res.RetryAfter = tat.Sub(now) - secondsToDuration(tolerance)
	}
	res.ResetAfter = max(0, tat.Sub(now))
	return s, res
}

// Peek implements Algorithm.
func (GCRA) Peek(cfg Config, s State, now time.Time) Result {
	return peekByConsume(GCRA{}, cfg, s, now)
}

// secondsToDuration converts seconds to a Duration, saturating at Never.
func secondsToDuration(seconds float64) time.Duration {
	if seconds <= 0 {
		return 0
	}
	if seconds >= float64(math.MaxInt64)/float64(time.Second) {
		return Never
	}
	return time.Duration(seconds * float64(time.Second))
}
