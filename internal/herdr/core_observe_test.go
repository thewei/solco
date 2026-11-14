package herdr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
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
