package nativeui

import (
	"github.com/thewei/solco/internal/agent"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thewei/solco/internal/herdr"
)

func TestInterruptedProbeDetectsClaudeAbortAndSkipsDuplicateReapply(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "claude-session.jsonl")
	initial := "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"run build\"}}\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewShell()
	snap := herdr.Projection{
		Panes: []herdr.Pane{{ID: "p1", TerminalID: "t1", AgentStatus: "working"}},
		Agents: []herdr.Agent{{
			PaneID:         "p1",
			TerminalID:     "t1",
			Kind:           "claude",
			Status:         "working",
			StateChangeSeq: 10,
			AgentSession:   &herdr.AgentSessionIdentity{Agent: "claude", Kind: "path", Value: path},
		}},
	}
	s.applyProjection(snap, false)
	s.statusStore.ApplySolcoHookStatus("p1", "working", time.Now())

	s.refreshInterruptedPanesSync()
	if got := s.paneAgent("p1").Status; got != "working" {
		t.Fatalf("before interrupt: status = %q, want working", got)
	}

	// Simulate Claude Esc: interrupt line appended to transcript while hook/Herdr stays working.
	aborted := initial + "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":[{\"type\":\"text\",\"text\":\"[Request interrupted by user]\"}]}}\n"
	if err := os.WriteFile(path, []byte(aborted), 0o600); err != nil {
		t.Fatal(err)
	}
	s.refreshInterruptedPanesSync()
	if got := s.paneAgent("p1").Status; got != "interrupted" {
		t.Fatalf("after transcript interrupt: status = %q, want interrupted", got)
	}
	card, ok := s.agentCardForPane("p1")
	if !ok || card.Working() {
		t.Fatalf("card should not report working after interrupt: ok=%v card=%+v", ok, card)
	}
	if state := agentIndicatorState(card); state != agent.OpInterrupted {
		t.Fatalf("indicator state = %v, want agent.OpInterrupted", state)
	}

	// Subsequent user action starts a new turn via hook before transcript flushes:
	// repeated probe against the unchanged file signature must not overwrite working!
	s.statusStore.ApplySolcoHookStatus("p1", "working", time.Now())
	s.upsertProjectionAgent("p1", func(a *herdr.Agent) { a.Status = "working" })
	s.refreshInterruptedPanesSync()
	if got := s.paneAgent("p1").Status; got != "working" {
		t.Fatalf("unchanged sig overwrote new working hook: status = %q", got)
	}
}
