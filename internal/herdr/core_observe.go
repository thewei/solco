package herdr

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"github.com/creack/pty"
)

// The phone's read-only view of a herdr-core terminal (2026-11-14 decision,
// P3): `hc attach --observe`, which never types and never resizes. The core
// paints an observer at the terminal's own grid whatever the observer's size
// is (probed: a 40-column and a 120-column viewer receive the same bytes), so
// like Herdr's observe it is a top-left window onto the Mac's screen; the
// Host tells the phone that grid (CoreTerminalSize) and the phone fits it.
//
// `hc attach` speaks raw VT, not the JSON lines of `herdr terminal session
// observe`; ObserveCoreFrames re-wraps each chunk into the same
// `terminal.frame` lines so the Host's frame pump and the phone's wire stay
// one thing.

// CoreTerminalSize is one core terminal's own grid (terminal.get cols/rows).
func (m *Manager) CoreTerminalSize(session, address string) (cols, rows int, err error) {
	name, ok := coreSessionOf(session)
	if !ok {
		return 0, 0, fmt.Errorf("%w: not a herdr-core instance", ErrCoreUnsupported)
	}
	var t struct {
		Cols int `json:"cols"`
		Rows int `json:"rows"`
	}
	if err := coreCall(CoreSocketPath(name), "terminal.get", map[string]any{"terminal": strings.TrimSpace(address)}, &t); err != nil {
		return 0, 0, err
	}
	return t.Cols, t.Rows, nil
}

// coreFrameLine is the Herdr observe line the Host's pump reads.
type coreFrameLine struct {
	Type   string `json:"type"`
	Bytes  string `json:"bytes,omitempty"`
	Full   bool   `json:"full,omitempty"`
	Seq    uint64 `json:"seq,omitempty"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ObserveCoreFrames attaches an observer to one core terminal and returns its
// output as `terminal.frame` JSON lines (the first one full — an observer's
// stream starts with a reset and a repaint), ending with `terminal.closed`
// when the terminal or the attachment is gone. Closing the reader (or
// cancelling ctx) ends the `hc` child. It never starts a core.
func (m *Manager) ObserveCoreFrames(ctx context.Context, session, address string) (io.ReadCloser, error) {
	name, ok := coreSessionOf(session)
	if !ok {
		return nil, fmt.Errorf("%w: not a herdr-core instance", ErrCoreUnsupported)
	}
	address = strings.TrimSpace(address)
	cols, rows, err := m.CoreTerminalSize(session, address)
	if err != nil {
		return nil, err
	}
	if cols < 1 || rows < 1 {
		return nil, errors.New("herdr-core terminal has no grid")
	}
	hc, err := ResolveHC()
	if err != nil {
		return nil, err
	}
	argv := hcChildArgs(hc, CoreSocketPath(name), "attach", "--observe", address)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	// A pty gives `hc attach` a viewer to draw for; nothing is ever written to it.
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, fmt.Errorf("start hc attach --observe: %w", err)
	}
	pr, pw := io.Pipe()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = ptmx.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		})
	}
	go func() {
		defer stop()
		enc := json.NewEncoder(pw)
		buf := make([]byte, 32<<10)
		var seq uint64
		for {
			n, readErr := ptmx.Read(buf)
			if n > 0 {
				seq++
				line := coreFrameLine{Type: "terminal.frame", Bytes: base64.StdEncoding.EncodeToString(buf[:n]), Full: seq == 1, Seq: seq, Width: cols, Height: rows}
				if err := enc.Encode(line); err != nil {
					_ = cmd.Wait()
					return // the reader went away
				}
			}
			if readErr != nil {
				break
			}
		}
		_ = cmd.Wait()
		if ctx.Err() == nil {
			_ = enc.Encode(coreFrameLine{Type: "terminal.closed", Reason: "terminal_closed"})
		}
		_ = pw.Close()
	}()
	return &coreObserver{PipeReader: pr, stop: stop}, nil
}

type coreObserver struct {
	*io.PipeReader
	stop func()
}

func (o *coreObserver) Close() error {
	o.stop()
	return o.PipeReader.Close()
}

// ListLocalInstances is ListInstances plus a running herdr-core (found by
// dialing its socket, never by starting it): what the phone Host serves. A
// missing Herdr TUI does not hide a running core.
func (m *Manager) ListLocalInstances() ([]Instance, error) {
	instances, err := m.ListInstances()
	core, hasCore := coreInstance()
	if err != nil {
		if hasCore {
			return []Instance{core}, nil
		}
		return nil, err
	}
	if hasCore {
		instances = append(instances, core)
	}
	return instances, nil
}
