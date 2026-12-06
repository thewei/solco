package nativeui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/settings"
)

/**
 * [INPUT]: 依赖 nativeui 的 tipped/tipKeys/tipColors 与 shortcutBinding.keycaps、Shell.sidebarToggle/surfaceToggle, mygo/ui 的 Tester 无头渲染（Move/Advance 驱动悬停、Image 像素量边）, go/parser 源码扫描
 * [OUTPUT]: 对外提供 tooltip 合约回归：主题卡片面（Surface 填充随深浅色、圆角、内边距 6×12）、键帽芯片尺寸与右内边距、禁用元素不出 tip、全应用只经 tipped 出 tooltip（源码扫描）、键帽拼写与"有效绑定"文案（改绑后提示不说谎）
 * [POS]: 2026-10-29 Phase 2 tooltip 单一外观的守卫测试；新增 tooltip 时由源码扫描拦下绕过 tipped 的写法
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// The nova numbers the tests hold the face to, written out here rather than
// read from tooltip.go so that changing a constant there fails a test:
// a Kbd chip is h-5 (20) high.
const novaKbdHeight = 20

// tipWindow is a window holding one anchor box at at, tipped with text; the
// pointer then rests on the anchor until its tooltip shows.
func tipWindow(t *testing.T, dark bool, w, h int, at ui.Rect, text string, opts ...tipOption) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func(c *ui.Context) {
		anchor := ui.Box(c).Absolute().Left(at.X).Top(at.Y).Size(at.W, at.H).Role(ui.RoleButton).Label("anchor")
		tipped(c, anchor, text, opts...)
	}, w, h)
	tt.SetDark(dark)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	settleFrames(tt, 2)
	tt.Move(at.X+at.W/2, at.Y+at.H/2)
	tt.Frame()
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	return tt
}

// tipEdges measures a tooltip's box from the text inside it: walking out
// of the text along its middle line and along a column near its left end,
// while the pixels still wear the tip's fill. The box is in pixels, its Max
// the first pixel outside.
func tipEdges(t *testing.T, tt *ui.Tester, text ui.Rect) (box image.Rectangle, fill [4]uint8) {
	t.Helper()
	ym, xc := int(text.Y+text.H/2), int(text.X)+3
	fill = pixelAt(tt, int(text.X)-2, ym)
	walk := func(x, y, dx, dy int) int {
		for steps := 0; steps < 200; steps++ {
			if rgbDiff(pixelAt(tt, x+dx*steps, y+dy*steps), fill) > 8 {
				return steps
			}
		}
		t.Fatalf("a tooltip edge was not found from (%d,%d) toward (%d,%d)", x, y, dx, dy)
		return 0
	}
	left := walk(int(text.X)-1, ym, -1, 0)
	right := walk(int(text.X+text.W)+1, ym, 1, 0)
	up := walk(xc, int(text.Y)-1, 0, -1)
	down := walk(xc, int(text.Y+text.H)+1, 0, 1)
	box = image.Rect(int(text.X)-1-left, int(text.Y)-1-up, int(text.X+text.W)+1+right, int(text.Y+text.H)+1+down)
	return box, fill
}

// cornerInsets measures a box's top-left corner from the pixel box of its
// edge: for each of the first rows below the top edge, how many pixels in
// from the left edge the fill is mostly there.
func cornerInsets(tt *ui.Tester, box image.Rectangle, fill [4]uint8, rows int) []int {
	insets := make([]int, rows)
	for row := range insets {
		for insets[row] < 30 && rgbDiff(pixelAt(tt, box.Min.X+insets[row], box.Min.Y+row), fill) > 40 {
			insets[row]++
		}
	}
	return insets
}

// plainBoxInsets is cornerInsets of a single box of the tooltip's fill and
// the given radius, standing where the tooltip's own box does.
func plainBoxInsets(dark bool, rect ui.Rect, radius float32, box image.Rectangle, rows int) []int {
	ref := ui.NewTester(func(c *ui.Context) {
		fill, _ := tipColors(c.Theme())
		ui.Box(c).Absolute().Left(rect.X).Top(rect.Y).Size(rect.W, rect.H).Radius(radius).Background(fill)
	}, 600, 400)
	ref.SetDark(dark)
	settleFrames(ref, 2)
	return cornerInsets(ref, box, pixelAt(ref, int(rect.X+rect.W/2), int(rect.Y+rect.H/2)), rows)
}

// TestTooltipWearsTheThemeCard pins the shared face: the theme's own Surface
// fill (so light and dark differ), 6×12 padding, rounded corners — the card
// of 2026-11-02, not the inverted nova tip.
func TestTooltipWearsTheThemeCard(t *testing.T) {
	sp := Spacing()
	fills := map[bool][4]uint8{}
	for _, dark := range []bool{false, true} {
		at := ui.Rect{X: 200, Y: 200, W: 60, H: 28}
		tt := tipWindow(t, dark, 600, 400, at, "Open the thing")
		text, ok := tt.Find("Open the thing")
		if !ok {
			t.Fatalf("dark=%v: no tooltip after the pointer rested; texts=%q", dark, tt.Texts())
		}
		box, fill := tipEdges(t, tt, text)
		fills[dark] = fill
		if got := float32(int(text.X) - box.Min.X); got < sp.L-1 || got > sp.L+2 {
			t.Errorf("dark=%v: left padding %.0f, want %.0f", dark, got, sp.L)
		}
		if got := float32(box.Max.X - int(text.X+text.W)); got < sp.L-1 || got > sp.L+2 {
			t.Errorf("dark=%v: right padding %.0f, want %.0f", dark, got, sp.L)
		}
		if got := float32(int(text.Y) - box.Min.Y); got < sp.S-1 || got > sp.S+2 {
			t.Errorf("dark=%v: top padding %.0f, want %.0f", dark, got, sp.S)
		}
		if got := float32(box.Max.Y - int(text.Y+text.H)); got < sp.S-1 || got > sp.S+2 {
			t.Errorf("dark=%v: bottom padding %.0f, want %.0f", dark, got, sp.S)
		}
		theme := ui.LightTheme()
		if dark {
			theme = ui.DarkTheme()
		}
		surface, _ := tipColors(theme)
		want := [4]uint8{surface.R, surface.G, surface.B, 255}
		if d := rgbDiff(fill, want); d > 6 {
			t.Errorf("dark=%v: the card's fill %v is not the theme's Surface %v (diff %d)", dark, fill, want, d)
		}
		// Rounded: the corner pixel is not the fill.
		if d := rgbDiff(pixelAt(tt, box.Min.X, box.Min.Y), fill); d < 8 {
			t.Errorf("dark=%v: the card's corner is square", dark)
		}
	}
	if rgbDiff(fills[false], fills[true]) < 40 {
		t.Errorf("light and dark cards look alike: %v vs %v", fills[false], fills[true])
	}
}

// TestTooltipKeycapsAreChips pins the shortcut hint: each key a chip 20
// high and at least 20 wide on a quiet wash of the text color, the tip's
// right padding shrunk to 6 beside it, as shadcn's Kbd in a tooltip.
func TestTooltipKeycapsAreChips(t *testing.T) {
	sp := Spacing()
	for _, dark := range []bool{false, true} {
		at := ui.Rect{X: 200, Y: 200, W: 60, H: 28}
		tt := tipWindow(t, dark, 600, 400, at, "Hide Sidebar", tipKeys([]string{"⌘", "B"}))
		text, ok := tt.Find("Hide Sidebar")
		if !ok {
			t.Fatalf("dark=%v: no tooltip", dark)
		}
		cmd, okCmd := tt.Find("⌘")
		key, okKey := tt.Find("B")
		if !okCmd || !okKey {
			t.Fatalf("dark=%v: keycaps missing (⌘=%v B=%v); texts=%q", dark, okCmd, okKey, tt.Texts())
		}
		fill := pixelAt(tt, int(text.X)-2, int(text.Y+text.H/2))
		chip := pixelAt(tt, int(cmd.X)-2, int(cmd.Y+cmd.H/2))
		if d := rgbDiff(chip, fill); d < 6 {
			t.Errorf("dark=%v: the keycap wears no wash on the tip's fill (diff %d)", dark, d)
		}
		// Height: out of the glyph's box, up and down the glyph's column,
		// while the pixels are the chip's.
		xc := int(cmd.X + cmd.W/2)
		up, down := 1, 0
		for up < 40 && rgbDiff(pixelAt(tt, xc, int(cmd.Y)-up), chip) <= 4 {
			up++
		}
		for down < 40 && rgbDiff(pixelAt(tt, xc, int(cmd.Y+cmd.H)+down), chip) <= 4 {
			down++
		}
		if height := int(cmd.H) + (up - 1) + down; height < novaKbdHeight-1 || height > novaKbdHeight+1 {
			t.Errorf("dark=%v: a keycap is %d high, want %d", dark, height, novaKbdHeight)
		}
		// The last chip ends 6 from the tip's right edge (has-kbd:pr-1.5).
		ym := int(key.Y + key.H/2)
		right := int(key.X + key.W)
		for rgbDiff(pixelAt(tt, right+1, ym), chip) <= 4 {
			right++
		}
		edge := right + 1
		for rgbDiff(pixelAt(tt, edge, ym), fill) <= 8 {
			edge++
		}
		if pad := float32(edge - right - 1); pad < sp.S-1 || pad > sp.S+1 {
			t.Errorf("dark=%v: %.0f between the last keycap and the tip's edge, want %.0f", dark, pad, sp.S)
		}
	}
}

// TestDisabledAnchorShowsItsTooltip keeps MyGo's rule through tipped: since
// v0.11 a disabled element shows its tip under the pointer, to tell why it is
// disabled (as AppKit's and GTK's do), while it takes no click and no focus.
func TestDisabledAnchorShowsItsTooltip(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		anchor := ui.ButtonBase(c).Absolute().Left(200).Top(200).Size(60, 28).Label("off").Disabled(true)
		tipped(c, anchor, "Shown anyway")
	}, 600, 400)
	settleFrames(tt, 2)
	tt.Move(230, 214)
	tt.Frame()
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Shown anyway") {
		t.Fatalf("a disabled anchor shows no tooltip; texts %q", tt.Texts())
	}
}

// TestTooltipsHaveOneFace is the source guard: no production file asks MyGo
// for a tooltip itself — Element.Tooltip and ui.TooltipBase are called from
// tooltip.go alone, so no tip can wear another radius, padding or shadow.
func TestTooltipsHaveOneFace(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || file == "tooltip.go" {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			// Calls only: a treeRowSpec's Tooltip field is data, not MyGo's.
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Tooltip" || sel.Sel.Name == "TooltipBase") {
				t.Errorf("%s calls %s itself; go through tipped (tooltip.go)", fset.Position(sel.Pos()), sel.Sel.Name)
			}
			return true
		})
	}
}

// TestShortcutKeycaps pins how a binding is spelled as keycaps: modifiers in
// the macOS order (⌃⌥⇧⌘), then the key.
func TestShortcutKeycaps(t *testing.T) {
	for _, tc := range []struct {
		spec string
		want string
	}{
		{"Cmd+K", "⌘ K"},
		{"Cmd+Comma", "⌘ ,"},
		{"Cmd+[", "⌘ ["},
		{"Cmd+]", "⌘ ]"},
		{"Cmd+Shift+C", "⇧ ⌘ C"},
		{"Shift+Cmd+C", "⇧ ⌘ C"},
		{"Ctrl+Alt+Shift+Cmd+B", "⌃ ⌥ ⇧ ⌘ B"},
		{"Cmd+Enter", "⌘ ↩"},
		{"Cmd+Left", "⌘ ←"},
		{"Cmd+F5", "⌘ F5"},
		{"Cmd+7", "⌘ 7"},
	} {
		binding, ok := parseShortcut(tc.spec)
		if !ok {
			t.Fatalf("%q does not parse", tc.spec)
		}
		if got := strings.Join(binding.keycaps(), " "); got != tc.want {
			t.Errorf("keycaps(%q) = %q, want %q", tc.spec, got, tc.want)
		}
	}
}

// hoverTip rests the pointer on the element showing label until its tooltip
// shows.
func hoverTip(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no element %q; texts=%q", label, tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
}

// TestTitlebarTooltipsNameTheEffectiveShortcuts pins the 2026-10-29 rule that
// a shortcut shown in a tooltip is the binding that really fires: Back and
// Forward follow the configured route shortcuts, the sidebar toggle its
// fixed binding. Rebinding Back changes its keycaps.
func TestTitlebarTooltipsNameTheEffectiveShortcuts(t *testing.T) {
	s := NewShell()
	tt := ui.NewTester(s.View, 1200, 800)
	settleFrames(tt, 3)
	hoverTip(t, tt, "Hide Sidebar")
	if texts := tt.Texts(); countTextExact(texts, "⌘") != 1 || countTextExact(texts, "B") != 1 {
		t.Errorf("sidebar toggle tooltip does not read Hide Sidebar ⌘ B; texts=%q", texts)
	}
	tt.Move(1100, 700)
	settleHover(tt)

	hoverTip(t, tt, "Back")
	if texts := tt.Texts(); countTextExact(texts, "⌘") != 1 || countTextExact(texts, "[") != 1 {
		t.Errorf("Back tooltip does not read ⌘ [ with the default binding; texts=%q", texts)
	}
	tt.Move(1100, 700)
	settleHover(tt)

	s.settings.Shortcuts = settings.ShortcutSettings{Back: "Cmd+Shift+Left"}
	settleFrames(tt, 2)
	hoverTip(t, tt, "Back")
	if texts := tt.Texts(); countTextExact(texts, "[") != 0 || countTextExact(texts, "⇧") != 1 || countTextExact(texts, "←") != 1 {
		t.Errorf("after rebinding Back to ⇧⌘←, its tooltip reads %q", texts)
	}
}

// TestChatSwitchTooltipNamesItsFixedShortcut pins ⇧⌘C on the Chat switch.
func TestChatSwitchTooltipNamesItsFixedShortcut(t *testing.T) {
	s := NewShell()
	tt := ui.NewTester(func(c *ui.Context) {
		k := gorexColorsOf(c.Theme().Dark)
		ui.Row(c).Absolute().Left(300).Top(300).Children(func() {
			s.surfaceToggle(c, k, WorkspaceSurfaceTerminal, "")
		})
	}, 800, 600)
	settleFrames(tt, 3)
	hoverTip(t, tt, "Chat")
	texts := tt.Texts()
	if !tt.HasText("Switch to Chat") || countTextExact(texts, "⇧") != 1 || countTextExact(texts, "⌘") != 1 || countTextExact(texts, "C") != 1 {
		t.Errorf("Chat switch tooltip reads %q, want Switch to Chat with ⇧ ⌘ C", texts)
	}
}
