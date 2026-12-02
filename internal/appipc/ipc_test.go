package appipc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServerAndClientRoundTrip(t *testing.T) {
	// Keep socket path short for macOS 104-byte sun_path limit.
	dir, err := os.MkdirTemp("/tmp", "solco-ipc-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	sock := filepath.Join(dir, "s.sock")
	srv, err := Listen(sock, func(_ context.Context, req Request) Response {
		switch req.Op {
		case "ping":
			return OKResponse(StatusData{PID: 42, Version: "0.14.0"})
		case "workspace.open":
			return OKResponse(map[string]string{"cwd": req.CWD})
		default:
			return ErrResponse(os.ErrInvalid)
		}
	})
	if err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.Serve(ctx)

	if !Ping(context.Background(), sock) {
		t.Fatal("Ping returned false")
	}
	resp, err := Call(context.Background(), sock, Request{Op: "workspace.open", CWD: "/tmp/demo"})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	if !resp.OK {
		t.Fatalf("unexpected error response: %s", resp.Error)
	}
	var got map[string]string
	if err := json.Unmarshal(resp.Data, &got); err != nil {
		t.Fatal(err)
	}
	if got["cwd"] != "/tmp/demo" {
		t.Fatalf("got cwd %q, want /tmp/demo", got["cwd"])
	}

	cancel()
	time.Sleep(20 * time.Millisecond)
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("expected socket to be removed after shutdown, got %v", err)
	}
}
