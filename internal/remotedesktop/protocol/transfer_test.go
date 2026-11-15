package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTransferMessagesDecodeAndAreBounded(t *testing.T) {
	good := map[string]any{
		`{"type":"transfer.send","id":"u1","kind":"image","size":1024,"mime":"image/png"}`:   &TransferOffer{},
		`{"type":"transfer.send","id":"u-2_x","kind":"file","size":52428800,"name":"a.pdf"}`: &TransferOffer{},
		`{"type":"transfer.pull","kind":"file"}`:                                             &TransferPull{},
		`{"type":"transfer.end","id":"u1","bytes":1024}`:                                     &TransferNote{},
		`{"type":"transfer.ack","id":"u1","bytes":65536}`:                                    &TransferNote{},
		`{"type":"transfer.ready","id":"m1"}`:                                                &TransferNote{},
		`{"type":"transfer.done","id":"m1"}`:                                                 &TransferNote{},
		`{"type":"transfer.cancel","id":"m1"}`:                                               &TransferNote{},
	}
	for raw := range good {
		if _, err := Decode([]byte(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	bad := []string{
		`{"type":"transfer.send","id":"","kind":"image","size":1}`,
		`{"type":"transfer.send","id":"a b","kind":"image","size":1}`,
		`{"type":"transfer.send","id":"../x","kind":"file","size":1}`,
		`{"type":"transfer.send","id":"u1","kind":"video","size":1}`,
		`{"type":"transfer.send","id":"u1","kind":"image","size":0}`,
		`{"type":"transfer.send","id":"u1","kind":"image","size":-5}`,
		`{"type":"transfer.send","id":"u1","kind":"file","size":1,"name":"` + strings.Repeat("a", 256) + `"}`,
		`{"type":"transfer.pull","kind":"folder"}`,
		`{"type":"transfer.ack","id":"u1","bytes":-1}`,
		`{"type":"transfer.end"}`,
	}
	for _, raw := range bad {
		if _, err := Decode([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestTransferLimitsFollowTheDecision(t *testing.T) {
	if MaxTransferBytes(TransferImage) != 8<<20 || MaxTransferBytes(TransferFile) != 50<<20 || MaxTransferBytes("x") != 0 {
		t.Fatal("limits are 8 MiB for an image, 50 MiB for a file")
	}
	if TransferWindowBytes%TransferChunkBytes != 0 {
		t.Fatal("the window is a whole number of chunks")
	}
}

func TestMarshalOfferAndNote(t *testing.T) {
	b, err := Marshal(TransferOffer{ID: "m1", Kind: TransferFile, Size: 10, Name: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	var env Envelope
	_ = json.Unmarshal(b, &env)
	if env.Type != TypeTransferOffer {
		t.Fatalf("type = %q", env.Type)
	}
	b, _ = Marshal(TransferNote{Type: TypeTransferRefused, ID: "u1", Reason: TransferTooLarge})
	if !strings.Contains(string(b), `"transfer.refused"`) || !strings.Contains(string(b), `"too_large"`) {
		t.Fatalf("note = %s", b)
	}
}

func TestSafeTransferNameCannotLeaveItsFolder(t *testing.T) {
	cases := map[string]string{
		"report.pdf":             "report.pdf",
		"../../etc/passwd":       "passwd",
		`..\..\win.ini`:          "win.ini",
		"/abs/path/photo.png":    "photo.png",
		".hidden":                "hidden",
		"..":                     "file",
		"":                       "file",
		"a\x00b\nc.txt":          "abc.txt",
		"dir/":                   "file",
		"名前.txt":                 "名前.txt",
		strings.Repeat("x", 300): strings.Repeat("x", 120),
		"time: 12:30.txt":        "time 1230.txt",
	}
	for in, want := range cases {
		if got := SafeTransferName(in); got != want {
			t.Fatalf("SafeTransferName(%q) = %q, want %q", in, got, want)
		}
	}
}
