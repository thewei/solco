package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/thewei/solco/internal/herdr"
)

// TestWorkspaceIDForPathSkipsOrphansAndResolvesSymlinks pins two Continue bugs:
// (1) herdr-core's synthetic "terminals" gathering carries a terminal's cwd,
// which must never match as a target workspace (ErrCoreUnplaced on tab.create);
// (2) symlinked project paths match the existing workspace instead of creating
// a duplicate.
func TestWorkspaceIDForPathSkipsOrphansAndResolvesSymlinks(t *testing.T) {
	shortRoot, err := os.MkdirTemp("/tmp", "solco-ws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(shortRoot) })

	realDir := filepath.Join(shortRoot, "real-repo")
	linkDir := filepath.Join(shortRoot, "link-repo")
	orphanDir := filepath.Join(shortRoot, "orphan-repo")
	for _, d := range []string{realDir, orphanDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	resolvedReal, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}

	sock := filepath.Join(shortRoot, "hc.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Setenv("HC_SOCKET", sock)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     any    `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(line, &req) != nil {
					return
				}
				var result any
				switch req.Method {
				case "terminal.list":
					result = map[string]any{
						"terminals": []map[string]any{
							{"address": "t1", "state": "live", "cwd": orphanDir},
							{"address": "t2", "state": "live", "cwd": resolvedReal, "labels": map[string]string{"herdr.space": "sp1", "herdr.tab": "tb1"}},
						},
					}
				case "doc.get":
					result = map[string]any{
						"version": 1,
						"value": map[string]any{
							"spaces": []map[string]any{{
								"id": "sp1", "name": "real-repo", "folder": resolvedReal,
								"tabs": []map[string]any{{
									"id": "tb1", "name": "main",
									"root": map[string]any{"id": "tb1", "type": "row", "children": []any{map[string]any{"id": "p1", "type": "block", "content": map[string]any{"terminal": "t2"}}}},
								}},
							}},
						},
					}
				}
				resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
				_, _ = c.Write(append(resp, '\n'))
			}(conn)
		}
	}()

	svc := NewLaunchService(herdr.NewManager())
	rt := svc.RuntimeFor("core/default")

	got, err := rt.WorkspaceIDForPath(context.Background(), linkDir)
	if err != nil {
		t.Fatal(err)
	}
	if got != "sp1" {
		t.Fatalf("symlink WorkspaceIDForPath = %q, want sp1", got)
	}

	gotOrphan, err := rt.WorkspaceIDForPath(context.Background(), orphanDir)
	if err != nil {
		t.Fatal(err)
	}
	if gotOrphan != "" {
		t.Fatalf("orphan WorkspaceIDForPath = %q, want empty (must skip terminals)", gotOrphan)
	}
}
