package herdr

import (
	"slices"
	"testing"
)

func TestWithUTF8LocaleFillsAnEmptyEnvironment(t *testing.T) {
	got := WithUTF8Locale([]string{"PATH=/usr/bin", "LANG=", "LC_ALL= "})
	if !slices.Contains(got, "LANG=en_US.UTF-8") {
		t.Fatalf("a Dock launch has no locale: want LANG appended, got %v", got)
	}
}

func TestWithUTF8LocaleKeepsTheUsersChoice(t *testing.T) {
	for _, env := range [][]string{
		{"LANG=zh_CN.UTF-8"},
		{"LC_ALL=ja_JP.UTF-8"},
		{"LC_CTYPE=C.UTF-8"},
		{"LANG=C"}, // a deliberate non-UTF-8 choice is not ours to override
	} {
		if got := WithUTF8Locale(env); !slices.Equal(got, env) {
			t.Fatalf("%v changed to %v", env, got)
		}
	}
}

// The server's environment becomes every pane shell's.
func TestRuntimeEnvGivesPaneShellsALocale(t *testing.T) {
	t.Setenv("LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")
	if !slices.Contains(runtimeEnv(""), "LANG=en_US.UTF-8") {
		t.Fatalf("herdr server would start without a locale: %v", runtimeEnv(""))
	}
}
