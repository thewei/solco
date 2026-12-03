package herdr

import (
	"slices"
	"testing"
)

func TestWithoutColorSuppressionDropsTheLaunchingShellsSwitches(t *testing.T) {
	in := []string{"PATH=/usr/bin", "NO_COLOR=1", "FORCE_COLOR=0", "CLICOLOR=0", "CLICOLOR_FORCE=1", "TERM=dumb", "LANG=en_US.UTF-8"}
	want := []string{"PATH=/usr/bin", "LANG=en_US.UTF-8"}
	if got := WithoutColorSuppression(in); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestWithoutColorSuppressionKeepsARealTerm(t *testing.T) {
	in := []string{"TERM=xterm-256color", "COLORTERM=truecolor", "BROKEN"}
	if got := WithoutColorSuppression(in); !slices.Equal(got, in) {
		t.Fatalf("a real TERM and COLORTERM are not ours to touch: got %v", got)
	}
}

// The server's environment becomes every pane's: the app must not hand on
// what an agent's shell exported (2026-12-03, w8A:pA was black and white).
func TestRuntimeEnvDoesNotPassColorSwitchesToPanes(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "0")
	t.Setenv("TERM", "dumb")
	for _, kv := range runtimeEnv("") {
		switch kv {
		case "NO_COLOR=1", "FORCE_COLOR=0", "TERM=dumb":
			t.Fatalf("runtimeEnv passed %q on to the herdr server", kv)
		}
	}
}
