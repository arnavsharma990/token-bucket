package tokenbucket

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// MemoryStore is a sharded, process-local Store with TTL eviction. Sharding
// keeps lock contention low under many concurrent keys.
type MemoryStore struct {
	shards          []memoryShard
	mask            uint64
	ttl             time.Duration
	now             func() time.Time
	janitorInterval time.Duration
	stop            chan struct{}
	closeOnce       sync.Once
	closed          atomic.Bool
	wg              sync.WaitGroup
}

type memoryShard struct {
	mu      sync.Mutex
	entries map[string]memoryEntry
}

type memoryEntry struct {
	state     State
	expiresAt time.Time
}

// MemoryOption customises a MemoryStore.
type MemoryOption func(*MemoryStore)

// WithMemoryShards sets the number of shards (rounded up to a power of two).
func WithMemoryShards(n int) MemoryOption {
	return func(s *MemoryStore) {
		shards := 1
		for shards < n {
			shards <<= 1
		}
		s.shards = make([]memoryShard, shards)
		s.mask = uint64(shards - 1)
	}
}

// WithMemoryTTL sets the fallback expiry applied when a write passes no TTL.
func WithMemoryTTL(ttl time.Duration) MemoryOption {
	return func(s *MemoryStore) { s.ttl = ttl }
}

// WithMemoryJanitorInterval sets how often expired entries are swept. Zero
// disables the background janitor (expired entries are still dropped lazily).
func WithMemoryJanitorInterval(d time.Duration) MemoryOption {
	return func(s *MemoryStore) { s.janitorInterval = d }
}

// WithMemoryClock overrides the clock (for tests).
func WithMemoryClock(now func() time.Time) MemoryOption {
	return func(s *MemoryStore) { s.now = now }
}

// NewMemoryStore returns a ready store with 64 shards and a one-minute
// janitor. Call Close when done to stop the janitor.
func NewMemoryStore(opts ...MemoryOption) *MemoryStore {
	s := &MemoryStore{
		ttl:             0,
		now:             time.Now,
		janitorInterval: time.Minute,
		stop:            make(chan struct{}),
	}
	WithMemoryShards(64)(s)
	for _, opt := range opts {
		opt(s)
	}
	for i := range s.shards {
		s.shards[i].entries = make(map[string]memoryEntry)
	}
	if s.janitorInterval > 0 {
		s.wg.Add(1)
		go s.janitor()
	}
	return s
}

// shardFor picks the shard owning key.
func (s *MemoryStore) shardFor(key string) *memoryShard {
	h := fnv64a(key)
	return &s.shards[h&s.mask]
}

// Load implements Store.
func (s *MemoryStore) Load(_ context.Context, key string) (State, bool, error) {
	if s.closed.Load() {
		return State{}, false, ErrStoreClosed
	}
	shard := s.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	entry, ok := shard.entries[key]
	if !ok {
		return State{}, false, nil
	}
	if s.expired(entry) {
		delete(shard.entries, key)
		return State{}, false, nil
	}
	return entry.state, true, nil
}

// CompareAndSwap implements Store.
func (s *MemoryStore) CompareAndSwap(_ context.Context, key string, old State, oldOK bool, next State, ttl time.Duration) (bool, error) {
	if s.closed.Load() {
		return false, ErrStoreClosed
	}
	shard := s.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	entry, exists := shard.entries[key]
	if exists && s.expired(entry) {
		delete(shard.entries, key)
		exists = false
	}
	if oldOK {
		// State must be exactly what Load returned; time.Time equality
		// includes the monotonic reading, so reconstructing it from JSON
		// intentionally fails the swap.
		if !exists || entry.state != old {
			return false, nil
		}
	} else if exists {
		return false, nil
	}

	expires := time.Time{}
	if ttl <= 0 {
		ttl = s.ttl
	}
	if ttl > 0 {
		expires = s.now().Add(ttl)
	}
	shard.entries[key] = memoryEntry{state: next, expiresAt: expires}
	return true, nil
}

// Delete implements Store.
func (s *MemoryStore) Delete(_ context.Context, key string) error {
	if s.closed.Load() {
		return ErrStoreClosed
	}
	shard := s.shardFor(key)
	shard.mu.Lock()
	delete(shard.entries, key)
	shard.mu.Unlock()
	return nil
}

// Update implements Mutator: the read-modify-write runs under one shard lock,
// so concurrent updates of the same key serialise instead of racing.
func (s *MemoryStore) Update(_ context.Context, key string, ttl time.Duration, fn func(prev State, ok bool) (State, Result)) (Result, error) {
	if s.closed.Load() {
		return Result{}, ErrStoreClosed
	}
	if ttl <= 0 {
		ttl = s.ttl
	}

	shard := s.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	entry, exists := shard.entries[key]
	if exists && s.expired(entry) {
		delete(shard.entries, key)
		exists = false
	}

	next, result := fn(entry.state, exists)

	expires := time.Time{}
	if ttl > 0 {
		expires = s.now().Add(ttl)
	}
	shard.entries[key] = memoryEntry{state: next, expiresAt: expires}
	return result, nil
}

// Entries implements Inspector: every live bucket, sorted by key.
func (s *MemoryStore) Entries() []Entry {
	out := make([]Entry, 0)
	for i := range s.shards {
		shard := &s.shards[i]
		shard.mu.Lock()
		for key, entry := range shard.entries {
			if s.expired(entry) {
				delete(shard.entries, key)
				continue
			}
			out = append(out, Entry{Key: key, State: entry.state, ExpiresAt: entry.expiresAt})
		}
		shard.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Len returns the number of live entries.
func (s *MemoryStore) Len() int {
	return len(s.Entries())
}

// Purge drops every entry.
func (s *MemoryStore) Purge() {
	for i := range s.shards {
		shard := &s.shards[i]
		shard.mu.Lock()
		shard.entries = make(map[string]memoryEntry)
		shard.mu.Unlock()
	}
}

// Close stops the janitor. The store refuses further operations afterwards.
func (s *MemoryStore) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.stop)
		s.wg.Wait()
	})
	return nil
}

// expired reports whether entry is past its TTL. Callers hold the shard lock.
func (s *MemoryStore) expired(entry memoryEntry) bool {
	return !entry.expiresAt.IsZero() && !s.now().Before(entry.expiresAt)
}

// janitor sweeps expired entries until Close.
func (s *MemoryStore) janitor() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.janitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			for i := range s.shards {
				shard := &s.shards[i]
				shard.mu.Lock()
				for key, entry := range shard.entries {
					if s.expired(entry) {
						delete(shard.entries, key)
					}
				}
				shard.mu.Unlock()
			}
		case <-s.stop:
			return
		}
	}
}

// fnv64a is the FNV-1a 64-bit hash used for shard selection.
func fnv64a(s string) uint64 {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
	)
	h := uint64(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime
	}
	return h
}
