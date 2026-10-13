import { consume, type BucketOptions, type ConsumeResult } from "./bucket.ts";
import type { BucketStore } from "./store.ts";

/** Keyed token bucket limiter backed by a pluggable store. */
export class RateLimiter {
  private readonly store: BucketStore;
  private readonly options: BucketOptions;

  constructor(store: BucketStore, options: BucketOptions) {
    this.store = store;
    this.options = options;
  }

  /** Spends `cost` tokens for `key`, returning the outcome. */
  async consume(key: string, now: number = Date.now(), cost = 1): Promise<ConsumeResult> {
    return this.store.update(key, (state) => {
      const current = state ?? { tokens: this.options.capacity, updatedAt: now };
      const outcome = consume(current, this.options, now, cost);
      return { state: outcome.state, result: outcome.result };
    });
  }
}
