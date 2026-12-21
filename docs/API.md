# HTTP API reference

`ratelimitd` serves this JSON API, the console and Prometheus metrics on one
port (default `:8080`).

```bash
go run ./cmd/ratelimitd -addr :8080
```

## Conventions

- All bodies are JSON. Unknown fields are rejected (`400`).
- Durations in JSON are milliseconds (`retryAfterMs`, `resetAfterMs`,
  `windowMs`, `ttlMs`). `-1` means "never" (a bucket that cannot refill).
- Errors share one envelope:

```json
{"error": {"code": "not_found", "message": "service: limiter not found: api"}}
```

| Code | Status | Meaning |
| --- | --- | --- |
| `invalid_request` | 400 | Malformed JSON, unknown field, bad parameter or config |
| `not_found` | 404 | Unknown API path, limiter or bucket |
| `conflict` | 409 | Reserved for future use |
| `contention` | 503 | Too many lost compare-and-swaps |
| `internal` | 500 | Unexpected server error |

Every response carries `X-Request-Id` (echoed from the request when given).

---

## Health and metadata

### `GET /api/v1/health`

```json
{"status":"ok","version":"0.2.0","commit":"abc1234","uptime":"1h2m3s","mode":"live"}
```

### `GET /api/v1/info`

```json
{
  "version": "0.2.0",
  "commit": "abc1234",
  "goVersion": "go1.23.4",
  "platform": "linux/amd64",
  "started": "2026-12-21T10:00:00Z",
  "uptimeSeconds": 3723.5
}
```

### `GET /api/v1/algorithms`

Metadata for building UIs:

```json
[
  {"name":"token-bucket","title":"Token bucket","description":"...","usesWindow":false,"usesRate":true},
  {"name":"fixed-window","title":"Fixed window","description":"...","usesWindow":true,"usesRate":false}
]
```

---

## Limiters

A limiter is a named `(algorithm, capacity, refill, window)` tuple. All names
share one store; each gets its own key prefix.

### `GET /api/v1/limiters`

```json
[
  {
    "name": "api",
    "algorithm": "token-bucket",
    "capacity": 100,
    "refillRate": 10,
    "windowMs": 0,
    "ttlMs": 600000,
    "createdAt": "2026-12-21T10:00:00Z",
    "requests": 42,
    "allowed": 40,
    "denied": 2,
    "errors": 0,
    "buckets": 3
  }
]
```

### `POST /api/v1/limiters`

Create or reconfigure. Saving an existing name replaces its configuration and
**clears its buckets** (lifetime counters are preserved).

```bash
curl -X POST localhost:8080/api/v1/limiters \
  -d '{"name":"api","algorithm":"token-bucket","capacity":100,"refillRate":10,"ttlMs":600000}'
```

Fields: `name` (required, `[A-Za-z0-9][A-Za-z0-9:_-]{0,63}`), `algorithm`
(default token-bucket), `capacity` (required, > 0), `refillRate` (≥ 0),
`windowMs` (windowed algorithms), `ttlMs` (idle bucket lifetime, default
10 minutes).

Returns `201` with the limiter object.

### `GET /api/v1/limiters/{name}`

The limiter object, or `404`.

### `DELETE /api/v1/limiters/{name}`

Removes the limiter and its buckets. `204`, or `404`.

---

## Checks

### `POST /api/v1/limiters/{name}/check`

Spends `cost` (default 1) from `key`'s bucket.

```bash
curl -X POST localhost:8080/api/v1/limiters/api/check \
  -d '{"key":"user:42","cost":1}'
```

```json
{
  "limiter": "api",
  "key": "user:42",
  "algorithm": "token-bucket",
  "allowed": true,
  "remaining": 98.7,
  "limit": 100,
  "cost": 1,
  "retryAfterMs": 0,
  "resetAfterMs": 130
}
```

Keys are opaque strings; empty keys are a valid bucket. Cost must be a
positive finite number.

### `GET /api/v1/limiters/{name}/peek?key=...`

The same shape without consuming anything.

### `POST /api/v1/limiters/{name}/reset`

```bash
curl -X POST localhost:8080/api/v1/limiters/api/reset -d '{"key":"user:42"}'
# {"key":"user:42","reset":true}
```

### `GET /api/v1/limiters/{name}/buckets`

Live buckets of the limiter, sorted by key:

```json
[
  {
    "key": "user:42",
    "level": 98.7,
    "count": 0,
    "prevCount": 0,
    "updatedAt": "2026-12-21T14:30:00Z",
    "expiresAt": "2026-12-21T14:40:00Z"
  }
]
```

---

## Statistics

### `GET /api/v1/stats`

```json
{
  "limiters": 2,
  "buckets": 5,
  "requests": 120,
  "allowed": 110,
  "denied": 10,
  "errors": 0,
  "algorithms": ["token-bucket", "sliding-window"]
}
```

---

## Simulation

### `GET /api/v1/simulate`

Replays a request pattern against a **fresh** bucket - no store, no side
effects - and returns every step plus a summary.

| Parameter | Default | Bounds |
| --- | --- | --- |
| `algorithm` | `token-bucket` | any registered name |
| `capacity` | 10 | (0, 1e9] |
| `refillRate` | 1 | [0, 1e9] |
| `windowMs` | 1000 | [0, 1 day] |
| `requests` | 40 | [1, 5000] |
| `intervalMs` | 100 | [0, 60000] |
| `cost` | 1 | > 0 |

```json
{
  "config": {
    "algorithm": "token-bucket", "capacity": 10, "refillRate": 1,
    "windowMs": 1000, "requests": 40, "intervalMs": 100, "cost": 1
  },
  "steps": [
    {"index": 0, "atMs": 0, "allowed": true, "remaining": 9, "retryAfterMs": 0},
    {"index": 1, "atMs": 100, "allowed": true, "remaining": 8.1, "retryAfterMs": 0}
  ],
  "summary": {"allowed": 13, "denied": 27, "finalRemaining": 0.9, "peakRetryMs": 800}
}
```

---

## Metrics

### `GET /metrics`

Prometheus text exposition (`text/plain; version=0.0.4`):

```
# HELP ratelimit_requests_total Limiter checks
# TYPE ratelimit_requests_total counter
ratelimit_requests_total 120
# HELP ratelimit_buckets Live buckets across all limiters
# TYPE ratelimit_buckets gauge
ratelimit_buckets 5
```

Metrics: `ratelimit_requests_total`, `ratelimit_allowed_total`,
`ratelimit_denied_total`, `ratelimit_errors_total`, `ratelimit_buckets`.

---

## Console

`GET /` serves the console; `/styles.css`, `/app.js` and `/favicon.svg` are
its assets - all embedded in the binary.
