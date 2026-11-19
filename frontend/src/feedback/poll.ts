/** How often the page reads: the quick beat while reads succeed, then a growing wait while they keep failing. */
export const POLL_MS = 1500;
/** The wait after the 1st, the 2nd and every later failed read in a row. */
export const RETRY_MS = [3000, 6000, 10000] as const;
/** A read that has not come back in this long no longer holds the next one back. */
export const HEDGE_MS = 3000;

/** The wait before the next read, given how many reads in a row have failed. */
export function pollDelay(fails: number): number {
  return fails <= 0 ? POLL_MS : RETRY_MS[Math.min(fails - 1, RETRY_MS.length - 1)]!;
}

/**
 * Reads are ordered by when they started: an answer applies only when no newer read is already on screen. `applied` is
 * the number of the newest one shown; returns the new `applied` or null when the answer is late and must be dropped.
 */
export function applyOrder(applied: number, mine: number): number | null {
  return mine < applied ? null : mine;
}
