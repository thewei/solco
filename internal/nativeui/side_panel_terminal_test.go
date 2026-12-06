package nativeui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/conversation"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/services"
)

func TestSidePanelTerminalTabVisibilityFollowsTabsInTitleBar(t *testing.T) {
	s := NewShell()
	s.activeInstance = "inst-1"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "solco", CWD: "/repo/solco"}},
		Tabs: []herdr.Tab{
			{ID: "t-agent", Label: "Codex", ProjectID: "w1"},
			{ID: "t-shell", Label: "zsh", ProjectID: "w1"},
		},
		Panes: []herdr.Pane{
			{ID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1", CWD: "/repo/solco"},
			{ID: "p-shell", TerminalID: "term-shell", TabID: "t-shell", ProjectID: "w1", CWD: "/repo/solco"},
		},
		Agents: []herdr.Agent{
			{PaneID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1", Kind: "codex", Status: "idle"},
		},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-agent"
	s.selectedPaneID = "p-agent"

	// When "Show Tabs in Sidebar" is ON (TabsInTitleBar == false):
	// Terminal tab is available in the right panel.
	s.settings.General.TabsPlacement = "sidebar"
	if !s.sidePanelTerminalAvailable() {
		t.Fatal("expected sidePanelTerminalAvailable() == true when Show Tabs in Sidebar is ON")
	}
	s.sidePanel.open = true
	s.sidePanel.page = sidePanelTerminal
	if got := s.sidePanelPageNow(); got != sidePanelTerminal {
		t.Fatalf("sidePanelPageNow() = %q, want %q", got, sidePanelTerminal)
	}

	// Turning "Show Tabs in Sidebar" OFF hides the right-panel Terminal tab and
	// falls back cleanly from sidePanelTerminal.
	s.settings.General.TabsPlacement = "titlebar"
	if s.sidePanelTerminalAvailable() {
		t.Fatal("expected sidePanelTerminalAvailable() == false when Show Tabs in Sidebar is OFF")
	}
	if got := s.sidePanelPageNow(); got == sidePanelTerminal {
		t.Fatalf("sidePanelPageNow() must fall back when Show Tabs in Sidebar is OFF, got %q", got)
	}
}

func TestSidePanelTerminalFiltersOutAgentTabsAndAvoidsCenterTab(t *testing.T) {
	s := NewShell()
	s.activeInstance = "inst-1"
	s.settings.General.TabsPlacement = "sidebar"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "solco", CWD: "/repo/solco"}},
		Tabs: []herdr.Tab{
			{ID: "t-agent", Label: "Codex", ProjectID: "w1"},
			{ID: "t-shell-1", Label: "zsh", ProjectID: "w1"},
			{ID: "t-shell-2", Label: "zsh", ProjectID: "w1"},
		},
		Panes: []herdr.Pane{
			{ID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1", CWD: "/repo/solco"},
			{ID: "p-shell-1", TerminalID: "term-shell-1", TabID: "t-shell-1", ProjectID: "w1", CWD: "/repo/solco"},
			{ID: "p-shell-2", TerminalID: "term-shell-2", TabID: "t-shell-2", ProjectID: "w1", CWD: "/repo/solco"},
		},
		Agents: []herdr.Agent{
			{PaneID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1", Kind: "codex", Status: "working"},
		},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-shell-1"
	s.selectedPaneID = "p-shell-1"
	s.surface.resetToTerminal(s.workspaceContext())

	tabs := s.sidePanelTerminalTabs()
	if len(tabs) != 2 || tabs[0].ID != "t-shell-1" || tabs[1].ID != "t-shell-2" {
		t.Fatalf("sidePanelTerminalTabs() = %+v, want [t-shell-1, t-shell-2]", tabs)
	}
	// Since t-shell-1 is open on the center Terminal surface, the right panel
	// prefers t-shell-2 automatically to avoid double-attaching t-shell-1.
	active, ok := s.sidePanelActiveTerminalTab()
	if !ok || active.ID != "t-shell-2" {
		t.Fatalf("sidePanelActiveTerminalTab() = (%q, %v), want t-shell-2", active.ID, ok)
	}
}

func TestStaleAgentLabelFallsBackWhenNoLiveAgent(t *testing.T) {
	s := NewShell()
	tab := herdr.Tab{ID: "w6A:tV", ProjectID: "w6A", Label: "Oh My Pi"}
	pane := herdr.Pane{
		ID:         "w6A:pV",
		TabID:      "w6A:tV",
		ProjectID:  "w6A",
		TerminalID: "term_661b54f8c144bc",
		Label:      "Oh My Pi",
		CWD:        "/Users/me/workspaces/solco-mobile",
	}
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w6A", Label: "solco-mobile", CWD: pane.CWD}},
		Tabs:     []herdr.Tab{tab},
		Panes:    []herdr.Pane{pane},
	}

	disp := s.resolveTabDisplay(tab, []herdr.Pane{pane}, nil, true, true)
	if disp.Label != "solco-mobile" {
		t.Fatalf("resolveTabDisplay label = %q, want solco-mobile", disp.Label)
	}
	_, title, _ := s.paneHeaderVisuals(&terminalSurface{
		paneID: pane.ID,
		label:  pane.Label,
		cwd:    pane.CWD,
	}, true)
	if title != "solco-mobile" {
		t.Fatalf("paneHeaderVisuals title = %q, want solco-mobile", title)
	}
}

func TestComputeSidebarServicesIgnoresADBAndIdleShellPanes(t *testing.T) {
	projection := herdr.Projection{
		Panes: []herdr.Pane{
			{ID: "w6A:pV", ProjectID: "w6A", TabID: "w6A:tV", CWD: "/Users/me/workspaces/solco-mobile"},
		},
	}
	listeners := map[int]services.ListenerSnapshot{
		62532: {PID: 62532, Command: "adb", Ports: []uint16{5037}, CWD: "/Users/me/workspaces/solco-mobile"},
		70001: {PID: 70001, Command: "node", Ports: []uint16{3000}, CWD: "/Users/me/workspaces/solco-mobile"},
	}
	infos := map[string]*herdr.PaneProcessInfo{
		"w6A:pV": {
			PaneID:              "w6A:pV",
			ShellPID:            92816,
			ForegroundProcesses: []herdr.PaneProcessInfoProcess{{PID: 92816, Name: "zsh"}},
		},
	}

	index := computeSidebarServices(projection, listeners, infos)
	if act, ok := index.Panes["w6A:pV"]; ok {
		t.Fatalf("idle shell pane w6A:pV must not be misattributed as a service: %+v", act)
	}
	// adb is ignored completely; node falls through to Project-level "Other listeners".
	act, ok := index.Projects["w6A"]
	if !ok || act.Proc != "node" || len(act.Ports) != 1 || act.Ports[0] != 3000 {
		t.Fatalf("project w6A fallback = (%+v, %v), want node:3000 only (no adb:5037)", act, ok)
	}
}

func TestWaitingTotalIncludesNeedsYouAndUnmatchedInteractions(t *testing.T) {
	s := NewShell()
	s.workbench.directory = agent.NewAgentDirectory()
	s.workbench.directory.Replace([]agent.AgentCardModel{
		{
			Key:       agent.AgentKey{InstanceID: "default", TerminalID: "t1"},
			PaneID:    "p1",
			Title:     "Needs Input",
			Attention: agent.OpNeedsAttention,
		},
		{
			Key:           agent.AgentKey{InstanceID: "default", TerminalID: "t2"},
			PaneID:        "p2",
			Title:         "Done Review",
			ReviewPending: true,
		},
	})
	_ = s.interactionBroker.Publish(conversation.PendingInteraction{
		ID:             "i-orphan",
		ConversationID: "live:codex:orphan",
		AgentPaneID:    "p-unmatched",
		Kind:           conversation.InteractionPermission,
		Prompt:         "Allow command?",
		Options:        []string{"Allow", "Deny"},
	})

	if got := s.waitingTotal(); got != 3 {
		t.Fatalf("waitingTotal() = %d, want 3 (1 attention + 1 review + 1 unmatched interaction)", got)
	}
}

func TestSidePanelPaneDraggableIndependentOfCenterTab(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "inst-1"
	s.settings.General.TabsPlacement = "sidebar"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "solco", CWD: "/repo/solco"}},
		Tabs: []herdr.Tab{
			{ID: "t-agent", Label: "Codex", ProjectID: "w1"},
			{ID: "t-shell", Label: "zsh", ProjectID: "w1"},
		},
		Panes: []herdr.Pane{
			{ID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1"},
			{ID: "p-shell", TerminalID: "term-shell", TabID: "t-shell", ProjectID: "w1"},
		},
		Agents: []herdr.Agent{
			{PaneID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1", Kind: "codex", Status: "idle"},
		},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-agent"
	s.selectedPaneID = "p-agent"
	s.sidePanel.open = true
	s.sidePanel.page = sidePanelTerminal
	s.sidePanel.termTabID = "t-shell"

	if s.canDragPaneCard("p-shell") {
		t.Fatal("center canDragPaneCard should stay scoped to selectedTabID")
	}
	if !s.canDragPaneCardInTab("p-shell", "t-shell") {
		t.Fatal("right-panel pane must be draggable against its own tabID")
	}
	if !s.isSidePanelTab("t-shell") || s.isSidePanelTab("t-agent") {
		t.Fatalf("isSidePanelTab mismatch: t-shell=%v t-agent=%v", s.isSidePanelTab("t-shell"), s.isSidePanelTab("t-agent"))
	}
}

func TestSidePanelPaneFramesPreserveSideBySideSplit(t *testing.T) {
	area := herdr.LayoutRect{Width: 120, Height: 40}
	surfaces := []*terminalSurface{
		{key: "t1", paneID: "p1", area: area, rect: herdr.LayoutRect{X: 0, Y: 0, Width: 60, Height: 40}},
		{key: "t2", paneID: "p2", area: area, rect: herdr.LayoutRect{X: 60, Y: 0, Width: 60, Height: 40}},
	}

	// At 400px (default right-panel width), the center threshold (400px/pane)
	// forces vertical stacking, whereas sidePanelPaneMinWidth (140px) preserves
	// the left/right split.
	if !panesStacked(surfaces, 400) {
		t.Fatal("expected center panesStacked to stack two panes at 400px")
	}
	if panesStackedWithMinWidth(surfaces, 400, sidePanelPaneMinWidth) {
		t.Fatal("expected sidePanelPaneMinWidth to keep two panes side-by-side at 400px")
	}

	frames := paneFramesWithMinWidth(surfaces, 400, sidePanelPaneMinWidth)
	if len(frames) != 2 {
		t.Fatalf("expected 2 frames, got %d", len(frames))
	}
	if frames[0].left != 0 || frames[0].width != 50 || frames[0].top != 0 || frames[0].height != 100 {
		t.Fatalf("left frame geometry mismatch: %+v", frames[0])
	}
	if frames[1].left != 50 || frames[1].width != 50 || frames[1].top != 0 || frames[1].height != 100 {
		t.Fatalf("right frame geometry mismatch: %+v", frames[1])
	}
}

func TestResolveTabDisplayReflectsRenamedPaneInMultiPaneTab(t *testing.T) {
	s := NewShell()
	s.projection = herdr.Projection{
		FocusedProjectID: "w1",
		FocusedTabID:     "t-agent",
		FocusedPaneID:    "p-agent",
		Projects:         []herdr.Project{{ID: "w1", Label: "demo"}},
		Tabs: []herdr.Tab{
			{ID: "t-agent", ProjectID: "w1", Label: "Agent"},
			{ID: "t-multi", ProjectID: "w1", Label: "Terminal"},
		},
		Panes: []herdr.Pane{
			{ID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1", Label: "Codex"},
			{ID: "p1", TerminalID: "term-1", TabID: "t-multi", ProjectID: "w1", Label: "p1"},
			{ID: "p2", TerminalID: "term-2", TabID: "t-multi", ProjectID: "w1", Label: "Build Server"},
		},
	}
	s.settings.General.TabsPlacement = "sidebar"
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-agent"
	s.selectedPaneID = "p-agent"
	s.sidePanel.open = true
	s.sidePanel.page = sidePanelTerminal
	s.sidePanel.termTabID = "t-multi"
	s.sidePanel.termPaneID = "p2"

	multiPanes := []herdr.Pane{s.projection.Panes[1], s.projection.Panes[2]}

	// When the renamed pane (p2) is focused in the right panel, the tab label
	// should reflect "Build Server".
	if got := s.resolveTabDisplay(s.projection.Tabs[1], multiPanes, nil, false, false); got.Label != "Build Server" {
		t.Fatalf("focused renamed pane label: got %q, want %q", got.Label, "Build Server")
	}

	// Even when the other default-named pane (p1) is focused, the multi-pane
	// tab should fall back to the renamed pane's custom label instead of "Terminal".
	s.sidePanel.termPaneID = "p1"
	if got := s.resolveTabDisplay(s.projection.Tabs[1], multiPanes, nil, false, false); got.Label != "Build Server" {
		t.Fatalf("fallback renamed pane label: got %q, want %q", got.Label, "Build Server")
	}
}

func TestCloseSidePanelTerminalTabOpensConfirmation(t *testing.T) {
	s := NewShell()
	s.projection = herdr.Projection{
		FocusedProjectID: "w1",
		FocusedTabID:     "t-agent",
		FocusedPaneID:    "p-agent",
		Projects:         []herdr.Project{{ID: "w1", Label: "demo"}},
		Tabs: []herdr.Tab{
			{ID: "t-agent", ProjectID: "w1", Label: "Agent"},
			{ID: "t-shell", ProjectID: "w1", Label: "Shell"},
		},
		Panes: []herdr.Pane{
			{ID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1"},
			{ID: "p-shell", TerminalID: "term-shell", TabID: "t-shell", ProjectID: "w1"},
		},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-agent"
	s.selectedPaneID = "p-agent"
	s.sidePanel.open = true
	s.sidePanel.page = sidePanelTerminal
	s.sidePanel.termTabID = "t-shell"

	s.closeSidePanelTerminalTab("t-shell")
	if !s.confirmOpen || s.confirmKind != "close-tab" || s.confirmTarget != "t-shell" {
		t.Fatalf("expected close-tab confirmation dialog for t-shell, got open=%v kind=%q target=%q",
			s.confirmOpen, s.confirmKind, s.confirmTarget)
	}
}

func TestResolveTabDisplayUsesRenamedPaneCWD(t *testing.T) {
	s := NewShell()
	s.projection = herdr.Projection{
		FocusedProjectID: "w1",
		FocusedTabID:     "t-multi",
		FocusedPaneID:    "p1",
		Projects:         []herdr.Project{{ID: "w1", Label: "demo"}},
		Tabs:             []herdr.Tab{{ID: "t-multi", ProjectID: "w1", Label: "Terminal"}},
		Panes: []herdr.Pane{
			{ID: "p1", TerminalID: "term-1", TabID: "t-multi", ProjectID: "w1", Label: "p1", CWD: "/tmp/alpha"},
			{ID: "p2", TerminalID: "term-2", TabID: "t-multi", ProjectID: "w1", Label: "API", CWD: "/tmp/beta"},
		},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-multi"
	s.selectedPaneID = "p1"

	got := s.resolveTabDisplay(s.projection.Tabs[0], s.projection.Panes, nil, false, false)
	if got.Label != "API · beta" {
		t.Fatalf("expected fallback custom pane label to pair with its own CWD 'API · beta', got %q", got.Label)
	}
}

func TestCloseTabActionWarnsActiveAgents(t *testing.T) {
	s := NewShell()
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "demo"}},
		Tabs:     []herdr.Tab{{ID: "t1", ProjectID: "w1", Label: "Agent"}},
		Panes:    []herdr.Pane{{ID: "p1", TerminalID: "term-1", TabID: "t1", ProjectID: "w1"}},
		Agents:   []herdr.Agent{{PaneID: "p1", TabID: "t1", ProjectID: "w1", Kind: "codex", Status: "working"}},
	}
	s.closeTabAction("t1")
	if !s.confirmOpen || s.confirmKind != "close-tab" || s.confirmTarget != "t1" {
		t.Fatalf("unexpected confirm state: open=%v kind=%q target=%q", s.confirmOpen, s.confirmKind, s.confirmTarget)
	}
	if !strings.Contains(s.confirmMessage, "1 active or waiting agent") {
		t.Fatalf("expected active agent warning in confirm message, got %q", s.confirmMessage)
	}
}

func TestCanDropPaneToNewTabRequiresMultiplePanesInSameWorkspace(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "inst-1"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{
			{ID: "w1", Label: "one"},
			{ID: "w2", Label: "two"},
		},
		Tabs: []herdr.Tab{
			{ID: "t-single", ProjectID: "w1"},
			{ID: "t-multi", ProjectID: "w1"},
			{ID: "t-zoomed", ProjectID: "w1"},
		},
		Panes: []herdr.Pane{
			{ID: "p-single", TabID: "t-single", ProjectID: "w1"},
			{ID: "p-m1", TabID: "t-multi", ProjectID: "w1"},
			{ID: "p-m2", TabID: "t-multi", ProjectID: "w1"},
			{ID: "p-z1", TabID: "t-zoomed", ProjectID: "w1"},
			{ID: "p-z2", TabID: "t-zoomed", ProjectID: "w1"},
		},
		Layouts: []herdr.Layout{
			{TabID: "t-zoomed", ProjectID: "w1", Zoomed: true, FocusedPaneID: "p-z1"},
		},
	}

	single := treeNodeDrag{Instance: "inst-1", Kind: "pane", ParentID: "t-single", ID: "p-single"}
	multi := treeNodeDrag{Instance: "inst-1", Kind: "pane", ParentID: "t-multi", ID: "p-m1"}
	zoomed := treeNodeDrag{Instance: "inst-1", Kind: "pane", ParentID: "t-zoomed", ID: "p-z1"}

	if s.canDropPaneToNewTab(single, "w1") {
		t.Fatal("single-pane tab must not split to new tab in the same workspace")
	}
	if !s.canDropPaneToNewTab(single, "w2") {
		t.Fatal("single-pane tab should still allow moving to a new tab in another workspace")
	}
	if !s.canDropPaneToNewTab(multi, "w1") {
		t.Fatal("multi-pane tab must allow splitting a pane into a new tab in the same workspace")
	}
	if s.canDropPaneToNewTab(zoomed, "w1") {
		t.Fatal("zoomed tab must not allow splitting a pane into a new tab")
	}
}

type fakePaneTabMover struct {
	movePaneCalls []herdr.PaneMoveDestination
	moveTabCalls  []struct {
		tabID string
		index uint
	}
	proj herdr.Projection
}

func (f *fakePaneTabMover) MovePane(_ string, paneID string, dest herdr.PaneMoveDestination, _ bool) (herdr.Projection, error) {
	f.movePaneCalls = append(f.movePaneCalls, dest)
	newTab := herdr.Tab{ID: "t-new", ProjectID: dest.WorkspaceID, Label: "New"}
	f.proj.Tabs = append(f.proj.Tabs, newTab)
	for i := range f.proj.Panes {
		if f.proj.Panes[i].ID == paneID {
			f.proj.Panes[i].TabID = newTab.ID
		}
	}
	return f.proj, nil
}

func (f *fakePaneTabMover) SwapPanes(_, _, _ string) (herdr.Projection, error) {
	return f.proj, nil
}

func (f *fakePaneTabMover) MoveTab(_ string, tabID string, index uint) (herdr.Projection, error) {
	f.moveTabCalls = append(f.moveTabCalls, struct {
		tabID string
		index uint
	}{tabID: tabID, index: index})
	return f.proj, nil
}

func TestRunSplitPaneToNewTabAtPlacesTabAtDropIndex(t *testing.T) {
	base := herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs: []herdr.Tab{
			{ID: "t1", ProjectID: "w1"},
			{ID: "t2", ProjectID: "w1"},
		},
		Panes: []herdr.Pane{
			{ID: "p1", TabID: "t1", ProjectID: "w1"},
			{ID: "p2", TabID: "t1", ProjectID: "w1"},
			{ID: "p3", TabID: "t2", ProjectID: "w1"},
		},
	}
	existing := map[string]bool{"t1": true, "t2": true}

	// Dropping at gap index 1 (between t1 and t2) calls MovePane(new_tab) then MoveTab(t-new, 1).
	mover := &fakePaneTabMover{proj: base}
	_, newTabID, err := runSplitPaneToNewTabAt(mover, "inst", "p2", "w1", existing, 1)
	if err != nil {
		t.Fatalf("runSplitPaneToNewTabAt failed: %v", err)
	}
	if newTabID != "t-new" {
		t.Fatalf("expected newTabID=t-new, got %q", newTabID)
	}
	if len(mover.movePaneCalls) != 1 || mover.movePaneCalls[0].Type != "new_tab" {
		t.Fatalf("expected 1 MovePane(new_tab), got %+v", mover.movePaneCalls)
	}
	if len(mover.moveTabCalls) != 1 || mover.moveTabCalls[0].tabID != "t-new" || mover.moveTabCalls[0].index != 1 {
		t.Fatalf("expected MoveTab(t-new, 1), got %+v", mover.moveTabCalls)
	}

	// Dropping at tail (insertIndex = -1) skips MoveTab.
	tailMover := &fakePaneTabMover{proj: base}
	if _, _, err := runSplitPaneToNewTabAt(tailMover, "inst", "p2", "w1", existing, -1); err != nil {
		t.Fatalf("tail runSplitPaneToNewTabAt failed: %v", err)
	}
	if len(tailMover.moveTabCalls) != 0 {
		t.Fatalf("expected no MoveTab for tail drop, got %+v", tailMover.moveTabCalls)
	}

	// Verify tabInsertIndexForProject computes exact indices.
	if got := tabInsertIndexForProject(base, "w1", "t1", true); got != 0 {
		t.Fatalf("before t1: got %d, want 0", got)
	}
	if got := tabInsertIndexForProject(base, "w1", "t1", false); got != 1 {
		t.Fatalf("after t1: got %d, want 1", got)
	}
	if got := tabInsertIndexForProject(base, "w1", "t2", false); got != 2 {
		t.Fatalf("after t2: got %d, want 2", got)
	}
}

func TestPaneZoomStackInfoCenterAndSidePanel(t *testing.T) {
	s := NewShell()
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs:     []herdr.Tab{{ID: "t1", ProjectID: "w1"}},
		Panes: []herdr.Pane{
			{ID: "p-agent", TabID: "t1", ProjectID: "w1", Label: "Codex"},
			{ID: "p-s1", TabID: "t1", ProjectID: "w1", Label: "Server"},
			{ID: "p-s2", TabID: "t1", ProjectID: "w1", Label: "Logs"},
		},
		Agents: []herdr.Agent{
			{PaneID: "p-agent", TabID: "t1", ProjectID: "w1", Kind: "codex", Status: "working"},
		},
		Layouts: []herdr.Layout{{
			TabID:         "t1",
			ProjectID:     "w1",
			Zoomed:        true,
			FocusedPaneID: "p-s2",
			Area:          herdr.LayoutRect{Width: 120, Height: 40},
			Panes: []herdr.LayoutPane{
				{PaneID: "p-agent", Rect: herdr.LayoutRect{X: 0, Y: 0, Width: 40, Height: 40}},
				{PaneID: "p-s1", Rect: herdr.LayoutRect{X: 40, Y: 0, Width: 40, Height: 40}},
				{PaneID: "p-s2", Rect: herdr.LayoutRect{X: 80, Y: 0, Width: 40, Height: 40}},
			},
		}},
	}

	// Center sees all 3 panes; p-s2 is 3/3.
	zoomed, idx, panes := s.paneZoomStackInfo("p-s2", false)
	if !zoomed || idx != 3 || len(panes) != 3 {
		t.Fatalf("center zoom stack: got zoomed=%v idx=%d len=%d, want true, 3, 3", zoomed, idx, len(panes))
	}

	// Right panel filters out Agent pane; p-s2 is 2/2.
	zoomed, idx, panes = s.paneZoomStackInfo("p-s2", true)
	if !zoomed || idx != 2 || len(panes) != 2 {
		t.Fatalf("side panel zoom stack: got zoomed=%v idx=%d len=%d, want true, 2, 2", zoomed, idx, len(panes))
	}

	// Unzoomed returns false.
	s.projection.Layouts[0].Zoomed = false
	if zoomed, _, _ := s.paneZoomStackInfo("p-s2", false); zoomed {
		t.Fatal("expected zoomed=false when layout is unzoomed")
	}
}

func TestCloseTabFromMenuTargetsRightPanelWhenFocused(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.settings.General.TabsPlacement = "sidebar"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "demo"}},
		Tabs: []herdr.Tab{
			{ID: "t-agent", ProjectID: "w1", Label: "Agent"},
			{ID: "t-shell", ProjectID: "w1", Label: "Shell"},
		},
		Panes: []herdr.Pane{
			{ID: "p-agent", TerminalID: "term-agent", TabID: "t-agent", ProjectID: "w1"},
			{ID: "p-s1", TerminalID: "term-s1", TabID: "t-shell", ProjectID: "w1"},
			{ID: "p-s2", TerminalID: "term-s2", TabID: "t-shell", ProjectID: "w1"},
		},
		Agents: []herdr.Agent{
			{PaneID: "p-agent", TabID: "t-agent", ProjectID: "w1", Kind: "codex", Status: "working"},
		},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-agent"
	s.selectedPaneID = "p-agent"
	s.sidePanel.open = true
	s.sidePanel.page = sidePanelTerminal
	s.sidePanel.termTabID = "t-shell"
	s.sidePanel.termPaneID = "p-s2"
	s.sidePanel.termFocused = true

	// Multi-pane right-panel tab: ⌘W confirms closing p-s2, never p-agent.
	s.CloseTabFromMenu()
	if !s.confirmOpen || s.confirmKind != "close-pane" || s.confirmTarget != "p-s2" {
		t.Fatalf("expected close-pane for p-s2, got open=%v kind=%q target=%q", s.confirmOpen, s.confirmKind, s.confirmTarget)
	}

	// Single-pane right-panel tab: ⌘W confirms closing t-shell, never t-agent.
	s.confirmOpen = false
	s.projection.Panes = s.projection.Panes[:2]
	s.sidePanel.termPaneID = "p-s1"
	s.CloseTabFromMenu()
	if !s.confirmOpen || s.confirmKind != "close-tab" || s.confirmTarget != "t-shell" {
		t.Fatalf("expected close-tab for t-shell, got open=%v kind=%q target=%q", s.confirmOpen, s.confirmKind, s.confirmTarget)
	}
}

func TestFocusNeighborSidePanelPaneIsolatesCenterSelection(t *testing.T) {
	s := NewShell()
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs: []herdr.Tab{
			{ID: "t-agent", ProjectID: "w1"},
			{ID: "t-shell", ProjectID: "w1"},
		},
		Panes: []herdr.Pane{
			{ID: "p-agent", TabID: "t-agent", ProjectID: "w1"},
			{ID: "p-left", TabID: "t-shell", ProjectID: "w1"},
			{ID: "p-right", TabID: "t-shell", ProjectID: "w1"},
		},
		Layouts: []herdr.Layout{{
			TabID:     "t-shell",
			ProjectID: "w1",
			Area:      herdr.LayoutRect{Width: 120, Height: 40},
			Panes: []herdr.LayoutPane{
				{PaneID: "p-left", Rect: herdr.LayoutRect{X: 0, Y: 0, Width: 60, Height: 40}},
				{PaneID: "p-right", Rect: herdr.LayoutRect{X: 60, Y: 0, Width: 60, Height: 40}},
			},
		}},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t-agent"
	s.selectedPaneID = "p-agent"
	s.sidePanel.termTabID = "t-shell"
	s.sidePanel.termPaneID = "p-left"

	s.focusNeighborSidePanelPane(1, 0)
	if s.sidePanel.termPaneID != "p-right" {
		t.Fatalf("expected right panel focus to move to p-right, got %q", s.sidePanel.termPaneID)
	}
	if s.selectedTabID != "t-agent" || s.selectedPaneID != "p-agent" {
		t.Fatalf("center selection was polluted: tab=%q pane=%q", s.selectedTabID, s.selectedPaneID)
	}
}

func TestAdvanceSidePanelPaneBeforeClose(t *testing.T) {
	s := NewShell()
	s.settings.General.TabsPlacement = "sidebar"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs: []herdr.Tab{
			{ID: "t1", ProjectID: "w1"},
			{ID: "t2", ProjectID: "w1"},
		},
		Panes: []herdr.Pane{
			{ID: "p1", TabID: "t1", ProjectID: "w1"},
			{ID: "p2", TabID: "t1", ProjectID: "w1"},
			{ID: "p3", TabID: "t2", ProjectID: "w1"},
		},
	}
	s.selectedProjectID = "w1"
	s.sidePanel.open = true
	s.sidePanel.page = sidePanelTerminal
	s.sidePanel.termTabID = "t1"
	s.sidePanel.termPaneID = "p1"

	s.advanceSidePanelPaneBeforeClose("p1")
	if s.sidePanel.termPaneID != "p2" || s.sidePanel.termTabID != "t1" {
		t.Fatalf("expected pane advance to p2 in t1, got tab=%q pane=%q", s.sidePanel.termTabID, s.sidePanel.termPaneID)
	}

	// Closing the lone pane in t2 advances tab to t1.
	s.sidePanel.termTabID = "t2"
	s.sidePanel.termPaneID = "p3"
	s.advanceSidePanelPaneBeforeClose("p3")
	if s.sidePanel.termTabID != "t1" || s.sidePanel.termPaneID != "" {
		t.Fatalf("expected tab advance to t1 when closing lone pane, got tab=%q pane=%q", s.sidePanel.termTabID, s.sidePanel.termPaneID)
	}
}

func TestCanDragPaneCardInTabBlocksLoneSinglePane(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "inst-1"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs:     []herdr.Tab{{ID: "t1", ProjectID: "w1"}},
		Panes:    []herdr.Pane{{ID: "p1", TabID: "t1", ProjectID: "w1"}},
	}
	if s.canDragPaneCardInTab("p1", "t1") {
		t.Fatal("lone single-pane tab in a single-workspace session should not be draggable")
	}
	s.projection.Tabs = append(s.projection.Tabs, herdr.Tab{ID: "t2", ProjectID: "w1"})
	if !s.canDragPaneCardInTab("p1", "t1") {
		t.Fatal("single-pane tab should become draggable once a second tab exists")
	}
}

func TestApplyProjectionClearsStaleDragAndSpringState(t *testing.T) {
	s := NewShell()
	s.draggingPaneID = "p-gone"
	s.tabSpringTab = "t-gone"
	s.sidePanel.springTab = "t-gone"

	s.applyProjection(herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs:     []herdr.Tab{{ID: "t1", ProjectID: "w1"}},
		Panes:    []herdr.Pane{{ID: "p1", TabID: "t1", ProjectID: "w1"}},
	}, false)

	if s.draggingPaneID != "" {
		t.Fatalf("expected stale draggingPaneID to be cleared, got %q", s.draggingPaneID)
	}
	if s.tabSpringTab != "" {
		t.Fatalf("expected stale tabSpringTab to be cleared, got %q", s.tabSpringTab)
	}
	if s.sidePanel.springTab != "" {
		t.Fatalf("expected stale sidePanel.springTab to be cleared, got %q", s.sidePanel.springTab)
	}
}

func TestTerminalSurfaceAtPointHitsRightPanelSplitWhileCenterIsChat(t *testing.T) {
	s := NewShell()
	area := herdr.LayoutRect{Width: 120, Height: 40}
	s.sidePanelTerminals = map[string]*terminalSurface{
		"sp-left":  {key: "sp-left", paneID: "p1", area: area, rect: herdr.LayoutRect{X: 0, Y: 0, Width: 60, Height: 40}},
		"sp-right": {key: "sp-right", paneID: "p2", area: area, rect: herdr.LayoutRect{X: 60, Y: 0, Width: 60, Height: 40}},
	}
	s.sidePanel.termCanvasBounds = ui.Rect{X: 800, Y: 60, W: 400, H: 600}

	// Left half of 400px right panel hits sp-left (using sidePanelPaneMinWidth=140).
	got, ok := s.terminalSurfaceAtPoint(850, 200, false, true)
	if !ok || got == nil || got.key != "sp-left" {
		t.Fatalf("expected sp-left hit, got ok=%v surf=%+v", ok, got)
	}
	// Right half hits sp-right.
	got, ok = s.terminalSurfaceAtPoint(1100, 200, false, true)
	if !ok || got == nil || got.key != "sp-right" {
		t.Fatalf("expected sp-right hit, got ok=%v surf=%+v", ok, got)
	}
	// Outside right panel fails closed when center is Chat.
	if _, ok := s.terminalSurfaceAtPoint(200, 200, false, true); ok {
		t.Fatal("expected fail-closed miss outside right-panel canvas when center is Chat")
	}
}

func TestOpenSidePanelTerminalFindTargetsRightPanelPane(t *testing.T) {
	s := NewShell()
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs:     []herdr.Tab{{ID: "t-sp", ProjectID: "w1"}},
		Panes:    []herdr.Pane{{ID: "p-sp", TerminalID: "term-sp", TabID: "t-sp", ProjectID: "w1"}},
	}
	s.sidePanel.termTabID = "t-sp"
	s.sidePanel.termPaneID = "p-sp"
	s.sidePanelTerminals = map[string]*terminalSurface{
		"term-sp": {key: "term-sp", paneID: "p-sp"},
	}

	s.openSidePanelTerminalFind()
	if !s.terminalFind.open || !s.terminalFind.sidePanel || s.terminalFind.paneID != "p-sp" || s.terminalFind.terminalID != "term-sp" {
		t.Fatalf("unexpected side-panel terminal find state: open=%v sidePanel=%v pane=%q term=%q",
			s.terminalFind.open, s.terminalFind.sidePanel, s.terminalFind.paneID, s.terminalFind.terminalID)
	}
	if s.terminalSurfaceByID("term-sp") == nil {
		t.Fatal("expected terminalSurfaceByID to resolve right-panel surface")
	}
	s.closeTerminalFind()
	if s.terminalFind.open || s.terminalFind.sidePanel {
		t.Fatalf("expected closeTerminalFind to clear sidePanel flag, got open=%v sidePanel=%v",
			s.terminalFind.open, s.terminalFind.sidePanel)
	}
}
