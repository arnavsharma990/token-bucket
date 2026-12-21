# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## v0.2.0

The TypeScript token bucket is rewritten in Go and grows into a full rate
limiting toolkit.

### Added - core

- `Limiter` with keyed buckets, weighted costs, key prefixes, idle TTL,
  injectable clock, decision callbacks and bounded compare-and-swap retries.
- Five algorithms behind one interface: token bucket (default), leaky
  bucket, fixed window, sliding window and GCRA.
- `Store` contract for atomic bucket persistence, with an in-memory
  implementation that is sharded (64 shards), TTL-aware (lazy expiry plus a
  janitor) and offers an atomic `Update` fast path and introspection.
- `net/http` middleware with IETF `RateLimit-*` headers, `Retry-After`,
  configurable key/cost/skip/reject/error handlers and explicit fail-open or
  fail-closed behaviour.
- Deterministic `Simulate` helper for capacity planning.

### Added - distributed and operational

- Redis-backed store: a RESP2 client written from scratch (pooled
  connections, deadlines, retry on network errors) and an atomic Lua
  compare-and-swap with key TTL. Integration test runs against real Redis
  when `TB_REDIS_ADDR` is set.
- `pkg/metrics`: dependency-free Prometheus-compatible counters, gauges and
  histograms.
- `pkg/service`: manager of named limiters with counters and bucket
  inspection.
- `pkg/api`: JSON REST API, middleware (recovery, CORS, request IDs,
  structured logs), `/metrics` and the embedded console.
- `cmd/ratelimitd`: server daemon with graceful shutdown.
- `cmd/tbctl`: CLI for demos, single checks, simulations, benchmarks and
  algorithm discovery.
- `web/`: minimalist zero-dependency console - simulation timeline, live
  burst testing, limiter management and bucket inspection.

### Changed

- Repository now depends on the Go standard library only.
- The TypeScript implementation (`src/`, `test/`) is superseded by the Go
  packages; history retains it.

### Fixed

- Sliding-window decisions could report a tiny negative `remaining` after
  floating-point subtraction; it is now clamped (found by fuzzing).
- Hot-key contention under parallel load could exhaust CAS retries; the
  memory store's atomic `Update` removes the retry loop entirely.

### Testing

- Unit tests for every package, HTTP-level tests, a RESP fake server, race
  detector across the suite, fuzz targets for algorithm invariants, store
  linearisability and end-to-end limiter behaviour, and benchmarks.

## v0.1.0

- Token bucket with time-based refill and retry-after calculation.
- Pluggable async store with an atomic in-memory implementation.
- Keyed limiter and express-style middleware with rate limit headers.
