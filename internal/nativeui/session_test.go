package nativeui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/app"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/settings"
)

func TestPersistableRouteNormalization(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{routeWorkspace, routeWorkspace},
		// The retired Sessions page normalizes to the workspace page.
		{routeHistory, routeWorkspace},
		{routeHosts, routeHosts},
		{"/history-projects", routeWorkspace},
		{"/settings/terminal", "/settings/terminal"},
		// Context-scoped detail routes normalize to the workspace page.
		{"/history/session-42", routeWorkspace},
		{"/inspector/pane-7", routeWorkspace},
		{"/chat", routeWorkspace},
		// Routes removed from the app normalize to the workspace too, so a
		// stale persisted route never renders a Not Found page.
		{"/new-task", routeWorkspace},
		{"/status-center", routeWorkspace},
		{"/agents", routeWorkspace},
	}
	for _, tc := range cases {
		if got := persistableRoute(tc.path); got != tc.want {
			t.Fatalf("persistableRoute(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestSessionCaptureRestoreRoundTrip(t *testing.T) {
	store := settings.NewMemoryStore(settings.Default())
	first := NewShell(WithSettings(app.NewSettingsService(store)))
	first.activeInstance = "main"
	first.selectedProjectID = "proj-1"
	first.selectedTabID = "tab-1"
	first.selectedPaneID = "pane-1"
	first.projectsOpen = false
	first.agentsOpen = false
	first.servicesOpen = false
	first.pinsOpen = false
	first.assistantsOpen = false
	first.scriptPanes = map[string]string{"main/pane-1": "dev.up"}
	first.expandedProjects["proj-a"] = true
	first.expandedProjects["proj-b"] = false // cleared entries are not captured
	first.expandedTabs["tab-9"] = true
	first.sidePanel.open = true
	first.sidePanel.page = sidePanelFiles
	first.sidePanel.width = 460
	first.router.Replace(routeHosts)
	first.SaveSession()

	second := NewShell(WithSettings(app.NewSettingsService(store)))
	if second.visibleRoute != routeHosts || second.router.Path() != routeHosts {
		t.Fatalf("route not restored: visible=%q path=%q", second.visibleRoute, second.router.Path())
	}
	if second.activeInstance != "main" {
		t.Fatalf("instance hint = %q, want main", second.activeInstance)
	}
	if second.selectedProjectID != "proj-1" || second.selectedTabID != "tab-1" || second.selectedPaneID != "pane-1" {
		t.Fatalf("selection hints = %q/%q/%q", second.selectedProjectID, second.selectedTabID, second.selectedPaneID)
	}
	if second.projectsOpen || second.agentsOpen || second.servicesOpen || second.pinsOpen || second.assistantsOpen {
		t.Fatal("sidebar section visibility not restored")
	}
	if second.scriptPanes["main/pane-1"] != "dev.up" {
		t.Fatalf("script pane associations not restored: %+v", second.scriptPanes)
	}
	if !second.expandedProjects["proj-a"] || second.expandedProjects["proj-b"] || !second.expandedTabs["tab-9"] {
		t.Fatalf("tree expansion not restored: %+v %+v", second.expandedProjects, second.expandedTabs)
	}
	if !second.sidePanel.open || second.sidePanel.page != sidePanelFiles || second.sidePanel.width != 460 {
		t.Fatalf("right panel not restored: open=%v page=%q width=%v", second.sidePanel.open, second.sidePanel.page, second.sidePanel.width)
	}
}

func TestRestoreSessionKeepsFirstLaunchDefaults(t *testing.T) {
	s := NewShell()
	if s.visibleRoute != routeWorkspace || s.router.Path() != routeWorkspace {
		t.Fatalf("fresh shell route = %q/%q, want workspace", s.visibleRoute, s.router.Path())
	}
	if !s.projectsOpen || !s.agentsOpen || !s.servicesOpen || !s.pinsOpen || !s.assistantsOpen {
		t.Fatal("fresh shell sidebar sections must stay at their first-launch defaults")
	}
	if s.sidePanel.open {
		t.Fatal("fresh shell panels must stay closed")
	}
}

// TestRestoreSessionDropsRemovedRoutes pins the 2026-10-07 guard: a route
// persisted by an older build (the deleted New Task / Status Center pages)
// must not render a Not Found page at launch — restore falls back to the
// workspace.
func TestRestoreSessionDropsRemovedRoutes(t *testing.T) {
	store := settings.NewMemoryStore(settings.Default())
	store.Save(context.Background(), func() settings.Settings {
		v := settings.Default()
		v.Session = settings.SessionSettings{Route: "/status-center"}
		return v
	}())
	s := NewShell(WithSettings(app.NewSettingsService(store)))
	if s.router.Path() != routeWorkspace || s.visibleRoute != routeWorkspace {
		t.Fatalf("removed route restored as %q/%q, want the workspace", s.visibleRoute, s.router.Path())
	}
}

// TestRetiredGitAndFilesRoutesAreNotRestored pins 2026-11-08 (G5): a session
// saved while the Files page was open stores "/files", and a launch must not
// land on a page that no longer exists — it opens the workspace.
func TestRetiredGitAndFilesRoutesAreNotRestored(t *testing.T) {
	for _, route := range []string{"/files", "/changes"} {
		store := settings.NewMemoryStore(settings.Default())
		store.Save(context.Background(), func() settings.Settings {
			v := settings.Default()
			v.Session = settings.SessionSettings{Route: route}
			return v
		}())
		s := NewShell(WithSettings(app.NewSettingsService(store)))
		if s.router.Path() != routeWorkspace || s.visibleRoute != routeWorkspace {
			t.Fatalf("%s restored as %q/%q, want the workspace", route, s.visibleRoute, s.router.Path())
		}
		if got := persistableRoute(route); got != routeWorkspace {
			t.Fatalf("persistableRoute(%s) = %q, want the workspace", route, got)
		}
	}
}

// A launch that restores an inner page sets visibleRoute itself, so no route
// change ever titled the window: Mission Control and ⌘Tab read "Solco"
// over an inner page (found on the real device, 2026-10-14). The title now
// follows the route from the first frame, and is only handed over when it
// changes.
func TestRestoredRouteTitlesTheNativeWindow(t *testing.T) {
	store := settings.NewMemoryStore(settings.Default())
	store.Save(context.Background(), func() settings.Settings {
		v := settings.Default()
		v.Session = settings.SessionSettings{Route: routeHosts}
		return v
	}())
	s := NewShell(WithSettings(app.NewSettingsService(store)))
	var titles []string
	s.setWindowTitle = func(title string) { titles = append(titles, title) }

	tester := ui.NewTester(s.View, 1100, 760)
	tester.Frame()
	if len(titles) != 1 || titles[0] != "Solco — Hosts" {
		t.Fatalf("titles after the first frame = %q, want [Solco — Hosts]", titles)
	}
	tester.Frame()
	if len(titles) != 1 {
		t.Fatalf("an unchanged route re-titled the window: %q", titles)
	}
	s.router.Replace("/settings/general")
	tester.Frame()
	s.router.Replace(routeWorkspace)
	tester.Frame()
	if want := []string{"Solco — Hosts", "Solco — Settings", "Solco"}; len(titles) != 3 || titles[1] != want[1] || titles[2] != want[2] {
		t.Fatalf("titles = %q, want %q (the workspace keeps the bare app name)", titles, want)
	}
}

func TestRestoreSessionClampsPanelWidth(t *testing.T) {
	for _, tc := range []struct {
		stored int
		want   float32
	}{
		{9999, sidePanelStoredMax},
		{10, sidePanelMinWidth},
		{460, 460},
	} {
		store := settings.NewMemoryStore(settings.Default())
		store.Save(context.Background(), func() settings.Settings {
			v := settings.Default()
			v.Session = settings.SessionSettings{
				Instance:       "main",
				SidePanelOpen:  true,
				SidePanelWidth: tc.stored,
			}
			return v
		}())
		s := NewShell(WithSettings(app.NewSettingsService(store)))
		if s.sidePanel.width != tc.want {
			t.Fatalf("restored width %d = %v, want %v", tc.stored, s.sidePanel.width, tc.want)
		}
	}
}

// TestRestoreSessionIgnoresRetiredRightPanelKeys: the retired 0.10 panel
// stored right_panel_* keys; a session written by that build must not open
// the new right panel by itself — the panel opens only by the user's hand.
func TestRestoreSessionIgnoresRetiredRightPanelKeys(t *testing.T) {
	var session settings.SessionSettings
	legacy := `{"instance":"main","right_panel_open":true,"right_panel_surface":"files","right_panel_width":460}`
	if err := json.Unmarshal([]byte(legacy), &session); err != nil {
		t.Fatal(err)
	}
	store := settings.NewMemoryStore(settings.Default())
	store.Save(context.Background(), func() settings.Settings {
		v := settings.Default()
		v.Session = session
		return v
	}())
	s := NewShell(WithSettings(app.NewSettingsService(store)))
	if s.sidePanel.open || s.sidePanel.page != "" || s.sidePanel.width != 0 {
		t.Fatalf("a retired panel session opened the new panel: %+v", s.sidePanel)
	}
}

// TestSidePanelSessionKeysRoundTripThroughJSON pins the wire names the next
// launch reads back, including an unknown page, which means "no choice yet".
func TestSidePanelSessionKeysRoundTripThroughJSON(t *testing.T) {
	in := settings.SessionSettings{SidePanelOpen: true, SidePanelPage: "changes", SidePanelWidth: 420}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"side_panel_open":true`, `"side_panel_page":"changes"`, `"side_panel_width":420`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("session JSON %s lacks %s", raw, key)
		}
	}
	if got := parseSidePanelPage("nonsense"); got != "" {
		t.Fatalf("an unknown page parsed as %q, want none", got)
	}
}

func TestPreferredInstanceName(t *testing.T) {
	instances := []herdr.Instance{
		{Name: "aux"},
		{Name: "main", Default: true},
	}
	cases := []struct {
		name string
		hint string
		want string
	}{
		{"listed hint wins", "aux", "aux"},
		{"stale hint falls back to default", "gone", "main"},
		{"empty hint picks default", "", "main"},
	}
	for _, tc := range cases {
		if got := preferredInstanceName(instances, tc.hint); got != tc.want {
			t.Fatalf("%s: preferredInstanceName(%q) = %q, want %q", tc.name, tc.hint, got, tc.want)
		}
	}
	if got := preferredInstanceName(instances[:1], "gone"); got != "aux" {
		t.Fatalf("no-default fallback = %q, want aux", got)
	}
	if got := preferredInstanceName(nil, "main"); got != "" {
		t.Fatalf("empty instance list = %q, want empty", got)
	}
}

// A running herdr-core is the default runtime: an empty or stale hint opens it
// ahead of the Herdr TUI's default, while a hint naming a Herdr session still
// wins (the user chose it).
func TestPreferredInstanceNamePrefersARunningCore(t *testing.T) {
	core := herdr.Instance{Name: "core/default", Kind: herdr.InstanceKindCore, Running: true}
	instances := []herdr.Instance{{Name: "aux"}, {Name: "main", Default: true}, core}
	if got := preferredInstanceName(instances, ""); got != core.Name {
		t.Fatalf("empty hint = %q, want the core", got)
	}
	if got := preferredInstanceName(instances, "gone"); got != core.Name {
		t.Fatalf("stale hint = %q, want the core", got)
	}
	if got := preferredInstanceName(instances, "aux"); got != "aux" {
		t.Fatalf("a listed hint = %q, want aux", got)
	}
	if got := preferredInstanceName(instances, "main"); got != core.Name {
		t.Fatalf("the Herdr default as a saved hint = %q, want the core: it was never a choice", got)
	}
	if got := preferredInstanceName(instances[:2], "main"); got != "main" {
		t.Fatalf("without a core the hint stands = %q", got)
	}
	if got := preferredInstanceName(instances[:2], ""); got != "main" {
		t.Fatalf("no core running = %q, want the Herdr default", got)
	}
}

// Startup always opens this Mac: a saved device is never the launch instance,
// whether the session hint names it or Herdr lists it first.
func TestPreferredInstanceNameSkipsDevices(t *testing.T) {
	device := herdr.Instance{Name: herdr.MachineInstanceKey("0123456789abcdef0123456789abcdef"), DisplayName: "Build box", Machine: &herdr.Machine{ID: "0123456789abcdef0123456789abcdef", Label: "Build box", Enabled: true}}
	instances := []herdr.Instance{device, {Name: "aux"}, {Name: "main", Default: true}}
	if got := preferredInstanceName(instances, device.Name); got != "main" {
		t.Fatalf("device hint = %q, want the local default main", got)
	}
	if got := preferredInstanceName(instances, ""); got != "main" {
		t.Fatalf("empty hint = %q, want the local default main", got)
	}
	if got := preferredInstanceName([]herdr.Instance{device, {Name: "aux"}}, ""); got != "aux" {
		t.Fatalf("no local default = %q, want the first local instance aux", got)
	}
	if got := preferredInstanceName([]herdr.Instance{device}, device.Name); got != "" {
		t.Fatalf("devices only = %q, want empty: startup never dials a device", got)
	}
}
