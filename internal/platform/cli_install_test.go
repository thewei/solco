package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstallCLIFallsBackWhenPrimaryNotWritable(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "solco")
	if err := os.WriteFile(src, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	primary := filepath.Join(tmp, "ro-bin")
	if err := os.MkdirAll(primary, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(primary, 0o755)

	fallback := filepath.Join(tmp, "home-local-bin")
	st, err := installCLIToDirs(src, primary, fallback, fallback+string(filepath.ListSeparator)+"/usr/bin")
	if err != nil {
		t.Fatalf("installCLIToDirs failed: %v", err)
	}
	if !st.Installed {
		t.Fatal("expected Installed=true")
	}
	wantDest := filepath.Join(fallback, CLIBinaryName)
	if st.InstallPath != wantDest {
		t.Fatalf("got InstallPath %q, want %q", st.InstallPath, wantDest)
	}
	if !st.InPath {
		t.Fatal("expected InPath=true")
	}
	target, err := os.Readlink(wantDest)
	if err != nil {
		t.Fatalf("Readlink failed: %v", err)
	}
	if target != src {
		t.Fatalf("symlink target %q, want %q", target, src)
	}
}

func TestInstallCLIDetectsMissingPath(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "solco")
	if err := os.WriteFile(src, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	primary := filepath.Join(tmp, "bin")
	st, err := installCLIToDirs(src, primary, "", "/usr/bin:/bin")
	if err != nil {
		t.Fatalf("installCLIToDirs failed: %v", err)
	}
	if st.InPath {
		t.Fatal("expected InPath=false when install dir is not in PATH")
	}
}
