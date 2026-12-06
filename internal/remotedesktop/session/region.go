package session

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// Region capture (2026-12-03, see protocol/region.go): the phone, zoomed in, names the block of the picture it shows and
// the capture restarts on just that block at the block's own pixel size. Everything the phone sends back (taps, drags)
// is still in full-picture coordinates, so no input path knows about it. The block belongs to one geometry: any change
// of display, window, window size or tier drops it, and the phone asks again from the new state.

// regionKeyOf names the geometry a block was asked for; a different key means the block no longer means the same pixels.
func regionKeyOf(displayID, windowID string, w, h int) string {
	return fmt.Sprintf("%s|%s|%dx%d", displayID, windowID, w, h)
}

func nativeScopeOf(displayID, windowID string, tier protocol.Tier) string {
	return fmt.Sprintf("%s|%s|%s", displayID, windowID, tier)
}

// nativeStillFitsLocked: native survives a resize of the same window on the same display and tier (2026-12-03: it used to
// drop at every fit, so a rotation restarted the capture twice, the second time when the phone asked for native again), as
// long as the new native frame still has more pixels than the tier's frame. d is the display being set.
func (s *Session) nativeStillFitsLocked(d protocol.DisplayInfo) bool {
	if s.region != nil || s.nativeScope != nativeScopeOf(d.ID, s.win.info.ID, s.cfg.Tier) {
		return false
	}
	base := d
	if s.win.active() {
		base = s.win.asDisplay()
	}
	nw, nh := protocol.NativeSize(base)
	fw, fh := protocol.Specs[s.cfg.Tier].WithFPS(s.fps).Size(base)
	return nw*nh > fw*fh
}

// regionBaseLocked is what the full picture is a picture of: the display, or the window's source rectangle.
func (s *Session) regionBaseLocked() protocol.DisplayInfo {
	if s.win.active() {
		return s.win.asDisplay()
	}
	return s.display
}

// fullSizeLocked is the whole picture's encoded size, worked out from what it is a picture of (the display, or the
// window as last fitted) and the tier. It is never read back from a capture start: a start that finished late would
// carry the size of the geometry it began with and undo a fit that completed meanwhile (2026-12-03, real Mac: a fitted
// window stayed a small landscape block on a portrait phone). Zero when there is nothing to size (no display yet).
func (s *Session) fullSizeLocked() (w, h int) {
	return protocol.Specs[s.cfg.Tier].WithFPS(s.fps).Size(s.regionBaseLocked())
}

// pointWidthLocked is the width in Mac points of what the picture shows: the window's source rectangle (the picture of a
// fitted app window on the Stage is a few hundred points wide, nothing like the display) or the display.
func (s *Session) pointWidthLocked() float64 {
	if s.win.active() {
		if w := s.win.geom.Source.Width; w > 0 {
			return w
		}
		return s.win.info.Width
	}
	return s.display.Width
}

// specLocked is the encoder target now: the tier at the chosen frame rate, or, while the phone asks for the native
// whole picture, the tier's native spec (30 fps, the bitrate of its bigger frame).
func (s *Session) effectiveFPSLocked() int {
	if s.fps == protocol.FPS60 && s.abrFPS == protocol.FPS30 {
		return protocol.FPS30
	}
	return s.fps
}

func (s *Session) specLocked() protocol.TierSpec {
	if s.native {
		return protocol.Specs[s.cfg.Tier].Native(s.regionBaseLocked())
	}
	return protocol.Specs[s.cfg.Tier].WithFPS(s.effectiveFPSLocked())
}

// captureSizeLocked is the encoded frame size of the capture about to start: the whole picture's, the native one, or the block's.
func (s *Session) captureSizeLocked() (w, h int) {
	if s.native {
		if nw, nh := protocol.NativeSize(s.regionBaseLocked()); nw > 0 && nh > 0 {
			return nw, nh
		}
	}
	if s.region != nil {
		spec := protocol.Specs[s.cfg.Tier].WithFPS(s.fps)
		if rw, rh := spec.RegionSize(s.regionBaseLocked(), *s.region); rw > 0 && rh > 0 {
			return rw, rh
		}
	}
	if fw, fh := s.fullSizeLocked(); fw > 0 && fh > 0 {
		return fw, fh
	}
	return s.state.Width, s.state.Height
}

// regionCopyLocked is the block as a value the state message can own (the state is marshalled outside the lock).
func (s *Session) regionCopyLocked() *protocol.Region {
	if s.region == nil {
		return nil
	}
	r := *s.region
	return &r
}

// setRegion is `view.region`. A nil block, or one that covers everything, means the whole picture; native means the whole
// picture at the display's own pixels (the block is then moot).
func (s *Session) setRegion(want *protocol.Region, native bool) {
	rc, ok := s.cap.(platform.RegionCapturer)
	if !ok || !rc.RegionSupported() {
		return // the phone only asks a Mac that advertised it; an older helper would stretch the picture instead of cropping
	}
	var next *protocol.Region
	if want != nil && !native {
		if r, real := want.Normalize(); real {
			next = &r
		}
	}
	s.mu.Lock()
	if s.closed || s.state.Target == protocol.TargetNone || s.state.Locked {
		s.mu.Unlock()
		return
	}
	if next != nil {
		if w, h := protocol.Specs[s.cfg.Tier].WithFPS(s.fps).RegionSize(s.regionBaseLocked(), *next); w == 0 || h == 0 {
			s.mu.Unlock()
			return
		}
	}
	if native {
		// Nothing to gain (and a capture restart to pay) when the tier's frame already is the display's own pixels.
		nw, nh := protocol.NativeSize(s.regionBaseLocked())
		fw, fh := s.fullSizeLocked()
		if nw == 0 || nh == 0 || nw*nh <= fw*fh {
			s.mu.Unlock()
			return
		}
	}
	same := native == s.native && ((next == nil && s.region == nil) || (next != nil && s.region != nil && next.Equal(*s.region)))
	if same {
		s.mu.Unlock()
		return
	}
	// Same block size, only moved (a pan of a zoomed-in view): the helper re-aims the running capture, no restart.
	_, moves := s.cap.(platform.RegionMover)
	move := moves && s.sharing && !native && !s.native && next != nil && s.region != nil && sameBlockSize(*next, *s.region)
	s.region, s.native = next, native
	s.nativeScope = nativeScopeOf(s.display.ID, s.win.info.ID, s.cfg.Tier)
	fw, fh := protocol.Specs[s.cfg.Tier].WithFPS(s.fps).Size(s.regionBaseLocked())
	s.regionKey = regionKeyOf(s.display.ID, s.win.info.ID, fw, fh) // the key setDisplayLocked derives
	if !move {
		s.state.Region, s.state.Native = s.regionCopyLocked(), native
	} // a live move publishes the block once the new picture is on its way (moveRegionLive)
	s.mu.Unlock()
	if move && s.moveRegionLive(*next) {
		s.sendState()
		return
	}
	s.restartAndAnnounce()
}

func sameBlockSize(a, b protocol.Region) bool {
	return math.Abs(a.W-b.W) < 1e-9 && math.Abs(a.H-b.H) < 1e-9
}

// moveRegionLive re-aims the running capture at `r` (same size as the block it has) and reports whether the helper did it;
// false = the caller restarts the capture instead. Taken under capMu, so it never overlaps a restart: a start in flight
// finishes first (and its idea of the block is replaced by ours), a later one reads the block we set.
func (s *Session) moveRegionLive(r protocol.Region) bool {
	mover, ok := s.cap.(platform.RegionMover)
	if !ok || !mover.MoveRegionSupported() {
		return false
	}
	s.capMu.Lock()
	defer s.capMu.Unlock()
	s.mu.Lock()
	if s.closed || s.region == nil || !s.region.Equal(r) {
		s.mu.Unlock() // superseded by a newer ask, which does its own move or restart
		return true
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()
	if err := mover.MoveRegion(ctx, r); err != nil {
		s.log.Warn("remote desktop region move failed, restarting the capture", "error", err.Error())
		return false
	}
	// The state reaches the phone on the control channel, ahead of the video: announced at once, the phone would place the
	// old picture as if it were the new block for a few frames (a jump on every pan step). Give the first frames of the new
	// block time to get there first.
	time.Sleep(regionMoveSettle)
	s.mu.Lock()
	if s.region != nil && s.region.Equal(r) {
		s.state.Region = s.regionCopyLocked() // also replaces what a start that finished just before us wrote
	}
	s.mu.Unlock()
	return true
}

// regionMoveSettle is how long a live block move waits before telling the phone, so the video has caught up with the state.
const regionMoveSettle = 80 * time.Millisecond
