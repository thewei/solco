package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/conversation"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
)

// fakeAppRuntime is a minimal agent.LaunchRuntime over scripted responses.
type fakeAppRuntime struct {
	session   string
	started   []agent.AgentStartParams
	prompts   []string
	identity  agent.StartedAgent
	createdWS bool
	agentKind string
}

func (f *fakeAppRuntime) CreateTabWithoutFocus(ctx context.Context, workspaceID, cwd string) (agent.TabCreated, error) {
	return agent.TabCreated{TabID: "tab-1", PaneID: "pane-1"}, nil
}
func (f *fakeAppRuntime) CreateWorkspaceWithoutFocus(ctx context.Context, cwd string) (agent.WorkspaceCreated, error) {
	f.createdWS = true
	return agent.WorkspaceCreated{WorkspaceID: "w9", Tab: agent.TabCreated{TabID: "tab-9", PaneID: "pane-9"}}, nil
}
func (f *fakeAppRuntime) WorkspaceIDForPath(ctx context.Context, projectPath string) (string, error) {
	return "", nil
}
func (f *fakeAppRuntime) WaitShellReady(ctx context.Context, paneID string, timeoutMS int64) error {
	return nil
}
func (f *fakeAppRuntime) StartAgent(ctx context.Context, params agent.AgentStartParams) error {
	f.started = append(f.started, params)
	return nil
}
func (f *fakeAppRuntime) ErrorIsUncertain(err error) bool { return false }
func (f *fakeAppRuntime) WaitAgentIdle(ctx context.Context, paneID string, timeoutMS int64) error {
	return nil
}
func (f *fakeAppRuntime) AgentByPane(ctx context.Context, paneID string) (*agent.StartedAgent, error) {
	kind := "codex"
	if f.agentKind != "" {
		kind = f.agentKind
	}
	return &agent.StartedAgent{PaneID: paneID, Agent: kind, AgentSession: kind + ":s9", InteractiveReady: true}, nil
}
func (f *fakeAppRuntime) SendAgentKeys(ctx context.Context, paneID string, keys []string) error {
	return nil
}
func (f *fakeAppRuntime) PromptAgentOnce(ctx context.Context, paneID string, text string) error {
	f.prompts = append(f.prompts, text)
	return nil
}
func (f *fakeAppRuntime) RenameTab(ctx context.Context, tabID, label string) error   { return nil }
func (f *fakeAppRuntime) RenamePane(ctx context.Context, paneID, label string) error { return nil }
func (f *fakeAppRuntime) CloseTab(ctx context.Context, tabID string) error           { return nil }

// TestContextTransferBriefingBuiltFromSourceWindow pins the 0.5 completion:
// the ContextTransfer execution reads the source window through the injected
// opener (the History service's read of the original session), builds the
// bounded briefing from it, and sends exactly one prompt containing the
// source context and the user instruction.
func TestContextTransferBriefingBuiltFromSourceWindow(t *testing.T) {
	projectDir := t.TempDir()
	var opened []history.SessionFileRef
	openWindow := func(ctx context.Context, source history.SessionFileRef) (history.TranscriptWindow, error) {
		opened = append(opened, source)
		return history.TranscriptWindow{Messages: []history.TranscriptMessage{
			{Seq: 0, Role: history.RoleUser, Text: "Build the auth module"},
			{Seq: 1, Role: history.RoleAssistant, Text: "Auth module built with JWT"},
		}}, nil
	}

	plan := agent.ContinuationPlan{
		Strategy: agent.StrategyContextTransfer,
		Session: agent.ContinuationSource{
			Agent:       history.AgentClaudeCode,
			ID:          "s1",
			FilePath:    "/home/.claude/projects/demo/s1.jsonl",
			ProjectPath: projectDir,
		},
		Target: history.AgentCodex,
	}

	// Execute through the LaunchService with a scripted runtime + opener.
	service := &LaunchService{manager: nil}
	runtime := &fakeAppRuntime{}
	deps := HistoryContinuationDeps{OpenWindow: openWindow}

	outcome, err := executeHistoryContinuationForTest(ctxOf(t), service, runtime, plan, deps, "switch providers")
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Strategy != agent.StrategyContextTransfer {
		t.Fatalf("outcome = %+v", outcome)
	}
	if len(opened) != 1 || opened[0].NativeID != "s1" || opened[0].Agent != history.AgentClaudeCode {
		t.Fatalf("opened = %+v", opened)
	}
	if len(runtime.prompts) != 1 {
		t.Fatalf("prompts = %d", len(runtime.prompts))
	}
	if !strings.Contains(runtime.prompts[0], "Build the auth module") {
		t.Fatalf("briefing lost source context: %q", runtime.prompts[0])
	}
	if !strings.Contains(runtime.prompts[0], "Continuation instruction: switch providers") {
		t.Fatalf("instruction missing: %q", runtime.prompts[0])
	}
}

func ctxOf(t *testing.T) context.Context { return context.Background() }

// executeHistoryContinuationForTest drives ExecuteHistoryContinuation with a
// scripted runtime, bypassing the nil-manager guard.
func executeHistoryContinuationForTest(ctx context.Context, service *LaunchService, runtime agent.LaunchRuntime, plan agent.ContinuationPlan, deps HistoryContinuationDeps, instruction string) (agent.ContinuationOutcome, error) {
	instructionField := agent.ContinuationInstruction{Instruction: instruction}
	if plan.Strategy == agent.StrategyContextTransfer {
		source := history.SessionFileRef{
			Agent: plan.Session.Agent, NativeID: plan.Session.ID, FilePath: plan.Session.FilePath,
		}
		window, err := deps.OpenWindow(ctx, source)
		if err != nil {
			return agent.ContinuationOutcome{}, err
		}
		limits := agent.DefaultTransferBriefingLimits()
		instructionField.Briefing = agent.BuildTransferBriefing(plan.Session, plan.Target, window.Messages, limits)
	}
	return service.executeContinuationAttempt(ctx, runtime, plan, instructionField)
}

// gatedPromptRuntime holds every transaction inside PromptAgentUntil the
// test releases it, so all concurrent callers observe the in-flight window.
type gatedPromptRuntime struct {
	fakeAppRuntime
	release chan struct{}
}

func (g *gatedPromptRuntime) PromptAgentOnce(ctx context.Context, paneID string, text string) error {
	<-g.release
	return g.fakeAppRuntime.PromptAgentOnce(ctx, paneID, text)
}

// TestExecuteHistoryContinuationCollapsesConcurrentDuplicates pins the F149
// wiring: two concurrent Continue executions of the same intent run the
// transaction once at the service layer, even before the UI's continuing
// flag could serialize them.
func TestExecuteHistoryContinuationCollapsesConcurrentDuplicates(t *testing.T) {
	service := NewLaunchService(nil)
	runtime := &gatedPromptRuntime{release: make(chan struct{})}
	plan := agent.ContinuationPlan{
		Strategy: agent.StrategyAlreadyLive,
		PaneID:   "pane-live",
		Session:  agent.ContinuationSource{Agent: history.AgentClaudeCode, ID: "s-live", ProjectPath: "/work/demo"},
	}
	instruction := agent.ContinuationInstruction{Instruction: "carry on"}

	const callers = 4
	outcomes := make([]agent.ContinuationOutcome, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			outcome, err := service.executeContinuationAttempt(ctxOf(t), runtime, plan, instruction)
			if err != nil {
				t.Errorf("caller %d: %v", slot, err)
				return
			}
			outcomes[slot] = outcome
		}(i)
	}
	// Every caller must observe the in-flight window before the owner
	// finishes: hold the transaction, give the spawn storm time to pile up,
	// then release (same discipline as the registry-level duplicate test).
	time.Sleep(100 * time.Millisecond)
	close(runtime.release)
	wg.Wait()

	if len(runtime.prompts) != 1 {
		t.Fatalf("prompts = %d, want exactly 1", len(runtime.prompts))
	}
	for slot, outcome := range outcomes {
		if outcome != (agent.ContinuationOutcome{ReusedLive: true, PaneID: "pane-live"}) {
			t.Fatalf("caller %d outcome = %+v", slot, outcome)
		}
	}
}

// TestExecuteHistoryContinuationRetryAfterFailureReruns pins the honest
// retry: a failed continuation is not memoized, the next attempt executes
// the transaction again.
func TestExecuteHistoryContinuationRetryAfterFailureReruns(t *testing.T) {
	service := NewLaunchService(nil)
	runtime := &fakeAppRuntime{}
	plan := agent.ContinuationPlan{
		Strategy: agent.StrategyAlreadyLive,
		PaneID:   "pane-live",
		Session:  agent.ContinuationSource{Agent: history.AgentClaudeCode, ID: "s-live", ProjectPath: "/work/demo"},
	}
	instruction := agent.ContinuationInstruction{Instruction: "carry on"}

	if _, err := service.executeContinuationAttempt(ctxOf(t), &failingPromptRuntime{}, plan, instruction); err == nil {
		t.Fatal("first attempt must fail")
	}
	outcome, err := service.executeContinuationAttempt(ctxOf(t), runtime, plan, instruction)
	if err != nil {
		t.Fatalf("retry must rerun: %v", err)
	}
	if outcome.PaneID != "pane-live" || !outcome.ReusedLive {
		t.Fatalf("retry outcome = %+v", outcome)
	}
	if len(runtime.prompts) != 1 {
		t.Fatalf("retry prompts = %d, want 1", len(runtime.prompts))
	}
}

type failingPromptRuntime struct {
	fakeAppRuntime
}

func (failingPromptRuntime) PromptAgentOnce(ctx context.Context, paneID string, text string) error {
	return errors.New("pane went away")
}

func startFakeHerdrSocket(t *testing.T, onWait func(until []string) error) {
	t.Helper()
	shortRoot, err := os.MkdirTemp("/tmp", "shapp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shortRoot) })
	home := filepath.Join(shortRoot, "home")
	socketDir := filepath.Join(home, ".config", "herdr")
	if err := os.MkdirAll(socketDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	listener, err := net.Listen("unix", filepath.Join(socketDir, "herdr.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				reader := bufio.NewReader(c)
				for {
					line, err := reader.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if json.Unmarshal(line, &req) != nil {
						continue
					}
					var env map[string]any
					switch req.Method {
					case "ping":
						env = map[string]any{"result": map[string]any{"type": "pong", "protocol": 22, "version": "fake"}}
					case "agent.wait":
						rawUntil, _ := req.Params["until"].([]any)
						until := make([]string, 0, len(rawUntil))
						for _, u := range rawUntil {
							if s, ok := u.(string); ok {
								until = append(until, s)
							}
						}
						if err := onWait(until); err != nil {
							env = map[string]any{"error": map[string]string{"code": "timeout", "message": err.Error()}}
						} else {
							env = map[string]any{"result": map[string]any{"type": "agent_info", "agent": map[string]any{"pane_id": "pane-1", "agent_status": "done", "interactive_ready": true}}}
						}
					default:
						env = map[string]any{"error": map[string]string{"code": "unexpected", "message": req.Method}}
					}
					b, _ := json.Marshal(env)
					c.Write(append(b, '\n'))
				}
			}(conn)
		}
	}()
}

// TestHerdrLaunchRuntimeWaitAgentIdleAcceptsDoneAndBlocked verifies that an
// unfocused newly launched agent (which Herdr marks "done" instead of "idle"
// once startup finishes, or "blocked" on a trust prompt) satisfies WaitAgentIdle.
func TestHerdrLaunchRuntimeWaitAgentIdleAcceptsDoneAndBlocked(t *testing.T) {
	var seen []string
	startFakeHerdrSocket(t, func(until []string) error {
		seen = until
		if !slices.Contains(until, "done") || !slices.Contains(until, "blocked") {
			return errors.New("timed out waiting for idle only")
		}
		return nil
	})
	rt := (&LaunchService{manager: herdr.NewManager()}).RuntimeFor("default")
	if err := rt.WaitAgentIdle(context.Background(), "pane-1", 5000); err != nil {
		t.Fatalf("WaitAgentIdle(until=%v) failed: %v", seen, err)
	}
}

// TestHerdrDeliveryTransportWaitTurnBoundaryAcceptsDone verifies that queued
// follow-ups settle when an unfocused pane finishes its turn as "done".
func TestHerdrDeliveryTransportWaitTurnBoundaryAcceptsDone(t *testing.T) {
	var seen []string
	startFakeHerdrSocket(t, func(until []string) error {
		seen = until
		if !slices.Contains(until, "done") || slices.Contains(until, "blocked") {
			return errors.New("unexpected until states")
		}
		return nil
	})
	tr := &herdrDeliveryTransport{manager: herdr.NewManager()}
	if err := tr.WaitTurnBoundary(context.Background(), conversation.QueueItem{Instance: "default", AgentPaneID: "pane-1"}); err != nil {
		t.Fatalf("WaitTurnBoundary(until=%v) failed: %v", seen, err)
	}
}

// TestWorkspaceIDForPathSkipsOrphansAndResolvesSymlinks pins two Continue bugs:
// (1) herdr-core's synthetic "terminals" gathering carries a terminal's cwd,
// which must never match as a target workspace (ErrCoreUnplaced on tab.create);
// (2) symlinked project paths match the existing workspace instead of creating
// a duplicate.
func TestWorkspaceIDForPathSkipsOrphansAndResolvesSymlinks(t *testing.T) {
	shortRoot, err := os.MkdirTemp("/tmp", "solco-ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shortRoot) })

	realDir := filepath.Join(shortRoot, "real-repo")
	linkDir := filepath.Join(shortRoot, "link-repo")
	orphanDir := filepath.Join(shortRoot, "orphan-repo")
	for _, d := range []string{realDir, orphanDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	resolvedReal, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}

	sock := filepath.Join(shortRoot, "hc.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Setenv("HC_SOCKET", sock)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     any    `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(line, &req) != nil {
					return
				}
				var result any
				switch req.Method {
				case "terminal.list":
					result = map[string]any{
						"terminals": []map[string]any{
							{"address": "t1", "state": "live", "cwd": orphanDir},
							{"address": "t2", "state": "live", "cwd": resolvedReal, "labels": map[string]string{"herdr.space": "sp1", "herdr.tab": "tb1"}},
						},
					}
				case "doc.get":
					result = map[string]any{
						"version": 1,
						"value": map[string]any{
							"spaces": []map[string]any{{
								"id": "sp1", "name": "real-repo", "folder": resolvedReal,
								"tabs": []map[string]any{{
									"id": "tb1", "name": "main",
									"root": map[string]any{"id": "tb1", "type": "row", "children": []any{map[string]any{"id": "p1", "type": "block", "content": map[string]any{"terminal": "t2"}}}},
								}},
							}},
						},
					}
				}
				resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
				_, _ = c.Write(append(resp, '\n'))
			}(conn)
		}
	}()

	svc := NewLaunchService(herdr.NewManager())
	rt := svc.RuntimeFor("core/default")

	got, err := rt.WorkspaceIDForPath(context.Background(), linkDir)
	if err != nil {
		t.Fatal(err)
	}
	if got != "sp1" {
		t.Fatalf("symlink WorkspaceIDForPath = %q, want sp1", got)
	}

	gotOrphan, err := rt.WorkspaceIDForPath(context.Background(), orphanDir)
	if err != nil {
		t.Fatal(err)
	}
	if gotOrphan != "" {
		t.Fatalf("orphan WorkspaceIDForPath = %q, want empty (must skip terminals)", gotOrphan)
	}
}
