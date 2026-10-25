/** Token bucket state and refill math. */
export interface BucketOptions {
  /** Maximum number of tokens the bucket can hold. */
  capacity: number;
  /** Tokens added per second. */
  refillPerSecond: number;
}

/** Persisted state for one bucket. */
export interface BucketState {
  tokens: number;
  updatedAt: number;
}

/** Adds tokens for the time elapsed since the last update. */
export function refill(state: BucketState, options: BucketOptions, now: number): BucketState {
  const elapsedSeconds = Math.max(0, now - state.updatedAt) / 1000;
  const tokens = Math.min(options.capacity, state.tokens + elapsedSeconds * options.refillPerSecond);
  return { tokens, updatedAt: Math.max(now, state.updatedAt) };
}

/** Outcome of a single consume call. */
export interface ConsumeResult {
  allowed: boolean;
  remaining: number;
  retryAfterMs: number;
}

/**
 * Tries to spend `cost` tokens. Returns the next state plus the outcome so
 * callers can persist both atomically.
 */
export function consume(
  state: BucketState,
  options: BucketOptions,
  now: number,
  cost = 1,
): { state: BucketState; result: ConsumeResult } {
  const current = refill(state, options, now);
  if (current.tokens >= cost) {
    const remaining = current.tokens - cost;
    return {
      state: { ...current, tokens: remaining },
      result: { allowed: true, remaining, retryAfterMs: 0 },
    };
  }
  const retryAfterMs =
    options.refillPerSecond > 0
      ? Math.ceil(((cost - current.tokens) / options.refillPerSecond) * 1000)
      : Number.POSITIVE_INFINITY;
  return {
    state: current,
    result: { allowed: false, remaining: current.tokens, retryAfterMs },
  };
}
