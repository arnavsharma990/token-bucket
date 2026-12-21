package tokenbucket

import (
	"context"
	"time"
)

// Store persists bucket state. Implementations must be safe for concurrent
// use and must make CompareAndSwap atomic per key - a single mutex for an
// in-memory store, a Lua script or transaction for a shared one.
//
// The limiter uses optimistic concurrency: it loads a state, computes the
// next one and swaps it in only if nobody else changed it meanwhile. This
// keeps every algorithm working on every store, because the algorithm itself
// runs in Go rather than in the store's query language.
type Store interface {
	// Load returns the state stored under key. ok is false when the key is
	// absent or expired.
	Load(ctx context.Context, key string) (state State, ok bool, err error)

	// CompareAndSwap stores next under key if and only if the current
	// value still equals old. When oldOK is false the swap succeeds only
	// if the key is absent. It reports whether the swap happened. ttl,
	// when positive, expires the key after that long.
	CompareAndSwap(ctx context.Context, key string, old State, oldOK bool, next State, ttl time.Duration) (swapped bool, err error)

	// Delete removes key.
	Delete(ctx context.Context, key string) error
}

// Entry is an introspection record of one stored bucket.
type Entry struct {
	Key       string    `json:"key"`
	State     State     `json:"state"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Inspector is an optional Store capability: enumerating stored buckets.
// The API uses it to power the dashboard's bucket table.
type Inspector interface {
	Entries() []Entry
}

// Mutator is an optional Store capability: a read-modify-write executed
// atomically under one lock (or one transaction). The limiter prefers it over
// the optimistic Load/CompareAndSwap loop when available, eliminating retry
// contention on hot keys.
//
// The callback receives the current state (ok=false when the key is absent
// or expired) and returns the next state plus the decision. Implementations
// must persist the returned state with ttl before returning, and must not
// call back into the store from fn.
type Mutator interface {
	Update(ctx context.Context, key string, ttl time.Duration, fn func(prev State, ok bool) (next State, result Result)) (Result, error)
}

// Closer is an optional Store capability for releasing resources.
type Closer interface {
	Close() error
}
