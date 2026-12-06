package nativeui

/**
 * [INPUT]: 依赖 sidebar_tabs.go 的 sidebarTab/sidebarTabStrip/sidebarTabBody、会话存取、headless ui.NewTester
 * [OUTPUT]: 对外提供 TestSidebarTabStripPicksOneList, TestSidebarTabEmptyStates, TestSidebarSecondTabFollowsTheWorkspaceSelector, TestSidebarTabSurvivesRestart, TestSidebarTabMotionFollowsTheirOrder, TestSidebarTabAttentionDot
 * [POS]: 侧栏 Agents/Terminal/Services 视图开关的回归：一次只画一个、空视图一行提示、所选随会话保存、推入方向随顺序、需要处理的 Agent 在未选中的 Agents 段上亮点
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/app"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/settings"
)

// sidebarTabsShell is a sidebar with one live Agent, one plain terminal and
// one service, so each tab has something of its own to draw.
func sidebarTabsShell(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	s := NewShell()
	s.loading = false
	s.activeInstance = "default"
	s.sidebarWorkspace = "/repo"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "Project A", CWD: "/repo", TabCount: 2}},
		Tabs: []herdr.Tab{
			{ID: "t1", ProjectID: "w1", Label: "Agent Tab", PaneCount: 1},
			{ID: "t2", ProjectID: "w1", Label: "Shell Tab", PaneCount: 1},
		},
		Panes: []herdr.Pane{
			{ID: "p1", ProjectID: "w1", TabID: "t1", Label: "Agent Pane", CWD: "/repo"},
			{ID: "p2", ProjectID: "w1", TabID: "t2", Label: "Shell Pane", CWD: "/repo"},
		},
		Agents: []herdr.Agent{{PaneID: "p1", Status: "working", Name: "Agent Pane"}},
	}
	s.selectedProjectID = "w1"
	s.serviceIndex = sidebarServiceIndex{
		Panes:    map[string]paneServiceActivity{"p2": {Proc: "node", Ports: []uint16{3000}}},
		Projects: map[string]paneServiceActivity{},
	}
	s.reconcileWorkbench()
	tester := ui.NewTester(s.View, 1200, 800)
	settleFrames(tester, 3)
	return s, tester
}

// TestSidebarTabStripPicksOneList: the strip has the three views, the chosen
// one carries its name, the others are named for assistive technology, and
// only the chosen list is drawn.
func TestSidebarTabStripPicksOneList(t *testing.T) {
	s, tester := sidebarTabsShell(t)

	for _, want := range []string{"Sidebar view", "Terminal list", "Services list", "Toggle Agents"} {
		if !tester.HasText(want) {
			t.Fatalf("the strip or the Agents list is missing %q; texts=%q", want, tester.Texts())
		}
	}
	if tester.HasText("Toggle Terminal") || tester.HasText("Toggle Services") {
		t.Fatalf("only the Agents list may draw at first; texts=%q", tester.Texts())
	}

	if err := tester.Click("Terminal list"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 4)
	if s.currentSidebarTab() != sidebarTabTerminal {
		t.Fatalf("tab = %q, want terminal", s.currentSidebarTab())
	}
	if !tester.HasText("Toggle Terminal") || tester.HasText("Toggle Agents") {
		t.Fatalf("Terminal tab must draw the terminal list alone; texts=%q", tester.Texts())
	}
	if countTextExact(tester.Texts(), "Agents") != 0 || countTextExact(tester.Texts(), "Terminal") < 2 {
		t.Fatalf("the chosen tab carries its name, the left one shrinks to a glyph; texts=%q", tester.Texts())
	}

	if err := tester.Click("Services list"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 4)
	if !tester.HasText("Toggle Services") || !tester.HasText(":3000") || tester.HasText("Toggle Terminal") {
		t.Fatalf("Services tab must draw the services list alone; texts=%q", tester.Texts())
	}
}

// TestSidebarTabEmptyStates: a tab with nothing in it says so in one line —
// it neither vanishes nor jumps to another tab.
func TestSidebarTabEmptyStates(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "default"
	s.sidebarWorkspace = "/repo" // one Workspace chosen: the second tab is Terminal
	tester := ui.NewTester(s.View, 1200, 800)
	settleFrames(tester, 3)

	for _, tc := range []struct {
		tab  sidebarTab
		want string
	}{
		{sidebarTabAgents, "No agents yet"},
		{sidebarTabTerminal, "No terminals open"},
		{sidebarTabServices, "No services running"},
	} {
		s.setSidebarTab(tc.tab)
		settleFrames(tester, 3)
		if !tester.HasText(tc.want) {
			t.Fatalf("empty %s tab must say %q; texts=%q", tc.tab, tc.want, tester.Texts())
		}
		if s.currentSidebarTab() != tc.tab {
			t.Fatalf("an empty tab must keep the user's choice: %q -> %q", tc.tab, s.currentSidebarTab())
		}
	}
}

// TestSidebarSecondTabFollowsTheWorkspaceSelector: the second slot is the
// Workspace tree under All Workspaces and that Workspace's plain terminals
// under one — the choice rides along when the selector changes — and the
// Assistants slot exists only while the feature does.
func TestSidebarSecondTabFollowsTheWorkspaceSelector(t *testing.T) {
	names := func(s *Shell) []sidebarTab {
		var out []sidebarTab
		for _, spec := range s.visibleSidebarTabs() {
			out = append(out, spec.tab)
		}
		return out
	}
	s := NewShell()
	if got := names(s); len(got) != 3 || got[1] != sidebarTabWorkspace {
		t.Fatalf("All Workspaces strip = %v, want agents, workspace, services", got)
	}
	s.setSidebarTab(sidebarTabWorkspace)
	s.sidebarWorkspace = "/repo"
	if got := names(s); got[1] != sidebarTabTerminal || s.currentSidebarTab() != sidebarTabTerminal {
		t.Fatalf("one Workspace: strip %v, on show %q; the choice must ride to Terminal", got, s.currentSidebarTab())
	}
	s.sidebarWorkspace = ""
	if s.currentSidebarTab() != sidebarTabWorkspace {
		t.Fatalf("back to All Workspaces the choice must be Workspace again, got %q", s.currentSidebarTab())
	}

	s.sidebarTab = sidebarTabAssistants
	if s.currentSidebarTab() != sidebarTabAgents {
		t.Fatalf("Assistants off: a saved Assistants tab must fall back to Agents, got %q", s.currentSidebarTab())
	}
}

// TestSidebarTabSurvivesRestart: the tab the user left on comes back, and a
// name the app does not know (an old session) is Agents.
func TestSidebarTabSurvivesRestart(t *testing.T) {
	store := settings.NewMemoryStore(settings.Default())
	first := NewShell(WithSettings(app.NewSettingsService(store)))
	first.setSidebarTab(sidebarTabServices)
	first.SaveSession()

	second := NewShell(WithSettings(app.NewSettingsService(store)))
	if second.currentSidebarTab() != sidebarTabServices {
		t.Fatalf("restored tab = %q, want services", second.currentSidebarTab())
	}
	for _, junk := range []string{"", "sessions", "TERMINAL"} {
		if got := normalizeSidebarTab(junk); got != sidebarTabAgents {
			t.Fatalf("normalizeSidebarTab(%q) = %q, want agents", junk, got)
		}
	}
}

// TestSidebarTabMotionFollowsTheirOrder: the body pushes in from the side the
// new tab sits on — to the right going forward through the strip, to the left
// coming back.
func TestSidebarTabMotionFollowsTheirOrder(t *testing.T) {
	s := NewShell()
	s.setSidebarTab(sidebarTabServices)
	if s.sidebarTabDir != 1 {
		t.Fatalf("Agents -> Services dir = %v, want +1", s.sidebarTabDir)
	}
	s.setSidebarTab(sidebarTabTerminal)
	if s.sidebarTabDir != -1 {
		t.Fatalf("Services -> Terminal dir = %v, want -1", s.sidebarTabDir)
	}
	s.setSidebarTab(sidebarTabTerminal)
	if s.sidebarTabDir != -1 {
		t.Fatalf("re-choosing the same tab must not turn the push around, dir = %v", s.sidebarTabDir)
	}
}

// TestSidebarTabAttentionDot: an Agent that needs the user is flagged on the
// strip, so it is not lost behind the Terminal or Services list.
func TestSidebarTabAttentionDot(t *testing.T) {
	s, _ := sidebarTabsShell(t)
	card := func(state agent.OperationalState) agent.AgentCardModel {
		return agent.AgentCardModel{Key: agent.AgentKey{TerminalID: "t1"}, Provider: history.AgentPi,
			Title: "needs you", ProjectID: "w1", PaneID: "p1", Attention: state}
	}
	s.workbench.directory.Replace([]agent.AgentCardModel{card(agent.OpWorking)})
	if s.agentsWantAttention() {
		t.Fatal("a working Agent does not ask for the user")
	}
	s.workbench.directory.Replace([]agent.AgentCardModel{card(agent.OpNeedsAttention)})
	if !s.agentsWantAttention() {
		t.Fatal("an Agent that needs attention must light the Agents tab")
	}
}
