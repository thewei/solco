package helperipc

import (
	"encoding/json"

	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// Command ops (Go → helper). Mirrors `Op` in the helper's Messages.swift.
const (
	OpDisplaysList       = "displays.list"
	OpStageEnsure        = "stage.ensure"
	OpStageRelease       = "stage.release"
	OpClipboardMediaSet  = "clipboard.media.set"
	OpClipboardMediaGet  = "clipboard.media.get"
	OpPermissionsCheck   = "permissions.check"
	OpPermissionsRequest = "permissions.request"
	OpCaptureStart       = "capture.start"
	OpCaptureStop        = "capture.stop"
	OpCaptureKeyframe    = "capture.keyframe"
	OpCaptureTune        = "capture.tune"
	OpCaptureRegionMove  = "capture.region.move"
	OpInputMouse         = "input.mouse"
	OpInputScroll        = "input.scroll"
	OpInputKey           = "input.key"
	OpInputText          = "input.text"
	OpInputReleaseAll    = "input.release_all"
	OpClipboardRead      = "clipboard.read"
	OpClipboardWrite     = "clipboard.write"
	OpPrivacySet         = "privacy.set"
	OpScreenState        = "screen.state"
	OpScreenWake         = "screen.wake"
	OpScreenUnlock       = "screen.unlock"
	OpWindowsList        = "windows.list"
	OpAppsList           = "apps.list"
	OpAppIcon            = "app.icon"
	OpAppOpen            = "app.open"
	// OpWindowClose presses one window's own close button (WindowArgs).
	// OpWindowZoom presses the app's own Zoom In / Zoom Out n times (ZoomArgs → ZoomResult).
	OpWindowZoom  = "window.zoom"
	OpWindowClose = "window.close"
	// OpAppNewWindow presses an app's New Window menu item (BundleArgs → AppOpenResult).
	OpAppNewWindow = "app.new_window"
	// OpAppQuit asks an app to quit (QuitArgs → AppQuitResult).
	OpAppQuit          = "app.quit"
	OpWindowRaise      = "window.raise"
	OpWindowThumb      = "window.thumb"
	OpWindowFit        = "window.fit"
	OpWindowRestore    = "window.restore"
	OpWindowMenu       = "window.menu"
	OpWindowMenuInvoke = "window.menu.invoke"
	OpShutdown         = "shutdown"
)

// Capabilities the helper announces in its Hello that window mode needs.
const (
	CapWindowCapture  = "capture.window"
	CapWindowCatalog  = "window.catalog"
	CapAppCatalog     = "app.catalog"
	CapWindowFit      = "window.fit"
	CapWindowStage    = "window.stage"
	CapWindowMenu     = "window.menu"
	CapClipboardMedia = "clipboard.media"
	CapCaptureRegion  = "capture.region" // CaptureConfig.Region: capture a block of the display / window source (2026-12-03)
	// CapCaptureRegionMove: OpCaptureRegionMove moves the running capture's block (same size) without restarting it.
	CapCaptureRegionMove = "capture.region.move"
)

// Event names (helper → Go).
const (
	EventDisplaysChanged = "displays.changed"
	EventCaptureStopped  = "capture.stopped"
	EventError           = "error"
	EventWindowGeometry  = "window.geometry"
	EventWindowGone      = "window.gone"
	EventAppFront        = "app.front"
)

// FrontApp is the app in front (bundle id only), reported when it changes.
type FrontApp struct {
	BundleID string `json:"bundleId"`
}

// Hello is the helper's first message; Token proves it is the process we launched.
type Hello struct {
	T               string   `json:"t"`
	ProtocolVersion int      `json:"protocolVersion"`
	HelperVersion   string   `json:"helperVersion"`
	Token           string   `json:"token"`
	PID             int32    `json:"pid"`
	Capabilities    []string `json:"capabilities"`
}

// HelloAck answers Hello.
type HelloAck struct {
	T               string         `json:"t"`
	ProtocolVersion int            `json:"protocolVersion"`
	OK              bool           `json:"ok"`
	Error           *ProtocolError `json:"error,omitempty"`
}

// ProtocolError is the helper's failure shape; Code values are those of the helper's ErrorCode enum.
type ProtocolError struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

func (e *ProtocolError) Error() string {
	if e.Message == "" {
		return "helper: " + e.Code
	}
	return "helper: " + e.Code + ": " + e.Message
}

// Helper error codes (ProtocolError.Code).
const (
	CodeProtocolMismatch          = "protocol_mismatch"
	CodeBadRequest                = "bad_request"
	CodeUnknownOp                 = "unknown_op"
	CodePermissionScreenRecording = "permission_screen_recording"
	CodePermissionAccessibility   = "permission_accessibility"
	CodeDisplayNotFound           = "display_not_found"
	CodeCaptureFailed             = "capture_failed"
	CodeEncoderUnavailable        = "encoder_unavailable"
	CodeEncoderFailed             = "encoder_failed"
	CodeNotCapturing              = "not_capturing"
	CodeInputFailed               = "input_failed"
	CodeWindowNotFound            = "window_not_found"
	CodeAppNotFound               = "app_not_found"
	CodeAppOpenFailed             = "app_open_failed"
	CodeFitUnavailable            = "fit_unavailable"
	CodeStageUnavailable          = "stage_unavailable"
	CodeMenuUnavailable           = "menu_unavailable"
	CodeMenuItemUnavailable       = "menu_item_unavailable"
	CodeWindowUnresponsive        = "window_unresponsive"
	CodeAppUnresponsive           = "app_unresponsive"
	CodeZoomUnavailable           = "zoom_unavailable"
	CodeClipboardEmpty            = "clipboard_empty"
	CodeClipboardTooLarge         = "clipboard_too_large"
	CodeClipboardBadContent       = "clipboard_bad_content"
	CodeInternal                  = "internal"
)

type command struct {
	T    string `json:"t"`
	ID   int64  `json:"id"`
	Op   string `json:"op"`
	Args any    `json:"args"`
}

type replyEnvelope struct {
	T      string          `json:"t"`
	ID     int64           `json:"id"`
	OK     bool            `json:"ok"`
	Error  *ProtocolError  `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

type eventEnvelope struct {
	T    string          `json:"t"`
	Ev   string          `json:"ev"`
	Data json.RawMessage `json:"data"`
}

// Event is an unsolicited helper message.
type Event struct {
	Name string
	Data json.RawMessage
}

// DisplaysResult is the result of displays.list and the data of displays.changed.
type DisplaysResult struct {
	Displays []protocol.DisplayInfo `json:"displays"`
}

// CaptureStopped is the data of capture.stopped (Error nil = a normal stop).
type CaptureStopped struct {
	CaptureID uint32         `json:"captureId"`
	Error     *ProtocolError `json:"error,omitempty"`
}

// Args of the input ops. Positions are global points already mapped by package mapper.
type MouseArgs struct {
	Action     string  `json:"action"` // move | down | up
	Button     string  `json:"button,omitempty"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	ClickCount int     `json:"clickCount,omitempty"`
}

// ScrollArgs is input.scroll: Mac points, with the touch phase the phone's fingers are in. `continuous` makes the
// helper post a trackpad-style pixel wheel event (phases and momentum) rather than a bare wheel tick.
type ScrollArgs struct {
	DX         float64 `json:"dx"`
	DY         float64 `json:"dy"`
	Phase      string  `json:"phase,omitempty"`    // began | changed | ended
	Momentum   string  `json:"momentum,omitempty"` // begin | continue | end
	Continuous bool    `json:"continuous,omitempty"`
}

type KeyArgs struct {
	Code uint16 `json:"code"`
	Down bool   `json:"down"`
}

type TextArgs struct {
	Text string `json:"text"`
}

type TuneArgs struct {
	BitrateKbps *int `json:"bitrateKbps,omitempty"`
}

// RegionMoveArgs is the new block of the running capture (the same size as the current one).
type RegionMoveArgs struct {
	Region protocol.Region `json:"region"`
}

type PermissionRequestArgs struct {
	Kind protocol.PermissionKind `json:"kind"`
}

// PrivacyArgs blacks the physical screens out (On) or restores them.
type PrivacyArgs struct {
	On bool `json:"on"`
}

// ScreenState answers screen.state and screen.unlock: whether the lock screen is up (after the attempt).
type ScreenState struct {
	Locked bool `json:"locked"`
}

// UnlockArgs carries the Mac login password to the helper for one typing; it is never logged or kept.
type UnlockArgs struct {
	Password string `json:"password"`
}

// WindowsResult is the result of windows.list.
type WindowsResult struct {
	Windows []protocol.WindowInfo `json:"windows"`
}

// AppsResult is the result of apps.list.
type AppsResult struct {
	Apps []protocol.AppInfo `json:"apps"`
}

// BundleArgs names an application (app.icon, app.open).
type BundleArgs struct {
	BundleID string `json:"bundleId"`
}

// AppIconResult is the result of app.icon: a 64 px PNG, base64.
type AppIconResult struct {
	BundleID string `json:"bundleId"`
	PNG      string `json:"png"`
}

// AppOpenResult is the result of app.open: the window to show.
type AppOpenResult struct {
	WindowID string `json:"windowId"`
}

// WindowArgs names a window (window.raise).
type WindowArgs struct {
	WindowID string `json:"windowId"`
}

// ThumbArgs asks for a still of one window.
type ThumbArgs struct {
	WindowID string `json:"windowId"`
	MaxWidth int    `json:"maxWidth"`
}

// ThumbResult is the result of window.thumb: a JPEG, base64.
type ThumbResult struct {
	WindowID string `json:"windowId"`
	JPEG     string `json:"jpeg"`
}

// ZoomArgs is window.zoom: this window's app is zoomed in, out, or back to nothing.
type ZoomArgs struct {
	WindowID string `json:"windowId"`
	Dir      string `json:"dir"` // in | out | reset
}

// ZoomResult is window.zoom's answer: the net steps the window is enlarged by now.
type ZoomResult struct {
	WindowID string `json:"windowId"`
	Steps    int    `json:"steps"`
}

// WindowGone is the data of the window.gone event.
type WindowGone struct {
	WindowID string                    `json:"windowId"`
	Reason   protocol.WindowGoneReason `json:"reason"`
}

// FitArgs is window.fit: resize the window to this many points.
type FitArgs struct {
	WindowID string  `json:"windowId"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	// Stage asks for the Stage (a virtual display the helper owns); StageWidth is the logical width wanted there
	// (0 = the phone's own width).
	Stage      bool    `json:"stage,omitempty"`
	StageWidth float64 `json:"stageWidth,omitempty"`
}

// FitResult is what the app allowed (read back); Clamped = it kept the window bigger or smaller than asked.
type FitResult struct {
	WindowID string        `json:"windowId"`
	Applied  protocol.Rect `json:"applied"`
	Clamped  bool          `json:"clamped"`
	OnStage  bool          `json:"onStage,omitempty"`
}

// MenuItem mirrors the helper's menu entry; the tags are the helper's own.
type MenuItem struct {
	Title     string     `json:"title"`
	Enabled   bool       `json:"enabled"`
	Checked   bool       `json:"checked"`
	Separator bool       `json:"separator"`
	Shortcut  string     `json:"shortcut,omitempty"`
	Children  []MenuItem `json:"children,omitempty"`
}

// MenuResult is the result of window.menu.
type MenuResult struct {
	WindowID string     `json:"windowId"`
	Items    []MenuItem `json:"items"`
}

// MenuInvokeArgs is window.menu.invoke.
type MenuInvokeArgs struct {
	WindowID string `json:"windowId"`
	Path     []int  `json:"path"`
}

// QuitArgs is app.quit: which app, and whether to force it (the phone asks first: unsaved work is lost).
type QuitArgs struct {
	BundleID string `json:"bundleId"`
	Force    bool   `json:"force,omitempty"`
}

// AppQuitResult is app.quit's answer: Quit is false when the app is still there after the wait (a save dialog), and
// Forced is set when it was force quit instead of asked.
type AppQuitResult struct {
	Quit   bool `json:"quit"`
	Forced bool `json:"forced,omitempty"`
}

// RestoreArgs is window.restore; no WindowID = every journaled window.
type RestoreArgs struct {
	WindowID string `json:"windowId,omitempty"`
}

// RestoreEntry is the outcome for one window: restored / skipped / gone / none.
type RestoreEntry struct {
	WindowID string `json:"windowId"`
	Outcome  string `json:"outcome"`
}

// RestoreResult is the result of window.restore and of the one-shot `restore-journal`.
type RestoreResult struct {
	Results []RestoreEntry `json:"results"`
}

// MediaSetArgs is `clipboard.media.set`: the file at Path goes on the pasteboard as a Kind ("image" or "file").
type MediaSetArgs struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

// MediaGetArgs is `clipboard.media.get`: the pasteboard's Kind is exported into Dir, at most MaxBytes.
type MediaGetArgs struct {
	Kind     string `json:"kind"`
	Dir      string `json:"dir"`
	MaxBytes int64  `json:"maxBytes"`
}

// MediaGetResult is what was exported.
type MediaGetResult struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
}
