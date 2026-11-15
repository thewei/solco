package remotedesktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/platform/macos"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// The P6 exit criteria on the real Mac pasteboard: a phone puts an image and a file on the clipboard, a bad image is
// refused and leaves the clipboard alone, and the file on the clipboard streams back. It REPLACES whatever is on the
// clipboard (the text on it is put back at the end). Needs the helper (SOLCO_REMOTE_HELPER or a dev build):
//
//	SOLCO_RD_E2E=1 SOLCO_REMOTE_HELPER=.../solco-remote-helper go test ./internal/remotedesktop -run TestRealClipboardMedia -v
func clipInfo(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("osascript", "-e", "clipboard info").Output()
	if err != nil {
		t.Fatalf("clipboard info: %v", err)
	}
	return string(out)
}

func TestRealClipboardMedia(t *testing.T) {
	if os.Getenv("SOLCO_RD_E2E") != "1" {
		t.Skip("set SOLCO_RD_E2E=1 to run against the real helper and the real clipboard")
	}
	saved, _ := exec.Command("pbpaste").Output()
	t.Cleanup(func() {
		cmd := exec.Command("pbcopy")
		cmd.Stdin = bytes.NewReader(saved)
		_ = cmd.Run()
	})
	be := macos.New(macos.Options{})
	if ok, why := be.Available(); !ok {
		t.Fatalf("helper unavailable: %s", why)
	}
	svc := NewService(Config{Backend: be, InterfaceFilter: func(string) bool { return true }})
	svc.SetSettings(Settings{Enabled: true, RequireApproval: false, DefaultTier: protocol.TierSmooth})
	t.Cleanup(svc.Close)
	control, transfer, msgs, chunks := openTransferPhone(t, svc, true)
	route := fanOut(msgs, "transfer.ready", "transfer.offer", "transfer.end", "transfer.done", "transfer.refused", "transfer.ack")
	next := func(typ string) map[string]any {
		t.Helper()
		select {
		case m := <-route[typ]:
			return m
		case <-time.After(15 * time.Second):
			t.Fatalf("no %s message", typ)
			return nil
		}
	}
	upload := func(id, kind, name string, data []byte) {
		t.Helper()
		msg := `{"type":"transfer.send","id":"` + id + `","kind":"` + kind + `","size":` + itoa(len(data))
		if name != "" {
			msg += `,"name":"` + name + `"`
		}
		_ = control.SendText(msg + `}`)
		next("transfer.ready")
		for off := 0; off < len(data); off += protocol.TransferChunkBytes {
			_ = transfer.Send(data[off:min(off+protocol.TransferChunkBytes, len(data))])
		}
		_ = control.SendText(`{"type":"transfer.end","id":"` + id + `","bytes":` + itoa(len(data)) + `}`)
	}

	// 1. An image goes on the clipboard as a picture.
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for x := 0; x < 64; x++ {
		for y := 0; y < 64; y++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 4), 128, 255})
		}
	}
	var pngBytes bytes.Buffer
	_ = png.Encode(&pngBytes, img)
	upload("img1", "image", "", pngBytes.Bytes())
	next("transfer.done")
	if info := clipInfo(t); !strings.Contains(info, "PNGf") {
		t.Fatalf("the clipboard holds %q, want a picture", info)
	}

	// 2. Not an image: refused, and the picture stays.
	upload("img2", "image", "", []byte("this is not an image at all"))
	if m := next("transfer.refused"); m["reason"] != protocol.TransferBadContent {
		t.Fatalf("refused = %v", m)
	}
	if info := clipInfo(t); !strings.Contains(info, "PNGf") {
		t.Fatalf("a refused image disturbed the clipboard: %q", info)
	}

	// 3. A file goes on the clipboard as a file the Mac can paste.
	content := []byte("hello from the phone\n")
	upload("file1", "file", "../../hello.txt", content)
	next("transfer.done")
	out, err := exec.Command("osascript", "-e", `POSIX path of (the clipboard as «class furl»)`).Output()
	if err != nil {
		t.Fatalf("no file on the clipboard: %v (%s)", err, clipInfo(t))
	}
	path := strings.TrimSpace(string(out))
	if !strings.HasSuffix(path, "/hello.txt") {
		t.Fatalf("the clipboard file is %q, want a harmless hello.txt", path)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, content) {
		t.Fatalf("the file holds %q", got)
	}

	// 4. The file on the clipboard streams back to the phone.
	_ = control.SendText(`{"type":"transfer.pull","kind":"file"}`)
	offer := next("transfer.offer")
	if offer["name"] != "hello.txt" || int(offer["size"].(float64)) != len(content) || offer["mime"] != "text/plain" {
		t.Fatalf("offer = %v", offer)
	}
	_ = control.SendText(`{"type":"transfer.ready","id":"` + offer["id"].(string) + `"}`)
	var got []byte
	for len(got) < len(content) {
		select {
		case c := <-chunks:
			got = append(got, c...)
		case <-time.After(10 * time.Second):
			t.Fatalf("received %d of %d bytes", len(got), len(content))
		}
	}
	next("transfer.end")
	_ = control.SendText(`{"type":"transfer.done","id":"` + offer["id"].(string) + `"}`)
	if !bytes.Equal(got, content) {
		t.Fatalf("the phone received %q", got)
	}

	// 5. Plain text on the clipboard is "nothing to take" for an image or a file.
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader("just text")
	_ = cmd.Run()
	_ = control.SendText(`{"type":"transfer.pull","kind":"image"}`)
	if m := next("transfer.refused"); m["reason"] != protocol.TransferEmpty {
		t.Fatalf("refused = %v", m)
	}
	svc.Close()
}
