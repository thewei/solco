package nativeui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

/**
 * [INPUT]: 依赖 ds_components.go 的 iconAction / iconCountPrimary 与 ui.Tester 无障碍树
 * [OUTPUT]: 对外提供图标按钮回归：图标按钮的无障碍名就是它的 tooltip 文案、点击生效、尺寸是紧凑档；源码里不再出现用符号字符冒充图标的文字按钮
 * [POS]: 2026-12-03 桌面端文字按钮改图标按钮：图标没有文字，名字与说明必须随它一起走，否则读屏与 hover 都是空的
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

func TestIconActionIsNamedByItsTooltipAndClicks(t *testing.T) {
	var copied, pushed int
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Padding(10).Gap(10).Children(func() {
			if iconAction(c, iconCopy, "Copy Diagnostics").Clicked() {
				copied++
			}
			if iconCountPrimary(c, iconArrowUp, 3, "Push 3 commits", false).Clicked() {
				pushed++
			}
		})
	}, 240, 60)
	settleFrames(tester, 3)

	for _, name := range []string{"Copy Diagnostics", "Push 3 commits"} {
		if !hasButton(tester, name) {
			t.Fatalf("no button named %q; texts=%q", name, tester.Texts())
		}
	}
	if !tester.HasText("3") {
		t.Fatalf("the count is not drawn; texts=%q", tester.Texts())
	}
	if r, ok := tester.Find("Copy Diagnostics"); ok && (r.W != Controls().CompactHeight || r.H != Controls().CompactHeight) {
		t.Fatalf("icon action is %.0fx%.0f, want the compact %.0f square", r.W, r.H, Controls().CompactHeight)
	}
	if err := tester.Click("Copy Diagnostics"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Push 3 commits"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 2)
	if copied != 1 || pushed != 1 {
		t.Fatalf("clicks reached copy=%d push=%d, want 1 and 1", copied, pushed)
	}
}

// A pressed copy action remembers it was pressed (it draws a check for a
// second), and only its own key: a neighbour's glyph stays a Copy.
func TestCopyActionConfirmsInPlace(t *testing.T) {
	s := &Shell{}
	var clicks int
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Padding(10).Gap(10).Children(func() {
			if s.copyAction(c, "a", "Copy A") {
				clicks++
			}
			s.copyAction(c, "b", "Copy B")
		})
	}, 160, 60)
	settleFrames(tester, 3)
	if s.iconDone.key != "" {
		t.Fatalf("nothing was pressed yet, but %q is marked done", s.iconDone.key)
	}
	if err := tester.Click("Copy A"); err != nil {
		t.Fatal(err)
	}
	settleFrames(tester, 2)
	if clicks != 1 || s.iconDone.key != "a" || !s.iconDone.until.After(time.Now()) {
		t.Fatalf("clicks=%d done=%+v, want one press confirmed for key a", clicks, s.iconDone)
	}
}

// While its work is under way the count button is a spinner and a press does nothing.
func TestIconCountPrimaryIsInertWhileBusy(t *testing.T) {
	var pressed int
	tester := ui.NewTester(func(c *ui.Context) {
		if iconCountPrimary(c, iconArrowUp, 2, "Push 2 commits", true).Clicked() {
			pressed++
		}
	}, 120, 40)
	settleFrames(tester, 3)
	_ = tester.Click("Push 2 commits")
	settleFrames(tester, 2)
	if pressed != 0 {
		t.Fatalf("a busy count button fired %d times", pressed)
	}
}

// A button labelled with a symbol character is a picture pretending to be
// text: it has no tooltip and reads as nonsense to a screen reader. Draw the
// glyph with iconAction instead.
func TestNoButtonIsLabelledWithASymbolCharacter(t *testing.T) {
	pattern := regexp.MustCompile(`(?:regularButton|compactButton|regularPrimaryButton|compactPrimaryButton)\(c, "[‹›▶✦＋✕✗↑↓←→]`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if pattern.MatchString(line) {
				t.Errorf("%s:%d draws a symbol character as a button label; use iconAction with a tooltip: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
