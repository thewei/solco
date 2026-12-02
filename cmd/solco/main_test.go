package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/thewei/solco/internal/appipc"
)

func TestCLIStatusAgainstLiveSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "solco-cli-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("SOLCO_DATA_DIR", dir)

	sock := appipc.SocketPath(dir)
	srv, err := appipc.Listen(sock, func(_ context.Context, req appipc.Request) appipc.Response {
		switch req.Op {
		case "status":
			return appipc.OKResponse(appipc.StatusData{
				PID:            1234,
				Version:        "0.14.0",
				ActiveInstance: "default",
				WindowVisible:  true,
				WorkspaceCount: 2,
			})
		case "workspace.open":
			b, _ := json.Marshal(map[string]string{"cwd": req.CWD})
			return appipc.Response{OK: true, Data: b}
		default:
			return appipc.ErrResponse(os.ErrInvalid)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.Serve(ctx)

	if err := run([]string{"status", "--json"}); err != nil {
		t.Fatalf("status --json failed: %v", err)
	}

	targetDir := filepath.Join(dir, "proj")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"open", targetDir}); err != nil {
		t.Fatalf("open failed: %v", err)
	}
}
