package tokenbucket

import (
	"math"
	"time"
)

// LeakyBucket models a queue of Capacity units that drains at RefillRate
// units per second. Requests add to the queue and are rejected when it would
// overflow. Unlike the token bucket, output is smoothed: the queue length
// bounds how far ahead of the drain rate work can be accepted.
type LeakyBucket struct{}

// Name implements Algorithm.
func (LeakyBucket) Name() string { return "leaky-bucket" }

// InitialState implements Algorithm: an empty queue.
func (LeakyBucket) InitialState(_ Config, now time.Time) State {
	return State{Level: 0, UpdatedAt: now}
}

// Consume implements Algorithm.
func (LeakyBucket) Consume(cfg Config, s State, now time.Time, cost float64) (State, Result) {
	if s.Zero() {
		s = LeakyBucket{}.InitialState(cfg, now)
	}

	elapsed := elapsedSeconds(s.UpdatedAt, now)
	s.Level = math.Max(0, s.Level-elapsed*cfg.RefillRate)
	s.UpdatedAt = laterOf(s.UpdatedAt, now)

	res := Result{Limit: cfg.Capacity, Cost: cost}
	if cost > cfg.Capacity {
		res.Remaining = cfg.Capacity - s.Level
		res.RetryAfter = Never
		return s, res
	}
	if s.Level+cost <= cfg.Capacity {
		s.Level += cost
		res.Allowed = true
		res.Remaining = cfg.Capacity - s.Level
	} else {
		res.Remaining = cfg.Capacity - s.Level
		if cfg.RefillRate <= 0 {
			res.RetryAfter = Never
		} else {
			res.RetryAfter = durationForUnits(cfg.RefillRate, s.Level+cost-cfg.Capacity)
		}
	}
	// The bucket is "reset" once the queue has drained completely.
	if s.Level > 0 {
		if cfg.RefillRate <= 0 {
			res.ResetAfter = Never
		} else {
			res.ResetAfter = durationForUnits(cfg.RefillRate, s.Level)
		}
	}
	return s, res
}

// Peek implements Algorithm.
func (LeakyBucket) Peek(cfg Config, s State, now time.Time) Result {
	return peekByConsume(LeakyBucket{}, cfg, s, now)
}
