package nativeui

/**
 * [INPUT]: native MyGo sidebar animation, Terminal/Changes/Files/History routes and narrow screens
 * [OUTPUT]: only the left navigation slides; no second rail competes with center
 * [POS]: WIX layout/route regression after retiring Right Panel
 * [PROTOCOL]: update header and check CLAUDE.md
 */

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
)

func slideTestShell(t *testing.T) *Shell {
	t.Helper()
	s := NewShell()
	s.sidebarTab = sidebarTabWorkspace // the tree under test is the Workspace tab
	s.activeInstance = "inst-1"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "demo", CWD: t.TempDir()}},
		Tabs:     []herdr.Tab{{ID: "t1", Label: "main", ProjectID: "w1"}},
		Panes:    []herdr.Pane{{ID: "p1", TerminalID: "term-1", TabID: "t1"}},
	}
	s.reconcileLocalSelection(s.projection)
	return s
}
func slideWithoutMotion(s *Shell) *ui.Tester {
	tt := ui.NewTester(s.View, 1200, 800)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	return tt
}
func TestSidebarSlideKeepsContentWhileAnimating(t *testing.T) {
	s := slideTestShell(t)
	tt := ui.NewTester(s.View, 1200, 800)
	if !tt.HasText("Toggle Workspace") {
		t.Fatal("no original sidebar")
	}
	s.toggleSidebar()
	tt.Frame()
	if !tt.HasText("Toggle Workspace") {
		t.Fatal("sidebar disappeared before width animation finished")
	}
}
func TestSidebarSlideUnmountsWhenSettled(t *testing.T) {
	s := slideTestShell(t)
	tt := slideWithoutMotion(s)
	s.toggleSidebar()
	tt.Frame()
	if tt.HasText("Toggle Workspace") {
		t.Fatal("collapsed rail should not build")
	}
	s.toggleSidebar()
	tt.Frame()
	if !tt.HasText("Toggle Workspace") {
		t.Fatal("expanded rail missing")
	}
}

func TestWorkspaceRouteHasNoRightRailAcrossWidths(t *testing.T) {
	s := slideTestShell(t)
	// The retired inspector never returns, whatever the window; the new right
	// panel stays shut until the user opens it (side_panel_test.go).
	tt := ui.NewTester(s.View, 960, 640)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	for _, size := range [][2]int{{700, 640}, {960, 640}, {1280, 800}, {1512, 982}} {
		tt.SetSize(size[0], size[1])
		tt.Frame()
		if tt.HasText("Show Workspace Tools") || tt.HasText("History details") || tt.HasText("Listening ports") {
			t.Fatalf("right rail returned at %dx%d: %q", size[0], size[1], tt.Texts())
		}
		// The sidebar folds itself in a narrow window (responsive.go) and is
		// back once the window is wide again.
		wantSidebar := float32(size[0]) > windowRestoreAbove || (float32(size[0]) >= windowCompactBelow && !s.sidebarCollapsed)
		if size[0] < int(windowCompactBelow) {
			wantSidebar = false
		}
		if got := tt.HasText("Filter Workspace"); got != wantSidebar {
			t.Fatalf("at %dx%d the sidebar's search row shown = %v, want %v", size[0], size[1], got, wantSidebar)
		}
	}
}

func TestNarrowWindowFoldsTheSidebarAndWideningRestoresIt(t *testing.T) {
	s := slideTestShell(t)
	tt := slideWithoutMotion(s)
	tt.SetSize(1280, 800)
	tt.Frame()
	if s.sidebarCollapsed {
		t.Fatal("a wide window starts with the sidebar open")
	}
	tt.SetSize(760, 800)
	tt.Frame()
	tt.Frame()
	if !s.sidebarCollapsed || tt.HasText("Toggle Workspace") {
		t.Fatal("a narrow window must fold the sidebar")
	}
	tt.SetSize(1280, 800)
	tt.Frame()
	tt.Frame()
	if s.sidebarCollapsed || !tt.HasText("Toggle Workspace") {
		t.Fatal("widening must restore the sidebar the window folded")
	}

	// A sidebar the user closed on a wide window stays closed.
	s.toggleSidebar()
	tt.Frame()
	tt.SetSize(760, 800)
	tt.Frame()
	tt.SetSize(1280, 800)
	tt.Frame()
	tt.Frame()
	if !s.sidebarCollapsed {
		t.Fatal("the window must not reopen a sidebar the user closed")
	}
}
