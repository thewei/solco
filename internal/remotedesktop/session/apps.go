package session

import (
	"context"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// The App library's actions (2026-11-16): a new window in an app, closing one window, quitting an app. Every one of them
// runs on the Mac through the app's own menu bar or close button, so a "save changes?" dialog still appears and the
// person at the Mac decides; the only exception is a force quit, which the phone asks the person about first.

// appActionsAPI is the backend's capability, when it has one.
func (s *Session) appActionsAPI() (platform.AppActions, bool) {
	a, ok := s.cap.(platform.AppActions)
	return a, ok
}

// closeWindow is window.close: press that window's own close button. The window leaves afterwards, which the session
// already handles (`window.gone`); nothing here pretends it is gone the moment the button was pressed.
func (s *Session) closeWindow(id string) {
	api, ok := s.appActionsAPI()
	if !ok {
		s.sendError(protocol.CodeWindowsUnavailable, "")
		return
	}
	if !s.canControl() {
		s.sendError(protocol.CodeViewOnly, "")
		return
	}
	if id == "" {
		s.sendError(protocol.CodeBadRequest, "windowId")
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	if err := api.CloseWindow(ctx, id); err != nil {
		s.sendError(protocol.CodeOf(err), "")
		return
	}
	s.log.Info("remote desktop window closing")
	if b, err := protocol.Marshal(protocol.WindowClosed{WindowID: id}); err == nil {
		s.send(b)
	}
}

// newAppWindow is app.new_window: press the app's New Window menu item and show the window it made.
func (s *Session) newAppWindow(bundleID string) {
	api, ok := s.appActionsAPI()
	if !ok {
		s.sendError(protocol.CodeWindowsUnavailable, "")
		return
	}
	if !s.canControl() {
		s.sendError(protocol.CodeViewOnly, "")
		return
	}
	if b, err := protocol.Marshal(protocol.BundleRef{BundleID: bundleID}); err == nil {
		s.send(b) // app.opening: the phone shows "Opening …" at once
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	id, err := api.NewAppWindow(ctx, bundleID)
	if err != nil {
		s.log.Info("remote desktop new window failed", "code", string(protocol.CodeOf(err)))
		if b, e := protocol.Marshal(protocol.AppOpenFailed{BundleID: bundleID, Reason: openFailReason(err)}); e == nil {
			s.send(b)
		}
		return
	}
	s.selectWindow(id)
}

// quitApp is app.quit: ask the app to quit (Force only after the person confirmed). "Still running" is not an error to
// the phone: it is the answer that a save dialog is waiting, and the phone then offers a force quit.
func (s *Session) quitApp(bundleID string, force bool) {
	api, ok := s.appActionsAPI()
	if !ok {
		s.sendError(protocol.CodeWindowsUnavailable, "")
		return
	}
	if !s.canControl() {
		s.sendError(protocol.CodeViewOnly, "")
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	var quit bool
	var err error
	if force {
		err = api.ForceQuitApp(ctx, bundleID)
		quit = err == nil
	} else {
		quit, err = api.QuitApp(ctx, bundleID)
	}
	if err != nil {
		s.sendError(protocol.CodeOf(err), "")
		return
	}
	s.log.Info("remote desktop app quit", "quit", quit, "forced", force)
	if b, e := protocol.Marshal(protocol.AppQuit{BundleID: bundleID, Quit: quit, Forced: force && quit}); e == nil {
		s.send(b)
	}
	// The app leaving takes its window with it: the session's own `window.gone` arrives from the helper, nothing is
	// forced here (the window may be the one on screen, or another one).
}

// zoomWindow is window.zoom: one step of the shown app's own text size (⌘+ / ⌘- posted into the app), or `reset` back to
// the size it had before the phone touched it. What the person leaves the app at is what the Mac owner's memory keeps
// for it (Config.TextSteps), so the next window of that app starts there.
func (s *Session) zoomWindow(dir string) {
	api, ok := s.zoomerAPI()
	if !ok {
		s.sendError(protocol.CodeZoomUnavailable, "")
		return
	}
	if !s.canControl() {
		s.sendError(protocol.CodeViewOnly, "")
		return
	}
	s.mu.Lock()
	window, id, bundle := s.win.active(), s.win.info.ID, s.win.info.BundleID
	s.mu.Unlock()
	if !window {
		s.sendError(protocol.CodeBadRequest, "target")
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	steps, err := api.ZoomWindow(ctx, id, dir)
	if err != nil {
		if protocol.CodeOf(err) == protocol.CodeZoomUnavailable {
			// This app is not one whose text can be changed (the helper's allow list): the phone hides the control.
			s.sendErrorFor(protocol.CodeZoomUnavailable, id)
			return
		}
		s.sendError(protocol.CodeOf(err), "")
		return
	}
	if s.cfg.TextSteps != nil && bundle != "" {
		s.cfg.TextSteps.Remember(bundle, steps)
	}
	s.zoomApplied(id, dir, steps)
}

// autoTextSize gives a window that has just been fitted to the phone the size its app is remembered at (the default for
// an app never touched), once per window: Snug's way, applied when the window goes on the phone's screen and not when it
// is only watched. It presses the app's own ⌘+ the missing number of times, then fits once more because the app may have
// grown its frame with the text. An app the helper may not press is left alone without a word: the phone's own list
// already hides the control for it. The size chosen here is the memory's own, so nothing is written back.
func (s *Session) autoTextSize(id string) {
	if s.cfg.TextSteps == nil {
		return
	}
	api, ok := s.zoomerAPI()
	if !ok || !s.canControl() {
		return
	}
	s.mu.Lock()
	if s.closed || !s.win.active() || s.win.info.ID != id || !s.win.fitted || s.win.sized || s.win.zoom != 0 {
		s.mu.Unlock()
		return
	}
	s.win.sized = true
	bundle := s.win.info.BundleID
	s.mu.Unlock()
	want := s.cfg.TextSteps.StepsFor(bundle)
	if want <= 0 {
		return
	}
	if want > protocol.MaxTextSteps {
		want = protocol.MaxTextSteps
	}
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	defer cancel()
	steps := 0
	for i := 0; i < want; i++ {
		n, err := api.ZoomWindow(ctx, id, protocol.ZoomIn)
		if err != nil {
			break // zoom_unavailable (no text size for this app) or an app that stopped answering: leave what is there
		}
		steps = n
	}
	if steps > 0 {
		s.zoomApplied(id, "auto", steps)
	}
}

// zoomApplied is what follows a size change however it came about: the window's count and the state the phone reads, the
// message that tells the phone, and — for a window that is fitted — a fit again, because the app's own zoom can also grow
// the window (Terminal widens its frame with the font), which would undo the fit: the phone's size is asked for again so
// the extra room goes into the text and not into the frame.
func (s *Session) zoomApplied(id, dir string, steps int) {
	s.mu.Lock()
	if s.win.active() && s.win.info.ID == id {
		// Both: the state the phone reads, and the window's own mark that it has something to give back.
		s.win.zoom = steps
		s.state.Zoom = steps
	}
	s.mu.Unlock()
	s.log.Info("remote desktop window zoomed", "dir", dir, "steps", steps)
	if b, err := protocol.Marshal(protocol.WindowZoomed{WindowID: id, Steps: steps}); err == nil {
		s.send(b)
	}
	s.sendState()
	if dir != protocol.ZoomNone {
		s.mu.Lock()
		fitted, vp, stageWidth := s.win.fitted, s.win.viewport, s.win.stageWidth
		s.mu.Unlock()
		if fitted && dir == "auto" { // the automatic size runs at the end of a fit, which holds the fit lock
			s.fitNow(vp, stageWidth, true)
		} else if fitted {
			s.fitWindow(vp, stageWidth, true)
		}
	}
}

// zoomerAPI is the backend's text-size capability, when it has one.
func (s *Session) zoomerAPI() (platform.AppZoomer, bool) {
	a, ok := s.cap.(platform.AppZoomer)
	return a, ok
}
