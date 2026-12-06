package platform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	SystemCLIDir  = "/usr/local/bin"
	CLIBinaryName = "solco"
)

// CLIStatus describes where the `solco` CLI symlink is installed and whether
// its directory is on PATH.
type CLIStatus struct {
	Installed   bool   `json:"installed"`
	InstallPath string `json:"install_path,omitempty"`
	TargetPath  string `json:"target_path,omitempty"`
	InPath      bool   `json:"in_path"`
	SourcePath  string `json:"source_path,omitempty"`
}

// FindBundledCLI locates the `solco` binary bundled inside Solco.app (or next
// to the running executable).
func FindBundledCLI() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	candidates := []string{
		filepath.Clean(filepath.Join(dir, "..", "Helpers", CLIBinaryName)),
		filepath.Clean(filepath.Join(dir, "..", "Resources", CLIBinaryName)),
		filepath.Join(dir, CLIBinaryName),
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("bundled %s CLI not found near %s", CLIBinaryName, exe)
}

// UserCLIDir returns ~/.local/bin.
func UserCLIDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot resolve user home directory")
	}
	return filepath.Join(home, ".local", "bin"), nil
}

// DirInPath reports whether dir appears in the PATH environment variable.
func DirInPath(dir string) bool {
	return dirInPathEnv(dir, os.Getenv("PATH"))
}

func dirInPathEnv(dir, pathEnv string) bool {
	cleanDir := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(pathEnv) {
		if entry == "" {
			continue
		}
		if filepath.Clean(entry) == cleanDir {
			return true
		}
	}
	return false
}

// InspectCLIStatus checks standard CLI install locations (/usr/local/bin/solco
// and ~/.local/bin/solco) and returns the current status.
func InspectCLIStatus() CLIStatus {
	var st CLIStatus
	if src, err := FindBundledCLI(); err == nil {
		st.SourcePath = src
	}
	var candidates []string
	candidates = append(candidates, filepath.Join(SystemCLIDir, CLIBinaryName))
	if userDir, err := UserCLIDir(); err == nil {
		candidates = append(candidates, filepath.Join(userDir, CLIBinaryName))
	}
	for _, p := range candidates {
		if info, err := os.Lstat(p); err == nil {
			st.Installed = true
			st.InstallPath = p
			if info.Mode()&os.ModeSymlink != 0 {
				if target, err := os.Readlink(p); err == nil {
					st.TargetPath = target
				}
			} else {
				st.TargetPath = p
			}
			st.InPath = DirInPath(filepath.Dir(p))
			return st
		}
	}
	return st
}

// InstallCLI symlinks sourceBin to /usr/local/bin/solco, falling back to
// ~/.local/bin/solco if /usr/local/bin is not writable.
func InstallCLI(sourceBin string) (CLIStatus, error) {
	userDir, err := UserCLIDir()
	if err != nil {
		return CLIStatus{}, err
	}
	return installCLIToDirs(sourceBin, SystemCLIDir, userDir, os.Getenv("PATH"))
}

func installCLIToDirs(sourceBin, primaryDir, fallbackDir, pathEnv string) (CLIStatus, error) {
	if sourceBin == "" {
		return CLIStatus{}, errors.New("empty source CLI binary path")
	}
	absSource, err := filepath.Abs(sourceBin)
	if err != nil {
		return CLIStatus{}, err
	}
	if info, err := os.Stat(absSource); err != nil || info.IsDir() {
		return CLIStatus{}, fmt.Errorf("source CLI binary does not exist: %s", absSource)
	}

	dirs := []string{primaryDir}
	if fallbackDir != "" && filepath.Clean(fallbackDir) != filepath.Clean(primaryDir) {
		dirs = append(dirs, fallbackDir)
	}

	var lastErr error
	for _, dir := range dirs {
		dest := filepath.Join(dir, CLIBinaryName)
		if err := linkBinary(absSource, dest); err != nil {
			lastErr = err
			// A real file in the way is the user's: stop instead of falling
			// back and leaving two different solco commands behind.
			if errors.Is(err, errNotASymlink) {
				return CLIStatus{}, err
			}
			continue
		}
		return CLIStatus{
			Installed:   true,
			InstallPath: dest,
			TargetPath:  absSource,
			InPath:      dirInPathEnv(dir, pathEnv),
			SourcePath:  absSource,
		}, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no install directory available")
	}
	return CLIStatus{}, lastErr
}

var errNotASymlink = errors.New("exists and is not a symlink")

// linkBinary makes dest a symlink to source. An existing symlink is replaced
// (an update moves the app); anything else at dest is the user's and is kept.
func linkBinary(source, dest string) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if info, err := os.Lstat(dest); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("%s %w", dest, errNotASymlink)
		}
		if err := os.Remove(dest); err != nil {
			return err
		}
	}
	return os.Symlink(source, dest)
}

// UninstallCLI removes installed `solco` symlinks from standard locations.
func UninstallCLI() ([]string, error) {
	var removed []string
	var dirs []string
	dirs = append(dirs, SystemCLIDir)
	if userDir, err := UserCLIDir(); err == nil {
		dirs = append(dirs, userDir)
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, CLIBinaryName)
		info, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if err := os.Remove(p); err != nil {
			return removed, err
		}
		removed = append(removed, p)
	}
	return removed, nil
}
