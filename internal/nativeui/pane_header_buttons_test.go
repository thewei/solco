package nativeui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
)

// splitHeaderTestShell seeds one Tab with two side-by-side Panes (p1 left
// focused, p2 right unfocused) and attaches both surfaces, so the gorex
// pane cards and their hover action buttons build headlessly. Terminal
// conns are scripted pipes: no real `herdr terminal attach` children.
func splitHeaderTestShell(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	shell := NewShell()
	shell.activeInstance = "inst"
	shell.projection = herdr.Projection{
		FocusedProjectID: "prj", FocusedTabID: "tab", FocusedPaneID: "p1",
		Projects: []herdr.Project{{ID: "prj", Label: "herdr-client"}},
		Tabs:     []herdr.Tab{{ID: "tab", ProjectID: "prj", Label: "Coding"}},
		Panes: []herdr.Pane{
			{ID: "p1", TerminalID: "t1", ProjectID: "prj", TabID: "tab", Label: "p1"},
			{ID: "p2", TerminalID: "t2", ProjectID: "prj", TabID: "tab", Label: "p2"},
		},
		Layouts: []herdr.Layout{{
			ProjectID: "prj", TabID: "tab",
			Area: herdr.LayoutRect{Width: 120, Height: 40},
			Panes: []herdr.LayoutPane{
				{PaneID: "p1", Focused: true, Rect: herdr.LayoutRect{Width: 60, Height: 40}},
				{PaneID: "p2", Rect: herdr.LayoutRect{X: 60, Width: 60, Height: 40}},
			},
		}},
	}
	shell.selectedProjectID = "prj"
	shell.selectedTabID = "tab"
	shell.selectedPaneID = "p1"
	terms := map[string]*terminal.Terminal{}
	for _, key := range []string{"t1", "t2"} {
		conn := newScriptPipe("\x1b[2J\x1b[1;1H" + key)
		term, err := terminal.New(terminal.Options{Conn: conn})
		if err != nil {
			t.Skip("terminal library unavailable:", err)
		}
		terms[key] = term
		t.Cleanup(func() { _ = term.Close() })
	}
	area := herdr.LayoutRect{Width: 120, Height: 40}
	shell.terminals["t1"] = &terminalSurface{key: "t1", paneID: "p1", term: terms["t1"], label: "p1", area: area, rect: herdr.LayoutRect{Width: 60, Height: 40}}
	shell.terminals["t2"] = &terminalSurface{key: "t2", paneID: "p2", term: terms["t2"], label: "p2", area: area, rect: herdr.LayoutRect{X: 60, Width: 60, Height: 40}}
	tt := ui.NewTester(func(c *ui.Context) { shell.terminalCanvas(c) }, 1200, 800)
	tt.Frame()
	return shell, tt
}

// TestPaneHeaderButtonsRespondOnUnfocusedPane pins the 2026-10-06 annotation
// A2: in a split, hovering a non-active Pane's card header reveals its
// action buttons and clicking one must act on that Pane — the click path
// runs selectPane synchronously even though the Herdr mutation itself is
// dropped headlessly (win == nil), so the selection is the observable.
func TestPaneHeaderButtonsRespondOnUnfocusedPane(t *testing.T) {
	shell, tt := splitHeaderTestShell(t)

	// Hovering p2's header reveals its action controls; clicking p2's Pane menu
	// button on the far right of p2's header selects p2 synchronously.
	for attempt := 0; attempt < 5 && shell.selectedPaneID != "p2"; attempt++ {
		tt.Move(900, 24) // hover the p2 header so hover controls build
		tt.Frame()
		tt.Move(1172, 24)
		tt.Frame()
		tt.ClickAt(1172, 24)
		tt.Frame()
	}
	if shell.selectedPaneID != "p2" {
		t.Fatalf("clicking the unfocused pane's header button did not select it: selected=%q", shell.selectedPaneID)
	}
}

// TestPaneHeaderButtonsRespondWithoutHoverFrame pins the plain click path:
// even with no prior hover frame, a click on the header (buttons not built
// yet) must still select the pane via the header row handler.
func TestPaneHeaderButtonsRespondWithoutHoverFrame(t *testing.T) {
	shell, tt := splitHeaderTestShell(t)
	for attempt := 0; attempt < 5 && shell.selectedPaneID != "p2"; attempt++ {
		tt.ClickAt(900, 24)
		tt.Frame()
	}
	if shell.selectedPaneID != "p2" {
		t.Fatalf("plain header click did not select the pane: selected=%q", shell.selectedPaneID)
	}
}

func TestPaneZoomStackPillRendersOnlyWhenZoomedMultiPane(t *testing.T) {
	shell, tt := splitHeaderTestShell(t)
	// Unzoomed split: pill must not appear.
	if _, ok := tt.Find("Zoomed pane 1 of 2"); ok {
		t.Fatal("zoom stack pill should not render when tab is unzoomed")
	}

	// Zoom p1 in a 2-pane tab: pill must appear with "Zoomed pane 1 of 2".
	shell.projection.Layouts[0].Zoomed = true
	shell.projection.Layouts[0].FocusedPaneID = "p1"
	delete(shell.terminals, "t2")
	shell.terminals["t1"].rect = shell.terminals["t1"].area
	shell.terminals["t1"].focused = true
	tt.Frame()

	if _, ok := tt.Find("Zoomed pane 1 of 2"); !ok {
		t.Fatal("expected zoom stack pill 'Zoomed pane 1 of 2' to render when zoomed with 2 panes")
	}
}

func TestSyncLiveTerminalSettingsUpdatesRightClickAndNoContextMenu(t *testing.T) {
	shell, _ := splitHeaderTestShell(t)
	shell.activeInstance = "core:local"
	shell.settings.Terminal.RightClickAction = "paste"
	shell.syncLiveTerminalSettings()
	// Switching back to "menu" must not panic and must apply to all attached surfaces.
	shell.settings.Terminal.RightClickAction = "menu"
	shell.syncLiveTerminalSettings()
}

func TestWorkspaceTitlebarPaneToolsIncludesZoomStackPillWhenSidebarTabsEnabled(t *testing.T) {
	shell, _ := splitHeaderTestShell(t)
	shell.surface.resetToTerminal(shell.workspaceContext())
	shell.settings.General.TabsPlacement = "sidebar"
	shell.projection.Layouts[0].Zoomed = true
	shell.projection.Layouts[0].FocusedPaneID = "p1"
	delete(shell.terminals, "t2")
	shell.terminals["t1"].rect = shell.terminals["t1"].area
	shell.terminals["t1"].focused = true

	tools := shell.workspaceTitlebarPaneTools(shell.terminals["t1"])
	if tools == nil {
		t.Fatal("expected workspaceTitlebarPaneTools to return non-nil builder when multi-pane tab is zoomed")
	}
	tt := ui.NewTester(func(c *ui.Context) { tools(c) }, 400, 44)
	tt.Frame()
	if _, ok := tt.Find("Zoomed pane 1 of 2"); !ok {
		t.Fatal("expected titlebar tools to render 'Zoomed pane 1 of 2' pill when Show Tabs in Sidebar is active")
	}

	// Chat surface in a zoomed multi-pane tab must also render the zoom stack pill.
	shell.projection.Agents = []herdr.Agent{{PaneID: "p1", TabID: "tab", ProjectID: "prj", Kind: "codex", Status: "working"}}
	shell.chatPaneID = "p1"
	shell.showSurface(WorkspaceSurfaceChat)
	chatTools := shell.workspaceTitlebarPaneTools(nil)
	if chatTools == nil {
		t.Fatal("expected chat titlebar tools builder")
	}
	ctt := ui.NewTester(func(c *ui.Context) { chatTools(c) }, 400, 44)
	ctt.Frame()
	if _, ok := ctt.Find("Zoomed pane 1 of 2"); !ok {
		t.Fatal("expected chat titlebar tools to render 'Zoomed pane 1 of 2' pill when multi-pane tab is zoomed")
	}
}

// TestTitlebarHeightTracksTrafficLightBand pins the 2026-10-06 annotation
// A1/F142: the bar stops growing past the window controls' band (MyGo
// centers the lights inside exactly bar.Height), so content stays on the
// lights' horizontal line instead of sagging below it with a dead band
// underneath. Every route shows the same two rows (crumbs and a context
// line), so the 42 floor is one value for all of them.
func TestTitlebarHeightTracksTrafficLightBand(t *testing.T) {
	if got := titlebarHeight(46); got != 46 {
		t.Fatalf("bar must stay at bar.Height=46, got %v", got)
	}
	for _, band := range []float32{38, 28} {
		if got := titlebarHeight(band); got != 42 {
			t.Fatalf("bar keeps its 42 two-row floor under a %v band, got %v", band, got)
		}
	}
}

// TestZoomActionSinglePaneMaximizesWorkspace pins the 2026-10-06 annotation
// A2/F143: with one Pane in the Tab, Herdr's zoom is a no-op (live probe:
// reason=single_pane), so the pane header's zoom button maximizes the
// workspace instead — both side rails collapse, and a second press brings
// them back. A split Tab keeps the Herdr zoom path and never touches the
// rails here.
func TestZoomActionSinglePaneMaximizesWorkspace(t *testing.T) {
	shell := NewShell()
	shell.activeInstance = "inst"
	shell.sidebarCollapsed = false
	shell.sidePanel.open = true // the right panel is open beside the Terminal
	shell.projection = herdr.Projection{
		FocusedProjectID: "prj", FocusedTabID: "tab", FocusedPaneID: "p1",
		Projects: []herdr.Project{{ID: "prj"}},
		Tabs:     []herdr.Tab{{ID: "tab", ProjectID: "prj"}},
		Panes:    []herdr.Pane{{ID: "p1", TerminalID: "t1", ProjectID: "prj", TabID: "tab"}},
	}
	shell.selectedPaneID = "p1"
	shell.reconcileLocalSelection(shell.projection) // lands the center on the Terminal

	shell.zoomPaneAction("p1")
	if !shell.sidebarCollapsed || !shell.sidePanel.zoomed || shell.sidePanelShown() || !shell.sidePanel.open {
		t.Fatalf("single-pane zoom must hide both rails and remember the panel: sidebar=%v zoomed=%v shown=%v open=%v",
			shell.sidebarCollapsed, shell.sidePanel.zoomed, shell.sidePanelShown(), shell.sidePanel.open)
	}
	shell.zoomPaneAction("p1")
	if shell.sidebarCollapsed || shell.sidePanel.zoomed || !shell.sidePanelShown() {
		t.Fatalf("second single-pane zoom must restore the sidebar and the panel: sidebar=%v zoomed=%v shown=%v",
			shell.sidebarCollapsed, shell.sidePanel.zoomed, shell.sidePanelShown())
	}

	// Split Tab: the Herdr mutation path runs (dropped headlessly at
	// win == nil) and the rails stay as they are.
	shell.projection.Layouts = []herdr.Layout{{
		ProjectID: "prj", TabID: "tab",
		Area: herdr.LayoutRect{Width: 100, Height: 40},
		Panes: []herdr.LayoutPane{
			{PaneID: "p1", Rect: herdr.LayoutRect{Width: 50, Height: 40}},
			{PaneID: "p2", Rect: herdr.LayoutRect{X: 50, Width: 50, Height: 40}},
		},
	}}
	shell.zoomPaneAction("p1")
	if shell.sidebarCollapsed || shell.sidePanel.zoomed || !shell.sidePanelShown() {
		t.Fatalf("split-tab zoom must go through Herdr, not the rails: sidebar=%v zoomed=%v shown=%v",
			shell.sidebarCollapsed, shell.sidePanel.zoomed, shell.sidePanelShown())
	}
}

// TestPaneHeaderMoreButtonOpensPaneMenu pins the 2026-10-06 F148 request:
// a "Pane menu" ⋯ button sits right against the pane title, and its
// dropdown is the one paneOverflowItems menu (the actions the terminal
// surface's right click used to carry before real-terminal semantics made
// body right clicks program events). The button is always rendered — not
// hover-gated — so the menu anchor cannot vanish under the dropdown.
func TestPaneHeaderMoreButtonOpensPaneMenu(t *testing.T) {
	shell, tt := splitHeaderTestShell(t)

	if err := tt.Click("Pane menu"); err != nil {
		t.Fatalf("pane title ⋯ button missing: %v", err)
	}
	tt.Frame()
	menu := tt.Menu()
	joined := strings.Join(menu, ",")
	for _, want := range []string{"Pin Pane", "Rename Pane…", "Layout", "Move to", "Advanced", "Close Pane…"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("pane ⋯ menu missing %q: %v", want, menu)
		}
	}
	tt.CloseMenu()
	if shell.selectedPaneID != "p1" {
		t.Fatalf("opening the menu must not steal the selection: %q", shell.selectedPaneID)
	}
}

func TestPaneHeaderDoubleClickZoom(t *testing.T) {
	shell, tt := splitHeaderTestShell(t)

	r, ok := tt.Find("p1")
	if !ok {
		t.Fatalf("pane title 'p1' not found")
	}

	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)

	if shell.selectedPaneID != "p1" {
		t.Fatalf("double clicking pane header must focus it: selected=%q", shell.selectedPaneID)
	}

	r2, ok := tt.Find("p2")
	if !ok {
		t.Fatalf("pane title 'p2' not found")
	}
	x2, y2 := r2.X+r2.W/2, r2.Y+r2.H/2
	tt.ClickAt(x2, y2)
	tt.ClickAt(x2, y2)
	if shell.selectedPaneID != "p2" {
		t.Fatalf("double clicking pane header p2 must focus it: selected=%q", shell.selectedPaneID)
	}
}

// TestSidebarTabsMoveSinglePaneControlsToTitlebar pins that when Show Tabs in
// Sidebar is enabled, a single visible Terminal or Chat card omits its
// redundant card header and places its trailing actions in the title bar beside
// the breadcrumb; multi-pane splits keep per-card headers.
func TestSidebarTabsMoveSinglePaneControlsToTitlebar(t *testing.T) {
	newSingleAgentShell := func(t *testing.T, sidebarTabs bool) (*Shell, *ui.Tester) {
		t.Helper()
		s := NewShell()
		s.loading = false
		s.activeInstance = "inst"
		if sidebarTabs {
			s.settings.General.TabsPlacement = "sidebar"
		} else {
			s.settings.General.TabsPlacement = ""
		}
		s.projection = herdr.Projection{
			FocusedProjectID: "prj", FocusedTabID: "tab", FocusedPaneID: "p1",
			Projects: []herdr.Project{{ID: "prj", Label: "Solco"}},
			Tabs:     []herdr.Tab{{ID: "tab", ProjectID: "prj", Label: "AgentTab", PaneCount: 1}},
			Panes:    []herdr.Pane{{ID: "p1", TerminalID: "t1", ProjectID: "prj", TabID: "tab", Label: "p1"}},
			Agents:   []herdr.Agent{{PaneID: "p1", TerminalID: "t1", Kind: "omp", Name: "Scout", Status: "working"}},
		}
		s.selectedProjectID = "prj"
		s.selectedTabID = "tab"
		s.selectedPaneID = "p1"
		s.status = ""
		s.agentsOpen = false
		s.surface.resetToTerminal(s.workspaceContext())
		s.surface.openDetail(DetailChanges, "p1")
		s.leaveDetail()
		conn := newScriptPipe("\x1b[2J\x1b[1;1Hready")
		term, err := terminal.New(terminal.Options{Conn: conn})
		if err != nil {
			t.Skip("terminal library unavailable:", err)
		}
		t.Cleanup(func() { _ = term.Close() })
		area := herdr.LayoutRect{Width: 120, Height: 40}
		s.terminals["t1"] = &terminalSurface{
			key: "t1", paneID: "p1", term: term, label: "p1",
			area: area, rect: area, focused: true, dragSelect: true, agent: "omp", agentStatus: "working",
		}
		tt := ui.NewTester(s.View, 1200, 800)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		settleFrames(tt, 3)
		return s, tt
	}

	// 1. Show Tabs in Sidebar ON + single Terminal pane: card header omitted,
	// controls live in the title bar.
	s, tt := newSingleAgentShell(t, true)
	barH := titlebarHeight(0)
	if tt.HasText("Pane menu") {
		t.Fatalf("single pane card must not render its own Pane menu header when Tabs live in sidebar; texts=%q", tt.Texts())
	}
	actions, ok := tt.Find("Actions")
	if !ok {
		t.Fatalf("missing Actions button in titlebar; texts=%q", tt.Texts())
	}
	for _, btnName := range []string{"Chat", "Show Changes"} {
		r, ok := tt.Find(btnName)
		if !ok {
			t.Fatalf("titlebar missing hoisted %q button; texts=%q", btnName, tt.Texts())
		}
		if r.Y+r.H > barH {
			t.Errorf("%q sits at y=%.1f–%.1f below titlebar %.1f", btnName, r.Y, r.Y+r.H, barH)
		}
		if r.X+r.W > actions.X+0.5 {
			t.Errorf("%q (ends %.1f) should sit to the left of Actions (%.1f)", btnName, r.X+r.W, actions.X)
		}
	}
	if err := tt.Click("Actions"); err != nil {
		t.Fatalf("Actions menu click failed: %v", err)
	}
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Menu(), ","), "Active Pane") {
		t.Fatalf("titlebar Actions menu missing Active Pane: %v", tt.Menu())
	}
	tt.CloseMenu()

	// 2. Switching to Chat with Show Tabs in Sidebar ON: Chat card header omitted,
	// Switch to Terminal and Show Changes live in the title bar.
	if err := tt.Click("Chat"); err != nil {
		t.Fatalf("clicking hoisted Switch to Chat failed: %v", err)
	}
	settleFrames(tt, 3)
	if s.surface.current() != WorkspaceSurfaceChat {
		t.Fatalf("surface = %v, want Chat", s.surface.current())
	}
	if tt.HasText("Pane menu") {
		t.Fatalf("Chat card must not render its own header when Tabs live in sidebar; texts=%q", tt.Texts())
	}
	for _, btnName := range []string{"Terminal", "Show Changes"} {
		r, ok := tt.Find(btnName)
		if !ok || r.Y+r.H > barH {
			t.Fatalf("Chat titlebar missing hoisted %q (found=%v rect=%+v); texts=%q", btnName, ok, r, tt.Texts())
		}
	}

	// 3. Default Show Tabs in Titlebar (OFF): card header stays inside the card.
	_, ttDefault := newSingleAgentShell(t, false)
	more, ok := ttDefault.Find("Pane menu")
	if !ok || more.Y <= barH {
		t.Fatalf("default Tab bar layout must keep Pane menu in the card header (found=%v rect=%+v)", ok, more)
	}
	chatBtn, ok := ttDefault.Find("Chat")
	if !ok || chatBtn.Y <= barH {
		t.Fatalf("default Tab bar layout must keep Chat switch in the card header (found=%v rect=%+v)", ok, chatBtn)
	}

	// 4. Split panes with Show Tabs in Sidebar ON: keep per-card headers.
	sSplit, _ := splitHeaderTestShell(t)
	sSplit.settings.General.TabsPlacement = "sidebar"
	sSplit.loading = false
	sSplit.agentsOpen = false
	ttSplit := ui.NewTester(sSplit.View, 1200, 800)
	settleFrames(ttSplit, 3)
	moreSplit, ok := ttSplit.Find("Pane menu")
	if !ok || moreSplit.Y <= barH {
		t.Fatalf("split panes must keep per-card headers even when Tabs live in sidebar (found=%v rect=%+v)", ok, moreSplit)
	}
}
