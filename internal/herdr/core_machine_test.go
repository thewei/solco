package herdr

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOrphanSpaceFor(t *testing.T) {
	if id, label := orphanSpaceFor("t7"); id != "terminals" || label != "Terminals" {
		t.Fatalf("local = %q %q", id, label)
	}
	id, label := orphanSpaceFor("vps/t7")
	if id != "terminals@vps" || label != "vps" || !isOrphanSpace(id) || !isOrphanSpace("terminals") || isOrphanSpace("sp1") {
		t.Fatalf("machine = %q %q", id, label)
	}
}

// A machine added with `hc machine add` shows its terminals in this core's
// list under `machine/t7` addresses. They are grouped under the machine's name,
// and everything addressed by terminal — read, size, the phone's observer —
// reaches them through the same calls.
func TestCoreMachineTerminalsAgainstARealCore(t *testing.T) {
	run := liveCore(t) // the local core, its environment already set for this test
	bin := os.Getenv("HC_TEST_BIN")

	// A second, separate core stands in for the remote machine; a `--via`
	// script gives hc a "ssh" that runs its line in that core's environment.
	other, err := os.MkdirTemp("/tmp", "hcr")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HC_SOCKET=" + filepath.Join(other, "c.sock"), "XDG_STATE_HOME=" + filepath.Join(other, "s"),
		"XDG_CONFIG_HOME=" + filepath.Join(other, "c"), "XDG_RUNTIME_DIR=" + filepath.Join(other, "r"),
		"HC_BIN_PATH=" + bin, "PATH=" + filepath.Dir(bin) + ":" + os.Getenv("PATH"),
	}
	remote := func(args ...string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("remote hc %v: %v\n%s", args, err, out)
		}
	}
	t.Cleanup(func() {
		cmd := exec.Command(bin, "server", "stop")
		cmd.Env = append(os.Environ(), env...)
		_ = cmd.Run()
		_ = os.RemoveAll(other)
	})
	remote("run", "--bg", "--name", "far", "--", "sh", "-c", "echo FAR-MARKER; exec sleep 60")
	via := filepath.Join(other, "via.sh")
	script := "#!/bin/sh\nexport " + strings.Join(env, " ") + "\nexec sh -c \"$1\"\n"
	if err := os.WriteFile(via, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	run("machine", "add", "--via", via, "--name", "remb")

	m := NewManager()
	const key = "core/default"
	var p Projection
	deadline := time.Now().Add(10 * time.Second)
	for {
		p, err = m.Projection(key)
		if err == nil && len(p.Panes) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the machine's terminal never showed: %v %+v", err, p.Panes)
		}
		time.Sleep(200 * time.Millisecond)
	}
	pane := p.Panes[0]
	if pane.TerminalID != "remb/t1" || pane.ProjectID != "terminals@remb" || projectOf(p, pane.ProjectID).Label != "remb" {
		t.Fatalf("pane = %+v projects = %+v", pane, p.Projects)
	}
	if text, err := m.ReadPane(context.Background(), key, pane.ID, "visible"); err != nil || !strings.Contains(text, "FAR-MARKER") {
		t.Fatalf("read = %q, %v", text, err)
	}
	if cols, rows, err := m.CoreTerminalSize(key, pane.ID); err != nil || cols < 10 || rows < 3 {
		t.Fatalf("size = %d x %d, %v", cols, rows, err)
	}
	// A gathering is not a Workspace: arranging inside it is refused, not guessed.
	if _, err := m.SplitPane(key, pane.ID, "right"); err == nil {
		t.Fatal("split of an unplaced machine terminal must be refused")
	}

	rc, err := m.ObserveCoreFrames(context.Background(), key, pane.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	var screen strings.Builder
	got := make(chan bool, 1)
	go func() {
		for sc.Scan() {
			var l coreFrameLine
			if json.Unmarshal(sc.Bytes(), &l) == nil && l.Type == "terminal.frame" {
				raw, _ := base64.StdEncoding.DecodeString(l.Bytes)
				screen.Write(raw)
				if strings.Contains(screen.String(), "FAR-MARKER") {
					got <- true
					return
				}
			}
		}
		got <- false
	}()
	select {
	case ok := <-got:
		if !ok {
			t.Fatalf("observer ended without the marker: %q", screen.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("observer never showed the marker: %q", screen.String())
	}
}
