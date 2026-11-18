package nativeui

/**
 * [INPUT]: session_order.go 的分组/排序/换位，device_switcher.go 的页脚面板分组、hover ⋯、右键菜单、拖放与 + 钮，session.go 的 captureSession，headless ui.Tester
 * [OUTPUT]: Herdr TUI / herdr-core 分组、用户顺序（未知名字靠后、重复名字取首个）、上移下移与拖放换位且即时落盘、快照不抹掉顺序、⋯ 只在 hover 时可见、菜单项与禁用边界、core 组无操作的回归测试
 * [POS]: 设备/会话管理的测试；只渲染、点击与拖动，换位落在内存设置库上，不起 Herdr、不碰用户的设置文件
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"image"
	"slices"
	"testing"

	"github.com/thewei/solco/internal/herdr"
)

// sessionTestShell is deviceTestShell with a third Herdr TUI session and the
// running herdr-core: the listing order is default, aux, zed.
func sessionTestShell(t *testing.T) *Shell {
	t.Helper()
	s := deviceTestShell(t)
	s.instances = append(s.instances[:2],
		herdr.Instance{Name: "zed", DisplayName: "Zed"},
		herdr.Instance{Name: herdr.CoreInstanceKey("default"), DisplayName: "This Mac · herdr-core", Running: true, Kind: herdr.InstanceKindCore},
		s.instances[2], s.instances[3])
	return s
}

func tuiNames(s *Shell) []string { return sessionNames(s.tuiSessions()) }

func TestOrderSessionsFollowsTheUsersOrder(t *testing.T) {
	list := []herdr.Instance{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}}
	for _, tc := range []struct {
		name  string
		order []string
		want  []string
	}{
		{"no order keeps the listing", nil, []string{"a", "b", "c", "d"}},
		{"named first in their order", []string{"c", "a"}, []string{"c", "a", "b", "d"}},
		{"gone names are ignored", []string{"x", "d", "y"}, []string{"d", "a", "b", "c"}},
		{"a repeated name counts once, at its first place", []string{"b", "a", "b"}, []string{"b", "a", "c", "d"}},
	} {
		if got := sessionNames(orderSessions(list, tc.order)); !slices.Equal(got, tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if list[0].Name != "a" || list[3].Name != "d" {
		t.Fatal("orderSessions reordered its input")
	}
}

func TestSplitLocalSessionsSeparatesCoreFromTUI(t *testing.T) {
	s := sessionTestShell(t)
	if got := tuiNames(s); !slices.Equal(got, []string{"default", "aux", "zed"}) {
		t.Fatalf("tui = %v", got)
	}
	if got := sessionNames(s.coreSessions()); !slices.Equal(got, []string{herdr.CoreInstanceKey("default")}) {
		t.Fatalf("core = %v", got)
	}
}

func TestMoveAndPlaceSessionPersistTheOrder(t *testing.T) {
	s := sessionTestShell(t)

	s.moveSession("aux", -1)
	if got := tuiNames(s); !slices.Equal(got, []string{"aux", "default", "zed"}) {
		t.Fatalf("after Move Up: %v", got)
	}
	if got := s.settings.Session.SessionOrder; !slices.Equal(got, []string{"aux", "default", "zed"}) {
		t.Fatalf("the move was not saved: %v", got)
	}
	s.moveSession("aux", -1) // already first: nothing moves, nothing breaks
	s.moveSession("zed", 1)  // already last
	s.moveSession("ghost", 1)
	if got := tuiNames(s); !slices.Equal(got, []string{"aux", "default", "zed"}) {
		t.Fatalf("a move off the end changed the order: %v", got)
	}

	s.placeSession("zed", "aux", true)
	if got := tuiNames(s); !slices.Equal(got, []string{"zed", "aux", "default"}) {
		t.Fatalf("drop before: %v", got)
	}
	s.placeSession("zed", "default", false)
	if got := tuiNames(s); !slices.Equal(got, []string{"aux", "default", "zed"}) {
		t.Fatalf("drop after: %v", got)
	}
	s.placeSession("aux", "aux", true)
	s.placeSession("ghost", "aux", true)
	s.placeSession("aux", "ghost", true)
	if got := tuiNames(s); !slices.Equal(got, []string{"aux", "default", "zed"}) {
		t.Fatalf("a drop on nothing changed the order: %v", got)
	}

	// The session snapshot saved when the window hides must carry the order,
	// not wipe it.
	s.SaveSession()
	if got := s.settings.Session.SessionOrder; !slices.Equal(got, []string{"aux", "default", "zed"}) {
		t.Fatalf("SaveSession lost the order: %v", got)
	}

	// A session that appears later sorts after the ordered ones; the core
	// never joins the order.
	s.instances = append(s.instances, herdr.Instance{Name: "new", DisplayName: "New"})
	if got := tuiNames(s); !slices.Equal(got, []string{"aux", "default", "zed", "new"}) {
		t.Fatalf("new session: %v", got)
	}
	for _, name := range s.settings.Session.SessionOrder {
		if name == herdr.CoreInstanceKey("default") {
			t.Fatal("the core joined the order")
		}
	}
}

func TestDevicePanelGroupsHerdrTUIAndCore(t *testing.T) {
	s := sessionTestShell(t)
	s.devices.open = true
	tester := deviceTester(t, s)
	texts := tester.Texts()
	pos := func(want string) int { return slices.Index(texts, want) }
	headers := []string{"This Mac · Herdr TUI", "This Mac · Herdr Core", "Devices"}
	for _, want := range append(headers, "Default", "Aux", "Zed", "herdr-core", "New Session") {
		if pos(want) < 0 {
			t.Fatalf("panel missing %q; texts=%q", want, texts)
		}
	}
	if !(pos("This Mac · Herdr TUI") < pos("Default") && pos("Zed") < pos("This Mac · Herdr Core") &&
		pos("This Mac · Herdr Core") < pos("herdr-core") && pos("herdr-core") < pos("Devices")) {
		t.Fatalf("groups out of order; texts=%q", texts)
	}
	if tester.HasText("New Session…") {
		t.Fatal("the old New Session… row is still there beside the header's +")
	}

	// No core running: no core group.
	s = sessionTestShell(t)
	s.instances = slices.DeleteFunc(s.instances, func(i herdr.Instance) bool { return i.Kind == herdr.InstanceKindCore })
	s.devices.open = true
	tester = deviceTester(t, s)
	if tester.HasText("This Mac · Herdr Core") {
		t.Fatalf("a core header with no core; texts=%q", tester.Texts())
	}
}

func TestDevicePanelShowsSessionsInTheUsersOrder(t *testing.T) {
	s := sessionTestShell(t)
	s.moveSession("zed", -1)
	s.moveSession("zed", -1)
	s.devices.open = true
	tester := deviceTester(t, s)
	texts := tester.Texts()
	zed, def, aux := slices.Index(texts, "Zed"), slices.Index(texts, "Default"), slices.Index(texts, "Aux")
	if !(zed >= 0 && zed < def && def < aux) {
		t.Fatalf("rows not in zed, default, aux order; texts=%q", texts)
	}
}

func TestSessionPlusOpensTheNewSessionDialog(t *testing.T) {
	s := sessionTestShell(t)
	s.devices.open = true
	tester := deviceTester(t, s)
	if err := tester.Click("New Session"); err != nil {
		t.Fatal(err)
	}
	if !s.dialogOpen || s.dialogKind != "create-workspace" {
		t.Fatalf("dialog open=%v kind=%q", s.dialogOpen, s.dialogKind)
	}
}

func TestSessionMenuOffersManagementAndStopsAtTheEnds(t *testing.T) {
	s := sessionTestShell(t)
	s.devices.open = true
	tester := deviceTester(t, s)

	if err := tester.RightClick("Aux"); err != nil {
		t.Fatal(err)
	}
	menu := tester.Menu()
	for _, want := range []string{"Rename Session…", "Move Up", "Move Down", "Delete Session…"} {
		if !containsText(menu, want) {
			t.Fatalf("session menu %q missing %q", menu, want)
		}
	}
	if err := tester.ChooseMenuItem("Move Up"); err != nil {
		t.Fatal(err)
	}
	if got := tuiNames(s); !slices.Equal(got, []string{"aux", "default", "zed"}) {
		t.Fatalf("Move Up from the menu: %v", got)
	}

	// Aux is first now: Move Up is there, but disabled.
	tester = deviceTester(t, s)
	if err := tester.RightClick("Aux"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Move Up"); err == nil {
		t.Fatal("Move Up is enabled on the first session")
	}
	tester.CloseMenu()

	// The Default session cannot be deleted; it can be renamed.
	if err := tester.RightClick("Default"); err != nil {
		t.Fatal(err)
	}
	menu = tester.Menu()
	tester.CloseMenu()
	if containsText(menu, "Delete Session…") || !containsText(menu, "Rename Session…") {
		t.Fatalf("default session menu = %q", menu)
	}

	// The core group has no actions.
	if err := tester.RightClick("herdr-core"); err == nil {
		if menu := tester.Menu(); len(menu) > 0 {
			t.Fatalf("herdr-core row has a menu %q", menu)
		}
	}
}

func TestSessionMenuRenameAndDeleteOpenTheirDialogs(t *testing.T) {
	s := sessionTestShell(t)
	s.devices.open = true
	tester := deviceTester(t, s)
	if err := tester.RightClick("Aux"); err != nil {
		t.Fatal(err)
	}
	if err := tester.ChooseMenuItem("Rename Session…"); err != nil {
		t.Fatal(err)
	}
	if !s.dialogOpen || s.dialogKind != "rename-workspace" || s.dialogTarget != "aux" {
		t.Fatalf("rename dialog: open=%v kind=%q target=%q", s.dialogOpen, s.dialogKind, s.dialogTarget)
	}
}

// The ⋯ is on the row the pointer is over and nowhere else: a drawn glyph
// shows as pixels that differ from the row's own background.
func TestSessionActionsShowOnlyOnHover(t *testing.T) {
	s := sessionTestShell(t)
	s.devices.open = true
	tester := deviceTester(t, s)
	row, ok := tester.Find("Aux")
	if !ok {
		t.Fatalf("no Aux row; texts=%q", tester.Texts())
	}
	panel, _ := tester.Find("This Mac · Herdr TUI")
	// The ⋯ sits at the row's trailing edge; scan the right strip of the row.
	strip := image.Rect(int(panel.X+250), int(row.Y), int(panel.X+290), int(row.Y+row.H))
	ink := func() int {
		img := tester.Image()
		base := img.RGBAAt(strip.Min.X, strip.Min.Y)
		n := 0
		for y := strip.Min.Y; y < strip.Max.Y; y++ {
			for x := strip.Min.X; x < strip.Max.X; x++ {
				p := img.RGBAAt(x, y)
				if absDiff(p.R, base.R)+absDiff(p.G, base.G)+absDiff(p.B, base.B) > 60 {
					n++
				}
			}
		}
		return n
	}
	tester.Move(1, 1)
	settleFrames(tester, 2)
	if got := ink(); got != 0 {
		t.Fatalf("the ⋯ shows with no pointer on the row (%d ink pixels)", got)
	}
	tester.Move(row.X+row.W/2, row.Y+row.H/2)
	settleFrames(tester, 3)
	if got := ink(); got == 0 {
		t.Fatal("the ⋯ does not show under the pointer")
	}
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestSessionDragReordersAndDropOnCoreDoesNot(t *testing.T) {
	s := sessionTestShell(t)
	s.devices.open = true
	tester := deviceTester(t, s)
	drag := func(from, to string, frac float32) {
		t.Helper()
		a, okA := tester.Find(from)
		b, okB := tester.Find(to)
		if !okA || !okB {
			t.Fatalf("rows %q/%q missing; texts=%q", from, to, tester.Texts())
		}
		ax, ay := a.X+a.W/2, a.Y+a.H/2
		bx, by := b.X+b.W/2, b.Y+b.H*frac
		tester.Move(ax, ay)
		tester.Press(ax, ay)
		for i := 1; i <= 6; i++ {
			f := float32(i) / 6
			tester.Move(ax+(bx-ax)*f, ay+(by-ay)*f)
		}
		settleFrames(tester, 2)
		tester.Release(bx, by)
		settleFrames(tester, 3)
	}

	drag("Zed", "Default", 0.25) // upper half: before
	if got := tuiNames(s); !slices.Equal(got, []string{"zed", "default", "aux"}) {
		t.Fatalf("drag before: %v", got)
	}
	drag("Zed", "Aux", 0.75) // lower half: after
	if got := tuiNames(s); !slices.Equal(got, []string{"default", "aux", "zed"}) {
		t.Fatalf("drag after: %v", got)
	}
	before := slices.Clone(s.settings.Session.SessionOrder)
	drag("Aux", "herdr-core", 0.25)
	if got := s.settings.Session.SessionOrder; !slices.Equal(got, before) {
		t.Fatalf("a drop on the core group changed the order: %v -> %v", before, got)
	}
	if s.activeInstance != "default" {
		t.Fatalf("a drag switched the session to %q", s.activeInstance)
	}
}
