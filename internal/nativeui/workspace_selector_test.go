package nativeui

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
)

func workspaceSelectorTestShell(t *testing.T) (*Shell, *ui.Tester) {
	t.Helper()
	s, tester := agentsSortShell(t)
	s.activeInstance = "default"
	s.projection.Projects = []herdr.Project{
		{ID: "w-core", Label: "core", CWD: "/core"},
		{ID: "w-site", Label: "site", CWD: "/site"},
		{ID: "w-docs", Label: "docs", CWD: "/docs"},
	}
	s.projection.Tabs = []herdr.Tab{
		{ID: "t-core-1", ProjectID: "w-core", Label: "Core Agent", PaneCount: 1},
		{ID: "t-core-2", ProjectID: "w-core", Label: "Core Shell", PaneCount: 2},
		{ID: "t-site-1", ProjectID: "w-site", Label: "Site Agent", PaneCount: 1},
		{ID: "t-docs-1", ProjectID: "w-docs", Label: "Docs Shell", PaneCount: 1},
	}
	s.projection.Panes = []herdr.Pane{
		{ID: "p1", ProjectID: "w-core", TabID: "t-core-1", CWD: "/core"},
		{ID: "p3", ProjectID: "w-core", TabID: "t-core-2", CWD: "/core"},
		{ID: "p4", ProjectID: "w-core", TabID: "t-core-2", CWD: "/core"},
		{ID: "p2", ProjectID: "w-site", TabID: "t-site-1", CWD: "/site"},
		{ID: "p5", ProjectID: "w-docs", TabID: "t-docs-1", CWD: "/docs"},
	}
	s.serviceIndex = sidebarServiceIndex{
		Panes: map[string]paneServiceActivity{
			"p1": {Proc: "node", Ports: []uint16{3000}},
			"p3": {Proc: "vite", Ports: []uint16{5173}},
			"p2": {Proc: "python3", Ports: []uint16{8000}},
		},
	}
	now := time.Now().UnixMilli()
	s.sidebarHistoryWorkspaces = extractHistoryWorkspaceOptions([]history.SessionSummary{
		{Meta: history.SessionMeta{Key: "codex:c1", ProjectPath: "/core", ProjectName: "core", UpdatedAt: now}},
		{Meta: history.SessionMeta{Key: "claude:h1", ProjectPath: "/legacy-api", ProjectName: "legacy-api", UpdatedAt: now - 1000}},
		{Meta: history.SessionMeta{Key: "claude:h2", ProjectPath: "/legacy-api", ProjectName: "legacy-api", UpdatedAt: now - 2000}},
		{Meta: history.SessionMeta{Key: "codex:h3", ProjectPath: "/old-web", ProjectName: "old-web", UpdatedAt: now - 5000}},
		{Meta: history.SessionMeta{Key: "codex:arch", ProjectPath: "/archived-proj", ProjectName: "archived-proj", UpdatedAt: now, Archived: true}},
	})
	return s, tester
}

// TestWorkspaceSelectorCountsAndHistoryPartition verifies per-workspace live
// Agent / Terminal / Service counts, authoritative Herdr order for open
// workspaces, and deduplicated history-only Agent workspaces listed after them.
func TestWorkspaceSelectorCountsAndHistoryPartition(t *testing.T) {
	s, _ := workspaceSelectorTestShell(t)
	opts := s.sidebarWorkspaceOptions()
	if len(opts) != 5 {
		t.Fatalf("got %d options (%+v), want 5 (3 live + 2 history-only)", len(opts), opts)
	}

	// Open workspaces preserve Herdr authoritative order.
	wantLive := []string{"w-core", "w-site", "w-docs"}
	for i, wantID := range wantLive {
		if !opts[i].Live || opts[i].ProjectID != wantID {
			t.Fatalf("opts[%d] = %+v, want live project %q", i, opts[i], wantID)
		}
	}

	// core: 1 agent (p1), 2 non-agent terminals (p3, p4), 2 services (p1, p3).
	if got := opts[0].Counts; got != (sidebarWorkspaceCounts{Agents: 1, Terminals: 2, Services: 2}) {
		t.Fatalf("core counts = %+v, want {Agents:1 Terminals:2 Services:2}", got)
	}
	// site: 1 agent (p2), 0 terminals, 1 service (p2).
	if got := opts[1].Counts; got != (sidebarWorkspaceCounts{Agents: 1, Terminals: 0, Services: 1}) {
		t.Fatalf("site counts = %+v, want {Agents:1 Terminals:0 Services:1}", got)
	}
	// docs: 0 agents, 1 terminal (p5), 0 services.
	if got := opts[2].Counts; got != (sidebarWorkspaceCounts{Agents: 0, Terminals: 1, Services: 0}) {
		t.Fatalf("docs counts = %+v, want {Agents:0 Terminals:1 Services:0}", got)
	}

	// Totals across all open workspaces.
	if totals := sidebarWorkspaceTotalCounts(opts); totals != (sidebarWorkspaceCounts{Agents: 2, Terminals: 3, Services: 3}) {
		t.Fatalf("totals = %+v, want {Agents:2 Terminals:3 Services:3}", totals)
	}

	// History-only workspaces exclude open CWDs (/core) and archived sessions,
	// sorted by latest updated timestamp descending.
	if opts[3].Live || opts[3].Key != "/legacy-api" || opts[3].SessionCount != 2 {
		t.Fatalf("opts[3] = %+v, want history-only /legacy-api with 2 sessions", opts[3])
	}
	if opts[4].Live || opts[4].Key != "/old-web" || opts[4].SessionCount != 1 {
		t.Fatalf("opts[4] = %+v, want history-only /old-web with 1 session", opts[4])
	}
}

// TestWorkspaceSelectorHistoryClickCreatesAndOpensWorkspace verifies that
// clicking a muted history-only workspace closes the popover, filters the
// sidebar to that folder, and triggers CreateProject for it.
func TestWorkspaceSelectorHistoryClickCreatesAndOpensWorkspace(t *testing.T) {
	s, tester := workspaceSelectorTestShell(t)
	var created []string
	s.onCreateWorkspace = func(cwd string) {
		created = append(created, cwd)
	}

	tester.Frame()
	if err := tester.Click("Filter Workspace"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()

	if !tester.HasText("From Agent Sessions") {
		t.Fatalf("expected 'From Agent Sessions' section in popover; texts=%q", tester.Texts())
	}
	if !tester.HasText("legacy-api") {
		t.Fatalf("expected history workspace 'legacy-api' in popover; texts=%q", tester.Texts())
	}

	if err := tester.Click("legacy-api"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()

	if s.workspaceSelectorOpen {
		t.Fatal("clicking a history workspace should close the popover")
	}
	if s.sidebarWorkspace != "/legacy-api" {
		t.Fatalf("sidebarWorkspace = %q, want /legacy-api", s.sidebarWorkspace)
	}
	if !slices.Equal(created, []string{"/legacy-api"}) {
		t.Fatalf("created workspaces = %v, want [/legacy-api]", created)
	}
}

// TestWorkspaceSelectorRowMenuRenameCloseAndReorder verifies the live
// workspace context menu: Rename opens the text dialog, Close opens the
// two-step confirm dialog, Move Up/Down trigger MoveProject with Herdr's
// insert_index contract, and boundary items are disabled.
func TestWorkspaceSelectorRowMenuRenameCloseAndReorder(t *testing.T) {
	s, tester := workspaceSelectorTestShell(t)
	type reorderEvent struct {
		from, to string
		before   bool
	}
	var reorders []reorderEvent
	s.onReorder = func(from, to treeNodeDrag, before bool) {
		reorders = append(reorders, reorderEvent{from: from.ID, to: to.ID, before: before})
	}

	tester.Frame()
	if err := tester.Click("Filter Workspace"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()

	// Middle workspace ("site") has Rename, Move Up, Move Down, Close.
	if err := tester.RightClick("site"); err != nil {
		t.Fatal(err)
	}
	menu := tester.Menu()
	for _, want := range []string{"Rename Workspace…", "Move Up", "Move Down", "Close Workspace…"} {
		if !containsText(menu, want) {
			t.Fatalf("workspace menu %q missing %q", menu, want)
		}
	}
	if err := tester.ChooseMenuItem("Move Up"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(reorders) != 1 || reorders[0] != (reorderEvent{from: "w-site", to: "w-core", before: true}) {
		t.Fatalf("Move Up reorder = %+v, want w-site before w-core", reorders)
	}

	// First workspace ("core") has Move Up disabled.
	if err := tester.RightClick("core"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Move Up"); err == nil {
		t.Fatal("Move Up should be disabled on the first workspace")
	}
	tester.CloseMenu()

	// Rename opens rename-project text dialog and closes the popover.
	if err := tester.RightClick("site"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Rename Workspace…"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.workspaceSelectorOpen {
		t.Fatal("Rename Workspace… should close the popover")
	}
	if !s.dialogOpen || s.dialogKind != "rename-project" || s.dialogTarget != "w-site" {
		t.Fatalf("rename dialog = open:%v kind:%q target:%q", s.dialogOpen, s.dialogKind, s.dialogTarget)
	}
	s.dialogOpen = false
	tester.Frame()

	// Re-open popover and trigger Close Workspace… -> opens confirm dialog.
	if err := tester.Click("Filter Workspace"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.RightClick("docs"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Close Workspace…"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if s.workspaceSelectorOpen {
		t.Fatal("Close Workspace… should close the popover")
	}
	if !s.confirmOpen || s.confirmKind != "close-project" || s.confirmTarget != "w-docs" {
		t.Fatalf("close confirm = open:%v kind:%q target:%q", s.confirmOpen, s.confirmKind, s.confirmTarget)
	}
}

// TestWorkspaceSelectorFilterDisablesReorder verifies Move Up / Move Down are
// hidden while filtering so a filtered index is never confused with Herdr order.
func TestWorkspaceSelectorFilterDisablesReorder(t *testing.T) {
	s, tester := workspaceSelectorTestShell(t)
	tester.Frame()
	if err := tester.Click("Filter Workspace"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	s.workspaceSelectorFilter = "site"
	tester.Frame()

	if err := tester.RightClick("site"); err != nil {
		t.Fatal(err)
	}
	menu := tester.Menu()
	tester.CloseMenu()
	if containsText(menu, "Move Up") || containsText(menu, "Move Down") {
		t.Fatalf("reorder items must be hidden while filtering; menu=%q", menu)
	}
	if !containsText(menu, "Rename Workspace…") || !containsText(menu, "Close Workspace…") {
		t.Fatalf("rename/close should remain available while filtering; menu=%q", menu)
	}
}
