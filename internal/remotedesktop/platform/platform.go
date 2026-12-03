// Package platform is the extension seam of Remote Desktop: everything an operating system must do
// for the session — enumerate displays, capture and encode one of them, inject input, move plain
// text through the clipboard, report permissions — behind small interfaces. macOS implements them
// (package macos, over the native Swift helper); Linux and Windows backends are future packages that
// implement the same Backend and are picked by package auto without touching the session, the
// WebRTC transport or the Host.
//
// A Backend produces H.264 as Annex-B access units (SPS/PPS in-band on keyframes), PTS relative to
// the capture start, tagged with the capture generation that made them; input arrives in the
// platform's global point space (package mapper) and as W3C KeyboardEvent.code names.
//
// [INPUT]: protocol
// [OUTPUT]: Backend, Capturer, Input, Clipboard, Frame, Event, ErrUnsupported
// [POS]: interfaces only, no OS code; platform/macos is the only implementation in this release
package platform

import (
	"context"
	"errors"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// ErrUnsupported means this OS has no Remote Desktop backend yet.
var ErrUnsupported = errors.New("remote desktop is not supported on this platform")

// Backend is one operating system's implementation. It is cheap to hold; Open starts the native
// side (for macOS: launches the helper) and so costs a process.
type Backend interface {
	// ID names the backend ("macos", "unsupported", later "linux", "windows").
	ID() string
	// Available reports whether Open can work (helper present and valid, OS APIs there). The reason
	// is for diagnostics and never contains user data.
	Available() (ok bool, reason string)
	// Permissions reads the OS grant state without opening a session.
	Permissions(ctx context.Context) (protocol.PermissionStatus, error)
	// RequestPermission asks the OS to prompt for one permission (a no-op once the user has
	// decided; the app then points them at System Settings) and returns the state afterwards.
	RequestPermission(ctx context.Context, kind protocol.PermissionKind) (protocol.PermissionStatus, error)
	// Open starts the native side for one session.
	Open(ctx context.Context) (Capturer, error)
}

// Capturer is one open native session: capture + encode of one display at a time, input, clipboard.
// Close releases everything (capture, encoder, the native process) and is idempotent.
type Capturer interface {
	Displays(ctx context.Context) ([]protocol.DisplayInfo, error)
	Permissions(ctx context.Context) (protocol.PermissionStatus, error)
	StartCapture(ctx context.Context, cfg protocol.CaptureConfig) (protocol.CaptureStarted, error)
	StopCapture(ctx context.Context) error
	// RequestKeyframe asks for a fresh keyframe (PLI/FIR, a joining viewer, a dropped frame).
	RequestKeyframe()
	// TuneBitrate retargets the encoder without restarting it.
	TuneBitrate(kbps int)

	// Frames yields encoded video; Events yields state changes. Both close when the capturer ends.
	Frames() <-chan Frame
	Events() <-chan Event

	Input() Input
	Clipboard() Clipboard

	// Done closes when the native side is gone (crash, kill, Close); Err says why (nil = requested).
	Done() <-chan struct{}
	Err() error
	Close() error
}

// Screen is the optional capability of a Capturer that can act on the physical screen: black it out, see
// whether the lock screen is up, wake it and type the saved login password into it. The session
// type-asserts it, so a backend without these simply offers none of them.
type Screen interface {
	// SetBlackout blacks every physical display out (on) or restores it; capture is unaffected.
	SetBlackout(on bool) error
	// LockState reports whether the lock screen is up.
	LockState(ctx context.Context) (locked bool, err error)
	// Wake wakes a sleeping display.
	Wake(ctx context.Context) error
	// Unlock types password into the lock screen and reports whether it is still up afterwards.
	Unlock(ctx context.Context, password string) (stillLocked bool, err error)
}

// Windows is the optional capability of a Capturer that can show one application window instead of a
// whole display: list windows and installed apps, open an app, bring a window forward, take a still of
// one. The session type-asserts it; a backend without it offers display mode only. A window capture is
// started through StartCapture with CaptureConfig.WindowID set.
type Windows interface {
	// WindowsSupported reports whether this helper/OS can do window mode at all.
	WindowsSupported() bool
	ListWindows(ctx context.Context) ([]protocol.WindowInfo, error)
	ListApps(ctx context.Context) ([]protocol.AppInfo, error)
	// AppIcon returns the app's 64 px icon as a base64 PNG.
	AppIcon(ctx context.Context, bundleID string) (string, error)
	// OpenApp launches (or re-opens) the app and returns the id of the window to show.
	OpenApp(ctx context.Context, bundleID string) (windowID string, err error)
	// RaiseWindow brings the window (and its app) to the front, un-minimizing it.
	RaiseWindow(ctx context.Context, windowID string) error
	// WindowThumbnail returns a small JPEG still of the window, base64.
	WindowThumbnail(ctx context.Context, windowID string, maxWidth int) (string, error)
}

// AppActions is the optional capability of a Capturer to run the App library's actions (2026-11-16): a new window in an
// app, closing one window, quitting an app. Each one goes through the app's own menu bar or close button, so a save
// dialog still appears on the Mac; nothing is signalled or killed except the force quit the phone asks for separately.
type AppActions interface {
	// NewAppWindow presses the app's New Window item and returns the window it made.
	NewAppWindow(ctx context.Context, bundleID string) (windowID string, err error)
	// CloseWindow presses one window's own close button (leaving full screen first when it is in it).
	CloseWindow(ctx context.Context, windowID string) error
	// QuitApp asks the app to quit; false = still running after the wait (usually a save dialog is up).
	QuitApp(ctx context.Context, bundleID string) (quit bool, err error)
	// ForceQuitApp quits it without asking (unsaved work is lost); the phone asks the person first.
	ForceQuitApp(ctx context.Context, bundleID string) error
}

// AppZoomer is the optional capability of a Capturer to enlarge the text of a fitted window through the app's own
// Zoom In / Zoom Out (2026-11-16, the mechanism Snug uses): the keys go to the app's process, so no menu item has to be
// found and a disabled one does not matter. Only the helper's allow list of apps answers; the steps are remembered per
// app and taken back with the window.
type AppZoomer interface {
	// ZoomWindow presses one step and returns the net steps the window is enlarged by now (0 = the app's own size).
	ZoomWindow(ctx context.Context, windowID, dir string) (steps int, err error)
}

// FitOptions says where a window is fitted.
type FitOptions struct {
	// Stage puts the window on the Stage (a phone-shaped virtual display only the helper owns).
	Stage bool
	// StageWidth is the logical width wanted on the Stage with the phone's proportions (0 = the phone's own width);
	// the app's minimum width may raise it.
	StageWidth float64
}

// FitResult is what the app allowed. Clamped: it needed more room than asked. OnStage: the window sits on the Stage.
type FitResult struct {
	Applied protocol.Rect
	Clamped bool
	OnStage bool
}

// Why a clipboard transfer to or from the Mac's clipboard failed (stable, never content).
var (
	ErrClipboardEmpty = errors.New("clipboard holds no such thing")
	ErrTooLarge       = errors.New("clipboard content too large")
	ErrBadContent     = errors.New("not an image the Mac can read")
)

// MediaExport is what ExportClipboardMedia wrote: the file, its name (the user's content, never logged), size and type.
type MediaExport struct {
	Kind string
	Path string
	Name string
	Size int64
	Mime string
}

// ClipboardMedia is the optional capability of a Capturer to move clipboard images and files between the Mac's clipboard
// and files on disk (2026-11-15). Only ever on the phone's explicit request; the contents are never read otherwise.
type ClipboardMedia interface {
	// SetClipboardMedia puts the file at path on the Mac's clipboard: as an image (ErrBadContent when it is not one the
	// Mac reads) or as a file reference.
	SetClipboardMedia(ctx context.Context, kind, path string) error
	// ExportClipboardMedia writes the clipboard's image (as PNG) or its first file into dir. ErrClipboardEmpty when there
	// is none, ErrTooLarge over maxBytes.
	ExportClipboardMedia(ctx context.Context, kind, dir string, maxBytes int64) (MediaExport, error)
}

// MediaSupport is the optional capability of a Backend to say, without opening a helper, that its capturers are ClipboardMedia.
type MediaSupport interface {
	ClipboardMediaSupported() bool
}

// StageSupport is the optional capability of a Backend to say, without opening a helper, that it can make the Stage.
type StageSupport interface {
	StageSupported() bool
}

// StageDisplayer is the optional capability of a Capturer to show the Stage as a whole display: EnsureStage makes it
// (or finds the live one) and keeps it until ReleaseStage or the end of the helper; the answer is the Stage as a
// display, with its real id, in the same coordinates as Displays. A refusal is `stage_unavailable`.
type StageDisplayer interface {
	EnsureStage(ctx context.Context) (protocol.DisplayInfo, error)
	ReleaseStage(ctx context.Context) error
}

// WindowFitter is the optional capability of a Capturer that can resize a window to the phone's screen and
// give it back. Restore is idempotent and never overwrites a frame the user changed after the fit.
type WindowFitter interface {
	// FitWindow resizes the window to w×h points and reports what the app allowed. With opt.Stage the window is put
	// on the Stage instead of being resized on its own screen; a Mac that cannot make the Stage answers
	// `stage_unavailable` and changes nothing, and the caller asks again without it.
	FitWindow(ctx context.Context, windowID string, w, h float64, opt FitOptions) (FitResult, error)
	// RestoreWindow puts the window back; the outcome is restored, skipped, gone or none (nothing journaled).
	RestoreWindow(ctx context.Context, windowID string) (protocol.RestoreOutcome, error)
}

// WindowMenu is the optional capability of a Capturer that can read and press the menu bar of the app that owns
// a window (through Accessibility). Menu titles are screen content: never log them.
type WindowMenu interface {
	// WindowMenu lists the app's menus (the Apple menu left out).
	WindowMenu(ctx context.Context, windowID string) ([]protocol.MenuItem, error)
	// InvokeMenu presses the item at path (menu index, then submenu indices).
	InvokeMenu(ctx context.Context, windowID string, path []int) error
}

// JournalRestorer is the optional capability of a Backend to give back every window a vanished session
// left fitted (the deferred restore after a lost link, and Solco's start-up), without a session or a helper
// process of its own.
type JournalRestorer interface {
	RestoreJournal(ctx context.Context) error
}

// RegionSupport is the optional capability of a Backend to say, without opening a helper, that its capturers are
// RegionCapturers (zoomed-in region capture, 2026-12-03).
type RegionSupport interface {
	RegionSupported() bool
}

// RegionCapturer is the optional capability of a Capturer to capture just a block of the display (or of the window's
// source rectangle) when CaptureConfig.Region is set. RegionSupported is per helper: an older helper that does not
// announce it would ignore the block and stretch the whole picture into the smaller frame, so the session asks first.
type RegionCapturer interface {
	RegionSupported() bool
}

// RegionMover is the optional capability of a Capturer to move a running block capture to another block of the same size
// without restarting it (no capture restart, no new encoder: a pan of a zoomed-in view costs a frame or two, not a
// restart). MoveRegionSupported is per helper, like RegionSupported.
type RegionMover interface {
	MoveRegionSupported() bool
	MoveRegion(ctx context.Context, r protocol.Region) error
}

// WindowSupport is the optional capability of a Backend to say, without opening a helper, that its
// Capturers implement Windows.
type WindowSupport interface {
	WindowsSupported() bool
}

// Frame is one encoded access unit.
type Frame struct {
	CaptureID uint32
	Keyframe  bool
	PTS       time.Duration
	Data      []byte
}

// EventKind enumerates Event.
type EventKind int

const (
	// EventDisplaysChanged: the display set or geometry changed; Displays is the fresh list.
	EventDisplaysChanged EventKind = iota + 1
	// EventCaptureStopped: the capture ended on its own (display gone, OS stopped it); Err says why.
	EventCaptureStopped
	// EventError: an asynchronous failure the session should surface (e.g. input refused).
	EventError
	// EventWindowGeometry: a window capture moved or its popups changed; Geometry is the fresh placement.
	EventWindowGeometry
	// EventWindowGone: the captured window left (closed, app quit, minimized, hidden); WindowID and GoneReason say which and why.
	EventWindowGone
	// EventFrontApp: another app came to the front; BundleID is all that is said of it.
	EventFrontApp
)

// Event is an asynchronous backend notification.
type Event struct {
	Kind       EventKind
	Displays   []protocol.DisplayInfo
	CaptureID  uint32
	Err        *protocol.Error
	Geometry   *protocol.WindowGeometry
	WindowID   string
	GoneReason protocol.WindowGoneReason
	BundleID   string
}

// Input injects pointer and keyboard events. Pointer positions are global points; Key takes W3C
// KeyboardEvent.code names and returns an error for a key the platform cannot press. ReleaseAll must
// lift every button and key this Input pressed and is safe to call at any time.
type Input interface {
	PointerMove(x, y float64) error
	PointerButton(button string, down bool, x, y float64, clickCount int) error
	Scroll(dx, dy float64) error
	// ScrollPhased scrolls with the phone's touch phase, as a trackpad does: the Mac posts a continuous wheel event
	// (phase, momentum phase, fixed-point deltas), so apps rubber-band and glide with their own physics.
	ScrollPhased(dx, dy float64, phase, momentum string) error
	Key(code string, down bool) error
	Text(text string) error
	ReleaseAll() error
}

// Clipboard moves plain text between the phone and the Mac's pasteboard, only on explicit request.
type Clipboard interface {
	ReadText(ctx context.Context) (string, error)
	WriteText(ctx context.Context, text string) error
}
