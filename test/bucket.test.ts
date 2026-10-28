import test from "node:test";
import assert from "node:assert/strict";

import { consume, refill, type BucketState } from "../src/bucket.ts";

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

test("consume drains a full burst", () => {
  let state: BucketState = { tokens: 5, updatedAt: 0 };
  for (let i = 0; i < 5; i += 1) {
    const outcome = consume(state, options, 0);
    assert.equal(outcome.result.allowed, true);
    state = outcome.state;
  }

  const denied = consume(state, options, 0);
  assert.equal(denied.result.allowed, false);
  assert.equal(denied.result.remaining, 0);
});

test("reports retry-after when empty", () => {
  const state: BucketState = { tokens: 0, updatedAt: 0 };
  const { result } = consume(state, options, 0);
  assert.equal(result.allowed, false);
  assert.equal(result.retryAfterMs, 500); // one token at 2 tokens/s
});

test("ignores a clock that went backwards", () => {
  const state: BucketState = { tokens: 1, updatedAt: 5000 };
  const next = refill(state, options, 1000);
  assert.equal(next.tokens, 1);
  assert.equal(next.updatedAt, 5000);
});
