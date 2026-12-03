package session

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// ---- the glide's physics (Snug's numbers) ----

func TestAFlickSlowerThanTheThresholdDoesNotGlide(t *testing.T) {
	if newMomentum(0, 200) != nil || newMomentum(120, 120) != nil {
		t.Fatal("a flick at or under 200 pt/s glided")
	}
	if newMomentum(0, 201) == nil {
		t.Fatal("a flick over 200 pt/s did not glide")
	}
	if newMomentum(math.NaN(), 900) != nil || newMomentum(math.Inf(1), 0) != nil {
		t.Fatal("a non-finite speed glided")
	}
}

func TestTheGlideBeginsOnceThenContinuesAndDecaysPerFrame(t *testing.T) {
	m := newMomentum(0, 600)
	dx, dy, phase, ok := m.next()
	if !ok || phase != protocol.ScrollMomBegin || dx != 0 || math.Abs(dy-600*0.95/60) > 1e-9 {
		t.Fatalf("first frame = %v %v %q %v, want begin with 600·0.95/60", dx, dy, phase, ok)
	}
	_, dy2, phase2, _ := m.next()
	if phase2 != protocol.ScrollMomContinue || math.Abs(dy2-600*0.95*0.95/60) > 1e-9 {
		t.Fatalf("second frame = %v %q", dy2, phase2)
	}
}

func TestTheGlideStopsUnderTheStopSpeedAndAHardFlickIsCapped(t *testing.T) {
	m := newMomentum(0, 250)
	frames := 0
	for {
		if _, _, _, ok := m.next(); !ok {
			break
		}
		frames++
		if frames > 1000 {
			t.Fatal("the glide never stopped")
		}
	}
	// 250 · 0.95ⁿ < 40 at n = 36: the last frame that moves is the 35th.
	if frames != 35 {
		t.Fatalf("a 250 pt/s flick glided %d frames, want 35", frames)
	}
	hard := newMomentum(30000, 40000)
	if got := math.Hypot(hard.vx, hard.vy); math.Abs(got-protocol.MaxFlingSpeed) > 1e-6 {
		t.Fatalf("a hard flick left at %v pt/s, want the %v cap", got, protocol.MaxFlingSpeed)
	}
	if hard.vx/hard.vy-0.75 > 1e-9 {
		t.Fatal("the cap changed the direction")
	}
}

func TestTheWheelCarriesTheRemainderSoASlowTailStillMoves(t *testing.T) {
	var w wheel
	total := 0
	for i := 0; i < 10; i++ {
		_, iy := w.step(0, 0.4)
		if iy < 0 || iy > 1 {
			t.Fatalf("step %d moved %d points", i, iy)
		}
		total += iy
	}
	if total != 4 {
		t.Fatalf("ten 0.4-point frames moved %d points, want 4", total)
	}
}

// ---- the measurement ----

func TestGapStatsAreOrderedAndHandleNoSamples(t *testing.T) {
	if s := summarize(nil); s.N != 0 || s.Max != 0 {
		t.Fatalf("empty = %+v", s)
	}
	var gaps []time.Duration
	for i := 1; i <= 100; i++ {
		gaps = append(gaps, time.Duration(i)*time.Millisecond)
	}
	s := summarize(gaps)
	if s.N != 100 || s.P50 != 51*time.Millisecond || s.P95 != 96*time.Millisecond || s.Max != 100*time.Millisecond {
		t.Fatalf("stats = %+v", s)
	}
}

func TestAFingerGestureCountsWhatTheOrderRuleDropped(t *testing.T) {
	var f fingerScroll
	f.drop() // before any gesture: nothing to count
	t0 := time.Unix(100, 0)
	f.begin(t0)
	f.arrive(t0.Add(16 * time.Millisecond))
	f.arrive(t0.Add(48 * time.Millisecond))
	f.drop()
	if len(f.gaps) != 2 || f.gaps[1] != 32*time.Millisecond || f.stale != 1 {
		t.Fatalf("gesture = %+v", f)
	}
}

// ---- the session ----

// glideRig is a window-mode session with the target chosen, ready for scroll events.
func glideRig(t *testing.T) (*rig, *fakeInput) {
	t.Helper()
	r, wc := newWinRig(t, protocol.ModeFullControl, true)
	r.s.OnLinkState(LinkConnected)
	r.s.OnControl(ctl("target.select", "kind", "window", "id", "11"))
	waitFor(t, "window capture", func() bool { return wc.startCount() == 1 })
	return r, wc.in
}

func momentumLines(in *fakeInput) (begin, cont, end int) {
	for _, l := range in.snapshot() {
		switch {
		case strings.HasSuffix(l, "momentum:begin"):
			begin++
		case strings.HasSuffix(l, "momentum:continue"):
			cont++
		case strings.HasSuffix(l, "momentum:end"):
			end++
		}
	}
	return
}

func TestTheMacRunsTheGlideAfterAFlick(t *testing.T) {
	r, in := glideRig(t)
	r.s.OnControl(ctl("pointer.scroll", "seq", 1, "dx", 0, "dy", 0, "phase", "began"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 2, "dx", 0, "dy", 30, "phase", "changed"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 3, "dx", 0, "dy", 0, "phase", "ended", "vx", 0, "vy", 250))
	waitFor(t, "the glide settles", func() bool { _, _, end := momentumLines(in); return end == 1 })
	begin, cont, end := momentumLines(in)
	if begin != 1 || cont < 20 || end != 1 {
		t.Fatalf("momentum begin/continue/end = %d/%d/%d, want 1/≥20/1", begin, cont, end)
	}
	// the finger gesture closed before the first glide frame, and the glide's end is the last thing posted
	log := in.snapshot()
	ended, first := -1, -1
	for i, l := range log {
		if l == "scroll 0,0 ended" {
			ended = i
		}
		if first < 0 && strings.HasSuffix(l, "momentum:begin") {
			first = i
		}
	}
	if ended < 0 || first < ended || log[len(log)-1] != "scroll 0,0 momentum:end" {
		t.Fatalf("order = %v", log)
	}
}

func TestAFlickWithoutSpeedGlidesNowhere(t *testing.T) {
	r, in := glideRig(t)
	r.s.OnControl(ctl("pointer.scroll", "seq", 1, "dx", 0, "dy", 0, "phase", "began"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 2, "dx", 0, "dy", 0, "phase", "ended", "vx", 0, "vy", 90))
	waitFor(t, "ended", func() bool { return in.count("scroll 0,0 ended") == 1 })
	time.Sleep(80 * time.Millisecond)
	if b, c, e := momentumLines(in); b+c+e != 0 {
		t.Fatalf("a slow lift glided: %v", in.snapshot())
	}
}

func TestAFingerOnAGlidingPageStopsItWithOneEnd(t *testing.T) {
	r, in := glideRig(t)
	r.s.OnControl(ctl("pointer.scroll", "seq", 1, "dx", 0, "dy", 0, "phase", "began"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 2, "dx", 0, "dy", 0, "phase", "ended", "vx", 0, "vy", 2000))
	waitFor(t, "glide under way", func() bool { b, c, _ := momentumLines(in); return b == 1 && c >= 3 })
	r.s.OnControl(ctl("pointer.scroll", "seq", 3, "dx", 0, "dy", 0, "momentum", "end")) // the phone's stop
	waitFor(t, "stopped", func() bool { _, _, e := momentumLines(in); return e == 1 })
	time.Sleep(80 * time.Millisecond)
	b, c, e := momentumLines(in)
	r.s.OnControl(ctl("pointer.scroll", "seq", 4, "dx", 0, "dy", 0, "phase", "began"))
	time.Sleep(50 * time.Millisecond)
	b2, c2, e2 := momentumLines(in)
	if e != 1 || b2 != b || c2 != c || e2 != 1 {
		t.Fatalf("after the stop: %d/%d/%d, then %d/%d/%d — frames or a second end went out", b, c, e, b2, c2, e2)
	}
}

func TestNewFingersTakeOverFromAGlideEvenWithoutAStop(t *testing.T) {
	r, in := glideRig(t)
	r.s.OnControl(ctl("pointer.scroll", "seq", 1, "dx", 0, "dy", 0, "phase", "began"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 2, "dx", 0, "dy", 0, "phase", "ended", "vx", 0, "vy", 2000))
	waitFor(t, "glide under way", func() bool { b, _, _ := momentumLines(in); return b == 1 })
	r.s.OnControl(ctl("pointer.scroll", "seq", 3, "dx", 0, "dy", 0, "phase", "began"))
	waitFor(t, "the glide ended", func() bool { _, _, e := momentumLines(in); return e == 1 })
	log := in.snapshot()
	if log[len(log)-1] != "scroll 0,0 began" || log[len(log)-2] != "scroll 0,0 momentum:end" {
		t.Fatalf("the glide's end must come right before the new gesture: %v", log[len(log)-3:])
	}
}

func TestAChangedBehindTheEndedIsDropped(t *testing.T) {
	r, in := glideRig(t)
	r.s.OnControl(ctl("pointer.scroll", "seq", 5, "dx", 0, "dy", 0, "phase", "began"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 8, "dx", 0, "dy", 0, "phase", "ended"))
	r.s.OnPointer(ctl("pointer.scroll", "seq", 7, "dx", 0, "dy", 22, "phase", "changed")) // the lossy channel was late
	r.s.OnPointer(ctl("pointer.scroll", "seq", 9, "dx", 0, "dy", 4, "phase", "changed"))
	waitFor(t, "the newer one", func() bool { return in.count("scroll 0,4 changed") == 1 })
	if in.count("scroll 0,22 changed") != 0 {
		t.Fatalf("a stale changed was posted: %v", in.snapshot())
	}
}

func TestAnEndForAGlideThatIsNotThereIsDropped(t *testing.T) {
	r, in := glideRig(t)
	r.s.OnControl(ctl("pointer.scroll", "seq", 1, "dx", 0, "dy", 0, "momentum", "end"))
	time.Sleep(50 * time.Millisecond)
	if b, c, e := momentumLines(in); b+c+e != 0 {
		t.Fatalf("a stray end went to the app: %v", in.snapshot())
	}
	// an older phone's own glide still goes through, end included
	r.s.OnControl(ctl("pointer.scroll", "seq", 2, "dx", 0, "dy", 12, "momentum", "begin"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 3, "dx", 0, "dy", 0, "momentum", "end"))
	waitFor(t, "the phone's glide", func() bool { b, _, e := momentumLines(in); return b == 1 && e == 1 })
}

func TestReleasingEverythingStopsTheGlide(t *testing.T) {
	r, in := glideRig(t)
	r.s.OnControl(ctl("pointer.scroll", "seq", 1, "dx", 0, "dy", 0, "phase", "began"))
	r.s.OnControl(ctl("pointer.scroll", "seq", 2, "dx", 0, "dy", 0, "phase", "ended", "vx", 0, "vy", 2000))
	waitFor(t, "glide under way", func() bool { b, _, _ := momentumLines(in); return b == 1 })
	r.s.OnControl(ctl("input.release_all"))
	waitFor(t, "the glide ended", func() bool { _, _, e := momentumLines(in); return e == 1 })
	_, cont, _ := momentumLines(in)
	if cont > 30 {
		t.Fatalf("the glide ran %d frames before it was stopped: it settled instead of being released", cont)
	}
	time.Sleep(60 * time.Millisecond)
	if _, _, e := momentumLines(in); e != 1 {
		t.Fatalf("ends = %d", e)
	}
}

func TestInfoTellsThePhoneTheMacRunsTheGlide(t *testing.T) {
	b, err := json.Marshal(protocol.InfoCapabilities{ScrollFling: true})
	if err != nil || string(b) != `{"scrollFling":true}` {
		t.Fatalf("wire = %s %v", b, err)
	}
}

func TestAFlingSpeedBelongsToTheEndOfTheFingersOnly(t *testing.T) {
	for _, raw := range []string{
		`{"type":"pointer.scroll","dx":0,"dy":0,"phase":"changed","vy":900}`,
		`{"type":"pointer.scroll","dx":0,"dy":0,"momentum":"begin","vx":900}`,
		`{"type":"pointer.scroll","dx":0,"dy":0,"vy":900}`,
	} {
		if _, err := protocol.Decode([]byte(raw)); err == nil {
			t.Errorf("%s was accepted", raw)
		}
	}
	if _, err := protocol.Decode([]byte(`{"type":"pointer.scroll","dx":0,"dy":0,"phase":"ended","vy":900}`)); err != nil {
		t.Errorf("the ended with a speed was refused: %v", err)
	}
}

// ---- the stream line ----

func TestTheStreamWindowReportsFrameGapsAndTheBiggestFrames(t *testing.T) {
	var w streamWindow
	t0 := time.Unix(100, 0)
	w.frame(t0, 3000, false)
	w.frame(t0.Add(33*time.Millisecond), 90_000, true)
	w.frame(t0.Add(133*time.Millisecond), 2000, false)
	gaps, maxBytes, keyBytes := w.take()
	if gaps.N != 2 || gaps.Max != 100*time.Millisecond || maxBytes != 90_000 || keyBytes != 90_000 {
		t.Fatalf("window = %+v max=%d key=%d", gaps, maxBytes, keyBytes)
	}
	// a new window starts empty, but the gap across the boundary still counts
	w.frame(t0.Add(150*time.Millisecond), 1000, false)
	if gaps, maxBytes, _ := w.take(); gaps.N != 1 || gaps.Max != 17*time.Millisecond || maxBytes != 1000 {
		t.Fatalf("second window = %+v max=%d", gaps, maxBytes)
	}
}

// "It starts to scroll late" needs a number on this side: gesture start to the next frame, and to the next frame that
// carries scrolled content (a still picture's repeats are small).
func TestTheStreamWindowTimesAGestureToItsFirstFrameAndItsFirstContentFrame(t *testing.T) {
	var w streamWindow
	t0 := time.Unix(100, 0)
	w.frame(t0, 300, false) // before any gesture: not counted
	w.arm(t0.Add(10 * time.Millisecond))
	w.frame(t0.Add(40*time.Millisecond), 300, false)  // a repeat of the still picture
	w.frame(t0.Add(90*time.Millisecond), 9000, false) // the scrolled picture
	w.frame(t0.Add(120*time.Millisecond), 9000, false)
	toFrame, toScroll := w.takeLatency()
	if toFrame.N != 1 || toFrame.Max != 30*time.Millisecond || toScroll.N != 1 || toScroll.Max != 80*time.Millisecond {
		t.Fatalf("to frame %+v, to content %+v", toFrame, toScroll)
	}
	if a, b := w.takeLatency(); a.N != 0 || b.N != 0 {
		t.Fatalf("the window did not start anew: %+v %+v", a, b)
	}
}

func TestTheFingerWaitBetweenBeganAndTheFirstChangedIsMeasuredOncePerGesture(t *testing.T) {
	var c streamCounters
	t0 := time.Unix(100, 0)
	c.scrollBegan(t0)
	if !c.scrollArrived(t0.Add(180 * time.Millisecond)) {
		t.Fatal("the first changed was not the first")
	}
	if c.scrollArrived(t0.Add(200 * time.Millisecond)) {
		t.Fatal("the second changed counted as the first")
	}
	if st := c.takeSlops(); st.N != 1 || st.Max != 180*time.Millisecond {
		t.Fatalf("slops = %+v", st)
	}
}
