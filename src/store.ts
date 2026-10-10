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

