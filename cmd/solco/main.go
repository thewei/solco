// Command solco is the command-line interface for Solco.app.
//
//	solco [open] [path] [-t|--new-tab] [-c|--cmd CMD] [--no-focus]
//	solco window show|hide|focus
//	solco workspace list|open|close
//	solco tab list|new|close|select
//	solco status [--json]
//	solco hostd [args...]
//	solco cli install|uninstall|status
//	solco system default-terminal [status|set]
//	solco version
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/thewei/solco/internal/appipc"
	"github.com/thewei/solco/internal/platform"
)

// version is stamped at build time (-ldflags "-X main.version=...").
var version = "dev"

func defaultDataDir() string {
	if v := os.Getenv("SOLCO_DATA_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "Solco")
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "solco:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return cmdOpen([]string{"."})
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "-h", "--help", "help":
		printUsage()
		return nil
	case "version", "--version", "-v":
		fmt.Printf("solco %s\n", version)
		return nil
	case "open":
		return cmdOpen(rest)
	case "window":
		return cmdWindow(rest)
	case "workspace", "ws":
		return cmdWorkspace(rest)
	case "tab":
		return cmdTab(rest)
	case "status":
		return cmdStatus(rest)
	case "hostd":
		return cmdHostd(rest)
	case "cli":
		return cmdCLI(rest)
	case "system":
		return cmdSystem(rest)
	default:
		// Treat `solco <path>` or `solco -t <path>` as `solco open ...`
		return cmdOpen(args)
	}
}

func printUsage() {
	fmt.Print(`solco — CLI for Solco.app

Usage:
  solco [open] [path] [-t|--new-tab] [-c|--cmd CMD] [--no-focus]
  solco window <show|hide|focus>
  solco workspace <list|open|close> [args]
  solco tab <list|new|close|select> [args]
  solco status [--json]
  solco hostd [args...]
  solco cli <install|uninstall|status>
  solco system default-terminal [status|set]
  solco version
`)
}

func cmdOpen(args []string) error {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	newTab := fs.Bool("t", false, "open a new terminal tab")
	newTabLong := fs.Bool("new-tab", false, "open a new terminal tab")
	cmdStr := fs.String("c", "", "command to run in the terminal")
	cmdLong := fs.String("cmd", "", "command to run in the terminal")
	noFocus := fs.Bool("no-focus", false, "do not bring Solco.app to the front")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := "."
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	command := *cmdStr
	if *cmdLong != "" {
		command = *cmdLong
	}
	focus := !*noFocus
	tab := *newTab || *newTabLong

	var req appipc.Request
	if info.IsDir() {
		req = appipc.Request{
			Op:      "workspace.open",
			CWD:     abs,
			NewTab:  tab,
			Command: command,
			Focus:   focus,
		}
	} else {
		req = appipc.Request{
			Op:      "file.open",
			Path:    abs,
			NewTab:  tab,
			Command: command,
			Focus:   focus,
		}
	}
	_, err = callEnsuringApp(req)
	return err
}

func cmdWindow(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: solco window <show|hide|focus>")
	}
	var op string
	switch args[0] {
	case "show":
		op = "window.show"
	case "hide":
		op = "window.hide"
	case "focus":
		op = "window.focus"
	default:
		return fmt.Errorf("unknown window subcommand %q", args[0])
	}
	_, err := callEnsuringApp(appipc.Request{Op: op})
	return err
}

func cmdWorkspace(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: solco workspace <list|open|close>")
	}
	switch args[0] {
	case "list", "ls":
		fs := flag.NewFlagSet("workspace list", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		resp, err := callEnsuringApp(appipc.Request{Op: "workspace.list"})
		if err != nil {
			return err
		}
		if *asJSON {
			fmt.Println(string(resp.Data))
			return nil
		}
		var list []appipc.WorkspaceInfo
		if err := json.Unmarshal(resp.Data, &list); err != nil {
			return err
		}
		for _, w := range list {
			mark := " "
			if w.Selected {
				mark = "*"
			}
			fmt.Printf("%s %-16s %-20s (%d tabs) %s\n", mark, w.ID, w.Name, w.TabCount, w.CWD)
		}
		return nil

	case "open":
		return cmdOpen(args[1:])

	case "close":
		target := ""
		if len(args) > 1 {
			target = args[1]
			if !strings.HasPrefix(target, "w") {
				if abs, err := filepath.Abs(target); err == nil {
					target = abs
				}
			}
		}
		_, err := callEnsuringApp(appipc.Request{Op: "workspace.close", Workspace: target})
		return err

	default:
		return fmt.Errorf("unknown workspace subcommand %q", args[0])
	}
}

func cmdTab(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: solco tab <list|new|close|select>")
	}
	switch args[0] {
	case "list", "ls":
		fs := flag.NewFlagSet("tab list", flag.ContinueOnError)
		ws := fs.String("workspace", "", "workspace ID")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		resp, err := callEnsuringApp(appipc.Request{Op: "tab.list", Workspace: *ws})
		if err != nil {
			return err
		}
		if *asJSON {
			fmt.Println(string(resp.Data))
			return nil
		}
		var tabs []appipc.TabInfo
		if err := json.Unmarshal(resp.Data, &tabs); err != nil {
			return err
		}
		for _, t := range tabs {
			mark := " "
			if t.Selected {
				mark = "*"
			}
			fmt.Printf("%s %-16s %s (%d panes)\n", mark, t.ID, t.Title, t.PaneCount)
		}
		return nil

	case "new":
		fs := flag.NewFlagSet("tab new", flag.ContinueOnError)
		ws := fs.String("workspace", "", "workspace ID")
		cmdStr := fs.String("cmd", "", "command to run")
		noFocus := fs.Bool("no-focus", false, "do not focus window")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		_, err := callEnsuringApp(appipc.Request{
			Op:        "tab.new",
			Workspace: *ws,
			Command:   *cmdStr,
			Focus:     !*noFocus,
		})
		return err

	case "select":
		if len(args) < 2 {
			return errors.New("usage: solco tab select <tab-id>")
		}
		_, err := callEnsuringApp(appipc.Request{Op: "tab.select", Tab: args[1], Focus: true})
		return err

	case "close":
		tabID := ""
		if len(args) > 1 {
			tabID = args[1]
		}
		_, err := callEnsuringApp(appipc.Request{Op: "tab.close", Tab: tabID})
		return err

	default:
		return fmt.Errorf("unknown tab subcommand %q", args[0])
	}
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sock := appipc.SocketPath(defaultDataDir())
	resp, err := appipc.Call(context.Background(), sock, appipc.Request{Op: "status"})
	if err != nil {
		if *asJSON {
			b, _ := json.Marshal(map[string]any{"running": false, "socket": sock, "error": err.Error()})
			fmt.Println(string(b))
			return nil
		}
		fmt.Printf("Solco.app: not running (socket %s)\n", sock)
		return nil
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if *asJSON {
		fmt.Println(string(resp.Data))
		return nil
	}
	var st appipc.StatusData
	if err := json.Unmarshal(resp.Data, &st); err != nil {
		return err
	}
	fmt.Printf("Solco.app: running (pid %d, version %s)\n", st.PID, st.Version)
	fmt.Printf("Instance:  %s\n", st.ActiveInstance)
	fmt.Printf("Window:    visible=%v, workspaces=%d\n", st.WindowVisible, st.WorkspaceCount)
	return nil
}

func cmdHostd(args []string) error {
	bin, err := findSiblingBinary("solco-hostd")
	if err != nil {
		return err
	}
	c := exec.Command(bin, args...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

func cmdCLI(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: solco cli <install|uninstall|status>")
	}
	switch args[0] {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		st, err := platform.InstallCLI(exe)
		if err != nil {
			return err
		}
		fmt.Printf("Installed solco CLI: %s -> %s\n", st.InstallPath, st.TargetPath)
		if st.InPath {
			fmt.Printf("PATH check: %s is already in PATH.\n", filepath.Dir(st.InstallPath))
		} else {
			dir := filepath.Dir(st.InstallPath)
			fmt.Printf("PATH check: %s is NOT in PATH.\nAdd it to your shell profile (~/.zshrc):\n  export PATH=\"%s:$PATH\"\n", dir, dir)
		}
		return nil

	case "uninstall":
		removed, err := platform.UninstallCLI()
		if err != nil {
			return err
		}
		if len(removed) == 0 {
			fmt.Println("No solco CLI symlinks found.")
			return nil
		}
		for _, p := range removed {
			fmt.Printf("Removed %s\n", p)
		}
		return nil

	case "status":
		st := platform.InspectCLIStatus()
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
		return nil

	default:
		return fmt.Errorf("unknown cli subcommand %q", args[0])
	}
}

func cmdSystem(args []string) error {
	if len(args) == 0 || args[0] != "default-terminal" {
		return errors.New("usage: solco system default-terminal [status|set]")
	}
	action := "status"
	if len(args) > 1 {
		action = args[1]
	}
	var op string
	switch action {
	case "status":
		op = "system.default_terminal.status"
	case "set":
		op = "system.default_terminal.set"
	default:
		return fmt.Errorf("unknown default-terminal action %q", action)
	}
	resp, err := callEnsuringApp(appipc.Request{Op: op})
	if err != nil {
		return err
	}
	var data appipc.DefaultTerminalData
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return err
	}
	if action == "set" {
		fmt.Printf("Set %s as default terminal handler for shell scripts (.command, .sh).\n", data.BundleID)
	} else {
		fmt.Printf("Default terminal (%s): %v\n", data.BundleID, data.IsDefault)
	}
	for uti, handler := range data.Handlers {
		fmt.Printf("  %s -> %s\n", uti, handler)
	}
	return nil
}

func callEnsuringApp(req appipc.Request) (appipc.Response, error) {
	sock := appipc.SocketPath(defaultDataDir())
	resp, err := appipc.Call(context.Background(), sock, req)
	if err == nil {
		if !resp.OK {
			return resp, errors.New(resp.Error)
		}
		return resp, nil
	}
	if err := launchSolcoApp(); err != nil {
		return appipc.Response{}, fmt.Errorf("Solco.app is not running and could not be launched: %w", err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if appipc.Ping(context.Background(), sock) {
			resp, err = appipc.Call(context.Background(), sock, req)
			if err != nil {
				return resp, err
			}
			if !resp.OK {
				return resp, errors.New(resp.Error)
			}
			return resp, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return appipc.Response{}, fmt.Errorf("timed out waiting for Solco.app IPC socket (%s)", sock)
}

func launchSolcoApp() error {
	if runtime.GOOS != "darwin" {
		return errors.New("auto-launch is only supported on macOS")
	}
	if appBundle := findEnclosingAppBundle(); appBundle != "" {
		return exec.Command("open", "-a", appBundle).Run()
	}
	if err := exec.Command("open", "-b", platform.SolcoBundleID).Run(); err == nil {
		return nil
	}
	return exec.Command("open", "-a", "Solco").Run()
}

func findEnclosingAppBundle() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	for i := 0; i < 4; i++ {
		if strings.HasSuffix(dir, ".app") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func findSiblingBinary(name string) (string, error) {
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		dir := filepath.Dir(exe)
		for _, cand := range []string{
			filepath.Join(dir, name),
			filepath.Clean(filepath.Join(dir, "..", "Helpers", name)),
			filepath.Clean(filepath.Join(dir, "..", "Resources", name)),
		} {
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand, nil
			}
		}
	}
	return exec.LookPath(name)
}
