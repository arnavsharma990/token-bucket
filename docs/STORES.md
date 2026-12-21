# Stores

The `Store` contract is what makes the limiter correct across goroutines,
processes and machines. This document explains the contract, both
implementations and how to add another backend.

## The contract

```go
type Store interface {
    Load(ctx context.Context, key string) (state State, ok bool, err error)

    CompareAndSwap(ctx context.Context, key string, old State, oldOK bool,
        next State, ttl time.Duration) (swapped bool, err error)

    Delete(ctx context.Context, key string) error
}
```

Rules every implementation must satisfy:

1. **Atomic CAS per key.** If two `CompareAndSwap` calls race with the same
   `old`, at most one returns `true`.
2. **Absence is a value.** `oldOK == false` means "succeed only if the key is
   absent or expired".
3. **`old` comes from `Load`.** States are compared exactly - including the
   timestamp - so a state reconstructed from JSON will not match. The limiter
   always passes what `Load` returned.
4. **TTL is applied on write.** `ttl > 0` expires the key after that long;
   `0` means the store's default policy.
5. **Contexts are honoured.** Blocking operations abort on cancellation or
   deadline.

The limiter's loop on top of it is:

```
Load ─► Consume ─► CompareAndSwap ─(lost)─► retry
                       │(won)
                       ▼
                    decision
```

Because the algorithm runs in Go (not in the store), **every algorithm works
on every store** - the store only needs to swap values atomically.

### Optional capabilities

| Interface | Method | Used for |
| --- | --- | --- |
| `Mutator` | `Update(ctx, key, ttl, fn)` | One-lock read-modify-write; removes retry contention |
| `Inspector` | `Entries() []Entry` | Console bucket table |
| `Closer` | `Close() error` | Releasing pools and janitors |

## MemoryStore

```go
store := tokenbucket.NewMemoryStore(
    tokenbucket.WithMemoryShards(64),          // power of two
    tokenbucket.WithMemoryTTL(10*time.Minute),  // fallback expiry
    tokenbucket.WithMemoryJanitorInterval(time.Minute),
)
defer store.Close()
```

- **Sharded:** 64 shards selected by FNV-1a of the key, so unrelated keys never
  share a lock. Access is `O(1)` expected.
- **TTL:** entries expire lazily on access and are swept by a janitor
  goroutine (`Close` stops it).
- **`Update` fast path:** the whole read-modify-write runs under one shard
  lock. Under heavy concurrency on a hot key this serialises instead of
  racing, which is why `Allow` does not return contention errors with the
  memory store.
- **Introspection:** `Entries()`, `Len()`, `Purge()`.
- **Scope:** process-local. Two instances of a service do not share limits.

## RedisStore

```go
store := redis.NewStore(redis.StoreConfig{
    Addr:     "127.0.0.1:6379",
    Password: "",
    DB:       0,
    Prefix:   "prod:ratelimit:",
})
defer store.Close()
```

- **RESP2 client** implemented from scratch (`store/redis/client.go`):
  pooled TCP connections, deadlines from the context, one retry on network
  errors, typed server errors.
- **CAS in Lua** (`store/redis/scripts.go`): `GET`, compare, `SET`,
  `PEXPIRE` - executed atomically by Redis.
- **State encoding:** JSON of `State`; the same bytes are compared, so any
  client of this library interoperates.
- **Prefixes** namespace environments or limiters sharing one Redis.
- **Timeouts:** a Redis outage surfaces as an error to the limiter; the
  caller decides fail-open or fail-closed (the middleware defaults to 503).

Operational notes:

- Use one Redis per environment or `Prefix` per tenant.
- Every check is one `EVAL`; at ~50 µs per round trip a single Redis serves
  tens of thousands of checks per second per connection pool.
- Under extreme contention the limiter retries; tune `WithMaxRetries` if
  needed.
- The Lua script is exercised by the integration test against a real server:

  ```bash
  TB_REDIS_ADDR=127.0.0.1:6379 go test ./store/redis/ -run Integration -v
  ```

  The unit tests run the client and store against an in-process RESP server,
  verifying command encoding, pooling, expiry and CAS wiring without Redis.

## Memory vs Redis

| | Memory | Redis |
| --- | --- | --- |
| Scope | One process | Many processes / machines |
| Latency | ~250 ns | ~50 µs (network) |
| Contention handling | `Update` fast path | CAS retries |
| Durability | None | Configurable |
| Ops burden | None | A Redis deployment |
| Best for | Single-binary services, tests, edge | Horizontally scaled services |

## Writing another store

Implement the three methods for your backend (DynamoDB, Postgres, etcd, ...):

1. `Load` reads and decodes the state; return `ok=false` when absent/expired.
2. `CompareAndSwap` must be atomic - a conditional write, transaction or
   script, exactly like the Redis one.
3. `Delete` removes the key.

Optional: `Update` if your backend can run a read-modify-write transaction in
one round trip; `Entries` for the console.

Test it against the shared behaviour suite in the root package's store tests
(round trip, stale CAS loses, absent CAS, TTL, prefix isolation) and run it
under `-race`.
