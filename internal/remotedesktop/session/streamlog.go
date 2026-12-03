package session

import (
	"sync"
	"sync/atomic"
	"time"
)

// What the phone sees of the picture is decided by how evenly frames leave this side and how many bytes each takes,
// not by the scroll events alone (2026-11-19: the glide's own frames went out within 17.7 ms at p95 and the scroll still
// did not feel like Snug's). Every stats tick with frames in it logs one line of counts, sizes and times — never a
// pixel, a position or a title — so a stuttering scroll can be read against the frame rate, the encoder target and the
// link estimate of the same two seconds.
type streamWindow struct {
	mu       sync.Mutex
	last     time.Time
	gaps     []time.Duration
	maxBytes int
	keyBytes int

	// How long a gesture waits for the picture (2026-12-03: "it starts to scroll late" had no number on this side): from a
	// gesture's first finger event to the next frame sent, and to the next frame big enough to carry scrolled content
	// (a still picture's frames are a few hundred bytes).
	armed             time.Time
	gotAny            bool
	toFrame, toScroll []time.Duration
	content           int // frames since the last take that carry changed content: not a keyframe, at least contentFrameBytes
}

// contentFrameBytes: a frame at least this big is scrolled content, not a still picture's repeat.
const contentFrameBytes = 4096

// arm starts timing a gesture; the first finger event of it.
func (w *streamWindow) arm(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.armed, w.gotAny = now, false
}

func (w *streamWindow) frame(now time.Time, size int, key bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.last.IsZero() && len(w.gaps) < maxGaps*4 {
		w.gaps = append(w.gaps, now.Sub(w.last))
	}
	w.last = now
	if !key && size >= contentFrameBytes {
		w.content++
	}
	if !w.armed.IsZero() {
		if !w.gotAny && len(w.toFrame) < maxGaps {
			w.toFrame, w.gotAny = append(w.toFrame, now.Sub(w.armed)), true
		}
		if size >= contentFrameBytes {
			if len(w.toScroll) < maxGaps {
				w.toScroll = append(w.toScroll, now.Sub(w.armed))
			}
			w.armed = time.Time{}
		}
	}
	if size > w.maxBytes {
		w.maxBytes = size
	}
	if key && size > w.keyBytes {
		w.keyBytes = size
	}
}

// take returns the window's numbers and starts a new one (the last frame time carries over, so a gap across the
// boundary is still counted).
func (w *streamWindow) take() (gapStats, int, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := summarize(w.gaps)
	max, key := w.maxBytes, w.keyBytes
	w.gaps, w.maxBytes, w.keyBytes = nil, 0, 0
	return st, max, key
}

// takeContent returns how many changed-content frames the window saw, and starts anew.
func (w *streamWindow) takeContent() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := w.content
	w.content = 0
	return n
}

// takeLatency returns the gesture-to-picture times of the window and starts anew.
func (w *streamWindow) takeLatency() (toFrame, toScroll gapStats) {
	w.mu.Lock()
	defer w.mu.Unlock()
	toFrame, toScroll = summarize(w.toFrame), summarize(w.toScroll)
	w.toFrame, w.toScroll = nil, nil
	return
}

// streamCounters are the session-wide numbers the line needs besides frames and bytes.
type streamCounters struct {
	scrollEvents atomic.Int64 // finger scroll events applied since the last line
	estimateKbps atomic.Int64 // the link's latest congestion estimate
	targetKbps   atomic.Int64 // what the encoder was last told
	sentKbps     atomic.Int64 // what the last stats window sent
	sentKnown    atomic.Bool  // sentKbps has been measured at least once
	glideFrames  atomic.Int64 // momentum frames this side posted since the last line

	mu         sync.Mutex
	lastScroll time.Time
	scrollGaps []time.Duration // arrival gaps of finger scroll events since the last line
	beganAt    time.Time       // a gesture's `began`, until its first `changed` arrives
	stalled    int             // consecutive scrolling ticks without content (-1: this stall was already reported)
	slops      []time.Duration // began → first changed: what the finger spent moving before the phone started the scroll
}

// scrollBegan records a gesture's `began`.
func (c *streamCounters) scrollBegan(now time.Time) {
	c.mu.Lock()
	c.beganAt = now
	c.mu.Unlock()
}

func (c *streamCounters) takeSlops() gapStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := summarize(c.slops)
	c.slops = nil
	return st
}

// scrollArrived records the arrival of one finger scroll event: how evenly the phone sends them is the first thing to
// read when the picture is scrolling in steps.
// It reports whether this is the gesture's first.
func (c *streamCounters) scrollArrived(now time.Time) (first bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	first = c.lastScroll.IsZero()
	if first && !c.beganAt.IsZero() {
		if len(c.slops) < maxGaps {
			c.slops = append(c.slops, now.Sub(c.beganAt))
		}
		c.beganAt = time.Time{}
	}
	if !c.lastScroll.IsZero() && len(c.scrollGaps) < maxGaps*4 {
		c.scrollGaps = append(c.scrollGaps, now.Sub(c.lastScroll))
	}
	c.lastScroll = now
	return first
}

// scrollEnded forgets the last arrival: the pause between two gestures is not a gap.
func (c *streamCounters) scrollEnded() {
	c.mu.Lock()
	c.lastScroll = time.Time{}
	c.mu.Unlock()
}

func (c *streamCounters) takeScrollGaps() gapStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := summarize(c.scrollGaps)
	c.scrollGaps = nil
	return st
}

// stallStep counts stats ticks in which the finger scrolled but no frame carried changed content (2026-12-03, a real
// phone: 75 s of scrolling on a picture that did not move; the capture delivered 0 frames a second while the link was
// healthy). A tick without scrolling leaves the count alone — the person paused. It reports true once per stall, at the
// second such tick; a frame with content ends the stall.
func (c *streamCounters) stallStep(scrolled, content int) (diagnose bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case content > 0:
		c.stalled = 0
	case scrolled >= 5 && c.stalled >= 0:
		c.stalled++
		if c.stalled == 2 {
			c.stalled = -1 // reported: quiet until content comes back
			return true
		}
	}
	return false
}
