package session

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// mediaCap is a capturer with a pasteboard of its own.
type mediaCap struct {
	*fakeCap
	mu        sync.Mutex
	set       []string // kind:contents of what was put on the clipboard
	setErr    error
	clip      []byte // what the Mac's clipboard holds for an export (nil = nothing)
	clipName  string
	exportErr error
}

func (c *mediaCap) SetClipboardMedia(_ context.Context, kind, path string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.setErr != nil {
		return c.setErr
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	c.set = append(c.set, kind+":"+string(b))
	return nil
}

func (c *mediaCap) ExportClipboardMedia(_ context.Context, kind, dir string, maxBytes int64) (platform.MediaExport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exportErr != nil {
		return platform.MediaExport{}, c.exportErr
	}
	if c.clip == nil {
		return platform.MediaExport{}, platform.ErrClipboardEmpty
	}
	if int64(len(c.clip)) > maxBytes {
		return platform.MediaExport{}, platform.ErrTooLarge
	}
	name := c.clipName
	if name == "" {
		name = "clipboard.png"
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, c.clip, 0o600); err != nil {
		return platform.MediaExport{}, err
	}
	return platform.MediaExport{Kind: kind, Path: p, Name: name, Size: int64(len(c.clip)), Mime: "image/png"}, nil
}

func (c *mediaCap) sets() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.set...)
}

// chunkLink is a link with an open transfer channel that keeps what is sent on it.
type chunkLink struct {
	*fakeLink
	mu     sync.Mutex
	chunks [][]byte
	open   bool
}

func (l *chunkLink) SendTransfer(b []byte) error {
	l.mu.Lock()
	l.chunks = append(l.chunks, append([]byte(nil), b...))
	l.mu.Unlock()
	return nil
}
func (l *chunkLink) TransferOpen() bool { return l.open }
func (l *chunkLink) sent() int          { l.mu.Lock(); defer l.mu.Unlock(); return len(l.chunks) }
func (l *chunkLink) all() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Join(l.chunks, nil)
}

type xrig struct {
	t       *testing.T
	s       *Session
	mc      *mediaCap
	link    *chunkLink
	notices chan TransferNotice
}

func newTransferRig(t *testing.T, mode protocol.Mode, open bool) *xrig {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir()) // transfers live under the system temp directory
	mc := &mediaCap{fakeCap: newFakeCap()}
	x := &xrig{t: t, mc: mc, link: &chunkLink{fakeLink: &fakeLink{}, open: open}, notices: make(chan TransferNotice, 8)}
	x.s = New(Config{
		ID: "s1", Device: protocol.DeviceInfo{ID: "d1", Name: "Phone"}, Mode: mode, Tier: protocol.TierStandard,
		Capturer: mc, OnEnd: func(protocol.ErrorCode) {}, OnTransfer: func(n TransferNotice) { x.notices <- n },
	})
	if _, err := x.s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	x.s.Attach(x.link)
	t.Cleanup(func() { x.s.Close(protocol.CodeSessionEnded) })
	return x
}

func (x *xrig) ctl(v any) { x.s.OnControl(mustJSON(v)) }

func (x *xrig) waitType(typ string) map[string]any {
	x.t.Helper()
	var got map[string]any
	waitFor(x.t, typ, func() bool {
		x.link.fakeLink.mu.Lock()
		defer x.link.fakeLink.mu.Unlock()
		for _, b := range x.link.ctrl {
			var m map[string]any
			if json.Unmarshal(b, &m) == nil && m["type"] == typ {
				got = m
				return true
			}
		}
		return false
	})
	return got
}

func (x *xrig) upload(id, kind string, payload []byte) {
	x.ctl(map[string]any{"type": "transfer.send", "id": id, "kind": kind, "size": len(payload), "name": "../../etc/hi.txt"})
	x.waitType("transfer.ready")
	for i := 0; i < len(payload); i += protocol.TransferChunkBytes {
		end := min(i+protocol.TransferChunkBytes, len(payload))
		x.s.OnTransfer(payload[i:end])
	}
	x.ctl(map[string]any{"type": "transfer.end", "id": id, "bytes": len(payload)})
}

func TestAnImageFromThePhoneEndsUpOnTheMacsClipboardAndIsDeleted(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	payload := bytes.Repeat([]byte("p"), 40<<10) // three chunks
	x.upload("a1", protocol.TransferImage, payload)
	x.waitType("transfer.done")
	if got := x.mc.sets(); len(got) != 1 || got[0] != "image:"+string(payload) {
		t.Fatalf("clipboard got %d bytes of %v", len(got), len(got))
	}
	if n := <-x.notices; n.Phase != "start" || !n.ToMac || n.Kind != "image" || n.Size != int64(len(payload)) {
		t.Fatalf("start notice %+v", n)
	}
	if n := <-x.notices; n.Phase != "done" || n.Device != "Phone" {
		t.Fatalf("done notice %+v", n)
	}
	if entries, _ := os.ReadDir(filepath.Join(os.TempDir(), "solco-rd-transfers", "s1")); len(entries) != 0 {
		t.Fatalf("an image must not stay on disk: %v", entries)
	}
}

func TestTheEndMessageMayArriveBeforeTheLastChunks(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	payload := bytes.Repeat([]byte("z"), 20<<10)
	x.ctl(map[string]any{"type": "transfer.send", "id": "a2", "kind": "image", "size": len(payload)})
	x.waitType("transfer.ready")
	x.s.OnTransfer(payload[:16<<10])
	x.ctl(map[string]any{"type": "transfer.end", "id": "a2", "bytes": len(payload)}) // overtakes the last chunk (another channel)
	if len(x.mc.sets()) != 0 {
		t.Fatal("the clipboard was filled before the last byte arrived")
	}
	x.s.OnTransfer(payload[16<<10:])
	x.waitType("transfer.done")
	if len(x.mc.sets()) != 1 {
		t.Fatalf("sets = %d", len(x.mc.sets()))
	}
}

func TestAFileKeepsAHarmlessNameInsideItsFolder(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	x.upload("a3", protocol.TransferFile, []byte("hello"))
	x.waitType("transfer.done")
	root := filepath.Join(os.TempDir(), "solco-rd-transfers", "s1", "a3")
	if _, err := os.Stat(filepath.Join(root, "hi.txt")); err != nil {
		t.Fatalf("the file should be %s/hi.txt: %v", root, err)
	}
	if _, err := os.Stat(filepath.Join(os.TempDir(), "etc")); err == nil {
		t.Fatal("a path in the name escaped the folder")
	}
}

func TestTransfersAreRefusedForTheWrongSessionOrTooMuchOrTwoAtOnce(t *testing.T) {
	cases := []struct {
		name   string
		mode   protocol.Mode
		open   bool
		kind   string
		size   int
		reason string
	}{
		{"view only", protocol.ModeViewOnly, true, "image", 10, protocol.TransferViewOnly},
		{"channel not open", protocol.ModeFullControl, false, "image", 10, protocol.TransferNoChannel},
		{"image over 8 MiB", protocol.ModeFullControl, true, "image", protocol.MaxTransferImageBytes + 1, protocol.TransferTooLarge},
		{"file over 50 MiB", protocol.ModeFullControl, true, "file", protocol.MaxTransferFileBytes + 1, protocol.TransferTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x := newTransferRig(t, c.mode, c.open)
			x.ctl(map[string]any{"type": "transfer.send", "id": "r1", "kind": c.kind, "size": c.size})
			if got := x.waitType("transfer.refused"); got["reason"] != c.reason || got["id"] != "r1" {
				t.Fatalf("refused = %v", got)
			}
		})
	}
	t.Run("busy", func(t *testing.T) {
		x := newTransferRig(t, protocol.ModeFullControl, true)
		x.ctl(map[string]any{"type": "transfer.send", "id": "b1", "kind": "image", "size": 100})
		x.waitType("transfer.ready")
		x.ctl(map[string]any{"type": "transfer.send", "id": "b2", "kind": "image", "size": 100})
		if got := x.waitType("transfer.refused"); got["reason"] != protocol.TransferBusy || got["id"] != "b2" {
			t.Fatalf("refused = %v", got)
		}
	})
}

func TestAnImageTheMacCannotReadIsBadContentAndNothingIsLeft(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	x.mc.setErr = platform.ErrBadContent
	x.upload("c1", protocol.TransferImage, []byte("not a picture"))
	if got := x.waitType("transfer.refused"); got["reason"] != protocol.TransferBadContent {
		t.Fatalf("refused = %v", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(os.TempDir(), "solco-rd-transfers", "s1")); len(entries) != 0 {
		t.Fatalf("left on disk: %v", entries)
	}
}

func TestMoreBytesThanAnnouncedStopsTheTransfer(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	x.ctl(map[string]any{"type": "transfer.send", "id": "d1", "kind": "image", "size": 10})
	x.waitType("transfer.ready")
	x.s.OnTransfer(make([]byte, 11))
	if got := x.waitType("transfer.refused"); got["reason"] != protocol.TransferTooLarge {
		t.Fatalf("refused = %v", got)
	}
}

func TestTheMacsClipboardImageIsStreamedInChunksWithinTheWindow(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	x.mc.clip = bytes.Repeat([]byte("m"), 700<<10) // more than the 256 KiB window
	x.ctl(map[string]any{"type": "transfer.pull", "kind": "image"})
	offer := x.waitType("transfer.offer")
	id, _ := offer["id"].(string)
	if offer["kind"] != "image" || int(offer["size"].(float64)) != 700<<10 || id == "" {
		t.Fatalf("offer = %v", offer)
	}
	x.ctl(map[string]any{"type": "transfer.ready", "id": id})
	// The Mac stops at the window until the phone acknowledges.
	waitFor(t, "window filled", func() bool { return x.link.sent() >= protocol.TransferWindowBytes/protocol.TransferChunkBytes })
	if got := x.link.sent() * protocol.TransferChunkBytes; got > protocol.TransferWindowBytes+protocol.TransferChunkBytes {
		t.Fatalf("%d bytes in flight without an ack", got)
	}
	for acked := int64(0); x.link.sent()*protocol.TransferChunkBytes < 700<<10; {
		acked += protocol.TransferWindowBytes
		x.ctl(map[string]any{"type": "transfer.ack", "id": id, "bytes": acked})
		waitFor(t, "more chunks", func() bool {
			return int64(x.link.sent()*protocol.TransferChunkBytes) > acked-protocol.TransferWindowBytes
		})
		if acked > 2<<20 {
			break
		}
	}
	end := x.waitType("transfer.end")
	if int(end["bytes"].(float64)) != 700<<10 || !bytes.Equal(x.link.all(), x.mc.clip) {
		t.Fatalf("end = %v, streamed %d bytes", end, len(x.link.all()))
	}
	x.ctl(map[string]any{"type": "transfer.done", "id": id})
	waitFor(t, "folder removed", func() bool {
		e, _ := os.ReadDir(filepath.Join(os.TempDir(), "solco-rd-transfers", "s1"))
		return len(e) == 0
	})
}

func TestAPullOfAnEmptyOrOversizedClipboardIsRefusedWithAReason(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	x.ctl(map[string]any{"type": "transfer.pull", "kind": "file"})
	if got := x.waitType("transfer.refused"); got["reason"] != protocol.TransferEmpty {
		t.Fatalf("refused = %v", got)
	}
	y := newTransferRig(t, protocol.ModeFullControl, true)
	y.mc.clip = make([]byte, protocol.MaxTransferImageBytes+1)
	y.ctl(map[string]any{"type": "transfer.pull", "kind": "image"})
	if got := y.waitType("transfer.refused"); got["reason"] != protocol.TransferTooLarge {
		t.Fatalf("refused = %v", got)
	}
	// The slot is free again afterwards.
	y.mc.clip = []byte("small")
	y.ctl(map[string]any{"type": "transfer.pull", "kind": "image"})
	y.waitType("transfer.offer")
}

func TestACancelDropsTheTransferAndFreesTheSlot(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	x.ctl(map[string]any{"type": "transfer.send", "id": "e1", "kind": "file", "size": 100, "name": "a.bin"})
	x.waitType("transfer.ready")
	x.s.OnTransfer(make([]byte, 10))
	x.ctl(map[string]any{"type": "transfer.cancel", "id": "e1"})
	waitFor(t, "folder removed", func() bool {
		_, err := os.Stat(filepath.Join(os.TempDir(), "solco-rd-transfers", "s1", "e1"))
		return err != nil
	})
	x.ctl(map[string]any{"type": "transfer.send", "id": "e2", "kind": "image", "size": 5})
	waitFor(t, "second ready", func() bool {
		n := 0
		for _, s := range x.link.types() {
			if s == "transfer.ready" {
				n++
			}
		}
		return n == 2
	})
}

func TestNeitherNamesNorContentReachTheNotice(t *testing.T) {
	x := newTransferRig(t, protocol.ModeFullControl, true)
	x.upload("f1", protocol.TransferFile, []byte("secret-contents"))
	x.waitType("transfer.done")
	for len(x.notices) > 0 {
		if s := strings.ToLower(jsonOf(<-x.notices)); strings.Contains(s, "hi.txt") || strings.Contains(s, "secret") {
			t.Fatalf("a notice carries user content: %s", s)
		}
	}
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }
