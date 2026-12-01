import React from "react";
import { createRoot } from "react-dom/client";
import "highlight.js/styles/github.css";
import "./theme.css";
import "./web.css";
import { AUTH_REQUIRED, login, restoreSession } from "./web-host";

// The browser entry of the Feedback page. `web-host` installs the `globalThis.mygo` runtime the page's bridge calls
// into (over HTTP); this file names the host before the page module is evaluated (it reads `data-host` once): a narrow
// or touch screen takes the phone's density, a desktop browser the desktop's. `data-shell="web"` tells the page it is
// not inside the phone app, so it keeps its own title and back button (the app's native bar has neither here).
const root = document.documentElement;
root.dataset.host = matchMedia("(max-width: 700px), (pointer: coarse)").matches ? "phone" : "web";
root.dataset.shell = "web";
const colorScheme = matchMedia("(prefers-color-scheme: dark)");
const syncTheme = () => {
  root.dataset.theme = root.dataset.themePin || (colorScheme.matches ? "dark" : "light");
};
syncTheme();
colorScheme.addEventListener("change", syncTheme);

const FeedbackPage = React.lazy(() => import("./feedback/FeedbackPage").then((m) => ({ default: m.FeedbackPage })));

function Login({ note, onDone }: { note?: string; onDone: () => void }) {
  const [password, setPassword] = React.useState("");
  const [error, setError] = React.useState(note ?? "");
  const [busy, setBusy] = React.useState(false);
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!password.trim() || busy) return;
    setBusy(true);
    try {
      if (await login(password)) onDone();
      else setError("Wrong password.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not reach the server.");
    } finally {
      setBusy(false);
    }
  };
  return (
    <main className="wl">
      <form className="wl-card" onSubmit={submit}>
        <h1>Solco Feedback</h1>
        <p>Enter the access password to see your Agents' questions.</p>
        <input
          type="password"
          autoComplete="current-password"
          autoFocus
          placeholder="Password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          aria-label="Password"
        />
        {error && <div className="wl-err" role="alert">{error}</div>}
        <button type="submit" disabled={busy || !password.trim()}>
          {busy ? "Checking…" : "Open"}
        </button>
      </form>
    </main>
  );
}

function Gate() {
  const [status, setStatus] = React.useState<"checking" | "in" | "out">("checking");
  const [note, setNote] = React.useState("");
  React.useEffect(() => {
    let alive = true;
    void restoreSession().then((ok) => {
      if (alive) setStatus(ok ? "in" : "out");
    });
    const out = () => {
      setNote("Your session expired or was refused. Sign in again.");
      setStatus("out");
    };
    window.addEventListener(AUTH_REQUIRED, out);
    return () => {
      alive = false;
      window.removeEventListener(AUTH_REQUIRED, out);
    };
  }, []);
  if (status === "checking") {
    return <div className="fb-boot" />;
  }
  if (status === "out") {
    return (
      <Login
        note={note}
        onDone={() => {
          setNote("");
          setStatus("in");
        }}
      />
    );
  }
  return (
    <React.Suspense fallback={<div className="fb-boot" />}>
      <FeedbackPage />
    </React.Suspense>
  );
}

createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <Gate />
  </React.StrictMode>,
);
