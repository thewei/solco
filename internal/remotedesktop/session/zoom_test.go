package session

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// zoomCap is a winCap whose windows can be zoomed like the helper does: steps count per window, never below zero.
type zoomCap struct {
	*winCap
	mu       sync.Mutex
	steps    map[string]int
	fitCalls int
}

func (c *zoomCap) zoomOf(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.steps[id]
}

func newZoomCap(w *winCap) *zoomCap { return &zoomCap{winCap: w, steps: map[string]int{}} }

func (c *zoomCap) ZoomWindow(_ context.Context, id, dir string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if dir == protocol.ZoomNone {
		c.steps[id] = 0
		return 0, nil
	}
	n := c.steps[id]
	if dir == protocol.ZoomIn {
		n++
	} else if n > 0 {
		n--
	}
	c.steps[id] = n
	return n, nil
}

func (c *zoomCap) ZoomBook(context.Context, string, *int) (map[string]int, error) {
	return map[string]int{}, nil
}

func newZoomRig(t *testing.T, mode protocol.Mode) (*rig, *zoomCap) {
	t.Helper()
	var zc *zoomCap
	wc := &winCap{fakeCap: newFakeCap(), windows: []protocol.WindowInfo{
		{ID: "11", App: "Terminal", BundleID: "com.apple.Terminal", Title: "zsh", X: 100, Y: 100, Width: 500, Height: 800, OnScreen: true},
	}}
	zc = newZoomCap(wc)
	r := &rig{t: t, cap: wc.fakeCap, link: &fakeLink{}, end: make(chan protocol.ErrorCode, 1)}
	r.s = New(Config{
		ID: "s1", Device: protocol.DeviceInfo{ID: "d1", Name: "Phone"}, Mode: mode, Tier: protocol.TierStandard, Idle: true,
		Capturer: zc, OnEnd: func(c protocol.ErrorCode) { r.end <- c },
	})
	if _, err := r.s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.s.Attach(r.link)
	t.Cleanup(func() { r.s.Close(protocol.CodeSessionEnded) })
	return r, zc
}

func TestZoomStepsAreCountedAndToldToThePhone(t *testing.T) {
	r, zc := newZoomRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return r.cap.startCount() == 1 })
	r.s.OnControl(ctl("window.zoom", "dir", "in"))
	r.s.OnControl(ctl("window.zoom", "dir", "in"))
	waitFor(t, "two steps", func() bool { return r.s.State().Zoom == 1 || len(r.all("window.zoomed")) >= 2 })
	r.s.OnControl(ctl("window.zoom", "dir", "out"))
	waitFor(t, "one step", func() bool { return zc.zoomOf("11") == 1 })
	r.s.OnControl(ctl("window.zoom", "dir", "reset"))
	waitFor(t, "back to its own size", func() bool { return zc.zoomOf("11") == 0 })
}

func TestZoomIsGivenBackWhereverTheWindowIsLetGo(t *testing.T) {
	r, zc := newZoomRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return r.cap.startCount() == 1 })
	r.s.OnControl(ctl("window.zoom", "dir", "in"))
	waitFor(t, "zoomed", func() bool { return zc.zoomOf("11") == 1 })
	// A window zoomed without being fitted is still one to give back: the session ending restores it.
	r.s.Close(protocol.CodeSessionEnded)
	waitFor(t, "given back", func() bool { return zc.zoomOf("11") == 0 })
}

func TestViewOnlyCannotZoom(t *testing.T) {
	r, zc := newZoomRig(t, protocol.ModeViewOnly)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return r.cap.startCount() == 1 })
	r.s.OnControl(ctl("window.zoom", "dir", "in"))
	waitFor(t, "view_only", func() bool { return r.has("error:view_only") })
	if zc.zoomOf("11") != 0 {
		t.Fatalf("view-only zoomed the app to %d", zc.zoomOf("11"))
	}
}

func TestAnAppWithoutATextZoomSaysSo(t *testing.T) {
	var nz *noZoomCap
	wc := &winCap{fakeCap: newFakeCap(), windows: []protocol.WindowInfo{
		{ID: "11", App: "Notes", BundleID: "com.apple.Notes", X: 0, Y: 0, Width: 400, Height: 700, OnScreen: true},
	}}
	nz = &noZoomCap{wc}
	_ = nz
	r := &rig{t: t, cap: wc.fakeCap, link: &fakeLink{}, end: make(chan protocol.ErrorCode, 1)}
	r.s = New(Config{
		ID: "s1", Device: protocol.DeviceInfo{ID: "d1", Name: "Phone"}, Mode: protocol.ModeFullControl, Tier: protocol.TierStandard, Idle: true,
		Capturer: &appActionsOnly{wc}, OnEnd: func(c protocol.ErrorCode) { r.end <- c },
	})
	if _, err := r.s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.s.Attach(r.link)
	t.Cleanup(func() { r.s.Close(protocol.CodeSessionEnded) })
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("window.zoom", "dir", "in"))
	waitFor(t, "the phone is told", func() bool {
		return r.has("error:zoom_unavailable") && strings.Contains(string(r.lastOf("error")), "zoom_unavailable")
	})
}

// noZoomCap / appActionsOnly: a capturer without the text-size capability, so the session must refuse with zoom_unavailable.
type noZoomCap struct{ *winCap }

type appActionsOnly struct{ *winCap }

func (c *appActionsOnly) NewAppWindow(context.Context, string) (string, error) { return "", nil }
func (c *appActionsOnly) CloseWindow(context.Context, string) error            { return nil }
func (c *appActionsOnly) QuitApp(context.Context, string) (bool, error)        { return true, nil }
func (c *appActionsOnly) ForceQuitApp(context.Context, string) error           { return nil }

var _ platform.AppActions = (*appActionsOnly)(nil)

func (c *zoomCap) FitWindow(context.Context, string, float64, float64, platform.FitOptions) (platform.FitResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fitCalls++
	return platform.FitResult{}, nil
}

func (c *zoomCap) fitTotal() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fitCalls
}

// RestoreWindow is the helper's give-back: the frame and the text size both.
func (c *zoomCap) RestoreWindow(_ context.Context, id string) (protocol.RestoreOutcome, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	had := c.steps[id] != 0
	c.steps[id] = 0
	if !had {
		return protocol.RestoreNone, nil
	}
	return protocol.RestoreDone, nil
}

var _ platform.WindowFitter = (*zoomCap)(nil)

var _ platform.AppZoomer = (*zoomCap)(nil)

// Zooming the app's own text can also grow its window (Terminal widens its frame with the font — measured: 362×700 →
// 494×957 after five ⌘+). A fitted window is fitted again right after, so the extra room goes into the text and the
// picture stays the phone's width.
func TestZoomReFitsAFittedWindow(t *testing.T) {
	r, zc := newZoomRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return r.cap.startCount() == 1 })
	_ = zc
	r.s.OnControl(ctl("window.fit", "viewport", map[string]any{"w": 390, "h": 844, "scale": 3, "insets": map[string]any{"top": 0, "bottom": 0, "left": 0, "right": 0}}))
	waitFor(t, "fitted", func() bool { return r.s.State().Fitted })
	before := zc.fitTotal()
	r.s.OnControl(ctl("window.zoom", "dir", "in"))
	waitFor(t, "a second fit", func() bool { return zc.fitTotal() > before })
}

// The text size must survive a re-fit: `setDisplayLocked` rebuilds the state, and leaving Zoom out of it cleared the step
// count the phone reads on every fit — the panel said "the app's own size" while the app was three steps up (2026-11-16).
func TestTheTextSizeSurvivesAReFit(t *testing.T) {
	r, zc := newZoomRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return r.cap.startCount() == 1 })
	r.s.OnControl(ctl("window.fit", "viewport", map[string]any{"w": 390, "h": 844, "scale": 3, "insets": map[string]any{"top": 0, "bottom": 0, "left": 0, "right": 0}}))
	waitFor(t, "fitted", func() bool { return r.s.State().Fitted })
	r.s.OnControl(ctl("window.zoom", "dir", "in"))
	waitFor(t, "one step", func() bool { return r.s.State().Zoom == 1 })
	waitFor(t, "and still one step after the re-fit", func() bool { return zc.fitTotal() >= 2 && r.s.State().Zoom == 1 })
}
