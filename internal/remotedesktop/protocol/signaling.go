package protocol

// Host HTTP signalling bodies (GET/POST /api/v3/remote-desktop…). The phone reaches them over whatever
// route already works (LAN, Tailscale, relay) with its device token; media then flows peer to peer.

// State is the Mac-side readiness a phone sees before it connects.
type State string

const (
	StateReady              State = "ready"               // can accept a session
	StateDisabled           State = "disabled"            // switched off in Settings
	StatePermissionRequired State = "permission_required" // Screen Recording missing
	StateBusy               State = "busy"                // a session is active
	StateUnavailable        State = "unavailable"         // no backend / helper missing
)

// Info answers GET /remote-desktop.
type Info struct {
	Protocol        int              `json:"protocol"`
	State           State            `json:"state"`
	Platform        string           `json:"platform,omitempty"`
	Permissions     PermissionStatus `json:"permissions"`
	RequireApproval bool             `json:"requireApproval"`
	Tiers           []Tier           `json:"tiers"`
	// Capabilities names the optional features of this Mac; absent = none beyond the whole desktop.
	Capabilities *InfoCapabilities `json:"capabilities,omitempty"`
}

// Offer is POST /remote-desktop/session. The phone sends a complete (non-trickle) SDP offer with a
// receive-only video transceiver and the two data channels it expects ("control" reliable/ordered,
// "pointer" unordered/maxRetransmits 0).
type Offer struct {
	Protocol  int    `json:"protocol"`
	SDP       string `json:"sdp"`
	Mode      Mode   `json:"mode,omitempty"`      // requested; the Mac user may downgrade
	DisplayID string `json:"displayId,omitempty"` // default: the main display
	Tier      Tier   `json:"tier,omitempty"`      // default: standard
	FPS       int    `json:"fps,omitempty"`       // optional: 30 or 60 (0 = tier default 30) so 60 fps starts without a second capture restart
	// Idle opens the session without capturing anything: the phone picks a window or display next
	// (target.select), so no part of the desktop is captured before it has chosen.
	Idle bool `json:"idle,omitempty"`
	// Optional initial window target + phone viewport/stageWidth so window-mode reconnects and direct opens
	// fit and start capturing in one step without an intermediate un-fitted capture restart.
	WindowID   string    `json:"windowId,omitempty"`
	Viewport   *Viewport `json:"viewport,omitempty"`
	StageWidth float64   `json:"stageWidth,omitempty"`
	// Trickle requests immediate Answer return without waiting for ICE gathering; candidates stream incrementally.
	Trickle bool `json:"trickle,omitempty"`
}

// ICECandidate is one trickle ICE candidate (same shape as WebRTC RTCIceCandidateInit). Never log Candidate verbatim.
type ICECandidate struct {
	Candidate     string  `json:"candidate"`
	SDPMid        *string `json:"sdpMid,omitempty"`
	SDPMLineIndex *uint16 `json:"sdpMLineIndex,omitempty"`
}

// ICECandidatesBatch is POST /remote-desktop/session/{id}/ice.
type ICECandidatesBatch struct {
	Candidates []ICECandidate `json:"candidates"`
}

// Answer is the reply to an accepted Offer.
type Answer struct {
	SessionID string       `json:"sessionId"`
	SDP       string       `json:"sdp"`
	State     SessionState `json:"state"`
}

// SessionState is what the Mac tells the phone about the running session, in the answer and again on
// the control channel whenever it changes (display switch, quality change, mode change).
type SessionState struct {
	Mode      Mode          `json:"mode"`
	DisplayID string        `json:"displayId"`
	Displays  []DisplayInfo `json:"displays"`
	Tier      Tier          `json:"tier"`
	Width     int           `json:"width"` // the full picture's encoded size (taps and the letterbox are laid out on it)
	Height    int           `json:"height"`
	FPS       int           `json:"fps"`
	Hardware  bool          `json:"hardware"`
	Cursor    bool          `json:"cursor"` // the Mac's pointer is drawn in the video
	// Blackout: the Mac's own screens are blacked out (anti-peek); the video is unaffected.
	Blackout bool `json:"blackout,omitempty"`
	// Locked: the Mac's lock screen is up. CanUnlock: the Mac holds a saved login password the phone may
	// ask it to type (never sent to the phone).
	Locked    bool `json:"locked,omitempty"`
	CanUnlock bool `json:"canUnlock,omitempty"`
	// Region is the block of the picture the video holds right now (absent = the whole picture), set once the capture
	// that makes it is running. The frame is the block's pixels at its own aspect; Width/Height stay the full picture's.
	Region *Region `json:"region,omitempty"`
	// FrameWidth/FrameHeight are the encoded frame's pixel size while Region is set (the frame is the block's pixels, not the
	// picture's); absent otherwise, when the frame is Width×Height. The phone lays its video surface out at this size.
	FrameWidth  int `json:"frameWidth,omitempty"`
	FrameHeight int `json:"frameHeight,omitempty"`
	// PointWidth is the width, in Mac points, of the area the picture shows (the display, or the captured window's source
	// rectangle): what the phone scales a finger's travel by so a swipe moves the content as far as the finger went.
	PointWidth float64 `json:"pointWidth,omitempty"`
	// Native: the video is the whole picture at the display's own pixels (view.region with native, 2026-12-03); FrameWidth/
	// FrameHeight then hold that size and Region is absent.
	Native bool `json:"native,omitempty"`
	// Target is what the video shows: "display" (absent = display), "window" or "none" (idle, nothing
	// chosen yet or the window left). Window names the window while Target is "window".
	Target string        `json:"target,omitempty"`
	Window *WindowTarget `json:"window,omitempty"`
	// Fitted: the window was resized to the phone's screen (and will be given back). Clamped: the app kept
	// it wider than asked, so the picture is scaled down on the phone.
	Fitted  bool     `json:"fitted,omitempty"`
	Clamped *Clamped `json:"clamped,omitempty"`
	// Zoom is how many steps the shown app's own text size was enlarged (⌘+ minus ⌘-), taken back when the window is given
	// back (2026-11-16). Absent = 0, the app's own size.
	Zoom int `json:"zoom,omitempty"`
	// Stage: the fitted window sits on the Stage, a phone-shaped virtual display of the Mac's own, not on one of
	// the user's screens (2026-11-15). Absent = fitted on a real screen, or not fitted.
	Stage bool `json:"stage,omitempty"`
	// StageWidth: the window's logical width on the Stage in points (what the Display Size came to after the app's
	// own minimum); the phone divides its width by it for the scale it shows. Present with Stage.
	StageWidth float64 `json:"stageWidth,omitempty"`
	// FrontApp: the bundle id of the app in front on the Mac, for the phone's per-app shortcut bar (2026-11-15). Said
	// only to a Full Control session, and only the bundle id: no name, no title. Absent until the Mac reports it.
	FrontApp string `json:"frontApp,omitempty"`
}

// DeviceInfo identifies the phone to the authorizer and the session list. ID is the paired device id.
type DeviceInfo struct {
	ID   string
	Name string
}
