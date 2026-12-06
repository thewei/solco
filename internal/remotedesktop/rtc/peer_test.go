package rtc

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// phone is a Pion client standing in for react-native-webrtc: a receive-only H.264 transceiver plus
// the two data channels, with a complete (non-trickle) offer.
type phone struct {
	pc        *webrtc.PeerConnection
	control   *webrtc.DataChannel
	pointer   *webrtc.DataChannel
	rtpCount  atomic.Int64
	mediaSSRC atomic.Uint32
	codecFmtp atomic.Value // string: the fmtp line of the payload type the video arrived on
	ctrlRecv  chan string
}

func newPhone(t *testing.T) (*phone, string) {
	t.Helper()
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	p := &phone{pc: pc, ctrlRecv: make(chan string, 8)}
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	p.control, _ = pc.CreateDataChannel(ChannelControl, nil)
	ordered, retx := false, uint16(0)
	p.pointer, _ = pc.CreateDataChannel(ChannelPointer, &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &retx})
	p.control.OnMessage(func(m webrtc.DataChannelMessage) { p.ctrlRecv <- string(m.Data) })
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		p.mediaSSRC.Store(uint32(tr.SSRC()))
		p.codecFmtp.Store(tr.Codec().SDPFmtpLine)
		for {
			if _, _, err := tr.ReadRTP(); err != nil {
				return
			}
			p.rtpCount.Add(1)
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	done := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-done
	return p, pc.LocalDescription().SDP
}

func fakeIDR() []byte {
	var b bytes.Buffer
	for _, nal := range [][]byte{{0x67, 0x42, 0x00, 0x1f, 0x8d}, {0x68, 0xce, 0x3c, 0x80}, append([]byte{0x65, 0x88}, bytes.Repeat([]byte{0xab}, 3000)...)} {
		b.Write([]byte{0, 0, 0, 1})
		b.Write(nal)
	}
	return b.Bytes()
}

func TestAnswerConnectsAndCarriesVideoAndData(t *testing.T) {
	ph, offer := newPhone(t)
	var (
		gotControl, gotPointer = make(chan string, 4), make(chan string, 4)
		keyReq                 atomic.Int64
		states                 = make(chan State, 8)
		controlOpen            = make(chan struct{}, 1)
	)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	peer, answer, err := Answer(ctx, offer, Options{IncludeLoopback: true, Handlers: Handlers{
		OnControl:         func(d []byte) { gotControl <- string(d) },
		OnPointer:         func(d []byte) { gotPointer <- string(d) },
		OnKeyframeRequest: func() { keyReq.Add(1) },
		OnState:           func(s State) { states <- s },
		OnControlOpen:     func() { controlOpen <- struct{}{} },
		OnBandwidth:       func(int) {}, // the congestion-control interceptors must not break negotiation
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := ph.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-controlOpen:
	case <-ctx.Done():
		t.Fatal("control channel never opened")
	}

	// phone → Mac on both channels
	if err := ph.control.SendText(`{"type":"key","code":"KeyA","down":true}`); err != nil {
		t.Fatal(err)
	}
	if err := ph.pointer.SendText(`{"type":"pointer.move","seq":1,"x":0.5,"y":0.5}`); err != nil {
		t.Fatal(err)
	}
	if v := recv(t, gotControl); v != `{"type":"key","code":"KeyA","down":true}` {
		t.Fatalf("control = %q", v)
	}
	if v := recv(t, gotPointer); v != `{"type":"pointer.move","seq":1,"x":0.5,"y":0.5}` {
		t.Fatalf("pointer = %q", v)
	}

	// Mac → phone control
	if err := peer.SendControl([]byte(`{"type":"pong","t":1}`)); err != nil {
		t.Fatal(err)
	}
	if v := recv(t, ph.ctrlRecv); v != `{"type":"pong","t":1}` {
		t.Fatalf("phone got %q", v)
	}

	// Mac → phone video
	deadline := time.Now().Add(10 * time.Second)
	for ph.rtpCount.Load() == 0 && time.Now().Before(deadline) {
		if err := peer.WriteVideo(fakeIDR(), 33*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		time.Sleep(33 * time.Millisecond)
	}
	if ph.rtpCount.Load() == 0 {
		t.Fatal("no RTP reached the phone")
	}

	// phone PLI → keyframe request (debounced to one)
	for i := 0; i < 5; i++ {
		_ = ph.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ph.mediaSSRC.Load()}})
	}
	deadline = time.Now().Add(5 * time.Second)
	for keyReq.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if keyReq.Load() != 1 {
		t.Fatalf("keyframe requests = %d, want exactly 1 (debounced)", keyReq.Load())
	}

	if st := peer.Stats(); st.FramesSent == 0 || st.BytesSent == 0 {
		t.Fatalf("stats empty: %+v", st)
	}

	peer.Close()
	peer.Close() // idempotent
	var closed int
	for {
		select {
		case s := <-states:
			if s == StateClosed {
				closed++
			}
			continue
		default:
		}
		break
	}
	if closed != 1 {
		t.Fatalf("StateClosed delivered %d times", closed)
	}
	if err := peer.SendControl([]byte("x")); err == nil {
		t.Fatal("send after close must fail")
	}
}

func TestBadOfferIsReported(t *testing.T) {
	_, _, err := Answer(context.Background(), "not sdp", Options{})
	if err == nil {
		t.Fatal("garbage offer must fail")
	}
}

func recv[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
		var zero T
		return zero
	}
}

func TestDirectPairIsLocalToLocalOnly(t *testing.T) {
	for kinds, want := range map[string]bool{
		"host/host": true, "host/prflx": true, "prflx/host": true, "prflx/prflx": true,
		"host/srflx": false, "srflx/host": false, "relay/host": false, "host/relay": false,
		"relay/srflx": false, "unknown": false, "": false,
	} {
		if got := DirectPair(kinds); got != want {
			t.Errorf("DirectPair(%q) = %v, want %v", kinds, got, want)
		}
	}
}

// A frame is spread over time instead of leaving at once, and a collapsed estimate does not slow it below the floor.
func TestFloorPacerSpreadsAFrameAndIgnoresACollapsedEstimate(t *testing.T) {
	const packets, size = 200, 1200                  // one 240 kB keyframe
	p := newFloorPacer(150_000, pacerFloorBps(4000)) // floor 8 Mbps → pacing 12 Mbps
	defer p.Close()
	p.SetTargetBitrate(100_000) // the estimator's collapsed estimate
	var mu sync.Mutex
	var at []time.Time
	p.AddStream(7, interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		mu.Lock()
		at = append(at, time.Now())
		mu.Unlock()
		return len(payload), nil
	}))
	start := time.Now()
	for i := 0; i < packets; i++ {
		if _, err := p.Write(&rtp.Header{SSRC: 7, SequenceNumber: uint16(i)}, make([]byte, size), nil); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(at)
		mu.Unlock()
		if n == packets {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d packets left within 2 s", n, packets)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if spread := at[len(at)-1].Sub(at[0]); spread < 50*time.Millisecond {
		t.Fatalf("the frame left in %v: not paced", spread)
	}
	if took := at[len(at)-1].Sub(start); took > 500*time.Millisecond {
		t.Fatalf("the frame took %v at a 12 Mbps pacing rate", took)
	}
}

func TestH264ProfilesListsTheProfilesAnSDPNames(t *testing.T) {
	sdp := "v=0\r\na=fmtp:96 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f\r\n" +
		"a=fmtp:97 apt=96\r\na=fmtp:98 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=640C1F\r\n" +
		"a=fmtp:99 level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=640c1f\r\n" +
		"a=fmtp:100 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f\r\n"
	if got := H264Profiles(sdp); got != "42e01f,640c1f" {
		t.Fatalf("H264Profiles = %q", got)
	}
	if H264Profiles("v=0\r\n") != "" {
		t.Fatal("no codecs must list nothing")
	}
}

func TestHighFmtpForPrefersConstrainedHighAndNeedsPacketizationMode1(t *testing.T) {
	line := func(id, mode string) string {
		return "a=fmtp:96 level-asymmetry-allowed=1;packetization-mode=" + mode + ";profile-level-id=" + id + "\r\n"
	}
	cases := []struct {
		name, sdp, want string
	}{
		{"baseline only", line("42e01f", "1"), ""},
		{"plain high", line("42e01f", "1") + line("640032", "1"), highFmtp},
		{"constrained high wins", line("640032", "1") + line("640c1f", "1"), highConstrainedFmtp},
		{"mode 0 high is no use", line("640c1f", "0"), ""},
		{"main is not high", line("4d001f", "1"), ""},
	}
	for _, c := range cases {
		if got := highFmtpFor(c.sdp); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// With AllowHigh and a phone that offers High, the answer carries High and the video still flows; without it, or with
// a phone that does not offer High, it stays Baseline.
func TestAnswerNegotiatesHighOnlyWhenAllowedAndOffered(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allow    bool
		wantHigh bool
	}{
		{"allowed and offered", true, true},
		{"not allowed", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ph, offer := newPhone(t)
			if !strings.Contains(offer, "profile-level-id=640") {
				t.Skip("Pion's default phone offers no High")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			peer, answer, err := Answer(ctx, offer, Options{IncludeLoopback: true, AllowHigh: tc.allow, Handlers: Handlers{OnControl: func([]byte) {}}})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			if peer.HighProfile() != tc.wantHigh {
				t.Fatalf("HighProfile = %v, want %v", peer.HighProfile(), tc.wantHigh)
			}
			if has := strings.Contains(H264Profiles(answer), "640"); has != tc.wantHigh {
				t.Fatalf("answer lists %q; High present = %v, want %v", H264Profiles(answer), has, tc.wantHigh)
			}
			if err := ph.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(15 * time.Second)
			for ph.rtpCount.Load() == 0 && time.Now().Before(deadline) {
				_ = peer.WriteVideo(fakeIDR(), 33*time.Millisecond)
				time.Sleep(33 * time.Millisecond)
			}
			if ph.rtpCount.Load() == 0 {
				t.Fatal("no RTP reached the phone")
			}
			got, _ := ph.codecFmtp.Load().(string)
			if isHigh := strings.Contains(got, "profile-level-id=640"); isHigh != tc.wantHigh {
				t.Fatalf("video arrived on %q; High = %v, want %v", got, isHigh, tc.wantHigh)
			}
		})
	}
}

func TestTrickleAnswerReturnsImmediatelyAndStreamsCandidates(t *testing.T) {
	phonePC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer phonePC.Close()
	if _, err := phonePC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	if _, err := phonePC.CreateDataChannel(ChannelControl, nil); err != nil {
		t.Fatal(err)
	}
	offer, err := phonePC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := phonePC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}

	gotCand := make(chan ICECandidate, 8)
	start := time.Now()
	peer, ansSDP, err := Answer(context.Background(), phonePC.LocalDescription().SDP, Options{
		IncludeLoopback: true,
		Trickle:         true,
		OnCandidate: func(c ICECandidate) {
			select {
			case gotCand <- c:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("trickle Answer: %v", err)
	}
	defer peer.Close()
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("trickle Answer should return immediately without waiting for gather, took %v", took)
	}
	if ansSDP == "" {
		t.Fatal("empty answer SDP")
	}
	select {
	case c := <-gotCand:
		if c.Candidate == "" {
			t.Fatal("empty trickled candidate")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected at least one trickled local candidate")
	}
}
