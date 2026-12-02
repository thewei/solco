import React, { memo, useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import ReactMarkdown from "react-markdown";
import rehypeHighlight from "rehype-highlight";
import remarkGfm from "remark-gfm";
import type { ChatChange, ChatStep, ChatTurn } from "./mygo";
import { Icon, type IconName } from "./icons";
import { WorkingLine } from "./dock";
import { SubagentBlock, SubagentContext } from "./subagents";
import { copyText } from "./clipboard";
import "./markdown.css";

/**
 * One transcript row, shaped by designs/chat-view (A+B, amended 2026-12-01):
 * the user speaks in a neutral bubble; the assistant is plain reading text
 * with no container; thinking folds into its own summary line while tool calls
 * render directly in the timeline in chronological order; a settled turn that
 * edited files ends in a changes card. Fenced blocks share one face: an SVG block
 * previews its picture and a mermaid block renders a diagram, each with a
 * one-tap source view. Presentation only: every fact comes from the bridge
 * projection.
 */

type Turn = ChatTurn;
type Step = ChatStep;

export interface TurnProps {
  turn: Turn;
  /** Forces the assistant turn to render as live without cloning `turn` (preserves React.memo). */
  forceLive?: boolean;
  /** Stable key for this turn so virtualized rows preserve expanded fold state. */
  turnKey?: string;
  /** Conversation-scoped map persisting thinking/tool fold state across virtual unmount. */
  expandedMap?: Map<string, boolean>;
  /** The preceding user row's timestamp: the first run's duration boundary. */
  startMs?: number;
  /** Local repository root, to show tool paths repo-relative. */
  root?: string;
  canReview: boolean;
  onReview: (path: string) => void;
  isLast: boolean;
  /** Puts a sent prompt back into the composer to edit and send again; absent on a read-only transcript. */
  onReuse?: (text: string) => void;
}

/**
 * A touch screen has no hover: tapping a turn's own text opens (and closes)
 * its footer — time, copy, edit and resend — while links, buttons, code and a
 * text selection keep their taps. Elsewhere the footer is hover/last-turn as before.
 */
function useFootTap() {
  const [open, setOpen] = useState(false);
  const onClick = (event: React.MouseEvent<HTMLElement>) => {
    if (document.documentElement.dataset.host !== "phone") return;
    const target = event.target as Element;
    if (target.closest("a, button, pre, input, textarea, summary, [role=tab]")) return;
    if (window.getSelection()?.toString()) return;
    setOpen((value) => !value);
  };
  return { cls: open ? " open" : "", onClick };
}

export const TurnRow = React.memo(function TurnRow(props: TurnProps) {
  const { turn } = props;
  const tap = useFootTap();
  if (turn.user) {
    const shown = userDisplay(turn.text ?? "");
    return (
      <div className={`turn user${tap.cls}`} onClick={tap.onClick}>
        <UserBubble text={shown.text} className={shown.output ? "bubble out" : "bubble"} />
        <Foot turn={turn} source={shown.text} onReuse={shown.output ? undefined : props.onReuse} />
      </div>
    );
  }
  return <AssistantRow {...props} tap={tap} />;
});

/** A prompt on its way to the agent (or one that did not arrive). */
export interface Outbox {
  text: string;
  status: "sending" | "failed" | "uncertain";
  reason?: string;
}

export function OutboxRow({
  outbox,
  onRetry,
  onEdit,
  onDiscard,
}: {
  outbox: Outbox;
  onRetry: () => void;
  onEdit: () => void;
  onDiscard: () => void;
}) {
  const shown = userDisplay(outbox.text);
  const failed = outbox.status !== "sending";
  return (
    <div className={`turn user outbox ${outbox.status}`}>
      <div className="bubble">{mentions(shown.text)}</div>
      <div className="delivery" role="status" aria-live="polite">
        {outbox.status === "sending" ? (
          <>
            <span className="spin" aria-hidden /> Sending…
          </>
        ) : (
          <>
            <Icon name="warn" size={13} />
            <span>{outbox.status === "uncertain" ? "Delivery uncertain — check the agent before resending" : "Not delivered"}</span>
            {outbox.status === "failed" ? (
              <button type="button" onClick={onRetry}>
                Retry
              </button>
            ) : null}
            <button type="button" onClick={onEdit}>
              Edit
            </button>
            <button type="button" onClick={onDiscard}>
              Discard
            </button>
          </>
        )}
      </div>
      {failed && outbox.reason && outbox.status === "failed" ? <div className="delivery-why">{outbox.reason}</div> : null}
    </div>
  );
}

function AssistantRow({ turn, forceLive, turnKey, expandedMap, startMs, root, canReview, onReview, isLast, tap }: TurnProps & { tap: { cls: string; onClick: (event: React.MouseEvent<HTMLElement>) => void } }) {
  const isLive = Boolean(turn.live || forceLive);
  const steps = effectiveSteps(turn);
  const { byId } = useContext(SubagentContext);
  const segs = segments(steps, byId);
  const lastSeg = segs[segs.length - 1];
  // Between steps the agent is busy but nothing is visibly running: the
  // Working line stands in, after a short grace so it never flashes.
  const idle =
    isLive &&
    (segs.length === 0 ||
      (lastSeg.kind === "tools" && !lastSeg.items.some(isRunning)) ||
      (lastSeg.kind === "agents" && !lastSeg.ids.some((id) => byId.get(id)?.status === "running")));
  const showWorking = useDelayed(idle, 250, steps.length);

  const keyPrefix = turnKey ?? "turn";
  let boundary = startMs;
  const body = segs.map((seg, index) => {
    if (seg.kind === "text") {
      boundary = seg.step.tsMs ?? boundary;
      const streaming = isLive && index === segs.length - 1;
      return <Markdown key={seg.at} text={seg.step.text ?? ""} caret={streaming} />;
    }
    if (seg.kind === "agents") return <SubagentBlock key={seg.at} ids={seg.ids} />;
    const from = boundary;
    boundary = seg.items[seg.items.length - 1].tsMs ?? boundary;
    const live = isLive && index === segs.length - 1;
    if (seg.kind === "thinking") {
      return (
        <ThinkingBlock
          key={seg.at}
          foldKey={`${keyPrefix}:think:${seg.at}`}
          expandedMap={expandedMap}
          items={seg.items}
          boundary={from}
          live={live}
        />
      );
    }
    return (
      <div key={seg.at} className="run">
        {seg.items.map((step, i) => (
          <ToolRow
            key={i}
            foldKey={`${keyPrefix}:tool:${seg.at}:${i}:${step.toolName ?? ""}`}
            expandedMap={expandedMap}
            step={step}
            running={live && isRunning(step)}
            root={root}
          />
        ))}
      </div>
    );
  });

  const changes = turn.changes ?? [];
  return (
    <LiveTurnContext.Provider value={isLive}>
      <div className={`turn assistant${isLive ? " live" : ""}${isLast ? " last" : ""}${tap.cls}`} onClick={tap.onClick}>
        {body}
        {showWorking ? (
          <div className="run" role="status" aria-live="polite">
            <WorkingLine sinceMs={boundary} />
          </div>
        ) : null}
        {turn.failed ? (
          <div className="stopped">
            <Icon name="warn" />
            Stopped
          </div>
        ) : null}
        {!isLive && changes.length > 0 ? (
          <ChangesCard changes={changes} canReview={canReview} onReview={onReview} />
        ) : null}
        {isLive ? null : <Foot turn={turn} source={turn.narration ?? ""} startMs={startMs} markdown />}
      </div>
    </LiveTurnContext.Provider>
  );
}

// ---- steps ----

/** The ordered chain; turns without one (older projections) synthesize it. */
function effectiveSteps(turn: Turn): Step[] {
  if (turn.steps?.length) return turn.steps;
  const steps: Step[] = [];
  if (turn.thinking) steps.push({ kind: "thinking", text: turn.thinking });
  for (const tool of turn.tools ?? []) {
    steps.push({
      kind: "tool",
      toolName: tool.name,
      toolInput: tool.input,
      toolOutput: tool.output,
      toolError: tool.isError,
      toolDone: true,
    });
  }
  if (turn.narration) steps.push({ kind: "narration", text: turn.narration });
  return steps;
}

export type Seg =
  | { kind: "text"; step: Step; at: number }
  | { kind: "agents"; ids: string[]; at: number }
  | { kind: "thinking"; items: Step[]; at: number }
  | { kind: "tools"; items: Step[]; at: number };

/** Narration stays on its own; thinking folds by itself while tool calls stay
 *  directly visible in chronological order (never swallowed by Thought).
 *  Tool calls that spawned sub-agents gather into one block at the first spawn
 *  (unknown ids stay ordinary tool rows). */
export function segments(steps: Step[], known: ReadonlyMap<string, unknown>): Seg[] {
  const out: Seg[] = [];
  let thinking: Extract<Seg, { kind: "thinking" }> | null = null;
  let tools: Extract<Seg, { kind: "tools" }> | null = null;
  let agents: Extract<Seg, { kind: "agents" }> | null = null;
  steps.forEach((step, at) => {
    const spawned = step.kind === "tool" ? (step.subagentIds ?? []).filter((id) => known.has(id)) : [];
    if (spawned.length > 0) {
      if (!agents) {
        agents = { kind: "agents", ids: [], at };
        out.push(agents);
      }
      for (const id of spawned) if (!agents.ids.includes(id)) agents.ids.push(id);
      thinking = null;
      tools = null;
      return;
    }
    if (step.kind === "thinking") {
      tools = null;
      agents = null;
      if (!thinking) {
        thinking = { kind: "thinking", items: [], at };
        out.push(thinking);
      }
      thinking.items.push(step);
      return;
    }
    if (step.kind === "tool") {
      thinking = null;
      agents = null;
      if (!tools) {
        tools = { kind: "tools", items: [], at };
        out.push(tools);
      }
      tools.items.push(step);
      return;
    }
    thinking = null;
    tools = null;
    agents = null;
    out.push({ kind: "text", step, at });
  });
  return out;
}

function isRunning(step: Step): boolean {
  // toolDone is the bridge's "result landed" flag: an empty result is still a
  // result, so a finished call with no output never reads as running.
  return step.kind === "tool" && !step.toolDone && !step.toolError;
}

// ---- thinking (one summary line, opening into thinking blocks only) ----

function ThinkingBlock({
  foldKey,
  expandedMap,
  items,
  boundary,
  live,
}: {
  foldKey: string;
  expandedMap?: Map<string, boolean>;
  items: Step[];
  boundary?: number;
  live: boolean;
}) {
  const [toggled, setToggled] = useState<boolean | null>(() =>
    expandedMap?.has(foldKey) ? (expandedMap.get(foldKey) ?? null) : null,
  );
  const open = toggled ?? live;
  const seconds = thoughtSeconds(items, boundary);

  return (
    <div className={`run${open ? " open" : ""}`}>
      <button
        type="button"
        className={`runbtn${open ? " open" : ""}`}
        aria-expanded={open}
        onClick={() => {
          const next = !open;
          expandedMap?.set(foldKey, next);
          setToggled(next);
        }}
      >
        {live ? <span className="spin" /> : null}
        <span>
          {live ? (
            <span className="shim">Thinking…</span>
          ) : (
            <span className="v">{seconds ? `Thought for ${fmtDuration(seconds)}` : "Thought"}</span>
          )}
        </span>
        <span className="chev"><Icon name="chev" size={13} /></span>
      </button>
      {open ? (
        <div className="runbody">
          {items.map((step, index) => (
            <div key={index} className="think">{step.text}</div>
          ))}
        </div>
      ) : null}
    </div>
  );
}

/** Seconds spent thinking: each thinking step's gap from the step before it
 *  (provider timestamps mark when a block landed); undefined without data. */
function thoughtSeconds(items: Step[], boundary?: number): number | undefined {
  let previous = boundary;
  let total = 0;
  for (const step of items) {
    if (step.kind === "thinking" && step.tsMs && previous && step.tsMs > previous) {
      total += (step.tsMs - previous) / 1000;
    }
    if (step.tsMs) previous = step.tsMs;
  }
  const rounded = Math.round(total);
  return rounded >= 1 ? rounded : undefined;
}

// ---- tool rows ----

export type Category = "plan" | "agent" | "web" | "edit" | "read" | "search" | "command" | "step";

// Category vocabulary over the providers' tool names. Order matters: plan,
// agent and web names are checked first so "TodoWrite" is not an edit and
// "web_search" is not a code search.
export function toolCategory(name: string): Category {
  if (/todo|plan|update_steps/i.test(name)) return "plan";
  // Codex's wait/close/resume_agent only manage an agent already delegated.
  if (/^(wait|close|resume)_agent$/i.test(name)) return "step";
  // Antigravity's manage_task / define_subagent / manage_subagents manage tasks or definitions rather than delegating.
  if (/^(manage_task|define_subagent|manage_subagents)$/i.test(name)) return "step";
  if (/^(swarm|run_workflow)$/i.test(name)) return "agent";
  if (/task|agent|dispatch|spawn/i.test(name)) return "agent";
  if (/web|fetch|http|browse/i.test(name)) return "web";
  if (/edit|write|patch|apply|replace|delete/i.test(name)) return "edit";
  if (/read|view|\bcat\b|open/i.test(name)) return "read";
  if (/grep|glob|search|find|list|\bls\b/i.test(name)) return "search";
  if (/bash|command|exec|shell|terminal|run|cmd/i.test(name)) return "command";
  return "step";
}

const VERB: Record<Category, string> = {
  read: "Read",
  search: "Searched",
  edit: "Edited",
  command: "Ran",
  web: "Fetched",
  agent: "Delegated",
  plan: "Updated",
  step: "Used",
};

function ToolRow({
  foldKey,
  expandedMap,
  step,
  running,
  root,
}: {
  foldKey: string;
  expandedMap?: Map<string, boolean>;
  step: Step;
  running: boolean;
  root?: string;
}) {
  const [open, setOpen] = useState<boolean>(() => expandedMap?.get(foldKey) ?? false);
  const name = step.toolName ?? "";
  const cat = toolCategory(name);
  const input = step.toolInput ?? "";
  const failed = !!step.toolError;
  const hasDetail = !!(step.toolInput || step.toolOutput);

  let object: React.ReactNode = null;
  if (cat === "read" || cat === "edit") {
    // Some agents' one-line preview is their arguments' JSON; parse known path
    // fields first (covers extensionless files like Makefile/Dockerfile), then
    // fall back to matching a path-like token.
    const path = input.startsWith("{") ? extractToolPath(input) : input;
    object = path ? <PathLabel path={relativeTo(path, root)} /> : <span className="q">{input || name}</span>;
  } else if (cat === "command") {
    object = input ? <code className="cmd">{input}</code> : <span className="q">{name}</span>;
  } else if (cat === "plan") {
    object = <span className="q">task list</span>;
  } else if (cat === "step") {
    object = <span className="q">{[name, input].filter(Boolean).join(" ")}</span>;
  } else {
    object = <span className="q">{input || name}</span>;
  }

  return (
    <div className="tool">
      <button
        type="button"
        className={`trow${failed ? " err" : ""}${hasDetail ? " has-detail" : ""}`}
        aria-expanded={hasDetail ? open : undefined}
        onClick={() => {
          if (!hasDetail) return;
          const next = !open;
          expandedMap?.set(foldKey, next);
          setOpen(next);
        }}
      >
        <span className="lead">{running ? <span className="spin" /> : <Icon name={cat as IconName} size={13} />}</span>
        <span className="verb">{VERB[cat]}</span>
        {object}
        {failed ? <span className="meta err">failed</span> : null}
      </button>
      {open ? (
        <div className="tdetail">
          {step.toolInput ? <pre>{step.toolInput}</pre> : null}
          {step.toolOutput ? <pre>{step.toolOutput}</pre> : null}
        </div>
      ) : null}
    </div>
  );
}

const JSON_PATH = /(?:\/?[\w@.+~-]+\/)+[\w@.+~-]+(?:\.[A-Za-z0-9]{1,8})?/;

function extractToolPath(input: string): string | undefined {
  try {
    const parsed = JSON.parse(input) as Record<string, unknown>;
    if (parsed && typeof parsed === "object") {
      for (const key of ["path", "file_path", "target_file", "filePath", "targetFile"]) {
        const val = parsed[key];
        if (typeof val === "string" && val.trim() !== "") return val.trim();
      }
    }
  } catch {
    // truncated or non-JSON preview: fall through to regex token match
  }
  return input.match(JSON_PATH)?.[0];
}

function relativeTo(path: string, root?: string): string {
  return root && path.startsWith(`${root}/`) ? path.slice(root.length + 1) : path;
}

function PathLabel({ path }: { path: string }) {
  const at = path.lastIndexOf("/");
  return (
    <span className="path" data-path={path}>
      {at < 0 ? <b>{path}</b> : (
        <>
          <span>{path.slice(0, at + 1)}</span>
          <b>{path.slice(at + 1)}</b>
        </>
      )}
    </span>
  );
}

// ---- changes card ----

function Delta({ add, del }: { add: number; del: number }) {
  if (!add && !del) return null;
  return (
    <span className="delta">
      {add ? <i className="add">+{add}</i> : null}
      {del ? <i className="del">−{del}</i> : null}
    </span>
  );
}

/** Rows drawn before the card folds; the rest sit behind "Show all N files". */
const CHANGES_PREVIEW = 5;

function ChangesCard({
  changes,
  canReview,
  onReview,
}: {
  changes: ChatChange[];
  canReview: boolean;
  onReview: (path: string) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const counted = changes.filter((change) => change.counted);
  const add = counted.reduce((sum, change) => sum + (change.additions ?? 0), 0);
  const del = counted.reduce((sum, change) => sum + (change.deletions ?? 0), 0);
  const noun = `${changes.length} file${changes.length === 1 ? "" : "s"}`;
  const shown = expanded ? changes : changes.slice(0, CHANGES_PREVIEW);
  return (
    <div className="changes">
      <div className="chead">
        <span className="ttl">
          <Icon name="edit" />
          <span className="tt">{counted.length > 0 ? <>Changes<span className="tw"> in working tree</span></> : `Edited ${noun}`}</span>
          {counted.length > 0 ? <span className="o">{noun}</span> : null}
          <Delta add={add} del={del} />
        </span>
        {canReview ? (
          <button type="button" className="rev" title="Open Diff Review" onClick={() => onReview("")}>
            <Icon name="diff" size={13} />
            Review changes
          </button>
        ) : null}
      </div>
      {shown.map((change) => (
        <div className="crow" key={change.path}>
          {canReview && !change.path.startsWith("/") ? (
            <button type="button" className="cpath" onClick={() => onReview(change.path)}>
              <PathLabel path={change.path} />
            </button>
          ) : (
            <PathLabel path={change.path} />
          )}
          {change.counted ? <Delta add={change.additions ?? 0} del={change.deletions ?? 0} /> : null}
        </div>
      ))}
      {changes.length > CHANGES_PREVIEW ? (
        <button type="button" className="cmore" onClick={() => setExpanded(!expanded)}>
          <span className={`chev${expanded ? " open" : ""}`}>
            <Icon name="chev" size={13} />
          </span>
          {expanded ? "Show fewer" : `Show all ${changes.length} files`}
        </button>
      ) : null}
    </div>
  );
}

// ---- footer / copy ----

function Foot({
  turn,
  source,
  startMs,
  markdown,
  onReuse,
}: {
  turn: Turn;
  source: string;
  startMs?: number;
  markdown?: boolean;
  onReuse?: (text: string) => void;
}) {
  const [copied, setCopied] = useState("");
  const copy = (value: string, kind: string) => {
    void copyText(value).then((ok) => {
      if (!ok) return;
      setCopied(kind);
      window.setTimeout(() => setCopied(""), 1500);
    });
  };
  const seconds = turnSeconds(turn, startMs);
  const time = turn.tsMs ? formatTime(turn.tsMs) : "";
  return (
    <div className="foot">
      {time || seconds ? (
        <span className="t">{[time, seconds ? fmtDuration(seconds) : ""].filter(Boolean).join(" · ")}</span>
      ) : null}
      {source ? (
        <>
          <button
            type="button"
            className={`ib${copied ? " copied" : ""}`}
            title={markdown ? "Copy Markdown (⌥-click: plain text)" : "Copy"}
            aria-label={markdown ? "Copy Markdown" : "Copy"}
            onClick={(event) => (markdown && event.altKey ? copy(plainText(source), "txt") : copy(source, "md"))}
          >
            <Icon name={copied ? "check" : "copy"} />
          </button>
          {onReuse ? (
            <button type="button" className="ib" title="Edit and resend" aria-label="Edit and resend" onClick={() => onReuse(source)}>
              <Icon name="pencil" />
            </button>
          ) : null}
        </>
      ) : null}
    </div>
  );
}

/** Whole-turn duration: from the preceding user row to the last step. */
function turnSeconds(turn: Turn, startMs?: number): number | undefined {
  const steps = turn.steps ?? [];
  const end = [...steps].reverse().find((step) => step.tsMs)?.tsMs;
  if (!startMs || !end || end <= startMs) return undefined;
  const seconds = Math.round((end - startMs) / 1000);
  return seconds >= 1 ? seconds : undefined;
}

function fmtDuration(seconds: number): string {
  if (seconds < 60) return `${seconds}s`;
  return `${Math.floor(seconds / 60)}m ${String(seconds % 60).padStart(2, "0")}s`;
}

/** formatTime reads HH:mm for today; an older turn also names its day (and year, when it is not this one). */
function formatTime(tsMs: number): string {
  const at = new Date(tsMs);
  const clock = at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  const now = new Date();
  if (at.toDateString() === now.toDateString()) return clock;
  const day = at.toLocaleDateString([], at.getFullYear() === now.getFullYear() ? { month: "short", day: "numeric" } : { year: "numeric", month: "short", day: "numeric" });
  return `${day} ${clock}`;
}

// plainText strips common markdown syntax for the TXT copy variant.
function plainText(markdown: string): string {
  return markdown
    .replace(/```[^\n]*\n?/g, "")
    .replace(/`([^`]*)`/g, "$1")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/^#{1,6}\s+/gm, "")
    .replace(/[*_]{1,3}([^*_]+)[*_]{1,3}/g, "$1")
    .replace(/^\s*[-*+]\s+/gm, "• ");
}

/**
 * userDisplay turns Claude Code's transcript records of slash commands into
 * what the user typed and saw: `<command-name>/model</command-name>…
 * <command-args>haiku</command-args>` reads "/model haiku", and
 * `<local-command-stdout>…</local-command-stdout>` is the command's own
 * output (shown muted, no bubble). Anything else is the message itself.
 */
export function userDisplay(text: string): { text: string; output: boolean } {
  const out = /^\s*<local-command-std(?:out|err)>([\s\S]*?)<\/local-command-std(?:out|err)>\s*$/.exec(text);
  if (out) return { text: out[1].trim() || "(no output)", output: true };
  // Claude Code's own "a sub-agent finished" message: its summary line, muted.
  const note = /^\s*<task-notification>[\s\S]*?<summary>([\s\S]*?)<\/summary>[\s\S]*<\/task-notification>\s*$/.exec(text);
  if (note) return { text: note[1].trim(), output: true };
  const name = /<command-name>([\s\S]*?)<\/command-name>/.exec(text);
  if (name) {
    const args = /<command-args>([\s\S]*?)<\/command-args>/.exec(text)?.[1].trim();
    return { text: args ? `${name[1].trim()} ${args}` : name[1].trim(), output: false };
  }
  return { text, output: false };
}

/** A user message past ten lines starts folded to eight, with one line to open it (a pasted log must not fill the screen). */
function UserBubble({ text, className }: { text: string; className: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const [fold, setFold] = useState<{ limit: number; lines: number } | null>(null);
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const style = getComputedStyle(el);
      const line = parseFloat(style.lineHeight) || 24;
      const pad = parseFloat(style.paddingTop) + parseFloat(style.paddingBottom);
      const lines = Math.round((el.scrollHeight - pad) / line);
      setFold(lines > 10 ? { limit: line * 8 + pad, lines } : null);
    };
    measure();
    if (text.length <= 160 && !text.includes("\n")) return;
    if (typeof ResizeObserver !== "undefined") {
      const ro = new ResizeObserver(measure);
      ro.observe(el);
      return () => ro.disconnect();
    }
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [text]);
  const folded = fold !== null && !open;
  return (
    <>
      <div ref={ref} className={`${className}${folded ? " folded" : ""}`} style={folded ? { maxHeight: fold.limit } : undefined}>
        {mentions(text)}
      </div>
      {fold ? (
        <button type="button" className="bmore" onClick={() => setOpen(!open)}>
          {open ? "Show less" : `Show all ${fold.lines} lines`}
        </button>
      ) : null}
    </>
  );
}

/** @path mentions in a user message read as inline chips (@"a path with spaces" is one chip). */
function mentions(text: string): React.ReactNode {
  const re = /(^|[\s([{"'])(@"[^"\n]+"|@\S+)/g;
  const nodes: React.ReactNode[] = [];
  let cursor = 0;
  let key = 0;
  for (const hit of text.matchAll(re)) {
    const start = hit.index ?? 0;
    const lead = hit[1] ?? "";
    const token = hit[2] ?? "";
    const tokenStart = start + lead.length;
    if (tokenStart > cursor) nodes.push(text.slice(cursor, tokenStart));
    const path = token.replace(/^@"?|"$/g, "");
    // An absolute path (an attachment's cache file, say) reads as its file name; the whole path stays in data-path and the tooltip.
    const absolute = /^(\/|~\/)/.test(path);
    const name = absolute ? path.slice(path.lastIndexOf("/") + 1) || path : path;
    nodes.push(
      <span key={key++} className="mention" data-path={path} title={absolute ? path : undefined}>@{name}</span>,
    );
    cursor = tokenStart + token.length;
  }
  if (cursor === 0) return text;
  if (cursor < text.length) nodes.push(text.slice(cursor));
  return nodes;
}
// useDelayed turns a condition on only after it has held for ms; any change
// of key restarts the wait (the anti-flicker rule for the Working line).
function useDelayed(on: boolean, ms: number, key: unknown): boolean {
  const [shown, setShown] = useState(false);
  useEffect(() => {
    setShown(false);
    if (!on) return;
    const timer = window.setTimeout(() => setShown(true), ms);
    return () => window.clearTimeout(timer);
  }, [on, ms, key]);
  return on && shown;
}

// ---- markdown ----

// Pinned plugin arrays and component map: keeping stable references avoids
// recreating the unified Markdown/rehype compiler pipeline on every streaming chunk.
const REMARK_PLUGINS = [remarkGfm];
const REHYPE_PLUGINS = [rehypeHighlight];
const MARKDOWN_COMPONENTS = {
  pre: (props: React.HTMLAttributes<HTMLPreElement>) => <CodeBlock {...props} />,
  table: ({ node: _node, ...rest }: React.HTMLAttributes<HTMLTableElement> & { node?: unknown }) => (
    <div className="tbl">
      <table {...rest} />
    </div>
  ),
};

// Markdown renders assistant narration (GFM tables/lists, fenced code with
// highlighting). Raw HTML never passes through: react-markdown skips it.
// caret marks the streaming tail: a small dot follows the last character.
export const Markdown = memo(function Markdown({ text, caret }: { text: string; caret?: boolean }) {
  return (
    <div className={`prose${caret ? " caret" : ""}`}>
      <ReactMarkdown
        remarkPlugins={REMARK_PLUGINS}
        rehypePlugins={REHYPE_PLUGINS}
        components={MARKDOWN_COMPONENTS}
      >
        {text}
      </ReactMarkdown>
    </div>
  );
});

/** A fenced block taller than this many lines starts folded to FOLDED_LINES. */
const FOLD_OVER_LINES = 30;
const FOLDED_LINES = 14;

// An <img> refuses a standalone SVG without its namespace, which model-written SVG often omits.
function withSvgNamespace(svg: string): string {
  return /<svg\b[^>]*\sxmlns\s*=/i.test(svg) ? svg : svg.replace(/<svg\b/i, '<svg xmlns="http://www.w3.org/2000/svg"');
}

// ---- mermaid ----

// Mermaid loads lazily: the library is large and most turns carry no
// diagram, so nothing is evaluated until a mermaid block first renders.
let mermaidApi: Promise<typeof import("mermaid")["default"]> | null = null;
let mermaidTheme = "";

const MERMAID_BASE_CONFIG = {
  startOnLoad: false,
  // strict sanitizes labels and disables click callbacks: the page
  // renders agent-authored text, so the library's safe mode stays on.
  securityLevel: "strict" as const,
  // Parse failures surface as our own muted line, not the library's
  // error-bomb SVG injected into the page.
  suppressErrorRendering: true,
  fontFamily: '-apple-system, BlinkMacSystemFont, "SF Pro Text", sans-serif',
};

function loadMermaid(theme: string) {
  if (!mermaidApi) {
    mermaidApi = import("mermaid").then((mod) => mod.default);
  }
  // Pass the full base config on every initialize call so theme flips never
  // overwrite suppressErrorRendering, securityLevel, or fontFamily.
  if (mermaidTheme !== theme) {
    mermaidTheme = theme;
    return mermaidApi.then((mermaid) => {
      mermaid.initialize({
        ...MERMAID_BASE_CONFIG,
        theme: theme === "dark" ? "dark" : "default",
      });
      return mermaid;
    });
  }
  return mermaidApi;
}

// Each render needs an element id of its own: mermaid names its defs and
// clip paths after it, and two live diagrams must not collide.
let mermaidSeq = 0;

// errText condenses a parse failure (mermaid's message is multi-line HTML)
// into one quiet line.
function errText(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  const line = raw
    .replace(/<[^>]*>/g, "")
    .split("\n")
    .map((part) => part.trim())
    .find(Boolean);
  return (line ?? "This diagram could not be rendered").slice(0, 200);
}

const LiveTurnContext = React.createContext(false);

const pageThemeListeners = new Set<(theme: string) => void>();
let pageThemeObserver: MutationObserver | null = null;
function subscribePageTheme(listener: (theme: string) => void): () => void {
  pageThemeListeners.add(listener);
  if (!pageThemeObserver && typeof document !== "undefined") {
    pageThemeObserver = new MutationObserver(() => {
      const next = document.documentElement.dataset.theme ?? "light";
      for (const fn of pageThemeListeners) fn(next);
    });
    pageThemeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
  }
  return () => {
    pageThemeListeners.delete(listener);
    if (pageThemeListeners.size === 0 && pageThemeObserver) {
      pageThemeObserver.disconnect();
      pageThemeObserver = null;
    }
  };
}

// usePageTheme shares a single MutationObserver across all code blocks.
function usePageTheme(enabled: boolean): string {
  const read = () => (typeof document !== "undefined" ? document.documentElement.dataset.theme ?? "light" : "light");
  const [theme, setTheme] = useState(read);
  useEffect(() => {
    if (!enabled) return;
    setTheme(read());
    return subscribePageTheme(setTheme);
  }, [enabled]);
  return theme;
}

function CodeBlock({ children, ...rest }: React.HTMLAttributes<HTMLPreElement>) {
  const ref = useRef<HTMLPreElement>(null);
  const isLiveTurn = React.useContext(LiveTurnContext);
  const [copied, setCopied] = useState(false);
  const [lines, setLines] = useState(0);
  const [expanded, setExpanded] = useState(false);
  // An SVG block shows its picture first; Code is one tap away, and a block
  // the image decoder refuses (a half-streamed or invalid SVG) stays code.
  // A mermaid block runs the same shape through the library's own parser.
  const [view, setView] = useState<"preview" | "code">("preview");
  const [svgBroken, setSvgBroken] = useState(false);
  const child = React.Children.toArray(children)[0] as React.ReactElement<{ className?: string }> | undefined;
  const lang = /language-([\w+#-]+)/.exec(child?.props?.className ?? "")?.[1] ?? "";
  const [source, setSource] = useState("");
  // Measured only when children change: avoids re-scanning textContent on unrelated renders.
  useLayoutEffect(() => {
    const text = ref.current?.textContent ?? "";
    setSource((prev) => (prev === text ? prev : text));
    const count = text === "" ? 0 : text.replace(/\n$/, "").split("\n").length;
    setLines((prev) => (prev === count ? prev : count));
  }, [children]);
  const isSvg = (lang === "svg" || lang === "xml") && /^\s*(<\?xml[^>]*>\s*)?<svg[\s>]/i.test(source);
  const isMermaid = lang === "mermaid";
  // Mermaid re-renders once the source settles (a stream redraws the block
  // per chunk, so each attempt waits out a 350ms lull) and on theme flips;
  // a parse failure falls back to the source with one muted reason line.
  const theme = usePageTheme(isMermaid);
  const [mmSvg, setMmSvg] = useState("");
  const [mmError, setMmError] = useState("");
  useEffect(() => setMmError(""), [source]);
  useEffect(() => {
    if (!(isMermaid && view === "preview") || source.trim() === "") return;
    let alive = true;
    const timer = window.setTimeout(() => {
      loadMermaid(theme)
        .then((mermaid) => mermaid.render(`s${++mermaidSeq}-d`, source))
        .then(({ svg }) => {
          if (alive) {
            setMmSvg(svg);
            setMmError("");
          }
        })
        .catch((err: unknown) => {
          if (alive) {
            setMmSvg("");
            setMmError(isLiveTurn ? "" : errText(err));
          }
        });
    }, 350);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [isMermaid, view, source, theme, isLiveTurn]);
  const svgShow = isSvg && view === "preview" && !svgBroken;
  const mmShow = isMermaid && view === "preview" && mmSvg !== "";
  const preview = svgShow || mmShow;
  useEffect(() => setSvgBroken(false), [source]);
  const foldable = !preview && lines > FOLD_OVER_LINES;
  const folded = foldable && !expanded;
  const copy = () => {
    if (source === "") return;
    void copyText(source).then((ok) => {
      if (!ok) return;
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    });
  };
  return (
    <div className={`codeb${folded ? " folded" : ""}`}>
      <div className="ch">
        <span>{lang}</span>
        {isSvg || isMermaid ? (
          <span className="ctabs" role="tablist">
            <button type="button" role="tab" aria-selected={preview} className={preview ? "on" : ""} onClick={() => setView("preview")}>
              {isMermaid ? "Diagram" : "Preview"}
            </button>
            <button type="button" role="tab" aria-selected={!preview} className={preview ? "" : "on"} onClick={() => setView("code")}>
              Code
            </button>
          </span>
        ) : null}
        <button type="button" className="ib cp" title="Copy" aria-label="Copy code" onClick={copy}>
          <Icon name={copied ? "check" : "copy"} size={13} />
        </button>
      </div>
      {svgShow ? (
        <div className="svgprev">
          <img
            src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(withSvgNamespace(source))}`}
            alt="SVG preview"
            onError={() => setSvgBroken(true)}
          />
        </div>
      ) : null}
      {mmShow ? (
        // Isolate rendered Mermaid SVG inside an <img> data URI so scripts and
        // DOM access cannot execute in the WebView origin.
        <div className="mmprev">
          <img
            src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(withSvgNamespace(mmSvg))}`}
            alt="Diagram preview"
            onError={() => {
              setMmSvg("");
              setMmError("This diagram could not be rendered");
            }}
          />
        </div>
      ) : null}
      {mmError && isMermaid && view === "preview" && !mmShow ? <div className="mmerr">{mmError}</div> : null}
      <pre ref={ref} {...rest} hidden={preview} style={folded ? { maxHeight: `${FOLDED_LINES * 1.62}em` } : undefined}>
        {children}
      </pre>
      {foldable ? (
        <button type="button" className="cfold" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
          {expanded ? "Show less" : `Show all ${lines} lines`}
        </button>
      ) : null}
    </div>
  );
}
