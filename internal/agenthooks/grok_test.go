package agenthooks

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGrokDiagnoseInstallAndIdempotence(t *testing.T) {
	home := newTestHome(t)
	row := findRow(t, diagnose(t, home), ProviderGrok)
	if row.State != StateNotInstalled || len(row.Missing) != len(grokHookEvents) || row.Provider.DisplayName() != "Grok Build" {
		t.Fatalf("fresh row = %+v", row)
	}

	manager := NewManagerWithHome(home)
	// A file of ours that already holds something else keeps it.
	path := filepath.Join(home, ".grok", "hooks", "solco.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo mine"}]}]}}`
	if err := os.WriteFile(path, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := manager.Install(ProviderGrok)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateOK || len(got.Wired) != len(grokHookEvents) {
		t.Fatalf("after install = %+v", got)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "echo mine") || !strings.Contains(string(data), "solco-grok-hook.sh") {
		t.Fatalf("hooks file lost content: %s", data)
	}
	before := string(data)
	if _, err := manager.Install(ProviderGrok); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); string(after) != before {
		t.Fatal("second install changed the file")
	}
}

// hookReport runs the installed-script template for agent with payload and
// returns what reached the status socket, nil when the script stayed silent.
func hookReport(t *testing.T, agent, payload string, env ...string) map[string]any {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	dir, err := os.MkdirTemp("/tmp", "solco-hook")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	script := filepath.Join(dir, "hook.sh")
	if err := os.WriteFile(script, []byte(hookScriptTemplate), 0o755); err != nil {
		t.Fatal(err)
	}
	got := make(chan map[string]any, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var report map[string]any
		_ = json.NewDecoder(conn).Decode(&report)
		got <- report
	}()
	cmd := exec.Command("sh", script, agent)
	cmd.Stdin = strings.NewReader(payload)
	cmd.Env = append(append(os.Environ(), "HERDR_PANE_ID=p1", "SOLCO_SOCKET_PATH="+sock, "HERDR_SOCKET_PATH="+filepath.Join(dir, "none.sock"), "HERDR_ENV=0"), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	select {
	case report := <-got:
		return report
	case <-time.After(1200 * time.Millisecond):
		return nil
	}
}

// Payload shapes are the real Grok Build 2.0.13 ones: Claude-style
// hook_event_name/session_id next to the camelCase twins.
func grokPayload(event, extra string) string {
	camel := strings.ToLower(event[:1]) + event[1:]
	return `{"hookEventName":"` + camel + `","sessionId":"s-1","cwd":"/tmp/p","workspaceRoot":"/tmp/p","hook_event_name":"` + event + `","session_id":"s-1","transcript_path":"/tmp/derived/transcript.jsonl"` + extra + `}`
}

func TestGrokHookScriptMapsEventsToStatus(t *testing.T) {
	cases := []struct {
		name, event, extra, status string // status "" = silent
	}{
		{"start", "SessionStart", `,"source":"new"`, "idle"},
		{"prompt", "UserPromptSubmit", ``, "working"},
		{"pre tool", "PreToolUse", ``, "working"},
		{"post tool", "PostToolUse", ``, "working"},
		{"permission prompt", "Notification", `,"notification_type":"permission_prompt"`, "blocked"},
		{"idle prompt is not a state change", "Notification", `,"notification_type":"idle_prompt"`, ""},
		{"turn done", "Stop", `,"reason":"end_turn"`, "idle"},
		{"shutdown stop is left to SessionEnd", "Stop", `,"reason":"shutdown"`, ""},
		{"user interrupt", "StopCancelled", ``, "interrupted"},
		{"api error", "StopFailure", ``, "error"},
		{"end", "SessionEnd", `,"reason":"shutdown"`, "released"},
	}
	for _, tc := range cases {
		report := hookReport(t, "grok", grokPayload(tc.event, tc.extra), "GROK_SESSION_ID=s-1")
		if tc.status == "" {
			if report != nil {
				t.Errorf("%s: expected silence, got %v", tc.name, report)
			}
			continue
		}
		if report == nil || report["agent"] != "grok" || report["status"] != tc.status || report["session_id"] != "s-1" {
			t.Errorf("%s: report = %v, want grok/%s/s-1", tc.name, report, tc.status)
		}
	}
}

func TestClaudeHookScriptIgnoresGrokPayloads(t *testing.T) {
	grok := grokPayload("Stop", `,"reason":"end_turn"`)
	if report := hookReport(t, "claude", grok, "GROK_SESSION_ID=s-1"); report != nil {
		t.Fatalf("Claude's hook reported for a Grok payload: %v", report)
	}
	// Payload alone is enough when the environment does not say so.
	if report := hookReport(t, "claude", grok); report != nil {
		t.Fatalf("Claude's hook reported for a Grok payload without env: %v", report)
	}
	if report := hookReport(t, "claude", `{"hook_event_name":"Stop","session_id":"c-1"}`); report == nil || report["agent"] != "claude" {
		t.Fatalf("Claude's hook stayed silent for a real Claude payload: %v", report)
	}
}
