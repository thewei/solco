package nativeui

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/settings"
)

func TestAttachEnvSetsUTF8LocaleAndDeduplicatesTerm(t *testing.T) {
	// Finder launch: no LANG / LC_ALL / LC_CTYPE, stale TERM.
	env := attachEnv([]string{"PATH=/usr/bin", "TERM=dumb", "COLORTERM=256"})
	has := func(want string) bool {
		for _, kv := range env {
			if kv == want {
				return true
			}
		}
		return false
	}
	if !has("TERM=xterm-256color") || !has("COLORTERM=truecolor") {
		t.Fatalf("missing pinned TERM/COLORTERM: %v", env)
	}
	if !has("LANG=en_US.UTF-8") {
		t.Fatalf("expected LANG=en_US.UTF-8 fallback when locale unset: %v", env)
	}
	termCount := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "TERM=") {
			termCount++
		}
	}
	if termCount != 1 {
		t.Fatalf("TERM appeared %d times, want 1: %v", termCount, env)
	}

	// Explicit LC_CTYPE must not be overridden with an extra LANG.
	env2 := attachEnv([]string{"LC_CTYPE=ja_JP.UTF-8"})
	for _, kv := range env2 {
		if strings.HasPrefix(kv, "LANG=") {
			t.Fatalf("unexpected LANG added when LC_CTYPE already set: %v", env2)
		}
	}
}

func TestNormalizeAttachPasteConvertsCRLFInsideBracketedPaste(t *testing.T) {
	in := []byte("\x1b[200~echo 1\r\necho 2\r\necho 3\x1b[201~")
	got := normalizeAttachPaste(in)
	want := []byte("\x1b[200~echo 1\necho 2\necho 3\x1b[201~")
	if !bytes.Equal(got, want) {
		t.Fatalf("normalizeAttachPaste = %q, want %q", got, want)
	}

	// Non-bracketed input passes through unchanged.
	plain := []byte("echo 1\r\necho 2\r\n")
	if got := normalizeAttachPaste(plain); !bytes.Equal(got, plain) {
		t.Fatalf("non-bracketed input mutated: %q", got)
	}
}

type chunkRecorder struct {
	chunks [][]byte
}

func (r *chunkRecorder) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	r.chunks = append(r.chunks, cp)
	return len(p), nil
}

func TestWriteAttachChunkedPreservesUTF8AndBracketedEnd(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 60; i++ {
		body.WriteString("echo '中文测试-🚀-0123456789-abcdef'\n")
	}
	payload := append([]byte("\x1b[200~"), []byte(body.String())...)
	payload = append(payload, []byte("\x1b[201~")...)

	rec := &chunkRecorder{}
	if err := writeAttachChunked(rec, payload, 0); err != nil {
		t.Fatalf("writeAttachChunked failed: %v", err)
	}
	if len(rec.chunks) < 2 {
		t.Fatalf("expected multiple chunks for %d-byte payload, got %d", len(payload), len(rec.chunks))
	}
	var joined []byte
	for idx, ch := range rec.chunks {
		if len(ch) > attachWriteChunkSize {
			t.Fatalf("chunk %d exceeded max size: %d > %d", idx, len(ch), attachWriteChunkSize)
		}
		if !utf8.Valid(ch) {
			t.Fatalf("chunk %d split a UTF-8 rune: %q", idx, ch)
		}
		joined = append(joined, ch...)
	}
	if !bytes.Equal(joined, payload) {
		t.Fatalf("reassembled payload mismatch: got %d bytes, want %d", len(joined), len(payload))
	}
	last := rec.chunks[len(rec.chunks)-1]
	if !bytes.HasSuffix(last, bracketedPasteEnd) {
		t.Fatalf("last chunk missing bracketed paste terminator: %q", last)
	}
}

func TestLocalDragSelectForCoreVsHerdrTUI(t *testing.T) {
	shellPane := paneGeometry{pane: herdr.Pane{ID: "p1"}}
	piAltPane := paneGeometry{pane: herdr.Pane{ID: "p2", Agent: "pi", Scroll: &herdr.PaneScroll{MaxOffsetFromBottom: 0}}}
	piScrollPane := paneGeometry{pane: herdr.Pane{ID: "p3", Agent: "pi", Scroll: &herdr.PaneScroll{MaxOffsetFromBottom: 10}}}

	// herdr-core is a plain native terminal stream: never force LocalDragSelect.
	if localDragSelectFor(shellPane, true) {
		t.Fatal("herdr-core shell pane must not force LocalDragSelect")
	}
	if localDragSelectFor(piScrollPane, true) {
		t.Fatal("herdr-core agent pane must not force LocalDragSelect")
	}
	// Herdr TUI keeps the F146/F147 classification.
	if !localDragSelectFor(shellPane, false) {
		t.Fatal("Herdr TUI shell pane should enable LocalDragSelect")
	}
	if localDragSelectFor(piAltPane, false) {
		t.Fatal("Herdr TUI alt-screen pi pane should keep full reporting")
	}
	if !localDragSelectFor(piScrollPane, false) {
		t.Fatal("Herdr TUI scrollback-backed pi pane should enable LocalDragSelect")
	}
}

func TestMacTerminalLineEditSeq(t *testing.T) {
	cases := []struct {
		mods ui.Modifiers
		key  ui.Key
		want []byte
	}{
		{ui.Super, ui.KeyLeft, []byte{0x01}},
		{ui.Super, ui.KeyRight, []byte{0x05}},
		{ui.Super, ui.KeyBackspace, []byte{0x15}},
		{ui.Super, ui.KeyDelete, []byte{0x0b}},
		// Cmd+K stays owned by global Search; Cmd+Alt+Left stays pane navigation.
		{ui.Super, ui.KeyK, nil},
		{ui.Super | ui.Alt, ui.KeyLeft, nil},
		{ui.Ctrl, ui.KeyLeft, nil},
	}
	for _, tc := range cases {
		got := macTerminalLineEditSeq(tc.mods, tc.key)
		if !bytes.Equal(got, tc.want) {
			t.Errorf("macTerminalLineEditSeq(%v, %v) = %x, want %x", tc.mods, tc.key, got, tc.want)
		}
	}
}

func TestZoomTerminalFontSize(t *testing.T) {
	if got := zoomTerminalFontSize(13, terminal.Zoom{Steps: 2}); got != 15 {
		t.Fatalf("zoom in = %v, want 15", got)
	}
	if got := zoomTerminalFontSize(10, terminal.Zoom{Steps: -5}); got != 9 {
		t.Fatalf("zoom floor = %v, want 9", got)
	}
	if got := zoomTerminalFontSize(27, terminal.Zoom{Steps: 5}); got != 28 {
		t.Fatalf("zoom cap = %v, want 28", got)
	}
	if got := zoomTerminalFontSize(20, terminal.Zoom{Reset: true}); got != 13 {
		t.Fatalf("zoom reset = %v, want 13", got)
	}
}

func TestParseTerminalFileLink(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "main.go")
	if err := os.WriteFile(file, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	abs, line, col, ok := parseTerminalFileLink("main.go:42:7", dir)
	if !ok || abs != file || line != 42 || col != 7 {
		t.Fatalf("relative link = (%q, %d, %d, %v), want (%q, 42, 7, true)", abs, line, col, ok, file)
	}

	abs, line, col, ok = parseTerminalFileLink(file+":12", "")
	if !ok || abs != file || line != 12 || col != 0 {
		t.Fatalf("absolute link = (%q, %d, %d, %v), want (%q, 12, 0, true)", abs, line, col, ok, file)
	}

	if _, _, _, ok := parseTerminalFileLink("https://example.com/a:10", dir); ok {
		t.Fatal("URL must not be parsed as file link")
	}
	if _, _, _, ok := parseTerminalFileLink("missing.go:5", dir); ok {
		t.Fatal("missing file must return ok=false")
	}
}

func TestTerminalOptionsFromSettingsCursorAndCopyOnSelect(t *testing.T) {
	steady := false
	opts := terminalOptionsFromSettings(settings.TerminalSettings{
		FontFamily:   "SF Mono",
		FontSize:     14,
		LineHeight:   1.1,
		CursorStyle:  "bar",
		CursorBlink:  &steady,
		CopyOnSelect: true,
	})
	if opts.Cursor != terminal.CursorBar {
		t.Fatalf("Cursor = %v, want CursorBar", opts.Cursor)
	}
	if !opts.NoBlink {
		t.Fatal("NoBlink = false, want true when CursorBlink=false")
	}
	if opts.CopyOnSelect != terminal.CopyOnSelectClipboard {
		t.Fatalf("CopyOnSelect = %v, want CopyOnSelectClipboard", opts.CopyOnSelect)
	}
	if opts.PaddingColor != terminal.PaddingExtend {
		t.Fatalf("PaddingColor = %v, want PaddingExtend", opts.PaddingColor)
	}
	if opts.ClipboardRead != terminal.ClipboardAsk {
		t.Fatalf("default ClipboardRead = %v, want ClipboardAsk", opts.ClipboardRead)
	}
	optsAllow := terminalOptionsFromSettings(settings.TerminalSettings{ClipboardRead: "allow"})
	if optsAllow.ClipboardRead != terminal.ClipboardAllow {
		t.Fatalf("allow ClipboardRead = %v, want ClipboardAllow", optsAllow.ClipboardRead)
	}
	optsDeny := terminalOptionsFromSettings(settings.TerminalSettings{ClipboardRead: "deny"})
	if optsDeny.ClipboardRead != terminal.ClipboardDeny {
		t.Fatalf("deny ClipboardRead = %v, want ClipboardDeny", optsDeny.ClipboardRead)
	}
	optsRC := terminalOptionsFromSettings(settings.TerminalSettings{
		RightClickAction: "copy_or_paste",
		ScrollMultiplier: 2.0,
	})
	if optsRC.RightClick != terminal.RightClickCopyOrPaste {
		t.Fatalf("RightClick = %v, want RightClickCopyOrPaste", optsRC.RightClick)
	}
	if optsRC.ScrollMultiplier.Precision != 2.0 || optsRC.ScrollMultiplier.Discrete != 6.0 {
		t.Fatalf("ScrollMultiplier = %+v, want Precision=2 Discrete=6", optsRC.ScrollMultiplier)
	}
}

func TestNativeTerminalFindStatusAndClose(t *testing.T) {
	shell := NewShell()
	shell.activeInstance = "core/default"
	shell.terminalFind.open = true
	shell.terminalFind.native = true
	shell.terminalFind.terminalID = "t1"
	shell.applyNativeTerminalSearchStatus("t1", terminal.SearchStatus{
		Text:     "hello",
		Total:    3,
		Selected: 2,
	})
	if !shell.terminalFind.searched || shell.terminalFind.total != 3 || shell.terminalFind.current != 1 {
		t.Fatalf("status = searched:%v total:%d current:%d, want true/3/1",
			shell.terminalFind.searched, shell.terminalFind.total, shell.terminalFind.current)
	}
	shell.closeTerminalFind()
	if shell.terminalFind.open || shell.terminalFind.native {
		t.Fatalf("closeTerminalFind did not reset open/native")
	}

	// When native==false (Herdr TUI CopySearch mode), local libghostty-vt
	// highlights must not overwrite Herdr's authoritative total/current counts.
	shell.terminalFind.open = true
	shell.terminalFind.native = false
	shell.terminalFind.terminalID = "t1"
	shell.terminalFind.total = 12
	shell.terminalFind.current = 4
	shell.applyNativeTerminalSearchStatus("t1", terminal.SearchStatus{Text: "hello", Total: 1, Selected: 1})
	if shell.terminalFind.total != 12 || shell.terminalFind.current != 4 {
		t.Fatalf("non-native status overwritten: total=%d current=%d", shell.terminalFind.total, shell.terminalFind.current)
	}
}

// An attach client started from an agent's shell must not carry its colour
// switches into the pane's herdr client (2026-12-03).
func TestAttachEnvDropsColorSwitches(t *testing.T) {
	for _, kv := range attachEnv([]string{"NO_COLOR=1", "FORCE_COLOR=0", "CLICOLOR=0", "PATH=/usr/bin"}) {
		if strings.HasPrefix(kv, "NO_COLOR=") || strings.HasPrefix(kv, "FORCE_COLOR=") || strings.HasPrefix(kv, "CLICOLOR=") {
			t.Fatalf("attachEnv kept %q", kv)
		}
	}
}
