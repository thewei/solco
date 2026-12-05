package nativeui

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/history"
)

// TestSessionsGroupsByProject pins Agent-spec workspace grouping inside the
// Sessions sidebar: sessions group under workspace names with counts, and
// clicking a group header toggles its fold state.
func TestSessionsGroupsByProject(t *testing.T) {
	shell := NewShell()
	shell.hist.service = newFakeHistoryView()
	shell.hist.loaded = true // pre-seeded list: the render must not re-query
	shell.setAgentsSort(agentSortWorkspace)
	shell.hist.sessions = []history.SessionSummary{
		{Meta: history.SessionMeta{Key: "claude-code:a", Title: "First", Agent: history.AgentClaudeCode,
			ProjectPath: "/work/alpha", ProjectName: "alpha", UpdatedAt: 1_760_000_000_000}},
		{Meta: history.SessionMeta{Key: "codex:b", Title: "Second", Agent: history.AgentCodex,
			ProjectPath: "/work/alpha", ProjectName: "alpha", UpdatedAt: 1_759_000_000_000}},
		{Meta: history.SessionMeta{Key: "codex:c", Title: "Loose", Agent: history.AgentCodex}},
	}
	shell.router.Replace(routeHistory)
	tester := ui.NewTester(shell.View, 1200, 800)
	for _, want := range []string{
		"Sessions",
		"alpha",
		"2",
		"First",
		"Second",
		"Loose",
	} {
		if !tester.HasText(want) {
			t.Fatalf("grouped sidebar view missing %q; texts=%q", want, tester.Texts())
		}
	}
	if err := tester.Click("alpha"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("First") || !tester.HasText("Loose") {
		t.Fatalf("clicking the workspace header must collapse it while others stay; texts=%q", tester.Texts())
	}
	if err := tester.Click("alpha"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("First") {
		t.Fatalf("second header click must reopen the workspace group; texts=%q", tester.Texts())
	}
}
