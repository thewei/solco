package herdr

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// herdr-core (`hc`, github.com/herdrdev/herdr-core) is the second runtime
// form (docs/product-decisions.md, 2026-11-14). It owns terminals only; the
// Workspace/Tab/Pane layout is the shared `herdr-app` document (core_doc.go).
// Its wire is JSON-RPC 2.0, one message per line, on a Unix socket; attach is
// the `hc attach` client, never a framed stream of our own.

const (
	coreKeyPrefix = "core/"
	// coreDialTimeout bounds the passive probe: a live core answers a local
	// connect at once, a dead socket file is refused at once.
	coreDialTimeout = 300 * time.Millisecond
	coreCallTimeout = 6 * time.Second
)

// ErrCoreUnsupported marks an operation the herdr-core form has not gained
// yet. It is what a Herdr-only mutation returns for a core instance, so it
// fails loudly instead of reaching the Herdr TUI's session of the same name.
var ErrCoreUnsupported = errors.New("this is not available in a herdr-core instance yet")

// ErrCoreNotRunning is returned when the core's socket does not accept a
// connection. Solco never starts a core: `hc server status`, `hc ls` and
// `hc run` all do, so a probe that must not start one dials the socket.
var ErrCoreNotRunning = errors.New("herdr-core is not running")

// CoreInstanceKey is the instance key of one herdr-core session.
func CoreInstanceKey(session string) string {
	return coreKeyPrefix + normalizeSession(session)
}

func coreSessionOf(key string) (string, bool) {
	name, ok := strings.CutPrefix(strings.TrimSpace(key), coreKeyPrefix)
	if !ok || strings.TrimSpace(name) == "" {
		return "", false
	}
	return normalizeSession(name), true
}

// CoreSocketPath is the core's client socket for a session: HC_SOCKET, else
// $XDG_RUNTIME_DIR/herdr-core/<session>.sock, else /run/user/<uid>/…, else the
// session's state directory (docs/security.md "State and endpoints").
func CoreSocketPath(session string) string {
	if path := strings.TrimSpace(os.Getenv("HC_SOCKET")); path != "" {
		return path
	}
	session = normalizeSession(session)
	name := session + ".sock"
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, "herdr-core", name)
	}
	if run := fmt.Sprintf("/run/user/%d", os.Getuid()); isDir(run) {
		return filepath.Join(run, "herdr-core", name)
	}
	state := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if state == "" {
		home, _ := os.UserHomeDir()
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "herdr-core", session, name)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// CoreRunning reports whether the session's core accepts a connection.
func CoreRunning(session string) bool {
	conn, err := net.DialTimeout("unix", CoreSocketPath(session), coreDialTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ResolveHC finds the `hc` CLI the way a GUI-launched app must: an explicit
// HC_BIN_PATH, PATH, then the installer's own directory.
func ResolveHC() (string, error) {
	if path := strings.TrimSpace(os.Getenv("HC_BIN_PATH")); path != "" {
		return path, nil
	}
	if path, err := exec.LookPath("hc"); err == nil {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, name := range []string{"hc", "herdr-core"} {
			path := filepath.Join(home, ".local", "bin", name)
			if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return path, nil
			}
		}
	}
	return "", errors.New("the hc command (herdr-core) was not found")
}

// coreInstance is the switcher entry for a running core, or false when none
// answers. A core that is installed but not running is not listed: starting
// one is the user's act (the Herdr app or `hc` does it).
func coreInstance() (Instance, bool) {
	if !CoreRunning(defaultSession) {
		return Instance{}, false
	}
	return Instance{
		Name:        CoreInstanceKey(defaultSession),
		DisplayName: "This Mac · herdr-core",
		Running:     true,
		Kind:        InstanceKindCore,
	}, true
}

// InstanceKindCore marks a herdr-core instance; the zero value is a Herdr TUI
// session or a saved machine.
const InstanceKindCore = "core"

type coreRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Kind string `json:"kind"`
		Hint string `json:"hint"`
	} `json:"data"`
}

func (e *coreRPCError) Error() string {
	if e.Data.Kind != "" {
		return fmt.Sprintf("herdr-core %s: %s", e.Data.Kind, e.Message)
	}
	return "herdr-core: " + e.Message
}

type coreEnvelope struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *coreRPCError   `json:"error,omitempty"`
}

func coreDial(socket string) (net.Conn, error) {
	conn, err := net.DialTimeout("unix", socket, coreDialTimeout)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCoreNotRunning, err)
	}
	return conn, nil
}

func coreWrite(conn net.Conn, id int, method string, params any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	_, err = conn.Write(append(body, '\n'))
	return err
}

// coreReadReply reads lines until the reply to id arrives, skipping the
// notifications (heartbeats, events) a subscribed connection interleaves.
func coreReadReply(reader *bufio.Reader, id int) (json.RawMessage, error) {
	want := fmt.Sprint(id)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		var env coreEnvelope
		if err := json.Unmarshal(bytes.TrimSpace(line), &env); err != nil {
			continue
		}
		if env.Method != "" || string(bytes.TrimSpace(env.ID)) != want {
			continue
		}
		if env.Error != nil {
			return nil, env.Error
		}
		return env.Result, nil
	}
}

// coreCall is one request on a fresh connection (plain mode needs no hello).
func coreCall(socket, method string, params any, out any) error {
	return coreCallFor(socket, method, params, out, coreCallTimeout)
}

// coreAfterWrite marks a failure after the request was written: the core may
// well have acted on it. coreCallMutating turns it into DeliveryUncertainError.
type coreAfterWrite struct{ err error }

func (e *coreAfterWrite) Error() string { return e.err.Error() }
func (e *coreAfterWrite) Unwrap() error { return e.err }

// coreCallMutating is coreCall for a call that changes something: a reply that
// never arrived is uncertain, not failed — the caller reconciles, never repeats.
func coreCallMutating(socket, method string, params any, out any, timeout time.Duration) error {
	err := coreCallFor(socket, method, params, out, timeout)
	var after *coreAfterWrite
	if errors.As(err, &after) {
		return &DeliveryUncertainError{Cause: err}
	}
	return err
}

func coreCallFor(socket, method string, params any, out any, timeout time.Duration) error {
	conn, err := coreDial(socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if params == nil {
		params = map[string]any{}
	}
	if err := coreWrite(conn, 1, method, params); err != nil {
		return fmt.Errorf("write herdr-core %s: %w", method, err)
	}
	result, err := coreReadReply(bufio.NewReader(conn), 1)
	if err != nil {
		var rpc *coreRPCError
		if errors.As(err, &rpc) {
			return err
		}
		return &coreAfterWrite{fmt.Errorf("read herdr-core %s: %w", method, err)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(result, out); err != nil {
		return &coreAfterWrite{fmt.Errorf("decode herdr-core %s: %w", method, err)}
	}
	return nil
}

// coreSubscribe follows `events.subscribe`. Like the Herdr stream, the events
// are reconciliation triggers: a consumer refreshes the projection on any of
// them, and a `missed` notification means "read everything again".
func coreSubscribe(socket string) (*EventStream, error) {
	conn, err := coreDial(socket)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if err := coreWrite(conn, 1, "events.subscribe", map[string]any{}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write herdr-core events.subscribe: %w", err)
	}
	reader := bufio.NewReader(conn)
	if _, err := coreReadReply(reader, 1); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("herdr-core events.subscribe: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	stream := &EventStream{conn: conn, events: make(chan RuntimeEvent, 64), done: make(chan struct{})}
	go stream.readCore(reader)
	return stream, nil
}

func (s *EventStream) readCore(reader *bufio.Reader) {
	defer close(s.done)
	defer close(s.events)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		var env coreEnvelope
		if err := json.Unmarshal(bytes.TrimSpace(line), &env); err != nil || env.Method == "" || env.Method == "heartbeat" {
			continue
		}
		name := "core." + env.Method
		var typed struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(env.Params, &typed) == nil && typed.Type != "" {
			name += "." + typed.Type
		}
		select {
		case s.events <- RuntimeEvent{Event: name, Data: env.Params}:
		default:
			// One later projection read reconciles; never back up the socket.
		}
	}
}

// solcoSocketPath is the in-app hook socket a terminal's agent reports to.
func solcoSocketPath() string {
	if sock := strings.TrimSpace(os.Getenv("SOLCO_SOCKET_PATH")); sock != "" {
		return sock
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".solco", "run", "agent-status.sock")
	}
	return ""
}

// hcChildArgs is the environment wrapper of a herdr-core terminal child: the
// same nested-TUI scrub and Solco hook socket as herdrChildArgs, with the
// core's socket pinned so the child reaches the core the projection came from.
func hcChildArgs(hc, socket string, tail ...string) []string {
	args := []string{"/usr/bin/env"}
	for _, key := range nestedTUIEnvKeys {
		args = append(args, "-u", key)
	}
	if solcoSock := solcoSocketPath(); solcoSock != "" {
		args = append(args, "SOLCO_SOCKET_PATH="+solcoSock)
	}
	args = append(args, "HC_SOCKET="+socket, hc)
	return append(args, tail...)
}

// coreAttachHistoryLines asks `hc attach` to replay recent scrollback lines
// on attach (hc defaults to 0), so switching tabs or reattaching preserves
// scrollable terminal history just like a native terminal.
const coreAttachHistoryLines = "5000"

// coreAttachCommand renders one core terminal in the caller's own grid:
// an ordinary `hc attach` (the core has no takeover; the last active viewer
// sets the size, so only visible Panes are ever attached).
func coreAttachCommand(session, address string) ([]string, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return nil, errors.New("herdr-core terminal address is empty")
	}
	hc, err := ResolveHC()
	if err != nil {
		return nil, err
	}
	return hcChildArgs(hc, CoreSocketPath(session), "attach", "--history", coreAttachHistoryLines, address), nil
}
