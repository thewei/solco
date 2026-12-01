package history

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionInterruptedProviders(t *testing.T) {
	dir := t.TempDir()

	// Claude Code: trailing [Request interrupted by user] (+ trailing meta) -> true; resumed -> false.
	claudeInterrupted := filepath.Join(dir, "claude-int.jsonl")
	writeFile(t, claudeInterrupted,
		`{"type":"user","message":{"role":"user","content":"do work"}}`+"\n"+
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"running"}]}}`+"\n"+
			`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`+"\n"+
			`{"type":"last-prompt","lastPrompt":"do work"}`+"\n")
	if !SessionInterrupted(AgentClaudeCode, claudeInterrupted) {
		t.Fatal("claude interrupted tail not detected")
	}

	claudeResumed := filepath.Join(dir, "claude-resumed.jsonl")
	writeFile(t, claudeResumed,
		`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`+"\n"+
			`{"type":"user","message":{"role":"user","content":"continue"}}`+"\n"+
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`+"\n")
	if SessionInterrupted(AgentClaudeCode, claudeResumed) {
		t.Fatal("resumed claude session still marked interrupted")
	}

	// Codex: turn_aborted(reason=interrupted) followed by token_count -> true; followed by response_item -> false.
	codexInterrupted := filepath.Join(dir, "codex-int.jsonl")
	writeFile(t, codexInterrupted,
		`{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}`+"\n"+
			`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"token_count","info":{}}}`+"\n")
	if !SessionInterrupted(AgentCodex, codexInterrupted) {
		t.Fatal("codex turn_aborted not detected")
	}

	codexResumed := filepath.Join(dir, "codex-resumed.jsonl")
	writeFile(t, codexResumed,
		`{"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"task_started"}}`+"\n"+
			`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`+"\n")
	if SessionInterrupted(AgentCodex, codexResumed) {
		t.Fatal("resumed codex session still marked interrupted")
	}

	// OMP / Pi: trailing assistant stopReason=aborted (even after trailing custom rows) -> true; stop -> false.
	ompInterrupted := filepath.Join(dir, "omp-int.jsonl")
	writeFile(t, ompInterrupted,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"go"}]}}`+"\n"+
			`{"type":"message","message":{"role":"assistant","content":[],"stopReason":"aborted","errorMessage":"Interrupted by user"}}`+"\n"+
			`{"type":"custom","customType":"heartbeat"}`+"\n")
	if !SessionInterrupted(AgentOMP, ompInterrupted) || !SessionInterrupted(AgentPi, ompInterrupted) {
		t.Fatal("omp/pi aborted tail not detected")
	}

	ompNormal := filepath.Join(dir, "omp-ok.jsonl")
	writeFile(t, ompNormal,
		`{"type":"message","message":{"role":"assistant","content":[],"stopReason":"aborted"}}`+"\n"+
			`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"retry"}]}}`+"\n"+
			`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"stopReason":"stop"}}`+"\n")
	if SessionInterrupted(AgentOMP, ompNormal) {
		t.Fatal("completed omp session still marked interrupted")
	}

	// Antigravity CLI: CANCELED step at tail -> true; DONE -> false.
	agyCanceled := filepath.Join(dir, "agy-canceled.jsonl")
	writeFile(t, agyCanceled,
		`{"type":"USER_INPUT","status":"DONE","content":"go"}`+"\n"+
			`{"type":"PLANNER_RESPONSE","status":"CANCELED","content":""}`+"\n")
	if !SessionInterrupted(AgentAntigravity, agyCanceled) {
		t.Fatal("agy CANCELED tail not detected")
	}

	// Large file > sessionInterruptTail still works accurately without reading whole file.
	large := filepath.Join(dir, "large.jsonl")
	pad := strings.Repeat(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"padding line for large transcript"}]}}`+"\n", 400)
	writeFile(t, large, pad+`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`+"\n")
	if !SessionInterrupted(AgentClaudeCode, large) {
		t.Fatal("large claude tail interrupted not detected")
	}
}
