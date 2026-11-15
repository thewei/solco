package remotedesktop

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
	"github.com/thewei/solco/internal/remotedesktop/rtc"
	"github.com/thewei/solco/internal/remotedesktop/session"
)

// A clipboard of its own for the fake Mac.
type memClip struct {
	mu   sync.Mutex
	set  []byte // what a phone put on the clipboard (nil = nothing yet)
	kind string
	out  []byte // what a phone may take
}

type mediaCapturer struct {
	platform.Capturer
	clip *memClip
}

func (c *mediaCapturer) SetClipboardMedia(_ context.Context, kind, path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	c.clip.mu.Lock()
	c.clip.set, c.clip.kind = b, kind
	c.clip.mu.Unlock()
	return nil
}

func (c *mediaCapturer) ExportClipboardMedia(_ context.Context, kind, dir string, _ int64) (platform.MediaExport, error) {
	c.clip.mu.Lock()
	out := c.clip.out
	c.clip.mu.Unlock()
	if out == nil {
		return platform.MediaExport{}, platform.ErrClipboardEmpty
	}
	p := filepath.Join(dir, "clipboard.png")
	if err := os.WriteFile(p, out, 0o600); err != nil {
		return platform.MediaExport{}, err
	}
	return platform.MediaExport{Kind: kind, Path: p, Name: "clipboard.png", Size: int64(len(out)), Mime: "image/png"}, nil
}

type mediaBackend struct {
	*fakeBackend
	clip *memClip
}

func (b mediaBackend) Open(ctx context.Context) (platform.Capturer, error) {
	c, err := b.fakeBackend.Open(ctx)
	if err != nil {
		return nil, err
	}
	return &mediaCapturer{Capturer: c, clip: b.clip}, nil
}

func (b mediaBackend) ClipboardMediaSupported() bool { return true }

// The phone's side over real WebRTC data channels: control + pointer + transfer.
func openTransferPhone(t *testing.T, svc *Service, idle bool) (control, transfer *webrtc.DataChannel, msgs chan string, chunks chan []byte) {
	t.Helper()
	m := &webrtc.MediaEngine{}
	_ = m.RegisterDefaultCodecs()
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	_, _ = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	control, _ = pc.CreateDataChannel(rtc.ChannelControl, nil)
	ordered, retx := false, uint16(0)
	_, _ = pc.CreateDataChannel(rtc.ChannelPointer, &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &retx})
	transfer, _ = pc.CreateDataChannel(protocol.ChannelTransfer, nil)
	msgs = make(chan string, 64)
	chunks = make(chan []byte, 256)
	control.OnMessage(func(m webrtc.DataChannelMessage) { msgs <- string(m.Data) })
	transfer.OnMessage(func(m webrtc.DataChannelMessage) { chunks <- append([]byte(nil), m.Data...) })
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := tr.ReadRTP(); err != nil {
				return
			}
		}
	})
	offer, _ := pc.CreateOffer(nil)
	done := webrtc.GatheringCompletePromise(pc)
	_ = pc.SetLocalDescription(offer)
	<-done
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ans, err := svc.Open(ctx, protocol.DeviceInfo{ID: "xfer", Name: "Pion phone"}, protocol.Offer{Protocol: protocol.Version, SDP: pc.LocalDescription().SDP, Mode: protocol.ModeFullControl, Idle: idle})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: ans.SDP}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		return control.ReadyState() == webrtc.DataChannelStateOpen && transfer.ReadyState() == webrtc.DataChannelStateOpen
	})
	return control, transfer, msgs, chunks
}

// fanOut sorts the control messages by type so a reader of one type never swallows another's.
func fanOut(msgs chan string, types ...string) map[string]chan map[string]any {
	route := map[string]chan map[string]any{}
	for _, typ := range types {
		route[typ] = make(chan map[string]any, 64)
	}
	go func() {
		for raw := range msgs {
			var m map[string]any
			if json.Unmarshal([]byte(raw), &m) != nil {
				continue
			}
			if ch, ok := route[m["type"].(string)]; ok {
				ch <- m
			}
		}
	}()
	return route
}

func TestClipboardMediaTravelsOverRealDataChannelsBothWays(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	clip := &memClip{}
	notices := make(chan string, 8)
	svc := NewService(Config{
		Backend:         mediaBackend{fakeBackend: &fakeBackend{avail: true, perms: protocol.PermissionStatus{ScreenRecording: true, Accessibility: true}}, clip: clip},
		InterfaceFilter: func(string) bool { return true },
		OnTransfer:      func(n session.TransferNotice) { notices <- n.Phase },
	})
	svc.SetSettings(Settings{Enabled: true, RequireApproval: false, DefaultTier: protocol.TierSmooth})
	t.Cleanup(svc.Close)
	if got := svc.Info(context.Background()); got.Capabilities == nil || !got.Capabilities.ClipboardMedia {
		t.Fatalf("info does not offer clipboard media: %+v", got.Capabilities)
	}
	control, transfer, msgs, chunks := openTransferPhone(t, svc, false)
	route := fanOut(msgs, "transfer.ack", "transfer.ready", "transfer.offer", "transfer.end", "transfer.done", "transfer.refused")
	nextMsg := func(t *testing.T, _ chan string, typ string) map[string]any {
		t.Helper()
		select {
		case m := <-route[typ]:
			return m
		case <-time.After(10 * time.Second):
			t.Fatalf("no %s message", typ)
			return nil
		}
	}

	// phone → Mac: 300 KiB (more than one ack window) in 16 KiB chunks.
	payload := bytes.Repeat([]byte("0123456789abcdef"), 300<<6)
	_ = control.SendText(`{"type":"transfer.send","id":"up1","kind":"image","size":` + itoa(len(payload)) + `}`)
	nextMsg(t, msgs, "transfer.ready")
	acked := make(chan int64, 64)
	go func() {
		for m := range route["transfer.ack"] {
			acked <- int64(m["bytes"].(float64))
		}
	}()
	var sent int64
	var lastAck int64
	for off := 0; off < len(payload); off += protocol.TransferChunkBytes {
		for sent-lastAck >= protocol.TransferWindowBytes { // the phone's own window
			select {
			case lastAck = <-acked:
			case <-time.After(10 * time.Second):
				t.Fatal("the Mac stopped acknowledging")
			}
		}
		end := min(off+protocol.TransferChunkBytes, len(payload))
		if err := transfer.Send(payload[off:end]); err != nil {
			t.Fatal(err)
		}
		sent += int64(end - off)
	}
	_ = control.SendText(`{"type":"transfer.end","id":"up1","bytes":` + itoa(len(payload)) + `}`)
	waitUntil(t, func() bool { clip.mu.Lock(); defer clip.mu.Unlock(); return clip.set != nil })
	clip.mu.Lock()
	if !bytes.Equal(clip.set, payload) || clip.kind != "image" {
		t.Fatalf("the Mac's clipboard got %d bytes (kind %q), want %d", len(clip.set), clip.kind, len(payload))
	}
	clip.mu.Unlock()

	// Mac → phone: the Mac's clipboard image streams to the phone.
	clip.mu.Lock()
	clip.out = bytes.Repeat([]byte("MACPNG"), 90<<10)
	want := clip.out
	clip.mu.Unlock()
	waitFor := func(typ string) map[string]any { return nextMsg(t, msgs, typ) }
	_ = control.SendText(`{"type":"transfer.pull","kind":"image"}`)
	offer := waitFor("transfer.offer")
	id := offer["id"].(string)
	if int(offer["size"].(float64)) != len(want) {
		t.Fatalf("offer = %v", offer)
	}
	_ = control.SendText(`{"type":"transfer.ready","id":"` + id + `"}`)
	var got []byte
	var acks int64
	for len(got) < len(want) {
		select {
		case c := <-chunks:
			got = append(got, c...)
			if int64(len(got))-acks >= protocol.TransferWindowBytes/4 {
				acks = int64(len(got))
				_ = control.SendText(`{"type":"transfer.ack","id":"` + id + `","bytes":` + itoa(len(got)) + `}`)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("received %d of %d bytes", len(got), len(want))
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatal("the bytes the phone received differ")
	}
	end := waitFor("transfer.end")
	if int(end["bytes"].(float64)) != len(want) {
		t.Fatalf("end = %v", end)
	}
	_ = control.SendText(`{"type":"transfer.done","id":"` + id + `"}`)

	// The Mac's owner heard about both, and no transfer folder is left for an image.
	var phases []string
	for len(phases) < 4 {
		select {
		case p := <-notices:
			phases = append(phases, p)
		case <-time.After(5 * time.Second):
			t.Fatalf("notices = %v", phases)
		}
	}
	if strings.Join(phases, ",") != "start,done,start,done" {
		t.Fatalf("notices = %v", phases)
	}
	svc.Close() // the Mac leaves first, so Pion's own teardown does not race a concurrent abort from the phone's side
}

func itoa(n int) string { return strconv.Itoa(n) }
