package herdr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestCoreObserveRefusesAHerdrInstance(t *testing.T) {
	m := NewManager()
	if _, err := m.ObserveCoreFrames(context.Background(), "default", "t1"); !errors.Is(err, ErrCoreUnsupported) {
		t.Fatalf("ObserveCoreFrames err = %v, want ErrCoreUnsupported", err)
	}
	if _, _, err := m.CoreTerminalSize("default", "t1"); !errors.Is(err, ErrCoreUnsupported) {
		t.Fatalf("CoreTerminalSize err = %v, want ErrCoreUnsupported", err)
	}
}

// observerChildren counts live `hc attach --observe` children of this test's core.
func observerChildren(t *testing.T) int {
	t.Helper()
	out, err := exec.Command("ps", "-wwaxE", "-o", "command").Output()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "HC_SOCKET="+os.Getenv("HC_SOCKET")) && strings.Contains(line, "attach --observe") {
			n++
		}
	}
	return n
}

// A real core: the observer's frames carry the terminal's screen at the
// terminal's own grid, the first one is full, closing the reader ends the hc
// child, and a terminal that ends is reported as terminal.closed.
func TestCoreObserveFramesAgainstARealCore(t *testing.T) {
	run := liveCore(t)
	run("run", "--bg", "--name", "talk", "--", "sh", "-c", "echo OBSERVED-MARKER; exec sleep 60")
	m := NewManager()
	const key = "core/default"

	cols, rows, err := m.CoreTerminalSize(key, "t1")
	if err != nil || cols < 10 || rows < 3 {
		t.Fatalf("CoreTerminalSize = %d x %d, %v", cols, rows, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rc, err := m.ObserveCoreFrames(ctx, key, "t1")
	if err != nil {
		t.Fatal(err)
	}
	lines := make(chan coreFrameLine)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
		for sc.Scan() {
			var l coreFrameLine
			if json.Unmarshal(sc.Bytes(), &l) == nil {
				lines <- l
			}
		}
	}()
	var screen bytes.Buffer
	var first *coreFrameLine
	var lastSeq uint64
	deadline := time.After(8 * time.Second)
	for !strings.Contains(screen.String(), "OBSERVED-MARKER") {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("stream ended before the marker; screen = %q", screen.String())
			}
			if l.Type != "terminal.frame" {
				t.Fatalf("line type = %q", l.Type)
			}
			if first == nil {
				first = &l
			}
			if l.Seq != lastSeq+1 {
				t.Fatalf("seq = %d after %d", l.Seq, lastSeq)
			}
			lastSeq = l.Seq
			raw, err := base64.StdEncoding.DecodeString(l.Bytes)
			if err != nil {
				t.Fatal(err)
			}
			screen.Write(raw)
		case <-deadline:
			t.Fatalf("no marker in the stream; screen = %q", screen.String())
		}
	}
	if !first.Full || first.Width != cols || first.Height != rows {
		t.Fatalf("first frame = %+v, want full at %d x %d", *first, cols, rows)
	}
	if n := observerChildren(t); n != 1 {
		t.Fatalf("%d observer children while open, want 1", n)
	}

	// Closing the reader ends the child.
	_ = rc.Close()
	deadline2 := time.Now().Add(5 * time.Second)
	for observerChildren(t) != 0 {
		if time.Now().After(deadline2) {
			t.Fatal("the hc observer outlived its reader")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// A terminal that ends is told to the viewer.
	rc2, err := m.ObserveCoreFrames(context.Background(), key, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer rc2.Close()
	run("kill", "t1")
	sc := bufio.NewScanner(rc2)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	closed := make(chan bool, 1)
	go func() {
		for sc.Scan() {
			var l coreFrameLine
			if json.Unmarshal(sc.Bytes(), &l) == nil && l.Type == "terminal.closed" {
				closed <- true
				return
			}
		}
		closed <- false
	}()
	select {
	case ok := <-closed:
		if !ok {
			t.Fatal("the stream ended without terminal.closed")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("no terminal.closed after the terminal was killed")
	}
}

// When the desktop's attach resizes the terminal, the observer keeps streaming:
// the program draws at the new grid and the Host's next `pane` announcement
// (CoreTerminalSize) tells the phone the new size. No repaint is added.
func TestCoreObserverFollowsAResize(t *testing.T) {
	run := liveCore(t)
	run("run", "--bg", "--name", "w", "--", "sh", "-c", `while true; do printf 'WIDTH:%s;' "$(tput cols)"; sleep 0.3; done`)
	m := NewManager()
	const key = "core/default"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rc, err := m.ObserveCoreFrames(ctx, key, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	seen := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
		for sc.Scan() {
			var l coreFrameLine
			if json.Unmarshal(sc.Bytes(), &l) == nil && l.Type == "terminal.frame" {
				raw, _ := base64.StdEncoding.DecodeString(l.Bytes)
				seen <- string(raw)
			}
		}
	}()
	waitFor := func(want string) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		var got strings.Builder
		for {
			select {
			case s := <-seen:
				got.WriteString(s)
				if strings.Contains(got.String(), want) {
					return
				}
			case <-deadline:
				t.Fatalf("never saw %q in %q", want, got.String())
			}
		}
	}
	waitFor("WIDTH:200")

	// A real viewer at another size takes the terminal's grid.
	hc, err := ResolveHC()
	if err != nil {
		t.Fatal(err)
	}
	argv := hcChildArgs(hc, CoreSocketPath("default"), "attach", "t1")
	cmd := exec.Command(argv[0], argv[1:]...)
	ptmx, err := ptyStart(cmd, 130, 40)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = ptmx.Close() }()
	go func() { _, _ = io.Copy(io.Discard, ptmx) }()

	waitFor("WIDTH:130")
	if cols, _, err := m.CoreTerminalSize(key, "t1"); err != nil || cols != 130 {
		t.Fatalf("CoreTerminalSize after the resize = %d, %v", cols, err)
	}
}

func ptyStart(cmd *exec.Cmd, cols, rows uint16) (*os.File, error) {
	return pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
}
