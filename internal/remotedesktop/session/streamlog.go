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
}

func (w *streamWindow) frame(now time.Time, size int, key bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.last.IsZero() && len(w.gaps) < maxGaps*4 {
		w.gaps = append(w.gaps, now.Sub(w.last))
	}
	w.last = now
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
}

// scrollArrived records the arrival of one finger scroll event: how evenly the phone sends them is the first thing to
// read when the picture is scrolling in steps.
func (c *streamCounters) scrollArrived(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lastScroll.IsZero() && len(c.scrollGaps) < maxGaps*4 {
		c.scrollGaps = append(c.scrollGaps, now.Sub(c.lastScroll))
	}
	c.lastScroll = now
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
