package nativeui

/**
 * [INPUT]: 依赖真实 HistoryService/Catalog 夹具、官方 MyGo headless Tester 与 History 页面状态
 * [OUTPUT]: 验证 Sessions 的 Agent 标签（含数量）、有界计数文案、行指标列与悬停占位、工具栏的 Trash 开关出现规则与窄窗换行
 * [POS]: Sessions 页版式回归（参照 magpie 会话历史模块），不依赖真实 Agent 或用户终端
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/sessiontrash"
)

// newMultiAgentHistoryShell seeds a real catalog with three Providers: two Pi
// sessions (one with a token total), one Codex and one Claude Code session.
func newMultiAgentHistoryShell(t *testing.T) *Shell {
	t.Helper()
	catalog := history.NewCatalog()
	updated := time.Date(2025, 3, 4, 9, 0, 0, 0, time.Local).UnixMilli()
	tokens := int64(507_000)
	for i, seed := range []struct {
		agent  history.AgentID
		id     string
		title  string
		tokens *int64
	}{
		{history.AgentPi, "p1", "Tighten sidebar spacing", &tokens},
		{history.AgentPi, "p2", "Rename the settings groups", nil},
		{history.AgentCodex, "c1", "Fix the flaky terminal test", nil},
		{history.AgentClaudeCode, "k1", "Review the release notes", nil},
	} {
		meta := history.SessionMeta{
			Key: string(seed.agent) + ":" + seed.id, ID: seed.id, Agent: seed.agent, Title: seed.title,
			ProjectPath: "/work/alpha", ProjectName: "alpha", FilePath: "/nowhere/" + seed.id,
			UpdatedAt: updated - int64(i)*1000, MessageCount: 6, TokensUsed: seed.tokens,
		}
		catalog.Put(meta, meta.UpdatedAt, "")
	}
	return NewShell(WithHistory(history.NewHistoryService(catalog, nil)))
}

// TestHistoryAgentTabsCarryCounts pins Provider filtering inside the Sessions
// sidebar's Filter & Sort menu: "All Agents" plus each catalog Provider with
// its count, active filter chip dismissal, and scoping the list.
func TestHistoryAgentTabsCarryCounts(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeHistory)
	tester := ui.NewTester(shell.View, 1200, 800)
	tester.Frame() // the first frame requests the list; this one renders it
	for provider, want := range map[history.AgentID]int{history.AgentPi: 2, history.AgentCodex: 1, history.AgentClaudeCode: 1} {
		if got := shell.historyTabCount(provider); got != want {
			t.Fatalf("%s count = %d, want %d", provider, got, want)
		}
	}
	if err := tester.Click("Filter and sort sessions"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	menu := tester.Menu()
	for _, want := range []string{"All Agents (4)", "Pi (2)", "Codex (1)", "Claude Code (1)"} {
		if !containsText(menu, want) {
			t.Fatalf("Filter & Sort menu %q missing %q", menu, want)
		}
	}
	if err := tester.ChooseMenuItem("Pi (2)"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if shell.hist.provider != string(history.AgentPi) {
		t.Fatalf("Pi menu item left provider = %q", shell.hist.provider)
	}
	if !tester.HasText("Tighten sidebar spacing") || tester.HasText("Fix the flaky terminal test") {
		t.Fatalf("Pi filter list is not scoped to Pi; texts=%q", tester.Texts())
	}
	if err := tester.Click("Pi ×"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if shell.hist.provider != "" || !tester.HasText("Fix the flaky terminal test") {
		t.Fatalf("clearing chip did not restore list; provider=%q texts=%q", shell.hist.provider, tester.Texts())
	}
}

// TestHistoryRowShowsTokenTotalAndFacts pins the Agent-spec closed sidebar row:
// concise title + project subtitle without dumping token bloat into the rail.
func TestHistoryRowShowsTokenTotalAndFacts(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeHistory)
	tester := ui.NewTester(shell.View, 1200, 800)
	tester.Frame()
	if !tester.HasText("Tighten sidebar spacing") || !tester.HasText("alpha") {
		t.Fatalf("sidebar row title/project missing; texts=%q", tester.Texts())
	}
	if tester.HasText("507000 tokens") {
		t.Fatalf("token total leaked into the sidebar row; texts=%q", tester.Texts())
	}
}

// TestHistoryRowHoverKeepsColumnsInPlace pins the Agent-spec trailing slot on
// hover: the more-actions menu button appears without shifting the row title.
func TestHistoryRowHoverKeepsColumnsInPlace(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeHistory)
	tester := ui.NewTester(shell.View, 1200, 800)
	tester.Frame()
	title, ok := tester.Find("Tighten sidebar spacing")
	if !ok {
		t.Fatalf("row title missing; texts=%q", tester.Texts())
	}
	pre, _ := tester.Find("More actions for Tighten sidebar spacing")
	if pre.W != 0 {
		t.Fatalf("the row action menu should keep zero width before hover, got %.0fx%.0f", pre.W, pre.H)
	}
	tester.Move(title.X+title.W/2, title.Y+title.H/2)
	tester.Advance(2 * motionColor)
	tester.Frame()
	more, ok := tester.Find("More actions for Tighten sidebar spacing")
	if !ok {
		t.Fatalf("hovered row has no more-actions trigger; texts=%q", tester.Texts())
	}
	if more.W != gorexRowBtn || more.H != gorexRowBtn {
		t.Fatalf("⋯ is %.0fx%.0f, want %dx%d", more.W, more.H, gorexRowBtn, gorexRowBtn)
	}
	after, ok := tester.Find("Tighten sidebar spacing")
	if !ok || after.Y != title.Y {
		t.Fatalf("hover shifted row Y from %.1f to %.1f (found=%v)", title.Y, after.Y, ok)
	}
}

// TestSessionDetailHeaderActionsAreAPulldown pins the detail's menu trigger,
// which is the title bar's Actions pull-down (the page draws no header of
// its own): a labeled icon + chevron (never a bare "…") whose menu is the
// session's action list without the list-only "Open".
func TestSessionDetailHeaderActionsAreAPulldown(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeHistory)
	tester := ui.NewTester(shell.View, 1200, 800)
	tester.Frame() // loads the list the detail header reads its meta from
	tester.Frame()
	shell.router.Replace(routeHistory + "/pi:p2")
	for i := 0; i < 12; i++ { // let the page transition settle
		tester.Frame()
		time.Sleep(30 * time.Millisecond)
	}
	if tester.HasText("…") {
		t.Fatalf("detail header still shows a bare ellipsis: %q", tester.Texts())
	}
	if err := tester.Click("Actions"); err != nil {
		t.Fatalf("detail header has no actions pull-down: %v; texts=%q", err, tester.Texts())
	}
	tester.Frame()
	menu := tester.Menu()
	for _, want := range []string{"Copy Resume Command", "Copy Session ID", "Export as Markdown…"} {
		if !containsText(menu, want) {
			t.Fatalf("detail actions %q missing %q", menu, want)
		}
	}
	if containsText(menu, "Open") {
		t.Fatalf("\"Open\" is a list-only action: %q", menu)
	}
	tester.CloseMenu()
}

// TestHistoryCountCaptionIsHonestWhenBounded pins that a list cut at the
// query limit says "Latest N" instead of implying a catalog total.
func TestHistoryCountCaptionIsHonestWhenBounded(t *testing.T) {
	shell := NewShell()
	shell.hist.service = newFakeHistoryView()
	shell.hist.loaded = true
	for i := 0; i < HistoryListLimit; i++ {
		shell.hist.sessions = append(shell.hist.sessions, summaryTitled(fmt.Sprintf("codex:%03d", i), fmt.Sprintf("Session %03d", i)))
	}
	shell.router.Replace(routeHistory)
	tester := ui.NewTester(shell.View, 1200, 800)
	if !tester.HasText(fmt.Sprintf("Latest %d sessions", HistoryListLimit)) {
		t.Fatalf("bounded list must say Latest %d; texts=%q", HistoryListLimit, tester.Texts())
	}
	shell.hist.sessions = shell.hist.sessions[:3]
	tester = ui.NewTester(shell.View, 1200, 800)
	if !tester.HasText("3 sessions") || tester.HasText("Latest 3") {
		t.Fatalf("short list must show its plain count; texts=%q", tester.Texts())
	}
}

// TestHistoryToolbarWrapsInNarrowWindow pins that the control strip folds
// onto a second line instead of squeezing the search field away: at the
// narrowest window every control stays inside the content width.
func TestHistoryToolbarWrapsInNarrowWindow(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	shell.router.Replace(routeHistory)
	shell.hist.trash = &fakeTrash{items: []sessiontrash.Item{trashItemFixture("1700000000000-aaaaaaaa", "Old one")}}
	const width = 720
	tester := ui.NewTester(shell.View, width, 600)
	tester.Frame()
	tester.Frame() // the first frame requests the Trash list; this one lays it out
	if _, ok := tester.Find("Show Sidebar"); ok {
		_ = tester.Click("Show Sidebar")
		tester.Advance(time.Second)
		tester.Frame()
	}
	for _, label := range []string{"Filter sessions", "Filter and sort sessions", "Select sessions", "Trash", "Refresh sessions"} {
		rect, ok := tester.Find(label)
		if !ok {
			t.Fatalf("%q missing at %d wide; texts=%q", label, width, tester.Texts())
		}
		if rect.X+rect.W > width {
			t.Fatalf("%q overflows the window: %+v", label, rect)
		}
	}
}

// TestHistoryToolbarKeepsOutControlsWithNothingToAct pins the one rule behind
// the Agent tabs (one Agent needs no switch), carried to the other toggles:
// Trash appears once something is in it, and stays while its view is open.
func TestHistoryToolbarKeepsOutControlsWithNothingToAct(t *testing.T) {
	shell := newMultiAgentHistoryShell(t)
	fake := &fakeTrash{}
	shell.hist.trash = fake
	shell.router.Replace(routeHistory)
	tester := ui.NewTester(shell.View, 1200, 800)
	tester.Frame()
	if _, ok := tester.Find("Trash"); ok {
		t.Fatalf("Trash shows with nothing in it; texts=%q", tester.Texts())
	}

	fake.items = []sessiontrash.Item{trashItemFixture("1700000000000-aaaaaaaa", "Old one")}
	shell.requestTrashList()
	tester.Frame()
	if _, ok := tester.Find("Trash"); !ok {
		t.Fatalf("Trash missing once something is in it; texts=%q", tester.Texts())
	}

	if err := tester.Click("Trash"); err != nil {
		t.Fatal(err)
	}
	fake.items = nil
	shell.requestTrashList()
	tester.Frame()
	if _, ok := tester.Find("Trash"); !shell.hist.showTrash || !ok {
		t.Fatalf("the open Trash view lost its way back; texts=%q", tester.Texts())
	}
	if !tester.HasText("Trash is empty") {
		t.Fatalf("an empty Trash must say so; texts=%q", tester.Texts())
	}
}

// TestHistoryEmptyListWhileScanningReadsAsLoading pins the cold-start gap:
// the catalog is rebuilt in memory on every launch, so an empty list during
// that scan means "still reading", never "No sessions yet".
func TestHistoryEmptyListWhileScanningReadsAsLoading(t *testing.T) {
	shell := NewShell(WithHistory(history.NewHistoryService(history.NewCatalog(), nil)))
	shell.router.Replace(routeHistory)
	shell.hist.scanning = true
	tester := ui.NewTester(shell.View, 1200, 800)
	tester.Frame()
	tester.Frame()
	if tester.HasText("No sessions yet") || !tester.HasText("Loading sessions…") {
		t.Fatalf("an empty list mid-scan must read as loading; texts=%q", tester.Texts())
	}

	shell.hist.scanning = false
	shell.hist.loaded = false
	tester.Frame()
	tester.Frame()
	if !tester.HasText("No sessions yet") {
		t.Fatalf("a finished scan with nothing found must say so; texts=%q", tester.Texts())
	}
}
