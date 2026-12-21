<div align="center">

<svg width="72" height="72" viewBox="0 0 32 32" fill="none" xmlns="http://www.w3.org/2000/svg">
  <path d="M6 10h20l-2.4 14a3 3 0 0 1-3 2.5H11.4a3 3 0 0 1-3-2.5L6 10z" fill="none" stroke="#191918" stroke-width="1.8"/>
  <path d="M4 10h24" stroke="#191918" stroke-width="1.8" stroke-linecap="round"/>
  <circle cx="13" cy="16" r="1.5" fill="#191918"/>
  <circle cx="19" cy="16" r="1.5" fill="#191918"/>
  <circle cx="16" cy="21" r="1.5" fill="#191918"/>
</svg>

# token bucket

**A production-grade rate limiting toolkit for Go** - five algorithms,
pluggable atomic stores (in-memory and Redis), HTTP middleware with IETF
headers, Prometheus metrics, a REST service and a minimalist console.

[![CI](https://github.com/arnavsharma990/token-bucket/actions/workflows/ci.yml/badge.svg)](https://github.com/arnavsharma990/token-bucket/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.23%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Dependencies](https://img.shields.io/badge/dependencies-zero-success)](#design-principles)
[![Tests](https://img.shields.io/badge/tests-race%20%2B%20fuzz%20%2B%20bench-brightgreen)](#testing)

[Quick start](#quick-start) · [Algorithms](#algorithms) · [Middleware](#http-middleware) · [Redis](#distributed-limiting-with-redis) · [API](#http-api) · [Console](#the-console) · [Docs](docs/)

</div>

---

## Why

Rate limiting looks like ten lines of arithmetic until it meets production:

- a bucket per key, millions of keys, expiring when idle;
- several services sharing one limit, so state must live outside the process;
- hot keys, where naive read-modify-write races over-admit;
- health checks and static assets that must not be limited;
- standard headers so clients and load balancers understand the answer;
- metrics to prove the limiter is neither starving nor over-admitting.

This project handles all of that with the Go standard library only. It began
as a small TypeScript token bucket and was rewritten in Go as a full toolkit:
**five algorithms, two stores, middleware, an API and a console**, all
race-tested and fuzz-tested.

<div align="center">
  <img src="docs/images/console-playground.jpeg" alt="Rate limiting console" width="900">
  <br>
  <sub>The console: simulate an algorithm, then hit a real limiter through the API.</sub>
</div>

---

## Features

| Area | What you get |
| --- | --- |
| **Algorithms** | Token bucket, leaky bucket, fixed window, sliding window, GCRA - one interface, no dependencies |
| **Limiter** | Keyed buckets, weights (cost), prefixes, TTL, injected clock, decision callbacks, bounded CAS retries |
| **Stores** | Sharded in-memory store with a TTL janitor; Redis store over a hand-written RESP client with an atomic Lua CAS |
| **HTTP middleware** | `net/http`, standard `RateLimit-*` headers, `Retry-After`, pluggable key/cost/skip/reject/error handlers, fail-open or fail-closed |
| **Observability** | Prometheus-compatible counters, gauges and histograms; `/metrics` endpoint; structured request logs with IDs |
| **Service** | Named limiters managed at runtime, REST API, churn-free config updates, bucket inspector |
| **Console** | Minimalist zero-dependency dashboard: simulate, inspect, manage |
| **Quality** | Race-tested, fuzz-tested invariants, benchmarks, no dependencies |

## Quick start

**Requirements:** Go 1.23+. Nothing else.

```bash
git clone https://github.com/arnavsharma990/token-bucket.git
cd token-bucket

# Run the service + console on :8080
make run

# Or the library / CLI
go run ./cmd/tbctl demo
go run ./cmd/tbctl algorithms
```

Open <http://localhost:8080>.

## Library

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	tokenbucket "github.com/arnavsharma990/token-bucket"
)

func main() {
	store := tokenbucket.NewMemoryStore()
	defer store.Close()

	limiter, err := tokenbucket.New(store, tokenbucket.Config{
		Capacity:   10, // burst of 10
		RefillRate: 2,  // 2 requests per second sustained
	})
	if err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()
	for i := 0; i < 12; i++ {
		res, err := limiter.Allow(ctx, "user:42")
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("allowed=%v remaining=%.1f retry=%v\n", res.Allowed, res.Remaining, res.RetryAfter)
	}
}
```

Weight expensive requests with `Consume`:

```go
res, err := limiter.Consume(ctx, "user:42", 5) // costs 5 units
```

Pick another algorithm:

```go
limiter, _ := tokenbucket.New(store,
	tokenbucket.Config{Capacity: 100, Window: time.Minute},
	tokenbucket.WithAlgorithm(tokenbucket.SlidingWindow{}),
)
```

## Algorithms

| Algorithm | Name | Shape | Best for |
| --- | --- | --- | --- |
| Token bucket | `token-bucket` | Bursts up to capacity, sustained refill | General purpose, APIs |
| Leaky bucket | `leaky-bucket` | Constant drain, queued smoothing | Protecting slow downstreams |
| Fixed window | `fixed-window` | Count per tumbling window | Cheap aggregate quotas |
| Sliding window | `sliding-window` | Weighted two-counter approximation | Smooth quotas, low memory |
| GCRA | `gcra` | Theoretical arrival time pacing | The smoothest rate, no bursts |

All algorithms are stateless values behind one interface:

```go
type Algorithm interface {
	Name() string
	InitialState(cfg Config, now time.Time) State
	Consume(cfg Config, state State, now time.Time, cost float64) (State, Result)
	Peek(cfg Config, state State, now time.Time) Result
}
```

The math is derived in [docs/ALGORITHMS.md](docs/ALGORITHMS.md).

## HTTP middleware

```go
handler := tokenbucket.RateLimit(limiter,
	tokenbucket.WithKeyFunc(tokenbucket.KeyByForwardedFor),
	tokenbucket.WithRateLimitHeaders(true),
)(mux)

http.ListenAndServe(":8080", handler)
```

Responses carry `RateLimit-Limit`, `RateLimit-Remaining` and
`RateLimit-Reset`; rejected requests get `429` with `Retry-After`. Defaults are
deliberately safe: keys come from the connecting address (never spoofable
headers) and store failures fail **closed** with `503`.

```go
tokenbucket.WithSkip(func(r *http.Request) bool { return r.URL.Path == "/healthz" })
tokenbucket.WithCostFunc(func(r *http.Request) float64 { return 1 })
tokenbucket.WithFailOpen(true)
tokenbucket.WithRejectHandler(myJSON429)
```

## Distributed limiting with Redis

The limiter's updates are optimistic (load → compute → compare-and-swap), so
any shared store that can swap atomically works. The Redis store does the swap
in a Lua script:

```go
store := redis.NewStore(redis.StoreConfig{
	Addr:   "127.0.0.1:6379",
	Prefix: "prod:ratelimit:",
})
defer store.Close()

limiter, _ := tokenbucket.New(store, tokenbucket.Config{Capacity: 100, RefillRate: 20})
```

Every process sharing the Redis instance sees the same buckets. The
in-memory store additionally implements an atomic `Update` fast path, so
single-process deployments avoid retry contention entirely. Details and the
correctness argument are in [docs/STORES.md](docs/STORES.md).

> The RESP client and Lua wiring are tested against an in-process RESP
> server; the script itself is verified against real Redis by the integration
> test (`TB_REDIS_ADDR=... go test ./store/redis/ -run Integration`).

## HTTP API

`ratelimitd` serves the JSON API, the console and metrics on one port.

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/health` | Liveness and version |
| `GET` | `/api/v1/algorithms` | Algorithm metadata for UIs |
| `GET` | `/api/v1/limiters` | List named limiters |
| `POST` | `/api/v1/limiters` | Create or update a limiter |
| `GET`/`DELETE` | `/api/v1/limiters/{name}` | Inspect or remove |
| `POST` | `/api/v1/limiters/{name}/check` | Spend tokens `{key, cost}` |
| `GET` | `/api/v1/limiters/{name}/peek?key=` | Dry-run decision |
| `POST` | `/api/v1/limiters/{name}/reset` | Drop a bucket |
| `GET` | `/api/v1/limiters/{name}/buckets` | Inspect live buckets |
| `GET` | `/api/v1/stats` | Aggregate counters |
| `GET` | `/api/v1/simulate` | Deterministic request-pattern simulation |
| `GET` | `/metrics` | Prometheus exposition |

```bash
curl -X POST localhost:8080/api/v1/limiters \
  -d '{"name":"api","algorithm":"token-bucket","capacity":10,"refillRate":2}'

curl -X POST localhost:8080/api/v1/limiters/api/check \
  -d '{"key":"user:42","cost":1}'
# {"limiter":"api","key":"user:42","allowed":true,"remaining":9,...}
```

Full reference: [docs/API.md](docs/API.md).

## The console

Zero-dependency dashboard embedded in the server binary.

| Playground | Limiters |
| --- | --- |
| ![Playground](docs/images/console-playground.jpeg) | ![Limiters](docs/images/console-limiters.jpeg) |

| Buckets |
| --- |
| ![Buckets](docs/images/console-buckets.jpeg) |

- **Playground** - pick an algorithm, tune capacity/refill/window/cost, run a
  request pattern, and read the token timeline with allowed/denied markers.
  Below it, send real bursts through the API and watch the bucket gauge.
- **Limiters** - manage named limiters and their configuration.
- **Buckets** - inspect live buckets with level bars, window counts, TTLs and
  per-bucket reset.

## CLI

```
tbctl demo        ASCII timeline of decisions for a request pattern
tbctl check       one check against a limiter
tbctl simulate    summary of allowed/denied/retry for a pattern
tbctl bench       throughput of the memory-backed limiter
tbctl algorithms  list the built-in algorithms
```

```bash
tbctl demo -algorithm token-bucket -capacity 10 -refill 1 -requests 30
tbctl bench -iters 500000 -keys 256
```

## Service configuration

| Flag | Default | Meaning |
| --- | --- | --- |
| `-addr` | `:8080` | Listen address |
| `-algorithm` | `token-bucket` | Algorithm of the seeded limiter |
| `-capacity` | `100` | Seeded capacity |
| `-refill` | `10` | Seeded refill per second |
| `-window` | `1m` | Window for windowed algorithms |
| `-ttl` | `10m` | Idle bucket TTL |
| `-log-level` | `info` | `debug`, `info`, `warn`, `error` |

Docker:

```bash
docker build -t ratelimit .
docker run --rm -p 8080:8080 ratelimit
```

## Architecture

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
        LIM["Limiter<br/>algorithm + config + TTL"]
        ST[("Store<br/>memory (sharded) or Redis")]
        MET["metrics registry"]

        API --> SVC
        SVC --> LIM
        LIM --> ST
        API --> MET
    end

    UI --> API
    OPS --> API
    CLI -.-> LIM
    SDK --> LIM
```

Placement of a request:

```
key ──► Load state ──► Algorithm.Consume ──► CompareAndSwap ──► decision
             ▲                                     │
             └────────── retry on lost CAS ────────┘
```

The design and concurrency model are described in
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Design principles

1. **Zero dependencies.** Standard library only - small supply chain, easy
   audits, no version conflicts for embedders.
2. **Algorithm-agnostic stores.** Optimistic CAS keeps every algorithm
   working on every backend; stores can opt into a faster atomic `Update`.
3. **Honest concurrency.** Every exported type documents its locking
   contract; the whole suite runs under `-race`.
4. **Safe defaults.** Fail closed, key by peer address, cap allocations.
5. **Determinism for testing.** Clocks are injectable and simulations are
   pure functions of their inputs.

## Performance

Apple M1, Go 1.27 (`go test -bench . -benchmem`):

| Benchmark | ns/op | allocs/op |
| --- | ---: | ---: |
| `Allow` (memory store, one key) | 254.9 | 1 |
| `Allow` parallel (8 P) | 332.5 | 1 |
| `Allow` (1024 keys) | 261.7 | 1 |
| Token bucket algorithm | 38.2 | 0 |
| Leaky bucket algorithm | 40.2 | 0 |
| Fixed window algorithm | 50.6 | 0 |
| Sliding window algorithm | 56.1 | 0 |
| GCRA algorithm | 51.5 | 0 |
| Memory store CAS | 101.0 | 0 |

The algorithm itself is allocation-free; the single allocation in `Allow`
comes from the callback handed to the store's atomic update. Numbers and
methodology live in [docs/BENCHMARKS.md](docs/BENCHMARKS.md).

## Testing

```bash
make test    # unit tests
make race    # race detector across packages
make fuzz    # 10s per fuzz target
make bench   # benchmarks
make cover   # HTML coverage
```

- Unit tests for every package, including the HTTP handler and the RESP
  client against an in-process RESP server.
- Fuzz targets for algorithm invariants (including backwards clocks),
  memory-store CAS linearisability and end-to-end limiter behaviour.
- Concurrency stress tests: 200 goroutines against one bucket admit exactly
  the capacity.
- An integration test for real Redis, skipped unless `TB_REDIS_ADDR` is set.

## Project layout

```
token-bucket/
├── bucket.go algorithm.go limiter.go store.go memory.go middleware.go simulate.go errors
├── algorithm_*.go            # the five algorithms
├── *_test.go                 # unit, fuzz and benchmark suites
├── pkg/
│   ├── service/              # named limiter manager
│   ├── api/                  # HTTP server and tests
│   └── metrics/              # Prometheus-compatible registry
├── store/redis/              # RESP client, Lua CAS store, tests
├── cmd/
│   ├── ratelimitd/           # server daemon
│   └── tbctl/                # CLI
├── web/                      # minimalist console (embedded)
├── docs/                     # architecture, algorithms, API, stores, benchmarks
└── .github/workflows/        # CI
```

## Documentation

| Document | Contents |
| --- | --- |
| [docs/ALGORITHMS.md](docs/ALGORITHMS.md) | The five algorithms with formulas and trade-offs |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Layers, concurrency, request flow |
| [docs/STORES.md](docs/STORES.md) | Store contract, memory vs Redis, CAS correctness |
| [docs/API.md](docs/API.md) | Complete HTTP reference |
| [docs/BENCHMARKS.md](docs/BENCHMARKS.md) | Numbers and methodology |
| [CHANGELOG.md](CHANGELOG.md) | Release history |

## Roadmap

- [ ] gRPC interceptor (needs a proto module - tracked for a future major)
- [ ] Redis cluster/Sentinel address discovery
- [ ] Tiered limits (per-second + per-day) in one limiter
- [ ] Quota persistence snapshots for the memory store
- [ ] OpenTelemetry metrics exporter

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) and the
[Code of Conduct](CODE_OF_CONDUCT.md).

## License

MIT - see [LICENSE](LICENSE).

<div align="center">
<sub>Built with Go, the standard library, and an unreasonable number of bucket diagrams.</sub>
</div>
