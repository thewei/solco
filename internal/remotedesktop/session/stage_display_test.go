package session

import (
	"context"
	"sync"
	"testing"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// stageCap is a capturer that can make the Stage as a display, and lists it while it exists.
type stageCap struct {
	*fakeCap
	mu       sync.Mutex
	live     bool
	noReal   bool // a Mac with no screen at all
	refuse   bool
	ensured  int
	released int
}

var theStage = protocol.DisplayInfo{ID: "9", Name: "Stage", X: 3360, Y: 0, Width: 1400, Height: 2800, PixelWidth: 2800, PixelHeight: 5600, Scale: 2, Stage: true}

func (c *stageCap) Displays(ctx context.Context) ([]protocol.DisplayInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var list []protocol.DisplayInfo
	if !c.noReal {
		list = append(list, c.fakeCap.displays...)
	}
	if c.live {
		list = append(list, theStage)
	}
	return list, nil
}

func (c *stageCap) EnsureStage(context.Context) (protocol.DisplayInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refuse {
		return protocol.DisplayInfo{}, protocol.Errf(protocol.CodeStageUnavailable, "")
	}
	c.live = true
	c.ensured++
	return theStage, nil
}

func (c *stageCap) ReleaseStage(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live = false
	c.released++
	return nil
}

func (c *stageCap) counts() (ensured, released int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ensured, c.released
}

func newStageRig(t *testing.T, sc *stageCap, stage func() bool) *rig {
	t.Helper()
	sc.fakeCap = newFakeCap()
	r := &rig{t: t, cap: sc.fakeCap, link: &fakeLink{}, end: make(chan protocol.ErrorCode, 1)}
	r.s = New(Config{
		ID: "s1", Device: protocol.DeviceInfo{ID: "d1", Name: "Phone"}, Mode: protocol.ModeFullControl, Tier: protocol.TierStandard,
		Capturer: sc, OnEnd: func(c protocol.ErrorCode) { r.end <- c }, Stage: stage,
	})
	if _, err := r.s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.s.Attach(r.link)
	t.Cleanup(func() { r.s.Close(protocol.CodeSessionEnded) })
	return r
}

func stageEntries(st protocol.SessionState) (ids []string) {
	for _, d := range st.Displays {
		if d.Stage {
			ids = append(ids, d.ID)
		}
	}
	return ids
}

func TestTheStageIsOfferedAsADisplayOnlyWhenTheOwnerAllowedIt(t *testing.T) {
	on := newStageRig(t, &stageCap{}, func() bool { return true })
	if got := stageEntries(on.s.State()); len(got) != 1 || got[0] != protocol.StageDisplayID {
		t.Fatalf("stage entries = %v, want just the offer", got)
	}
	off := newStageRig(t, &stageCap{}, func() bool { return false })
	if got := stageEntries(off.s.State()); len(got) != 0 {
		t.Fatalf("stage entries = %v with the switch off", got)
	}
}

func TestPickingTheStageMakesItAndShowsItPhoneShapedUnderItsRealId(t *testing.T) {
	sc := &stageCap{}
	r := newStageRig(t, sc, func() bool { return true })
	r.connect()
	r.s.OnControl(ctl("display.select", "displayId", protocol.StageDisplayID))
	waitFor(t, "stage shown", func() bool { return r.s.State().DisplayID == "9" })
	st := r.s.State()
	if got := stageEntries(st); len(got) != 1 || got[0] != "9" {
		t.Fatalf("stage entries = %v, want the real one only", got)
	}
	if st.Width >= st.Height {
		t.Fatalf("video %dx%d: the Stage is tall like a phone", st.Width, st.Height)
	}
	if e, _ := sc.counts(); e != 1 {
		t.Fatalf("ensured %d times", e)
	}
	// Looking at another display lets the Stage go.
	r.s.OnControl(ctl("display.select", "displayId", "1"))
	waitFor(t, "stage released", func() bool { _, rel := sc.counts(); return rel == 1 })
	if r.s.State().DisplayID != "1" {
		t.Fatalf("display = %q", r.s.State().DisplayID)
	}
}

func TestAMacWithNoScreenStartsOnTheStage(t *testing.T) {
	sc := &stageCap{noReal: true}
	r := newStageRig(t, sc, func() bool { return true })
	if got := r.s.State().DisplayID; got != "9" {
		t.Fatalf("display = %q, want the Stage", got)
	}
	if e, _ := sc.counts(); e != 1 {
		t.Fatalf("ensured %d times", e)
	}
}

func TestAMacThatRefusesTheStageStopsOfferingIt(t *testing.T) {
	sc := &stageCap{refuse: true}
	r := newStageRig(t, sc, func() bool { return true })
	r.connect()
	r.s.OnControl(ctl("display.select", "displayId", protocol.StageDisplayID))
	waitFor(t, "refusal", func() bool { return r.errorCode() == string(protocol.CodeStageUnavailable) })
	if r.s.State().DisplayID != "1" {
		t.Fatalf("display = %q, want to stay on the main one", r.s.State().DisplayID)
	}
	r.s.onDisplaysChanged(sc.fakeCap.displays)
	if got := stageEntries(r.s.State()); len(got) != 0 {
		t.Fatalf("stage entries = %v after a refusal", got)
	}
}

func TestTheFrontAppIsToldToAFullControlPhoneOnceAndOnlyAsABundleId(t *testing.T) {
	r := newRig(t, protocol.ModeFullControl)
	r.connect()
	r.cap.events <- platform.Event{Kind: platform.EventFrontApp, BundleID: "com.apple.Safari"}
	waitFor(t, "front app", func() bool { return r.s.State().FrontApp == "com.apple.Safari" })
	n := len(r.link.types())
	r.cap.events <- platform.Event{Kind: platform.EventFrontApp, BundleID: "com.apple.Safari"} // not a change
	r.cap.events <- platform.Event{Kind: platform.EventFrontApp, BundleID: "com.apple.finder"}
	waitFor(t, "second app", func() bool { return r.s.State().FrontApp == "com.apple.finder" })
	if got := len(r.link.types()) - n; got != 1 {
		t.Fatalf("%d messages for one change", got)
	}
	// A display switch rebuilds the state; the front app must survive it.
	r.s.OnControl(ctl("display.select", "displayId", "2"))
	waitFor(t, "switched", func() bool { return r.s.State().DisplayID == "2" })
	if got := r.s.State().FrontApp; got != "com.apple.finder" {
		t.Fatalf("front app after a display switch = %q", got)
	}
}

func TestAViewOnlyPhoneIsNotToldWhichAppIsInFront(t *testing.T) {
	r := newRig(t, protocol.ModeViewOnly)
	r.connect()
	r.cap.events <- platform.Event{Kind: platform.EventFrontApp, BundleID: "com.apple.Safari"}
	r.cap.events <- platform.Event{Kind: platform.EventDisplaysChanged, Displays: r.cap.displays} // an event after it, to know it was handled
	waitFor(t, "events handled", func() bool { return len(r.cap.events) == 0 })
	if got := r.s.State().FrontApp; got != "" {
		t.Fatalf("a view-only state says %q", got)
	}
}

func TestSixtyFpsIsAnIndependentChoiceAndKeepsTheResolution(t *testing.T) {
	r := newRig(t, protocol.ModeFullControl)
	r.connect()
	std := protocol.Specs[protocol.TierStandard]
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "standard", "fps": 60}))
	waitFor(t, "restart for 60 fps", func() bool { return r.cap.startCount() == 2 })
	cfg := r.cap.lastStart()
	if cfg.FPS != 60 || cfg.BitrateKbps != std.BitrateKbps*3/2 || cfg.Height != 1080 {
		t.Fatalf("60 fps capture = %+v, want 60 fps, 1.5× the tier's bitrate, the tier's height", cfg)
	}
	if got := r.s.State().FPS; got != 60 {
		t.Fatalf("state fps = %d", got)
	}
	// A tier change without fps keeps the 60; naming 30 goes back.
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "smooth"}))
	waitFor(t, "restart for tier", func() bool { return r.cap.startCount() == 3 })
	if cfg := r.cap.lastStart(); cfg.FPS != 60 || cfg.Height != 720 {
		t.Fatalf("smooth at 60 = %+v", cfg)
	}
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "smooth", "fps": 30}))
	waitFor(t, "restart for 30", func() bool { return r.cap.startCount() == 4 })
	if cfg := r.cap.lastStart(); cfg.FPS != 30 || cfg.BitrateKbps != protocol.Specs[protocol.TierSmooth].BitrateKbps {
		t.Fatalf("back to 30 = %+v", cfg)
	}
	// The same request again does not restart the capture, and a frame rate the Mac does not offer is refused.
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "smooth", "fps": 30}))
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "smooth", "fps": 120}))
	waitFor(t, "bad_request", func() bool { return r.errorCode() == string(protocol.CodeBadRequest) })
	if r.cap.startCount() != 4 {
		t.Fatalf("capture restarted %d times", r.cap.startCount())
	}
}

func TestSixtyFpsRaisesTheBitrateCeilingTheCongestionEstimateWorksUnder(t *testing.T) {
	r := newRig(t, protocol.ModeFullControl)
	r.connect()
	r.s.OnControl(mustJSON(map[string]any{"type": "quality.set", "tier": "standard", "fps": 60}))
	waitFor(t, "60 fps", func() bool { return r.cap.startCount() == 2 })
	r.s.OnBandwidth(2000)
	if got := r.cap.tuned(); len(got) != 1 || got[0] != 1700 {
		t.Fatalf("a weak link still decides at 60 fps: %v", got)
	}
	spec := protocol.Specs[protocol.TierStandard].WithFPS(60)
	if got := protocol.AdaptBitrateFor(spec, 100000); got != 7500 {
		t.Fatalf("a roomy link at 60 fps = %d, want 7500", got)
	}
}
