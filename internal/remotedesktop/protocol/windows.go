package protocol

// Window mode: the phone looks at (and controls) one application window instead of the whole desktop.
// Window and app ids are opaque to the phone; titles and names are screen content and only ever travel
// over an approved session's control channel. The JSON tags of the types here are also the helper IPC's.

// Rect is a rectangle in the platform's global point space (the space DisplayInfo and mouse events use).
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Contains reports whether the point lies inside r (right and bottom edges excluded).
func (r Rect) Contains(x, y float64) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.Width && y < r.Y+r.Height
}

// WindowInfo is one window the phone may choose.
type WindowInfo struct {
	ID       string  `json:"id"`
	App      string  `json:"app"`
	BundleID string  `json:"bundleId,omitempty"`
	Title    string  `json:"title,omitempty"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	// OnScreen: on a screen right now. False = minimized, hidden or on another Space.
	OnScreen  bool `json:"onScreen"`
	Minimized bool `json:"minimized,omitempty"`
}

// AppInfo is one installed application the phone may open.
type AppInfo struct {
	BundleID string `json:"bundleId"`
	Name     string `json:"name"`
	Running  bool   `json:"running"`
	// Pinyin and Initials are the name spelled on a Latin keyboard ("bei wang lu", "bwl" for 备忘录), so the phone's
	// search takes a Chinese app name typed in Latin letters (2026-11-16). Absent when the name has no Latin form.
	Pinyin   string `json:"pinyin,omitempty"`
	Initials string `json:"initials,omitempty"`
}

// WindowGeometry is where a window capture sits in the global point space. Source is what the video
// shows (the window and its popups, widened to the video's aspect ratio, so a normalised pointer
// position maps linearly onto it); Windows are the rectangles that really belong to the target, and
// input outside them is not forwarded. OnScreen false = the window is captured on its own (another
// Space, minimized) and cannot be controlled until it is activated.
type WindowGeometry struct {
	CaptureID uint32 `json:"captureId"`
	Source    Rect   `json:"source"`
	Windows   []Rect `json:"windows"`
	OnScreen  bool   `json:"onScreen"`
}

// WindowGoneReason says why a window left the session.
type WindowGoneReason string

const (
	GoneClosed    WindowGoneReason = "closed"
	GoneAppQuit   WindowGoneReason = "app_quit"
	GoneMinimized WindowGoneReason = "minimized"
	GoneHidden    WindowGoneReason = "hidden"
)

// Target kinds: what the video shows.
const (
	TargetDisplay = "display"
	TargetWindow  = "window"
	// TargetNone: a session opened idle that has not chosen anything yet; nothing is captured.
	TargetNone = "none"
)

// WindowTarget names the window a window-mode session shows (in SessionState).
type WindowTarget struct {
	ID       string `json:"id"`
	App      string `json:"app"`
	BundleID string `json:"bundleId,omitempty"`
	Title    string `json:"title,omitempty"`
	OnScreen bool   `json:"onScreen"`
}

// Insets are the parts of the phone's screen the video must not sit under (status bar, home indicator, notch), in points.
type Insets struct {
	Top    float64 `json:"top"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
	Right  float64 `json:"right"`
}

// Viewport is the phone's screen as the video sees it, in points. Scale is pixels per point.
type Viewport struct {
	W      float64 `json:"w"`
	H      float64 `json:"h"`
	Scale  float64 `json:"scale"`
	Insets Insets  `json:"insets"`
}

// Size is what the window is fitted to: the screen without the insets.
func (v Viewport) Size() (w, h float64) {
	return v.W - v.Insets.Left - v.Insets.Right, v.H - v.Insets.Top - v.Insets.Bottom
}

// Valid bounds a viewport the phone sent: a real phone or tablet screen, nothing the Mac could be asked to
// make absurd.
func (v Viewport) Valid() bool {
	w, h := v.Size()
	return w >= MinFitPoints && h >= MinFitPoints && w <= MaxFitPoints && h <= MaxFitPoints && v.Scale > 0 && v.Scale <= 6
}

// WindowFit is window.fit: resize the shown window to the phone's viewport (idempotent: the same viewport
// again changes nothing, a rotation is a new viewport).
type WindowFit struct {
	Type     string   `json:"type"`
	Viewport Viewport `json:"viewport"`
	// StageWidth is the Display Size (2026-11-15): the logical width, in points, the window is given on the Stage,
	// with the phone's proportions (0 = the phone's own width). The phone shows less of the app's own pixels per
	// point the wider it is; the app's minimum width may raise it. Ignored when the window is not fitted on the Stage.
	StageWidth float64 `json:"stageWidth,omitempty"`
}

// StageWidthValid bounds a Display Size the phone sent: none, or between a phone and the Stage itself.
func (f WindowFit) StageWidthValid() bool {
	return f.StageWidth == 0 || (f.StageWidth >= MinStageWidth && f.StageWidth <= MaxStageWidth)
}

// Clamped says the app would not shrink to the phone: its minimum width, and the factor the picture is
// scaled by on the phone (phone width / MinW).
type Clamped struct {
	MinW  float64 `json:"minW"`
	Scale float64 `json:"scale"`
}

// RestoreOutcome says what became of a fitted window when the session let it go.
type RestoreOutcome string

const (
	RestoreDone    RestoreOutcome = "restored"
	RestoreSkipped RestoreOutcome = "skipped" // the user moved or resized it after the fit: left as they put it
	RestoreGone    RestoreOutcome = "gone"
	RestoreNone    RestoreOutcome = "none" // nothing was journaled for the window
)

// WindowRestored is the Mac's report that a fitted window was given back (or was left on purpose).
type WindowRestored struct {
	Type     string         `json:"type"`
	WindowID string         `json:"windowId"`
	Outcome  RestoreOutcome `json:"outcome"`
}

// MenuItem is one entry of the shown app's menu bar. Titles are the app's screen content: they reach the phone
// and are never logged. A separator has no title; Children is a submenu.
type MenuItem struct {
	Title     string     `json:"title"`
	Enabled   bool       `json:"enabled"`
	Checked   bool       `json:"checked,omitempty"`
	Separator bool       `json:"separator,omitempty"`
	Shortcut  string     `json:"shortcut,omitempty"`
	Children  []MenuItem `json:"children,omitempty"`
}

// WindowMenu answers window.menu.get: the menus of the app that owns the shown window (the Apple menu left
// out). The index of a menu or item in these arrays is what window.menu.invoke names.
type WindowMenu struct {
	Type     string     `json:"type"`
	WindowID string     `json:"windowId"`
	Items    []MenuItem `json:"items"`
}

// MenuInvoke is window.menu.invoke: press the item at Path (an index into the menus, then into each submenu).
type MenuInvoke struct {
	Type string `json:"type"`
	Path []int  `json:"path"`
}

// Valid bounds a path the phone sent: a few small indices, at least a menu and one of its items.
func (m MenuInvoke) Valid() bool {
	if len(m.Path) < 2 || len(m.Path) > MaxMenuDepth+1 {
		return false
	}
	for _, i := range m.Path {
		if i < 0 || i >= 1000 {
			return false
		}
	}
	return true
}

// InfoCapabilities lists optional features of this Mac's Remote Desktop (GET /remote-desktop).
type InfoCapabilities struct {
	Windows bool `json:"windows,omitempty"`
	// Stage: this Mac can put a fitted window on the Stage and its owner switched "Isolated stage" on. A request can
	// still be refused (`window.fit` then fits on a real screen and `session.state.stage` stays absent).
	Stage bool `json:"stage,omitempty"`
	// ClipboardMedia: the phone may move one clipboard image or file at a time to or from this Mac's clipboard
	// (Full Control only; see the `transfer.*` messages).
	ClipboardMedia bool `json:"clipboardMedia,omitempty"`
	// ScrollFling: the Mac runs the glide after a flick (`pointer.scroll` `ended` with vx / vy); a phone that does not
	// see this keeps gliding by itself with momentum frames.
	ScrollFling bool `json:"scrollFling,omitempty"`
	// Region: the Mac answers `view.region` (zoomed in, it captures just the block the phone shows; see region.go). A
	// phone that does not see this never sends it.
	Region bool `json:"region,omitempty"`
	// Native: `view.region` with `native` is answered too (the whole picture at the display's own pixels). Announced with Region.
	Native bool `json:"native,omitempty"`
	// TrickleICE: incremental ICE candidates over POST /remote-desktop/session/{id}/ice and WS /events rd.ice.
	TrickleICE bool `json:"trickleIce,omitempty"`
}

// StageScale is the pixel density of the Stage: always 2× (Retina), whatever the Mac's own displays are.
const StageScale = 2.0

// Limits of the window-mode messages (they travel the control channel, whose messages stay under 64 KiB).
const (
	MaxWindowsListed  = 60
	MaxAppsListed     = 400
	MaxThumbWidth     = 480
	MaxThumbBytes     = 48 << 10
	MaxIconBytes      = 24 << 10
	MaxBundleIDLength = 256
	MinStageWidth     = 320  // the narrowest Display Size on the Stage
	MaxStageWidth     = 1400 // the Stage's own width
	MinFitPoints      = 100
	MaxFitPoints      = 4000
	MaxMenuDepth      = 3
	MaxMenuBytes      = 56 << 10
)
