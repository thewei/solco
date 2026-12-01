import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Icon } from "../icons";
import { applyOrder, HEDGE_MS, pollDelay } from "./poll";
import { events, feedback, type Answer, type Ask, type ContextRef, type FeedbackView, type Question, type Thread, type ThreadSummary } from "../mygo";
import { Markdown } from "../turn";
import { ConnectDialog } from "./Connect";
import { QuickReplies } from "./QuickReplies";
import { takesKeyboard } from "./focus";
import { appendQuote, choiceFor, isLongText } from "./compose";
import { draftThreads, forgetClosed, isQueued, loadDetailsOpen, loadPersisted, savePersisted, saveDetailsOpen, type Draft, type Drafts } from "./work";
import { ContextPicker, refIcon, type PickKind } from "./ContextPicker";
import { Thumbs } from "./Thumbs";
import { TidyDialog } from "./Tidy";
import "./feedback.css";

/**
 * The Feedback inbox (decision 2026-11-09, design: designs/feedback-inbox, direction A): the questions
 * Agents outside Solco put to the user through the feedback MCP tool. Threads on the left (the broker groups
 * one Agent's asks in one project), one thread's timeline on the right with the answer form as its last
 * item. The page reads one bridge snapshot; the broker owns every thread and Ask, nothing is cached or
 * recomputed here. On a narrow screen (the phone) the same page shows the list, then the thread.
 */

type Lens = "needs" | "all";

/**
 * The answer form's work outlives polls and thread switches, and — kept in this WebView's localStorage — a page that
 * is torn down and rebuilt (a network switch on the phone, a reload): drafts and picked context. It never leaves the
 * WebView (`work.ts`). An answer that could not be sent is not kept here: the phone's native layer queues it and
 * sends it whatever page is open (the snapshot's `queued` / `unsent`).
 */
const work = loadPersisted<ContextRef>(typeof localStorage === "undefined" ? undefined : localStorage);
const drafts: Drafts = work.drafts;
/** Files, folders and Skills picked for an ask's answer (names; the broker resolves the paths on send). */
const refDrafts = work.refs;
function saveDrafts(ask?: string) {
  if (ask) work.seen[ask] = Date.now();
  savePersisted(typeof localStorage === "undefined" ? undefined : localStorage, work);
}
/** The Asks whose answer waits on the phone for the Mac (ask id → when it was queued): their forms are frozen. */
const QueuedContext = createContext<Record<string, number>>({});
/** True while the page shows the saved copy because the Host cannot be reached: Send then queues instead of failing. */
const QueueingContext = createContext(false);
const GAP_MIN_MS = 10 * 60_000;

const narrowQuery = window.matchMedia("(max-width: 700px)");
const host = document.documentElement.dataset.host;
const isPhone = host === "phone";
/**
 * The phone app's native bar owns the thread title and Back (2026-11-15): the page reports which thread is open and
 * goes back to its list on the host's `feedback:back`, and draws neither itself. A phone-sized browser (`data-shell="web"`)
 * has no such bar, so it keeps both.
 */
const hostBar = isPhone && document.documentElement.dataset.shell !== "web";
/** The phone and the browser have no Mac path to hand out, so they never draw "Connect an Agent". */
const noMac = isPhone || host === "web";

type ProjectCount = { name: string; count: number; waiting: number };

function useFeedback(selected: string, query: string) {
  const [view, setView] = useState<FeedbackView | null>(null);
  const [error, setError] = useState("");
  const selectedRef = useRef(selected);
  selectedRef.current = selected;
  const queryRef = useRef(query);
  queryRef.current = query;
  const [focus, setFocus] = useState<{ thread: string; ask: string; n: number } | null>(null);
  const seq = useRef(0);
  // Reads are ordered by when they started, not by when they came back: on a bad network a read that hung on the old
  // route fails late (the phone then answers it with its saved copy) and must not cover what a newer read already
  // showed live. `started` numbers the reads, `applied` is the newest one whose answer is on screen.
  const started = useRef(0);
  const applied = useRef(0);
  const pending = useRef(0);
  const lastStart = useRef(0);
  // Failed reads (the phone answering with its saved copy, or an error) lengthen the wait; the banner counts it down.
  const fails = useRef(0);
  const [retryAt, setRetryAt] = useState(0);
  const rearm = useRef<() => void>(() => {});
  const refreshTimer = useRef(0);
  const mounted = useRef(true);
  const noteResult = (ok: boolean) => {
    const was = fails.current;
    fails.current = ok ? 0 : Math.min(was + 1, 99);
    if (ok && was > 0) {
      setRetryAt(0);
      rearm.current();
    }
  };
  const pull = useCallback(() => {
    const mine = ++started.current;
    pending.current++;
    lastStart.current = Date.now();
    feedback
      .snapshot(selectedRef.current, queryRef.current)
      .then((v) => {
        // One-shot deliveries survive an out-of-order read: the landing, and the answers the Host refused.
        if (v.focus) setFocus({ ...v.focus, n: ++seq.current });
        const order = applyOrder(applied.current, mine);
        if (order === null) {
          if (v.unsent?.length) setError(v.unsent.map((u) => `Queued answer not sent: ${msg(new Error(u.reason))}`).join("\n"));
          return;
        }
        applied.current = order;
        setView(v);
        setError("");
        // The phone shows its saved copy while the first read of an open is still on its way: read again at once
        // (that read joins the one in flight) instead of waiting for the next beat.
        if (v.refreshing) {
          window.clearTimeout(refreshTimer.current);
          if (mounted.current) refreshTimer.current = window.setTimeout(pull, 300);
        } else {
          noteResult(!v.stale);
        }
        // Answers the Host refused since the last read (reported once by the phone), and the work of Asks that are over.
        if (v.unsent?.length) setError(v.unsent.map((u) => `Queued answer not sent: ${msg(new Error(u.reason))}`).join("\n"));
        if (v.detail && !v.stale && forgetClosed(work, v.detail.asks?.flatMap((a) => (a ? [a] : [])) ?? [])) saveDrafts();
      })
      .catch((e) => {
        const order = applyOrder(applied.current, mine);
        if (order === null) return;
        applied.current = order;
        setError(msg(e));
        noteResult(false);
      })
      .finally(() => {
        pending.current--;
      });
  }, []);
  /** Read now and go back to the quick beat: the Retry buttons. */
  const retry = useCallback(() => {
    fails.current = 0;
    pull();
    rearm.current();
  }, [pull]);
  useEffect(() => {
    mounted.current = true;
    pull();
    let timer = 0;
    // A read still on its way is given a moment (a slow answer is not a failed one), then another goes out beside it:
    // when the network comes back the fresh read must not queue behind one stuck on the old route.
    const tick = () => {
      if (document.hidden) return;
      if (pending.current > 0 && Date.now() - lastStart.current < HEDGE_MS) return;
      pull();
    };
    const arm = () => {
      window.clearTimeout(timer);
      const wait = pollDelay(fails.current);
      setRetryAt(fails.current > 0 ? Date.now() + wait : 0);
      timer = window.setTimeout(() => {
        tick();
        arm();
      }, wait);
    };
    rearm.current = arm;
    arm();
    // The page coming back, or the network, is the moment to read: the next beat is not waited for.
    const show = () => {
      if (document.hidden) return;
      fails.current = 0;
      pull();
      arm();
    };
    document.addEventListener("visibilitychange", show);
    window.addEventListener("online", show);
    return () => {
      mounted.current = false;
      window.clearTimeout(refreshTimer.current);
      refreshTimer.current = 0;
      window.clearTimeout(timer);
      rearm.current = () => {};
      document.removeEventListener("visibilitychange", show);
      window.removeEventListener("online", show);
    };
  }, [pull, selected, query]);
  useEffect(() => {
    if (view?.theme) document.documentElement.dataset.theme = view.theme;
  }, [view?.theme]);
  return { view, error, setError, pull, retry, retryAt, focus };
}

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const t = window.setTimeout(() => setV(value), ms);
    return () => window.clearTimeout(t);
  }, [value, ms]);
  return v;
}

/** An armed two-step button: the first click arms it for a few seconds, the second one acts. */
function useArmed(): [boolean, () => void, () => void] {
  const [armed, setArmed] = useState(false);
  useEffect(() => {
    if (!armed) return;
    const t = window.setTimeout(() => setArmed(false), 4000);
    return () => window.clearTimeout(t);
  }, [armed]);
  return [armed, () => setArmed(true), () => setArmed(false)];
}

function copyText(text: string): Promise<void> {
  if (navigator.clipboard?.writeText) return navigator.clipboard.writeText(text);
  return new Promise((resolve, reject) => {
    const ta = document.createElement("textarea");
    ta.className = "fb-clip";
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    ta.remove();
    if (ok) resolve();
    else reject(new Error("copy failed"));
  });
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const [done, setDone] = useState(false);
  return (
    <button
      className="fb-copy"
      aria-label={label}
      title={label}
      onClick={() =>
        copyText(text)
          .then(() => {
            setDone(true);
            window.setTimeout(() => setDone(false), 1400);
          })
          .catch(() => {})
      }
    >
      <Icon name={done ? "check" : "copy"} size={14} />
    </button>
  );
}

/** The nearest ancestor that scrolls, or null. */
function scrollParent(el: HTMLElement): HTMLElement | null {
  for (let p = el.parentElement; p; p = p.parentElement) {
    const y = getComputedStyle(p).overflowY;
    if ((y === "auto" || y === "scroll") && p.scrollHeight > p.clientHeight) return p;
  }
  return null;
}

/**
 * A text area that grows with what is typed up to its CSS max-height, then scrolls inside. Measuring collapses the
 * box for a moment, which would pull the page's scroll position up with it: that position is put back.
 */
function AutoTextarea(props: React.TextareaHTMLAttributes<HTMLTextAreaElement>) {
  const ref = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const sp = scrollParent(el);
    const top = sp?.scrollTop ?? 0;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight + (el.offsetHeight - el.clientHeight)}px`;
    if (sp) sp.scrollTop = top;
  }, [props.value]);
  return <textarea ref={ref} {...props} />;
}

/** "just now" / "12 min" / "2 h 5 min": how long an ask has waited. */
function waited(ms: number): string {
  return ms < 60_000 ? "just now" : span(ms);
}

function msg(e: unknown): string {
  const text = e instanceof Error ? e.message : String(e);
  return text.replace(/^[a-z_]+: /, "");
}

function useNarrow() {
  const [narrow, setNarrow] = useState(narrowQuery.matches);
  useEffect(() => {
    const on = () => setNarrow(narrowQuery.matches);
    narrowQuery.addEventListener("change", on);
    return () => narrowQuery.removeEventListener("change", on);
  }, []);
  return narrow;
}

const two = (n: number) => String(n).padStart(2, "0");
function clock(ms: number): string {
  const d = new Date(ms);
  const now = new Date();
  const time = `${two(d.getHours())}:${two(d.getMinutes())}`;
  if (d.toDateString() === now.toDateString()) return time;
  return `${d.toLocaleDateString(undefined, { month: "short", day: "numeric" })}, ${time}`;
}
function dayLabel(ms: number): string {
  const d = new Date(ms);
  const today = new Date();
  const yesterday = new Date(today.getTime() - 86_400_000);
  if (d.toDateString() === today.toDateString()) return "Today";
  if (d.toDateString() === yesterday.toDateString()) return "Yesterday";
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}
function span(ms: number): string {
  const min = Math.round(ms / 60_000);
  if (min < 60) return `${min} min`;
  const h = Math.floor(min / 60);
  return min % 60 ? `${h} h ${min % 60} min` : `${h} h`;
}
function took(ask: Ask): string {
  if (!ask.resolvedAt) return "";
  const s = Math.max(1, Math.round((ask.resolvedAt - ask.createdAt) / 1000));
  return s < 90 ? `${s} s` : span(ask.resolvedAt - ask.createdAt);
}
function askText(ask: Ask): string {
  return [ask.description ?? "", ...ask.questions.map((q) => q.text)].filter(Boolean).join("\n\n");
}
function answerText(a?: Answer): string {
  if (!a) return "";
  return [...(a.selected ?? []), a.custom ?? ""].filter(Boolean).join(", ");
}
function glyphOf(client?: string): string {
  const name = (client ?? "").trim();
  if (!name) return "A";
  const words = name.split(/\s+/);
  return (words.length > 1 ? words[0][0] + words[1][0] : name.slice(0, 2)).replace(/^./, (c) => c.toUpperCase());
}

export function FeedbackPage() {
  const [selected, setSelected] = useState("");
  const [lens, setLens] = useState<Lens | null>(null);
  const [project, setProject] = useState("");
  const [screen, setScreen] = useState<"list" | "thread">("list");
  const [connect, setConnect] = useState(false);
  const narrow = useNarrow();
  const [search, setSearch] = useState("");
  const query = useDebounced(search.trim(), 250);
  const { view, error, setError, pull, retry, retryAt, focus } = useFeedback(selected, query);
  const queued = view?.queued?.length ?? 0;
  const queuedAt = useMemo(() => Object.fromEntries((view?.queued ?? []).map((q) => [q.ask, q.at])), [view?.queued]);
  const [tools, setTools] = useState(false);
  const [tidy, setTidy] = useState(false);
  const [picking, setPicking] = useState(false);
  const [picked, setPicked] = useState<string[]>([]);
  const [delArmed, armDelete, disarmDelete] = useArmed();
  const [flash, setFlash] = useState<{ ask: string; n: number } | null>(null);

  // A notification or link landing: show that thread, in All (the asked-for item may be answered), and scroll to it.
  useEffect(() => {
    if (!focus) return;
    setSelected(focus.thread);
    setLens("all");
    setProject("");
    setScreen("thread");
    setFlash({ ask: focus.ask, n: focus.n });
  }, [focus]);

  const waiting = view?.waiting ?? 0;
  // The default lens follows the inbox: Needs you while something waits, else everything.
  const activeLens: Lens = lens ?? (waiting > 0 ? "needs" : "all");
  const threads = view?.threads ?? [];
  // Projects of the threads this lens shows, most waiting first, then by name: the filter's menu can be long.
  const projects = useMemo(() => {
    const byName = new Map<string, ProjectCount>();
    for (const t of threads) {
      if (activeLens === "needs" && t.waiting === 0) continue;
      const p = byName.get(t.project) ?? { name: t.project, count: 0, waiting: 0 };
      p.count++;
      p.waiting += t.waiting;
      byName.set(t.project, p);
    }
    return Array.from(byName.values()).sort((a, b) => b.waiting - a.waiting || a.name.localeCompare(b.name));
  }, [threads, activeLens]);
  const visible = threads.filter((t) => (activeLens === "all" || t.waiting > 0) && (!project || t.project === project));
  const current = view?.selected && view.detail ? view.detail : null;
  // Tell the host which thread the user is looking at: the phone's bar shows its title, the desktop's "open in browser"
  // button opens it. On a narrow screen that is only while the thread screen is up. Fire and forget: a host without a
  // use for it answers nothing.
  const shown = current && (!narrow || screen === "thread") ? current : null;
  const shownId = shown?.id ?? "";
  const shownTitle = shown?.title ?? "";
  useEffect(() => {
    feedback.nav(shownId, shownTitle).catch(() => undefined);
  }, [shownId, shownTitle]);
  // The phone bar's Back: leave the thread for the list first (the host leaves the screen only from the list).
  useEffect(() => events.feedbackBack.on(() => setScreen("list")), []);
  // With nothing chosen yet, the first visible thread is the one shown.
  useEffect(() => {
    if (!view?.online || selected || !visible.length || narrow) return;
    setSelected(visible[0].id);
  }, [view?.online, selected, visible, narrow]);

  const open = (id: string) => {
    setSelected(id);
    setScreen("thread");
    setFlash(null);
  };
  const togglePick = (id: string) => {
    disarmDelete();
    setPicked((p) => (p.includes(id) ? p.filter((x) => x !== id) : [...p, id]));
  };
  const stopPicking = () => {
    setPicking(false);
    setPicked([]);
    disarmDelete();
  };
  const removeThreads = (ids: string[]) =>
    feedback
      .deleteThreads(ids)
      .then(() => {
        if (ids.includes(selected)) {
          setSelected("");
          setScreen("list");
        }
        stopPicking();
        pull();
      })
      .catch((e) => setError(msg(e)));

  if (!view) return <div className="fb-boot">{error && <p className="fb-note">{error}</p>}</div>;

  const list = (
    <section className="fb-list">
      <div className="fb-lens">
        <div className="fb-seg" role="tablist">
          <button role="tab" aria-selected={activeLens === "needs"} className={activeLens === "needs" ? "on" : ""} onClick={() => setLens("needs")}>
            Needs you {waiting > 0 && <b>{waiting}</b>}
          </button>
          <button role="tab" aria-selected={activeLens === "all"} className={activeLens === "all" ? "on" : ""} onClick={() => setLens("all")}>
            All
          </button>
        </div>
      </div>
      <div className="fb-find">
        <label className="fb-search">
          <Icon name="search" size={14} />
          <input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search threads" aria-label="Search threads" enterKeyHint="search" />
          {search && (
            <button type="button" aria-label="Clear search" onClick={() => setSearch("")}>
              <Icon name="x" size={12} />
            </button>
          )}
        </label>
        {view.canManage && (
          <div className="fb-menuwrap">
            <button className="fb-iconbtn" aria-label="Manage threads" aria-haspopup="menu" aria-expanded={tools} onClick={() => setTools((m) => !m)}>
              <Icon name="dots" size={16} />
            </button>
            {tools && (
              <div className="fb-menu" role="menu" onMouseLeave={() => setTools(false)}>
                <button
                  role="menuitem"
                  onClick={() => {
                    setTools(false);
                    setPicking(true);
                  }}
                >
                  Select threads
                </button>
                <button
                  role="menuitem"
                  onClick={() => {
                    setTools(false);
                    setTidy(true);
                  }}
                >
                  Clean up…
                </button>
              </div>
            )}
          </div>
        )}
      </div>
      {(projects.length > 1 || project) && <ProjectFilter projects={projects} value={project} onChange={setProject} />}
      <div className="fb-rows">
        {visible.length === 0 && (
          <p className="fb-quiet">
            {query
              ? "No thread matches."
              : activeLens === "needs"
                ? "Nothing is waiting. Switch to All to read earlier threads."
                : "No threads yet."}
          </p>
        )}
        <ThreadRows threads={visible} selected={narrow ? "" : selected} onOpen={open} picking={picking} picked={picked} onPick={togglePick} drafted={draftThreads(work)} />
      </div>
      {picking && (
        <div className="fb-foot fb-picking">
          <span className="fb-hint">{picked.length ? `${picked.length} selected` : "Pick finished threads"}</span>
          <button className="fb-ghost" onClick={() => setPicked(visible.filter((t) => t.waiting === 0).map((t) => t.id))}>
            All
          </button>
          <button className="fb-ghost" onClick={stopPicking}>
            Cancel
          </button>
          <button
            className="fb-primary danger"
            disabled={picked.length === 0}
            onClick={() => (delArmed ? void removeThreads(picked) : armDelete())}
          >
            {delArmed ? `Delete ${picked.length}?` : "Delete"}
          </button>
        </div>
      )}
      {!noMac && !picking && (
        <div className="fb-foot">
          <button className="fb-connect" onClick={() => setConnect(true)}>
            <Icon name="plus" size={14} />
            Connect an Agent
          </button>
        </div>
      )}
    </section>
  );

  const detail = current ? (
    <ThreadView
      key={current.id}
      thread={current}
      online={view.online || !!view.stale}
      canOpenGit={view.canOpenGit}
      canManage={view.canManage}
      canPick={view.canPick}
      onDelete={(id) => removeThreads([id])}
      flash={flash}
      onBack={narrow && !hostBar ? () => setScreen("list") : undefined}
      hideTitle={hostBar}
      onChanged={pull}
      onError={setError}
    />
  ) : (
    <section className="fb-detail">
      <div className="fb-empty">
        <h2>{threads.length ? "Pick a thread" : "No feedback yet"}</h2>
        {!threads.length && <p>Agents that call the <code>interactive_feedback</code> MCP tool show up here, one thread per project and run.</p>}
      </div>
    </section>
  );

  return (
    <QueuedContext.Provider value={queuedAt}>
    <QueueingContext.Provider value={!!view.stale && !view.refreshing}>
    <div className={`fb${narrow ? " narrow" : ""}`}>
      {view.stale ? !view.refreshing && <Stale at={view.stale} retryAt={retryAt} onRetry={retry} /> : !view.online && <Offline onRetry={retry} />}
      {queued > 0 && (
        <div className="fb-banner warn" role="status">
          <span>{queued === 1 ? "1 answer is queued" : `${queued} answers are queued`}; it goes out as soon as your Mac is reachable.</span>
          <button onClick={retry}>Send now</button>
        </div>
      )}
      {error && (
        <div className="fb-banner warn">
          <span>{error}</span>
          <button onClick={() => setError("")}>Dismiss</button>
        </div>
      )}
      {view.online && threads.length === 0 ? (
        <Empty onConnect={noMac ? undefined : () => setConnect(true)} />
      ) : narrow ? (
        screen === "thread" && current ? detail : list
      ) : (
        <div className="fb-wrap">
          {list}
          {detail}
        </div>
      )}
      {connect && <ConnectDialog bin={view.mcpBin ?? ""} onClose={() => setConnect(false)} />}
      {tidy && <TidyDialog keep={view.retentionDays ?? 0} onClose={() => setTidy(false)} onChanged={pull} onError={setError} />}
    </div>
    </QueueingContext.Provider>
    </QueuedContext.Provider>
  );
}

/** ProjectFilter narrows the list to one project: a menu rather than chips, since the projects can be many. */
function ProjectFilter({ projects, value, onChange }: { projects: ProjectCount[]; value: string; onChange: (p: string) => void }) {
  const [open, setOpen] = useState(false);
  const [q, setQ] = useState("");
  const root = useRef<HTMLDivElement>(null);
  const searchable = projects.length > 8;

  useEffect(() => {
    if (!open) return;
    const down = (e: MouseEvent) => root.current && !root.current.contains(e.target as Node) && setOpen(false);
    const key = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", down);
    window.addEventListener("keydown", key);
    return () => {
      document.removeEventListener("mousedown", down);
      window.removeEventListener("keydown", key);
    };
  }, [open]);

  const shown = q.trim() ? projects.filter((p) => p.name.toLowerCase().includes(q.trim().toLowerCase())) : projects;
  const pick = (name: string) => {
    onChange(name);
    setOpen(false);
    setQ("");
  };
  // A chosen project the lens no longer lists (it has nothing waiting) stays in the menu so it can be cleared.
  const current = value ? projects.find((p) => p.name === value) : undefined;

  return (
    <div className="fb-filter" ref={root}>
      <button className={`fb-fbtn${value ? " on" : ""}`} aria-haspopup="listbox" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        <span className="fb-fl">{value || "All projects"}</span>
        {value ? <span className="fb-n">{current?.count ?? 0}</span> : <span className="fb-n">{projects.length}</span>}
        <span className="fb-down">
          <Icon name="chev" size={14} />
        </span>
      </button>
      {open && (
        <div className="fb-pop" role="listbox">
          {searchable && <input className="fb-fsearch" autoFocus placeholder="Find a project" value={q} onChange={(e) => setQ(e.target.value)} />}
          <div className="fb-plist">
            {!q.trim() && (
              <button role="option" aria-selected={!value} className={`fb-pitem${!value ? " on" : ""}`} onClick={() => pick("")}>
                <span className="fb-fl">All projects</span>
                {!value && <Icon name="check" size={14} />}
              </button>
            )}
            {value && !current && !q.trim() && (
              <button role="option" aria-selected className="fb-pitem on" onClick={() => pick(value)}>
                <span className="fb-fl">{value}</span>
                <Icon name="check" size={14} />
              </button>
            )}
            {shown.map((p) => (
              <button key={p.name} role="option" aria-selected={value === p.name} className={`fb-pitem${value === p.name ? " on" : ""}`} onClick={() => pick(p.name)}>
                <span className="fb-fl">{p.name}</span>
                {p.waiting > 0 && <span className="fb-dot" aria-label="waiting" />}
                <span className="fb-n">{p.count}</span>
                {value === p.name && <Icon name="check" size={14} />}
              </button>
            ))}
            {shown.length === 0 && <p className="fb-quiet">No project matches.</p>}
          </div>
        </div>
      )}
    </div>
  );
}

function ThreadRows(props: {
  threads: ThreadSummary[];
  selected: string;
  onOpen: (id: string) => void;
  picking: boolean;
  picked: string[];
  onPick: (id: string) => void;
  /** Threads that hold an unsent draft. */
  drafted: Set<string>;
}) {
  const { threads, selected, onOpen, picking, picked, onPick, drafted } = props;
  let day = "";
  return (
    <>
      {threads.map((t) => {
        const label = dayLabel(t.lastAt);
        const head = label !== day ? <div className="fb-gh">{label}</div> : null;
        day = label;
        return (
          <div key={t.id}>
            {head}
            <button
              className={`fb-row${selected === t.id && !picking ? " on" : ""}${t.waiting === 0 ? " done" : ""}`}
              disabled={picking && t.waiting > 0}
              title={picking && t.waiting > 0 ? "An agent is waiting on this thread" : undefined}
              onClick={() => (picking ? onPick(t.id) : onOpen(t.id))}
            >
              {picking ? (
                <span className={`fb-check${picked.includes(t.id) ? " on" : ""}`} aria-hidden>
                  {picked.includes(t.id) && <Icon name="check" size={12} />}
                </span>
              ) : (
                <span className="fb-glyph">{glyphOf(t.client)}</span>
              )}
              <span className="fb-mid">
                <span className="fb-l1">
                  <span className="fb-t">{(t.waiting > 0 && t.preview ? t.preview : t.title).replace(/`/g, "")}</span>
                  <span className="fb-time">{clock(t.lastAt).replace(/^.*, /, "")}</span>
                </span>
                {t.preview && t.waiting === 0 && <span className="fb-pv">{t.preview.replace(/`/g, "")}</span>}
                <span className="fb-l2">
                  <span className="fb-s">
                    {t.project}
                    {t.branch ? `, ${t.branch}` : ""}
                  </span>
                  {drafted.has(t.id) && <span className="fb-draftmark">Draft</span>}
                  {t.waiting > 0 ? <span className="fb-dot" aria-label="waiting" /> : <span className="fb-n">{t.askCount === 1 ? "1 ask" : `${t.askCount} asks`}</span>}
                </span>
              </span>
            </button>
          </div>
        );
      })}
    </>
  );
}

function ThreadView(props: {
  thread: Thread;
  online: boolean;
  canOpenGit: boolean;
  canManage: boolean;
  canPick: boolean;
  onDelete: (id: string) => void;
  flash: { ask: string; n: number } | null;
  onBack?: () => void;
  /** The host's bar already shows the title (the phone app): keep the row's spacing, draw no words. */
  hideTitle?: boolean;
  onChanged: () => void;
  onError: (m: string) => void;
}) {
  const { thread, online, canOpenGit, canManage, canPick, onDelete, flash, onBack, hideTitle, onChanged, onError } = props;
  const asks = (thread.asks ?? []).filter((a): a is Ask => !!a);
  const scroller = useRef<HTMLDivElement>(null);
  const [menu, setMenu] = useState(false);
  const [away, setAway] = useState(false);
  const [delArmed, armDelete] = useArmed();
  const lastPending = [...asks].reverse().find((a) => a.state === "pending")?.id ?? "";
  const landed = useRef<Set<string>>(new Set());
  const [newAsk, setNewAsk] = useState("");
  const [replyBelow, setReplyBelow] = useState(false);
  const [quote, setQuote] = useState<{ ask: string; text: string } | null>(null);
  // What the pills and the jump button need to know: how far the foot is, whether the waiting form / a new question
  // sits below the visible part. Run on scroll and after the timeline changes.
  const measure = () => {
    const el = scroller.current;
    if (!el) return;
    setAway(el.scrollHeight - el.scrollTop - el.clientHeight > el.clientHeight);
    const bottom = el.getBoundingClientRect().bottom - 48;
    const below = (node: Element | null) => !!node && node.getBoundingClientRect().top > bottom;
    setReplyBelow(isPhone && !!lastPending && below(el.querySelector(`[data-form="${CSS.escape(lastPending)}"]`)));
    setNewAsk((id) => (id && below(el.querySelector(`[data-ask="${CSS.escape(id)}"]`)) ? id : ""));
  };

  // Open on the newest message, at its first line (or on the notification's Ask), once per thread / landing. Never at the
  // answer form — the person reads before replying; the history above is a scroll up, "Back to latest" the way down.
  useEffect(() => {
    const el = scroller.current;
    if (!el) return;
    const items = el.querySelectorAll<HTMLElement>("[data-ask]");
    const target = (flash?.ask ? el.querySelector<HTMLElement>(`[data-ask="${CSS.escape(flash.ask)}"]`) : null) ?? items[items.length - 1];
    if (target) target.scrollIntoView({ block: "start" });
    else el.scrollTop = 0;
    landed.current = new Set(asks.map((a) => a.id));
    setNewAsk("");
    // A scroll that did not move fires no event: say whether the answer sits below the fold.
    measure();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [thread.id, flash?.n]);

  // A question that arrives while the thread is open never moves the page: a pill says it is there instead.
  useEffect(() => {
    const fresh = asks.filter((a) => a.state === "pending" && !landed.current.has(a.id));
    asks.forEach((a) => landed.current.add(a.id));
    if (fresh.length) setNewAsk(fresh[fresh.length - 1].id);
    const frame = requestAnimationFrame(measure);
    return () => cancelAnimationFrame(frame);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [asks.length, lastPending]);

  // Selecting a passage of a waiting question offers to quote it into the reply.
  useEffect(() => {
    const onSelection = () => {
      const sel = document.getSelection();
      const text = sel && !sel.isCollapsed ? sel.toString().trim() : "";
      const node = sel?.anchorNode;
      const host = (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>(".fb-desc, .fb-qt");
      const ask = host?.closest<HTMLElement>("[data-form]")?.dataset.form;
      setQuote(text && ask && scroller.current?.contains(host!) ? { ask, text } : null);
    };
    document.addEventListener("selectionchange", onSelection);
    return () => document.removeEventListener("selectionchange", onSelection);
  }, []);
  // The phone folds the project / branch / client chips and the times into one tap, so the timeline keeps the height.
  const [details, setDetails] = useState(() => loadDetailsOpen(typeof localStorage === "undefined" ? undefined : localStorage));
  const toggleDetails = () =>
    setDetails((d) => {
      saveDetailsOpen(typeof localStorage === "undefined" ? undefined : localStorage, !d);
      return !d;
    });
  const showMeta = !isPhone || details;

  // "Back to latest": a long thread that was scrolled up by more than a screen.
  const onScroll = measure;
  const goTo = (selector: string) => scroller.current?.querySelector(selector)?.scrollIntoView({ block: "start", behavior: "smooth" });
  const toLatest = () => scroller.current?.scrollTo({ top: scroller.current.scrollHeight, behavior: "smooth" });

  const openProject = (target: "git" | "finder") => {
    setMenu(false);
    feedback.openProject(thread.id, target).catch((e) => onError(msg(e)));
  };

  return (
    <section className="fb-detail">
      {!hostBar && (
      <header className="fb-head">
        <div className="fb-headrow">
          {onBack && (
            <button className="fb-back" aria-label="Back to threads" onClick={onBack}>
              <span className="fb-flip">
                <Icon name="chev" size={16} />
              </span>
            </button>
          )}
          <div className="fb-title">{hideTitle ? null : thread.title}</div>
          {isPhone && (
            <button className={`fb-more${details ? " open" : ""}`} aria-label="Thread details" aria-expanded={details} onClick={toggleDetails}>
              <Icon name="down" size={14} />
            </button>
          )}
          {canManage && thread.waiting === 0 && (
            <button className={`fb-ghost fb-del${delArmed ? " armed" : ""}`} aria-label="Delete thread" onClick={() => (delArmed ? onDelete(thread.id) : armDelete())}>
              {delArmed ? "Delete thread?" : <Icon name="trash" size={14} />}
            </button>
          )}
          {thread.projectRoot && (
            <div className="fb-menuwrap">
              <button className="fb-ghost" onClick={() => setMenu((m) => !m)} aria-haspopup="menu" aria-expanded={menu}>
                Open project
              </button>
              {menu && (
                <div className="fb-menu" role="menu" onMouseLeave={() => setMenu(false)}>
                  {canOpenGit && (
                    <button role="menuitem" onClick={() => openProject("git")}>
                      Open in Solco Git
                    </button>
                  )}
                  <button role="menuitem" onClick={() => openProject("finder")}>
                    Reveal in Finder
                  </button>
                </div>
              )}
            </div>
          )}
        </div>
        {showMeta && (
        <div className="fb-meta">
          <span className="fb-chip">{thread.project}</span>
          {thread.branch && (
            <span className="fb-chip">
              {thread.branch}
              {thread.worktree ? ", worktree" : ""}
            </span>
          )}
          {thread.client && (
            <span className="fb-chip">
              {thread.client}
              {thread.clientVersion ? ` ${thread.clientVersion}` : ""}
            </span>
          )}
          <span className="fb-chip">{asks.length === 1 ? "1 ask" : `${asks.length} asks`}</span>
        </div>
        )}
        {showMeta && (
        <div className="fb-when">
          Started {clock(thread.createdAt)} · Last activity {clock(thread.lastAt)}
        </div>
        )}
      </header>
      )}
      <div className="fb-scroll" ref={scroller} onScroll={onScroll}>
        <div className="fb-tl">
          {thread.task && <TaskCard text={thread.task} />}
          {asks.map((ask, n) => {
            const prev = n ? asks[n - 1] : null;
            const gap = prev ? ask.createdAt - (prev.resolvedAt || prev.createdAt) : 0;
            return (
              <div className="fb-it" key={ask.id} data-ask={ask.id}>
                {gap > GAP_MIN_MS && <div className="fb-gap">Quiet for {span(gap)}</div>}
                <AskItem
                  ask={ask}
                  thread={thread}
                  online={online}
                  primary={ask.id === lastPending}
                  canPick={canPick}
                  onChanged={onChanged}
                  onError={onError}
                />
              </div>
            );
          })}
        </div>
      </div>
      {(quote || newAsk || replyBelow) && (
        <div className={`fb-pills${lastPending ? " up" : ""}`}>
          {quote && (
            <button
              className="fb-pill"
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => {
                window.dispatchEvent(new CustomEvent("fb-quote", { detail: quote }));
                document.getSelection()?.removeAllRanges();
                setQuote(null);
              }}
            >
              Quote in reply
            </button>
          )}
          {newAsk ? (
            <button className="fb-pill" onClick={() => { goTo(`[data-ask="${CSS.escape(newAsk)}"]`); setNewAsk(""); }}>
              New question <Icon name="down" size={12} />
            </button>
          ) : (
            replyBelow && (
              <button className="fb-pill" onClick={() => goTo(`[data-form="${CSS.escape(lastPending)}"]`)}>
                Reply <Icon name="down" size={12} />
              </button>
            )
          )}
        </div>
      )}
      {away && !newAsk && !replyBelow && (
        <button className={`fb-jump${lastPending ? " up" : ""}`} aria-label="Back to latest" onClick={toLatest}>
          <Icon name="down" size={14} />
        </button>
      )}
    </section>
  );
}

/** An Agent's message text; on the phone a long one folds to a few lines until "Show more". */
function Desc({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = isPhone && isLongText(text);
  return (
    <div className={`fb-descwrap${long && !open ? " clamp" : ""}`}>
      <div className="fb-desc">
        <Markdown text={text} />
      </div>
      {long && (
        <button className="fb-link" onClick={() => setOpen((o) => !o)}>
          {open ? "Show less" : "Show more"}
        </button>
      )}
    </div>
  );
}

/** The user's original request, pinned above the conversation (the Agent sends it with the thread's first ask). */
function TaskCard({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const long = isLongText(text);
  return (
    <div className="fb-it">
      <div className={`fb-task${long && !open ? " clamp" : ""}`}>
        <div className="fb-nh">
          <span>
            <b>Task</b>
          </span>
          <CopyButton text={text} label="Copy task" />
        </div>
        <div className="fb-desc">
          <Markdown text={text} />
        </div>
        {long && (
          <button className="fb-link" onClick={() => setOpen((o) => !o)}>
            {open ? "Show less" : "Show more"}
          </button>
        )}
      </div>
    </div>
  );
}

function AskItem(props: { ask: Ask; thread: Thread; online: boolean; primary: boolean; canPick: boolean; onChanged: () => void; onError: (m: string) => void }) {
  const { ask, thread, online, primary, canPick, onChanged, onError } = props;
  const [late, setLate] = useState(false);
  const who = thread.client || "Agent";
  const asked = (
    <div className="fb-ask">
      <div className="fb-who">
        <span className="fb-glyph sm">{glyphOf(thread.client)}</span>
        <span>
          <b>{who}</b> · {clock(ask.createdAt)}
        </span>
        <CopyButton text={askText(ask)} label="Copy message" />
      </div>
      {ask.description && <Desc text={ask.description} />}
      {ask.state !== "pending" && ask.questions.map((q) => <div className="fb-qt" key={q.id}><Markdown text={q.text} /></div>)}
    </div>
  );
  if (ask.state === "pending") {
    return (
      <div className="fb-form-wrap">
        <AnswerForm ask={ask} thread={thread} online={online} primary={primary} canPick={canPick} onChanged={onChanged} onError={onError} />
      </div>
    );
  }
  let reply;
  switch (ask.state) {
    case "answered":
      reply = (
        <div className="fb-reply">
          <div className="fb-bub">
            {ask.questions
              .map((q) => answerText(ask.answers?.[q.id]))
              .filter(Boolean)
              .join("\n")}
          </div>
          {!!ask.context?.length && (
            <div className="fb-refs">
              {ask.context.map((r) => (
                <span className="fb-ref" key={`${r.kind}:${r.name}`} title={r.name}>
                  <Icon name={refIcon(r.kind)} size={12} />
                  <span>{r.name}</span>
                </span>
              ))}
            </div>
          )}
          {!!ask.attachmentCount && <Thumbs askId={ask.id} count={ask.attachmentCount} />}
          <small>
            {ask.late ? `Late answer after ${took(ask)}` : `Answered in ${took(ask)}`}
            {ask.late && !ask.lateDelivered ? ", reaches the agent with its next question" : ""}
            {ask.attachmentCount ? `, ${ask.attachmentCount} image${ask.attachmentCount > 1 ? "s" : ""}` : ""}
            <CopyButton
              text={ask.questions
                .map((q) => answerText(ask.answers?.[q.id]))
                .filter(Boolean)
                .join("\n")}
              label="Copy answer"
            />
          </small>
        </div>
      );
      break;
    case "ended":
      reply = (
        <div className="fb-reply">
          <div className="fb-bub none">Ended without an answer</div>
        </div>
      );
      break;
    default:
      reply = (
        <div className="fb-reply">
          <div className="fb-bub none">
            {ask.message || "No answer, the agent stopped waiting"}
            {!late && (
              <button className="fb-link" onClick={() => setLate(true)}>
                Answer anyway
              </button>
            )}
          </div>
          {(ask.resolvedAt ?? 0) > 0 && <small>After {took(ask)}</small>}
        </div>
      );
  }
  return (
    <>
      {asked}
      {reply}
      {ask.state === "expired" && late && (
        <div className="fb-form-wrap">
          <AnswerForm ask={ask} thread={thread} online={online} primary={false} canPick={canPick} lateMode onChanged={onChanged} onError={onError} />
        </div>
      )}
    </>
  );
}

function AnswerForm(props: {
  ask: Ask;
  thread: Thread;
  online: boolean;
  primary: boolean;
  canPick: boolean;
  lateMode?: boolean;
  onChanged: () => void;
  onError: (m: string) => void;
}) {
  const { ask, thread, online, primary, canPick, lateMode, onChanged, onError } = props;
  const [, bump] = useState(0);
  const queueing = useContext(QueueingContext);
  const queuedAt = useContext(QueuedContext);
  const [picking, setPicking] = useState<PickKind | null>(null);
  const refs = (refDrafts[ask.id] ||= []);
  const queued = queuedAt[ask.id];
  const [sending, setSending] = useState(false);
  const touched = useRef<string | null>(null); // the question last pointed at: where a number key picks
  const draft = (drafts[ask.id] ||= {});
  const get = (q: Question): Draft => (draft[q.id] ||= { selected: [], custom: "" });
  const ready = ask.questions.every((q) => !q.required || get(q).selected.length > 0 || get(q).custom.trim() !== "");
  const set = (fn: () => void) => {
    if (queuedAt[ask.id]) return; // a queued answer is frozen: "Edit" takes it back out first
    fn();
    work.threads[ask.id] = thread.id;
    saveDrafts(ask.id);
    bump((n) => n + 1);
  };
  const pick = (q: Question, option: string) =>
    set(() => {
      const d = get(q);
      d.custom = "";
      if (q.type === "multiple") d.selected = d.selected.includes(option) ? d.selected.filter((o) => o !== option) : [...d.selected, option];
      else d.selected = [option];
    });

  // Where a quick reply lands: the first free-text question, else the first choice question that takes custom text.
  const replyTo = ask.questions.find((q) => q.type === "text") ?? ask.questions.find((q) => q.allowCustom);
  const useReply = (text: string) =>
    replyTo &&
    set(() => {
      const d = get(replyTo);
      d.custom = text;
      if (replyTo.type !== "multiple") d.selected = [];
    });
  const suggested = (ask.suggest ?? []).filter((s) => !refs.some((r) => r.kind === s.kind && r.name === s.name));
  const addRef = (r: { kind: string; name: string }) => set(() => (refDrafts[ask.id] = [...refs, { kind: r.kind, name: r.name }]));

  const send = useCallback(() => {
    if (sending || !online || !ready || queuedAt[ask.id]) return;
    setSending(true);
    const answers: Record<string, Draft> = {};
    for (const q of ask.questions) {
      const d = drafts[ask.id]?.[q.id];
      if (d && (d.selected.length || d.custom.trim())) answers[q.id] = { selected: [...d.selected], custom: d.custom.trim() };
    }
    const sent = [...(refDrafts[ask.id] ?? [])];
    feedback
      .answer(ask.id, answers, [], sent)
      .then(() => {
        delete drafts[ask.id];
        delete refDrafts[ask.id];
        saveDrafts();
        onChanged();
      })
      .catch((e) => {
        // The Mac cannot be reached: the phone's native layer now holds the answer and sends it when the Mac is back;
        // the next read lists it as queued and freezes this form. The draft stays (Edit brings it back).
        if (isQueued(e)) onChanged();
        else onError(msg(e));
      })
      .finally(() => setSending(false));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ask.id, sending, online, ready, queuedAt, onChanged, onError]);

  // Keys, for the newest waiting form only: 1-9 pick an option of the first choice question, ⌘↵ sends.
  useEffect(() => {
    if (!primary) return;
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
        e.preventDefault();
        send();
        return;
      }
      const el = e.target as HTMLElement;
      if (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || e.metaKey || e.ctrlKey || e.altKey) return;
      const n = Number(e.key);
      if (!(n >= 1 && n <= 9)) return;
      const q = choiceFor(ask.questions, touched.current, n);
      if (q?.options) {
        e.preventDefault();
        pick(q, q.options[n - 1]);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [primary, ask.id, send]);

  // A phone keyboard takes the lower half of the page a moment after the focus: bring the field being typed in
  // back above it, once the page has been resized (never the form's end: a tall form would jump past the field).
  const formRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!isPhone) return;
    const settle = () => {
      const form = formRef.current;
      const field = document.activeElement;
      if (form && field && form.contains(field) && takesKeyboard(field)) field.scrollIntoView({ block: "center", behavior: "smooth" });
    };
    window.addEventListener("resize", settle);
    return () => window.removeEventListener("resize", settle);
  }, []);

  // "2/5 answered": which questions are still open; the button brings the first one (a required one first) on screen.
  const answered = (q: Question) => get(q).selected.length > 0 || get(q).custom.trim() !== "";
  const open = ask.questions.filter((q) => !answered(q));
  const goOpen = () => {
    const q = open.find((x) => x.required) ?? open[0];
    if (q) formRef.current?.querySelector(`[data-q="${CSS.escape(q.id)}"]`)?.scrollIntoView({ block: "center", behavior: "smooth" });
  };

  // A passage quoted from the Agent's message (the thread's "Quote in reply" pill) is added to the reply box.
  const quoteInto = useRef<(text: string) => void>(() => {});
  quoteInto.current = (text) => {
    if (!replyTo || queued) return;
    set(() => {
      const d = get(replyTo);
      d.custom = appendQuote(d.custom, text);
      if (replyTo.type !== "multiple") d.selected = [];
    });
    formRef.current?.querySelector(`[data-q="${CSS.escape(replyTo.id)}"]`)?.scrollIntoView({ block: "center", behavior: "smooth" });
  };
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ ask: string; text: string }>).detail;
      if (d.ask === ask.id) quoteInto.current(d.text);
    };
    window.addEventListener("fb-quote", on);
    return () => window.removeEventListener("fb-quote", on);
  }, [ask.id]);

  const hasDraft = refs.length > 0 || ask.questions.some((q) => answered(q));
  // The phone keeps its foot compact (2026-11-15): the always-true "Goes straight back to the agent." gets no row; only a state worth knowing does.
  const calm = !queued && online && !queueing && !lateMode && !ask.disconnected;
  const hint = queued
    ? "Queued: it goes out as soon as your Mac is reachable."
    : !online
    ? "Feedback service is offline."
    : queueing
      ? "Can't reach your Mac. Send keeps the answer and delivers it once it is back."
      : lateMode
        ? "The agent stopped waiting. This reaches it with its next question."
      : ask.disconnected
        ? "The agent isn't listening right now. Your answer is kept for when it asks again."
        : "Goes straight back to the agent.";

  return (
    <div className="fb-form" data-form={ask.id} ref={formRef} onFocus={(e) => { const field = e.target; if (isPhone && takesKeyboard(field)) window.setTimeout(() => field.scrollIntoView({ block: "center", behavior: "smooth" }), 350); }}>
      <div className="fb-nh">
        <span className="fb-glyph sm">{glyphOf(thread.client)}</span>
        <span>
          <b>{thread.client || "Agent"}</b> · {clock(ask.createdAt)} · {lateMode ? "expired" : `waiting for you · ${waited(Date.now() - ask.createdAt)}`}
        </span>
        <CopyButton text={askText(ask)} label="Copy message" />
      </div>
      {ask.description && <Desc text={ask.description} />}
      <fieldset className="fb-fields" disabled={!!queued}>
      {ask.questions.map((q) => {
        const d = get(q);
        return (
          <div key={q.id} data-q={q.id} onPointerDownCapture={() => (touched.current = q.id)} onFocusCapture={() => (touched.current = q.id)}>
            <div className="fb-qt"><Markdown text={q.text} /></div>
            {q.type === "text" ? (
              <AutoTextarea
                aria-label={q.text}
                placeholder={q.placeholder || "Type an answer"}
                value={d.custom}
                onChange={(e) => set(() => (d.custom = e.target.value))}
              />
            ) : (
              <div className="fb-opts">
                {(q.options ?? []).map((o, k) => (
                  <button key={o} className={`fb-opt${d.selected.includes(o) ? " on" : ""}`} aria-pressed={d.selected.includes(o)} onClick={() => pick(q, o)}>
                    <kbd>{k + 1}</kbd>
                    <span>{o}</span>
                  </button>
                ))}
                {q.allowCustom && (
                  <>
                  <AutoTextarea
                    className="fb-other"
                    aria-label={`${q.text} (something else)`}
                    placeholder="Something else…"
                    value={d.custom}
                    onChange={(e) =>
                      set(() => {
                        d.custom = e.target.value;
                        if (q.type !== "multiple" && e.target.value) d.selected = [];
                      })
                    }
                  />
                  {q.type !== "multiple" && d.custom.trim() !== "" && <div className="fb-hint fit fb-instead">Sent instead of the options above</div>}
                  </>
                )}
              </div>
            )}
          </div>
        );
      })}
      </fieldset>
      {canPick && !queued && (
        <div className="fb-ctx">
          <button className={`fb-tool${picking === "files" ? " on" : ""}`} onClick={() => setPicking(picking === "files" ? null : "files")} aria-expanded={picking === "files"}>
            <Icon name="read" size={14} />
            File
          </button>
          <button className={`fb-tool${picking === "skills" ? " on" : ""}`} onClick={() => setPicking(picking === "skills" ? null : "skills")} aria-expanded={picking === "skills"}>
            <Icon name="sparkles" size={14} />
            Skill
          </button>
          {refs.map((r) => (
            <span className="fb-ref" key={`${r.kind}:${r.name}`} title={r.name}>
              <Icon name={refIcon(r.kind)} size={12} />
              <span>{r.name}</span>
              <button aria-label={`Remove ${r.name}`} onClick={() => set(() => (refDrafts[ask.id] = refs.filter((x) => !(x.kind === r.kind && x.name === r.name))))}>
                <Icon name="x" size={12} />
              </button>
            </span>
          ))}
        </div>
      )}
      {canPick && !queued && suggested.length > 0 && (
        <div className="fb-ctx" aria-label="Suggested by the agent">
          <span className="fb-hint fit">Suggested</span>
          {suggested.map((s) => (
            <button className="fb-ref sug" key={`${s.kind}:${s.name}`} title={s.name} onClick={() => addRef(s)}>
              <Icon name="plus" size={12} />
              <Icon name={refIcon(s.kind)} size={12} />
              <span>{s.name}</span>
            </button>
          ))}
        </div>
      )}
      {replyTo && !queued && <QuickReplies current={get(replyTo).custom} onUse={useReply} />}
      {canPick && !queued && picking && (
        <ContextPicker
          threadId={thread.id}
          kind={picking}
          picked={refs}
          onError={onError}
          onClose={() => setPicking(null)}
          onToggle={(it) =>
            set(() => {
              const has = refs.some((x) => x.kind === it.kind && x.name === it.name);
              refDrafts[ask.id] = has ? refs.filter((x) => !(x.kind === it.kind && x.name === it.name)) : [...refs, { kind: it.kind, name: it.name }];
            })
          }
        />
      )}
      <div className="fb-send">
        {!(isPhone && calm) && <span className="fb-hint">{hint}{hasDraft && !queued ? " Draft saved on this device." : ""}</span>}
        {ask.questions.length > 1 &&
          (open.length > 0 ? (
            <button className="fb-prog" onClick={goOpen}>
              {ask.questions.length - open.length}/{ask.questions.length} answered · Next
            </button>
          ) : (
            <span className="fb-prog done">All answered</span>
          ))}
        {!lateMode && !queued && (
          <button className="fb-ghost" disabled={!online} onClick={() => feedback.end(ask.id).then(onChanged).catch((e) => onError(msg(e)))}>
            Dismiss
          </button>
        )}
        {queued ? (
          <>
            <button className="fb-ghost" onClick={() => feedback.cancelQueued(ask.id).then(onChanged).catch((e) => onError(msg(e)))}>
              Edit
            </button>
            <button className="fb-primary" onClick={onChanged}>
              Send now
            </button>
          </>
        ) : (
          <button className="fb-primary" disabled={!ready || !online || sending} onClick={send}>
            {queueing ? "Queue answer" : "Send"}
          </button>
        )}
      </div>
    </div>
  );
}

function Stale({ at, retryAt, onRetry }: { at: number; retryAt: number; onRetry: () => void }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!retryAt) return;
    setNow(Date.now());
    const t = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(t);
  }, [retryAt]);
  const left = retryAt > now ? Math.ceil((retryAt - now) / 1000) : 0;
  return (
    <div className="fb-banner warn" role="status">
      <span>Can't reach your Mac. Showing the copy saved at {clock(at)}; {left > 0 ? `retrying in ${left}s…` : "retrying…"}</span>
      <button onClick={onRetry}>Retry</button>
    </div>
  );
}

function Offline({ onRetry }: { onRetry: () => void }) {
  return (
    <div className="fb-banner warn">
      <span>Feedback service isn't running. Waiting asks can't be answered until it is back.</span>
      <button onClick={onRetry}>Retry</button>
    </div>
  );
}

function Empty({ onConnect }: { onConnect?: () => void }) {
  return (
    <div className="fb-empty">
      <span className="fb-glyph big">
        <Icon name="agent" size={20} />
      </span>
      <h2>No feedback yet</h2>
      <p>
        Agents that call the <code>interactive_feedback</code> MCP tool show up here, one thread per project and run.
      </p>
      {onConnect && (
        <button className="fb-primary" onClick={onConnect}>
          Connect an Agent
        </button>
      )}
    </div>
  );
}
