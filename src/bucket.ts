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
  const elapsedSeconds = (now - state.updatedAt) / 1000;
  const tokens = Math.min(options.capacity, state.tokens + elapsedSeconds * options.refillPerSecond);
  return { tokens, updatedAt: now };
}

