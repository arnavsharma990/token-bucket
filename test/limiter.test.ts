import test from "node:test";
import assert from "node:assert/strict";

import { RateLimiter } from "../src/limiter.ts";
import { MemoryStore } from "../src/store.ts";

test("memory store round-trips state", async () => {
  const store = new MemoryStore();
  assert.equal(await store.get("a"), undefined);

  await store.set("a", { tokens: 1, updatedAt: 2 });
  assert.deepEqual(await store.get("a"), { tokens: 1, updatedAt: 2 });

  const result = await store.update("a", (state) => ({
    state: { tokens: (state?.tokens ?? 0) + 1, updatedAt: 3 },
    result: "ok",
  }));
  assert.equal(result, "ok");
  assert.deepEqual(await store.get("a"), { tokens: 2, updatedAt: 3 });

  store.clear();
  assert.equal(await store.get("a"), undefined);
});

test("limiter consumes through the store", async () => {
  const limiter = new RateLimiter(new MemoryStore(), { capacity: 2, refillPerSecond: 1 });

  assert.equal((await limiter.consume("k", 0)).allowed, true);
  assert.equal((await limiter.consume("k", 0)).allowed, true);
  assert.equal((await limiter.consume("k", 0)).allowed, false);
});

test("keys are isolated", async () => {
  const limiter = new RateLimiter(new MemoryStore(), { capacity: 1, refillPerSecond: 1 });

  assert.equal((await limiter.consume("a", 0)).allowed, true);
  assert.equal((await limiter.consume("a", 0)).allowed, false);
  assert.equal((await limiter.consume("b", 0)).allowed, true);
});

test("index re-exports the public api", async () => {
  const api = await import("../src/index.ts");
  assert.equal(typeof api.consume, "function");
  assert.equal(typeof api.MemoryStore, "function");
  assert.equal(typeof api.RateLimiter, "function");
  assert.equal(typeof api.rateLimit, "function");
});

test("concurrent consumes never overspend", async () => {
  const limiter = new RateLimiter(new MemoryStore(), { capacity: 5, refillPerSecond: 1 });

  const results = await Promise.all(
    Array.from({ length: 10 }, () => limiter.consume("shared", 0)),
  );

  assert.equal(results.filter((result) => result.allowed).length, 5);
});
