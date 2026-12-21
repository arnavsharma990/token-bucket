package tokenbucket

import (
	"context"
	"fmt"
	"time"
)

// Defaults for a Limiter.
const (
	// DefaultTTL is how long an idle bucket is kept.
	DefaultTTL = 10 * time.Minute
	// DefaultMaxRetries bounds compare-and-swap retries per request.
	DefaultMaxRetries = 16
)

// Limiter applies one algorithm and configuration to many keyed buckets
// through a Store. It is safe for concurrent use.
type Limiter struct {
	store      Store
	cfg        Config
	algo       Algorithm
	ttl        time.Duration
	prefix     string
	clock      func() time.Time
	maxRetries int
	onDecision func(key string, res Result)
}

// Option customises a Limiter.
type Option func(*Limiter)

// WithAlgorithm selects the limiting algorithm (default token bucket).
func WithAlgorithm(a Algorithm) Option {
	return func(l *Limiter) {
		if a != nil {
			l.algo = a
		}
	}
}

// WithTTL sets how long idle buckets live after their last update.
func WithTTL(ttl time.Duration) Option {
	return func(l *Limiter) { l.ttl = ttl }
}

// WithPrefix namespaces all keys in the store, e.g. per environment or per
// named limiter when several share one store.
func WithPrefix(prefix string) Option {
	return func(l *Limiter) { l.prefix = prefix }
}

// WithClock overrides the clock (for tests).
func WithClock(now func() time.Time) Option {
	return func(l *Limiter) {
		if now != nil {
			l.clock = now
		}
	}
}

// WithMaxRetries bounds CAS retries under contention.
func WithMaxRetries(n int) Option {
	return func(l *Limiter) {
		if n > 0 {
			l.maxRetries = n
		}
	}
}

// WithOnDecision registers a callback invoked after every successful
// decision, useful for metrics and auditing.
func WithOnDecision(fn func(key string, res Result)) Option {
	return func(l *Limiter) { l.onDecision = fn }
}

// New returns a limiter. The store must be non-nil and the config valid.
func New(store Store, cfg Config, opts ...Option) (*Limiter, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	l := &Limiter{
		store:      store,
		cfg:        cfg,
		algo:       TokenBucket{},
		ttl:        DefaultTTL,
		clock:      time.Now,
		maxRetries: DefaultMaxRetries,
	}
	for _, opt := range opts {
		opt(l)
	}
	return l, nil
}

// Config returns the limiter's configuration.
func (l *Limiter) Config() Config { return l.cfg }

// Algorithm returns the limiter's algorithm.
func (l *Limiter) Algorithm() Algorithm { return l.algo }

// TTL returns the idle bucket lifetime.
func (l *Limiter) TTL() time.Duration { return l.ttl }

// Allow spends one unit on key.
func (l *Limiter) Allow(ctx context.Context, key string) (Result, error) {
	return l.Consume(ctx, key, 1)
}

// Consume spends cost on key and returns the decision. Stores that offer an
// atomic Update run it in one shot; otherwise the limiter retries the
// load-compute-swap cycle, returning ErrContention after maxRetries losses.
func (l *Limiter) Consume(ctx context.Context, key string, cost float64) (Result, error) {
	if !positiveFinite(cost) {
		return Result{}, ErrInvalidCost
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	fullKey := l.prefix + key

	if updater, ok := l.store.(Mutator); ok {
		res, err := updater.Update(ctx, fullKey, l.ttl, func(prev State, ok bool) (State, Result) {
			now := l.clock()
			if !ok {
				prev = l.algo.InitialState(l.cfg, now)
			}
			return l.algo.Consume(l.cfg, prev, now, cost)
		})
		if err != nil {
			return Result{}, fmt.Errorf("tokenbucket: update %q: %w", fullKey, err)
		}
		if l.onDecision != nil {
			l.onDecision(key, res)
		}
		return res, nil
	}

	for attempt := 0; attempt < l.maxRetries; attempt++ {
		prev, ok, err := l.store.Load(ctx, fullKey)
		if err != nil {
			return Result{}, fmt.Errorf("tokenbucket: load %q: %w", fullKey, err)
		}
		now := l.clock()
		if !ok {
			prev = l.algo.InitialState(l.cfg, now)
		}
		next, res := l.algo.Consume(l.cfg, prev, now, cost)
		swapped, err := l.store.CompareAndSwap(ctx, fullKey, prev, ok, next, l.ttl)
		if err != nil {
			return Result{}, fmt.Errorf("tokenbucket: swap %q: %w", fullKey, err)
		}
		if swapped {
			if l.onDecision != nil {
				l.onDecision(key, res)
			}
			return res, nil
		}
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
	}
	return Result{}, ErrContention
}

// Peek reports the decision a unit-cost Consume would make, without
// changing the bucket.
func (l *Limiter) Peek(ctx context.Context, key string) (Result, error) {
	fullKey := l.prefix + key
	state, ok, err := l.store.Load(ctx, fullKey)
	if err != nil {
		return Result{}, fmt.Errorf("tokenbucket: load %q: %w", fullKey, err)
	}
	now := l.clock()
	if !ok {
		state = l.algo.InitialState(l.cfg, now)
	}
	return l.algo.Peek(l.cfg, state, now), nil
}

// Reset deletes the bucket for key, restoring its initial state.
func (l *Limiter) Reset(ctx context.Context, key string) error {
	return l.store.Delete(ctx, l.prefix+key)
}
