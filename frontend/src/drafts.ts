/**
 * Per-conversation composer state (the draft text and the files riding with
 * it) in the page's local storage, so a pane switch, a page reload, the app
 * restarting or the phone's WebView being recycled all return to what was
 * typed. An index of last-write times lets entries untouched for two weeks
 * go; an emptied draft removes its entry. Session storage is only read as the
 * fallback an earlier build wrote.
 */

const INDEX = "solco:chat-drafts";
const TTL_MS = 14 * 24 * 3600 * 1000;
const FLUSH_MS = 250;

const pending = new Map<string, { value: string; empty: string }>();
let flushTimer: ReturnType<typeof setTimeout> | null = null;

function readIndex(): Record<string, number> {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(INDEX) ?? "{}");
    return parsed && typeof parsed === "object" ? (parsed as Record<string, number>) : {};
  } catch {
    return {};
  }
}

export function flushStored() {
  if (flushTimer !== null) {
    clearTimeout(flushTimer);
    flushTimer = null;
  }
  if (pending.size === 0) return;
  try {
    const index = readIndex();
    let indexChanged = false;
    for (const [key, { value, empty }] of pending) {
      if (value === empty) {
        localStorage.removeItem(key);
        sessionStorage.removeItem(key);
        if (key in index) {
          delete index[key];
          indexChanged = true;
        }
      } else {
        localStorage.setItem(key, value);
        index[key] = Date.now();
        indexChanged = true;
      }
    }
    if (indexChanged) localStorage.setItem(INDEX, JSON.stringify(index));
  } catch {
    // storage unavailable: the draft just does not outlive the page
  } finally {
    pending.clear();
  }
}

export function loadStored(key: string, empty: string): string {
  const buffered = pending.get(key);
  if (buffered) return buffered.value;
  try {
    return localStorage.getItem(key) ?? sessionStorage.getItem(key) ?? empty;
  } catch {
    return empty;
  }
}

export function saveStored(key: string, value: string, empty: string) {
  pending.set(key, { value, empty });
  if (flushTimer !== null) clearTimeout(flushTimer);
  flushTimer = setTimeout(flushStored, FLUSH_MS);
}

if (typeof window !== "undefined") {
  window.addEventListener("pagehide", flushStored);
  window.addEventListener("beforeunload", flushStored);
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "hidden") flushStored();
    });
  }
}

/** Drops entries untouched for two weeks; runs once per page load. */
export function pruneStored() {
  try {
    const index = readIndex();
    const cutoff = Date.now() - TTL_MS;
    let changed = false;
    for (const [key, at] of Object.entries(index)) {
      if (typeof at === "number" && at >= cutoff) continue;
      localStorage.removeItem(key);
      delete index[key];
      changed = true;
    }
    if (changed) localStorage.setItem(INDEX, JSON.stringify(index));
  } catch {
    // nothing to prune
  }
}

pruneStored();
