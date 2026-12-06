package nativeui

import (
	"strings"
	"testing"

	"github.com/thewei/solco/internal/history"
)

// Bottom of real Grok Build 2.0.13 screens captured through tmux (150x30);
// the transcript rows above the input box are replaced by fixed text.
const (
	grokScreenIdle = `


  ╭────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
  │ ❯                                                                                                                                              │
  ╰────────────────────────────────────────────────────────────────────────────────────────────────────────────────────── Gemini 3.8 Flash (high) ─╯

  Shift+Tab:mode  │  Ctrl+x:shortcuts                                                                                                      [unified]

`
	grokScreenWorking = `
   ⠧ Waiting for response… 4.8s                                                                                                          4.8s [stop]

  ╭────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
  │ ❯                                                                                                                                              │
  ╰────────────────────────────────────────────────────────────────────────────────────────────────────────────────────── Gemini 3.8 Flash (high) ─╯

  Shift+Tab:mode  │  Ctrl+c:cancel  │  Ctrl+x:shortcuts                                                                                    [unified]

`
	grokScreenMultiline = `
   ⠹ Running 2 pre_tool_use hooks… 0.8s                                                                                            25s ⇣20.5k [stop]

  ╭────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
  │ ❯ line one                                                                                                                                     │
  │   line two                                                                                                                                     │
  │   line three                                                                                                                                   │
  ╰────────────────────────────────────────────────────────────────────────────────────────────────────────────────────── Gemini 3.8 Flash (high) ─╯

  Enter:queue  │  Opt+Enter:newline  │  Shift+Tab:mode  │  Ctrl+c:cancel  │  Enter Enter:send now  │  Ctrl+x:shortcuts                     [unified]

`
	grokScreenPlan = `
   ⠴ Responding… 0.2s                                                                                                              42s ⇣20.5k [stop]

  ╭────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
  │ ❯ line one                                                                                                                                     │
  │   line two                                                                                                                                     │
  │                                                                                                                                                │
  ╰─────────────────────────────────────────────────────────────────────────────────────────────────────────────── Gemini 3.8 Flash (high) · plan ─╯

  Enter:queue  │  Opt+Enter:newline  │  Shift+Tab:mode  │  Ctrl+c:cancel  │  Enter Enter:send now  │  Ctrl+x:shortcuts                     [unified]

`
	grokScreenPopup = `      /my-devtools                             SKILL
      /lark-markdown                           飞书 Markdown：查看、创建、上传、编辑和比较 Markdown 文件。当用户需要创建或编辑 Markdown
  ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ╭────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────╮
  │ ❯ line one                                                                                                                                     │
  │   line two                                                                                                                                     │
  │   /model                                                                                                                                       │
  ╰────────────────────────────────────────────────────────────────────────────────────────────────────────────────────── Gemini 3.8 Flash (high) ─╯

  Enter:queue  │  Opt+Enter:newline  │  Shift+Tab:mode  │  Ctrl+c:cancel  │  Enter Enter:send now  │  Ctrl+x:shortcuts                     [unified]

`
)

func TestGrokTUIComposerRowsFollowTheBoxBorders(t *testing.T) {
	cases := []struct {
		name   string
		screen string
		want   int
	}{
		{"idle", grokScreenIdle, 6},
		{"working", grokScreenWorking, 6},
		{"three input rows", grokScreenMultiline, 8},
		{"plan with three input rows", grokScreenPlan, 8},
		{"slash popup stays out of the box", grokScreenPopup, 8},
	}
	for _, tc := range cases {
		// A 30-row screen without the final newline: one blank row under the footer.
		if got := detectTUIComposerRows(strings.TrimSuffix(tc.screen, "\n"), history.AgentGrok); got != tc.want {
			t.Errorf("%s: rows = %d, want %d", tc.name, got, tc.want)
		}
	}
	// Terminal.Text() uses libghostty trim=true which strips Grok's trailing
	// blank row beneath the [unified] footer: preserve the full 6-row box so
	// the top border never peeks above the docked composer.
	if got := detectTUIComposerRows(strings.TrimRight(grokScreenIdle, "\n"), history.AgentGrok); got != 6 {
		t.Errorf("trimmed trailing blank: rows = %d, want 6", got)
	}
	if got := detectTUIComposerRows("", history.AgentGrok); got != grokTUIComposerRows {
		t.Errorf("empty screen falls back to %d, got %d", grokTUIComposerRows, got)
	}
}

func TestGrokTUIModeReadsTheBorderLabel(t *testing.T) {
	cases := []struct {
		name   string
		screen string
		want   string
	}{
		{"agent has no label", grokScreenIdle, ""},
		{"working agent", grokScreenWorking, ""},
		{"plan", grokScreenPlan, "plan"},
		{"popup open", grokScreenPopup, ""},
	}
	for _, tc := range cases {
		mode, sandbox := detectTUIMode(tc.screen, history.AgentGrok)
		if mode != tc.want || sandbox {
			t.Errorf("%s: got (%q, %v), want (%q, false)", tc.name, mode, sandbox, tc.want)
		}
	}
	for _, mode := range []string{"ask", "auto-review", "always-approve"} {
		screen := "  ╭────────────╮\n  │ ❯          │\n  ╰──────── Claude Sonnet 5.5 (high) · " + mode + " ─╯\n\n  Shift+Tab:mode  │  Ctrl+x:shortcuts   [unified]\n"
		if got, _ := detectTUIMode(screen, history.AgentGrok); got != mode {
			t.Errorf("mode %s: got %q", mode, got)
		}
		if _, _, ok := tuiExtraModeCapsule(mode); !ok {
			t.Errorf("mode %s has no capsule", mode)
		}
	}
}

func TestGrokTUIModeIgnoresBordersInTheTranscript(t *testing.T) {
	screen := "  ╰──── a card · plan ─╯\nrow\nrow\nrow\nrow\n  ╭────╮\n  │ ❯  │\n  ╰──── Gemini 3.8 Flash (high) ─╯\n\n  Shift+Tab:mode\n"
	if got := grokTUIMode(screen); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestGrokJoinsTheShiftTabModeCycle(t *testing.T) {
	if !tuiModeSupportsShiftTab(history.AgentGrok) {
		t.Fatal("Grok cycles modes with Shift+Tab")
	}
	if tuiIdleModeLabel(history.AgentGrok) != "Agent" || tuiIdleModeLabel(history.AgentClaudeCode) != "Default" {
		t.Fatal("idle labels")
	}
}
