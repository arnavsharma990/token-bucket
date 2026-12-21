package tokenbucket

import (
	"math"
	"time"
)

// FixedWindow counts requests in tumbling windows of Config.Window and
// rejects everything past Capacity in a window. It is the cheapest
// algorithm and the least smooth: a burst at a window boundary can double the
// effective rate.
type FixedWindow struct{}

// Name implements Algorithm.
func (FixedWindow) Name() string { return "fixed-window" }

// InitialState implements Algorithm: an empty window aligned to the clock.
func (FixedWindow) InitialState(cfg Config, now time.Time) State {
	return State{UpdatedAt: now.Truncate(cfg.window())}
}

// Consume implements Algorithm.
func (FixedWindow) Consume(cfg Config, s State, now time.Time, cost float64) (State, Result) {
	window := cfg.window()
	if s.Zero() {
		s = FixedWindow{}.InitialState(cfg, now)
	}
	if now.Sub(s.UpdatedAt) >= window {
		s.UpdatedAt = now.Truncate(window)
		s.Count = 0
	}

	res := Result{Limit: cfg.Capacity, Cost: cost}
	if s.Count+cost <= cfg.Capacity {
		s.Count += cost
		res.Allowed = true
		res.Remaining = math.Max(0, cfg.Capacity-s.Count)
	} else {
		res.Remaining = cfg.Capacity - s.Count
		res.RetryAfter = s.UpdatedAt.Add(window).Sub(now)
	}
	res.ResetAfter = s.UpdatedAt.Add(window).Sub(now)
	return s, res
}

// Peek implements Algorithm.
func (FixedWindow) Peek(cfg Config, s State, now time.Time) Result {
	return peekByConsume(FixedWindow{}, cfg, s, now)
}

// SlidingWindow approximates a sliding window log with two counters: the
// current window and the previous one, weighted by how far the current window
// has progressed. It smooths the boundary bursts of FixedWindow at constant
// memory cost.
type SlidingWindow struct{}

// Name implements Algorithm.
func (SlidingWindow) Name() string { return "sliding-window" }

// InitialState implements Algorithm: an empty window aligned to the clock.
func (SlidingWindow) InitialState(cfg Config, now time.Time) State {
	return State{UpdatedAt: now.Truncate(cfg.window())}
}

// Consume implements Algorithm.
func (SlidingWindow) Consume(cfg Config, s State, now time.Time, cost float64) (State, Result) {
	window := cfg.window()
	if s.Zero() {
		s = SlidingWindow{}.InitialState(cfg, now)
	}

	if elapsed := now.Sub(s.UpdatedAt); elapsed >= window {
		shifts := float64(elapsed) / float64(window)
		if int(shifts) == 1 {
			s.PrevCount = s.Count
		} else {
			s.PrevCount = 0
		}
		s.Count = 0
		s.UpdatedAt = s.UpdatedAt.Add(time.Duration(shifts) * window)
	}

	weight := 1 - float64(now.Sub(s.UpdatedAt))/float64(window)
	weight = min(1, max(0, weight))
	estimated := s.PrevCount*weight + s.Count

	res := Result{Limit: cfg.Capacity, Cost: cost}
	if estimated+cost <= cfg.Capacity {
		s.Count += cost
		res.Allowed = true
		res.Remaining = math.Max(0, cfg.Capacity-estimated-cost)
	} else {
		res.Remaining = max(0, cfg.Capacity-estimated)
		retry := s.UpdatedAt.Add(window).Sub(now)
		if s.PrevCount > 0 {
			need := estimated + cost - cfg.Capacity
			decayRate := s.PrevCount / window.Seconds() // units per second
			if wait := durationForUnits(decayRate, need); wait < retry {
				retry = wait
			}
		}
		res.RetryAfter = retry
	}
	res.ResetAfter = s.UpdatedAt.Add(window).Sub(now)
	return s, res
}

// Peek implements Algorithm.
func (SlidingWindow) Peek(cfg Config, s State, now time.Time) Result {
	return peekByConsume(SlidingWindow{}, cfg, s, now)
}
