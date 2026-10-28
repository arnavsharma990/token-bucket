# token-bucket

Token bucket rate limiting for TypeScript with pluggable stores.

```ts
import { MemoryStore, RateLimiter, rateLimit } from "token-bucket";

const limiter = new RateLimiter(new MemoryStore(), { capacity: 10, refillPerSecond: 2 });
const middleware = rateLimit(limiter);
```

## Layout

- `src/bucket.ts` - refill and consume math
- `src/store.ts` - store interface and in-memory implementation
- `src/limiter.ts` - keyed limiter
- `src/middleware.ts` - express-style middleware
- `test/` - `node:test` suites

## Development

```sh
npm test
```

## Algorithm

Each key owns a bucket of `capacity` tokens that refills at `refillPerSecond`.
A request costs one token (configurable via `cost`):

- enough tokens: the request is allowed and the tokens are deducted
- otherwise: the request is rejected with `retryAfterMs` until the next token

State transitions go through `BucketStore.update`, so a store backed by a
shared database can implement the mutation atomically (transaction or Lua
script) and the limiter stays correct across processes.

## Headers

- `X-RateLimit-Remaining` - tokens left after the request
- `Retry-After` - seconds until the next token, only on 429 responses
