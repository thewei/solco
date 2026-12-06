// Package rtc is the WebRTC transport of Remote Desktop, built on Pion: it answers the phone's
// complete (non-trickle) offer with one H.264 video track (Mac → phone) and accepts the phone's data
// channels — "control" (reliable, ordered: buttons, keys, text, clipboard, session messages),
// "pointer" (unordered, no retransmits: moves and scroll) and the optional "transfer" (reliable,
// ordered, binary: clipboard images and files in small chunks, so a big file never delays a key press;
// a phone without it simply never opens it). Media is DTLS-SRTP end to end; the
// Host's signalling carries only SDP.
//
// It knows nothing about screens, input semantics or authorisation; the session wires it to a
// platform backend. High-rate video never touches the control path.
//
// [INPUT]: pion/webrtc/v4, pion/rtcp
// [OUTPUT]: Answer → *Peer (WriteVideo, SendControl, SendTransfer, TransferOpen, Stats, Close), Options, Handlers
// [POS]: the only importer of Pion in Remote Desktop
package rtc

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// Data channel labels the phone creates.
const (
	ChannelControl  = "control"
	ChannelPointer  = "pointer"
	ChannelTransfer = "transfer" // clipboard images and files in binary chunks (2026-11-15); optional, a phone that never opens it simply has no transfer
)

const (
	// gatherTimeout bounds ICE candidate gathering before the answer is sent with what exists.
	// LAN host candidates are immediate; a slow/blocked STUN server must not hold the session up.
	gatherTimeout = 2500 * time.Millisecond
	// gatherGrace is how long the answer waits for more candidates once a srflx/relay one exists.
	gatherGrace = 700 * time.Millisecond
	// gatherHostGrace bounds LAN/Tailscale gathering (no STUN/TURN servers): once a host candidate
	// lands, wait briefly for sibling interfaces instead of blocking up to gatherTimeout.
	gatherHostGrace = 150 * time.Millisecond
	// disconnectGrace is how long a transient ICE "disconnected" may recover before the peer is
	// declared gone (Wi-Fi roam, a brief stall).
	disconnectGrace = 8 * time.Second
	// minKeyframeGap collapses a burst of PLI/FIR into one keyframe request.
	minKeyframeGap = 250 * time.Millisecond
	// videoClockRate is RTP's H.264 clock.
	videoClockRate = 90000
	h264Fmtp       = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"
)

// ICEServer is a STUN/TURN entry in WebRTC's own JSON shape.
type ICEServer struct {
	URLs       []string
	Username   string
	Credential string
}

// ICECandidate is one trickle ICE candidate (never logged verbatim).
type ICECandidate struct {
	Candidate     string
	SDPMid        *string
	SDPMLineIndex *uint16
}

// State is the transport state surfaced to the session.
type State string

const (
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateDisconnected State = "disconnected" // may recover
	StateClosed       State = "closed"       // final: failed, closed, or grace expired
)

// Handlers receive inbound traffic. They run on Pion's goroutines and must not block.
type Handlers struct {
	// OnControl / OnPointer get one data-channel message each.
	OnControl func(data []byte)
	OnPointer func(data []byte)
	// OnTransfer gets one binary chunk of a clipboard transfer per message; OnTransferOpen fires when that channel opens.
	OnTransfer     func(data []byte)
	OnTransferOpen func()
	// OnKeyframeRequest is a debounced PLI/FIR from the phone's decoder.
	OnKeyframeRequest func()
	// OnState reports transport transitions; StateClosed is delivered once.
	OnState func(State)
	// OnControlOpen fires when the control channel becomes writable.
	OnControlOpen func()
	// OnBandwidth reports the link's congestion-controlled send estimate in kbps (Google congestion
	// control over the phone's transport-wide feedback); the session retargets the encoder from it.
	OnBandwidth func(kbps int)
}

// Options configures one peer.
type Options struct {
	ICEServers []ICEServer
	// InterfaceFilter restricts ICE host candidates (virtual interfaces excluded by the Host).
	InterfaceFilter func(name string) bool
	// IncludeLoopback adds loopback candidates (tests only).
	IncludeLoopback bool
	// StartKbps seeds the bandwidth estimator (the tier's own target), so a good link is not ramped up from scratch.
	StartKbps int
	// AllowHigh lets the answer use H.264 High when the phone's offer lists it (it is better at the same bitrate); false
	// keeps Constrained Baseline, which every phone decodes.
	AllowHigh bool
	// Trickle returns the Answer SDP immediately after SetLocalDescription and streams local ICE candidates via OnCandidate.
	Trickle     bool
	OnCandidate func(ICECandidate)
	// Trace receives link diagnostics (ICE state, nominated pair types — never addresses); nil is silent.
	Trace    func(event string, kv ...any)
	Handlers Handlers
}

// Peer is one answered WebRTC connection.
type Peer struct {
	pc       *webrtc.PeerConnection
	track    *webrtc.TrackLocalStaticSample
	handlers Handlers

	mu       sync.Mutex
	control  *webrtc.DataChannel
	transfer *webrtc.DataChannel
	closed   bool
	lastKey  time.Time
	timer    *time.Timer

	startedAt  time.Time
	high       bool // the stream is H.264 High (negotiated at Answer)
	trace      func(event string, kv ...any)
	framesSent atomic.Uint64
	bytesSent  atomic.Uint64
	keyReqs    atomic.Uint64
}

// HighProfile reports whether this peer's video was negotiated as H.264 High; the capture must then encode High.
func (p *Peer) HighProfile() bool { return p.high }

// ErrControlNotOpen is returned by SendControl before the phone's control channel is up.
var ErrControlNotOpen = errors.New("rtc: control channel not open")

// pacerFloorBps is the least rate the pacer is told: twice the tier's own target, so Pion's 1.5× lets frames out at
// three times the average rate they are encoded for (a 200 kB keyframe in about 70 ms at 7.5 Mbps, a scroll frame in
// well under one frame interval).
func pacerFloorBps(startKbps int) int { return 2 * startKbps * 1000 }

func newAPI(opts Options, high string) (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	fb := []webrtc.RTCPFeedback{{Type: "goog-remb"}, {Type: "ccm", Parameter: "fir"}, {Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "transport-cc"}}
	// Constrained Baseline, packetization-mode 1: the profile every phone decodes in hardware.
	// 42001f (plain Baseline) is registered too — VideoToolbox's Baseline output declares it.
	fmtps := []string{h264Fmtp, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f"}
	if high != "" {
		fmtps = append([]string{high}, fmtps...) // High first: the Baseline lines stay as the fallback
	}
	for i, fmtp := range fmtps {
		if err := m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: videoClockRate, SDPFmtpLine: fmtp, RTCPFeedback: fb},
			PayloadType:        webrtc.PayloadType(102 + 4*i),
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, err
		}
	}
	ir := &interceptor.Registry{}
	if opts.Handlers.OnBandwidth != nil {
		start := opts.StartKbps
		if start <= 0 {
			start = 2500
		}
		controller, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
			return gcc.NewSendSideBWE(
				gcc.SendSideBWEInitialBitrate(start*1000),
				gcc.SendSideBWEMinBitrate(150_000),
				gcc.SendSideBWEMaxBitrate(25_000_000),
				gcc.SendSideBWEPacer(newFloorPacer(start*1000, pacerFloorBps(start))),
			)
		})
		if err != nil {
			return nil, err
		}
		onBW := opts.Handlers.OnBandwidth
		controller.OnNewPeerConnection(func(_ string, est cc.BandwidthEstimator) {
			est.OnTargetBitrateChange(func(bps int) { onBW(bps / 1000) })
		})
		ir.Add(controller)
		if err := webrtc.ConfigureTWCCHeaderExtensionSender(m, ir); err != nil {
			return nil, err
		}
	}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}
	se := webrtc.SettingEngine{}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	if opts.InterfaceFilter != nil {
		se.SetInterfaceFilter(opts.InterfaceFilter)
	}
	if opts.IncludeLoopback {
		se.SetIncludeLoopbackCandidate(true)
	} else {
		se.SetIPFilter(ipFilter())
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)), nil
}

// Answer builds the peer for the phone's offer and returns it with the answer SDP (all gathered
// candidates inline). On error nothing is left open.
func Answer(ctx context.Context, offerSDP string, opts Options) (*Peer, string, error) {
	high := ""
	if opts.AllowHigh {
		high = highFmtpFor(offerSDP)
	}
	api, err := newAPI(opts, high)
	if err != nil {
		return nil, "", err
	}
	var ice []webrtc.ICEServer
	for _, s := range pruneICEServers(opts.ICEServers) {
		ice = append(ice, webrtc.ICEServer{URLs: s.URLs, Username: s.Username, Credential: s.Credential})
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: ice})
	if err != nil {
		return nil, "", err
	}
	p := &Peer{pc: pc, handlers: opts.Handlers, startedAt: time.Now(), trace: opts.Trace, high: high != ""}
	if opts.Trace != nil {
		pc.OnICEConnectionStateChange(func(st webrtc.ICEConnectionState) {
			kv := []any{"state", st.String(), "after_ms", time.Since(p.startedAt).Milliseconds()}
			if st == webrtc.ICEConnectionStateConnected || st == webrtc.ICEConnectionStateCompleted {
				kv = append(kv, "pair", selectedPairKinds(pc))
			}
			opts.Trace("ice", kv...)
		})
	}
	fail := func(err error) (*Peer, string, error) {
		_ = pc.Close()
		return nil, "", err
	}

	trackFmtp := h264Fmtp
	if high != "" {
		trackFmtp = high // the track binds to the payload type whose fmtp equals its own
	}
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: videoClockRate, SDPFmtpLine: trackFmtp}, "screen", "solco-remote-desktop")
	if err != nil {
		return fail(err)
	}
	p.track = track
	sender, err := pc.AddTrack(track)
	if err != nil {
		return fail(err)
	}
	go p.readRTCP(sender)

	pc.OnDataChannel(p.onDataChannel)
	pc.OnConnectionStateChange(p.onConnectionState)

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offerSDP}); err != nil {
		return fail(fmt.Errorf("%w: %v", ErrBadOffer, err))
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	// A dead TURN entry must not hold the answer for the whole timeout: once a reflexive or relayed candidate
	// exists, wait only a short grace for the rest (the phone's own gather does the same).
	// On LAN/Tailscale (no STUN/TURN configured), finish shortly after the first host candidate arrives.
	early := make(chan struct{})
	var earlyOnce sync.Once
	hostOnly := len(ice) == 0
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		if opts.Trickle && opts.OnCandidate != nil {
			init := c.ToJSON()
			opts.OnCandidate(ICECandidate{
				Candidate:     init.Candidate,
				SDPMid:        init.SDPMid,
				SDPMLineIndex: init.SDPMLineIndex,
			})
			return
		}
		if hostOnly && c.Typ == webrtc.ICECandidateTypeHost {
			earlyOnce.Do(func() { time.AfterFunc(gatherHostGrace, func() { close(early) }) })
			return
		}
		if c.Typ == webrtc.ICECandidateTypeSrflx || c.Typ == webrtc.ICECandidateTypeRelay {
			earlyOnce.Do(func() { time.AfterFunc(gatherGrace, func() { close(early) }) })
		}
	})
	if err := pc.SetLocalDescription(answer); err != nil {
		return fail(err)
	}
	if !opts.Trickle {
		select {
		case <-gathered:
		case <-early:
		case <-time.After(gatherTimeout):
		case <-ctx.Done():
			return fail(ctx.Err())
		}
	}
	ld := pc.LocalDescription()
	if ld == nil {
		return fail(errors.New("rtc: no local description"))
	}
	return p, ld.SDP, nil
}

// AddICECandidate adds one trickled remote ICE candidate to the live peer connection.
func (p *Peer) AddICECandidate(c ICECandidate) error {
	if c.Candidate == "" {
		return nil
	}
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return nil
	}
	return p.pc.AddICECandidate(webrtc.ICECandidateInit{
		Candidate:     c.Candidate,
		SDPMid:        c.SDPMid,
		SDPMLineIndex: c.SDPMLineIndex,
	})
}

// ErrBadOffer marks an offer Pion could not accept.
var ErrBadOffer = errors.New("rtc: bad offer")

func (p *Peer) onDataChannel(dc *webrtc.DataChannel) {
	switch dc.Label() {
	case ChannelControl:
		p.mu.Lock()
		p.control = dc
		p.mu.Unlock()
		dc.OnOpen(func() {
			if p.handlers.OnControlOpen != nil {
				p.handlers.OnControlOpen()
			}
		})
		dc.OnMessage(func(m webrtc.DataChannelMessage) {
			if m.IsString && p.handlers.OnControl != nil {
				p.handlers.OnControl(m.Data)
			}
		})
	case ChannelPointer:
		dc.OnMessage(func(m webrtc.DataChannelMessage) {
			if m.IsString && p.handlers.OnPointer != nil {
				p.handlers.OnPointer(m.Data)
			}
		})
	case ChannelTransfer:
		p.mu.Lock()
		p.transfer = dc
		p.mu.Unlock()
		dc.OnOpen(func() {
			if p.handlers.OnTransferOpen != nil {
				p.handlers.OnTransferOpen()
			}
		})
		dc.OnMessage(func(m webrtc.DataChannelMessage) {
			if !m.IsString && p.handlers.OnTransfer != nil {
				p.handlers.OnTransfer(m.Data)
			}
		})
	default:
		_ = dc.Close() // only the channels of the protocol exist
	}
}

func (p *Peer) onConnectionState(s webrtc.PeerConnectionState) {
	p.mu.Lock()
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	p.mu.Unlock()
	switch s {
	case webrtc.PeerConnectionStateConnected:
		p.emit(StateConnected)
	case webrtc.PeerConnectionStateConnecting, webrtc.PeerConnectionStateNew:
		p.emit(StateConnecting)
	case webrtc.PeerConnectionStateDisconnected:
		p.emit(StateDisconnected)
		p.mu.Lock()
		p.timer = time.AfterFunc(disconnectGrace, func() { p.Close() })
		p.mu.Unlock()
	case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
		p.Close()
	}
}

func (p *Peer) emit(s State) {
	if p.handlers.OnState != nil {
		p.handlers.OnState(s)
	}
}

// readRTCP turns the phone decoder's PLI/FIR into debounced keyframe requests.
func (p *Peer) readRTCP(sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, pkt := range pkts {
			switch pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				p.requestKeyframe()
			}
		}
	}
}

func (p *Peer) requestKeyframe() {
	p.mu.Lock()
	now := time.Now()
	if now.Sub(p.lastKey) < minKeyframeGap {
		p.mu.Unlock()
		return
	}
	p.lastKey = now
	p.mu.Unlock()
	p.keyReqs.Add(1)
	if p.handlers.OnKeyframeRequest != nil {
		p.handlers.OnKeyframeRequest()
	}
}

// WriteVideo sends one Annex-B access unit; dur is the time to the next frame.
func (p *Peer) WriteVideo(annexB []byte, dur time.Duration) error {
	if err := p.track.WriteSample(media.Sample{Data: annexB, Duration: dur}); err != nil {
		return err
	}
	p.framesSent.Add(1)
	p.bytesSent.Add(uint64(len(annexB)))
	return nil
}

// SendControl sends one JSON message on the reliable control channel.
func (p *Peer) SendControl(msg []byte) error {
	p.mu.Lock()
	dc := p.control
	p.mu.Unlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return ErrControlNotOpen
	}
	return dc.SendText(string(msg))
}

// ErrTransferNotOpen is returned by SendTransfer while the phone's transfer channel is not open.
var ErrTransferNotOpen = errors.New("rtc: transfer channel not open")

// SendTransfer sends one binary chunk on the reliable transfer channel.
func (p *Peer) SendTransfer(chunk []byte) error {
	p.mu.Lock()
	dc := p.transfer
	p.mu.Unlock()
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return ErrTransferNotOpen
	}
	return dc.Send(chunk)
}

// TransferOpen reports whether the transfer channel is up.
func (p *Peer) TransferOpen() bool {
	p.mu.Lock()
	dc := p.transfer
	p.mu.Unlock()
	return dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen
}

// Stats is a cheap snapshot.
type Stats struct {
	FramesSent uint64
	BytesSent  uint64
	KeyframeRq uint64
	RTT        time.Duration
	PathType   string // host | srflx | relay | prflx of the selected local candidate
	Direct     bool   // the nominated pair is local to local (host or peer-reflexive on both ends): same network, no relay, no NAT mapping
	Age        time.Duration
}

// Stats samples counters and the selected candidate pair.
func (p *Peer) Stats() Stats {
	st := Stats{FramesSent: p.framesSent.Load(), BytesSent: p.bytesSent.Load(), KeyframeRq: p.keyReqs.Load(), Age: time.Since(p.startedAt)}
	report := p.pc.GetStats()
	var selected string
	for _, s := range report {
		if t, ok := s.(webrtc.TransportStats); ok {
			selected = t.SelectedCandidatePairID
		}
	}
	local := ""
	for _, s := range report {
		if pair, ok := s.(webrtc.ICECandidatePairStats); ok && pair.ID == selected {
			st.RTT = time.Duration(pair.CurrentRoundTripTime * float64(time.Second))
			local = pair.LocalCandidateID
		}
	}
	for _, s := range report {
		if c, ok := s.(webrtc.ICECandidateStats); ok && c.ID == local {
			st.PathType = c.CandidateType.String()
		}
	}
	// The report's own selected pair is not always filled in; the ICE transport knows it.
	kinds := selectedPairKinds(p.pc)
	if st.PathType == "" && kinds != "unknown" {
		st.PathType, _, _ = strings.Cut(kinds, "/")
	}
	st.Direct = DirectPair(kinds)
	return st
}

// DirectPair reports whether a pair named like selectedPairKinds ("host/prflx") is a direct local-network path: both
// ends are host or peer-reflexive candidates. A relay or a server-reflexive end means a middlebox or a NAT mapping
// whose capacity the congestion estimate really has to protect.
func DirectPair(kinds string) bool {
	local, remote, ok := strings.Cut(kinds, "/")
	if !ok {
		return false
	}
	direct := func(t string) bool { return t == "host" || t == "prflx" }
	return direct(local) && direct(remote)
}

// Close ends the connection; the final StateClosed is delivered once.
func (p *Peer) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	if p.timer != nil {
		p.timer.Stop()
	}
	p.mu.Unlock()
	if p.pc.ConnectionState() != webrtc.PeerConnectionStateClosed { // pion's own close is still tearing the stats down: GetStats would race it
		p.tracePairs()
	}
	_ = p.pc.Close()
	p.emit(StateClosed)
}

// selectedPairKinds names the nominated pair by candidate types only ("host/host", "relay/srflx").
func selectedPairKinds(pc *webrtc.PeerConnection) string {
	sctp := pc.SCTP()
	if sctp == nil || sctp.Transport() == nil || sctp.Transport().ICETransport() == nil {
		return "unknown"
	}
	pair, err := sctp.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		return "unknown"
	}
	return pair.Local.Typ.String() + "/" + pair.Remote.Typ.String()
}

// tracePairs says, per candidate-pair kind, how many checks went out and how many answers came back — the
// one number that separates "no route" from "route but no answer". Types and counts only.
func (p *Peer) tracePairs() {
	if p.trace == nil {
		return
	}
	type tally struct{ pairs, sent, got int }
	byKind := map[string]*tally{}
	cands := map[string]string{}
	stats := p.pc.GetStats()
	for _, st := range stats {
		if c, ok := st.(webrtc.ICECandidateStats); ok {
			cands[c.ID] = c.CandidateType.String()
		}
	}
	for _, st := range stats {
		pr, ok := st.(webrtc.ICECandidatePairStats)
		if !ok {
			continue
		}
		k := cands[pr.LocalCandidateID] + "/" + cands[pr.RemoteCandidateID]
		t := byKind[k]
		if t == nil {
			t = &tally{}
			byKind[k] = t
		}
		t.pairs++
		t.sent += int(pr.RequestsSent)
		t.got += int(pr.ResponsesReceived)
	}
	var out []string
	for k, t := range byKind {
		out = append(out, fmt.Sprintf("%s=%d/%d/%d", k, t.pairs, t.sent, t.got))
	}
	sort.Strings(out)
	p.trace("pairs", "pairs_sent_got", strings.Join(out, " "), "after_ms", time.Since(p.startedAt).Milliseconds())
}
