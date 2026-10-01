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

