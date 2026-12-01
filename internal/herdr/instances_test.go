package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSlugifyInstanceNameMatchesWorkspacePolicy(t *testing.T) {
	cases := map[string]string{
		"My Workspace": "my-workspace",
		"  A/B C  ":    "a-b-c",
		"项目":           "",
		"Dev_01":       "dev-01",
	}
	for input, want := range cases {
		if got := slugifyInstanceName(input); got != want {
			t.Fatalf("slugifyInstanceName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestWriteDisplayNameUsesSessionMetadata(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "solco-instance-meta-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	if err := writeDisplayName("work", "工作空间"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".config", "herdr", "sessions", "work", "workspace.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if got := readDisplayName("work"); got != "工作空间" {
		t.Fatalf("display name = %q", got)
	}
}

func TestDeleteInstanceRejectsDefaultBeforeCLI(t *testing.T) {
	if err := NewManager().DeleteInstance("default"); err == nil {
		t.Fatal("expected default workspace deletion to be rejected")
	}
}

func TestDeleteInstanceSkipsStopWhenSessionStopped(t *testing.T) {
	home := shortHome(t)
	t.Setenv("HOME", home)
	logPath := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("HERDR_CALL_LOG", logPath)
	fakeHerdr(t, `echo "$@" >> "$HERDR_CALL_LOG"
if [ "$2" = "stop" ]; then
  echo '{"error":{"code":"session_stop_failed","message":"session work is not running"}}'
  exit 1
fi`)

	if err := NewManager().DeleteInstance("work"); err != nil {
		t.Fatalf("DeleteInstance(stopped) = %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(string(data))
	want := "session delete work --json"
	if got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestDeleteInstanceStopsRunningSessionThenDeletes(t *testing.T) {
	home := shortHome(t)
	t.Setenv("HOME", home)
	sock := SocketPath("work")
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	servePings(t, sock, "0.9.3", MinSupportedProtocol)

	logPath := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("HERDR_CALL_LOG", logPath)
	t.Setenv("HERDR_SOCK", sock)
	fakeHerdr(t, `echo "$@" >> "$HERDR_CALL_LOG"
if [ "$2" = "stop" ]; then
  rm -f "$HERDR_SOCK"
fi`)

	if err := NewManager().DeleteInstance("work"); err != nil {
		t.Fatalf("DeleteInstance(running) = %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || lines[0] != "session stop work --json" || lines[1] != "session delete work --json" {
		t.Fatalf("calls = %q, want stop then delete", lines)
	}
}

func TestDeleteInstancePropagatesStopFailure(t *testing.T) {
	home := shortHome(t)
	t.Setenv("HOME", home)
	sock := SocketPath("work")
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		t.Fatal(err)
	}
	servePings(t, sock, "0.9.3", MinSupportedProtocol)

	logPath := filepath.Join(t.TempDir(), "calls.log")
	t.Setenv("HERDR_CALL_LOG", logPath)
	fakeHerdr(t, `echo "$@" >> "$HERDR_CALL_LOG"
if [ "$2" = "stop" ]; then
  echo "permission denied"
  exit 1
fi`)

	err := NewManager().DeleteInstance("work")
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("DeleteInstance = %v, want permission denied", err)
	}
	data, readErr := os.ReadFile(logPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(data), "delete") {
		t.Fatalf("delete must not run when stop fails: %q", string(data))
	}
}
