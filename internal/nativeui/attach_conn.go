package nativeui

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

/**
 * [INPUT]: 依赖 pty_darwin 的 openPty/startPtyProcess、attach_mouse 的 sgrMouseSplitter、Shell.routeAttachMouse 回调
 * [OUTPUT]: 对外提供 newAttachConn/attachConn（io.ReadWriteCloser + Resize）：`herdr terminal attach` 的 pty 连接，含 Write 侧 SGR 鼠标事件分流；conn 的 Read/Close 事件接入 attachFrameTiming（attach_timing.go）产出首帧/settle 分段计时
 * [POS]: nativeui 的 attach 传输层（F144 真终端改造）：Read 原样透传 daemon 渲染（tracking 下发不再剥离），Write 转发键入字节并把 SGR 鼠标事件交给 onMouse 路由
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// attachConn runs `herdr terminal attach` on a local pty and is the MyGo
// terminal's Conn with F144 real-terminal semantics (narrative in
// attach_mouse.go): daemon output passes through byte-exact including its
// forced mouse-tracking sets; typed bytes reach the child unchanged; SGR
// mouse sequences split out of the write stream and hand to onMouse
// because the daemon's attach input drops mouse bytes. Resize follows the
// view grid so the daemon sizes the pane to match.
type attachConn struct {
	proc      *os.Process
	master    *os.File
	slavePath string

	splitter sgrMouseSplitter
	onMouse  func(seq string)
	timing   *attachFrameTiming

	// takenOver turns true once the daemon said "terminal attach taken over":
	// a phone controller (Host takeover) replaced this attach. tail is the
	// last bytes read, so the marker is found across chunk boundaries; only
	// the reader goroutine touches it.
	takenOver atomic.Bool
	// heldElsewhere narrows takenOver: the attach never started because another client already holds the terminal
	// (a phone's takeover was there first), rather than being replaced while running.
	heldElsewhere atomic.Bool
	tail          []byte

	closeOnce sync.Once
	closeErr  error
}

// takenOverMarker is the daemon's farewell line when another controller
// replaced this attach (probed on Herdr 0.9.5, 2026-11-07).
var takenOverMarker = []byte("terminal attach taken over")

// heldElsewhereMarker is the daemon's refusal of an ordinary attach to a terminal another client already holds
// ("terminal <id> already has an attached client; retry with --takeover", probed 2026-11-07: a phone's takeover
// was there first). Automatic attach never retries with --takeover, so the card offers the same Take Back button.
var heldElsewhereMarker = []byte("already has an attached client")

// noteTakeover scans one read for the marker within a rolling 256-byte tail,
// so mid-session stdout mentioning the text clears once newer output follows.
func (c *attachConn) noteTakeover(chunk []byte) {
	const maxTail = 256
	buf := append(append([]byte(nil), c.tail...), chunk...)
	if len(buf) > maxTail {
		buf = buf[len(buf)-maxTail:]
	}
	c.tail = buf
	if bytes.Contains(buf, takenOverMarker) {
		c.takenOver.Store(true)
		c.heldElsewhere.Store(false)
		return
	}
	if bytes.Contains(buf, heldElsewhereMarker) {
		c.heldElsewhere.Store(true)
		c.takenOver.Store(true)
		return
	}
	c.takenOver.Store(false)
	c.heldElsewhere.Store(false)
}

// newAttachConn spawns the given command (an `herdr terminal attach …`
// argv) on a fresh pty with a terminal environment. instance/paneID/
// terminalID only label the timing logs (attach_timing.go).
func newAttachConn(command []string, instance, paneID, terminalID string) (*attachConn, error) {
	if len(command) == 0 {
		return nil, errors.New("attach command is empty")
	}
	started := time.Now()
	path, err := exec.LookPath(command[0])
	if err != nil {
		return nil, err
	}
	master, slavePath, err := openPty(80, 24)
	if err != nil {
		return nil, err
	}
	env := attachEnv(os.Environ())
	proc, err := startPtyProcess(master, slavePath, path, append([]string{command[0]}, command[1:]...), env, 80, 24)
	if err != nil {
		master.Close()
		return nil, err
	}
	conn := &attachConn{
		proc:      proc,
		master:    master,
		slavePath: slavePath,
		timing:    newAttachFrameTiming(instance, paneID, terminalID, time.Since(started).Milliseconds(), started),
	}
	slog.Debug("native attach conn started", "argv0", command[0], "pid", proc.Pid, "spawn_ms", time.Since(started).Milliseconds())
	return conn, nil
}

// Read returns daemon bytes as rendered — the renderer's forced
// mouse-tracking sets included: with real-terminal semantics the emulator
// keeps them so the view reports pointer events back through Write.
func (c *attachConn) Read(p []byte) (int, error) {
	n, err := c.master.Read(p)
	if n > 0 {
		c.noteTakeover(p[:n])
		c.timing.onRead(n, time.Now())
	}
	return n, err
}

// Write forwards typed bytes to the daemon untouched and hands complete
// SGR mouse sequences to onMouse instead (routeAttachMouse). Without a
// router wired, sequences fall through — the daemon drops them, exactly
// the pre-F144 behavior. Large payloads (such as multiline pastes) are
// normalized for CRLF inside bracketed paste and written in UTF-8-aligned
// chunks so double-PTY forwarding never overflows the macOS kernel tty
// buffer or splits multibyte runes.
func (c *attachConn) Write(p []byte) (int, error) {
	plain, mouse := c.splitter.split(p)
	if len(plain) > 0 {
		payload := normalizeAttachPaste(plain)
		if err := writeAttachChunked(c.master, payload, attachWriteChunkDelay); err != nil {
			return 0, err
		}
	}
	if len(mouse) > 0 {
		if c.onMouse != nil {
			for _, seq := range mouse {
				c.onMouse(string(seq))
			}
		} else if _, err := c.master.Write(bytes.Join(mouse, nil)); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

const (
	// attachWriteChunkSize keeps each write below the macOS PTY kernel
	// input buffer ceiling so large multiline pastes never drop or reorder
	// bytes across the attachConn -> herdr/hc -> daemon PTY chain.
	attachWriteChunkSize  = 512
	attachWriteChunkDelay = 2 * time.Millisecond
)

var (
	bracketedPasteStart = []byte("\x1b[200~")
	bracketedPasteEnd   = []byte("\x1b[201~")
)

// attachEnv returns the child environment for attachConn: TERM and COLORTERM
// are deduplicated and pinned, and LANG defaults to en_US.UTF-8 whenever no
// UTF-8 locale variable is present (such as when Solco.app is launched from
// Finder or Dock).
func attachEnv(base []string) []string {
	env := make([]string, 0, len(base)+3)
	hasLocale := false
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "TERM", "COLORTERM":
			continue
		case "LANG", "LC_ALL", "LC_CTYPE":
			if strings.TrimSpace(v) != "" {
				hasLocale = true
			}
		}
		env = append(env, kv)
	}
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	if !hasLocale {
		env = append(env, "LANG=en_US.UTF-8")
	}
	return env
}

// normalizeAttachPaste converts CRLF (\r\n) inside a bracketed paste payload
// to LF (\n). Probed on herdr 0.9.5: raw CRLF inside \x1b[200~...\x1b[201~
// produces doubled blank lines in the attached shell.
func normalizeAttachPaste(p []byte) []byte {
	if !bytes.HasPrefix(p, bracketedPasteStart) || !bytes.HasSuffix(p, bracketedPasteEnd) {
		return p
	}
	if !bytes.Contains(p, []byte("\r\n")) {
		return p
	}
	return bytes.ReplaceAll(p, []byte("\r\n"), []byte("\n"))
}

// writeAttachChunked writes p to w in UTF-8-boundary-aligned chunks of at
// most attachWriteChunkSize bytes (keeping bracketed-paste escape headers
// intact), pausing delay between chunks when p exceeds one chunk.
func writeAttachChunked(w io.Writer, p []byte, delay time.Duration) error {
	if len(p) <= attachWriteChunkSize {
		_, err := w.Write(p)
		return err
	}
	for i := 0; i < len(p); {
		end := i + attachWriteChunkSize
		if end >= len(p) {
			end = len(p)
		} else {
			// Never split a multibyte UTF-8 sequence (continuation bytes 10xxxxxx).
			for end > i && p[end]&0xC0 == 0x80 {
				end--
			}
			// Never split the trailing \x1b[201~ bracketed paste terminator.
			if bytes.HasSuffix(p, bracketedPasteEnd) && end > len(p)-len(bracketedPasteEnd) {
				end = len(p) - len(bracketedPasteEnd)
			}
			if end <= i {
				end = min(i+attachWriteChunkSize, len(p))
			}
		}
		if _, err := w.Write(p[i:end]); err != nil {
			return err
		}
		i = end
		if i < len(p) && delay > 0 {
			time.Sleep(delay)
		}
	}
	return nil
}

// Resize tells the daemon the view's grid. The winsize ioctl goes to the
// slave side (the darwin master rejects it); the kernel then SIGWINCHes
// the child's session.
func (c *attachConn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	slave, err := syscall.Open(c.slavePath, syscall.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(slave)
	return setPtySize(uintptr(slave), cols, rows)
}

func (c *attachConn) Close() error {
	c.closeOnce.Do(func() {
		c.timing.noteClosed(time.Now())
		if c.proc != nil {
			_ = c.proc.Kill()
			_, _ = c.proc.Wait()
		}
		c.closeErr = c.master.Close()
		slog.Debug("native attach conn closed")
	})
	return c.closeErr
}
