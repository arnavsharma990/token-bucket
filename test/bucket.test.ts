import test from "node:test";
import assert from "node:assert/strict";

import { refill, type BucketState } from "../src/bucket.ts";

const options = { capacity: 5, refillPerSecond: 2 };

test("refill adds tokens for elapsed time", () => {
  const state: BucketState = { tokens: 1, updatedAt: 0 };
  const next = refill(state, options, 1000);
  assert.equal(next.tokens, 3); // 1 + 2 tokens/s * 1s
  assert.equal(next.updatedAt, 1000);
});

test("refill clamps at capacity", () => {
  const state: BucketState = { tokens: 4, updatedAt: 0 };
  const next = refill(state, options, 10_000);
  assert.equal(next.tokens, 5);
});

