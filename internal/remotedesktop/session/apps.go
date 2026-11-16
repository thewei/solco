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
// the size it had before the phone touched it. The steps are the helper's own per-app book, so a window that comes back
// later carries the size the person chose for that app.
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
	window, id := s.win.active(), s.win.info.ID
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
	// The app's own zoom can also grow the window (Terminal widens its frame with the font), which would undo the fit: ask
	// for the phone's size again when this window is fitted, so the extra room goes into the text and not into the frame.
	if dir != protocol.ZoomNone {
		s.mu.Lock()
		fitted, vp, stageWidth := s.win.fitted, s.win.viewport, s.win.stageWidth
		s.mu.Unlock()
		if fitted {
			s.fitWindow(vp, stageWidth, true)
		}
	}
}

// zoomerAPI is the backend's text-size capability, when it has one.
func (s *Session) zoomerAPI() (platform.AppZoomer, bool) {
	a, ok := s.cap.(platform.AppZoomer)
	return a, ok
}
