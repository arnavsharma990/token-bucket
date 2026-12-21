# Contributing

Thanks for helping! Contributions of every size are welcome - docs, tests,
algorithms or stores.

## Setup

```bash
git clone https://github.com/arnavsharma990/token-bucket.git
cd token-bucket
go version        # 1.23+
make test
make race
make run          # service + console on :8080
```

No dependencies to install: everything uses the Go standard library, and the
console needs no build step.

## Targets

| Target | What it does |
| --- | --- |
| `make fmt` | Format Go code |
| `make vet` | `go vet ./...` |
| `make lint` | vet + gofmt check + JS syntax check |
| `make test` | Unit tests |
| `make race` | Race-detector suite |
| `make fuzz` | 10 s per fuzz target |
| `make bench` | Benchmarks with allocation reporting |
| `make cover` | HTML coverage report |
| `make build` | Build `bin/ratelimitd` and `bin/tbctl` |
| `make docker` | Build the container image |

## Ground rules

1. **No external dependencies.** `go.mod` must stay dependency-free.
2. **Race-clean.** `go test -race ./...` must pass.
3. **Test behaviour.** New algorithm code needs edge-case tests (zero
   capacity, backwards clocks, fractional costs); store code needs CAS
   linearisability tests.
4. **Document exported API.** Every exported identifier has a doc comment.
5. **Keep docs honest.** Update `docs/` and `CHANGELOG.md` when semantics
   change; benchmark claims need measurements.

## Adding an algorithm

1. Implement `tokenbucket.Algorithm` in a new `algorithm_*.go`.
2. Register it in `algorithms` (see `algorithm.go`).
3. Add unit tests for burst, refill, denial and clock skew.
4. Add it to `docs/ALGORITHMS.md` and the README table.

## Adding a store

Implement `tokenbucket.Store` (see `docs/STORES.md`), plus `Update` if your
backend can do a transactional read-modify-write. Run the shared behaviour
tests under `-race` and, if the backend is external, guard integration tests
with an environment variable that skips by default.

## Pull requests

- Branch from `main`; keep commits focused with conventional messages
  (`feat:`, `fix:`, `test:`, `docs:`, `refactor:`, `perf:`, `chore:`).
- Explain what changed and why, and how you tested it.
- CI must be green: formatting, vet, race tests, build, console syntax.

## Code of conduct

Participation is governed by [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
