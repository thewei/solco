package nativeui

/**
 * [INPUT]: 依赖 workspace_surface.go 的 Session 面、session_surface.go、sidebar.go 的 Agents 区与菜单、真实 Catalog 夹具与官方 MyGo headless Tester
 * [OUTPUT]: 锁定 Session reader 面的状态机（Commit 期间拒绝、选 Pane 即关、Agents 面包屑返回）、历史行的悬停操作槽（静止时零宽、悬停才出现并让出年龄标）、Agents 菜单的 Agent 过滤、已退役 /history 的落点
 * [POS]: 2026-12-06 并入 Agents 区后的 Session 面回归；不依赖真实 Agent 或用户终端
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"regexp"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSessionSurfaceRefusesToOpenOverCommit(t *testing.T) {
	var w workspaceSurfaceState
	w.resetToTerminal(ctxA())
	w.openCommit()
	if w.openSession(ctxA(), "p1") {
		t.Fatal("a Commit is modal: no reader may open over it")
	}
	if w.current() != WorkspaceSurfaceCommit {
		t.Fatalf("a refused open changed the surface to %v", w.current())
	}
}

func TestSessionSurfaceOpensAndRemembersItsPane(t *testing.T) {
	var w workspaceSurfaceState
	w.resetToTerminal(ctxA())
	if !w.openSession(ctxA(), "p7") || w.current() != WorkspaceSurfaceSession || w.sessionPaneID() != "p7" {
		t.Fatalf("open: surface=%v pane=%q", w.current(), w.sessionPaneID())
	}
	w.resetToTerminal(ctxA())
	if w.current() != WorkspaceSurfaceTerminal {
		t.Fatalf("a pane click must land the Terminal, got %v", w.current())
	}
}

// Picking another pane leaves the reader: the surface belongs to the pane it
// was opened beside, as the Detail and Commit surfaces do.
func TestSessionSurfaceClosesWhenAnotherPaneIsSelected(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.selectedPaneID = "p1"
	s.openSessionSurface("codex:abc")
	if s.surface.current() != WorkspaceSurfaceSession || s.hist.readKey != "codex:abc" {
		t.Fatalf("open: surface=%v readKey=%q", s.surface.current(), s.hist.readKey)
	}
	s.selectedPaneID = "p2"
	s.reconcilePaneSurface()
	if s.surface.current() == WorkspaceSurfaceSession || s.hist.readKey != "" {
		t.Fatalf("a pane change left the reader up: surface=%v readKey=%q", s.surface.current(), s.hist.readKey)
	}
}

var ageTagText = regexp.MustCompile(`^(<1m|\d+[mhdwy])$`)

func countAgeTags(texts []string) int {
	n := 0
	for _, text := range texts {
		if ageTagText.MatchString(text) {
			n++
		}
	}
	return n
}

// The history row is one line with no resting buttons: its ⋯ is built at zero
// width and widens, taking the age tag's place, only under the pointer.
func TestHistoryRowActionsAppearOnlyOnHover(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeWorkspace)
	tester := ui.NewTester(shell.View, 1200, 800)
	settleFrames(tester, 6)

	const title = "Tighten sidebar spacing"
	const more = "More actions for " + title
	if tester.HasText("Continue session") {
		t.Fatalf("a resting row shows its Continue button; texts=%q", tester.Texts())
	}
	if rect, ok := tester.Find(more); ok && rect.W > 1 {
		t.Fatalf("a resting row shows its ⋯ (%.0f wide)", rect.W)
	}
	resting := countAgeTags(tester.Texts())
	if resting == 0 {
		t.Fatalf("no age tag on the resting rows; texts=%q", tester.Texts())
	}

	row, ok := tester.Find(title)
	if !ok {
		t.Fatalf("row %q missing; texts=%q", title, tester.Texts())
	}
	tester.Move(row.X+row.W/2, row.Y+row.H/2)
	settleFrames(tester, 3)
	rect, ok := tester.Find(more)
	if !ok || rect.W < 8 {
		t.Fatalf("hovering the row did not reveal its ⋯ (found=%v %+v); texts=%q", ok, rect, tester.Texts())
	}
	if got := countAgeTags(tester.Texts()); got != resting-1 {
		t.Fatalf("the hovered row must give up its age tag: %d tags, was %d", got, resting)
	}
}

// The old two-line card is gone: a history row carries its title only; the
// project and Agent live in the tooltip.
func TestHistoryRowIsOneLine(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeWorkspace)
	tester := ui.NewTester(shell.View, 1200, 800)
	settleFrames(tester, 6)
	for _, line := range []string{"alpha · Pi", "alpha · Codex", "alpha"} {
		if countTextExact(tester.Texts(), line) != 0 {
			t.Fatalf("a history row drew its second line %q; texts=%q", line, tester.Texts())
		}
	}
}

// The Agents menu narrows the whole list — live cards and closed sessions —
// to one Agent kind (the filter that replaced the Sessions page's Agent tabs).
func TestAgentsMenuFiltersByAgent(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeWorkspace)
	tester := ui.NewTester(shell.View, 1200, 800)
	settleFrames(tester, 6)
	for _, title := range []string{"Tighten sidebar spacing", "Fix the flaky terminal test", "Review the release notes"} {
		if !tester.HasText(title) {
			t.Fatalf("unfiltered list lacks %q; texts=%q", title, tester.Texts())
		}
	}
	if err := tester.Click("Sort Agents"); err != nil {
		t.Fatal(err)
	}
	menu := tester.Menu()
	for _, want := range []string{"All Agents", "Pi", "Codex", "Claude Code"} {
		if !containsText(menu, want) {
			t.Fatalf("Agents menu lacks %q: %q", want, menu)
		}
	}
	if err := tester.ChooseMenuItem("Codex"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 6)
	if !tester.HasText("Fix the flaky terminal test") || tester.HasText("Tighten sidebar spacing") || tester.HasText("Review the release notes") {
		t.Fatalf("the Codex filter left the wrong rows; texts=%q", tester.Texts())
	}
	shell.setAgentsProvider("")
	settleFrames(tester, 6)
	if !tester.HasText("Tighten sidebar spacing") {
		t.Fatalf("All Agents did not restore the list; texts=%q", tester.Texts())
	}
}
