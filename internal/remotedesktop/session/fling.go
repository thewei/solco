package session

import (
	"math"
	"sort"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// The glide after a flick runs here, on the Mac (2026-11-19, as Snug does it): the phone sends the speed the fingers
// had as they lifted, in the `ended` of the scroll, and this side posts the momentum frames on its own 60 Hz clock.
// Frames timed on the phone and sent over the lossy `pointer` channel arrived in lumps and were lost at random; one
// reliable message plus a local clock cannot.
//
// The numbers are Snug's (Scrolling.swift): a flick slower than glideMinSpeed does not glide, every frame keeps
// glideDecay of the speed (about 0.8 s to a stop from a hard flick), and the glide ends under glideStopSpeed.
const (
	glideRate      = 60.0
	glideDecay     = 0.95
	glideMinSpeed  = 200.0 // Mac points per second
	glideStopSpeed = 40.0
)

// momentum is the glide's physics: pure, so the numbers are testable without a clock.
type momentum struct {
	vx, vy  float64
	started bool
}

// newMomentum returns nil for a flick too slow to glide; a faster one is capped at protocol.MaxFlingSpeed.
func newMomentum(vx, vy float64) *momentum {
	if math.IsNaN(vx) || math.IsNaN(vy) || math.IsInf(vx, 0) || math.IsInf(vy, 0) {
		return nil
	}
	speed := math.Hypot(vx, vy)
	if speed <= glideMinSpeed {
		return nil
	}
	if speed > protocol.MaxFlingSpeed {
		vx, vy = vx/speed*protocol.MaxFlingSpeed, vy/speed*protocol.MaxFlingSpeed
	}
	return &momentum{vx: vx, vy: vy}
}

// next is the displacement of the next frame (Mac points); ok is false once the glide has slowed to a stop.
func (m *momentum) next() (dx, dy float64, phase string, ok bool) {
	m.vx *= glideDecay
	m.vy *= glideDecay
	if math.Hypot(m.vx, m.vy) < glideStopSpeed {
		return 0, 0, "", false
	}
	phase = protocol.ScrollMomContinue
	if !m.started {
		phase = protocol.ScrollMomBegin
		m.started = true
	}
	return m.vx / glideRate, m.vy / glideRate, phase, true
}

// wheel turns fractional displacements into whole points, carrying the remainder to the next frame so a slow tail
// still moves instead of rounding to nothing every time.
type wheel struct{ remX, remY float64 }

func (w *wheel) step(dx, dy float64) (int, int) {
	w.remX += dx
	w.remY += dy
	ix, iy := math.Trunc(w.remX), math.Trunc(w.remY)
	w.remX -= ix
	w.remY -= iy
	return int(ix), int(iy)
}

// glideRun is one glide in flight. stopped is guarded by Session.scrollMu.
type glideRun struct {
	stopped bool
	frames  int
	start   time.Time
	last    time.Time
	gaps    []time.Duration // the time between two posted frames, for the measurement
}

// ---- measurement ----------------------------------------------------------------------------------------------
//
// Smoothness is a matter of when events reach the app, so both halves are measured and logged at debug level (counts
// and times only, never a delta or a position): how evenly the fingers' scroll events arrive over the link, and how
// evenly the Mac posts its own glide frames.

// gapStats summarises the gaps between arrivals.
type gapStats struct {
	N             int
	P50, P95, Max time.Duration
}

func summarize(gaps []time.Duration) gapStats {
	if len(gaps) == 0 {
		return gapStats{}
	}
	s := append([]time.Duration(nil), gaps...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	at := func(q float64) time.Duration {
		return s[int(math.Min(float64(len(s)-1), math.Floor(q*float64(len(s)))))]
	}
	return gapStats{N: len(s), P50: at(0.5), P95: at(0.95), Max: s[len(s)-1]}
}

// maxGaps bounds what one gesture keeps (a long drag is a few thousand events).
const maxGaps = 512

// fingerScroll measures one scroll gesture on the link side: the gap between arrivals and what the order rule dropped.
type fingerScroll struct {
	on      bool
	last    time.Time
	gaps    []time.Duration
	stale   int
	started time.Time
}

func (f *fingerScroll) begin(now time.Time) {
	*f = fingerScroll{on: true, last: now, started: now}
}

func (f *fingerScroll) arrive(now time.Time) {
	if !f.on {
		return
	}
	if len(f.gaps) < maxGaps {
		f.gaps = append(f.gaps, now.Sub(f.last))
	}
	f.last = now
}

func (f *fingerScroll) drop() {
	if f.on {
		f.stale++
	}
}
