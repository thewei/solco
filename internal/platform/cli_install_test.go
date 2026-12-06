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

// A real file already named solco in an install directory is the user's: the
// install refuses, leaves it untouched, and does not fall back to leave a
// second, different solco behind.
func TestInstallCLINeverOverwritesARealFile(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "tool")
	if err := os.WriteFile(src, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	primary, fallback := filepath.Join(tmp, "bin"), filepath.Join(tmp, "local-bin")
	if err := os.MkdirAll(primary, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(primary, CLIBinaryName)
	if err := os.WriteFile(real, []byte("mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := installCLIToDirs(src, primary, fallback, ""); err == nil {
		t.Fatal("expected a refusal, got nil")
	}
	if b, _ := os.ReadFile(real); string(b) != "mine" {
		t.Errorf("the user's file was overwritten: %q", b)
	}
	if _, err := os.Lstat(filepath.Join(fallback, CLIBinaryName)); err == nil {
		t.Error("fell back and linked a second solco after refusing a real file")
	}
	// Paired positive: an old symlink in the same place is replaced.
	if err := os.Remove(real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/old/Solco.app/solco", real); err != nil {
		t.Fatal(err)
	}
	if _, err := installCLIToDirs(src, primary, fallback, ""); err != nil {
		t.Fatalf("replacing an old link failed: %v", err)
	}
	if got, _ := os.Readlink(real); got != src {
		t.Errorf("link points to %q, want %q", got, src)
	}
}
