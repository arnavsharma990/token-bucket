// Package tokenbucket is a production-grade rate limiting toolkit:
//
//   - five algorithms (token bucket, leaky bucket, fixed window, sliding
//     window and GCRA) behind one interface,
//   - a keyed limiter with pluggable, atomically-updated stores,
//   - an in-memory store and a Redis-backed distributed store,
//   - net/http middleware with IETF RateLimit headers,
//   - Prometheus-compatible metrics,
//   - an HTTP service and a minimalist dashboard.
//
// The core primitive is a bucket of Capacity units that refills at
// RefillRate per second. A request costs one unit (or more), is allowed when
// enough units are available and is otherwise rejected with a RetryAfter
// hint.
//
// # Quick start
//
//	store := tokenbucket.NewMemoryStore()
//	defer store.Close()
//
//	limiter, err := tokenbucket.New(store,
//		tokenbucket.Config{Capacity: 10, RefillRate: 2},
//	)
//	if err != nil {
//		log.Fatal(err)
//	}
//
//	res, err := limiter.Allow(context.Background(), "user:42")
//	if err != nil {
//		log.Fatal(err)
//	}
//	fmt.Println(res.Allowed, res.Remaining)
//
// The in-memory store is process-local. For a cluster, use the Redis store,
// whose compare-and-swap runs server-side so every instance shares one
// consistent view of each bucket.
package tokenbucket

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// Never is the RetryAfter value used when a bucket can never refill (zero
// refill rate).
const Never = time.Duration(math.MaxInt64)

// Errors returned by the package.
var (
	// ErrInvalidConfig reports a malformed Config.
	ErrInvalidConfig = errors.New("tokenbucket: invalid config")
	// ErrInvalidCost reports a cost that is not a positive finite number.
	ErrInvalidCost = errors.New("tokenbucket: cost must be positive and finite")
	// ErrNilStore reports a nil Store passed to New.
	ErrNilStore = errors.New("tokenbucket: nil store")
	// ErrStoreClosed reports use of a closed store.
	ErrStoreClosed = errors.New("tokenbucket: store is closed")
	// ErrContention reports that a compare-and-swap lost too many races.
	ErrContention = errors.New("tokenbucket: too much contention, retry later")
)

// Config controls a limiter. How the fields are interpreted depends on the
// algorithm:
//
//	                 Capacity       RefillRate          Window
//	token-bucket     bucket size    tokens per second   -
//	leaky-bucket     queue size     drain per second    -
//	fixed-window     requests       -                   window length
//	sliding-window   requests       -                   window length
//	gcra             burst size     requests per second -
type Config struct {
	// Capacity is the bucket size, burst size or per-window request limit.
	Capacity float64
	// RefillRate is the number of units added per second.
	RefillRate float64
	// Window is the window length for windowed algorithms. Zero defaults
	// to one second.
	Window time.Duration
}

// Validate checks the configuration for the given algorithm.
func (c Config) Validate() error {
	if !positiveFinite(c.Capacity) {
		return fmt.Errorf("%w: capacity must be positive and finite, got %v", ErrInvalidConfig, c.Capacity)
	}
	if !nonNegativeFinite(c.RefillRate) {
		return fmt.Errorf("%w: refill rate must be non-negative and finite, got %v", ErrInvalidConfig, c.RefillRate)
	}
	if c.Window < 0 {
		return fmt.Errorf("%w: window must not be negative", ErrInvalidConfig)
	}
	return nil
}

// window returns the effective window for windowed algorithms.
func (c Config) window() time.Duration {
	if c.Window <= 0 {
		return time.Second
	}
	return c.Window
}

func positiveFinite(v float64) bool { return v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v) }
func nonNegativeFinite(v float64) bool {
	return v >= 0 && !math.IsInf(v, 0) && !math.IsNaN(v)
}

// State is the persisted state of one bucket. Which fields are meaningful
// depends on the algorithm:
//
//	                 Level                  Count / PrevCount      UpdatedAt
//	token-bucket     tokens in the bucket   -                      last refill
//	leaky-bucket     queued units           -                      last drain
//	fixed-window     -                      current window count   window start
//	sliding-window   -                      current & previous     window start
//	gcra             TAT offset (seconds)  -                      TAT reference
//
// States are JSON-serialisable so any store can persist them.
type State struct {
	Level     float64   `json:"level"`
	Count     float64   `json:"count"`
	PrevCount float64   `json:"prevCount"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Zero reports whether s is the zero state, i.e. a key that has never been
// seen.
func (s State) Zero() bool { return s.UpdatedAt.IsZero() }

// Result is the outcome of one limiter request.
type Result struct {
	// Allowed reports whether the request may proceed.
	Allowed bool `json:"allowed"`
	// Remaining is the capacity left after the decision.
	Remaining float64 `json:"remaining"`
	// Limit is the configured capacity.
	Limit float64 `json:"limit"`
	// RetryAfter is how long until the request would be allowed. It is
	// Never when the bucket cannot refill.
	RetryAfter time.Duration `json:"-"`
	// ResetAfter is how long until the bucket is full again.
	ResetAfter time.Duration `json:"-"`
	// Cost is the cost of the request.
	Cost float64 `json:"cost"`
}

// RetryAfterSeconds rounds RetryAfter up to whole seconds for Retry-After
// headers, capped at one day. It returns 0 when RetryAfter is zero.
func (r Result) RetryAfterSeconds() int {
	if r.RetryAfter <= 0 {
		return 0
	}
	if r.RetryAfter == Never {
		return 86400
	}
	secs := int(math.Ceil(r.RetryAfter.Seconds()))
	return min(secs, 86400)
}

// ResetAfterSeconds rounds ResetAfter up to whole seconds.
func (r Result) ResetAfterSeconds() int {
	if r.ResetAfter <= 0 {
		return 0
	}
	if r.ResetAfter == Never {
		return 86400
	}
	return min(int(math.Ceil(r.ResetAfter.Seconds())), 86400)
}

// durationForUnits returns how long it takes to accumulate units at rate,
// or Never when rate is zero.
func durationForUnits(rate, units float64) time.Duration {
	if rate <= 0 || units <= 0 {
		return 0
	}
	seconds := units / rate
	if seconds >= float64(math.MaxInt64)/float64(time.Second) {
		return Never
	}
	return time.Duration(math.Ceil(seconds * float64(time.Second)))
}

// elapsedSeconds returns the non-negative seconds between two instants.
func elapsedSeconds(from, to time.Time) float64 {
	if !to.After(from) {
		return 0
	}
	return to.Sub(from).Seconds()
}

// laterOf returns the later of two instants.
func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
