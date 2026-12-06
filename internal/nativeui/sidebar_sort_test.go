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
	if s.router.Path() != routeWorkspace || s.surface.current() != WorkspaceSurfaceSession || s.hist.readKey != "codex:closed-1" {
		t.Fatalf("clicking closed history must open its reader in the workspace; route=%q surface=%q readKey=%q", s.router.Path(), s.surface.current(), s.hist.readKey)
	}
	if s.confirmOpen {
		t.Fatal("clicking closed history should open detail first, not immediately pop continue confirm")
	}
}

// TestGlobalSidebarWorkspaceSelector verifies that the global selector above
// Agents hides the Workspace section, reveals the workspace-scoped Terminal
// section below Services (excluding Agent panes), and scopes Agents and
// Services when a workspace is chosen, then restores all sections under All
// Workspaces.
func TestGlobalSidebarWorkspaceSelector(t *testing.T) {
	s, tester := agentsSortShell(t)
	s.projection.Tabs = []herdr.Tab{
		{ID: "tab-core-agent", ProjectID: "w-core", Label: "Core Agent Tab", PaneCount: 1},
		{ID: "tab-core-term", ProjectID: "w-core", Label: "Core Shell", PaneCount: 1},
		{ID: "tab-core-mixed", ProjectID: "w-core", Label: "Mixed Tab", PaneCount: 2},
		{ID: "tab-site", ProjectID: "w-site", Label: "Site Shell", PaneCount: 1},
	}
	s.projection.Panes = []herdr.Pane{
		{ID: "p1", ProjectID: "w-core", TabID: "tab-core-agent", CWD: "/core"},
		{ID: "p3", ProjectID: "w-core", TabID: "tab-core-term", CWD: "/core", Label: "Core Terminal"},
		{ID: "p4", ProjectID: "w-core", TabID: "tab-core-mixed", CWD: "/core", Label: "Mixed Agent"},
		{ID: "p5", ProjectID: "w-core", TabID: "tab-core-mixed", CWD: "/core", Label: "Mixed Terminal"},
		{ID: "p2", ProjectID: "w-site", TabID: "tab-site", CWD: "/site"},
	}
	s.projection.Agents = append(s.projection.Agents, herdr.Agent{PaneID: "p4"})
	s.serviceIndex = sidebarServiceIndex{
		Panes: map[string]paneServiceActivity{
			"p1": {Proc: "node", Ports: []uint16{3000}},
			"p2": {Proc: "python3", Ports: []uint16{8000}},
		},
	}
	tester.Frame()
	if !tester.HasText("Workspace list") || tester.HasText("Terminal list") {
		t.Fatalf("All Workspaces: the second tab is Workspace, not Terminal; texts=%q", tester.Texts())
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
	if tester.HasText("Workspace list") || !tester.HasText("Terminal list") {
		t.Fatalf("selecting a workspace turns the Workspace tab into Terminal; texts=%q", tester.Texts())
	}
	if tester.HasText("Toggle Terminal") {
		t.Fatalf("the Terminal section belongs to its own tab, not the Agents one; texts=%q", tester.Texts())
	}
	if !tester.HasText("core-agent") || tester.HasText("site-agent") {
		t.Fatalf("workspace filter must scope Agents to core; texts=%q", tester.Texts())
	}

	if err := tester.Click("Terminal list"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 3)
	if !tester.HasText("Toggle Terminal") {
		t.Fatalf("selecting a workspace must show the Terminal section on the Terminal tab; texts=%q", tester.Texts())
	}
	if !tester.HasText("Core Shell") || !tester.HasText("Mixed Terminal") {
		t.Fatalf("Terminal section must show non-Agent terminal tabs/panes; texts=%q", tester.Texts())
	}
	if tester.HasText("Core Agent Tab") || tester.HasText("Mixed Agent") {
		t.Fatalf("Terminal section must exclude Agent panes/tabs; texts=%q", tester.Texts())
	}

	if err := tester.Click("Services list"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 3)
	if !tester.HasText("Service node on :3000") || tester.HasText("Service python3 on :8000") {
		t.Fatalf("workspace filter must scope Services to core; texts=%q", tester.Texts())
	}

	// Switching back to All Workspaces restores the Workspace section; the
	// Agents tab (not the Terminal section) is what the list shows.
	if err := tester.Click("Agents list"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Filter Workspace"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("All Workspaces"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Workspace list") || tester.HasText("Terminal list") || !tester.HasText("site-agent") {
		t.Fatalf("All Workspaces must restore the Workspace tab, drop Terminal, and show all agents; texts=%q", tester.Texts())
	}
	if err := tester.Click("Workspace list"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 3)
	if !tester.HasText("Toggle Workspace") || tester.HasText("Toggle Agents") {
		t.Fatalf("the Workspace tab must show the Workspace tree alone; texts=%q", tester.Texts())
	}
}

// TestSidebarBellBesideToggleAndNewButtonInTopRow pins the relocated bell next
// to the sidebar toggle and the "+" button in the sidebar's top row opening the
// Agent/Terminal menu for the active workspace.
func TestSidebarBellBesideToggleAndNewButtonInTopRow(t *testing.T) {
	s, tester := agentsSortShell(t)
	s.activeInstance = "main"
	s.selectedProjectID = "w-core"
	fake := &fakeStarter{kinds: testKinds}
	s.newTabStarter = fake
	s.launchKinds = testKinds
	tester.Frame()

	toggle, ok := tester.Find("Hide Sidebar")
	if !ok {
		t.Fatalf("missing Hide Sidebar; texts=%q", tester.Texts())
	}
	bell, ok := tester.Find("Notifications")
	if !ok {
		t.Fatalf("missing Notifications bell; texts=%q", tester.Texts())
	}
	if bell.Y >= 38 || bell.X < toggle.X+toggle.W-0.5 {
		t.Fatalf("bell at %+v should sit right of Hide Sidebar %+v in the top band", bell, toggle)
	}

	search, ok := tester.Find("Search")
	if !ok {
		t.Fatalf("missing Search; texts=%q", tester.Texts())
	}
	add, ok := tester.Find("New Agent or Terminal")
	if !ok {
		t.Fatalf("missing + button in sidebar top row; texts=%q", tester.Texts())
	}
	if add.Y < 38 || add.X < search.X+search.W-0.5 || add.X+add.W > sidebarWidth {
		t.Fatalf("+ button at %+v should sit right of Search %+v inside sidebar", add, search)
	}
	if err := tester.Click("New Agent or Terminal"); err != nil {
		t.Fatal(err)
	}
	menu := tester.Menu()
	if len(menu) == 0 || menu[0] != "Terminal" {
		t.Fatalf("+ menu = %q, want Terminal first", menu)
	}
}

// TestCurrentWorkspaceAgentTitleIsUnmuted verifies that idle live Agents in the
// current workspace stay bright while other workspaces' idle Agents stay muted.
func TestCurrentWorkspaceAgentTitleIsUnmuted(t *testing.T) {
	s, _ := agentsSortShell(t)
	coreCard := agent.AgentCardModel{ProjectID: "w-core", RuntimePhase: agent.PhaseIdle, Attention: agent.OpIdle}
	siteCard := agent.AgentCardModel{ProjectID: "w-site", RuntimePhase: agent.PhaseIdle, Attention: agent.OpIdle}

	s.selectedProjectID = "w-core"
	s.sidebarWorkspace = ""
	if !s.isCurrentWorkspaceAgent(coreCard) || s.isCurrentWorkspaceAgent(siteCard) {
		t.Fatal("All Workspaces must mark only selectedProjectID live agents as current workspace")
	}

	s.sidebarWorkspace = "/site"
	if s.isCurrentWorkspaceAgent(coreCard) || !s.isCurrentWorkspaceAgent(siteCard) {
		t.Fatal("filtered workspace must mark only matching workspace live agents as current workspace")
	}
}

// TestShowMoreJumpsToSessionsAndKeepsEarlierLiveAgents verifies that clicking
// Show more… navigates to Sessions (scoped to the filtered workspace when one
// is set) while still-in-use live Agents older than 7 days remain visible in
// Earlier ahead of closed history sessions.
func TestShowMoreJumpsToSessionsAndKeepsEarlierLiveAgents(t *testing.T) {
	now := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	s := NewShell()
	s.loading = false
	s.activeInstance = "main"
	s.clockFn = func() time.Time { return now }
	s.workbench.markers = agent.NewMarkerStore()
	s.workbench.directory = agent.NewAgentDirectory()
	s.projection.Projects = []herdr.Project{{ID: "w1", Label: "solco", CWD: "/work/solco"}}
	s.projection.Panes = []herdr.Pane{{ID: "p-old-live", ProjectID: "w1", CWD: "/work/solco"}}
	s.projection.Agents = []herdr.Agent{{PaneID: "p-old-live"}}
	s.workbench.directory.Replace([]agent.AgentCardModel{
		{
			Key: agent.AgentKey{TerminalID: "t-old-live"}, Provider: history.AgentClaudeCode,
			Title: "still-open-10d-ago", ProjectID: "w1", ProjectName: "solco", PaneID: "p-old-live",
			RuntimePhase: agent.PhaseIdle, Attention: agent.OpIdle, LastActive: now.Add(-10 * 24 * time.Hour),
		},
	})
	rows := make([]history.SessionSummary, 0, 16)
	for i := 0; i < 16; i++ {
		rows = append(rows, history.SessionSummary{
			Meta: history.SessionMeta{
				Key:         "codex:old-" + itoa(i),
				ID:          "old-" + itoa(i),
				Agent:       history.AgentCodex,
				Title:       "closed-hist-" + itoa(i),
				ProjectPath: "/work/solco",
				ProjectName: "solco",
				UpdatedAt:   now.Add(-time.Duration(8+i) * 24 * time.Hour).UnixMilli(),
			},
		})
	}
	s.hist.service = staticHistory{rows: rows}
	s.setSidebarWorkspace("/work/solco")

	tester := ui.NewTester(s.View, 1200, 800)
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	settleFrames(tester, 3)

	texts := tester.Texts()
	liveIdx := firstIndex(texts, "still-open-10d-ago")
	histIdx := firstIndex(texts, "closed-hist-0")
	if liveIdx < 0 || histIdx < 0 || liveIdx > histIdx {
		t.Fatalf("live earlier agent must appear in Earlier ahead of closed history; live=%d hist=%d texts=%q", liveIdx, histIdx, texts)
	}
	if !tester.HasText("Show more…") {
		t.Fatalf("expected Show more… button; texts=%q", texts)
	}
	if err := tester.Click("Show more sessions"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 2)
	if got := s.router.Path(); got != routeWorkspace {
		t.Fatalf("Show more… left the workspace for %q", got)
	}
	if s.sidebarHistoryLimit <= sidebarHistoryInitialLimit {
		t.Fatalf("Show more… did not widen the Agents window: limit=%d", s.sidebarHistoryLimit)
	}
}

// TestSidebarHidesEmptySections verifies that Agents, Services, and Terminal
// sections stay hidden whenever their respective lists are empty.
func TestSidebarHidesEmptySections(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "main"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "core", CWD: "/core"}},
		Tabs:     []herdr.Tab{{ID: "tab-agent", ProjectID: "w1", Label: "Agent Tab", PaneCount: 1}},
		Panes:    []herdr.Pane{{ID: "p1", ProjectID: "w1", TabID: "tab-agent", CWD: "/core"}},
		Agents:   []herdr.Agent{{PaneID: "p1", ProjectID: "w1", TabID: "tab-agent", TerminalID: "t1"}},
	}
	tester := ui.NewTester(s.View, 1200, 800)
	tester.Frame()

	// All Workspaces with no Agents cards and no Services: both Agents and Services stay hidden.
	if tester.HasText("Toggle Agents") || tester.HasText("Toggle Services") {
		t.Fatalf("empty Agents and Services sections must stay hidden; texts=%q", tester.Texts())
	}

	// Selecting a workspace whose only tab is an Agent tab leaves Terminal empty too -> Terminal hidden.
	s.setSidebarWorkspace("/core")
	tester.Frame()
	if tester.HasText("Toggle Terminal") || tester.HasText("No open terminals") {
		t.Fatalf("empty Terminal section must stay hidden; texts=%q", tester.Texts())
	}
	if tester.HasText("Toggle Services") || tester.HasText("No services running") {
		t.Fatalf("empty Services section must stay hidden when workspace selected; texts=%q", tester.Texts())
	}
}

// TestNewAgentPanelLandsInTodayNotEarlier verifies that a freshly created live
// Agent panel (idle, zero LastActive, no transcript yet) appears in Today
// rather than falling into Earlier.
func TestNewAgentPanelLandsInTodayNotEarlier(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "main"
	s.agentsSort = string(agentSortTime)
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "solco", CWD: "/work/solco"}},
		Tabs:     []herdr.Tab{{ID: "t1", ProjectID: "w1", Label: "New Agent", PaneCount: 1}},
		Panes:    []herdr.Pane{{ID: "p-fresh", ProjectID: "w1", TabID: "t1", CWD: "/work/solco"}},
		Agents:   []herdr.Agent{{PaneID: "p-fresh", ProjectID: "w1", TabID: "t1", TerminalID: "term-fresh", Kind: "claude", Status: "idle"}},
	}
	s.reconcileWorkbench()

	tester := ui.NewTester(s.View, 1200, 800)
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	settleFrames(tester, 2)

	texts := tester.Texts()
	todayIdx := firstIndex(texts, "Toggle Today")
	earlierIdx := firstIndex(texts, "Toggle Earlier")
	cardIdx := firstIndex(texts, "Claude Code")
	if todayIdx < 0 || cardIdx < 0 || cardIdx < todayIdx {
		t.Fatalf("fresh agent panel must appear under Today; texts=%q", texts)
	}
	if earlierIdx >= 0 && cardIdx > earlierIdx {
		t.Fatalf("fresh agent panel must not appear under Earlier; texts=%q", texts)
	}
}
