package nativeui

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The native fill under a WebView, the page's --content tokens, the inline
// first-paint style in index.html, the native Content token under the header
// band and the window's own base colour (main.go) are one colour pair; if any
// drifts the page flashes a different shade as it loads, or a seam shows
// between the native band and the page.
func TestWebviewBackgroundMatchesPageTokens(t *testing.T) {
	m := regexp.MustCompile(`^light-dark\((#[0-9a-f]{6}), (#[0-9a-f]{6})\)$`).FindStringSubmatch(webviewBackground)
	if m == nil {
		t.Fatalf("webviewBackground %q is not light-dark(#rrggbb, #rrggbb)", webviewBackground)
	}
	light, dark := m[1], m[2]

	// The native band above the page, and the window under everything, draw the same pair.
	if got := designTokens(false).Content; got != ui.Hex(light) {
		t.Errorf("designTokens(light).Content = %v, want %s", got, light)
	}
	if got := designTokens(true).Content; got != ui.Hex(dark) {
		t.Errorf("designTokens(dark).Content = %v, want %s", got, dark)
	}
	mainGo, err := os.ReadFile("../../main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mainGo), `BackgroundColor:      "`+webviewBackground+`"`) {
		t.Errorf("main.go window BackgroundColor is not %s", webviewBackground)
	}
}
