package protocol

import (
	"encoding/json"
	"fmt"
)

// Control-channel messages: JSON text frames on the "control" (reliable, ordered) and "pointer"
// (unordered, no retransmits) data channels. Pointer coordinates are normalised (0…1) against the
// *video content*, so letterboxing, zoom, pan, rotation and safe areas on the phone never reach the
// Mac; the Mac maps them onto the current display (package mapper).
//
// Ordering: every pointer event carries Seq, monotonic per session across both channels. A pointer
// move that arrives after a newer button event (the unreliable channel overtakes nothing, but the
// reliable one can) is stale and dropped, so a drag's button state and position never disagree.

// Message types, phone → Mac.
const (
	TypePointerMove   = "pointer.move"
	TypePointerButton = "pointer.button"
	TypePointerScroll = "pointer.scroll"
	TypeKey           = "key"
	TypeTextInsert    = "text.insert"
	TypeClipboardSet  = "clipboard.set"
	TypeClipboardGet  = "clipboard.get"
	TypeDisplaySelect = "display.select"
	TypeQualitySet    = "quality.set"
	// (view.region is declared with the region maths in region.go)
	TypeCursorSet     = "cursor.set"
	TypePrivacySet    = "privacy.set"
	TypeUnlockRequest = "unlock.request"
	TypeKeyframe      = "keyframe.request"
	TypePing          = "ping"
	TypeSessionEnd    = "session.end"
	TypeReleaseAll    = "input.release_all"
	TypeStatsRequest  = "stats.request"
	TypeWindowsList   = "windows.list"
	TypeAppsList      = "apps.list"
	TypeAppIconGet    = "app.icon.get"
	TypeThumbGet      = "window.thumb.get"
	TypeTargetSelect  = "target.select"
	TypeTargetActive  = "target.activate"
	TypeWindowFit     = "window.fit"
	TypeWindowFitOff  = "window.fit.off"
	TypeAppOpen       = "app.open"
	TypeMenuGet       = "window.menu.get"
	// App library actions (2026-11-16): a new window in an app, closing one window, quitting an app.
	TypeWindowZoom   = "window.zoom"
	TypeWindowClose  = "window.close"
	TypeAppNewWindow = "app.new_window"
	TypeAppQuit      = "app.quit"
	TypeMenuInvoke   = "window.menu.invoke"

	// Mac → phone.
	TypeSessionState  = "session.state"
	TypeClipboardText = "clipboard.text"
	TypeError         = "error"
	TypePong          = "pong"
	TypeStats         = "stats"
	TypeWindows       = "windows.snapshot"
	TypeApps          = "apps.snapshot"
	TypeAppIcon       = "app.icon"
	TypeThumb         = "window.thumb"
	TypeAppOpening    = "app.opening"
	TypeAppOpenFailed = "app.open_failed"
	TypeWindowGone    = "window.gone"
	TypeWindowRestore = "window.restored"
	TypeWindowZoomed  = "window.zoomed"
	TypeWindowClosed  = "window.closed"
	TypeMenu          = "window.menu"
)

// Button names for TypePointerButton.
const (
	ButtonLeft   = "left"
	ButtonRight  = "right"
	ButtonMiddle = "middle"
)

// Limits that keep a misbehaving or hostile peer bounded.
const (
	MaxMessageBytes    = 64 << 10 // one data-channel message
	MaxTextInsertRunes = 4096
	MaxClipboardBytes  = 256 << 10 // text only in v1
	MaxScrollDelta     = 4000      // points per message
)

// Envelope is the first decoding pass: which message is it?
type Envelope struct {
	Type string `json:"type"`
}

// PointerMove / PointerButton / PointerScroll. X, Y are normalised to the video content.
type PointerMove struct {
	Type      string  `json:"type"`
	Seq       uint64  `json:"seq"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	DisplayID string  `json:"displayId,omitempty"`
}

type PointerButton struct {
	Type       string  `json:"type"`
	Seq        uint64  `json:"seq"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Button     string  `json:"button"`
	Down       bool    `json:"down"`
	ClickCount int     `json:"clickCount,omitempty"`
	DisplayID  string  `json:"displayId,omitempty"`
}

// PointerScroll deltas are in points; positive Dy scrolls the view down.
type PointerScroll struct {
	Type string  `json:"type"`
	Seq  uint64  `json:"seq"`
	DX   float64 `json:"dx"`
	DY   float64 `json:"dy"`
	// Phase and Momentum are the touch phases the phone's fingers (and its glide) are in, so the Mac posts a
	// *continuous* wheel event the way a trackpad does: apps then rubber-band at the ends and scroll with their own
	// momentum handling instead of seeing a series of separate wheel ticks (2026-11-16). Absent = a plain wheel tick.
	Phase    string `json:"phase,omitempty"`
	Momentum string `json:"momentum,omitempty"`
	// VX, VY (Mac points per second) ride on the `ended` of a flick: the phone measured how fast the fingers were
	// moving as they lifted, and the Mac itself runs the glide that follows (2026-11-19, as Snug does) — a glide timed
	// on the phone and sent over the lossy channel arrived in lumps. Absent = no glide from the Mac (an older phone
	// glides by itself with `momentum` frames).
	VX float64 `json:"vx,omitempty"`
	VY float64 `json:"vy,omitempty"`
}

// MaxFlingSpeed caps a flick's release speed (Mac points per second), as Snug's 4000.
const MaxFlingSpeed = 4000.0

// Scroll phases shared with the phone (kCGScrollWheelEventScrollPhase / …MomentumPhase names).
const (
	ScrollPhaseBegan   = "began"
	ScrollPhaseChanged = "changed"
	ScrollPhaseEnded   = "ended"
	ScrollMomBegin     = "begin"
	ScrollMomContinue  = "continue"
	ScrollMomEnd       = "end"
)

// Valid: the known phases only, and a momentum phase only with no finger phase.
func (p PointerScroll) Valid() bool {
	okPhase := p.Phase == "" || p.Phase == ScrollPhaseBegan || p.Phase == ScrollPhaseChanged || p.Phase == ScrollPhaseEnded
	okMom := p.Momentum == "" || p.Momentum == ScrollMomBegin || p.Momentum == ScrollMomContinue || p.Momentum == ScrollMomEnd
	okFling := (p.VX == 0 && p.VY == 0) || p.Phase == ScrollPhaseEnded
	return okPhase && okMom && okFling && !(p.Phase != "" && p.Momentum != "")
}

// KeyEvent is one physical key transition. Code uses W3C KeyboardEvent.code names ("KeyA", "Digit1",
// "Enter", "MetaLeft", "ArrowUp", "F5" …); shortcuts are modifier downs, the key, then ups — never a
// pre-joined string.
type KeyEvent struct {
	Type string `json:"type"`
	Code string `json:"code"`
	Down bool   `json:"down"`
}

// TextInsert types literal Unicode text (committed IME / dictation output) without needing a
// physical key per character.
type TextInsert struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ClipboardSet struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type DisplaySelect struct {
	Type      string `json:"type"`
	DisplayID string `json:"displayId"`
}

// BundleRef names an application (app.open, app.icon.get, app.opening).
type BundleRef struct {
	Type     string `json:"type"`
	BundleID string `json:"bundleId"`
}

// ThumbGet asks for one still picture of a window.
type ThumbGet struct {
	Type     string `json:"type"`
	WindowID string `json:"windowId"`
	MaxWidth int    `json:"maxWidth,omitempty"`
}

// TargetSelect switches what the video shows: a display, or one window (ID is then a window id).
type TargetSelect struct {
	Type string `json:"type"`
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type QualitySet struct {
	Type string `json:"type"`
	Tier Tier   `json:"tier"`
	// FPS is the frame rate, 30 or 60; absent or 0 leaves it as it is (a phone that predates it never sends it).
	FPS int `json:"fps,omitempty"`
}

// CursorSet shows or hides the Mac's pointer in the video (the phone draws its own in trackpad mode).
type CursorSet struct {
	Type    string `json:"type"`
	Visible bool   `json:"visible"`
}

// PrivacySet blacks the Mac's own screens out (On) or brings them back; the video the phone sees is unchanged.
type PrivacySet struct {
	Type string `json:"type"`
	On   bool   `json:"on"`
}

type Ping struct {
	Type string `json:"type"`
	T    int64  `json:"t"`
}

// Mac → phone.

type SessionStateMsg struct {
	Type string `json:"type"`
	SessionState
}

type ClipboardText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ErrorMsg struct {
	Type    string    `json:"type"`
	Code    ErrorCode `json:"code"`
	Message string    `json:"message,omitempty"`
	// WindowID is set on the menu errors: the window they are about (the phone may have moved on since).
	WindowID string `json:"windowId,omitempty"`
}

type Pong struct {
	Type string `json:"type"`
	T    int64  `json:"t"`
}

type StatsMsg struct {
	Type string `json:"type"`
	ConnectionStats
}

// WindowsSnapshot answers windows.list.
type WindowsSnapshot struct {
	Type    string       `json:"type"`
	Windows []WindowInfo `json:"windows"`
}

// Zoom directions of window.zoom. `reset` returns the app to the size it had before the phone touched it.
const (
	ZoomIn   = "in"
	ZoomOut  = "out"
	ZoomNone = "reset"
)

// MaxTextSteps is the most steps a window's text can be enlarged by (the helper stops there; the phone offers up to it).
const MaxTextSteps = 8

// WindowZoom is window.zoom: press the shown app's own Zoom In (⌘+) or Zoom Out (⌘-) once (2026-11-16, the mechanism
// Snug uses: the keys go to the app's process, not to a menu item). Only the apps on the helper's allow list answer;
// the steps are remembered per app and taken back when the window is given back.
type WindowZoom struct {
	Type     string `json:"type"`
	WindowID string `json:"windowId,omitempty"`
	Dir      string `json:"dir"`
}

// Valid: the three directions.
func (z WindowZoom) Valid() bool { return z.Dir == ZoomIn || z.Dir == ZoomOut || z.Dir == ZoomNone }

// WindowZoomed answers window.zoom: the net steps the window is now enlarged by (0 = the app's own size).
type WindowZoomed struct {
	Type     string `json:"type"`
	WindowID string `json:"windowId"`
	Steps    int    `json:"steps"`
}

// WindowRef names one window (window.close).
type WindowRef struct {
	Type     string `json:"type"`
	WindowID string `json:"windowId"`
}

// QuitRef is app.quit: which app, and whether to force it. Force is only ever sent after the person confirmed on the
// phone that unsaved work may be lost.
type QuitRef struct {
	Type     string `json:"type"`
	BundleID string `json:"bundleId"`
	Force    bool   `json:"force,omitempty"`
}

// WindowClosed answers window.close: the window is being closed (a "save changes?" dialog appears on the Mac).
type WindowClosed struct {
	Type     string `json:"type"`
	WindowID string `json:"windowId"`
}

// AppQuit answers app.quit: Quit false = the app is still there after the wait (usually a save dialog is up).
type AppQuit struct {
	Type     string `json:"type"`
	BundleID string `json:"bundleId"`
	Quit     bool   `json:"quit"`
	Forced   bool   `json:"forced,omitempty"`
}

// AppsSnapshot answers apps.list.
type AppsSnapshot struct {
	Type string    `json:"type"`
	Apps []AppInfo `json:"apps"`
}

// AppIcon answers app.icon.get: a 64 px PNG, base64.
type AppIcon struct {
	Type     string `json:"type"`
	BundleID string `json:"bundleId"`
	PNG      string `json:"png"`
}

// WindowThumb answers window.thumb.get: a small JPEG, base64.
type WindowThumb struct {
	Type     string `json:"type"`
	WindowID string `json:"windowId"`
	JPEG     string `json:"jpeg"`
}

// AppOpenFailed says an app.open did not end in a window. Reason is a stable word, never app content.
type AppOpenFailed struct {
	Type     string `json:"type"`
	BundleID string `json:"bundleId"`
	Reason   string `json:"reason"`
}

// WindowGone says the window the video showed is no longer there; the session lives on with nothing captured.
type WindowGone struct {
	Type     string           `json:"type"`
	WindowID string           `json:"windowId"`
	Reason   WindowGoneReason `json:"reason"`
}

// Marshal encodes a Mac → phone message, filling its Type.
func Marshal(msg any) ([]byte, error) {
	switch m := msg.(type) {
	case SessionStateMsg:
		m.Type = TypeSessionState
		return json.Marshal(m)
	case ClipboardText:
		m.Type = TypeClipboardText
		return json.Marshal(m)
	case TransferOffer:
		m.Type = TypeTransferOffer
		return json.Marshal(m)
	case TransferNote: // the caller names its kind (ready, ack, end, done, refused, cancel)
		return json.Marshal(m)
	case ErrorMsg:
		m.Type = TypeError
		return json.Marshal(m)
	case Pong:
		m.Type = TypePong
		return json.Marshal(m)
	case WindowsSnapshot:
		m.Type = TypeWindows
		if m.Windows == nil {
			m.Windows = []WindowInfo{}
		}
		return json.Marshal(m)
	case AppsSnapshot:
		m.Type = TypeApps
		if m.Apps == nil {
			m.Apps = []AppInfo{}
		}
		return json.Marshal(m)
	case AppIcon:
		m.Type = TypeAppIcon
		return json.Marshal(m)
	case WindowThumb:
		m.Type = TypeThumb
		return json.Marshal(m)
	case BundleRef:
		m.Type = TypeAppOpening
		return json.Marshal(m)
	case AppOpenFailed:
		m.Type = TypeAppOpenFailed
		return json.Marshal(m)
	case WindowGone:
		m.Type = TypeWindowGone
		return json.Marshal(m)
	case WindowRestored:
		m.Type = TypeWindowRestore
		return json.Marshal(m)
	case WindowClosed:
		m.Type = TypeWindowClosed
		return json.Marshal(m)
	case WindowZoomed:
		m.Type = TypeWindowZoomed
		return json.Marshal(m)
	case AppQuit:
		m.Type = TypeAppQuit
		return json.Marshal(m)
	case WindowMenu:
		m.Type = TypeMenu
		if m.Items == nil {
			m.Items = []MenuItem{}
		}
		return json.Marshal(m)
	case StatsMsg:
		m.Type = TypeStats
		return json.Marshal(m)
	}
	return nil, fmt.Errorf("protocol: cannot marshal %T", msg)
}

// Decode parses one phone → Mac message into its typed struct. Unknown types and malformed bodies are
// errors (the session answers with an error message rather than guessing).
func Decode(data []byte) (any, error) {
	if len(data) > MaxMessageBytes {
		return nil, Errf(CodeBadRequest, "message too large")
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, Errf(CodeBadRequest, "not json")
	}
	if msg, ok, err := decodeTransfer(env.Type, data); ok {
		return msg, err
	}
	var target any
	switch env.Type {
	case TypePointerMove:
		target = &PointerMove{}
	case TypePointerButton:
		target = &PointerButton{}
	case TypePointerScroll:
		var sc PointerScroll
		if err := json.Unmarshal(data, &sc); err != nil || !sc.Valid() {
			return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
		}
		return &sc, nil
	case TypeKey:
		target = &KeyEvent{}
	case TypeTextInsert:
		target = &TextInsert{}
	case TypeClipboardSet:
		target = &ClipboardSet{}
	case TypeDisplaySelect:
		target = &DisplaySelect{}
	case TypeQualitySet:
		target = &QualitySet{}
	case TypeRegionSet:
		var rs RegionSet
		if err := json.Unmarshal(data, &rs); err != nil || (rs.Region != nil && !rs.Region.Valid()) {
			return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
		}
		return &rs, nil
	case TypeCursorSet:
		target = &CursorSet{}
	case TypePrivacySet:
		target = &PrivacySet{}
	case TypePing:
		target = &Ping{}
	case TypeAppOpen, TypeAppIconGet, TypeAppNewWindow:
		target = &BundleRef{}
	case TypeWindowZoom:
		var z WindowZoom
		if err := json.Unmarshal(data, &z); err != nil || !z.Valid() {
			return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
		}
		return &z, nil
	case TypeWindowClose:
		var w WindowRef
		if err := json.Unmarshal(data, &w); err != nil || w.WindowID == "" {
			return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
		}
		return &w, nil
	case TypeAppQuit:
		var q QuitRef
		if err := json.Unmarshal(data, &q); err != nil || q.BundleID == "" || len(q.BundleID) > MaxBundleIDLength {
			return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
		}
		return &q, nil
	case TypeThumbGet:
		target = &ThumbGet{}
	case TypeTargetSelect:
		target = &TargetSelect{}
	case TypeWindowFit:
		var fit WindowFit
		if err := json.Unmarshal(data, &fit); err != nil || !fit.StageWidthValid() {
			return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
		}
		return &fit, nil
	case TypeMenuInvoke:
		var inv MenuInvoke
		if err := json.Unmarshal(data, &inv); err != nil || !inv.Valid() {
			return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
		}
		return &inv, nil
	case TypeClipboardGet, TypeKeyframe, TypeSessionEnd, TypeReleaseAll, TypeStatsRequest, TypeUnlockRequest, TypeWindowsList, TypeAppsList, TypeTargetActive, TypeWindowFitOff, TypeMenuGet:
		return &env, nil
	default:
		return nil, Errf(CodeBadRequest, "unknown message type")
	}
	if err := json.Unmarshal(data, target); err != nil {
		return nil, Errf(CodeBadRequest, "malformed %s", env.Type)
	}
	return target, nil
}
