import { expect, test } from "bun:test";
import { applyOrder, pollDelay, POLL_MS, RETRY_MS } from "../src/feedback/poll";

test("the beat is quick while reads succeed and backs off 3 s, 6 s, 10 s (and stays there) while they fail", () => {
  expect(pollDelay(0)).toBe(POLL_MS);
  expect(pollDelay(1)).toBe(RETRY_MS[0]);
  expect(pollDelay(2)).toBe(RETRY_MS[1]);
  expect(pollDelay(3)).toBe(RETRY_MS[2]);
  expect(pollDelay(40)).toBe(RETRY_MS[2]);
});

test("a late answer of an older read is dropped, a newer or the same one is applied", () => {
  expect(applyOrder(5, 4)).toBeNull();
  expect(applyOrder(5, 5)).toBe(5);
  expect(applyOrder(5, 6)).toBe(6);
  expect(applyOrder(0, 1)).toBe(1);
});
