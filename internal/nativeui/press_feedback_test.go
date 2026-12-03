package nativeui

/**
 * [INPUT]: pressFeedback、regularButton、regularPrimaryButton 与 ui.Tester 的按下/松开
 * [OUTPUT]: 守住“按住时控件微缩、松开回弹、系统减少动态效果时立即到位”和“按钮脸都经过 pressFeedback”
 * [POS]: motion.go 按压反馈的回归测试
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func pressProbe(c *ui.Context) {
	ui.Column(c).Padding(40).Children(func() {
		regularButton(c, "Probe").Label("Probe")
	})
}

func labelWidth(t *testing.T, tt *ui.Tester) float32 {
	t.Helper()
	r, ok := tt.Find("Probe")
	if !ok {
		t.Fatal("probe button not on screen")
	}
	return r.W
}

func TestPressFeedbackSinksWhilePressedAndRebounds(t *testing.T) {
	tt := ui.NewTester(pressProbe, 300, 200)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true}) // arrives at once, so the test needs no clock
	rest := labelWidth(t, tt)
	r, _ := tt.Find("Probe")
	x, y := r.X+r.W/2, r.Y+r.H/2

	tt.Press(x, y)
	tt.Frame()
	if got := labelWidth(t, tt); !(got < rest) {
		t.Fatalf("pressed label width = %v, want below rest %v", got, rest)
	}
	tt.Release(x, y)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if got := labelWidth(t, tt); got != rest {
		t.Fatalf("released label width = %v, want rest %v", got, rest)
	}
}

// TestButtonFacesPressFeedback: the faces that own button looks all go
// through pressFeedback, so no page needs (or may write) its own press motion.
func TestButtonFacesPressFeedback(t *testing.T) {
	for file, mustHave := range map[string][]string{
		"controls.go":    {"pressFeedback(ui.Button(", "pressFeedback(ui.PrimaryButton("},
		"gorex_style.go": {"pressFeedback(b)"},
	} {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range mustHave {
			if !strings.Contains(string(body), want) {
				t.Errorf("%s lacks %q", file, want)
			}
		}
	}
}
