// Package session runs one authorised Remote Desktop session: it joins a platform.Capturer
// (screen + input + clipboard) to a Link (the WebRTC peer) and owns everything between them —
// the capture lifecycle (started when the phone is connected, restarted on display or quality
// changes, stopped on any end), the phone's control messages (pointer, keys, text, clipboard,
// display and quality choices), view-only enforcement, pointer ordering, bitrate/stat reporting
// and, above all, the guarantee that a lost phone never leaves a key or button held down on the Mac.
//
// It knows nothing about Pion, Unix sockets or Swift; it talks to interfaces so tests drive it with
// fakes and a Linux/Windows backend slots in unchanged.
//
// [INPUT]: platform (Capturer), protocol, mapper
// [OUTPUT]: Session (New/Attach/Prepare/OnControl/OnPointer/OnLinkState/Close/Info), Link, Config
// [POS]: the behavioural core of Remote Desktop; every rule in the product spec's §6, §7, §8 lands here
package session

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// Link is the phone connection as the session sees it (implemented by *rtc.Peer).
type Link interface {
	WriteVideo(annexB []byte, dur time.Duration) error
	SendControl(msg []byte) error
	Close()
}

// LinkState mirrors the transport's state without importing it.
type LinkState string

const (
	LinkConnecting   LinkState = "connecting"
	LinkConnected    LinkState = "connected"
	LinkDisconnected LinkState = "disconnected"
	LinkClosed       LinkState = "closed"
)

const (
	frameDurMin = time.Millisecond
	frameDurMax = time.Second
	// firstFrameDur seeds the first sample (no previous PTS to diff against).
	firstFrameDur = 33 * time.Millisecond
	// staleInputAfter: with keys/buttons held and nothing heard from the phone for this long, they are released
	// (the phone pings every few seconds; a half-open link must not hold a key down).
	staleInputAfter = 10 * time.Second
	statsEvery      = 2 * time.Second
	watchdogEvery   = 2 * time.Second
	// controlOpenWait bounds how long after "connected" the first state message waits for the channel.
	maxHeldKeys = 32
)

// Config builds a Session.
type Config struct {
	ID        string
	Device    protocol.DeviceInfo
	Mode      protocol.Mode
	Tier      protocol.Tier
	FPS       int    // 0 = tier default (30), 30 or 60
	DisplayID string // "" = the main display
	// Idle starts the session without capturing: the phone chooses a window or display first.
	Idle       bool
	WindowID   string
	Viewport   *protocol.Viewport
	StageWidth float64
	Capturer   platform.Capturer
	// OnEnd is called once, after teardown, with the reason.
	OnEnd func(reason protocol.ErrorCode)
	// UnlockSecret yields the saved Mac login password (ok=false when none is saved); it is called only to type it.
	UnlockSecret func() (password string, ok bool)
	// AutoUnlock reports whether the Mac's owner switched on unlocking by itself when the lock screen is up.
	AutoUnlock func() bool
	// RestoreLater hands a fitted window to the service when the session can no longer give it back itself:
	// after grace (link lost: the phone may return) or at once (grace 0: the helper is gone). Optional.
	RestoreLater func(windowID string, grace time.Duration)
	// ClaimPending is called when a window or display (window "") is chosen: it cancels a deferred restore of
	// that very window and carries out any other. It reports whether the window is still fitted. Optional.
	ClaimPending func(window string) bool
	// OnTransfer tells the Mac's owner about a clipboard image or file moving to or from the phone (never its name or content). Optional.
	OnTransfer func(TransferNotice)
	// Stage reports whether a fit may go on the Stage (the Mac owner's "Isolated stage" setting); nil = never.
	Stage func() bool
	// PrewarmStage reports whether the Stage virtual display should be warmed on attach and kept ready for the session.
	PrewarmStage func() bool
	// TextSteps is the Mac owner's memory of how large each app's text goes on the phone: a window put on the phone's
	// screen starts at that size, and what the person leaves an app at there is written back. Optional; nil = nothing
	// is enlarged by itself and nothing is remembered.
	TextSteps TextSteps
	// Stats supplies transport stats (RTT, path) for the stats message and Info; optional.
	Stats func() LinkStats
	Now   func() time.Time
	Log   *slog.Logger
}

// TextSteps is the Mac owner's per-app text size on the phone, in steps of the app's own ⌘+ (0…8). The app's window
// starts at StepsFor once it is fitted to the phone; Remember is called with what the person leaves the app at.
// Both are called from session goroutines and must be safe for that.
type TextSteps interface {
	StepsFor(bundleID string) int
	Remember(bundleID string, steps int)
}

// LinkStats is the transport's contribution to ConnectionStats.
type LinkStats struct {
	RTT      time.Duration
	PathType string
	Direct   bool // the selected path is local to local (see rtc.DirectPair)
}

// Info is a snapshot for Settings and the status bar.
type Info struct {
	ID          string
	Device      protocol.DeviceInfo
	Mode        protocol.Mode
	StartedAt   time.Time
	Connected   bool
	Sharing     bool // capture running
	Controlling bool // input accepted (full control and Accessibility granted)
	State       protocol.SessionState
	Stats       protocol.ConnectionStats
}

// Session is one live session. Methods are safe for concurrent use.
type Session struct {
	cfg Config
	// high: the link's video is H.264 High (SetHighProfile), so captures encode High. Guarded by mu.
	high bool
	log  *slog.Logger
	cap  platform.Capturer

	ctx    context.Context
	cancel context.CancelFunc

	xmu  sync.Mutex // guards xfer
	xfer *transfer  // the clipboard transfer in flight, if any
	xseq atomic.Uint32

	stagePinned  atomic.Bool // this session asked the helper for the Stage as a display and has not let it go
	stageRefused atomic.Bool // the Mac said `stage_unavailable` once: this session stops asking

	mu        sync.Mutex
	link      Link
	state     protocol.SessionState
	display   protocol.DisplayInfo
	connected bool
	sharing   bool
	startedAt time.Time
	closed    bool
	ended     bool // the phone (or the Mac) asked to end it: a closing link is then not "lost"
	lost      bool // the link closed under a live session
	canInput  bool // Accessibility granted (or presumed until a refusal)

	// pointer ordering (see protocol/control.go)
	lastSeq      uint64
	lastX, lastY float64
	haveLast     bool

	// scroll (glide.go): the order rule, the glide the Mac runs after a flick, and the measurement of both
	stream     streamWindow   // frame timing since the last stats line (streamlog.go)
	sc         streamCounters // what the stats line reports besides the frame counts
	scrollMu   sync.Mutex
	scrollSeq  uint64
	finger     fingerScroll
	glide      *glideRun
	phoneGlide bool // an older phone's own glide frames are going out

	// input bookkeeping, for release-on-loss
	heldKeys       map[string]struct{}
	heldButtons    map[string]struct{}
	lastRXNano     atomic.Int64
	lastNoticeNano atomic.Int64

	captureSeq  atomic.Uint32
	activeCap   atomic.Uint32
	capMu       sync.Mutex       // serialises capture (re)starts
	win         windowMode       // window mode (guarded by mu); zero while a display is shown
	menuReading string           // the window whose menu bar is being read (guarded by mu): one read per window at a time
	restarts    []time.Time      // recent unplanned capture restarts (guarded by mu)
	hideCursor  bool             // the phone asked for the Mac's pointer to stay out of the video
	region      *protocol.Region // the block of the picture being captured; nil = all of it (guarded by mu)
	nativeScope string           // display|window|tier the native frame was asked under (guarded by mu); a resize inside it keeps native
	regionKey   string           // the geometry the block (or native frame) was asked for (guarded by mu); another one drops it
	fitSeq      atomic.Uint64    // the newest window.fit asked for; an older one waiting its turn steps aside
	fitMu       sync.Mutex       // one fit's resize at a time
	native      bool             // the whole picture at the display's own pixels, asked by a zoomed-in phone (guarded by mu)
	unlocking   atomic.Bool      // an unlock attempt is typing
	fps         int              // 0 = the tier's own 30; 60 = the smooth mode the phone chose (guarded by mu)
	abrFPS       int              // 0 = follow fps; FPS30 = temporarily stepped down from 60 fps on weak WAN link (guarded by mu)
	abrLowStreak int              // consecutive sustained low-bandwidth samples before stepping 60 -> 30 fps (guarded by mu)
	lastFPSStep  time.Time        // cooldown timestamp for ABR FPS step-down/recovery (guarded by mu)
	tunedKbps   int              // the encoder's current target, as last set (guarded by mu)
	direct      bool             // the link was a direct local pair when last asked (guarded by mu)
	directAt    time.Time        // when it was last asked (guarded by mu)
	lastTune    time.Time        // when the link estimate last retargeted the encoder (guarded by mu)

	framesSent, framesDropped, keyframesSent, keyRequests atomic.Uint64
	lastPTS                                               time.Duration
	havePTS                                               bool

	statSamples struct {
		at     time.Time
		frames uint64
		bytes  uint64
	}
	bytesSent atomic.Uint64

	wg sync.WaitGroup
}

// New builds a session around an open Capturer. Call Prepare, Attach, then feed it transport events.
func New(cfg Config) *Session {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if !cfg.Tier.Valid() {
		cfg.Tier = protocol.DefaultTier
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		cfg: cfg, log: cfg.Log.With("session", cfg.ID, "device", cfg.Device.ID), cap: cfg.Capturer,
		ctx: ctx, cancel: cancel,
		heldKeys: map[string]struct{}{}, heldButtons: map[string]struct{}{},
		startedAt: cfg.Now(), canInput: cfg.Mode == protocol.ModeFullControl,
		fps: func() int {
			if cfg.FPS == protocol.FPS60 {
				return protocol.FPS60
			}
			return 0
		}(),
	}
	s.lastRXNano.Store(cfg.Now().UnixNano())
	return s
}

// SetStats installs the transport's stats source (after the peer exists).
func (s *Session) SetStats(f func() LinkStats) {
	s.mu.Lock()
	s.cfg.Stats = f
	s.mu.Unlock()
}

// SetHighProfile records that the link's video was negotiated as H.264 High, so the capture encodes High. Call it
// before Attach: the capture starts there.
func (s *Session) SetHighProfile(high bool) {
	s.mu.Lock()
	s.high = high
	s.mu.Unlock()
}

// ID is the session id.
func (s *Session) ID() string { return s.cfg.ID }

// DeviceID is the paired phone's id.
func (s *Session) DeviceID() string { return s.cfg.Device.ID }

// Prepare lists displays, picks the target and computes the capture size — everything that can fail
// before the answer goes out. It starts no capture.
func (s *Session) Prepare(ctx context.Context) (protocol.SessionState, error) {
	displays, err := s.cap.Displays(ctx)
	if err == nil && len(displays) == 0 {
		displays, err = s.displaysAfterWake(ctx)
	}
	if err != nil {
		return protocol.SessionState{}, err
	}
	displays = s.withStageOption(displays)
	d, ok := pickDisplay(displays, s.cfg.DisplayID)
	if !ok {
		return protocol.SessionState{}, protocol.Errf(protocol.CodeDisplayNotFound, "no such display")
	}
	if d.ID == protocol.StageDisplayID { // asked for, or all there is (a Mac with no screen): make it now
		if d, displays, err = s.makeStage(ctx, displays); err != nil {
			return protocol.SessionState{}, err
		}
	}
	can := s.unlockAvailable()
	s.mu.Lock()
	s.state.CanUnlock = can
	s.setDisplayLocked(d, displays)
	if s.cfg.Idle && s.cfg.WindowID == "" {
		s.state.Target = protocol.TargetNone
	}
	s.mu.Unlock()
	if s.cfg.WindowID != "" {
		s.prepareInitialWindow(ctx)
	}
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()
	return state, nil
}

// Attach binds the phone link (after the answer exists) and starts the session's loops.
func (s *Session) Attach(link Link) {
	s.mu.Lock()
	s.link = link
	s.mu.Unlock()
	go sweepTransfers(s.transferRoot())
	go s.prewarmStage()
	s.wg.Add(4)
	go func() { defer s.wg.Done(); s.screenLoop() }()
	go func() { defer s.wg.Done(); s.frameLoop() }()
	go func() { defer s.wg.Done(); s.eventLoop() }()
	go func() { defer s.wg.Done(); s.tickLoop() }()
}

func pickDisplay(displays []protocol.DisplayInfo, want string) (protocol.DisplayInfo, bool) {
	for _, d := range displays {
		if want != "" && d.ID == want {
			return d, true
		}
	}
	if want != "" {
		return protocol.DisplayInfo{}, false
	}
	for _, d := range displays {
		if d.IsMain {
			return d, true
		}
	}
	if len(displays) > 0 {
		return displays[0], true
	}
	return protocol.DisplayInfo{}, false
}

// setDisplayLocked records the display and derives the encoder size and the state message.
func (s *Session) setDisplayLocked(d protocol.DisplayInfo, all []protocol.DisplayInfo) {
	spec := s.specLocked()
	w, h := spec.Size(d)
	if s.win.active() {
		w, h = spec.Size(s.win.asDisplay())
	}
	s.display = d
	if key := regionKeyOf(d.ID, s.win.info.ID, w, h); (s.region != nil || s.native) && s.regionKey != key {
		if s.native && s.nativeStillFitsLocked(d) {
			s.regionKey = key // the same window resized (a fit): the native frame is worked out from the window's own pixels at each start
		} else {
			s.region, s.native = nil, false // another display, window, window size or tier: the block names pixels that are gone
			spec = s.specLocked()
		}
	}
	s.state = protocol.SessionState{
		Mode: s.cfg.Mode, DisplayID: d.ID, Displays: all, Tier: s.cfg.Tier, Region: s.regionCopyLocked(), Native: s.native,
		Width: w, Height: h, PointWidth: s.pointWidthLocked(), FPS: spec.FPS, Hardware: s.state.Hardware, Cursor: !s.hideCursor,
		Blackout: s.state.Blackout, Locked: s.state.Locked, CanUnlock: s.state.CanUnlock,
		Target: s.state.Target, Window: s.state.Window, Fitted: s.state.Fitted, Clamped: s.state.Clamped,
		// The text size belongs to the window, so it survives a display/fit change (2026-11-16: leaving it out here cleared
		// the phone's step count on every re-fit, and the panel said "the app's own size" while the app was three steps up).
		Zoom:     s.win.zoom,
		Stage:    s.win.active() && s.win.fitted && s.win.stage,
		FrontApp: s.state.FrontApp,
	}
	if s.state.Stage {
		s.state.StageWidth = s.win.info.Width // what the Display Size came to, the app's minimum included
	}
}

func (s *Session) captureConfigLocked() protocol.CaptureConfig {
	spec := s.specLocked()
	w, h := s.captureSizeLocked()
	cfg := protocol.CaptureConfig{
		CaptureID: s.captureSeq.Add(1), DisplayID: s.display.ID,
		Width: w, Height: h, FPS: spec.FPS, BitrateKbps: spec.BitrateKbps,
		KeyframeIntervalSec: protocol.KeyframeIntervalSec, HideCursor: s.hideCursor, HighProfile: s.high,
		Region: s.regionCopyLocked(),
	}
	if s.win.active() {
		cfg.WindowID = s.win.info.ID
	}
	return cfg
}

// startCapture (re)starts the capture with the current display and tier.
func (s *Session) startCapture(ctx context.Context) error {
	s.capMu.Lock()
	defer s.capMu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return protocol.Errf(protocol.CodeSessionEnded, "closed")
	}
	cfg := s.captureConfigLocked()
	native := s.native
	s.mu.Unlock()

	s.activeCap.Store(0) // frames of the old generation stop flowing now
	started, err := s.cap.StartCapture(ctx, cfg)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.state.Native, s.state.FPS = native, cfg.FPS // native runs at 30 whatever the phone chose
	if cfg.Region == nil && !native {             // a block's (or a native) frame is not the picture's size: the state keeps the whole picture's, which taps are laid out on
		// The geometry's size, not `started`'s: this start may have begun before a fit and be finishing after it.
		if fw, fh := s.fullSizeLocked(); fw > 0 && fh > 0 {
			s.state.Width, s.state.Height = fw, fh
		} else {
			s.state.Width, s.state.Height = started.Width, started.Height
		}
		s.state.FrameWidth, s.state.FrameHeight = 0, 0
	} else {
		s.state.FrameWidth, s.state.FrameHeight = started.Width, started.Height
	}
	s.state.Hardware = started.HardwareEncoder
	s.state.Region = cfg.Region // what is really being captured (another request may already be queued behind it)
	if started.Window != nil && s.win.active() {
		s.win.geom = *started.Window
		if w := s.state.Window; w != nil {
			next := *w // the state message is marshalled outside the lock: replace, never edit in place
			next.OnScreen = started.Window.OnScreen
			s.state.Window = &next
		}
	}
	s.state.PointWidth = s.pointWidthLocked()
	s.tunedKbps = cfg.BitrateKbps
	s.sharing = true
	s.havePTS = false
	s.mu.Unlock()
	s.activeCap.Store(cfg.CaptureID)
	s.log.Info("remote desktop capture started", "display", cfg.DisplayID, "w", started.Width, "h", started.Height, "fps", cfg.FPS, "kbps", cfg.BitrateKbps, "hw", started.HardwareEncoder)
	return nil
}

const (
	maxCaptureRestarts = 3
	captureRestartSpan = time.Minute
)

// recoverCapture restarts a stream that stopped on its own (display reconfiguration, a screen-saver
// or lock transition, another capture client). A stream that keeps dying ends the session.
func (s *Session) recoverCapture(cause *protocol.Error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	now := s.cfg.Now()
	recent := s.restarts[:0]
	for _, t := range s.restarts {
		if now.Sub(t) < captureRestartSpan {
			recent = append(recent, t)
		}
	}
	s.restarts = recent
	if len(s.restarts) >= maxCaptureRestarts {
		s.mu.Unlock()
		if cause == nil {
			cause = protocol.Errf(protocol.CodeCaptureFailed, "capture stopped")
		}
		s.fail(cause)
		return
	}
	s.restarts = append(s.restarts, now)
	attempt := len(s.restarts)
	s.mu.Unlock()

	s.log.Warn("remote desktop capture stopped; restarting", "attempt", attempt)
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	if err := s.startCapture(ctx); err != nil {
		s.failCapture(err)
		return
	}
	s.sendState()
}

// OnLinkState is fed by the transport.
func (s *Session) OnLinkState(st LinkState) {
	switch st {
	case LinkConnected:
		s.mu.Lock()
		already := s.connected
		s.connected = true
		s.mu.Unlock()
		if already {
			return
		}
		s.mu.Lock()
		nothingYet := s.state.Target == protocol.TargetNone || s.sharing // an idle session waits for the phone's choice
		s.mu.Unlock()
		if !nothingYet {
			ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
			defer cancel()
			if err := s.startCapture(ctx); err != nil {
				s.log.Warn("remote desktop capture failed to start", "error", protocol.CodeOf(err))
				s.fail(err)
				return
			}
		}
		s.sendState()
		go s.wakeScreen()
	case LinkDisconnected:
		// Possibly transient: stop trusting input immediately, keep the session for the transport's grace.
		s.releaseAll("link_disconnected")
	case LinkClosed:
		s.mu.Lock()
		s.lost = !s.ended && !s.closed
		s.mu.Unlock()
		s.Close(protocol.CodeSessionEnded)
	}
}

// OnControlOpen is called when the phone's control channel is writable.
func (s *Session) OnControlOpen() { s.sendState() }

// OnKeyframeRequest is a PLI/FIR from the phone's decoder.
func (s *Session) OnKeyframeRequest() {
	s.keyRequests.Add(1)
	s.cap.RequestKeyframe()
}

// OnBandwidth is the link's congestion estimate (kbps). The encoder follows it down so a weak link keeps
// moving instead of stalling, and back up to the tier's target when the link recovers; moves under 10% and
// retargets closer than a second apart are skipped.
func (s *Session) OnBandwidth(estimateKbps int) {
	s.sc.estimateKbps.Store(int64(estimateKbps))
	s.mu.Lock()
	if s.closed || !s.sharing {
		s.mu.Unlock()
		return
	}
	now := s.cfg.Now()
	direct := s.directLinkLocked(now)
	spec := s.specLocked()
	target := protocol.AdaptBitrateFor(spec, estimateKbps)
	if direct {
		target = protocol.AdaptBitrateDirect(spec, estimateKbps)
	}
	// The estimate is only a measure of the link while the link is being used: a still screen sends almost nothing,
	// and then a keyframe's burst or plain silence pulls the estimate to its floor (2026-11-19: 9.8 Mbps to 150 kbps
	// within two seconds on a quiet LAN) and the encoder would start the next scroll at a fifth of its budget.
	// A cut is therefore not taken while the last two seconds used under half of the current target.
	idleLink := s.sc.sentKnown.Load() && int(s.sc.sentKbps.Load())*2 < s.tunedKbps
	if target < s.tunedKbps && idleLink {
		s.mu.Unlock()
		return
	}
	// Text-first two-stage ABR: on a constrained non-direct link at 60 fps, require 2 sustained low-bandwidth
	// samples before stepping down 60 -> 30 fps (so a single blip never restarts capture); restore 60 fps after
	// hysteresis + 6 s cooldown. Always tune bitrate immediately on the running encoder first.
	var stepFPS int
	if !direct && !s.native && s.fps == protocol.FPS60 {
		curFPS := s.effectiveFPSLocked()
		nextFPS := protocol.AdaptFPS(s.cfg.Tier, s.fps, curFPS, estimateKbps)
		if nextFPS < curFPS && !idleLink {
			s.abrLowStreak++
			if s.abrLowStreak >= 2 && (s.lastFPSStep.IsZero() || now.Sub(s.lastFPSStep) >= 6*time.Second) {
				s.abrFPS = protocol.FPS30
				s.abrLowStreak = 0
				s.lastFPSStep = now
				stepFPS = protocol.FPS30
			}
		} else {
			s.abrLowStreak = 0
			if nextFPS > curFPS && (s.lastFPSStep.IsZero() || now.Sub(s.lastFPSStep) >= 6*time.Second) {
				s.abrFPS = 0
				s.lastFPSStep = now
				stepFPS = protocol.FPS60
			}
		}
	}
	tuneNow := protocol.WorthRetuning(s.tunedKbps, target) && now.Sub(s.lastTune) >= time.Second
	if tuneNow {
		s.tunedKbps, s.lastTune = target, now
	}
	s.mu.Unlock()
	if tuneNow {
		s.sc.targetKbps.Store(int64(target))
		s.log.Info("remote desktop bitrate retargeted", "session", s.cfg.ID, "kbps", target, "estimateKbps", estimateKbps)
		s.cap.TuneBitrate(target)
	}
	if stepFPS != 0 {
		s.log.Info("remote desktop abr fps adjusted", "session", s.cfg.ID, "fps", stepFPS, "estimateKbps", estimateKbps)
		go s.restartAndAnnounce()
	}
}

// directLinkLocked says whether the link is a direct local-network path, asked of the link at most every few seconds
// (the selected pair does not change within a session in practice, and the stats call is not free). Caller holds mu.
func (s *Session) directLinkLocked(now time.Time) bool {
	if s.cfg.Stats == nil {
		return false
	}
	if now.Sub(s.directAt) < directRecheck && !s.directAt.IsZero() {
		return s.direct
	}
	s.directAt = now
	s.direct = s.cfg.Stats().Direct
	return s.direct
}

// fail tells the phone and ends the session. It never blocks the caller: Close waits for the loops,
// and fail is called from them.
func (s *Session) fail(err error) {
	code := protocol.CodeOf(err)
	s.sendError(code, "")
	go func() {
		time.Sleep(150 * time.Millisecond) // let the message leave before the DTLS teardown
		s.Close(code)
	}()
}

// Close ends the session: release input, stop capture, release the helper, close the link. Idempotent.
func (s *Session) Close(reason protocol.ErrorCode) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	link, lost := s.link, s.lost
	s.mu.Unlock()

	s.releaseAll("close")
	s.closeTransfers()
	s.closeFit(lost)
	s.mu.Lock()
	dark := s.state.Blackout
	s.mu.Unlock()
	if scr, ok := s.screen(); ok && dark {
		_ = scr.SetBlackout(false) // the helper also restores on exit; this is the polite order
	}
	s.cancel()
	stopCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	_ = s.cap.StopCapture(stopCtx)
	stop()
	_ = s.cap.Close()
	if link != nil {
		link.Close()
	}
	s.wg.Wait()
	s.log.Info("remote desktop session ended", "reason", string(reason), "frames", s.framesSent.Load(), "dropped", s.framesDropped.Load(), "uptime_s", int(s.cfg.Now().Sub(s.startedAt).Seconds()))
	if s.cfg.OnEnd != nil {
		s.cfg.OnEnd(reason)
	}
}

// Stop is the Mac user's "disconnect": the phone is told why before the link drops.
func (s *Session) Stop() {
	s.sendError(protocol.CodeSessionEnded, "stopped on the Mac")
	time.Sleep(150 * time.Millisecond) // let the message leave before the DTLS teardown
	s.Close(protocol.CodeSessionEnded)
}

// Info snapshots the session.
func (s *Session) Info() Info {
	s.mu.Lock()
	info := Info{
		ID: s.cfg.ID, Device: s.cfg.Device, Mode: s.cfg.Mode, StartedAt: s.startedAt, Connected: s.connected,
		Sharing: s.sharing, Controlling: s.cfg.Mode == protocol.ModeFullControl && s.canInput && s.connected, State: s.state,
	}
	s.mu.Unlock()
	info.Stats = s.stats()
	return info
}

func (s *Session) stats() protocol.ConnectionStats {
	st := protocol.ConnectionStats{
		FramesSent: s.framesSent.Load(), FramesDropped: s.framesDropped.Load(), KeyframesSent: s.keyframesSent.Load(),
		KeyframeRequest: s.keyRequests.Load(), UptimeSeconds: int(s.cfg.Now().Sub(s.startedAt).Seconds()),
	}
	s.mu.Lock()
	statsFn := s.cfg.Stats
	s.mu.Unlock()
	if statsFn != nil {
		ls := statsFn()
		st.RTTMillis = float64(ls.RTT) / float64(time.Millisecond)
		st.PathType = ls.PathType
	}
	return st
}

// directRecheck is how often OnBandwidth asks the link whether its path is direct.
const directRecheck = 5 * time.Second

// ---------------------------------------------------------------- video

func (s *Session) frameLoop() {
	frames := s.cap.Frames()
	for {
		select {
		case <-s.ctx.Done():
			return
		case f, ok := <-frames:
			if !ok {
				return
			}
			s.writeFrame(f)
		}
	}
}

func (s *Session) writeFrame(f platform.Frame) {
	if f.CaptureID != s.activeCap.Load() {
		return // a frame of a capture generation that was already replaced
	}
	s.mu.Lock()
	link := s.link
	dur := firstFrameDur
	if s.havePTS {
		dur = f.PTS - s.lastPTS
		if dur < frameDurMin {
			dur = frameDurMin
		}
		if dur > frameDurMax {
			dur = frameDurMax
		}
	}
	s.lastPTS, s.havePTS = f.PTS, true
	s.mu.Unlock()
	if link == nil {
		return
	}
	if err := link.WriteVideo(f.Data, dur); err != nil {
		s.framesDropped.Add(1)
		return
	}
	s.framesSent.Add(1)
	s.bytesSent.Add(uint64(len(f.Data)))
	s.stream.frame(time.Now(), len(f.Data), f.Keyframe)
	if f.Keyframe {
		s.keyframesSent.Add(1)
	}
}

// ---------------------------------------------------------------- events

func (s *Session) eventLoop() {
	events := s.cap.Events()
	done := s.cap.Done()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-done:
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if !closed {
				s.log.Warn("remote desktop helper ended")
				s.fail(protocol.Errf(protocol.CodeHelperFailed, "helper ended"))
			}
			return
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			s.handleEvent(ev)
		}
	}
}

func (s *Session) handleEvent(ev platform.Event) {
	switch ev.Kind {
	case platform.EventDisplaysChanged:
		s.onDisplaysChanged(ev.Displays)
	case platform.EventFrontApp:
		s.onFrontApp(ev.BundleID)
	case platform.EventWindowGeometry:
		s.onWindowGeometry(ev)
	case platform.EventWindowGone:
		go s.windowGone(ev.WindowID, ev.GoneReason)
	case platform.EventCaptureStopped:
		if ev.CaptureID != s.activeCap.Load() {
			return // the generation we replaced ourselves
		}
		if ev.Err != nil && ev.Err.Code == protocol.CodePermissionRequired {
			s.fail(ev.Err)
			return
		}
		go s.recoverCapture(ev.Err)
	case platform.EventError:
		if ev.Err != nil && ev.Err.Code == protocol.CodePermissionRequired {
			// Accessibility was taken away mid-session: stop honouring input and say so.
			s.mu.Lock()
			s.canInput = false
			s.mu.Unlock()
			s.releaseAll("permission_revoked")
			s.sendError(protocol.CodePermissionRequired, "accessibility")
			s.sendState()
		}
	}
}

// onDisplaysChanged re-syncs the coordinate geometry immediately and restarts the capture when the
// streamed display moved size, or switches to the main display when it vanished.
func (s *Session) onDisplaysChanged(displays []protocol.DisplayInfo) {
	displays = s.withStageOption(displays)
	s.mu.Lock()
	cur := s.display
	s.mu.Unlock()
	next, ok := pickDisplay(displays, cur.ID)
	if !ok {
		next, ok = pickDisplay(displays, "")
	}
	if !ok {
		s.fail(protocol.Errf(protocol.CodeDisplayNotFound, "no displays"))
		return
	}
	s.mu.Lock()
	changed := next.ID != cur.ID || next.PixelWidth != cur.PixelWidth || next.PixelHeight != cur.PixelHeight
	s.setDisplayLocked(next, displays) // geometry (origin, scale) is live even when the stream is unchanged
	sharing := s.sharing
	s.mu.Unlock()
	if changed && sharing {
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
		defer cancel()
		if err := s.startCapture(ctx); err != nil {
			s.failCapture(err)
			return
		}
	}
	s.sendState()
}

// ---------------------------------------------------------------- ticks (stats, input watchdog)

func (s *Session) tickLoop() {
	stats := time.NewTicker(statsEvery)
	watch := time.NewTicker(watchdogEvery)
	defer stats.Stop()
	defer watch.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-stats.C:
			s.sendStats()
		case <-watch.C:
			s.watchdog()
		}
	}
}

// watchdog releases held keys/buttons when the phone has gone quiet (half-open link, app suspended).
func (s *Session) watchdog() {
	s.mu.Lock()
	held := len(s.heldKeys) + len(s.heldButtons)
	s.mu.Unlock()
	if held == 0 {
		return
	}
	if time.Since(time.Unix(0, s.lastRXNano.Load())) > staleInputAfter {
		s.releaseAll("phone_silent")
	}
}

func (s *Session) sendStats() {
	now := s.cfg.Now()
	frames, bytes := s.framesSent.Load(), s.bytesSent.Load()
	st := s.stats()
	s.mu.Lock()
	prev := s.statSamples
	s.statSamples.at, s.statSamples.frames, s.statSamples.bytes = now, frames, bytes
	s.mu.Unlock()
	if !prev.at.IsZero() {
		if dt := now.Sub(prev.at).Seconds(); dt > 0 {
			st.FPS = float64(frames-prev.frames) / dt
			st.BitrateKbps = int(float64(bytes-prev.bytes) * 8 / dt / 1000)
			s.sc.sentKbps.Store(int64(st.BitrateKbps))
			s.sc.sentKnown.Store(true)
		}
	}
	if b, err := protocol.Marshal(protocol.StatsMsg{ConnectionStats: st}); err == nil {
		s.send(b)
	}
	if !prev.at.IsZero() && frames > prev.frames {
		gaps, maxBytes, keyBytes := s.stream.take()
		sg := s.sc.takeScrollGaps()
		toFrame, toScroll := s.stream.takeLatency()
		slop := s.sc.takeSlops()
		scrolled := int(s.sc.scrollEvents.Swap(0))
		if s.sc.stallStep(scrolled, s.stream.takeContent()) {
			go s.diagnoseStall(scrolled)
		}
		s.log.Info("remote desktop stream", "fps", int(st.FPS+0.5), "kbps", st.BitrateKbps, "target_kbps", s.sc.targetKbps.Load(), "estimate_kbps", s.sc.estimateKbps.Load(),
			"frame_gap_p50_ms", ms(gaps.P50), "frame_gap_p95_ms", ms(gaps.P95), "frame_gap_max_ms", ms(gaps.Max), "frame_max_kb", maxBytes/1024, "key_max_kb", keyBytes/1024,
			"dropped", st.FramesDropped, "keyframes", st.KeyframesSent, "key_requests", st.KeyframeRequest, "scroll_events", scrolled, "scroll_gap_p50_ms", ms(sg.P50), "scroll_gap_p95_ms", ms(sg.P95), "glide_frames", s.sc.glideFrames.Swap(0),
			"scroll_gestures", toFrame.N, "scroll_slop_p50_ms", ms(slop.P50), "scroll_slop_max_ms", ms(slop.Max), "scroll_to_frame_p50_ms", ms(toFrame.P50), "scroll_to_frame_max_ms", ms(toFrame.Max), "scroll_to_content_p50_ms", ms(toScroll.P50), "scroll_to_content_max_ms", ms(toScroll.Max), "rtt_ms", st.RTTMillis, "path", st.PathType)
	}
}

// ---------------------------------------------------------------- outbound

func (s *Session) send(b []byte) {
	s.mu.Lock()
	link := s.link
	s.mu.Unlock()
	if link != nil {
		_ = link.SendControl(b)
	}
}

func (s *Session) sendState() {
	s.mu.Lock()
	st := s.state
	st.Mode = s.cfg.Mode
	if !s.canInput {
		st.Mode = protocol.ModeViewOnly
	}
	s.mu.Unlock()
	if b, err := protocol.Marshal(protocol.SessionStateMsg{SessionState: st}); err == nil {
		s.send(b)
	}
}

func (s *Session) sendError(code protocol.ErrorCode, msg string) {
	if b, err := protocol.Marshal(protocol.ErrorMsg{Code: code, Message: msg}); err == nil {
		s.send(b)
	}
}

// sendErrorFor is sendError naming the window the error is about.
func (s *Session) sendErrorFor(code protocol.ErrorCode, windowID string) {
	if b, err := protocol.Marshal(protocol.ErrorMsg{Code: code, WindowID: windowID}); err == nil {
		s.send(b)
	}
}

// State is the current session state (for the Host's answer).
func (s *Session) State() protocol.SessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	return st
}

// onFrontApp tells a Full Control phone which app is in front (its bundle id only), once per change.
func (s *Session) onFrontApp(bundleID string) {
	s.mu.Lock()
	if s.cfg.Mode != protocol.ModeFullControl || s.state.FrontApp == bundleID {
		s.mu.Unlock()
		return
	}
	s.state.FrontApp = bundleID
	s.mu.Unlock()
	s.sendState()
}
