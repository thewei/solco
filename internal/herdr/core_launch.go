package herdr

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Starting an Agent in a herdr-core terminal (2026-11-14 decision, P2b-2).
// The core has no `agent.start`: a terminal is a program, and an Agent is a
// program that says what it is doing. So Solco makes the terminal (a Tab) and
// types the Agent's command line into its shell — the shell stays the parent,
// as in the Herdr TUI form — and then watches for two kinds of word that the
// Agent is up: its own OSC 7501 status (what `terminal.get` reports as
// `status`), and Solco's hook (the script of internal/agenthooks names the
// terminal by HC_TERMINAL_ID and reports status and the session to Solco's
// status socket; the Shell hands each report to NoteCoreHook). Either one
// saying "idle" is readiness; the hook's agent name, or the OSC `app`, is the
// identity the launch transaction checks.

// coreAgentRuns is the command line of each Agent kind Solco can start, keyed
// by the Herdr kind name (agent.HerdrAgentKind). It is a copy of the `run`
// entries of herdr-app's defaults/programs.json for the kinds Solco knows; it
// does not follow the user's own overrides in herdr-app.
var coreAgentRuns = map[string][]string{
	"claude":   {"claude"},
	"codex":    {"codex", "--no-daemon"},
	"copilot":  {"copilot"},
	"cursor":   {"agent"},
	"opencode": {"opencode"},
	"kiro":     {"kiro-cli"},
	"gemini":   {"gemini"},
	"pi":       {"pi"},
	"omp":      {"omp"},
	"grok":     {"grok"},
	"kimi":     {"kimi"},
	"agy":      {"agy"},
	"dsh":      {"dsh-tui"},
	"qoder":    {"qodercli"},
}

// coreKindAliases maps the names an Agent or herdr-app's `match` lists use onto
// the Herdr kind.
var coreKindAliases = map[string]string{
	"claude-code": "claude", "antigravity": "agy", "cursor-agent": "cursor", "agent": "cursor",
	"github-copilot": "copilot", "grok-build": "grok", "kimi-code": "kimi", "kimicodecli": "kimi",
	"kiro-cli": "kiro", "oh-my-pi": "omp", "qodercli": "qoder", "dsh-tui": "dsh",
}

// CoreAgentKinds lists the Herdr kinds a herdr-core terminal can start.
func CoreAgentKinds() []string {
	kinds := make([]string, 0, len(coreAgentRuns))
	for kind := range coreAgentRuns {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds
}

// coreKindOf is the Herdr kind a hook or OSC `app` name stands for ("" if empty).
func coreKindOf(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if kind, ok := coreKindAliases[name]; ok {
		return kind
	}
	return name
}

// coreFactStore remembers, per terminal address, the last hook report of its
// Agent. Addresses are unique within one core; two cores may reuse one, which
// the key does not tell apart (the Shell only forwards the active instance).
type coreFactStore struct {
	mu    sync.Mutex
	facts map[string]coreFact
}

type coreFact struct {
	agent, status string
}

// NoteCoreHook records one hook report for a herdr-core terminal. "released"
// (the Agent ended) forgets it.
func (m *Manager) NoteCoreHook(address, agent, status string) {
	address = strings.TrimSpace(address)
	if address == "" {
		return
	}
	m.coreFacts.mu.Lock()
	defer m.coreFacts.mu.Unlock()
	if status == "released" {
		delete(m.coreFacts.facts, address)
		return
	}
	if m.coreFacts.facts == nil {
		m.coreFacts.facts = map[string]coreFact{}
	}
	fact := m.coreFacts.facts[address]
	if agent != "" {
		fact.agent = agent
	}
	if status != "" {
		fact.status = status
	}
	m.coreFacts.facts[address] = fact
}

func (m *Manager) coreFact(address string) coreFact {
	m.coreFacts.mu.Lock()
	defer m.coreFacts.mu.Unlock()
	return m.coreFacts.facts[address]
}

func (m *Manager) forgetCoreFact(address string) {
	m.coreFacts.mu.Lock()
	defer m.coreFacts.mu.Unlock()
	delete(m.coreFacts.facts, address)
}

// coreAgentStatus folds the two sources into one Herdr-shaped status: blocked
// wins (a person is needed), then idle (either source saying the Agent waits
// for input is enough, and a finished turn — OSC "done" — waits too), then
// working; "" when neither has spoken.
func coreAgentStatus(osc, hook string) string {
	has := func(want ...string) bool {
		for _, state := range []string{osc, hook} {
			for _, w := range want {
				if state == w {
					return true
				}
			}
		}
		return false
	}
	switch {
	case has("blocked"):
		return "blocked"
	case has("idle", "done", "interrupted"):
		return "idle"
	case has("working"):
		return "working"
	case has("error"):
		return "error"
	}
	return ""
}

type coreTerminalFacts struct {
	State  string `json:"state"`
	Status *struct {
		State string `json:"state"`
		App   string `json:"app"`
	} `json:"status"`
}

func (m *Manager) coreTerminalFacts(session, address string) (coreTerminalFacts, error) {
	name, _ := coreSessionOf(session)
	var t coreTerminalFacts
	err := coreCall(CoreSocketPath(name), "terminal.get", map[string]any{"terminal": address}, &t)
	return t, err
}

// coreAgentInfo is AgentByPane for a core terminal; nil while nothing there has
// said it is an Agent (the launch transaction waits inside its window).
func (m *Manager) coreAgentInfo(session, address string) (*AgentInfo, error) {
	t, err := m.coreTerminalFacts(session, address)
	if err != nil {
		return nil, err
	}
	if t.State != "live" {
		return nil, nil
	}
	fact := m.coreFact(address)
	var osc, app string
	if t.Status != nil {
		osc, app = t.Status.State, t.Status.App
	}
	kind := coreKindOf(fact.agent)
	if kind == "" {
		kind = coreKindOf(app)
	}
	status := coreAgentStatus(osc, fact.status)
	if kind == "" && status == "" {
		return nil, nil
	}
	info := &AgentInfo{PaneID: address, AgentStatus: status, InteractiveReady: status == "idle"}
	if kind != "" {
		info.Agent = &kind
	}
	return info, nil
}

// coreWaitAgentState polls until the Agent's status is one of until; "done"
// stands for idle, as in coreAgentStatus.
func (m *Manager) coreWaitAgentState(ctx context.Context, session, address string, until []string, timeoutMS int64) error {
	want := map[string]bool{}
	for _, state := range until {
		want[state] = true
	}
	if want["done"] {
		want["idle"] = true
	}
	var deadline time.Time
	if timeoutMS > 0 {
		deadline = time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	}
	for {
		info, err := m.coreAgentInfo(session, address)
		if err != nil {
			return err
		}
		if info != nil && (len(want) == 0 || want[info.AgentStatus]) {
			return nil
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return fmt.Errorf("timeout waiting for %s to reach %v", address, until)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("agent wait canceled: %w", ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// coreSettled is ShellSettled for a core terminal: ready, and its shell has
// drawn something (a prompt) to type after.
func (m *Manager) coreSettled(ctx context.Context, session, address string) (bool, error) {
	if ready, err := m.coreShellReady(ctx, session, address); err != nil || !ready {
		return false, err
	}
	text, err := m.coreRead(session, address)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(text) != "", nil
}

func (m *Manager) coreRead(session, address string) (string, error) {
	name, _ := coreSessionOf(session)
	var result struct {
		Text string `json:"text"`
	}
	if err := coreCall(CoreSocketPath(name), "terminal.read", map[string]any{"terminal": address}, &result); err != nil {
		return "", err
	}
	return result.Text, nil
}

// coreSendTimeout covers terminal.send's own wait for a person's unfinished
// draft (up to 60 s) plus the delivery.
const coreSendTimeout = 70 * time.Second

// coreDeliverLine pastes one line and presses Enter: an Agent prompt, or the
// command line that starts one. A reply that never came is uncertain.
func (m *Manager) coreDeliverLine(session, address, text string) error {
	name, _ := coreSessionOf(session)
	return coreCallMutating(CoreSocketPath(name), "terminal.send", map[string]any{"terminal": address, "text": text}, nil, coreSendTimeout)
}

// coreSendKeys presses named keys (the Herdr and core key names agree for the
// ones Solco sends: enter, esc, tab, shift+tab, ctrl+c, arrows).
func (m *Manager) coreSendKeys(session, address string, keys []string) error {
	name, _ := coreSessionOf(session)
	return coreCallMutating(CoreSocketPath(name), "terminal.keys", map[string]any{"terminal": address, "keys": keys}, nil, coreSendTimeout)
}

// coreStartAgent types the kind's command line (plus args) into the terminal's
// shell. The terminal's fact is cleared first so an earlier Agent's "idle"
// cannot pass for this one's readiness.
func (m *Manager) coreStartAgent(session string, params AgentStartParams) (AgentStarted, error) {
	run, ok := coreAgentRuns[params.Kind]
	if !ok {
		return AgentStarted{}, fmt.Errorf("%w: no command line for agent %q", ErrCoreUnsupported, params.Kind)
	}
	argv := append(append([]string(nil), run...), params.Args...)
	address := strings.TrimSpace(params.PaneID)
	m.forgetCoreFact(address)
	if err := m.coreDeliverLine(session, address, shellLine(argv)); err != nil {
		return AgentStarted{}, err
	}
	return AgentStarted{AgentInfo: launchAgentInfo{PaneID: address}, Argv: argv}, nil
}

// shellLine quotes argv into one POSIX shell command line.
func shellLine(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = shellWord(arg)
	}
	return strings.Join(quoted, " ")
}

func shellWord(arg string) string {
	if arg != "" && strings.Trim(arg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return arg
	}
	return shellQuote(arg)
}

// coreLaunchTab makes one Tab in a Workspace without moving focus.
func (m *Manager) coreLaunchTab(session, workspaceID, cwd string) (tabID, paneID string, err error) {
	name, _ := coreSessionOf(session)
	current, err := m.coreProjection(name)
	if err != nil {
		return "", "", err
	}
	return coreCreateTab(CoreSocketPath(name), current, map[string]any{"workspace_id": workspaceID, "cwd": cwd})
}

// coreLaunchWorkspace makes one Workspace with its first Tab.
func (m *Manager) coreLaunchWorkspace(session, cwd string) (workspaceID, tabID, paneID string, err error) {
	name, _ := coreSessionOf(session)
	tabID, paneID, err = coreCreateProject(CoreSocketPath(name), map[string]any{"cwd": cwd})
	if err != nil {
		return "", "", "", err
	}
	next, err := m.coreProjection(name)
	if err != nil {
		return "", "", "", err
	}
	if tab := tabOf(next, tabID); tab != nil {
		return tab.ProjectID, tabID, paneID, nil
	}
	return "", "", "", fmt.Errorf("herdr-core did not keep the new workspace")
}

// coreSendInput is SendPaneInput for a core terminal: text followed by Enter is
// one pasted line (the core submits it itself), keys alone are named keys.
// Text followed by any other key, or text with nothing after it, has no
// equivalent: the core pastes only whole submitted lines.
func (m *Manager) coreSendInput(session, address, text string, keys []string) error {
	enter := len(keys) == 1 && keys[0] == "enter"
	switch {
	case text == "" && len(keys) > 0:
		return m.coreSendKeys(session, address, keys)
	case text != "" && enter && !strings.ContainsRune(text, '\x1b'):
		return m.coreDeliverLine(session, address, text)
	}
	return fmt.Errorf("%w: input shape", ErrCoreUnsupported)
}
