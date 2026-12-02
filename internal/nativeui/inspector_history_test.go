package nativeui

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/history"
)

// TestSessionsGroupsByProject pins the N19 #9 grouped Sessions view:
// sessions group under their project with counts, the "No project" fallback
// catches sessions without a path, and rows carry the resume-ready facts.
// Only the latest project is open; the others unfold on a header click.
func TestSessionsGroupsByProject(t *testing.T) {
	shell := NewShell()
	shell.hist.service = newFakeHistoryView()
	shell.hist.loaded = true // pre-seeded list: the render must not re-query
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
		"2 sessions",
		"First",
		"Second",
		"No project",
		"1 session",
	} {
		if !tester.HasText(want) {
			t.Fatalf("grouped view missing %q; texts=%q", want, tester.Texts())
		}
	}
	if tester.HasText("Loose") {
		t.Fatalf("an older project must start collapsed; texts=%q", tester.Texts())
	}
	if err := tester.Click("Project No project"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Loose") {
		t.Fatalf("clicking the header did not open the project; texts=%q", tester.Texts())
	}
	if err := tester.Click("Project alpha"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("First") || !tester.HasText("Loose") {
		t.Fatalf("the latest project must collapse on a click, others stay; texts=%q", tester.Texts())
	}
}
