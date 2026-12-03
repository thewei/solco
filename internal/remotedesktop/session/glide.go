package session

import (
	"time"

	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// Session side of the scroll: the order rule for the phone's scroll events, the Mac-run glide (fling.go has its
// physics) and the debug measurement of both. Everything here is guarded by scrollMu, which is taken before mu, never
// after it.

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// scrollAccept applies the order rule to one scroll event of the phone and feeds the measurement; false = drop it.
//
// Scroll travels two channels — the finger's `changed` deltas on the lossy `pointer` one, its `began` / `ended` on the
// reliable `control` one — and the two are not ordered against each other. The phone's sequence numbers are: an event
// not newer than the last one applied is older than something that has already happened (a `changed` behind the
// `ended`), so it is dropped, as a stale pointer move is (2026-11-19).
func (s *Session) scrollAccept(m *protocol.PointerScroll) bool {
	now := time.Now()
	s.scrollMu.Lock()
	defer s.scrollMu.Unlock()
	if m.Seq != 0 {
		if m.Seq <= s.scrollSeq {
			s.finger.drop()
			return false
		}
		s.scrollSeq = m.Seq
	}
	switch m.Phase {
	case protocol.ScrollPhaseBegan:
		s.sc.scrollEnded()
		s.sc.scrollBegan(now)
		s.finger.begin(now)
	case protocol.ScrollPhaseChanged:
		s.finger.arrive(now)
		s.sc.scrollEvents.Add(1)
		if s.sc.scrollArrived(now) {
			s.stream.arm(now)
		}
	case protocol.ScrollPhaseEnded:
		s.sc.scrollEnded()
		s.finger.arrive(now)
		if g := summarize(s.finger.gaps); s.finger.on && g.N > 0 {
			s.log.Debug("remote desktop scroll gesture", "events", g.N, "gap_p50_ms", ms(g.P50), "gap_p95_ms", ms(g.P95), "gap_max_ms", ms(g.Max), "stale", s.finger.stale, "duration_ms", ms(now.Sub(s.finger.started)))
		}
		s.finger.on = false
	}
	return true
}

// phoneGlideEvent tracks a glide the phone itself runs (an older phone sends momentum frames): it lets the phone's own
// `end` through, and drops an `end` for a glide that is not there. It reports whether the event may be posted.
func (s *Session) phoneGlideEvent(m *protocol.PointerScroll) bool {
	s.scrollMu.Lock()
	defer s.scrollMu.Unlock()
	switch m.Momentum {
	case protocol.ScrollMomBegin, protocol.ScrollMomContinue:
		s.phoneGlide = true
	case protocol.ScrollMomEnd:
		was := s.phoneGlide
		s.phoneGlide = false
		return was
	}
	return true
}

// startGlide runs the glide of a flick on this side, from the speed (Mac points per second) the fingers lifted at.
func (s *Session) startGlide(vx, vy float64) {
	m := newMomentum(vx, vy)
	if m == nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	g := &glideRun{start: time.Now()}
	s.scrollMu.Lock()
	if s.glide != nil {
		s.glide.stopped = true // a new flick replaces the old glide; the app sees one stream, so no `end` between
	}
	s.glide = g
	s.scrollMu.Unlock()
	go s.runGlide(g, m)
}

// stopGlide ends a running glide the way a trackpad does, with the momentum `end`. false = none was running.
func (s *Session) stopGlide(reason string) bool {
	s.scrollMu.Lock()
	g := s.glide
	if g == nil {
		s.scrollMu.Unlock()
		return false
	}
	s.finishGlideLocked(g, reason)
	s.scrollMu.Unlock()
	return true
}

// finishGlideLocked posts the last momentum event and logs the glide. The caller holds scrollMu.
func (s *Session) finishGlideLocked(g *glideRun, reason string) {
	s.glide = nil
	g.stopped = true
	if g.frames > 0 {
		_ = s.cap.Input().ScrollPhased(0, 0, "", protocol.ScrollMomEnd)
	}
	st := summarize(g.gaps)
	s.log.Debug("remote desktop scroll glide", "reason", reason, "frames", g.frames, "gap_p50_ms", ms(st.P50), "gap_p95_ms", ms(st.P95), "gap_max_ms", ms(st.Max), "duration_ms", ms(time.Since(g.start)))
}

// glideMayAct is the quiet form of allowInput: a glide that may not act ends without telling the phone anything.
func (s *Session) glideMayAct() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.Mode != protocol.ModeFullControl || !s.canInput || !s.connected || s.closed || s.state.Target == protocol.TargetNone {
		return false
	}
	return !(s.win.active() && !s.win.geom.OnScreen)
}

func (s *Session) runGlide(g *glideRun, m *momentum) {
	tick := time.NewTicker(time.Second / glideRate)
	defer tick.Stop()
	var w wheel
	for {
		select {
		case <-s.ctx.Done():
			s.scrollMu.Lock()
			if !g.stopped {
				s.finishGlideLocked(g, "closed")
			}
			s.scrollMu.Unlock()
			return
		case <-tick.C:
			dx, dy, phase, ok := m.next()
			s.scrollMu.Lock()
			if g.stopped {
				s.scrollMu.Unlock()
				return
			}
			if !ok {
				s.finishGlideLocked(g, "settled")
				s.scrollMu.Unlock()
				return
			}
			if !s.glideMayAct() {
				s.finishGlideLocked(g, "input_unavailable")
				s.scrollMu.Unlock()
				return
			}
			ix, iy := w.step(dx, dy)
			_ = s.cap.Input().ScrollPhased(float64(ix), float64(iy), "", phase)
			posted := time.Now() // what is measured is when the frame went out, not when the ticker meant it to
			if g.frames > 0 && len(g.gaps) < maxGaps {
				g.gaps = append(g.gaps, posted.Sub(g.last))
			}
			g.frames++
			s.sc.glideFrames.Add(1)
			g.last = posted
			s.scrollMu.Unlock()
		}
	}
}
