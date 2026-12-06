package session

import (
	"context"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// The Stage as a whole display (2026-11-15): the display list offers "Stage" next to the Mac's real screens, so a Mac
// with no screen at all (a Mac mini without a monitor) can still be used, and a phone can have a screen of its own
// shape. Nothing exists until it is picked: the offer is an entry with protocol.StageDisplayID, and picking it asks the
// helper to make the Stage, which then shows up in the list under its real id. The helper holds it while this session
// looks at it, and the session lets it go when it looks elsewhere; the helper's end removes it anyway.

func (s *Session) stageDisplayer() (platform.StageDisplayer, bool) {
	d, ok := s.cap.(platform.StageDisplayer)
	return d, ok
}

// stageOffered: the owner allowed the Stage, the backend can show it as a display, and this session was not refused it.
func (s *Session) stageOffered() bool {
	if s.cfg.Stage == nil || !s.cfg.Stage() || s.stageRefused.Load() {
		return false
	}
	_, ok := s.stageDisplayer()
	return ok
}

// stageOffer is the Stage's entry before it exists: the size it will have (1400×2800 pt at 2×).
func stageOffer() protocol.DisplayInfo {
	return protocol.DisplayInfo{
		ID: protocol.StageDisplayID, Name: "Stage", Width: 1400, Height: 2800, PixelWidth: 2800, PixelHeight: 5600,
		Scale: protocol.StageScale, Stage: true,
	}
}

// withStageOption adds the offer of the Stage to a list of displays that has no Stage in it yet.
func (s *Session) withStageOption(displays []protocol.DisplayInfo) []protocol.DisplayInfo {
	if !s.stageOffered() {
		return displays
	}
	for _, d := range displays {
		if d.Stage {
			return displays
		}
	}
	return append(append([]protocol.DisplayInfo(nil), displays...), stageOffer())
}

// makeStage turns the offer into the real Stage display: the helper makes it, and the list carries it under its real id
// in the offer's place. A refusal (`stage_unavailable`) also stops this session offering it.
func (s *Session) makeStage(ctx context.Context, displays []protocol.DisplayInfo) (protocol.DisplayInfo, []protocol.DisplayInfo, error) {
	api, ok := s.stageDisplayer()
	if !ok {
		return protocol.DisplayInfo{}, displays, protocol.Errf(protocol.CodeStageUnavailable, "")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	real, err := api.EnsureStage(ctx)
	if err != nil {
		if protocol.CodeOf(err) == protocol.CodeStageUnavailable {
			s.stageRefused.Store(true)
		}
		return protocol.DisplayInfo{}, displays, err
	}
	real.Stage = true
	s.stagePinned.Store(true)
	out := make([]protocol.DisplayInfo, 0, len(displays)+1)
	placed := false
	for _, d := range displays {
		switch {
		case d.ID == protocol.StageDisplayID || d.ID == real.ID:
			if !placed {
				out = append(out, real)
				placed = true
			}
		default:
			out = append(out, d)
		}
	}
	if !placed {
		out = append(out, real)
	}
	return real, out, nil
}

// stagePrewarmEnabled reports whether the Stage should be pre-warmed and kept ready for the session.
func (s *Session) stagePrewarmEnabled() bool {
	return s.stageOffered() && s.cfg.PrewarmStage != nil && s.cfg.PrewarmStage()
}

// prewarmStage creates the Stage virtual display asynchronously right after attach so that
// selecting a window does not block 1-4s waiting for a cold virtual display to come online.
func (s *Session) prewarmStage() {
	if !s.stagePrewarmEnabled() || s.stagePinned.Load() {
		return
	}
	api, ok := s.stageDisplayer()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	if _, err := api.EnsureStage(ctx); err != nil {
		if protocol.CodeOf(err) == protocol.CodeStageUnavailable {
			s.stageRefused.Store(true)
		}
		return
	}
	s.stagePinned.Store(true)
}

// letStageGoUnlessShown: after a change of target, the Stage this session held as a display is let go unless it is
// still the display being shown or PrewarmStage is keeping it warm for the session.
func (s *Session) letStageGoUnlessShown() {
	if s.stagePrewarmEnabled() {
		return
	}
	s.mu.Lock()
	shown := !s.win.active() && s.display.Stage
	s.mu.Unlock()
	if !shown {
		s.letStageGo()
	}
}

// letStageGo is called after the session moved off the Stage display: the helper may take the Stage away once no
// fitted window is on it. The list loses the Stage's entry through the helper's display-change event.
func (s *Session) letStageGo() {
	if !s.stagePinned.Swap(false) {
		return
	}
	api, ok := s.stageDisplayer()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if err := api.ReleaseStage(ctx); err != nil {
		s.log.Warn("remote desktop stage release failed", "code", string(protocol.CodeOf(err)))
	}
}
