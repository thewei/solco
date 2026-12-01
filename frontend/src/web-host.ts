/**
 * The browser's stand-in for the MyGo runtime (2026-11-15 Feedback web entry). The Feedback page talks to `mygo-runtime`
 * (`globalThis.mygo`); inside Solco that is a bound Go service, on the phone a React Native shim, and here it is the
 * broker's HTTP surface (`/api/*` of internal/feedback/web.go) behind one access token.
 *
 * Only the calls the Feedback page makes exist. Nothing here knows a Mac path: the server redacts the snapshot, and
 * "Open project" is refused. The token is the user's own password, sent as `X-Access-Token`; it lives in localStorage and
 * is taken from a `#token=` link fragment once (the desktop's "open in browser" button), then removed from the address.
 */

const LEGACY_TOKEN_KEY = "solco.feedback.token";
const AUTH_EVENT = "fb-auth";

/** Raised (as an event) when the server refuses the session; the login gate listens. */
export const AUTH_REQUIRED = AUTH_EVENT;

export interface Landing {
  thread: string;
  ask: string;
}

// Scrub any plaintext password left in localStorage by older versions.
try {
  localStorage.removeItem(LEGACY_TOKEN_KEY);
} catch {
  /* private mode */
}

let pendingHashToken = "";

/** Reads `#thread=…&ask=…&token=…` once: holds the fragment token in memory to exchange for an HttpOnly cookie, strips it from the address, and returns the landing. */
function readHash(): Landing {
  const params = new URLSearchParams(location.hash.replace(/^#/, ""));
  const token = params.get("token");
  if (token) {
    pendingHashToken = token;
    params.delete("token");
    const rest = params.toString();
    history.replaceState(null, "", `${location.pathname}${location.search}${rest ? `#${rest}` : ""}`);
  }
  return { thread: params.get("thread") ?? "", ask: params.get("ask") ?? "" };
}

let pending: Landing | null = (() => {
  const l = readHash();
  return l.thread ? l : null;
})();

/** Checks a password against the server; when accepted the server sets an HttpOnly SameSite=Strict session cookie. */
export async function login(password: string): Promise<boolean> {
  const res = await fetch("/api/auth/verify", {
    method: "POST",
    credentials: "same-origin",
    headers: { "X-Access-Token": password.trim() },
  });
  if (res.status === 429) throw new Error("Too many attempts. Try again in a few minutes.");
  return res.ok;
}

/** Exchanges any one-time hash token for a session cookie, or verifies an existing HttpOnly session cookie. */
export async function restoreSession(): Promise<boolean> {
  if (pendingHashToken) {
    const token = pendingHashToken;
    pendingHashToken = "";
    try {
      return await login(token);
    } catch {
      return false;
    }
  }
  try {
    const res = await fetch("/api/auth/session", { method: "GET", credentials: "same-origin" });
    return res.ok;
  } catch {
    return false;
  }
}

async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: "same-origin",
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 401) {
    window.dispatchEvent(new Event(AUTH_EVENT));
    throw new Error("Sign in again.");
  }
  if (res.status === 429) throw new Error("Too many attempts. Try again in a few minutes.");
  const text = await res.text();
  let data: unknown = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    /* a non-JSON error body */
  }
  if (!res.ok) {
    const e = (data as { error?: string } | null)?.error;
    throw new Error(e || `request failed (${res.status})`);
  }
  return data as T;
}

const q = (params: Record<string, string>) => new URLSearchParams(params).toString();
const enc = encodeURIComponent;
const dark = () => matchMedia("(prefers-color-scheme: dark)").matches;

type Args = readonly unknown[];

const calls: Record<string, (a: Args) => Promise<unknown>> = {
  "feedback.Snapshot": async ([selected, query]) => {
    const landing = pending;
    pending = null;
    const thread = landing?.thread || String(selected ?? "");
    const snap = await api<Record<string, unknown>>("GET", `/api/feedback?${q({ thread, q: String(query ?? "") })}`);
    return {
      ...snap,
      theme: dark() ? "dark" : "light",
      canOpenGit: false,
      canManage: true,
      canPick: true,
      ...(landing ? { focus: landing } : {}),
    };
  },
  "feedback.Answer": async ([id, answers, attachments, refs]) => {
    await api("POST", `/api/asks/${enc(String(id))}/answer`, { answers, attachments, context: refs });
    return null;
  },
  "feedback.End": async ([id]) => {
    await api("POST", `/api/asks/${enc(String(id))}/end`, {});
    return null;
  },
  "feedback.Thumbnails": async ([id]) => (await api<{ thumbnails: unknown[] }>("GET", `/api/asks/${enc(String(id))}/thumbnails`)).thumbnails ?? [],
  "feedback.PickContext": async ([thread, kind, query]) =>
    (await api<{ items: unknown[] }>("GET", `/api/pick?${q({ thread: String(thread), kind: String(kind), q: String(query ?? "") })}`)).items ?? [],
  "feedback.DeleteThreads": async ([ids]) => (await api<{ deleted: number }>("POST", "/api/threads/delete", { ids })).deleted,
  "feedback.Cleanup": async ([days, dryRun]) => (await api<{ matched: number }>("POST", "/api/threads/purge", { olderThanDays: days, dryRun })).matched,
  "feedback.SetRetention": async ([days]) => {
    await api("PUT", "/api/retention", { days });
    return null;
  },
  "feedback.CancelQueued": async () => null,
  "feedback.Nav": async () => null,
  "feedback.OpenProject": async () => {
    throw new Error("Opening a project folder is only available in Solco on the Mac.");
  },
};

const listeners = new Map<string, Set<(payload: unknown) => void>>();
function on(name: string, f: (payload: unknown) => void): () => void {
  const set = listeners.get(name) ?? new Set();
  set.add(f);
  listeners.set(name, set);
  return () => set.delete(f);
}

(globalThis as { mygo?: unknown }).mygo = {
  call: (method: string, ...args: unknown[]) => {
    const fn = calls[method];
    return fn ? fn(args) : Promise.reject(new Error(`not available on the web: ${method}`));
  },
  on,
  once: (name: string, f: (payload: unknown) => void) => {
    const off = on(name, (x) => {
      off();
      f(x);
    });
    return off;
  },
  channel: () => {
    throw new Error("channels are not available on the web");
  },
  locale: "en",
  dir: "ltr",
  preferences: {},
};
