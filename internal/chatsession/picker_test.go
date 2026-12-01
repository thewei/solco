package chatsession

import "testing"

func TestDetectPickerWithoutFooterHintDoesNotPanic(t *testing.T) {
	// Claude Code "Switch model?" confirmation has no footer hint and ends on a non-empty line.
	screen := "Switch model?\n❯ 1. Yes, switch to Opus\n  2. No, keep current"
	got, ok := DetectPicker(screen)
	if !ok {
		t.Fatalf("expected picker to be detected")
	}
	if got.Prompt != "Switch model?" {
		t.Fatalf("Prompt = %q, want %q", got.Prompt, "Switch model?")
	}
	if got.Commit != "" {
		t.Fatalf("Commit = %q, want empty", got.Commit)
	}
	if len(got.Options) != 3 || got.Options[0] != "Yes, switch to Opus" || got.Options[1] != "No, keep current" || got.Options[2] != PickerClose {
		t.Fatalf("Options = %v", got.Options)
	}
}

func TestDetectPickerSessionOnlyFooter(t *testing.T) {
	screen := "Select model\n❯ 1. Sonnet\n  2. Opus\nEnter to set as default · s to use this session only · Esc to cancel"
	got, ok := DetectPicker(screen)
	if !ok {
		t.Fatalf("expected picker to be detected")
	}
	if got.Commit != "s" {
		t.Fatalf("Commit = %q, want %q", got.Commit, "s")
	}
}
