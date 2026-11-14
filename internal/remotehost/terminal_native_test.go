package remotehost

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// nativeBackend serves one herdr-core instance through the NativeObserver seam
// on top of the fake Herdr backend.
type nativeBackend struct {
	*fakeBackend
	lines  string
	closed atomic.Bool
}

func (n *nativeBackend) Instances() ([]string, error) {
	return []string{"default", "core/default"}, nil
}

type blockingStream struct {
	r      *strings.Reader
	done   chan struct{}
	closed *atomic.Bool
}

func (s *blockingStream) Read(p []byte) (int, error) {
	if k, err := s.r.Read(p); k > 0 || err == nil {
		return k, nil
	}
	<-s.done // a live observer: nothing more to say, until it is closed
	return 0, io.EOF
}

func (s *blockingStream) Close() error {
	if s.closed.CompareAndSwap(false, true) {
		close(s.done)
	}
	return nil
}

func (n *nativeBackend) ObserveStream(_ context.Context, instance, _ string) (io.ReadCloser, bool, error) {
	if instance != "core/default" {
		return nil, false, nil
	}
	return &blockingStream{r: strings.NewReader(n.lines), done: make(chan struct{}), closed: &n.closed}, true, nil
}

func (n *nativeBackend) TerminalGrid(instance, _ string) (int, int, bool) {
	return 200, 60, instance == "core/default"
}

// A herdr-core instance is observed through the native seam: the phone is told
// the terminal's own grid first, then gets the frames in order; Herdr's
// `terminal session observe` child is never built; and the stream ends with
// the socket.
func TestTerminalOfACoreInstanceUsesTheNativeObserver(t *testing.T) {
	h := newHarness(t)
	nb := &nativeBackend{fakeBackend: h.back, lines: frameLine("FULL", 1, true) + "\n" + frameLine("delta", 2, false) + "\n"}
	h.srv.opts.Backend = nb

	conn, _, err := h.dial("/api/v3/terminals/term_a/stream?instance=core%2Fdefault&cols=51&rows=19", true)
	if err != nil {
		t.Fatal(err)
	}
	if pane := readJSON(t, conn); pane["t"] != "pane" || pane["cols"] != float64(200) || pane["rows"] != float64(60) {
		t.Fatalf("first message = %v, want the terminal's own grid 200x60", pane)
	}
	head1 := readJSON(t, conn)
	if head1["t"] != "frame" || head1["seq"] != float64(1) || head1["full"] != true {
		t.Fatalf("header 1 = %v", head1)
	}
	if got := string(readBinary(t, conn)); got != "FULL" {
		t.Fatalf("frame 1 = %q", got)
	}
	if head2 := readJSON(t, conn); head2["seq"] != float64(2) || head2["full"] != false {
		t.Fatalf("header 2 = %v", head2)
	}
	if got := string(readBinary(t, conn)); got != "delta" {
		t.Fatalf("frame 2 = %q", got)
	}
	if g := h.back.observedGrids(); len(g) != 0 {
		t.Fatalf("Herdr's observe command was built for a core instance: %v", g)
	}

	_ = conn.Close(1000, "")
	deadline := time.Now().Add(3 * time.Second)
	for !nb.closed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the native observer outlived the socket")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A core instance has no takeover: its terminal refuses ?mode=control, and the
// bootstrap marks it kind "core" so the phone keeps typing on the observe
// stream instead of asking for control.
func TestCoreInstanceHasNoTakeoverAndIsMarked(t *testing.T) {
	h, cb, _ := controlHarness(t)
	h.srv.opts.Backend = &coreControlBackend{controlBackend: cb}

	_, resp, err := h.dial("/api/v3/terminals/term_a/stream?instance=core%2Fdefault&mode=control&cols=60&rows=30", true)
	if err == nil || resp == nil || resp.StatusCode != 400 {
		t.Fatalf("takeover of a core terminal must be refused: err=%v resp=%v", err, resp)
	}
	var body struct {
		Instances []struct{ ID, Kind string } `json:"instances"`
	}
	if err := json.NewDecoder(h.get("/api/v3/bootstrap", h.token, nil).Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, in := range body.Instances {
		kinds[in.ID] = in.Kind
	}
	if kinds["core/default"] != "core" || kinds["default"] != "" {
		t.Fatalf("instance kinds = %v", kinds)
	}
}

type coreControlBackend struct{ *controlBackend }

func (c *coreControlBackend) Instances() ([]string, error) {
	return []string{"default", "core/default"}, nil
}
