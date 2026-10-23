import test from "node:test";
import assert from "node:assert/strict";

import { RateLimiter } from "../src/limiter.ts";
import { rateLimit } from "../src/middleware.ts";
import { MemoryStore } from "../src/store.ts";

function fakeResponse() {
  const headers: Record<string, string> = {};
  let statusCode = 200;
  let body: unknown;
  return {
    headers,
    get statusCode() {
      return statusCode;
    },
    get body() {
      return body;
    },
    setHeader(name: string, value: string) {
      headers[name] = value;
    },
    status(code: number) {
      statusCode = code;
      return {
        json(payload: unknown) {
          body = payload;
        },
      };
    },
  };
}

function makeLimiter(capacity: number, refillPerSecond: number) {
  return new RateLimiter(new MemoryStore(), { capacity, refillPerSecond });
}

test("middleware calls next when allowed", async () => {
  const middleware = rateLimit(makeLimiter(1, 1));
  const res = fakeResponse();
  let called = false;

  await middleware({ ip: "1.2.3.4" }, res, () => {
    called = true;
  });

  assert.equal(called, true);
  assert.equal(res.statusCode, 200);
});

test("middleware responds 429 when exhausted", async () => {
  const middleware = rateLimit(makeLimiter(1, 1));
  await middleware({ ip: "1.2.3.4" }, fakeResponse(), () => {});

  const res = fakeResponse();
  await middleware({ ip: "1.2.3.4" }, res, () => {});

  assert.equal(res.statusCode, 429);
  assert.deepEqual(res.body, { error: "rate limit exceeded" });
});

test("sets Retry-After on rejection", async () => {
  const middleware = rateLimit(makeLimiter(1, 1));
  await middleware({ ip: "1.2.3.4" }, fakeResponse(), () => {});

  const res = fakeResponse();
  await middleware({ ip: "1.2.3.4" }, res, () => {});

  assert.equal(res.headers["Retry-After"], "1");
});

test("sets remaining header", async () => {
  const middleware = rateLimit(makeLimiter(2, 1));
  const res = fakeResponse();

  await middleware({ ip: "5.6.7.8" }, res, () => {});

  assert.equal(res.headers["X-RateLimit-Remaining"], "1");
});
