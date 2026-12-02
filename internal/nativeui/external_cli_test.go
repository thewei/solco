package nativeui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/thewei/solco/internal/appipc"
	"github.com/thewei/solco/internal/herdr"
)

func TestClassifyOpenPath(t *testing.T) {
	dir := t.TempDir()
	cwd, cmd, err := classifyOpenPath(dir)
	if err != nil {
		t.Fatalf("directory classify failed: %v", err)
	}
	if cwd != dir || cmd != "" {
		t.Fatalf("got (%q, %q), want (%q, \"\")", cwd, cmd, dir)
	}

	sh := filepath.Join(dir, "run me.sh")
	if err := os.WriteFile(sh, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd, cmd, err = classifyOpenPath(sh)
	if err != nil {
		t.Fatalf("script classify failed: %v", err)
	}
	if cwd != dir || cmd != "'"+sh+"'" {
		t.Fatalf("got (%q, %q), want (%q, %q)", cwd, cmd, dir, "'"+sh+"'")
	}

	commandFile := filepath.Join(dir, "launch.command")
	if err := os.WriteFile(commandFile, []byte("echo ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd, cmd, err = classifyOpenPath(commandFile)
	if err != nil {
		t.Fatalf(".command classify failed: %v", err)
	}
	if cwd != dir || cmd != "'"+commandFile+"'" {
		t.Fatalf("got (%q, %q)", cwd, cmd)
	}

	txt := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txt, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd, cmd, err = classifyOpenPath(txt)
	if err != nil {
		t.Fatalf("plain file classify failed: %v", err)
	}
	if cwd != dir || cmd != "" {
		t.Fatalf("plain file got (%q, %q), want (%q, \"\")", cwd, cmd, dir)
	}
}

func TestHandleIPCHeadlessQueries(t *testing.T) {
	s := NewShell()
	s.runtime = nil
	s.clearLocalSelection()
	s.activeInstance = "default"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{
			{ID: "w1", Label: "solco", CWD: "/tmp/solco"},
		},
		Tabs: []herdr.Tab{
			{ID: "t1", ProjectID: "w1", Label: "main"},
		},
		Panes: []herdr.Pane{
			{ID: "p1", TabID: "t1", Label: "zsh"},
		},
	}
	s.selectedProjectID = "w1"
	s.selectedTabID = "t1"
	s.selectedPaneID = "p1"

	resp := s.HandleIPC(context.Background(), appipc.Request{Op: "status"}, "0.14.0")
	if !resp.OK {
		t.Fatalf("status failed: %s", resp.Error)
	}
	var st appipc.StatusData
	if err := json.Unmarshal(resp.Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.WorkspaceCount != 1 || st.SelectedProjectID != "w1" || st.Version != "0.14.0" {
		t.Fatalf("unexpected status: %+v", st)
	}

	resp = s.HandleIPC(context.Background(), appipc.Request{Op: "workspace.list"}, "0.14.0")
	if !resp.OK {
		t.Fatalf("workspace.list failed: %s", resp.Error)
	}
	var workspaces []appipc.WorkspaceInfo
	if err := json.Unmarshal(resp.Data, &workspaces); err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || workspaces[0].CWD != "/tmp/solco" || !workspaces[0].Selected {
		t.Fatalf("unexpected workspaces: %+v", workspaces)
	}

	resp = s.HandleIPC(context.Background(), appipc.Request{Op: "workspace.open", CWD: "relative/path"}, "0.14.0")
	if resp.OK {
		t.Fatal("expected relative cwd to be rejected")
	}
}
