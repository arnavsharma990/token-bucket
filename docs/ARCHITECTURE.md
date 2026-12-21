# Architecture

How the toolkit fits together: packages, concurrency, and the life of a
request. The algorithms themselves are covered in [ALGORITHMS.md](ALGORITHMS.md)
and the storage contract in [STORES.md](STORES.md).

## System context

```mermaid
flowchart LR
    subgraph clients["Clients"]
        UI["console (browser)"]
        CLI["tbctl"]
        SDK["Go library users"]
        OPS["curl / Prometheus"]
    end

    subgraph daemon["ratelimitd - single binary"]
        direction TB
        API["HTTP API<br/>recovery · CORS · request IDs · logs"]
        SVC["service.Manager<br/>named limiters · counters"]
        LIM["Limiter<br/>algorithm · config · TTL"]
        ST[("Store<br/>memory (sharded) or Redis")]
        MET["metrics registry"]
        WEB["console assets<br/>(go:embed)"]

        API --> SVC
        SVC --> LIM
        LIM --> ST
        API --> MET
        API --> WEB
    end

    UI --> API
    OPS --> API
    CLI -.-> LIM
    SDK --> LIM
```

Three usage modes share one codebase:

1. **Library** - embed `tokenbucket.Limiter`, the middleware and a store.
2. **Service** - run `ratelimitd` for the API, metrics and console.
3. **CLI** - `tbctl` for offline experiments and benchmarks.

## Package map

| Package | Responsibility | Depends on |
| --- | --- | --- |
| `tokenbucket` (root) | Bucket math, five algorithms, limiter, store contract, memory store, HTTP middleware, simulation | stdlib only |
| `store/redis` | RESP client, connection pool, Lua CAS store | root, stdlib |
| `pkg/service` | Named limiter manager, counters, bucket inspection | root, metrics |
| `pkg/metrics` | Counter/gauge/histogram registry, Prometheus text | stdlib only |
| `pkg/api` | Routes, middleware, JSON layer, embedded console | service, metrics, web |
| `web` | Embedded console assets | stdlib only |
| `cmd/ratelimitd` | Server wiring and graceful shutdown | api, service, metrics, root |
| `cmd/tbctl` | Offline CLI | root |

Dependencies point one way: `cmd → api → service → root`, and
`store/redis → root`. The root package imports no subpackage, so library
users pay only for what they use.

## Concurrency model

| Type | Locking | Notes |
| --- | --- | --- |
| `Limiter` | none | Holds only immutable configuration; all mutable data lives in the store |
| `MemoryStore` | 64 sharded mutexes | `Load`/`CAS`/`Update` lock one shard; the janitor sweeps shard by shard |
| `Redis Store` | server-side | Atomicity from the Lua CAS inside Redis |
| `service.Manager` | `sync.RWMutex` | Lookups copy the limiter pointer under `RLock`, then release it before calling the limiter |
| `metrics.Registry` | `sync.RWMutex` | Registration vs. exposition |
| Counters | `sync/atomic` / own mutex | Per-limiter totals |

Key decisions:

- **Lock ordering is shallow.** `Manager → Store shard`. The manager never
  holds its lock while a potentially blocking store operation runs, so a slow
  Redis round trip cannot stall configuration changes. There is no cycle,
  hence no deadlock.
- **Limiter is stateless.** All state is in `State` values persisted by the
  store, so one limiter serves any number of processes and goroutines.
- **Callbacks run outside locks.** `onDecision` and the store `Update`
  callback's user code are invoked after the decision, never while a store
  lock is held (the algorithm callback is pure and fast by contract).

## The update path

```
Allow(key)
  └─ Consume(key, cost=1)
       ├─ store implements Mutator?
       │    └─ Update(key, ttl, fn): one lock, fn = InitialState? → Consume → persist
       └─ else optimistic loop (up to maxRetries):
            Load(key) → Consume → CompareAndSwap(old, next)
              CAS lost? reload and retry (another writer won)
```

- **`Mutator` fast path** (`MemoryStore`): the read-modify-write runs under a
  single shard lock. No retries, no contention errors.
- **Optimistic path** (Redis and custom stores): CAS makes the update atomic
  across processes. Losing a race is expected and cheap; 16 losses returns
  `ErrContention` rather than spinning forever.

Correctness argument: a token is spent only when the CAS succeeds, and CAS
succeeds only if no other writer changed the state since it was read. Two
concurrent requests can therefore never both spend the same token.

## Request flow - HTTP check

```mermaid
sequenceDiagram
    participant C as Client
    participant M as middleware
    participant H as handleCheck
    participant S as service.Manager
    participant L as Limiter
    participant R as Store

    C->>M: POST /api/v1/limiters/api/check
    M->>H: request (ID, CORS headers)
    H->>S: Check(name, key, cost)
    S->>S: RLock, resolve limiter, unlock
    S->>L: Consume(key, cost)
    L->>R: Load / Update
    R-->>L: state
    L-->>S: Result
    S-->>H: CheckResult (+ counters)
    H-->>C: 200 JSON (X-Request-Id)
```

Middleware order, outermost first: `recoverer → CORS → request ID →
structured logging → mux`.

## Error policy

- **Library / middleware:** store errors surface to the caller; the
  middleware fails **closed** (503) unless `WithFailOpen(true)`.
- **API:** store contention maps to 503, validation to 400, missing limiter
  to 404, everything else to 500 with a JSON error envelope.
- **Infrastructure:** a panicking handler becomes a logged 500, never a
  dropped connection.

## Manager semantics

Each named limiter is a `Limiter` with prefix `name/`, so all names share one
store while staying isolated. Creating or updating a limiter:

1. validates name, algorithm and config;
2. drops existing buckets under the prefix (a config change never inherits incompatible state);
3. preserves lifetime counters and creation time;
4. swaps the entry under the write lock.

`Check` resolves the entry under `RLock`, releases it, then consumes - so a
slow store never blocks limiter management.

## Metrics

`pkg/metrics` is a minimal Prometheus-compatible registry:

| Metric | Type | Meaning |
| --- | --- | --- |
| `ratelimit_requests_total` | counter | Limiter checks |
| `ratelimit_allowed_total` | counter | Allowed requests |
| `ratelimit_denied_total` | counter | Denied requests |
| `ratelimit_errors_total` | counter | Store or validation errors |
| `ratelimit_buckets` | gauge | Live buckets across all limiters |

The gauge is refreshed when `/metrics` is scraped, so it always reflects the
store at exposition time.

## Console

A zero-dependency single page (`web/app.js`) served by the same binary. It
talks to the JSON API only - no client-side ring logic - and every panel is
plain DOM plus one canvas chart. Tabs: Playground (simulate + live bursts),
Limiters, Buckets.

## Deployment

`ratelimitd` is a single static binary; the console is embedded. Flags are
the only configuration, and shutdown drains in-flight requests with a 10 s
deadline on SIGINT/SIGTERM.

```
docker build -t ratelimit .
docker run -p 8080:8080 ratelimit
```

The service is a demo/control plane for the library: for production
deployments embed the limiter in your own service and point it at Redis
(see [STORES.md](STORES.md)).
