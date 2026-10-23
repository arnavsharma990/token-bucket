import type { RateLimiter } from "./limiter.ts";

export interface RequestLike {
  ip?: string;
  socket?: { remoteAddress?: string };
}

export interface ResponseLike {
  setHeader(name: string, value: string): void;
  status(code: number): { json(body: unknown): void };
}

export type Next = () => void;

/** Express-style middleware factory backed by a limiter. */
export function rateLimit(limiter: RateLimiter) {
  return async (req: RequestLike, res: ResponseLike, next: Next): Promise<void> => {
    const key = req.ip ?? req.socket?.remoteAddress ?? "anonymous";
    const result = await limiter.consume(key);
    res.setHeader("X-RateLimit-Remaining", String(Math.floor(result.remaining)));

    if (!result.allowed) {
      res.setHeader("Retry-After", String(Math.ceil(result.retryAfterMs / 1000)));
      res.status(429).json({ error: "rate limit exceeded" });
      return;
    }
    next();
  };
}
