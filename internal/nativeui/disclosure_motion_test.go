package nativeui

/**
 * [INPUT]: disclosureMotion、Settings 的 Advanced 折叠条
 * [OUTPUT]: 守住“折叠区原地长出来而不是一帧跳出来”：点开后第一帧里面的行尺寸为 0，过了一个时长才到位
 * [POS]: 折叠/展开动画（motion.go 的 disclosureMotion 预设）的回归测试
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSettingsAdvancedGrowsInPlace(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.router.Replace("/settings/general")
	tester := ui.NewTester(s.View, 1200, 800)
	if err := tester.Click("Advanced"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	first, ok := tester.Find("Window opacity")
	if !ok {
		t.Fatalf("Advanced revealed nothing; texts=%q", tester.Texts())
	}
	tester.Advance(3 * disclosureMotion.Duration)
	last, _ := tester.Find("Window opacity")
	if !(first.H < last.H) || last.H == 0 {
		t.Fatalf("the opened group jumped in: first frame %vx%v, settled %vx%v", first.W, first.H, last.W, last.H)
	}
}
