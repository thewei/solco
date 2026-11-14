package herdr

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Input into a herdr-core terminal from outside its attachment (2026-11-14
// decision, P2b). The core has no raw-byte write, only two typed deliveries:
// `terminal.send` (a paste, then Enter) and `terminal.keys` (named keys encoded
// for the program's keyboard modes). Both wait for a person's unfinished draft
// or ~3 s of quiet after their last key, so a click on Run or Stop never lands
// in the middle of a line being typed. What cannot be said with those two —
// a partial line, an escape sequence, a mouse report — is refused rather than
// approximated; a mouse event reaches a core terminal through its attachment
// instead (the view passes it on unrouted, see nativeui/terminal.go).

// coreStopText is the ETX byte the Stop button writes.
const coreStopText = "\x03"

// coreSendText maps what Solco writes into a Pane onto the core's deliveries:
// a lone ETX is Ctrl+C, a text ending in a line break is one pasted line that
// is submitted; anything else is ErrCoreUnsupported.
func (m *Manager) coreSendText(session, address, text string) error {
	name, _ := coreSessionOf(session)
	socket := CoreSocketPath(name)
	switch {
	case text == coreStopText:
		return coreCall(socket, "terminal.keys", map[string]any{
			"terminal": address,
			"keys":     []string{"ctrl+c"},
		}, nil)
	case strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\r"):
		line := strings.TrimRight(text, "\r\n")
		if line == "" || strings.ContainsRune(line, '\x1b') {
			return fmt.Errorf("%w: only a plain line of text can be sent", ErrCoreUnsupported)
		}
		return coreCall(socket, "terminal.send", map[string]any{
			"terminal": address,
			"text":     line,
		}, nil)
	}
	return fmt.Errorf("%w: raw input", ErrCoreUnsupported)
}

// coreShellReady is the core's reading of ShellReady: the terminal is live, its
// own program is the foreground process (a shell at its prompt lists itself),
// and that program has not reported a status of its own (an Agent is not a
// shell, whatever its process says).
func (m *Manager) coreShellReady(ctx context.Context, session, address string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	name, _ := coreSessionOf(session)
	var t struct {
		State      string `json:"state"`
		PID        *int   `json:"pid"`
		Status     any    `json:"status"`
		Foreground *struct {
			PID int `json:"pid"`
		} `json:"foreground"`
	}
	if err := coreCall(CoreSocketPath(name), "terminal.get", map[string]any{"terminal": address}, &t); err != nil {
		return false, err
	}
	if t.State != "live" || t.PID == nil || t.Foreground == nil || t.Status != nil {
		return false, nil
	}
	return t.Foreground.PID == *t.PID, nil
}

// corePaneProcessInfo answers PaneProcessInfo for a core terminal: the core
// reports the foreground group's leader (`terminal.get`), the rest of the group
// — `npm` holds no port, the `node` under it does — comes from one `ps` of this
// machine. A finished terminal has no foreground and reads as unmeasured.
func (m *Manager) corePaneProcessInfo(session, address string) (*PaneProcessInfo, error) {
	name, _ := coreSessionOf(session)
	var t struct {
		PID        *int `json:"pid"`
		Foreground *struct {
			PID  int      `json:"pid"`
			Name string   `json:"name"`
			Argv []string `json:"argv"`
			CWD  string   `json:"cwd"`
		} `json:"foreground"`
	}
	if err := coreCall(CoreSocketPath(name), "terminal.get", map[string]any{"terminal": address}, &t); err != nil {
		return nil, err
	}
	info := &PaneProcessInfo{PaneID: address}
	if t.PID == nil || t.Foreground == nil {
		return info, nil
	}
	info.ShellPID = *t.PID
	info.ForegroundPGID = t.Foreground.PID
	leader := PaneProcessInfoProcess{
		PID: t.Foreground.PID, Name: t.Foreground.Name, CWD: t.Foreground.CWD,
		Argv: t.Foreground.Argv, Cmdline: strings.Join(t.Foreground.Argv, " "),
	}
	if len(leader.Argv) > 0 {
		leader.Argv0 = leader.Argv[0]
	}
	info.ForegroundProcesses = append(info.ForegroundProcesses, leader)
	for _, p := range processGroupMembers(t.Foreground.PID) {
		if p.PID != leader.PID {
			info.ForegroundProcesses = append(info.ForegroundProcesses, p)
		}
	}
	return info, nil
}

// processGroupMembers lists the processes of one group on this machine.
func processGroupMembers(pgid int) []PaneProcessInfoProcess {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,pgid=,command=").Output()
	if err != nil {
		return nil
	}
	var members []PaneProcessInfoProcess
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		group, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || group != pgid {
			continue
		}
		argv := fields[2:]
		members = append(members, PaneProcessInfoProcess{
			PID: pid, Name: filepath.Base(argv[0]), Argv0: argv[0], Argv: argv, Cmdline: strings.Join(argv, " "),
		})
	}
	return members
}
