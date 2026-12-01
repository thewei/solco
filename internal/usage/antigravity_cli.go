package usage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

/**
 * [INPUT]: 本机 agy CLI（`agy -p "/usage" --output-format json`，执行前先检查存在已保存登录态以免触发交互式浏览器登录）与本地 language server 兜底（antigravity.go）
 * [OUTPUT]: NewAntigravity（agy CLI 优先、本机 language server 兜底的 Fetcher）、antigravityCLI、parseAntigravityCLI 纯函数
 * [POS]: 零凭据额度来源：不读取任何令牌文件内容或 Keychain 密码，不直连 Google 内部接口；由官方 agy CLI 自行处理认证与刷新；仅在 agy 不可用或未登录时退回本机运行中的 Antigravity
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

type antigravityCLI struct {
	findCLI       func(string) (string, error)
	files         []string
	keychainCheck func(context.Context) bool
	run           func(ctx context.Context, binary string) ([]byte, error)
	now           func() time.Time
}

func newAntigravityCLI() *antigravityCLI {
	home, _ := os.UserHomeDir()
	return &antigravityCLI{
		findCLI: findExecutable,
		files: []string{
			filepath.Join(home, ".gemini", "jetski-standalone-oauth-token"),
			filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token"),
		},
		keychainCheck: agyKeychainExists,
		run:           runAgyUsageCLI,
		now:           time.Now,
	}
}

func (*antigravityCLI) ID() ID { return Antigravity }

func (c *antigravityCLI) Fetch(ctx context.Context) (Snapshot, error) {
	binary, err := c.findCLI("agy")
	if err != nil {
		return Snapshot{}, err
	}
	if !c.hasSavedSignIn(ctx) {
		return Snapshot{}, fmt.Errorf("%w: agy is not signed in", ErrSetup)
	}
	raw, err := c.run(ctx, binary)
	if err != nil {
		return Snapshot{}, err
	}
	snap, err := parseAntigravityCLI(raw)
	if err != nil {
		return Snapshot{}, err
	}
	snap.At = c.now()
	return snap, nil
}

func (c *antigravityCLI) hasSavedSignIn(ctx context.Context) bool {
	for _, path := range c.files {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Size() > 0 {
			return true
		}
	}
	return c.keychainCheck != nil && c.keychainCheck(ctx)
}

// agyKeychainExists checks Keychain metadata without `-w` so macOS never
// prompts for the password and no secret leaves the Keychain.
func agyKeychainExists(ctx context.Context) bool {
	return exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-a", "antigravity", "-s", "gemini").Run() == nil
}

func runAgyUsageCLI(ctx context.Context, binary string) ([]byte, error) {
	rctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	cmd := exec.CommandContext(rctx, binary, "-p", "/usage", "--output-format", "json", "--print-timeout", "15s")
	cmd.Env = toolEnv(binary)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	killGroup := func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
		return err
	}
	cmd.Cancel = killGroup
	cmd.WaitDelay = 200 * time.Millisecond

	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("%w: couldn't start agy", ErrUnavailable)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return nil, fmt.Errorf("%w: couldn't start agy", ErrUnavailable)
	}
	cmd.Stdout = outW
	cmd.Stderr = errW
	if err := cmd.Start(); err != nil {
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
		return nil, fmt.Errorf("%w: agy did not start", ErrUnavailable)
	}
	_ = outW.Close()
	_ = errW.Close()

	var (
		mu       sync.Mutex
		outLines [][]byte
		authNeed bool
		authOnce sync.Once
		authCh   = make(chan struct{})
		wg       sync.WaitGroup
	)
	scan := func(r io.Reader, keep bool) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), maxBody)
		for sc.Scan() {
			line := append([]byte(nil), sc.Bytes()...)
			if bytes.Contains(bytes.ToLower(line), []byte("authentication required")) {
				mu.Lock()
				authNeed = true
				mu.Unlock()
				authOnce.Do(func() { close(authCh) })
				return
			}
			if keep {
				mu.Lock()
				outLines = append(outLines, line)
				mu.Unlock()
			}
		}
	}

	wg.Add(2)
	go scan(outR, true)
	go scan(errR, false)
	scanDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(scanDone)
	}()

	select {
	case <-scanDone:
	case <-authCh:
		_ = killGroup()
		cancel()
	}
	waitErr := cmd.Wait()
	_ = outR.Close()
	_ = errR.Close()
	<-scanDone

	mu.Lock()
	expired := authNeed
	joined := bytes.Join(outLines, []byte("\n"))
	mu.Unlock()

	if expired {
		return nil, fmt.Errorf("%w: Antigravity sign-in expired, run agy to sign in again", ErrUnauthorized)
	}
	if jsonStart := extractJSONPayload(joined); len(jsonStart) > 0 {
		return jsonStart, nil
	}
	if waitErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if rctx.Err() != nil {
			return nil, fmt.Errorf("%w: agy timed out", ErrUnavailable)
		}
		return nil, fmt.Errorf("%w: agy did not answer", ErrUnavailable)
	}
	return joined, nil
}

func extractJSONPayload(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return trimmed
	}
	for off := 0; off < len(raw); {
		nl := bytes.IndexByte(raw[off:], '\n')
		var line []byte
		if nl < 0 {
			line = raw[off:]
		} else {
			line = raw[off : off+nl]
		}
		if len(bytes.TrimSpace(line)) > 0 && bytes.TrimSpace(line)[0] == '{' {
			start := off + bytes.IndexByte(line, '{')
			return bytes.TrimSpace(raw[start:])
		}
		if nl < 0 {
			break
		}
		off += nl + 1
	}
	return nil
}

type agyCLIOutput struct {
	Status   string `json:"status"`
	Response string `json:"response"`
	Error    *struct {
		Message string `json:"message"`
	} `json:"error"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID                string   `json:"id"`
					Name              string   `json:"name"`
					Window            string   `json:"window"`
					RemainingFraction *float64 `json:"remaining_fraction"`
					ResetTime         string   `json:"reset_time"`
					Disabled          bool     `json:"disabled"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func parseAntigravityCLI(raw []byte) (Snapshot, error) {
	payload := extractJSONPayload(raw)
	if len(payload) == 0 {
		payload = bytes.TrimSpace(raw)
	}
	var out agyCLIOutput
	if err := json.NewDecoder(bytes.NewReader(payload)).Decode(&out); err != nil {
		return Snapshot{}, fmt.Errorf("%w: unexpected Antigravity response", ErrUnavailable)
	}
	if out.Status != "" && !strings.EqualFold(out.Status, "SUCCESS") {
		msg := out.Response
		if out.Error != nil && out.Error.Message != "" {
			msg = out.Error.Message
		}
		lower := strings.ToLower(msg)
		switch {
		case strings.Contains(lower, "429") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "resource_exhausted"):
			return Snapshot{}, &RateLimitedError{}
		case strings.Contains(lower, "unauthenticated") || strings.Contains(lower, "401") || strings.Contains(lower, "auth"):
			return Snapshot{}, fmt.Errorf("%w: Antigravity sign-in expired, run agy to sign in again", ErrUnauthorized)
		default:
			return Snapshot{}, fmt.Errorf("%w: Antigravity CLI reported an error", ErrUnavailable)
		}
	}

	var snap Snapshot
	for _, g := range out.Command.Data.Groups {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = "Models"
		}
		var five, week *Window
		for _, bk := range g.Buckets {
			if bk.Disabled || bk.RemainingFraction == nil {
				continue
			}
			label := strings.ToLower(bk.Window + " " + bk.ID + " " + bk.Name)
			w := Window{UsedPct: clampPct((1 - *bk.RemainingFraction) * 100), Group: name}
			if t, err := time.Parse(time.RFC3339, bk.ResetTime); err == nil && t.Unix() > 0 {
				w.Resets = t
			}
			switch {
			case strings.Contains(label, "week") || strings.Contains(label, "7d"):
				w.Name, w.Span = "Weekly", 7*24*time.Hour
				if week == nil {
					week = &w
				}
			case strings.Contains(label, "5h") || strings.Contains(label, "session") || strings.Contains(label, "hour"):
				w.Name, w.Span = "5-hour", 5*time.Hour
				if five == nil {
					five = &w
				}
			}
		}
		if five != nil {
			snap.Windows = append(snap.Windows, *five)
		}
		if week != nil {
			snap.Windows = append(snap.Windows, *week)
		}
	}
	if len(snap.Windows) == 0 {
		return Snapshot{}, fmt.Errorf("%w: Antigravity reported no quotas", ErrUnavailable)
	}
	return snap, nil
}

// antigravityBoth reads Antigravity quotas through the agy CLI first (works
// without the desktop app open) and falls back to the running app's local
// language server.
type antigravityBoth struct {
	cli   Fetcher
	local Fetcher
}

// NewAntigravity reads Antigravity's quotas via the local agy CLI, falling back
// to the running app's local language server.
func NewAntigravity() Fetcher {
	return &antigravityBoth{cli: newAntigravityCLI(), local: newAntigravityLocal()}
}

func (*antigravityBoth) ID() ID { return Antigravity }

func (a *antigravityBoth) Fetch(ctx context.Context) (Snapshot, error) {
	snap, cliErr := a.cli.Fetch(ctx)
	if cliErr == nil {
		return snap, nil
	}
	var limited *RateLimitedError
	if errors.As(cliErr, &limited) {
		return Snapshot{}, cliErr
	}
	if snap, err := a.local.Fetch(ctx); err == nil {
		return snap, nil
	}
	if errors.Is(cliErr, ErrSetup) {
		return Snapshot{}, fmt.Errorf("%w: Antigravity isn't running, and agy is not signed in", ErrSetup)
	}
	return Snapshot{}, cliErr
}
