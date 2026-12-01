import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { assistants, type AssistantsAgent, type MCPServerState, type PersonaView } from "../mygo";

/**
 * Work style (Assistants 3.1 U2): how this Assistant works. Its instructions
 * (versioned; an edit reaches Agents started after it) and when it sleeps sit
 * in the open; under Advanced come the Agent/Model/Effort new starts use
 * (beside the Agents that really run) and the MCP servers it may use, then
 * whatever the page adds (the Coordinator's start/stop). MCP keeps four facts
 * apart: found in the person's own config, granted to this Assistant, handed to
 * a launch (bound), and — only after Check — confirmed connected by the Agent
 * itself.
 */

type Act = (call: () => Promise<unknown>) => Promise<string>;

const rid = () => crypto.randomUUID();

function when(ms: number): string {
  return ms ? new Date(ms).toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }) : "";
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="as-field">
      <span>{label}</span>
      {children}
    </label>
  );
}

const SURFACE = (s: string) => (s === "coordinator" ? "Coordinator" : s.startsWith("group:") ? "Group agent" : s === "task" ? "Task agent" : s);

export function WorkStyle({ id, agents, act, between, advanced }: { id: string; agents: AssistantsAgent[]; act: Act; between?: ReactNode; advanced?: ReactNode }) {
  const [view, setView] = useState<PersonaView | null>(null);
  const [failed, setFailed] = useState("");
  const reqSeq = useRef(0);
  const load = useCallback(() => {
    const seq = ++reqSeq.current;
    assistants
      .persona(id)
      .then((v) => {
        if (seq !== reqSeq.current) return;
        setView(v);
        setFailed("");
      })
      .catch((e) => {
        if (seq !== reqSeq.current) return;
        setFailed(e instanceof Error ? e.message.replace(/^[a-z_]+: /, "") : String(e));
      });
  }, [id]);
  useEffect(() => {
    setView(null);
    setFailed("");
    load();
    const timer = window.setInterval(() => !document.hidden && load(), 6000);
    return () => {
      reqSeq.current++;
      window.clearInterval(timer);
    };
  }, [load]);
  const run: Act = useCallback(async (call) => act(call).then((refusal) => (load(), refusal)), [act, load]);
  if (!view) return <p className="as-meta">{failed || "Loading…"}</p>;
  return (
    <>
      <Instructions key={id} id={id} view={view} run={run} />
      <Sleep id={id} view={view} run={run} />
      {between}
      <details className="as-adv">
        <summary className="as-meta">Advanced</summary>
        <Runtime key={`rt:${id}`} id={id} view={view} agents={agents} run={run} />
        <MCP id={id} view={view} run={run} />
        {advanced}
      </details>
    </>
  );
}

function nextReq(ref: { current: { key: string; id: string } }, key: string): string {
  if (ref.current.key !== key || !ref.current.id) {
    ref.current = { key, id: rid() };
  }
  return ref.current.id;
}

function Instructions({ id, view, run }: { id: string; view: PersonaView; run: Act }) {
  const ins = view.instructions;
  const [base, setBase] = useState({ body: ins.body, revision: ins.revision });
  const [text, setText] = useState(ins.body);
  const [busy, setBusy] = useState(false);
  const reqRef = useRef({ key: "", id: "" });
  const dirty = text.trim() !== base.body.trim();
  const conflict = dirty && ins.revision !== base.revision && ins.body.trim() !== base.body.trim();
  useEffect(() => {
    if (!dirty) {
      setText(ins.body);
      setBase({ body: ins.body, revision: ins.revision });
    }
  }, [dirty, ins.body, ins.revision]);
  const behind = ins.applied.filter((a) => a.revision < ins.revision);
  const discard = () => {
    setText(ins.body);
    setBase({ body: ins.body, revision: ins.revision });
    reqRef.current = { key: "", id: "" };
  };
  const save = async () => {
    const trimmed = text.trim();
    if (busy || !dirty || trimmed === "") return;
    const reqId = nextReq(reqRef, `save:${ins.revision}:${trimmed}`);
    setBusy(true);
    try {
      const refusal = await run(() => assistants.saveInstructions(reqId, id, trimmed, ins.revision));
      if (!refusal) {
        reqRef.current = { key: "", id: "" };
        setBase({ body: trimmed, revision: ins.revision });
      }
    } finally {
      setBusy(false);
    }
  };
  const restore = async (targetRev: number) => {
    if (busy) return;
    const reqId = nextReq(reqRef, `restore:${ins.revision}:${targetRev}`);
    setBusy(true);
    try {
      const refusal = await run(() => assistants.restoreInstructions(reqId, id, targetRev, ins.revision));
      if (!refusal) {
        reqRef.current = { key: "", id: "" };
      }
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="as-card">
      <div className="as-row">
        <strong>Instructions</strong>
        <span className="as-chip">rev {ins.revision}</span>
      </div>
      <p className="as-meta">How this Assistant works and talks. Agents started after you save use the new text; one already running keeps the version it started with.</p>
      {conflict ? (
        <p className="as-meta">Instructions changed in the background (rev {ins.revision}). Save to overwrite or Discard to load the latest version.</p>
      ) : null}
      <Field label="Working style">
        <textarea rows={9} value={text} maxLength={8192} disabled={busy} onChange={(e) => setText(e.target.value)} />
      </Field>
      <div className="as-row end">
        {dirty ? (
          <button type="button" className="as-link" disabled={busy} onClick={discard}>
            Discard
          </button>
        ) : null}
        <button type="button" className="as-btn primary" disabled={busy || !dirty || text.trim() === ""} onClick={() => void save()}>
          {busy ? "Saving…" : "Save"}
        </button>
      </div>
      {behind.length > 0 ? (
        <p className="as-meta">Running with an older version until it restarts: {behind.map((a) => `${SURFACE(a.surface)} (rev ${a.revision})`).join(", ")}.</p>
      ) : null}
      {ins.history.length > 1 ? (
        <details>
          <summary className="as-meta">History</summary>
          {ins.history.map((h) => (
            <div key={h.revision} className="as-row" title={h.body}>
              <span className="as-meta">
                rev {h.revision} · {h.source} · {when(h.createdAt)}
              </span>
              <span className="as-grow" />
              {h.revision === ins.revision ? (
                <span className="as-chip active">current</span>
              ) : (
                <button type="button" className="as-link" disabled={busy} onClick={() => void restore(h.revision)}>
                  Restore
                </button>
              )}
            </div>
          ))}
        </details>
      ) : null}
    </section>
  );
}

/** Minutes of quiet before the Coordinator sleeps; 0 is never. */
const SLEEP_CHOICES: [number, string][] = [
  [15, "15 minutes"],
  [30, "30 minutes"],
  [60, "1 hour"],
  [0, "Never"],
];

function Sleep({ id, view, run }: { id: string; view: PersonaView; run: Act }) {
  const p = view.runtime.profile;
  const [busy, setBusy] = useState(false);
  const reqRef = useRef({ key: "", id: "" });
  const choices = SLEEP_CHOICES.some(([v]) => v === p.idleSleepMin) ? SLEEP_CHOICES : [[p.idleSleepMin, `${p.idleSleepMin} minutes`] as [number, string], ...SLEEP_CHOICES];
  const change = async (minutes: number) => {
    if (busy) return;
    const reqId = nextReq(reqRef, `sleep:${p.revision}:${minutes}`);
    setBusy(true);
    try {
      const refusal = await run(() => assistants.saveRuntime(reqId, id, p.agent, p.model, p.effort, p.revision, minutes));
      if (!refusal) reqRef.current = { key: "", id: "" };
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="as-card">
      <div className="as-row">
        <strong>Sleep when idle</strong>
        <span className="as-grow" />
        <select aria-label="Sleep after" value={p.idleSleepMin} disabled={busy} onChange={(e) => void change(Number(e.target.value))}>
          {choices.map(([v, label]) => (
            <option key={v} value={v}>
              {label}
            </option>
          ))}
        </select>
      </div>
      <p className="as-meta">
        {p.idleSleepMin === 0 ? "The Coordinator keeps running until you stop it." : `A Coordinator quiet for ${p.idleSleepMin === 60 ? "an hour" : `${p.idleSleepMin} minutes`} goes to sleep and frees its Agent.`} It wakes when you send a message, and the conversation
        carries on where it was.
      </p>
    </section>
  );
}

function Runtime({ id, view, agents, run }: { id: string; view: PersonaView; agents: AssistantsAgent[]; run: Act }) {
  const p = view.runtime.profile;
  const [base, setBase] = useState({ agent: p.agent, model: p.model, effort: p.effort, revision: p.revision });
  const [agent, setAgent] = useState(p.agent);
  const [model, setModel] = useState(p.model);
  const [effort, setEffort] = useState(p.effort);
  const [busy, setBusy] = useState(false);
  const reqRef = useRef({ key: "", id: "" });
  const effective = agent || "claude";
  const supported = effective === "claude";
  const dirty = agent !== base.agent || model !== base.model || effort !== base.effort;
  const conflict = dirty && p.revision !== base.revision && (p.agent !== base.agent || p.model !== base.model || p.effort !== base.effort);
  useEffect(() => {
    if (!dirty) {
      setAgent(p.agent);
      setModel(p.model);
      setEffort(p.effort);
      setBase({ agent: p.agent, model: p.model, effort: p.effort, revision: p.revision });
    }
  }, [dirty, p.agent, p.model, p.effort, p.revision]);
  const discard = () => {
    setAgent(p.agent);
    setModel(p.model);
    setEffort(p.effort);
    setBase({ agent: p.agent, model: p.model, effort: p.effort, revision: p.revision });
    reqRef.current = { key: "", id: "" };
  };
  const save = async () => {
    if (busy || !dirty) return;
    const nextModel = model.trim();
    const nextEffort = supported ? effort : "";
    const reqId = nextReq(reqRef, `runtime:${p.revision}:${agent}:${nextModel}:${nextEffort}`);
    setBusy(true);
    try {
      const refusal = await run(() => assistants.saveRuntime(reqId, id, agent, nextModel, nextEffort, p.revision, -1));
      if (!refusal) {
        reqRef.current = { key: "", id: "" };
        setBase({ agent, model: nextModel, effort: nextEffort, revision: p.revision });
      }
    } finally {
      setBusy(false);
    }
  };
  return (
    <section className="as-card">
      <div className="as-row">
        <strong>Agent</strong>
      </div>
      <p className="as-meta">What new conversations and tasks start on. A running Agent is never restarted by a change here.</p>
      {conflict ? (
        <p className="as-meta">Agent settings changed in the background (rev {p.revision}). Save to overwrite or Discard to load the latest version.</p>
      ) : null}
      <Field label="Agent">
        <select value={agent} disabled={busy} onChange={(e) => setAgent(e.target.value)}>
          <option value="">Default</option>
          {agents.map((x) => (
            <option key={x.id} value={x.id}>
              {x.label}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Model (optional)">
        <input value={model} maxLength={120} disabled={busy} onChange={(e) => setModel(e.target.value)} placeholder="Agent's own default" />
      </Field>
      <Field label="Thinking effort (optional)">
        <input value={supported ? effort : ""} disabled={busy || !supported} maxLength={24} onChange={(e) => setEffort(e.target.value.trim())} placeholder={supported ? "e.g. low, medium, high" : "Not available for this Agent"} />
      </Field>
      <div className="as-row end">
        {dirty ? (
          <button type="button" className="as-link" disabled={busy} onClick={discard}>
            Discard
          </button>
        ) : null}
        <button type="button" className="as-btn primary" disabled={busy || !dirty} onClick={() => void save()}>
          {busy ? "Saving…" : "Save"}
        </button>
      </div>
      <strong className="as-meta">Running now</strong>
      {view.runtime.running.length === 0 ? <p className="as-meta">No Agent is running for this Assistant.</p> : null}
      {view.runtime.running.map((r) => (
        <div key={r.taskId} className="as-row">
          <span>{SURFACE(r.surface)}</span>
          <span className="as-meta">
            {r.agent}
            {r.model ? ` · ${r.model}` : ""}
          </span>
          <span className="as-grow" />
          <span className={`as-chip ${r.state}`}>{r.state}</span>
        </div>
      ))}
    </section>
  );
}

function MCP({ id, view, run }: { id: string; view: PersonaView; run: Act }) {
  const mcp = view.mcp;
  const [checking, setChecking] = useState(false);
  const granted = mcp.servers.filter((s) => s.granted).length;
  return (
    <section className="as-card">
      <div className="as-row">
        <strong>MCP servers</strong>
        <span className="as-chip">{granted} allowed</span>
      </div>
      <p className="as-meta">The servers from your own Claude and Codex setup. Allowed servers are the only ones this Assistant&apos;s Claude Code agents load. Changes apply to the next start. Access is per server: a server's every tool is allowed or none, and this is a launch setting for Claude Code agents, not a sandbox for the other tools those agents can run on this Mac.</p>
      {!mcp.supported ? <p className="as-meta">{mcp.unsupported}</p> : null}
      {mcp.servers.length === 0 ? <p className="as-meta">No MCP servers found in your configuration.</p> : null}
      {mcp.servers.map((s) => (
        <Server key={s.id} server={s} id={id} disabled={!mcp.supported} run={run} />
      ))}
      <div className="as-row end">
        <button
          type="button"
          className="as-btn"
          disabled={!mcp.supported || granted === 0 || checking}
          onClick={() => {
            setChecking(true);
            void run(() => assistants.verifyMCP(id)).finally(() => setChecking(false));
          }}
        >
          {checking ? "Checking…" : "Check connections"}
        </button>
      </div>
      <p className="as-meta">Check starts a headless Claude Code agent and reads which servers it connects to; it sends no prompt to a model.</p>
    </section>
  );
}

function Server({ server: s, id, disabled, run }: { server: MCPServerState; id: string; disabled: boolean; run: Act }) {
  const where = s.agents.includes("claude") ? "" : "Codex only";
  const [busy, setBusy] = useState(false);
  const reqRef = useRef({ key: "", id: "" });
  const toggle = async (checked: boolean) => {
    if (busy) return;
    const reqId = nextReq(reqRef, `mcp:${s.id}:${checked}`);
    setBusy(true);
    try {
      const refusal = await run(() => assistants.grantMCP(reqId, id, s.id, checked));
      if (!refusal) reqRef.current = { key: "", id: "" };
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="as-mcp">
      <label className="as-row">
        <input type="checkbox" checked={s.granted} disabled={busy || disabled || (!s.granted && where !== "")} onChange={(e) => void toggle(e.target.checked)} />
        <strong>{s.name}</strong>
        <span className="as-meta">{s.transport ? `${s.transport}${s.summary ? ` · ${s.summary}` : ""}` : ""}</span>
      </label>
      <div className="as-row as-mcp-state">
        {!s.configured ? <span className="as-chip failed">not in your config</span> : null}
        {where ? <span className="as-chip">{where}</span> : null}
        {s.bound.length > 0 ? <span className="as-chip running">handed to {s.bound.map(SURFACE).join(", ")}</span> : null}
        {s.verified ? <span className={`as-chip ${s.verified === "connected" ? "active" : "failed"}`}>{s.verified === "connected" ? "connected" : s.verified}</span> : null}
      </div>
    </div>
  );
}
