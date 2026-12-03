package session

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// A stats tick that saw frames logs one line with what the stream did; one without frames logs nothing.
func TestAStatsTickWithFramesLogsTheStreamLine(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(old)

	r := newRig(t, protocol.ModeViewOnly)
	r.connect()
	id := r.cap.lastStart().CaptureID
	r.s.sendStats() // the first tick only takes the baseline
	for i := 0; i < 3; i++ {
		r.cap.frames <- platform.Frame{CaptureID: id, Keyframe: i == 0, PTS: time.Duration(i) * 33 * time.Millisecond, Data: make([]byte, 2048*(i+1))}
	}
	waitFor(t, "3 frames", func() bool { return r.link.videoCount() == 3 })
	r.s.sc.scrollEvents.Add(7)
	t0 := time.Unix(100, 0)
	for _, off := range []int{0, 20, 40, 100} { // gaps of 20, 20 and 60 ms
		r.s.sc.scrollArrived(t0.Add(time.Duration(off) * time.Millisecond))
	}
	r.s.sc.glideFrames.Add(5)
	r.s.sendStats()
	out := buf.String()
	for _, want := range []string{"remote desktop stream", "scroll_events=7", "key_requests=0", "scroll_gap_p50_ms=20", "scroll_gap_p95_ms=60", "glide_frames=5", "frame_max_kb=6", "key_max_kb=2", "estimate_kbps=0", "scroll_gestures=0", "scroll_to_content_max_ms=0"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log lacks %q:\n%s", want, out)
		}
	}
	buf.Reset()
	r.s.sendStats() // nothing was sent since
	if strings.Contains(buf.String(), "remote desktop stream") {
		t.Fatalf("an idle tick logged a stream line:\n%s", buf.String())
	}
}

// A scroll that moves nothing is told apart from a pause: two scrolling ticks without a content frame report once, a frame
// with content ends the stall, a tick without scrolling changes nothing.
func TestAStallIsReportedOncePerStallAfterTwoScrollingTicksWithoutContent(t *testing.T) {
	var c streamCounters
	steps := []struct {
		scrolled, content int
		want              bool
	}{
		{20, 0, false}, {0, 0, false}, {20, 0, true}, {30, 0, false}, {30, 0, false}, // reported once
		{30, 3, false}, {20, 0, false}, {20, 0, true}, // content ended it; a new stall reports again
		{2, 0, false}, // a few events are a touch, not a scroll
	}
	for i, st := range steps {
		if got := c.stallStep(st.scrolled, st.content); got != st.want {
			t.Fatalf("step %d %+v: got %v", i, st, got)
		}
	}
}

func TestAStalledWindowThatMovedBehindOurBackGetsItsMappingBack(t *testing.T) {
	f := newFitRig(t, protocol.ModeFullControl)
	f.openFitted(t)
	f.fc.mu2.Lock()
	f.fc.windows[0].X, f.fc.windows[0].Y = 300, 40 // the app laid itself out somewhere else
	f.fc.mu2.Unlock()
	before := f.cap.startCount()
	f.s.diagnoseStall(40)
	if got := f.cap.startCount(); got != before+1 {
		t.Fatalf("a stalled capture is built again once: %d starts", got-before)
	}
	f.s.mu.Lock()
	src, first := f.s.win.geom.Source, f.s.win.geom.Windows[0]
	f.s.mu.Unlock()
	if src.X != 300 || src.Y != 40 || first.X != 300 {
		t.Fatalf("the mapping stayed at %+v / %+v", src, first)
	}
}
