package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
)

// StoreConfig configures a Redis-backed Store.
type StoreConfig struct {
	// Addr is the Redis address (default 127.0.0.1:6379).
	Addr string
	// Password authenticates when non-empty.
	Password string
	// DB selects a database when non-zero.
	DB int
	// Prefix namespaces every key written by this store.
	Prefix string
	// DialTimeout, IOTimeout and PoolSize are forwarded to the client.
	DialTimeout time.Duration
	IOTimeout   time.Duration
	PoolSize    int
}

var _ tokenbucket.Store = (*Store)(nil)
var _ tokenbucket.Closer = (*Store)(nil)

// Store persists bucket state in Redis. CompareAndSwap runs as a Lua script,
// so the limiter's optimistic updates are atomic across processes.
type Store struct {
	client *Client
	prefix string
}

// NewStore returns a store for cfg.
func NewStore(cfg StoreConfig) *Store {
	client := NewClient(Config{
		Addr:        cfg.Addr,
		Password:    cfg.Password,
		DB:          cfg.DB,
		DialTimeout: cfg.DialTimeout,
		IOTimeout:   cfg.IOTimeout,
		PoolSize:    cfg.PoolSize,
	})
	return &Store{client: client, prefix: cfg.Prefix}
}

// NewStoreWithClient shares an existing client between stores.
func NewStoreWithClient(client *Client, prefix string) *Store {
	return &Store{client: client, prefix: prefix}
}

// key namespaces key.
func (s *Store) key(key string) string { return s.prefix + key }

// Ping checks connectivity.
func (s *Store) Ping(ctx context.Context) error { return s.client.Ping(ctx) }

// Load implements tokenbucket.Store.
func (s *Store) Load(ctx context.Context, key string) (tokenbucket.State, bool, error) {
	reply, err := s.client.Do(ctx, "GET", s.key(key))
	if err != nil {
		return tokenbucket.State{}, false, err
	}
	raw, ok := reply.(string)
	if !ok || raw == "" {
		return tokenbucket.State{}, false, nil
	}
	var state tokenbucket.State
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return tokenbucket.State{}, false, fmt.Errorf("redis: corrupt bucket state for %q: %w", key, err)
	}
	return state, true, nil
}

// CompareAndSwap implements tokenbucket.Store with an atomic Lua script.
func (s *Store) CompareAndSwap(ctx context.Context, key string, old tokenbucket.State, oldOK bool, next tokenbucket.State, ttl time.Duration) (bool, error) {
	oldJSON := ""
	if oldOK {
		raw, err := json.Marshal(old)
		if err != nil {
			return false, fmt.Errorf("redis: marshal old state: %w", err)
		}
		oldJSON = string(raw)
	}
	nextJSON, err := json.Marshal(next)
	if err != nil {
		return false, fmt.Errorf("redis: marshal next state: %w", err)
	}

	ttlMS := int64(0)
	if ttl > 0 {
		ttlMS = ttl.Milliseconds()
	}

	reply, err := s.client.Do(ctx, "EVAL", casScript, "1", s.key(key), oldJSON, string(nextJSON), strconv.FormatInt(ttlMS, 10))
	if err != nil {
		return false, err
	}
	n, ok := reply.(int64)
	if !ok {
		return false, fmt.Errorf("redis: unexpected EVAL reply %v", reply)
	}
	return n == 1, nil
}

// Delete implements tokenbucket.Store.
func (s *Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.Do(ctx, "DEL", s.key(key))
	return err
}

// Close releases the connection pool.
func (s *Store) Close() error { return s.client.Close() }
