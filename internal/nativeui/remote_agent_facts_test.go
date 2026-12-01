package nativeui

import (
	"testing"
	"time"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/herdr"
)

// TestHostAgentFactsPublishTheDesktopTitle pins the phone's title source: the
// Host gets exactly the title the desktop card shows (session title first), a
// Solco-minted plumbing name is dropped, and only the shown Herdr session has facts.
func TestHostAgentFactsPublishTheDesktopTitle(t *testing.T) {
	s := NewShell()
	s.activeInstance = "default"
	s.projection = herdr.Projection{
		Agents: []herdr.Agent{
			{TerminalID: "term-a", PaneID: "p1", Kind: "claude", Status: "idle", Name: "claude"},
			{TerminalID: "term-b", PaneID: "p2", Kind: "omp", Status: "idle", Name: "omp-3fa9c2"},
		},
	}
	mod := time.Unix(1785546001, 0)
	s.agentSessionTitle = map[agent.AgentKey]string{{InstanceID: "default", TerminalID: "term-a"}: "Fix the parser"}
	s.agentSessionMod = map[agent.AgentKey]time.Time{{InstanceID: "default", TerminalID: "term-a"}: mod}
	s.reconcileWorkbench()

	facts := s.hostAgentFacts("default")
	if got := facts["term-a"]; got.Title != "Fix the parser" || !got.LastActive.Equal(mod) {
		t.Fatalf("term-a fact = %+v", got)
	}
	if got := facts["term-b"]; got.Title != "" {
		t.Fatalf("a generated name must not be a title, got %q", got.Title)
	}
	if s.hostAgentFacts("other") != nil {
		t.Fatal("another Herdr session must get no facts")
	}
}

// TestWorkbenchWorkingSincePreservedAcrossReconcilesAndForwarded pins that
// WorkingSince stays fixed to when the agent entered PhaseWorking even as
// repeated reconciles and transcript mtime refreshes advance LastActive.
func TestWorkbenchWorkingSincePreservedAcrossReconcilesAndForwarded(t *testing.T) {
	s := NewShell()
	s.activeInstance = "default"
	key := agent.AgentKey{InstanceID: "default", TerminalID: "term-a"}
	s.projection = herdr.Projection{
		Agents: []herdr.Agent{
			{TerminalID: "term-a", PaneID: "p1", Kind: "antigravity", Status: "working", Name: "ag"},
		},
	}
	s.reconcileWorkbench()
	started := s.hostAgentFacts("default")["term-a"].WorkingSince
	if started.IsZero() {
		t.Fatal("working agent must record WorkingSince")
	}

	// Simulate transcript writes and subsequent reconciles while still working.
	later := started.Add(3 * time.Minute)
	s.agentSessionMod = map[agent.AgentKey]time.Time{key: later}
	s.reconcileWorkbench()
	fact := s.hostAgentFacts("default")["term-a"]
	if !fact.WorkingSince.Equal(started) {
		t.Fatalf("WorkingSince moved during working run: got %v, want %v", fact.WorkingSince, started)
	}
	if !fact.LastActive.Equal(later) {
		t.Fatalf("LastActive = %v, want %v", fact.LastActive, later)
	}

	// Leaving working clears WorkingSince; entering working again stamps a new time.
	s.projection.Agents[0].Status = "idle"
	s.reconcileWorkbench()
	if got := s.hostAgentFacts("default")["term-a"].WorkingSince; !got.IsZero() {
		t.Fatalf("idle agent must clear WorkingSince, got %v", got)
	}
}
