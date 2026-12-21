# Algorithms

The five built-in algorithms share one configuration and one state type.
This document derives each one, states what it guarantees and explains when
to pick it.

- [Shared model](#shared-model)
- [Token bucket](#1-token-bucket)
- [Leaky bucket](#2-leaky-bucket)
- [Fixed window](#3-fixed-window)
- [Sliding window](#4-sliding-window)
- [GCRA](#5-gcra)
- [Choosing an algorithm](#choosing-an-algorithm)

## Shared model

```go
type Config struct {
    Capacity   float64       // bucket size, burst, or window limit
    RefillRate float64       // units per second
    Window     time.Duration // windowed algorithms only
}

type State struct {
    Level     float64   // tokens / queue length / TAT offset
    Count     float64   // current window count
    PrevCount float64   // previous window count
    UpdatedAt time.Time // last refill / window start / TAT reference
}
```

Each `Consume(cfg, state, now, cost)` returns the **next state** and a
**decision** (`Allowed`, `Remaining`, `Limit`, `RetryAfter`, `ResetAfter`,
`Cost`). States are plain values, so algorithms are pure functions:
deterministic, allocation-free and trivially persistable.

A request with `cost` larger than `Capacity` can never succeed and reports
`RetryAfter = Never`.

## 1. Token bucket

A bucket holds up to `Capacity` tokens and refills at `RefillRate` tokens per
second. A request spends `cost` tokens.

```
tokens' = min(Capacity, tokens + elapsed × RefillRate)
allowed = tokens' ≥ cost
tokens'' = tokens' − cost          (if allowed)
```

- **Burst:** up to `Capacity` immediately (a fresh bucket is full).
- **Sustained rate:** `RefillRate` requests per second.
- **RetryAfter:** `(cost − tokens) / RefillRate` when denied.
- **ResetAfter:** time to refill the remaining space.

This is the default algorithm: it needs one float and one timestamp, allows
short bursts and enforces a long-run rate.

## 2. Leaky bucket

The same bucket viewed as a queue that drains at a constant rate:

```
level' = max(0, level − elapsed × RefillRate)
allowed = level' + cost ≤ Capacity
level'' = level' + cost           (if allowed)
```

- **No bursts:** the queue length bounds how far ahead of the drain rate work
  can be accepted; the output rate is smoothed to `RefillRate`.
- **RetryAfter:** `(level + cost − Capacity) / RefillRate`.
- **ResetAfter:** time until the queue is empty.

Use it to protect a downstream that must see evenly spaced work.

## 3. Fixed window

Count requests in tumbling windows of length `W`, aligned to the wall clock:

```
if now − windowStart ≥ W:
    windowStart = truncate(now, W); count = 0
allowed = count + cost ≤ Capacity
count += cost                     (if allowed)
```

- **Cheapest** to compute and store.
- **Boundary effect:** a client can send `Capacity` requests at the end of
  one window and `Capacity` again at the start of the next - twice the
  intended rate for an instant. Well known and often acceptable for quotas.

## 4. Sliding window

A two-counter approximation of a true sliding window log. At any moment the
estimated usage is

```
weight  = 1 − (now − windowStart) / W
estimate = PrevCount × weight + Count
```

where `Count` is the current window and `PrevCount` the previous one. A
request is allowed when `estimate + cost ≤ Capacity`, and the current count
increases.

- Smooths the boundary burst: right after a window roll-over the previous
  window still counts at full weight, decaying linearly to zero.
- **Error bound:** it assumes the previous requests were spread uniformly;
  the worst case overestimates by up to `PrevCount × weight`.
- `RetryAfter` estimates when enough previous-window weight will have
  decayed (capped at the window boundary).

## 5. GCRA

The Generic Cell Rate Algorithm tracks the Theoretical Arrival Time (TAT) of
the next conforming request, like a leaky bucket used as a meter:

```
T  = 1 / RefillRate               emission interval (seconds)
τ  = (Capacity − 1) × T           burst tolerance
tat = max(state.TAT, now)

allowed = tat ≤ now + τ
tat'  = tat + cost × T           (if allowed)
retryAfter = tat − τ − now       (if denied)
remaining  = floor((now + τ − tat') / T) + 1
```

- The **smoothest** output: a request is admitted exactly every `T` on
  average, with bursts up to `Capacity`.
- One float (TAT offset) is all the state.
- `Capacity = 1` degenerates to strict pacing - at most one request per `T`.

Zero `RefillRate` is rejected (denies with `Never`) because the burst
tolerance would be infinite.

## Numerical notes

- `elapsed` is clamped at zero, so a clock stepping backwards never creates
  tokens; `UpdatedAt` only moves forward.
- All arithmetic is `float64`; `remaining` is clamped at zero after subtraction
  so round-off can never surface a negative allowance.
- Durations saturate at `Never` (`math.MaxInt64`) when the rate is zero.

## Choosing an algorithm

| Need | Algorithm | Why |
| --- | --- | --- |
| General API limits | Token bucket | Bursts + sustained rate, one number to tune |
| Protect a slow backend | Leaky bucket | Output is paced to the drain rate |
| Cheap daily/monthly quotas | Fixed window | Minimal state, obvious semantics |
| Smoother quotas, low memory | Sliding window | Boundary bursts bounded by one window |
| Exact pacing, telecom-style | GCRA | No window artifacts, smoothest spacing |
| Per-second + per-day tiers | Two limiters | Compose with `CompositeKey` prefixes |

Every algorithm plugs into the same `Limiter`, stores, middleware and API -
switch with `WithAlgorithm(...)` and nothing else changes.
