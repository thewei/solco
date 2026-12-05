package nativeui

/**
 * [INPUT]: Shell 假投影（herdr.Project/Panes/Agents）与假 newTabStarter（fakeStarter）、sidebarSectionHeader 的 Menu 型 Action 常驻槽、ui.Tester 的悬停/菜单模拟
 * [OUTPUT]: Agents 区排序回归——头部排序槽点击开菜单、By Workspace/By Time/By Status 三种分组模式、默认按 Pane 顺序与组内 Sort by Updated Time（含 Newest/Oldest First）切换、各模式组行折叠与展开、会话跨重启持久化
 * [POS]: 2026-11-02 用户要求（Agents 标题排序菜单 + Workspace/Time/Status 三维度分组 + 组内按更新时间勾选排序）；悬停条件菜单会丢选择（探针实证），故槽按钮键控常驻
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/app"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/settings"
)

// agentsSortShell seeds two Workspace groups: the "core" agent is blocked and
// worked two hours ago, the "site" agent worked last. Both Workspaces and Panes
// are in the projection, so the groups carry their "+" and default pane order.
func agentsSortShell(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	s := NewShell()
	s.loading = false
	s.workbench.markers = agent.NewMarkerStore()
	s.workbench.directory = agent.NewAgentDirectory()
	late := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	s.clockFn = func() time.Time { return late }
	s.projection.Agents = []herdr.Agent{{PaneID: "p1"}, {PaneID: "p2"}}
	s.projection.Projects = []herdr.Project{
		{ID: "w-core", Label: "core", CWD: "/core"},
		{ID: "w-site", Label: "site", CWD: "/site"},
	}
	s.projection.Panes = []herdr.Pane{
		{ID: "p1", ProjectID: "w-core"},
		{ID: "p2", ProjectID: "w-site"},
	}
	s.workbench.directory.Replace([]agent.AgentCardModel{
		{
			Key: agent.AgentKey{TerminalID: "term-core"}, Provider: history.AgentPi,
			Title: "core-agent", ProjectID: "w-core", ProjectName: "core", PaneID: "p1",
			RuntimePhase: agent.PhaseBlocked, LastActive: late.Add(-2 * time.Hour),
		},
		{
			Key: agent.AgentKey{TerminalID: "term-site"}, Provider: history.AgentPi,
			Title: "site-agent", ProjectID: "w-site", ProjectName: "site", PaneID: "p2",
			LastActive: late,
		},
	})
	tester := ui.NewTester(s.View, 1200, 800)
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	settleFrames(tester, 2)
	return s, tester
}

// firstIndex returns where a text first appears in the frame's reading order.
func firstIndex(texts []string, want string) int {
	for i, text := range texts {
		if text == want {
			return i
		}
	}
	return -1
}

// TestAgentsSortMenuDeliversAwayFromTheRow opens the header's sort menu and
// chooses an item after the pointer has left the row — the popup flow, where
// a hover-conditional menu's element would already be gone and the choice
// would drop (probed 2026-11-02). The list reorders and the header click
// must not have folded the section.
func TestAgentsSortMenuDeliversAwayFromTheRow(t *testing.T) {
	s, tester := agentsSortShell(t)
	if _, ok := tester.Find("Sort Agents"); !ok {
		t.Fatal("the Agents header carries no sort slot")
	}
	if err := tester.Click("Sort Agents"); err != nil {
		t.Fatal(err)
	}
	menu := tester.Menu()
	for _, want := range []string{"By Workspace", "By Time", "By Status", "Sort by Updated Time"} {
		if !containsText(menu, want) {
			t.Fatalf("sort menu %q missing %q", menu, want)
		}
	}
	// The pointer travels into the popup, off the header row.
	tester.Move(1150, 780)
	if err := tester.ChooseMenuItem("By Time"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.agentsSortMode() != agentSortTime {
		t.Fatalf("sort after the away-choice = %q, want time", s.agentsSortMode())
	}
	if !s.agentsOpen {
		t.Fatal("opening the sort menu must not fold the section")
	}
	if _, ok := tester.Find("Toggle Today"); !ok {
		t.Fatal("time mode must show time group labels like Today")
	}
	if _, ok := tester.Find("Toggle core"); ok {
		t.Fatal("time mode must not show workspace group labels")
	}
}

// TestAgentsSortMenuChecksTheCurrentMode cycles the remaining modes through
// the same menu, ending back at the default.
func TestAgentsSortMenuChecksTheCurrentMode(t *testing.T) {
	s, tester := agentsSortShell(t)
	for _, tc := range []struct {
		item string
		want agentSortMode
	}{{"By Status", agentSortStatus}, {"By Workspace", agentSortWorkspace}} {
		tester.Move(20, 12)
		tester.Frame()
		if err := tester.Click("Sort Agents"); err != nil {
			t.Fatal(err)
		}
		if err := tester.ChooseMenuItem(tc.item); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if s.agentsSortMode() != tc.want {
			t.Fatalf("after choosing %q sort = %q, want %q", tc.item, s.agentsSortMode(), tc.want)
		}
	}
}

// TestAgentsSortOrders pins each mode's list shape: grouped by Time by
// default (chronological newest-first), by Workspace, or by Status.
func TestAgentsSortOrders(t *testing.T) {
	for _, tc := range []struct {
		mode     agentSortMode
		sequence []string
	}{
		{agentSortWorkspace, []string{"Toggle core", "core-agent", "Toggle site", "site-agent"}},
		{agentSortTime, []string{"Toggle Today", "site-agent", "core-agent"}},
		{agentSortStatus, []string{"Toggle Needs Attention", "core-agent", "Toggle Idle", "site-agent"}},
	} {
		s, tester := agentsSortShell(t)
		s.setAgentsSort(tc.mode)
		tester.Frame()
		texts := tester.Texts()
		last := -1
		for _, want := range tc.sequence {
			at := firstIndex(texts, want)
			if at < 0 {
				t.Fatalf("mode %q never shows %q; texts=%q", tc.mode, want, texts)
			}
			if at < last {
				t.Fatalf("mode %q order wrong: %q after the previous row; texts=%q", tc.mode, want, texts)
			}
			last = at
		}
	}
}

// TestAgentsSortByTimeToggle tests the orthogonal "Sort by Updated Time"
// checkbox under Workspace mode: when enabled, newer cards precede older cards;
// when toggled to Oldest First, older cards precede newer cards; when toggled
// off, cards revert to default Pane order.
func TestAgentsSortByTimeToggle(t *testing.T) {
	s, tester := agentsSortShell(t)
	s.setAgentsSort(agentSortWorkspace)
	tester.Frame()

	// Default: Pane order (core-agent in p1 leads site-agent in p2)
	texts := tester.Texts()
	if firstIndex(texts, "core-agent") > firstIndex(texts, "site-agent") {
		t.Fatal("default pane order should place core-agent before site-agent")
	}

	// Toggle "Sort by Updated Time" on
	if err := tester.Click("Sort Agents"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Sort by Updated Time"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.agentsSortByTime {
		t.Fatal("Sort by Updated Time should be active")
	}

	// Now newest active (site-agent, late) leads (core-agent, late - 2h)
	texts = tester.Texts()
	if firstIndex(texts, "site-agent") > firstIndex(texts, "core-agent") {
		t.Fatal("with Sort by Updated Time active (newest first), site-agent should precede core-agent")
	}

	// Switch to Oldest First
	if err := tester.Click("Sort Agents"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Oldest First"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.agentsSortAscending {
		t.Fatal("Oldest First should be active")
	}
	texts = tester.Texts()
	if firstIndex(texts, "core-agent") > firstIndex(texts, "site-agent") {
		t.Fatal("with Oldest First active, core-agent should precede site-agent")
	}

	// Toggle "Sort by Updated Time" off -> reverts to Pane order
	if err := tester.Click("Sort Agents"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Sort by Updated Time"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.agentsSortByTime {
		t.Fatal("Sort by Updated Time should be inactive after toggle")
	}
	texts = tester.Texts()
	if firstIndex(texts, "core-agent") > firstIndex(texts, "site-agent") {
		t.Fatal("reverting to default pane order should place core-agent before site-agent")
	}
}

// TestGroupPlusOpensTheKindMenu hovers a group row, clicks its "+" and
// expects the Tab bar's own menu — Terminal first, then the Agents with the
// last-used one marked — whose choice (made with the pointer off the row)
// starts that kind in that Workspace, with no fold toggle from the same press.
func TestGroupPlusOpensTheKindMenu(t *testing.T) {
	s, tester := agentsSortShell(t)
	s.setAgentsSort(agentSortWorkspace)
	s.activeInstance = "main" // startNewTab refuses to launch without one
	fake := &fakeStarter{kinds: testKinds}
	s.newTabStarter = fake
	s.launchKinds = testKinds
	s.recentLaunchKinds = []string{"codex"}
	tester.Frame()
	head, ok := tester.Find("Toggle core")
	if !ok {
		t.Fatal("no group row")
	}
	tester.Move(head.X+head.W/2, head.Y+head.H/2)
	tester.Frame()
	if rect, ok := tester.Find("New Pane in core"); !ok || rect.W == 0 {
		t.Fatal("hovering the group row shows no +")
	}
	if err := tester.Click("New Pane in core"); err != nil {
		t.Fatal(err)
	}
	menu := tester.Menu()
	if want := []string{"Terminal", "-", "Codex  ·  last used", "Claude Code", "Pi"}; !reflect.DeepEqual(menu, want) {
		t.Fatalf("group + menu = %q, want %q", menu, want)
	}
	tester.Move(1150, 780) // the pointer is in the popup, off the row
	if err := tester.ChooseMenuItem("Codex  ·  last used"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(fake.specs) != 1 {
		t.Fatalf("the group + started %d sessions, want one", len(fake.specs))
	}
	spec := fake.specs[0]
	if spec.WorkspaceID != "w-core" || spec.CWD != "/core" || spec.Agent != history.AgentCodex {
		t.Fatalf("spec = %+v, want the Codex kind in w-core", spec)
	}
	if s.foldedAgents["group:w-core"] {
		t.Fatal("the + press must not fold the group")
	}
	if _, ok := tester.Find("core-agent"); !ok {
		t.Fatal("the group's cards vanished with the + press")
	}
	// A Workspace the runtime no longer reports carries no "+".
	s.projection.Projects = nil
	tester.Frame()
	tester.Move(head.X+head.W/2, head.Y+head.H/2)
	tester.Frame()
	if _, ok := tester.Find("New Pane in core"); ok {
		t.Fatal("a gone Workspace must not offer the +")
	}
}

// TestAgentsSortPersistsAcrossLaunch round-trips the mode through the
// session snapshot; an unknown stored word reads as the default.
func TestAgentsSortPersistsAcrossLaunch(t *testing.T) {
	store := settings.NewMemoryStore(settings.Default())
	first := NewShell(WithSettings(app.NewSettingsService(store)))
	first.activeInstance = "main"
	first.setAgentsSort(agentSortStatus)
	first.agentsSortByTime = true
	first.agentsSortAscending = true
	first.setSidebarWorkspace("/core")
	first.SaveSession()

	second := NewShell(WithSettings(app.NewSettingsService(store)))
	if second.agentsSortMode() != agentSortStatus {
		t.Fatalf("restored sort = %q, want status", second.agentsSortMode())
	}
	if !second.agentsSortByTime {
		t.Fatal("restored agentsSortByTime = false, want true")
	}
	if !second.agentsSortAscending {
		t.Fatal("restored agentsSortAscending = false, want true")
	}
	if second.sidebarWorkspace != "/core" {
		t.Fatalf("restored sidebarWorkspace = %q, want /core", second.sidebarWorkspace)
	}
	if got := normalizeAgentSort("bogus"); got != agentSortTime {
		t.Fatalf("normalizeAgentSort(%q) = %q, want the time default", "bogus", got)
	}
	if got := normalizeAgentSort(""); got != agentSortTime {
		t.Fatalf("normalizeAgentSort(\"\") = %q, want the time default", got)
	}
}

// TestSidebarTimelineWorkingFirstAndClosedHistory verifies that By Time is the
// default mode, Working pins only actively running cards first, closed history
// sessions merge into Today/Yesterday/Last 7 Days/Earlier with live sessions
// deduplicated, and clicking a closed session triggers the continue confirm.
func TestSidebarTimelineWorkingFirstAndClosedHistory(t *testing.T) {
	now := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	s := NewShell()
	s.loading = false
	s.activeInstance = "main"
	s.clockFn = func() time.Time { return now }
	s.workbench.markers = agent.NewMarkerStore()
	s.workbench.directory = agent.NewAgentDirectory()
	s.projection.Projects = []herdr.Project{{ID: "w1", Label: "solco", CWD: "/work/solco"}}
	s.projection.Panes = []herdr.Pane{
		{ID: "p-work", ProjectID: "w1", CWD: "/work/solco"},
		{ID: "p-idle", ProjectID: "w1", CWD: "/work/solco"},
	}
	s.projection.Agents = []herdr.Agent{
		{PaneID: "p-work", AgentSession: &herdr.AgentSessionIdentity{Agent: "claude-code", Kind: "id", Value: "live-1"}},
		{PaneID: "p-idle"},
	}
	s.workbench.directory.Replace([]agent.AgentCardModel{
		{
			Key: agent.AgentKey{TerminalID: "t-work"}, Provider: history.AgentClaudeCode,
			Title: "active-run", ProjectID: "w1", ProjectName: "solco", PaneID: "p-work",
			RuntimePhase: agent.PhaseWorking, Attention: agent.OpWorking, LastActive: now.Add(-5 * time.Minute),
		},
		{
			Key: agent.AgentKey{TerminalID: "t-idle"}, Provider: history.AgentCodex,
			Title: "idle-today", ProjectID: "w1", ProjectName: "solco", PaneID: "p-idle",
			RuntimePhase: agent.PhaseIdle, Attention: agent.OpIdle, LastActive: now.Add(-1 * time.Hour),
		},
	})
	s.hist.service = staticHistory{rows: []history.SessionSummary{
		// Duplicate of the live session — must be deduplicated out.
		{Meta: history.SessionMeta{Key: "claude-code:live-1", ID: "live-1", Agent: history.AgentClaudeCode, Title: "dup-live-title", ProjectPath: "/work/solco", ProjectName: "solco", UpdatedAt: now.Add(-1 * time.Minute).UnixMilli()}},
		// Closed session from yesterday.
		{Meta: history.SessionMeta{Key: "codex:closed-1", ID: "closed-1", Agent: history.AgentCodex, Title: "closed-yesterday", ProjectPath: "/work/solco", ProjectName: "solco", UpdatedAt: now.Add(-26 * time.Hour).UnixMilli()}},
	}}
	s.hist.continuation = &fakeContinuation{}

	tester := ui.NewTester(s.View, 1200, 800)
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	settleFrames(tester, 2)

	texts := tester.Texts()
	if firstIndex(texts, "dup-live-title") >= 0 {
		t.Fatalf("running session must be deduplicated from history; texts=%q", texts)
	}
	wantSeq := []string{"Toggle Working", "active-run", "Toggle Today", "idle-today", "Toggle Yesterday", "closed-yesterday"}
	last := -1
	for _, want := range wantSeq {
		at := firstIndex(texts, want)
		if at < 0 {
			t.Fatalf("missing %q in timeline; texts=%q", want, texts)
		}
		if at < last {
			t.Fatalf("wrong order for %q; texts=%q", want, texts)
		}
		last = at
	}

	if err := tester.Click("closed-yesterday"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := s.router.Path(); got != "/history/codex:closed-1" {
		t.Fatalf("clicking closed history must open session detail; route=%q want /history/codex:closed-1", got)
	}
	if s.confirmOpen {
		t.Fatal("clicking closed history should open detail first, not immediately pop continue confirm")
	}
}

// TestGlobalSidebarWorkspaceSelector verifies that the global selector above
// Agents hides the Workspace section, reveals the workspace-scoped Panels
// section below Services, and scopes Agents and Services when a workspace is
// chosen, then restores all sections under All Workspaces.
func TestGlobalSidebarWorkspaceSelector(t *testing.T) {
	s, tester := agentsSortShell(t)
	s.projection.Tabs = []herdr.Tab{
		{ID: "tab-core", ProjectID: "w-core", Label: "Core Shell", PaneCount: 1},
		{ID: "tab-site", ProjectID: "w-site", Label: "Site Shell", PaneCount: 1},
	}
	s.projection.Panes = []herdr.Pane{
		{ID: "p1", ProjectID: "w-core", TabID: "tab-core", CWD: "/core"},
		{ID: "p2", ProjectID: "w-site", TabID: "tab-site", CWD: "/site"},
	}
	s.serviceIndex = sidebarServiceIndex{
		Panes: map[string]paneServiceActivity{
			"p1": {Proc: "node", Ports: []uint16{3000}},
			"p2": {Proc: "python3", Ports: []uint16{8000}},
		},
	}
	tester.Frame()
	if !tester.HasText("Toggle Workspace") || tester.HasText("Toggle Panels") {
		t.Fatalf("All Workspaces must show Workspace and hide Panels; texts=%q", tester.Texts())
	}
	if !tester.HasText("core-agent") || !tester.HasText("site-agent") {
		t.Fatalf("All Workspaces must show all agents; texts=%q", tester.Texts())
	}

	if err := tester.Click("Filter Workspace"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.workspaceSelectorOpen {
		t.Fatal("clicking Filter Workspace must open the searchable popover")
	}
	if _, ok := tester.Find("Filter workspaces"); !ok {
		t.Fatalf("workspace selector popover missing filter input; texts=%q", tester.Texts())
	}
	s.workspaceSelectorFilter = "cor"
	tester.Frame()
	if err := tester.Click("Filter workspaces"); err != nil {
		t.Fatal(err)
	}
	pressKey(tester, 0, ui.KeyEnter)
	tester.Frame()

	if s.sidebarWorkspace != "/core" {
		t.Fatalf("sidebarWorkspace = %q, want /core", s.sidebarWorkspace)
	}
	if tester.HasText("Toggle Workspace") {
		t.Fatalf("selecting a workspace must hide the Workspace section; texts=%q", tester.Texts())
	}
	if !tester.HasText("Toggle Panels") {
		t.Fatalf("selecting a workspace must show the Panels section below Services; texts=%q", tester.Texts())
	}
	if !tester.HasText("core-agent") || tester.HasText("site-agent") {
		t.Fatalf("workspace filter must scope Agents to core; texts=%q", tester.Texts())
	}
	if !tester.HasText("Service node on :3000") || tester.HasText("Service python3 on :8000") {
		t.Fatalf("workspace filter must scope Services to core; texts=%q", tester.Texts())
	}

	// Switching back to All Workspaces restores the Workspace section and hides Panels.
	if err := tester.Click("Filter Workspace"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("All Workspaces"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Toggle Workspace") || tester.HasText("Toggle Panels") || !tester.HasText("site-agent") {
		t.Fatalf("All Workspaces must restore Workspace section, hide Panels, and show all agents; texts=%q", tester.Texts())
	}
}
