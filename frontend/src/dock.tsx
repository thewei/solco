import React, { useEffect, useState } from "react";
import type { ChatBridgeInteraction, ChatBridgeLink, ChatPlan, ChatPlanItem, SubagentCard } from "./mygo";
import { Icon } from "./icons";
import { StateSlot } from "./subagents";

/**
 * The docks above the composer, shaped by designs/chat-view (states, 2026-10-30):
 * the Tasks tray (the agent's own task list, read-only), the Question card
 * (structured interaction: options with their explanations, free-text row),
 * and the "waiting for you in the terminal" card when a prompt could not be
 * read structurally. Presentation only: every fact comes from the bridge.
 */

// ---- Tasks tray ----

const OPEN_STATES = new Set(["pending", "active", "blocked"]);

/** True once nothing is left to do (done / dropped only). */
export function planFinished(plan: ChatPlan): boolean {
  return plan.items.every((item) => !OPEN_STATES.has(item.status));
}

function TaskGlyph({ status, live }: { status: string; live: boolean }) {
  switch (status) {
    case "done":
      return (
        <span className="tg done" aria-label="done">
          <Icon name="check" size={11} stroke={2.6} />
        </span>
      );
    case "active":
      return live ? <span className="tg"><span className="spin" /></span> : <span className="tg active" aria-label="in progress" />;
    case "blocked":
      return <span className="tg blocked" aria-label="blocked"><Icon name="warn" size={12} /></span>;
    case "dropped":
      return <span className="tg dropped" aria-label="dropped" />;
    default:
      return <span className="tg pending" aria-label="pending" />;
  }
}

/**
 * The agent's task list. One card above the composer: a header line with the
 * count and the item in progress, opening into the list. Folded by default;
 * only the user's toggle opens it.
 */
export function TasksTray({
  plan,
  subagents = [],
  onOpenSubagent,
  live,
  forced,
  onToggle,
}: {
  plan?: ChatPlan;
  /** Sub-agents of the conversation: a second section, never paired with plan items. */
  subagents?: SubagentCard[];
  onOpenSubagent?: (id: string) => void;
  live: boolean;
  /** The composer's one-open-surface rule: true = this card was opened, false = another surface took the room. */
  forced?: boolean;
  onToggle?: (open: boolean) => void;
}) {
  const [toggled, setToggled] = useState<boolean | null>(null);
  useEffect(() => {
    if (forced === false) setToggled(false);
  }, [forced]);
  const items = plan?.items ?? [];
  const done = items.filter((item) => item.status === "done").length;
  const counted = items.filter((item) => item.status !== "dropped").length;
  const finished = plan ? planFinished(plan) : true;
  const running = subagents.filter((sub) => sub.status === "running").length;
  // Folded until the user opens it; another surface taking the room folds it again.
  const open = forced ?? toggled ?? false;
  const current = items.find((item) => item.status === "active") ?? items.find((item) => item.status === "pending");
  const runningLabel = running > 0 ? `${running} sub-agent${running === 1 ? "" : "s"} running` : "";

  let phase = "";
  return (
    <div className={`tasks${finished && running === 0 ? " finished" : ""}`}>
      <button type="button" className="thead" aria-expanded={open} onClick={() => {
          setToggled(!open);
          onToggle?.(!open);
        }}>
        <Icon name={plan ? "tasks" : "agent"} size={15} />
        <span className="ttl">{plan ? "Tasks" : "Sub-agents"}</span>
        {plan ? (
          <span className="cnt">
            {done}/{counted}
          </span>
        ) : null}
        <span className="cur">
          {[plan ? (finished ? "All done" : (current?.text ?? "")) : "", runningLabel].filter(Boolean).join(" · ")}
        </span>
        <span className={`chev${open ? " open" : ""}`}>
          <Icon name="chev" size={13} />
        </span>
      </button>
      {open ? (
        <ol className="tlist">
          {items.map((item: ChatPlanItem, index) => {
            const heading = item.phase && item.phase !== phase ? item.phase : "";
            phase = item.phase ?? phase;
            return (
              <React.Fragment key={index}>
                {heading ? <li className="tphase">{heading}</li> : null}
                <li className={`titem ${item.status}`}>
                  <TaskGlyph status={item.status} live={live} />
                  <span className="tx">{item.text}</span>
                </li>
              </React.Fragment>
            );
          })}
          {subagents.length > 0 ? (
            <>
              {plan ? <li className="tphase">Sub-agents</li> : null}
              {subagents.slice(-8).map((sub) => (
                <li key={sub.id} className="titem sub">
                  <button type="button" className="tsub" onClick={() => onOpenSubagent?.(sub.id)} title="Open the sub-agent's conversation">
                    <span className="tg">
                      <StateSlot status={sub.status} />
                    </span>
                    <span className="sub-kind">{sub.type || "Sub-agent"}</span>
                    <span className="tx">{sub.description}</span>
                  </button>
                </li>
              ))}
            </>
          ) : null}
        </ol>
      ) : null}
    </div>
  );
}

// ---- Question / approval card ----

export interface QuestionDockProps {
  interaction: ChatBridgeInteraction;
  textPrompt: { id: string; option: string } | null;
  textAnswer: string;
  answering: boolean;
  /** Only the primary active card binds global 1-9 keyboard shortcuts. */
  shortcutsActive?: boolean;
  composing: React.MutableRefObject<boolean>;
  onPick: (option: string) => void;
  /** Multi-select questions submit every ticked row together. */
  onPickMany: (options: string[]) => void;
  onTextChange: (text: string) => void;
  onTextSubmit: () => void;
  onTextCancel: () => void;
}

/** "Other (type your own)", "Type something.", "Chat about this", "Write-in...": rows that take typed text. */
export function isFreeTextOption(option: string): boolean {
  return /^(type something|chat about|other|write-in)\b/i.test(option.trim());
}

// inlineCode renders `backtick` spans as code; option descriptions are plain
// text otherwise (no Markdown engine for a one-line hint).
function inlineCode(text: string) {
  return text.split("`").map((part, i) => (i % 2 === 1 ? <code key={i}>{part}</code> : part));
}

export function QuestionDock(props: QuestionDockProps) {
  const { interaction, textPrompt, textAnswer, answering, composing } = props;
  const typing = textPrompt?.id === interaction.id;
  const permission = interaction.kind === "permission";
  const options = interaction.options;
  const multi = Boolean(interaction.multi);
  // Ticked rows of a multi-select question (the user's local draft).
  const [ticked, setTicked] = useState<string[]>([]);
  const toggle = (option: string) =>
    setTicked((current) => (current.includes(option) ? current.filter((o) => o !== option) : [...current, option]));
  const submitMany = () => props.onPickMany(options.filter((o) => ticked.includes(o)));

  // 1-9 pick the matching row (tick it, for a multi-select) while focus is not in a text field;
  // Enter submits a multi-select once at least one option is ticked.
  const { onPick, onPickMany } = props;
  const shortcutsActive = props.shortcutsActive !== false;
  useEffect(() => {
    if (typing || answering || !shortcutsActive) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.isComposing) return;
      const target = event.target as HTMLElement | null;
      if (target && (/^(input|textarea)$/i.test(target.tagName) || target.isContentEditable)) return;
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (multi && event.key === "Enter" && !event.shiftKey && ticked.length > 0) {
        event.preventDefault();
        onPickMany(options.filter((o) => ticked.includes(o)));
        return;
      }
      const index = Number(event.key) - 1;
      if (Number.isInteger(index) && index >= 0 && index < options.length) {
        event.preventDefault();
        const picked = options[index];
        if (multi && !isFreeTextOption(picked)) {
          setTicked((current) => (current.includes(picked) ? current.filter((o) => o !== picked) : [...current, picked]));
        } else {
          onPick(picked);
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [typing, answering, shortcutsActive, options, onPick, onPickMany, multi, ticked]);

  const onKeyDown = (event: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (composing.current || event.nativeEvent.isComposing) return;
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      props.onTextSubmit();
    }
    if (event.key === "Escape") {
      event.preventDefault();
      props.onTextCancel();
    }
  };

  return (
    <div className={`ask${permission ? " permission" : ""}`} role="alert">
      <div className="ah">
        <Icon name={permission ? "shield" : "help"} size={15} />
        <span className="pill">{permission ? "Approval" : interaction.header || "Question"}</span>
        {interaction.progress ? <span className="await">{`Question ${interaction.progress}`}</span> : null}
      </div>
      <div className="prompt">{interaction.prompt}</div>
      {typing ? (
        <div className="answer">
          <textarea
            autoFocus
            value={textAnswer}
            placeholder={`Answering “${textPrompt?.option}” — type your answer…`}
            aria-label="Free-text answer"
            onChange={(event) => props.onTextChange(event.target.value)}
            onKeyDown={onKeyDown}
            onCompositionStart={() => (composing.current = true)}
            onCompositionEnd={() => (composing.current = false)}
          />
          <div className="answer-row">
            <button type="button" className="ghost" onClick={props.onTextCancel}>
              Back
            </button>
            <span className="answer-hint">Enter submits · Esc goes back</span>
            <button
              type="button"
              className="answer-send"
              disabled={textAnswer.trim() === "" || answering}
              onClick={props.onTextSubmit}
            >
              {answering ? "Sending…" : "Send answer"}
            </button>
          </div>
        </div>
      ) : (
        <div className="options">
          {options.map((option, index) => {
            const description = interaction.descriptions?.[index];
            const free = isFreeTextOption(option);
            return (
              <button
                key={option}
                type="button"
                className={`opt${free ? " free" : ""}${multi && !free && ticked.includes(option) ? " on" : ""}`}
                role={multi && !free ? "checkbox" : undefined}
                aria-checked={multi && !free ? ticked.includes(option) : undefined}
                disabled={answering}
                onClick={() => (multi && !free ? toggle(option) : onPick(option))}
              >
                {multi && !free ? <span className="box" aria-hidden>{ticked.includes(option) ? <Icon name="check" size={12} stroke={2.6} /> : null}</span> : <kbd>{index + 1}</kbd>}
                <span className="otx">
                  <span className="olabel">{option}</span>
                  {description ? <span className="odesc">{inlineCode(description)}</span> : null}
                </span>
                {free ? <Icon name="pencil" size={13} /> : null}
              </button>
            );
          })}
          {multi ? (
            <div className="answer-row multi-row">
              <span className="answer-hint">{ticked.length === 0 ? "Tick any that apply" : `${ticked.length} selected · Enter submits`}</span>
              <button type="button" className="answer-send" disabled={props.answering || ticked.length === 0} onClick={submitMany}>
                {props.answering ? "Sending…" : "Submit"}
              </button>
            </div>
          ) : null}
        </div>
      )}
    </div>
  );
}

// ---- Blocked in the terminal ----

/** A blocked agent whose prompt the page could not read: say so, one click away. */
export function BlockedDock({ onOpenTerminal, reason }: { onOpenTerminal: () => void; reason?: string }) {
  return (
    <div className="ask blocked" role="status">
      <div className="ah">
        <Icon name="terminal" size={15} />
        <span className="pill">Needs you</span>
        <span className="prompt inline">{reason || "The agent is waiting for input in its terminal."}</span>
        <button type="button" className="goterm" onClick={onOpenTerminal}>
          Open Terminal
        </button>
      </div>
    </div>
  );
}

// ---- Working line ----

function formatElapsed(seconds: number): string {
  if (seconds < 60) return `${seconds}s`;
  return `${Math.floor(seconds / 60)}m ${String(seconds % 60).padStart(2, "0")}s`;
}

/**
 * "Working…" with the real elapsed time once it passes a few seconds, so a
 * slow model reads as slow rather than stuck. `sinceMs` is the provider
 * timestamp the wait started at; without one the line times itself from mount.
 */
export function WorkingLine({ sinceMs }: { sinceMs?: number }) {
  const [origin] = useState(() => sinceMs ?? Date.now());
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  const seconds = Math.max(0, Math.floor((now - (sinceMs ?? origin)) / 1000));
  return (
    <span className="workline">
      <span className="shim working">
        Working<span className="dots">…</span>
      </span>
      {seconds >= 5 && seconds < 3600 ? <span className="elapsed">{formatElapsed(seconds)}</span> : null}
    </span>
  );
}

// ---- Before there is a conversation ----

/**
 * The two states ahead of a transcript: the session is being read, or the
 * agent has not opened one yet (a fresh pane). Centered in the log, quiet.
 * The fresh pane is an invitation, not a wait: the composer below is live
 * and the first prompt it sends opens the conversation.
 */
export function SessionState(props: {
  kind: "loading" | "waiting";
  provider?: string;
  /** A new-session draft (no pane yet): a host that draws its own invitation hides this one (the phone's New chat hero). */
  draft?: boolean;
  /** The agent is still launching: the composer holds Send until it is ready. */
  starting?: boolean;
  /** Recent sessions of this agent's provider in its folder; picking one
   *  follows its transcript (the agent never reported a session of its own). */
  links?: ChatBridgeLink[];
  onLink?: (key: string) => void;
  /** Omitted when a Blocked card above the composer already offers the Terminal. */
  onOpenTerminal?: () => void;
}) {
  if (props.kind === "loading") {
    return (
      <div className="sess-state loading" role="status" aria-live="polite">
        <span className="spin" aria-hidden="true" />
        <span className="shim">Loading conversation…</span>
        {/* The phone shows these placeholder rows instead of the spinner line (chat.css); the desktop never does. */}
        <div className="sk-rows" aria-hidden="true">
          <span className="sk user" />
          <span className="sk line" />
          <span className="sk line" />
          <span className="sk line" />
          <span className="sk block" />
        </div>
      </div>
    );
  }
  const name = props.provider || "The agent";
  return (
    <div className={`sess-state invite${props.draft ? " draft" : ""}`} role="status">
      <Icon name="step" size={18} />
      <div className="st-title">Start the conversation</div>
      {props.starting ? <div className="st-sub">{`${name} is starting…`}</div> : null}
      {props.links && props.links.length > 0 && !props.starting ? (
        <div className="links">
          <div className="links-h">Already working here? Show a recent session instead — it may not be this agent's.</div>
          {props.links.map((link) => (
            <button key={link.key} type="button" onClick={() => props.onLink?.(link.key)}>
              <span className="l-title">{link.title}</span>
              <span className="l-meta">
                {ago(link.updatedMs)} · {link.messages} msg
              </span>
            </button>
          ))}
        </div>
      ) : null}
      {props.onOpenTerminal ? (
        <button type="button" className="goterm" onClick={props.onOpenTerminal}>
          Open Terminal
        </button>
      ) : null}
    </div>
  );
}

function ago(ms: number): string {
  const secs = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (secs < 90) return "just now";
  const mins = Math.round(secs / 60);
  if (mins < 90) return `${mins}m ago`;
  return `${Math.round(mins / 60)}h ago`;
}
