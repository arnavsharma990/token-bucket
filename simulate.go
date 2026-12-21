package tokenbucket

import "time"

// SimulationStep is one request in a Simulate run.
type SimulationStep struct {
	// Index is the zero-based request number.
	Index int `json:"index"`
	// AtMs is the request time in milliseconds from the start.
	AtMs int64 `json:"atMs"`
	// Allowed reports whether the request was admitted.
	Allowed bool `json:"allowed"`
	// Remaining is the capacity left after the decision.
	Remaining float64 `json:"remaining"`
	// RetryAfterMs is the wait hint for denied requests (-1 = never).
	RetryAfterMs int64 `json:"retryAfterMs"`
}

// Simulate runs requests unit-cost (or cost-weighted) requests spaced
// interval apart against a fresh bucket and returns every decision. It is
// the capacity-planning primitive behind the dashboard's chart: no store,
// no clock, fully deterministic.
func Simulate(cfg Config, algo Algorithm, requests int, interval time.Duration, cost float64, start time.Time) []SimulationStep {
	if requests <= 0 || algo == nil {
		return nil
	}
	if !positiveFinite(cost) {
		cost = 1
	}
	if interval < 0 {
		interval = 0
	}

	state := algo.InitialState(cfg, start)
	steps := make([]SimulationStep, 0, requests)
	for i := 0; i < requests; i++ {
		at := start.Add(time.Duration(i) * interval)
		var res Result
		state, res = algo.Consume(cfg, state, at, cost)
		steps = append(steps, SimulationStep{
			Index:        i,
			AtMs:         (time.Duration(i) * interval).Milliseconds(),
			Allowed:      res.Allowed,
			Remaining:    res.Remaining,
			RetryAfterMs: durationMillis(res.RetryAfter),
		})
	}
	return steps
}
