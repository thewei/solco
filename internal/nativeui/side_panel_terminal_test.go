package nativeui

import (
	"testing"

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
