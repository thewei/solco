// Package appipc provides a user-scoped Unix domain socket control plane
// between the `solco` CLI and the running Solco.app desktop process.
package appipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	SocketFileName = "solco-ipc.sock"
	maxLineBytes   = 64 * 1024
)

// Request is a single CLI-to-app command over the local IPC socket.
type Request struct {
	Op        string `json:"op"`
	CWD       string `json:"cwd,omitempty"`
	Path      string `json:"path,omitempty"`
	Command   string `json:"command,omitempty"`
	NewTab    bool   `json:"new_tab,omitempty"`
	Focus     bool   `json:"focus,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Session   string `json:"session,omitempty"`
}

// Response is the app's reply to a Request.
type Response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// StatusData is returned by the "status" op.
type StatusData struct {
	PID               int    `json:"pid"`
	Version           string `json:"version"`
	ActiveInstance    string `json:"active_instance"`
	WindowVisible     bool   `json:"window_visible"`
	WorkspaceCount    int    `json:"workspace_count"`
	SelectedProjectID string `json:"selected_project_id,omitempty"`
	SelectedTabID     string `json:"selected_tab_id,omitempty"`
	SelectedPaneID    string `json:"selected_pane_id,omitempty"`
}

// WorkspaceInfo describes one workspace returned by "workspace.list".
type WorkspaceInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	CWD      string `json:"cwd,omitempty"`
	TabCount int    `json:"tab_count"`
	Selected bool   `json:"selected"`
}

// TabInfo describes one tab returned by "tab.list".
type TabInfo struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Project   string `json:"project_id"`
	PaneCount int    `json:"pane_count"`
	Selected  bool   `json:"selected"`
}

// DefaultTerminalData is returned by "system.default_terminal.*".
type DefaultTerminalData struct {
	BundleID  string            `json:"bundle_id"`
	IsDefault bool              `json:"is_default"`
	Handlers  map[string]string `json:"handlers,omitempty"`
}

// Handler handles one incoming IPC request.
type Handler func(ctx context.Context, req Request) Response

// SocketPath returns the IPC socket path inside userDataDir.
func SocketPath(userDataDir string) string {
	return filepath.Join(userDataDir, SocketFileName)
}

// OKResponse builds a success Response marshaling data if non-nil.
func OKResponse(data any) Response {
	if data == nil {
		return Response{OK: true}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return ErrResponse(err)
	}
	return Response{OK: true, Data: raw}
}

// ErrResponse builds an error Response.
func ErrResponse(err error) Response {
	if err == nil {
		return Response{OK: true}
	}
	return Response{OK: false, Error: err.Error()}
}

// Server listens on a Unix domain socket and dispatches requests to Handler.
type Server struct {
	sockPath string
	ln       net.Listener
	handler  Handler
	wg       sync.WaitGroup
}

// Listen starts the IPC server on sockPath with 0600 permissions.
// If an existing stale socket cannot be dialed, it is removed first.
func Listen(sockPath string, handler Handler) (*Server, error) {
	if sockPath == "" {
		return nil, errors.New("appipc: empty socket path")
	}
	if handler == nil {
		return nil, errors.New("appipc: nil handler")
	}
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, fmt.Errorf("appipc: create socket dir: %w", err)
	}
	if _, err := os.Lstat(sockPath); err == nil {
		conn, dialErr := net.DialTimeout("unix", sockPath, 250*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			return nil, fmt.Errorf("appipc: socket %s is already active", sockPath)
		}
		_ = os.Remove(sockPath)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("appipc: listen %s: %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o600)
	s := &Server{sockPath: sockPath, ln: ln, handler: handler}
	return s, nil
}

// Serve accepts connections until ctx is canceled or Close is called.
func (s *Server) Serve(ctx context.Context) {
	go func() {
		<-ctx.Done()
		_ = s.Close()
	}()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleConn(ctx, c)
		}(conn)
	}
}

// Close stops accepting new connections, waits for active handlers, and removes the socket.
func (s *Server) Close() error {
	err := s.ln.Close()
	s.wg.Wait()
	_ = os.Remove(s.sockPath)
	return err
}

func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 4096), maxLineBytes)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			writeJSONLine(conn, ErrResponse(err))
		}
		return
	}
	var req Request
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		writeJSONLine(conn, ErrResponse(fmt.Errorf("invalid request: %w", err)))
		return
	}
	resp := s.handler(ctx, req)
	writeJSONLine(conn, resp)
}

func writeJSONLine(conn net.Conn, resp Response) {
	raw, err := json.Marshal(resp)
	if err != nil {
		raw = []byte(`{"ok":false,"error":"marshal response failed"}`)
	}
	_, _ = conn.Write(append(raw, '\n'))
}

// Call sends a single Request to sockPath and returns the Response.
func Call(ctx context.Context, sockPath string, req Request) (Response, error) {
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return Response{}, err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return Response{}, err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 4096), maxLineBytes*16)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return Response{}, err
		}
		return Response{}, errors.New("appipc: empty response")
	}
	var resp Response
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return Response{}, fmt.Errorf("appipc: invalid response: %w", err)
	}
	return resp, nil
}

// Ping reports whether an IPC server is listening on sockPath.
func Ping(ctx context.Context, sockPath string) bool {
	resp, err := Call(ctx, sockPath, Request{Op: "ping"})
	return err == nil && resp.OK
}
