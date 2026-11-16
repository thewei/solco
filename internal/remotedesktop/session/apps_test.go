package session

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// actionsCap is a winCap that also runs the App library's actions.
type actionsCap struct {
	*winCap
	newID    string
	newErr   error
	closed   []string
	quitOK   bool
	quitErr  error
	forced   []string
	closeErr error
}

func (c *actionsCap) NewAppWindow(_ context.Context, bundleID string) (string, error) {
	c.mu2.Lock()
	defer c.mu2.Unlock()
	c.opened = append(c.opened, bundleID)
	if c.newErr != nil {
		return "", c.newErr
	}
	id := c.newID
	if id == "" {
		id = "11"
	}
	// The window it made is on screen now: that is what the fit and the pointer go by.
	c.windows = append(c.windows, protocol.WindowInfo{ID: id, App: "Notes", BundleID: bundleID, X: 10, Y: 10, Width: 400, Height: 700, OnScreen: true})
	return id, nil
}

func (c *actionsCap) CloseWindow(_ context.Context, id string) error {
	c.mu2.Lock()
	defer c.mu2.Unlock()
	if c.closeErr != nil {
		return c.closeErr
	}
	c.closed = append(c.closed, id)
	return nil
}

func (c *actionsCap) QuitApp(_ context.Context, bundleID string) (bool, error) {
	c.mu2.Lock()
	defer c.mu2.Unlock()
	c.opened = append(c.opened, "quit:"+bundleID)
	return c.quitOK, c.quitErr
}

func (c *actionsCap) ForceQuitApp(_ context.Context, bundleID string) error {
	c.mu2.Lock()
	defer c.mu2.Unlock()
	c.forced = append(c.forced, bundleID)
	return nil
}

func newActionsRig(t *testing.T, mode protocol.Mode) (*rig, *actionsCap) {
	t.Helper()
	var ac *actionsCap
	wc := &winCap{fakeCap: newFakeCap(), windows: []protocol.WindowInfo{
		{ID: "11", App: "Notes", BundleID: "com.apple.Notes", Title: "Groceries", X: 100, Y: 100, Width: 500, Height: 800, OnScreen: true},
	}}
	ac = &actionsCap{winCap: wc}
	r := &rig{t: t, cap: wc.fakeCap, link: &fakeLink{}, end: make(chan protocol.ErrorCode, 1)}
	r.s = New(Config{
		ID: "s1", Device: protocol.DeviceInfo{ID: "d1", Name: "Phone"}, Mode: mode, Tier: protocol.TierStandard, Idle: true,
		Capturer: ac, OnEnd: func(c protocol.ErrorCode) { r.end <- c },
	})
	if _, err := r.s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.s.Attach(r.link)
	t.Cleanup(func() { r.s.Close(protocol.CodeSessionEnded) })
	return r, ac
}

func TestANewWindowIsMadeThroughTheAppAndShown(t *testing.T) {
	r, ac := newActionsRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return ac.startCount() == 1 })

	ac.mu2.Lock()
	ac.newID = "12"
	ac.mu2.Unlock()
	r.s.OnControl(ctl("app.new_window", "bundleId", "com.apple.Notes"))
	waitFor(t, "the new window is shown", func() bool {
		st := r.s.State()
		return st.Target == protocol.TargetWindow && st.Window != nil && st.Window.ID == "12"
	})
	if !r.has("app.opening") {
		t.Fatal("the phone was not told a window is being opened")
	}
	ac.mu2.Lock()
	opened := append([]string(nil), ac.opened...)
	ac.mu2.Unlock()
	if len(opened) != 1 || opened[0] != "com.apple.Notes" {
		t.Fatalf("opened %v", opened)
	}
}

func TestANewWindowTheAppRefusedSaysWhy(t *testing.T) {
	r, ac := newActionsRig(t, protocol.ModeFullControl)
	ac.newErr = protocol.Errf(protocol.CodeMenuItemUnavailable, "")
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return ac.startCount() == 1 })
	r.s.OnControl(ctl("app.new_window", "bundleId", "com.apple.Mail"))
	waitFor(t, "the phone learns it failed", func() bool { return r.has("app.open_failed") })
}

func TestClosingAWindowPressesItsOwnButton(t *testing.T) {
	r, ac := newActionsRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("window.close", "windowId", "12"))
	waitFor(t, "closed", func() bool { return r.has("window.closed") })
	ac.mu2.Lock()
	closed := append([]string(nil), ac.closed...)
	ac.mu2.Unlock()
	if len(closed) != 1 || closed[0] != "12" {
		t.Fatalf("closed %v", closed)
	}
	if r.has("window.gone") {
		t.Fatal("the phone was told the window is gone before the Mac said so")
	}
}

func TestAWindowThatWillNotCloseSaysTheAppIsStuck(t *testing.T) {
	r, ac := newActionsRig(t, protocol.ModeFullControl)
	ac.closeErr = protocol.Errf(protocol.CodeWindowUnresponsive, "")
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("window.close", "windowId", "12"))
	waitFor(t, "the refusal reaches the phone", func() bool { return r.has("error:window_unresponsive") })
}

func TestQuittingAnAppSaysWhetherItWent(t *testing.T) {
	r, ac := newActionsRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	for _, tc := range []struct {
		name string
		quit bool
		want string
	}{
		{"still running (a save dialog is up)", false, "app.quit"},
		{"gone", true, "app.quit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ac.quitOK = tc.quit
			r.s.OnControl(ctl("app.quit", "bundleId", "com.apple.Notes"))
			waitFor(t, "the answer", func() bool {
				return r.has(tc.want) && strings.Contains(string(r.lastOf("app.quit")), `"quit":`+map[bool]string{true: "true", false: "false"}[tc.quit])
			})
		})
	}
}

func TestForcingAQuitGoesThroughTheForcedCall(t *testing.T) {
	r, ac := newActionsRig(t, protocol.ModeFullControl)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("app.quit", "bundleId", "com.apple.Notes", "force", true))
	waitFor(t, "forced", func() bool {
		ac.mu2.Lock()
		defer ac.mu2.Unlock()
		return len(ac.forced) == 1 && ac.forced[0] == "com.apple.Notes"
	})
}

func TestViewOnlyCanNeitherCloseNorQuitNorMakeAWindow(t *testing.T) {
	r, ac := newActionsRig(t, protocol.ModeViewOnly)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("window.close", "windowId", "12"))
	r.s.OnControl(ctl("app.quit", "bundleId", "com.apple.Notes"))
	r.s.OnControl(ctl("app.new_window", "bundleId", "com.apple.Notes"))
	waitFor(t, "three refusals", func() bool { return len(r.all("error:view_only")) == 3 })
	ac.mu2.Lock()
	closed, opened := len(ac.closed), len(ac.opened)
	ac.mu2.Unlock()
	if closed != 0 || opened != 0 {
		t.Fatalf("view-only acted on the Mac: closed=%d opened=%d", closed, opened)
	}
}

func TestABackendWithoutTheActionsSaysSo(t *testing.T) {
	// A capturer that offers windows but not the App library's actions (an older helper).
	r, wc := newWinRig(t, protocol.ModeFullControl, true)
	_ = wc
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("window.close", "windowId", "12"))
	waitFor(t, "windows_unavailable", func() bool { return r.has("error:windows_unavailable") })
}

var _ platform.AppActions = (*actionsCap)(nil)

// all: every message of one type the Mac sent (the refusals of a batch are counted, not just noticed).
func (r *rig) all(typ string) [][]byte {
	r.link.mu.Lock()
	defer r.link.mu.Unlock()
	var out [][]byte
	for _, raw := range r.link.ctrl {
		var e struct{ Type, Code string }
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if e.Type == typ || (e.Code != "" && e.Type+":"+e.Code == typ) {
			out = append(out, raw)
		}
	}
	return out
}
