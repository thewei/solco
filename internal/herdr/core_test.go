package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// liveCore points every herdr-core lookup at a throwaway core run by the real
// `hc` named in HC_TEST_BIN (skipped when unset): its own state, config and
// socket, so it never touches the user's core. It returns a runner for hc.
func liveCore(t *testing.T) func(args ...string) string {
	t.Helper()
	bin := os.Getenv("HC_TEST_BIN")
	if bin == "" {
		t.Skip("set HC_TEST_BIN to a real hc binary to run the herdr-core live tests")
	}
	// Unix socket paths are short-limited: /tmp, not t.TempDir().
	home, err := os.MkdirTemp("/tmp", "hct")
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"HC_SOCKET":       filepath.Join(home, "c.sock"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"HC_BIN_PATH":     bin,
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("hc %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	t.Cleanup(func() {
		_ = exec.Command(bin, "server", "stop").Run()
		_ = os.RemoveAll(home)
	})
	return run
}

// The probe must never start a core: with none running it says no, and no
// socket appears (`hc server status`, `hc ls`, `hc run` all start one).
func TestCoreRunningDoesNotStartACore(t *testing.T) {
	run := liveCore(t)
	if CoreRunning("default") {
		t.Fatal("a core is running before anything started one")
	}
	if _, err := os.Stat(CoreSocketPath("default")); !os.IsNotExist(err) {
		t.Fatalf("the probe left a socket behind: %v", err)
	}
	if _, ok := coreInstance(); ok {
		t.Fatal("coreInstance listed a core that is not running")
	}
	run("run", "--bg", "--name", "probe", "--", "sleep", "30")
	if !CoreRunning("default") {
		t.Fatal("CoreRunning is false for a running core")
	}
	inst, ok := coreInstance()
	if !ok || inst.Name != "core/default" || inst.Kind != InstanceKindCore || !inst.Running {
		t.Fatalf("instance = %+v ok=%v", inst, ok)
	}
}

// The projection comes from the real terminal.list and herdr-app document:
// labels adopt, then a document written with doc.set takes over the layout.
func TestCoreProjectionFromARealCore(t *testing.T) {
	run := liveCore(t)
	run("run", "--bg", "--name", "alpha", "--label", "herdr.space=sp1", "--label", "herdr.tab=tb1", "--", "sleep", "60")
	run("run", "--bg", "--name", "beta", "--label", "herdr.space=sp1", "--label", "herdr.tab=tb1", "--", "sleep", "60")
	m := NewManager()
	p, err := m.Projection("core/default")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Projects) != 1 || len(p.Tabs) != 1 || len(p.Panes) != 2 {
		t.Fatalf("by labels: projects=%d tabs=%d panes=%d", len(p.Projects), len(p.Tabs), len(p.Panes))
	}
	labels := map[string]bool{}
	for _, pane := range p.Panes {
		labels[pane.Label] = true
	}
	if !labels["alpha"] || !labels["beta"] {
		t.Fatalf("pane labels = %v", labels)
	}

	doc := map[string]any{"name": "herdr-app", "version": 0, "value": map[string]any{"spaces": []any{map[string]any{
		"id": "sp1", "name": "from the doc", "folder": "/work", "tabs": []any{map[string]any{
			"id": "tb1", "name": "main", "root": map[string]any{"id": "r", "type": "column", "children": []any{
				map[string]any{"id": "b1", "type": "block", "content": map[string]any{"terminal": p.Panes[0].TerminalID}},
				map[string]any{"id": "b2", "type": "block", "content": map[string]any{"terminal": p.Panes[1].TerminalID}},
			}},
		}},
	}}}}
	if err := coreCall(CoreSocketPath("default"), "doc.set", doc, nil); err != nil {
		t.Fatal(err)
	}
	p, err = m.Projection("core/default")
	if err != nil {
		t.Fatal(err)
	}
	if p.Projects[0].Label != "from the doc" {
		t.Fatalf("the document did not name the space: %+v", p.Projects)
	}
	top, bottom := p.Layouts[0].Panes[0].Rect, p.Layouts[0].Panes[1].Rect
	if top.Y != 0 || bottom.Y != top.Height || top.Width != coreLayoutWidth {
		t.Fatalf("a column of two: top=%+v bottom=%+v", top, bottom)
	}
}

func TestCoreAttachCommandPinsTheCoreSocket(t *testing.T) {
	t.Setenv("HC_BIN_PATH", "/opt/hc/bin/hc")
	t.Setenv("HC_SOCKET", "/tmp/x/core.sock")
	argv, err := NewManager().TerminalAttachCommand("core/default", "t7")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	if argv[0] != "/usr/bin/env" || !strings.Contains(joined, "HC_SOCKET=/tmp/x/core.sock") ||
		!strings.HasSuffix(joined, "/opt/hc/bin/hc attach --history 5000 t7") || strings.Contains(joined, "--takeover") {
		t.Fatalf("argv = %v", argv)
	}
}

// A Herdr-only call on a core instance fails loudly; it never reaches the TUI
// session of the same name.
func TestCoreInstanceRefusesHerdrOnlyCalls(t *testing.T) {
	m := NewManager()
	ref := ParseRef("core/default")
	if !ref.Core || ref.IsRemote() || ref.Session != "core/default" {
		t.Fatalf("ref = %+v", ref)
	}
	if err := m.ScrollPane("core/default", "t1", 0); !errors.Is(err, ErrCoreUnsupported) {
		t.Fatalf("ScrollPane err = %v, want ErrCoreUnsupported", err)
	}
	if err := m.EnsureRunning("core/default"); !errors.Is(err, ErrCoreUnsupported) {
		t.Fatalf("EnsureRunning err = %v", err)
	}
}

func TestCoreEventsArriveOnTheStream(t *testing.T) {
	run := liveCore(t)
	run("run", "--bg", "--name", "first", "--", "sleep", "60")
	stream, err := NewManager().SubscribeEvents("core/default", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	run("run", "--bg", "--name", "second", "--", "sleep", "60")
	select {
	case ev, ok := <-stream.Events():
		if !ok || !strings.HasPrefix(ev.Event, "core.event") {
			t.Fatalf("event = %+v ok=%v", ev, ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event within 5s of creating a terminal")
	}
}

// The Herdr-shaped mutations on a real core: each one starts or ends real
// terminals and edits the shared document, and the projection that comes back
// is read from the core again.
func TestCoreMutationsAgainstARealCore(t *testing.T) {
	run := liveCore(t)
	run("server", "status") // starts an empty core; Solco itself never does
	m := NewManager()
	const key = "core/default"
	cwd := t.TempDir()

	p, err := m.CreateProject(key, cwd, "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Projects) != 1 || p.Projects[0].Label != "Alpha" || len(p.Panes) != 1 || p.FocusedTabID == "" || p.FocusedPaneID == "" {
		t.Fatalf("after create: %+v", p)
	}
	alpha, firstTab, first := p.Projects[0].ID, p.FocusedTabID, p.FocusedPaneID

	// An unknown key the Herdr app might write must survive our edits.
	socket := CoreSocketPath("default")
	if err := editCoreDocument(socket, func(d *coreDocHandle) error {
		d.space(alpha)["look"] = jsonObject{"theme": "keep-me"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if p, err = m.SplitPane(key, first, "right"); err != nil {
		t.Fatal(err)
	}
	if len(p.Panes) != 2 || p.FocusedPaneID == first {
		t.Fatalf("after split right: panes=%d focus=%s", len(p.Panes), p.FocusedPaneID)
	}
	second := p.FocusedPaneID
	a, b := layoutRect(p, first), layoutRect(p, second)
	if a.X >= b.X || a.Y != b.Y || a.Width != b.Width {
		t.Fatalf("a row of two: first=%+v second=%+v", a, b)
	}
	if p, err = m.SplitPane(key, second, "down"); err != nil {
		t.Fatal(err)
	}
	third := p.FocusedPaneID
	if len(p.Panes) != 3 || layoutRect(p, third).Y <= layoutRect(p, second).Y {
		t.Fatalf("after split down: %+v", p.Layouts)
	}
	if got := asObject(readDoc(t, socket).space(alpha)["look"])["theme"]; got != "keep-me" {
		t.Fatalf("unknown space key lost: %v", got)
	}
	// The new terminals carry the labels the Herdr app groups by.
	var listed coreTerminalList
	if err := coreCall(socket, "terminal.list", nil, &listed); err != nil {
		t.Fatal(err)
	}
	for _, term := range listed.Terminals {
		if term.Labels[coreSpaceLabel] != alpha {
			t.Fatalf("terminal %s labels = %v", term.Address, term.Labels)
		}
	}

	if p, err = m.CreateTab(key, alpha, cwd); err != nil {
		t.Fatal(err)
	}
	secondTab := p.FocusedTabID
	if len(p.Tabs) != 2 || secondTab == firstTab {
		t.Fatalf("after tab create: %+v", p.Tabs)
	}
	if p, err = m.RenameTab(key, secondTab, "logs"); err != nil || tabOf(p, secondTab).Label != "logs" {
		t.Fatalf("rename tab: %v %+v", err, p.Tabs)
	}
	if p, err = m.RenameProject(key, alpha, "Alpha 2"); err != nil || projectOf(p, alpha).Label != "Alpha 2" {
		t.Fatalf("rename project: %v %+v", err, p.Projects)
	}
	if p, err = m.MoveTab(key, secondTab, 0); err != nil || p.Tabs[0].ID != secondTab {
		t.Fatalf("move tab to the front: %v %+v", err, p.Tabs)
	}

	if p, err = m.CreateProject(key, cwd, "Beta"); err != nil {
		t.Fatal(err)
	}
	beta := p.FocusedProjectID
	if len(p.Projects) != 2 || p.Projects[1].ID != beta {
		t.Fatalf("after second project: %+v", p.Projects)
	}
	if p, err = m.MoveProject(key, beta, 0); err != nil || p.Projects[0].ID != beta {
		t.Fatalf("move project to the front: %v %+v", err, p.Projects)
	}

	// Closing ends the terminal and drops its node; the last pane takes the tab.
	if p, err = m.ClosePane(key, third); err != nil || len(p.Panes) != 4 {
		t.Fatalf("close pane: %v panes=%d", err, len(p.Panes))
	}
	if got := treeTerminals(asObject(tabIn(readDoc(t, socket).space(alpha), firstTab)["root"])); len(got) != 2 {
		t.Fatalf("document still shows %v after the close", got)
	}
	if p, err = m.CloseTab(key, secondTab); err != nil || tabOf(p, secondTab) != nil {
		t.Fatalf("close tab: %v %+v", err, p.Tabs)
	}
	if p, err = m.CloseProject(key, beta); err != nil || len(p.Projects) != 1 || projectOf(p, beta) != nil {
		t.Fatalf("close project: %v %+v", err, p.Projects)
	}
	if spaces := readDoc(t, socket).spaces(); len(spaces) != 1 {
		t.Fatalf("document keeps %d spaces after the close", len(spaces))
	}
	for _, id := range []string{second, first} {
		if p, err = m.ClosePane(key, id); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.Projects) != 0 || len(readDoc(t, socket).spaces()) != 0 {
		t.Fatalf("closing every pane left %+v / %s", p.Projects, compactDoc(readDoc(t, socket)))
	}
}

func layoutRect(p Projection, paneID string) LayoutRect {
	for _, layout := range p.Layouts {
		for _, pane := range layout.Panes {
			if pane.PaneID == paneID {
				return pane.Rect
			}
		}
	}
	return LayoutRect{}
}

func readDoc(t *testing.T, socket string) *coreDocHandle {
	t.Helper()
	d, err := readCoreDocument(socket)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func compactDoc(d *coreDocHandle) string {
	b, _ := json.Marshal(d.value)
	return string(b)
}

// The retry in editCoreDocument depends on telling a lost version race from
// any other failure; this pins the core's actual wording for it.
func TestCoreStaleDocumentVersionIsRecognised(t *testing.T) {
	run := liveCore(t)
	run("server", "status")
	if _, err := NewManager().CloseTab("core/default", "nothing"); err == nil {
		t.Fatal("expected an error for an unknown tab on a core with no terminals")
	}
	socket := CoreSocketPath("default")
	err := coreCall(socket, "doc.set", map[string]any{"name": coreDocName, "value": map[string]any{"spaces": []any{}}, "version": 7}, nil)
	if err == nil {
		t.Fatal("a stale version was accepted")
	}
	t.Logf("stale write: %v", err)
	if !isCoreVersionConflict(err) {
		t.Fatalf("not recognised as a version conflict: %v", err)
	}
}

// A write that loses the version race re-reads and applies the edit again on
// top of the winner: neither change is lost.
func TestEditCoreDocumentRetriesOnALostRace(t *testing.T) {
	run := liveCore(t)
	run("server", "status")
	socket := CoreSocketPath("default")
	calls := 0
	err := editCoreDocument(socket, func(d *coreDocHandle) error {
		calls++
		if calls == 1 { // the Herdr app writes first
			rival := map[string]any{"spaces": []any{map[string]any{"id": "app", "name": "from the app", "tabs": []any{}}}}
			if err := coreCall(socket, "doc.set", map[string]any{"name": coreDocName, "value": rival, "version": d.version}, nil); err != nil {
				return err
			}
		}
		d.setSpaces(append(d.spaces(), jsonObject{"id": "solco", "name": "ours", "tabs": []any{}}))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("edit ran %d times, want 2", calls)
	}
	spaces := readDoc(t, socket).spaces()
	if len(spaces) != 2 || objString(asObject(spaces[0]), "id") != "app" || objString(asObject(spaces[1]), "id") != "solco" {
		t.Fatalf("document = %s", compactDoc(readDoc(t, socket)))
	}
}

// Run and Stop reach a real core: a line is pasted and submitted, ETX is
// Ctrl+C, the shell-ready reading follows the foreground process, and what the
// core cannot say is refused.
func TestCoreInputAgainstARealCore(t *testing.T) {
	run := liveCore(t)
	run("run", "--bg", "--name", "sh")
	m := NewManager()
	const key = "core/default"
	ctx := context.Background()
	waitReady := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			ready, err := m.ShellReady(ctx, key, "t1")
			if err != nil {
				t.Fatal(err)
			}
			if ready == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("ShellReady stayed %v, want %v", ready, want)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitReady(true)

	marker := filepath.Join(t.TempDir(), "ran")
	if err := m.SendPaneText(key, "t1", "echo ok > "+marker+"\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pasted line never ran")
		}
		time.Sleep(100 * time.Millisecond)
	}

	if err := m.SendPaneText(key, "t1", "sleep 60\n"); err != nil {
		t.Fatal(err)
	}
	waitReady(false)
	info, err := m.PaneProcessInfo(key, "t1")
	if err != nil {
		t.Fatal(err)
	}
	var running []string
	for _, p := range info.ForegroundProcesses {
		if p.PID != info.ShellPID {
			running = append(running, p.Name)
		}
	}
	if info.ShellPID == 0 || len(running) != 1 || running[0] != "sleep" {
		t.Fatalf("process info = %+v, running %v; want one foreground process, sleep", info, running)
	}
	if err := m.SendPaneText(key, "t1", "\x03"); err != nil {
		t.Fatal(err)
	}
	waitReady(true)

	// Typed as keys: a phone's letters, space and unshifted punctuation, then Enter.
	typed := "/tmp/solco-typed-ok"
	_ = os.Remove(typed)
	t.Cleanup(func() { _ = os.Remove(typed) })
	for _, part := range []string{"touch", " ", "/tmp/solco-typed-ok", "\r"} {
		if err := m.SendPaneText(key, "t1", part); err != nil {
			t.Fatalf("SendPaneText(%q): %v", part, err)
		}
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(typed); err == nil {
			break
		}
		if i > 100 {
			t.Fatal("typed keys never ran the command")
		}
		time.Sleep(100 * time.Millisecond)
	}

	for _, raw := range []string{"50%", "日本", "\x1b[<64;1;1M", "\x1b[A\n"} {
		if err := m.SendPaneText(key, "t1", raw); !errors.Is(err, ErrCoreUnsupported) {
			t.Fatalf("SendPaneText(%q) err = %v, want ErrCoreUnsupported", raw, err)
		}
	}
}
