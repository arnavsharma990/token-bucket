package tokenbucket

import (
	"math"
	"time"
)

// TokenBucket is the classic token bucket: a bucket of Capacity tokens that
// refills at RefillRate tokens per second. Requests spend tokens and are
// rejected while the bucket is too empty. It allows bursts up to Capacity and
// a sustained rate of RefillRate.
type TokenBucket struct{}

// Name implements Algorithm.
func (TokenBucket) Name() string { return "token-bucket" }

// InitialState implements Algorithm: a full bucket.
func (TokenBucket) InitialState(cfg Config, now time.Time) State {
	return State{Level: cfg.Capacity, UpdatedAt: now}
}

// Consume implements Algorithm.
func (TokenBucket) Consume(cfg Config, s State, now time.Time, cost float64) (State, Result) {
	if s.Zero() {
		s = State{Level: cfg.Capacity, UpdatedAt: now}
	}

	elapsed := elapsedSeconds(s.UpdatedAt, now)
	s.Level = math.Min(cfg.Capacity, s.Level+elapsed*cfg.RefillRate)
	s.UpdatedAt = laterOf(s.UpdatedAt, now)

	res := Result{Limit: cfg.Capacity, Cost: cost}
	switch {
	case cost > cfg.Capacity:
		// A single request larger than the bucket can never succeed.
		res.Remaining = s.Level
		res.RetryAfter = Never
	case s.Level >= cost:
		s.Level -= cost
		res.Allowed = true
		res.Remaining = s.Level
	default:
		res.Remaining = s.Level
		if cfg.RefillRate <= 0 {
			res.RetryAfter = Never
		} else {
			res.RetryAfter = durationForUnits(cfg.RefillRate, cost-s.Level)
		}
	}
	if space := cfg.Capacity - s.Level; space > 0 {
		if cfg.RefillRate <= 0 {
			res.ResetAfter = Never
		} else {
			res.ResetAfter = durationForUnits(cfg.RefillRate, space)
		}
	}
	return s, res
}

// Peek implements Algorithm.
func (TokenBucket) Peek(cfg Config, s State, now time.Time) Result {
	return peekByConsume(TokenBucket{}, cfg, s, now)
}
