package session

import (
	"testing"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

func regionMsg(r *protocol.Region) []byte {
	m := map[string]any{"type": "view.region"}
	if r != nil {
		m["region"] = r
	}
	return mustJSON(m)
}

func connectedRegionRig(t *testing.T, mode protocol.Mode) *rig {
	t.Helper()
	r := newRig(t, mode)
	r.cap.regionOK = true
	r.connect()
	return r
}

func TestRegionRestartsTheCaptureOnTheBlockAtItsOwnSize(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	full := r.s.State()
	want := protocol.Region{X: 0.25, Y: 0.25, W: 0.5, H: 0.5}
	r.s.OnControl(regionMsg(&want))
	waitFor(t, "capture restarted on the block", func() bool { return r.cap.startCount() == 2 })

	cfg := r.cap.lastStart()
	if cfg.Region == nil || *cfg.Region != want {
		t.Fatalf("capture must carry the block: %+v", cfg.Region)
	}
	spec := protocol.Specs[protocol.TierStandard].WithFPS(0)
	wantW, wantH := spec.RegionSize(r.cap.displays[0], want)
	if cfg.Width != wantW || cfg.Height != wantH {
		t.Fatalf("capture size %dx%d, want the block's %dx%d", cfg.Width, cfg.Height, wantW, wantH)
	}
	st := r.s.State()
	if st.Region == nil || *st.Region != want {
		t.Fatalf("state must publish the block: %+v", st.Region)
	}
	if st.FrameWidth != wantW || st.FrameHeight != wantH {
		t.Fatalf("state must tell the phone the frame's pixel size %dx%d, got %dx%d", wantW, wantH, st.FrameWidth, st.FrameHeight)
	}
	// the picture taps and the letterbox are laid out on does not change with the block
	if st.Width != full.Width || st.Height != full.Height {
		t.Fatalf("state size moved from %dx%d to %dx%d", full.Width, full.Height, st.Width, st.Height)
	}
	waitFor(t, "state announced", func() bool {
		n := 0
		for _, ty := range r.link.types() {
			if ty == "session.state" {
				n++
			}
		}
		return n >= 2
	})
}

func TestRegionTwiceTheSameDoesNotRestartAgain(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	b := protocol.Region{X: 0.1, Y: 0.1, W: 0.4, H: 0.6}
	r.s.OnControl(regionMsg(&b))
	waitFor(t, "first restart", func() bool { return r.cap.startCount() == 2 })
	r.s.OnControl(regionMsg(&b))
	b.X += 0.00001 // below what the phone's snapping can tell apart
	r.s.OnControl(regionMsg(&b))
	r.s.OnControl(mustJSON(map[string]any{"type": "ping", "t": 1})) // a message after them both has been handled
	waitFor(t, "pong", func() bool { return len(r.link.types()) > 0 })
	time.Sleep(150 * time.Millisecond) // a restart, if one wrongly started, has begun by now
	if got := r.cap.startCount(); got != 2 {
		t.Fatalf("an unchanged block restarted the capture: %d starts", got)
	}
}

func TestRegionNoneGoesBackToTheWholePicture(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	full := r.s.State()
	b := protocol.Region{X: 0.2, Y: 0.2, W: 0.3, H: 0.3}
	r.s.OnControl(regionMsg(&b))
	waitFor(t, "block", func() bool { return r.cap.startCount() == 2 })
	r.s.OnControl(regionMsg(nil))
	waitFor(t, "whole picture", func() bool { return r.cap.startCount() == 3 })
	cfg := r.cap.lastStart()
	if cfg.Region != nil || cfg.Width != full.Width || cfg.Height != full.Height {
		t.Fatalf("whole picture expected: %+v", cfg)
	}
	if st := r.s.State(); st.Region != nil || st.FrameWidth != 0 || st.FrameHeight != 0 {
		t.Fatalf("state still names a block: %+v %dx%d", st.Region, st.FrameWidth, st.FrameHeight)
	}
	// a block that covers everything is the whole picture, not a region
	r.s.OnControl(regionMsg(&protocol.Region{X: 0, Y: 0, W: 1, H: 1}))
	r.s.OnControl(mustJSON(map[string]any{"type": "ping", "t": 2}))
	waitFor(t, "pong", func() bool { return len(r.link.types()) > 1 })
	time.Sleep(150 * time.Millisecond)
	if r.cap.startCount() != 3 {
		t.Fatalf("the full block must not restart anything: %d starts", r.cap.startCount())
	}
}

func TestRegionIsRefusedWhenMalformedAndIgnoredWithoutHelperSupport(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	r.s.OnControl(regionMsg(&protocol.Region{X: 0.8, Y: 0, W: 0.5, H: 0.5})) // runs off the picture
	waitFor(t, "bad_request", func() bool {
		for _, ty := range r.link.types() {
			if ty == "error:bad_request" {
				return true
			}
		}
		return false
	})
	if r.cap.startCount() != 1 {
		t.Fatalf("a malformed block restarted the capture")
	}

	old := newRig(t, protocol.ModeFullControl) // a helper that never announced capture.region
	old.connect()
	old.s.OnControl(regionMsg(&protocol.Region{X: 0.2, Y: 0.2, W: 0.3, H: 0.3}))
	old.s.OnControl(mustJSON(map[string]any{"type": "ping", "t": 3}))
	waitFor(t, "pong", func() bool { return len(old.link.types()) > 1 })
	time.Sleep(150 * time.Millisecond)
	if old.cap.startCount() != 1 {
		t.Fatal("an older helper would stretch the whole picture into the block's frame: the session must not ask it")
	}
}

func TestRegionIsDroppedWhenTheGeometryChanges(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	b := protocol.Region{X: 0.1, Y: 0.1, W: 0.4, H: 0.4}
	r.s.OnControl(regionMsg(&b))
	waitFor(t, "block", func() bool { return r.cap.startCount() == 2 })

	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "high"}))
	waitFor(t, "tier restart", func() bool { return r.cap.startCount() == 3 })
	if cfg := r.cap.lastStart(); cfg.Region != nil {
		t.Fatalf("a tier change changes the picture's pixels: the block must go, got %+v", cfg.Region)
	}
	if r.s.State().Region != nil {
		t.Fatal("state must not keep a stale block")
	}

	r.s.OnControl(regionMsg(&b))
	waitFor(t, "block again", func() bool { return r.cap.startCount() == 4 })
	r.s.OnControl(mustJSON(map[string]any{"type": "display.select", "displayId": "2"}))
	waitFor(t, "display restart", func() bool { return r.cap.startCount() == 5 })
	if cfg := r.cap.lastStart(); cfg.Region != nil || cfg.DisplayID != "2" {
		t.Fatalf("another display starts whole: %+v", cfg)
	}
}

func TestRegionWorksInAViewOnlySession(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeViewOnly)
	r.s.OnControl(regionMsg(&protocol.Region{X: 0.3, Y: 0.3, W: 0.3, H: 0.3}))
	waitFor(t, "block", func() bool { return r.cap.startCount() == 2 })
	if r.cap.lastStart().Region == nil {
		t.Fatal("a region is a view, not input: view-only sessions may ask")
	}
}

func TestRegionOfTheSameSizeMovesTheRunningCaptureWithoutRestarting(t *testing.T) {
	r := newRig(t, protocol.ModeFullControl)
	r.cap.regionOK, r.cap.moveOK = true, true
	r.connect()
	a := protocol.Region{X: 0.1, Y: 0.1, W: 0.4, H: 0.6}
	r.s.OnControl(regionMsg(&a))
	waitFor(t, "first block restarts the capture", func() bool { return r.cap.startCount() == 2 })
	frame := r.s.State()

	b := protocol.Region{X: 0.35, Y: 0.25, W: 0.4, H: 0.6} // a pan: the same size, elsewhere
	r.s.OnControl(regionMsg(&b))
	waitFor(t, "block moved live", func() bool { return len(r.cap.moved()) == 1 })
	waitFor(t, "state follows", func() bool { st := r.s.State(); return st.Region != nil && *st.Region == b })
	time.Sleep(100 * time.Millisecond)
	if got := r.cap.startCount(); got != 2 {
		t.Fatalf("a pan restarted the capture (%d starts)", got)
	}
	if m := r.cap.moved(); m[0] != b {
		t.Fatalf("helper was told %+v, want %+v", m[0], b)
	}
	if st := r.s.State(); st.FrameWidth != frame.FrameWidth || st.FrameHeight != frame.FrameHeight {
		t.Fatalf("the frame size changed on a pan: %dx%d -> %dx%d", frame.FrameWidth, frame.FrameHeight, st.FrameWidth, st.FrameHeight)
	}

	// another size is another frame: that one restarts
	c := protocol.Region{X: 0.2, Y: 0.2, W: 0.3, H: 0.3}
	r.s.OnControl(regionMsg(&c))
	waitFor(t, "a resized block restarts", func() bool { return r.cap.startCount() == 3 })
	if len(r.cap.moved()) != 1 {
		t.Fatalf("a resized block must not be a live move: %v", r.cap.moved())
	}
}

func TestRegionMoveFallsBackToARestartWhenTheHelperCannotOrFails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		moveOK bool
		err    error
	}{
		{"old helper without the move capability", false, nil},
		{"the move fails", true, protocol.Errf(protocol.CodeInternal, "boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, protocol.ModeFullControl)
			r.cap.regionOK, r.cap.moveOK, r.cap.moveErr = true, tc.moveOK, tc.err
			r.connect()
			a := protocol.Region{X: 0.1, Y: 0.1, W: 0.4, H: 0.6}
			r.s.OnControl(regionMsg(&a))
			waitFor(t, "first block", func() bool { return r.cap.startCount() == 2 })
			b := protocol.Region{X: 0.4, Y: 0.2, W: 0.4, H: 0.6}
			r.s.OnControl(regionMsg(&b))
			waitFor(t, "a pan restarts the capture instead", func() bool { return r.cap.startCount() == 3 })
			if cfg := r.cap.lastStart(); cfg.Region == nil || *cfg.Region != b {
				t.Fatalf("the restart must carry the new block: %+v", cfg.Region)
			}
		})
	}
}

func nativeMsg() []byte { return mustJSON(map[string]any{"type": "view.region", "native": true}) }

func TestNativeAsksForTheWholePictureAtTheDisplaysOwnPixels(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "standard", "fps": 60}))
	waitFor(t, "fps restart", func() bool { return r.cap.startCount() == 2 })
	full := r.s.State()

	r.s.OnControl(nativeMsg())
	waitFor(t, "native restart", func() bool { return r.cap.startCount() == 3 })
	cfg := r.cap.lastStart()
	nw, nh := protocol.NativeSize(r.cap.displays[0])
	if cfg.Region != nil || cfg.Width != nw || cfg.Height != nh {
		t.Fatalf("capture must be the whole picture at %dx%d: %+v", nw, nh, cfg)
	}
	if cfg.FPS != 30 || cfg.BitrateKbps <= protocol.Specs[protocol.TierStandard].BitrateKbps {
		t.Fatalf("native runs at 30 fps with the bigger frame's bitrate, got %d fps %d kbps", cfg.FPS, cfg.BitrateKbps)
	}
	st := r.s.State()
	if !st.Native || st.Region != nil || st.FrameWidth != nw || st.FrameHeight != nh || st.FPS != 30 {
		t.Fatalf("state must say native at %dx%d: %+v", nw, nh, st)
	}
	if st.Width != full.Width || st.Height != full.Height {
		t.Fatalf("the picture taps are laid out on must not move: %dx%d -> %dx%d", full.Width, full.Height, st.Width, st.Height)
	}

	// none returns to the tier's frame and the chosen 60 fps
	r.s.OnControl(regionMsg(nil))
	waitFor(t, "back to the tier", func() bool { return r.cap.startCount() == 4 })
	cfg = r.cap.lastStart()
	if cfg.Width != full.Width || cfg.Height != full.Height || cfg.FPS != 60 {
		t.Fatalf("leaving native must restore the tier frame at 60 fps: %+v", cfg)
	}
	if st := r.s.State(); st.Native || st.FrameWidth != 0 {
		t.Fatalf("state still native: %+v", st)
	}
}

func TestNativeAndABlockReplaceEachOtherAndAGeometryChangeDropsNative(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	r.s.OnControl(nativeMsg())
	waitFor(t, "native", func() bool { return r.cap.startCount() == 2 })
	b := protocol.Region{X: 0.1, Y: 0.1, W: 0.4, H: 0.4}
	r.s.OnControl(regionMsg(&b))
	waitFor(t, "block", func() bool { return r.cap.startCount() == 3 })
	if cfg := r.cap.lastStart(); cfg.Region == nil || r.s.State().Native {
		t.Fatalf("a block replaces native: %+v native=%v", cfg.Region, r.s.State().Native)
	}
	r.s.OnControl(nativeMsg())
	waitFor(t, "native again", func() bool { return r.cap.startCount() == 4 })
	if cfg := r.cap.lastStart(); cfg.Region != nil {
		t.Fatalf("native replaces the block: %+v", cfg.Region)
	}
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "high"}))
	waitFor(t, "tier restart", func() bool { return r.cap.startCount() == 5 })
	if st := r.s.State(); st.Native || st.FrameWidth != 0 {
		t.Fatalf("a tier change changes the picture's pixels: native must go, got %+v", st)
	}
}

func TestNativeIsIgnoredWithoutHelperSupport(t *testing.T) {
	old := newRig(t, protocol.ModeFullControl)
	old.connect()
	old.s.OnControl(nativeMsg())
	old.s.OnControl(mustJSON(map[string]any{"type": "ping", "t": 4}))
	waitFor(t, "pong", func() bool { return len(old.link.types()) > 1 })
	time.Sleep(150 * time.Millisecond)
	if old.cap.startCount() != 1 {
		t.Fatal("a Mac that did not announce region support must not be asked for native")
	}
}

func TestNativeIsNotAskedOfADisplayWhoseTierFrameAlreadyIsItsPixels(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	r.s.OnControl(mustJSON(map[string]any{"type": "display.select", "displayId": "2"})) // 1920x1080 panel: the standard tier is its own pixels
	waitFor(t, "display restart", func() bool { return r.cap.startCount() == 2 })
	r.s.OnControl(nativeMsg())
	r.s.OnControl(mustJSON(map[string]any{"type": "ping", "t": 5}))
	waitFor(t, "pong", func() bool { return len(r.link.types()) > 1 })
	time.Sleep(150 * time.Millisecond)
	if r.cap.startCount() != 2 || r.s.State().Native {
		t.Fatalf("native on a panel the tier already shows 1:1 only restarts the capture: %d starts", r.cap.startCount())
	}
}

func TestTheWholeDisplayReportsItsPointWidthToTheScrollScale(t *testing.T) {
	r := connectedRegionRig(t, protocol.ModeFullControl)
	if got := r.s.State().PointWidth; got != 1440 {
		t.Fatalf("pointWidth %v, want the display's 1440", got)
	}
	r.s.OnControl(nativeMsg()) // a bigger frame of the same picture: the scale does not move with it
	waitFor(t, "native restart", func() bool { return r.cap.startCount() == 2 })
	if got := r.s.State().PointWidth; got != 1440 {
		t.Fatalf("native changed pointWidth to %v", got)
	}
}
