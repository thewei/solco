package macos

import (
	"context"

	"github.com/thewei/solco/internal/remotedesktop/helperipc"
	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// WindowsSupported: the helper embedded with this app always knows window mode, so a usable helper is enough.
func (b *Backend) WindowsSupported() bool {
	ok, _ := b.Available()
	return ok
}

// StageSupported: a usable helper may be able to make the Stage; whether this macOS lets it is only known when asked,
// and a refusal falls back to fitting on a real screen.
func (b *Backend) StageSupported() bool {
	ok, _ := b.Available()
	return ok
}

// RegionSupported: the helper embedded with this app knows region capture; whether the one actually running does is
// asked per session (capturer.RegionSupported), because a helper from an older build would ignore the block.
func (b *Backend) RegionSupported() bool {
	ok, _ := b.Available()
	return ok
}

// RegionSupported: only a helper that announced `capture.region` crops; an older one would stretch the whole picture.
func (c *capturer) RegionSupported() bool {
	for _, name := range c.conn.Hello.Capabilities {
		if name == helperipc.CapCaptureRegion {
			return true
		}
	}
	return false
}

// MoveRegionSupported: only a helper that announced `capture.region.move` can re-aim a running block capture.
func (c *capturer) MoveRegionSupported() bool {
	for _, name := range c.conn.Hello.Capabilities {
		if name == helperipc.CapCaptureRegionMove {
			return true
		}
	}
	return false
}

// MoveRegion re-aims the running block capture at another block of the same size.
func (c *capturer) MoveRegion(ctx context.Context, r protocol.Region) error {
	return asProtocolErr(c.conn.Call(ctx, helperipc.OpCaptureRegionMove, helperipc.RegionMoveArgs{Region: r}, nil))
}

var (
	_ platform.RegionMover     = (*capturer)(nil)
	_ platform.RegionSupport   = (*Backend)(nil)
	_ platform.RegionCapturer  = (*capturer)(nil)
	_ platform.WindowSupport   = (*Backend)(nil)
	_ platform.StageSupport    = (*Backend)(nil)
	_ platform.Windows         = (*capturer)(nil)
	_ platform.AppActions      = (*capturer)(nil)
	_ platform.AppZoomer       = (*capturer)(nil)
	_ platform.WindowFitter    = (*capturer)(nil)
	_ platform.WindowMenu      = (*capturer)(nil)
	_ platform.JournalRestorer = (*Backend)(nil)
)

// WindowsSupported: an older helper that did not announce the three window capabilities offers none
// of it (the session then stays on display mode).
func (c *capturer) WindowsSupported() bool {
	have := map[string]bool{}
	for _, name := range c.conn.Hello.Capabilities {
		have[name] = true
	}
	return have[helperipc.CapWindowCapture] && have[helperipc.CapWindowCatalog] && have[helperipc.CapAppCatalog]
}

func (c *capturer) ListWindows(ctx context.Context) ([]protocol.WindowInfo, error) {
	var out helperipc.WindowsResult
	if err := c.conn.Call(ctx, helperipc.OpWindowsList, nil, &out); err != nil {
		return nil, asProtocolErr(err)
	}
	return out.Windows, nil
}

func (c *capturer) ListApps(ctx context.Context) ([]protocol.AppInfo, error) {
	var out helperipc.AppsResult
	if err := c.conn.Call(ctx, helperipc.OpAppsList, nil, &out); err != nil {
		return nil, asProtocolErr(err)
	}
	return out.Apps, nil
}

func (c *capturer) AppIcon(ctx context.Context, bundleID string) (string, error) {
	var out helperipc.AppIconResult
	if err := c.conn.Call(ctx, helperipc.OpAppIcon, helperipc.BundleArgs{BundleID: bundleID}, &out); err != nil {
		return "", asProtocolErr(err)
	}
	return out.PNG, nil
}

func (c *capturer) OpenApp(ctx context.Context, bundleID string) (string, error) {
	var out helperipc.AppOpenResult
	if err := c.conn.Call(ctx, helperipc.OpAppOpen, helperipc.BundleArgs{BundleID: bundleID}, &out); err != nil {
		return "", asProtocolErr(err)
	}
	return out.WindowID, nil
}

// NewAppWindow presses the app's own New Window menu item; the app must be running (the phone opens it first).
func (c *capturer) NewAppWindow(ctx context.Context, bundleID string) (string, error) {
	var out helperipc.AppOpenResult
	if err := c.conn.Call(ctx, helperipc.OpAppNewWindow, helperipc.BundleArgs{BundleID: bundleID}, &out); err != nil {
		return "", asProtocolErr(err)
	}
	return out.WindowID, nil
}

// ZoomWindow presses the app's own Zoom In or Zoom Out once and answers the net steps the window is enlarged by.
func (c *capturer) ZoomWindow(ctx context.Context, windowID, dir string) (int, error) {
	var out helperipc.ZoomResult
	if err := c.conn.Call(ctx, helperipc.OpWindowZoom, helperipc.ZoomArgs{WindowID: windowID, Dir: dir}, &out); err != nil {
		return 0, asProtocolErr(err)
	}
	return out.Steps, nil
}

// CloseWindow presses the window's own close button (the red one): a "save changes?" dialog still appears.
func (c *capturer) CloseWindow(ctx context.Context, windowID string) error {
	return asProtocolErr(c.conn.Call(ctx, helperipc.OpWindowClose, helperipc.WindowArgs{WindowID: windowID}, nil))
}

// QuitApp asks the app to quit; false means it is still there after the wait (usually a save dialog is up).
func (c *capturer) QuitApp(ctx context.Context, bundleID string) (bool, error) {
	var out helperipc.AppQuitResult
	if err := c.conn.Call(ctx, helperipc.OpAppQuit, helperipc.QuitArgs{BundleID: bundleID}, &out); err != nil {
		return false, asProtocolErr(err)
	}
	return out.Quit, nil
}

// ForceQuitApp quits it without asking (the phone asked the person first).
func (c *capturer) ForceQuitApp(ctx context.Context, bundleID string) error {
	return asProtocolErr(c.conn.Call(ctx, helperipc.OpAppQuit, helperipc.QuitArgs{BundleID: bundleID, Force: true}, nil))
}

func (c *capturer) RaiseWindow(ctx context.Context, windowID string) error {
	return asProtocolErr(c.conn.Call(ctx, helperipc.OpWindowRaise, helperipc.WindowArgs{WindowID: windowID}, nil))
}

func (c *capturer) WindowThumbnail(ctx context.Context, windowID string, maxWidth int) (string, error) {
	var out helperipc.ThumbResult
	if err := c.conn.Call(ctx, helperipc.OpWindowThumb, helperipc.ThumbArgs{WindowID: windowID, MaxWidth: maxWidth}, &out); err != nil {
		return "", asProtocolErr(err)
	}
	return out.JPEG, nil
}

// FitWindow resizes the window to w×h points; the helper journals the original frame first and reads the
// result back, so a refusing app shows as clamped (or fit_unavailable) rather than as success.
func (c *capturer) FitWindow(ctx context.Context, windowID string, w, h float64, opt platform.FitOptions) (platform.FitResult, error) {
	var out helperipc.FitResult
	args := helperipc.FitArgs{WindowID: windowID, Width: w, Height: h, Stage: opt.Stage, StageWidth: opt.StageWidth}
	if err := c.conn.Call(ctx, helperipc.OpWindowFit, args, &out); err != nil {
		return platform.FitResult{}, asProtocolErr(err)
	}
	return platform.FitResult{Applied: out.Applied, Clamped: out.Clamped, OnStage: out.OnStage}, nil
}

// EnsureStage makes the Stage and holds it for as long as a session looks at it as a display.
func (c *capturer) EnsureStage(ctx context.Context) (protocol.DisplayInfo, error) {
	var out protocol.DisplayInfo
	if err := c.conn.Call(ctx, helperipc.OpStageEnsure, nil, &out); err != nil {
		return protocol.DisplayInfo{}, asProtocolErr(err)
	}
	return out, nil
}

// ReleaseStage lets the Stage go when no fitted window is on it either.
func (c *capturer) ReleaseStage(ctx context.Context) error {
	return asProtocolErr(c.conn.Call(ctx, helperipc.OpStageRelease, nil, nil))
}

func (c *capturer) RestoreWindow(ctx context.Context, windowID string) (protocol.RestoreOutcome, error) {
	var out helperipc.RestoreResult
	if err := c.conn.Call(ctx, helperipc.OpWindowRestore, helperipc.RestoreArgs{WindowID: windowID}, &out); err != nil {
		return "", asProtocolErr(err)
	}
	for _, r := range out.Results {
		if r.WindowID == windowID {
			return protocol.RestoreOutcome(r.Outcome), nil
		}
	}
	return protocol.RestoreNone, nil
}

// RestoreJournal gives back every window the journal still lists (the helper's one-shot `restore-journal`).
func (b *Backend) RestoreJournal(ctx context.Context) error {
	var out helperipc.RestoreResult
	return b.oneShot(ctx, &out, "restore-journal")
}

// WindowMenu reads the menu bar of the app that owns the window; the helper bounds it (items, depth, time).
func (c *capturer) WindowMenu(ctx context.Context, windowID string) ([]protocol.MenuItem, error) {
	var out helperipc.MenuResult
	if err := c.conn.Call(ctx, helperipc.OpWindowMenu, helperipc.WindowArgs{WindowID: windowID}, &out); err != nil {
		return nil, asProtocolErr(err)
	}
	return menuItems(out.Items), nil
}

func (c *capturer) InvokeMenu(ctx context.Context, windowID string, path []int) error {
	return asProtocolErr(c.conn.Call(ctx, helperipc.OpWindowMenuInvoke, helperipc.MenuInvokeArgs{WindowID: windowID, Path: path}, nil))
}

func menuItems(in []helperipc.MenuItem) []protocol.MenuItem {
	out := make([]protocol.MenuItem, 0, len(in))
	for _, m := range in {
		item := protocol.MenuItem{Title: m.Title, Enabled: m.Enabled, Checked: m.Checked, Separator: m.Separator, Shortcut: m.Shortcut}
		if m.Children != nil {
			// a submenu the helper could not read (time, depth) must not look like a leaf the phone would press
			if len(m.Children) == 0 {
				item.Enabled = false
			} else {
				item.Children = menuItems(m.Children)
			}
		}
		out = append(out, item)
	}
	return out
}
