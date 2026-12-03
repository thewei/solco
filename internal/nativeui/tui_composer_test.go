package nativeui

import (
	"context"
	"math"
	"testing"

	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
)

func TestClampTUIComposerButtonY(t *testing.T) {
	if got := clampTUIComposerButtonY(0); got != float32(tuiComposerBtnDefaultY) {
		t.Fatalf("clamp(0) = %v, want %v", got, tuiComposerBtnDefaultY)
	}
	if got := clampTUIComposerButtonY(-1); got != float32(tuiComposerBtnDefaultY) {
		t.Fatalf("clamp(-1) = %v, want %v", got, tuiComposerBtnDefaultY)
	}
	if got := clampTUIComposerButtonY(math.NaN()); got != float32(tuiComposerBtnDefaultY) {
		t.Fatalf("clamp(NaN) = %v, want %v", got, tuiComposerBtnDefaultY)
	}
	if got := clampTUIComposerButtonY(0.01); got != float32(tuiComposerBtnMinY) {
		t.Fatalf("clamp(0.01) = %v, want %v", got, tuiComposerBtnMinY)
	}
	if got := clampTUIComposerButtonY(0.99); got != float32(tuiComposerBtnMaxY) {
		t.Fatalf("clamp(0.99) = %v, want %v", got, tuiComposerBtnMaxY)
	}
	if got := clampTUIComposerButtonY(0.45); got != 0.45 {
		t.Fatalf("clamp(0.45) = %v, want 0.45", got)
	}
}

func TestDetectTUIComposerRows(t *testing.T) {
	claudeScreen := "" +
		"Assistant finished editing main.go.\n" +
		"\n" +
		"────────────────────────────────────────────────────────\n" +
		"❯ Try \"refactor tests\"\n" +
		"────────────────────────────────────────────────────────\n" +
		"  ? for shortcuts                    shift+tab to cycle\n"
	if got := detectTUIComposerRows(claudeScreen, history.AgentClaudeCode); got != 5 {
		t.Fatalf("claude screen rows = %d, want 5", got)
	}

	codexBoxScreen := "" +
		"Done.\n" +
		"╭──────────────────────────────────────────────╮\n" +
		"│ › Ask Codex to do anything                   │\n" +
		"╰──────────────────────────────────────────────╯\n" +
		"  gpt-5-codex · medium"
	if got := detectTUIComposerRows(codexBoxScreen, history.AgentCodex); got != 4 {
		t.Fatalf("codex box rows = %d, want 4", got)
	}

	barePrompt := "output line\n> "
	if got := detectTUIComposerRows(barePrompt, history.AgentPi); got != 3 {
		t.Fatalf("bare prompt rows = %d, want 3 (min clamp)", got)
	}

	if got := detectTUIComposerRows("", history.AgentClaudeCode); got != 5 {
		t.Fatalf("empty claude fallback = %d, want 5", got)
	}
	if got := detectTUIComposerRows("plain output without borders", history.AgentCodex); got != 4 {
		t.Fatalf("plain codex fallback = %d, want 4", got)
	}

	// agy CLI with a Markdown horizontal rule in main output above the composer:
	// detection must stop at the composer's own top border (4 rows) and never
	// swallow the horizontal rule in main output.
	agyScreen := "" +
		"Summary section\n" +
		"────────────────────────────────────────────────────────\n" +
		"Final answer line right above composer.\n" +
		"────────────────────────────────────────────────────────\n" +
		"❯ Ask Antigravity…\n" +
		"────────────────────────────────────────────────────────\n" +
		"  READY · Gemini 3.8 Flash (Medium)"
	if got := detectTUIComposerRows(agyScreen, history.AgentAntigravity); got != 4 {
		t.Fatalf("agy screen rows = %d, want 4", got)
	}
}

func TestDetectTUIMode(t *testing.T) {
	cases := []struct {
		name        string
		screen      string
		provider    history.AgentID
		wantMode    string
		wantSandbox bool
	}{
		{"claude plan", "❯ \n  plan mode · shift+tab to cycle", history.AgentClaudeCode, "plan", false},
		{"claude accept edits", "❯ \n  accept edits on · shift+tab", history.AgentClaudeCode, "accept-edits", false},
		{"agy auto sandbox", "❯ \n  Auto mode · sandbox · Gemini 3.8 Flash", history.AgentAntigravity, "auto", true},
		{"default hint", "❯ \n  ? for shortcuts · shift+tab to cycle", history.AgentClaudeCode, "default", false},
	}
	for _, tc := range cases {
		mode, sandbox := detectTUIMode(tc.screen, tc.provider)
		if mode != tc.wantMode || sandbox != tc.wantSandbox {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tc.name, mode, sandbox, tc.wantMode, tc.wantSandbox)
		}
	}
}

func TestTUIComposerToggleAndFocusLifecycle(t *testing.T) {
	shell := NewShell()
	shell.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "proj-1"}},
		Tabs:     []herdr.Tab{{ID: "tab-1", ProjectID: "proj-1"}},
		Panes: []herdr.Pane{{
			ID:         "p1",
			TabID:      "tab-1",
			ProjectID:  "proj-1",
			TerminalID: "term-1",
			Agent:      "claude-code",
		}},
		Agents: []herdr.Agent{{
			PaneID:     "p1",
			TerminalID: "term-1",
			Kind:       "claude-code",
			Name:       "Claude Code",
			Status:     "idle",
		}},
	}
	shell.selectedProjectID = "proj-1"
	shell.selectedTabID = "tab-1"
	shell.selectedPaneID = "p1"
	shell.surface.resetToTerminal(shell.workspaceContext())
	shell.paneSurfaceMemo = map[string]WorkspaceSurfaceKind{}

	// Default hidden.
	if shell.tuiComposerOpenFor("p1") {
		t.Fatal("expected TUI composer to be hidden by default")
	}
	if shell.tuiComposerBlocksTerminalFocus("p1") {
		t.Fatal("expected terminal focus not blocked while hidden")
	}

	// Open via toggle.
	shell.toggleTUIComposer("p1")
	if !shell.tuiComposerOpenFor("p1") {
		t.Fatal("expected TUI composer open after toggle")
	}
	if !shell.tuiComposerBlocksTerminalFocus("p1") {
		t.Fatal("expected terminal AutoFocus blocked while TUI composer is open and focused")
	}
	if shell.surface.current() != WorkspaceSurfaceTerminal {
		t.Fatalf("surface = %v, want Terminal", shell.surface.current())
	}
	if len(shell.paneSurfaceMemo) != 0 {
		t.Fatalf("paneSurfaceMemo mutated by TUI composer: %v", shell.paneSurfaceMemo)
	}
	if shell.chatPaneID != "p1" {
		t.Fatalf("chatPaneID = %q, want p1", shell.chatPaneID)
	}

	// Bridge controls update height, focus, and close cleanly.
	bridge := NewChatBridge(shell)
	if err := bridge.SetTUIComposerHeight(context.Background(), 210); err != nil {
		t.Fatalf("SetTUIComposerHeight: %v", err)
	}
	if shell.tuiComposer.reportedHeight != 210 {
		t.Fatalf("reportedHeight = %v, want 210", shell.tuiComposer.reportedHeight)
	}
	if err := bridge.SetTUIComposerFocused(context.Background(), false); err != nil {
		t.Fatalf("SetTUIComposerFocused: %v", err)
	}
	if shell.tuiComposerBlocksTerminalFocus("p1") {
		t.Fatal("expected terminal AutoFocus unblocked after composer blur")
	}
	if err := bridge.CloseTUIComposer(context.Background()); err != nil {
		t.Fatalf("CloseTUIComposer: %v", err)
	}
	if shell.tuiComposerOpenFor("p1") {
		t.Fatal("expected TUI composer closed after CloseTUIComposer")
	}
	if shell.tuiComposer.reportedHeight != 0 {
		t.Fatalf("reportedHeight = %v, want 0 after close", shell.tuiComposer.reportedHeight)
	}
}
