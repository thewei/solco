package nativeui

/**
 * [INPUT]: paneFrames/panesStacked、splitHeaderTestShell 的左右分屏夹具、ui.Tester 的窗口缩放
 * [OUTPUT]: 守住“Compact 画布把分屏堆成单列（按阅读顺序）、宽画布沿用 Herdr 的左右布局、文件拖放命中跟着堆叠走”
 * [POS]: Terminal 窄窗口响应式（responsive.go 的 surfaceClass）的回归测试
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"testing"

	"github.com/thewei/solco/internal/herdr"
)

func twoSurfaces() []*terminalSurface {
	area := herdr.LayoutRect{Width: 120, Height: 40}
	// Deliberately out of reading order: a map walk gives no order at all.
	return []*terminalSurface{
		{key: "t2", area: area, rect: herdr.LayoutRect{X: 60, Width: 60, Height: 40}},
		{key: "t1", area: area, rect: herdr.LayoutRect{Width: 60, Height: 40}},
	}
}

func TestPaneFramesFollowHerdrWhenWide(t *testing.T) {
	frames := paneFrames(twoSurfaces(), 1000)
	for _, f := range frames {
		if f.width != 50 || f.height != 100 {
			t.Fatalf("%s frame = %vx%v%%, want Herdr's 50x100", f.surface.key, f.width, f.height)
		}
	}
}

func TestPaneFramesStackWhenCompact(t *testing.T) {
	frames := paneFrames(twoSurfaces(), surfaceCompactBelow-1)
	if len(frames) != 2 || frames[0].surface.key != "t1" || frames[1].surface.key != "t2" {
		t.Fatalf("stack order = %+v, want t1 above t2 (reading order)", frames)
	}
	for i, f := range frames {
		if f.left != 0 || f.width != 100 || f.height != 50 || f.top != float32(i)*50 {
			t.Fatalf("frame %d = %+v, want a full-width half-height row", i, f)
		}
	}
}

func TestOnePaneNeverStacks(t *testing.T) {
	if panesStacked(1, 100) {
		t.Fatal("a single pane has nothing to stack")
	}
	if panesStacked(2, 0) {
		t.Fatal("width 0 (first frame) must not flash a stack")
	}
}

func TestTerminalAtPointFollowsTheStack(t *testing.T) {
	shell, tt := splitHeaderTestShell(t)
	tt.SetSize(520, 800) // the canvas is below surfaceCompactBelow
	tt.Frame()
	tt.Frame()
	b := shell.terminalCanvasBounds
	if b.W >= surfaceCompactBelow {
		t.Fatalf("fixture: canvas %v wide is not compact", b.W)
	}
	if key, ok := shell.terminalAtPoint(b.X+b.W/2, b.Y+b.H*0.25); !ok || key != "t1" {
		t.Fatalf("upper half hit = %q %v, want t1", key, ok)
	}
	if key, ok := shell.terminalAtPoint(b.X+b.W/2, b.Y+b.H*0.75); !ok || key != "t2" {
		t.Fatalf("lower half hit = %q %v, want t2", key, ok)
	}
}
