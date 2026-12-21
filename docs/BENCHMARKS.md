# Benchmarks

Absolute numbers are indicative; hardware and Go version matter. Figures
below were measured on:

| | |
| --- | --- |
| CPU | Apple M1 (8 cores) |
| OS | macOS (darwin/arm64) |
| Go | 1.27.4 |
| Command | `go test -run '^$' -bench . -benchmem -benchtime=300ms` |

## Limiter throughput

Capacity 10^9, refill 10^9/s so the bucket never denies - this measures pure
overhead of store + limiter machinery.

```
BenchmarkAllowMemory-8           1260705    254.9 ns/op    24 B/op    1 allocs/op
BenchmarkAllowMemoryParallel-8   1000000    332.5 ns/op    24 B/op    1 allocs/op
BenchmarkAllowManyKeys-8         1376694    261.7 ns/op    24 B/op    1 allocs/op
```

- One bucket, sequential: ~255 ns per decision - a load, the algorithm, and
  one shard-locked write.
- 8 parallel goroutines on the *same* key: ~330 ns and **no contention
  errors**, thanks to the store's atomic `Update` fast path.
- 1024 keys: same cost, proving sharding keeps unrelated keys independent.

The single 24-byte allocation is the callback handed to `Update`. The
algorithms themselves are allocation-free.

## Algorithm cost

```
BenchmarkAlgorithms/token-bucket-8     9367528    38.2 ns/op    0 B/op    0 allocs/op
BenchmarkAlgorithms/leaky-bucket-8     9354627    40.2 ns/op    0 B/op    0 allocs/op
BenchmarkAlgorithms/fixed-window-8     7162183    50.6 ns/op    0 B/op    0 allocs/op
BenchmarkAlgorithms/sliding-window-8   6345982    56.1 ns/op    0 B/op    0 allocs/op
BenchmarkAlgorithms/gcra-8            7028434    51.5 ns/op    0 B/op    0 allocs/op
```

One `Consume` on a hot path is 38-57 ns: the algorithmic floor when you
already hold the state.

## Store cost

```
BenchmarkMemoryStoreCAS-8   3571294   101.0 ns/op   0 B/op   0 allocs/op
```

A compare-and-swap against the sharded memory store, including the map
lookup and TTL bookkeeping.

Redis adds a network round trip (~50-150 µs on a LAN) per check; the memory
store is roughly 500× faster but process-local. See
[STORES.md](STORES.md) for the trade-off.

## Methodology notes

- Every benchmark runs against a warm ring of realistic key strings.
- Parallel benchmarks use `b.RunParallel` with 8 workers.
- `-benchmem` reports allocations per op, which is why the remaining
  allocation is visible instead of hidden in throughput numbers.
- Simulation and API latency are dominated by JSON, not limiting; measure
  them with `GET /api/v1/bench`-style loops or `tbctl bench`.

## Reproducing

```bash
make bench
go test -bench . -benchmem ./...
go run ./cmd/tbctl bench -iters 1000000 -keys 256
```
