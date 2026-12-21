package tokenbucket

import (
	"slices"
	"time"
)

// Algorithm is a rate limiting strategy. Implementations are stateless: all
// mutable data lives in State, which makes algorithms safe to share and
// trivial to persist.
type Algorithm interface {
	// Name is the stable identifier used in configuration and the API.
	Name() string
	// InitialState returns the state of a fresh bucket.
	InitialState(cfg Config, now time.Time) State
	// Consume applies cost to state at time now, returning the next state
	// and the decision.
	Consume(cfg Config, state State, now time.Time, cost float64) (State, Result)
	// Peek reports what Consume(cfg, state, now, 1) would decide without
	// consuming anything.
	Peek(cfg Config, state State, now time.Time) Result
}

// algorithms is the registry of built-in algorithms.
var algorithms = []Algorithm{
	TokenBucket{},
	LeakyBucket{},
	FixedWindow{},
	SlidingWindow{},
	GCRA{},
}

// Algorithms returns the built-in algorithms.
func Algorithms() []Algorithm {
	return slices.Clone(algorithms)
}

// AlgorithmByName resolves an algorithm from its name. An empty name
// selects the token bucket.
func AlgorithmByName(name string) (Algorithm, bool) {
	if name == "" {
		return TokenBucket{}, true
	}
	for _, a := range algorithms {
		if a.Name() == name {
			return a, true
		}
	}
	return nil, false
}

// peekByConsume implements Peek as a dry run of a unit-cost request.
func peekByConsume(a Algorithm, cfg Config, state State, now time.Time) Result {
	_, res := a.Consume(cfg, state, now, 1)
	return res
}
