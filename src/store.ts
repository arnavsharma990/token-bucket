import type { BucketState } from "./bucket.ts";

/**
 * Pluggable storage for bucket state. A shared store (redis, postgres)
 * should implement `update` atomically - with a transaction or a Lua
 * script - so the limiter stays correct across processes.
 */
export interface BucketStore {
  get(key: string): Promise<BucketState | undefined>;
  set(key: string, state: BucketState): Promise<void>;
  update<T>(
    key: string,
    mutate: (state: BucketState | undefined) => { state: BucketState; result: T },
  ): Promise<T>;
}

/** Process-local store; `update` is atomic because JS runs it to completion. */
export class MemoryStore implements BucketStore {
  private readonly entries = new Map<string, BucketState>();

  async get(key: string): Promise<BucketState | undefined> {
    return this.entries.get(key);
  }

  async set(key: string, state: BucketState): Promise<void> {
    this.entries.set(key, state);
  }

  async update<T>(
    key: string,
    mutate: (state: BucketState | undefined) => { state: BucketState; result: T },
  ): Promise<T> {
    const outcome = mutate(this.entries.get(key));
    this.entries.set(key, outcome.state);
    return outcome.result;
  }

  clear(): void {
    this.entries.clear();
  }
}
