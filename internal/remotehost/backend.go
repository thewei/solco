package remotehost

import (
	"context"
	"io"

	"github.com/thewei/solco/internal/herdr"
)

/**
 * [INPUT]: 依赖 internal/herdr（Manager、Projection、EventStream）
 * [OUTPUT]: 对外提供 Backend（Host 与 Herdr 之间唯一的小接口）、EventSource、NewManagerBackend
 * [POS]: Host 只经这个缝触达 Herdr：本机 Session 列表、投影、事件、窗格输入、终端 observe 命令；测试用假实现替换，Host 不 import MyGo/nativeui
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// EventSource is one live Herdr event subscription.
type EventSource interface {
	Events() <-chan herdr.RuntimeEvent
	Done() <-chan struct{}
	Close()
}

// Backend is everything the Host needs from Herdr. Instances are Herdr
// session names; the Host serves local sessions only and validates every
// instance, pane and terminal ID against this interface before it reaches a
// path or an argv.
type Backend interface {
	// Instances lists the local Herdr sessions plus the saved machines whose SSH bridge is up
	// (the desktop owns every bridge; the Host never starts or stops one).
	Instances() ([]string, error)
	Projection(instance string) (herdr.Projection, error)
	Subscribe(instance string, paneIDs []string) (EventSource, error)
	// SendPaneInput writes literal text, then named keys, into one pane
	// (Herdr pane.send_input). The Host never attaches to a terminal.
	SendPaneInput(ctx context.Context, instance, paneID, text string, keys []string) error
	// PromptAgent submits one semantic prompt (Herdr agent.prompt, with its own
	// identity-refusal fallback); a busy/not-ready refusal comes back as an error.
	PromptAgent(ctx context.Context, instance, paneID, text string) error
	// SendAgentKeys sends named keys to an agent (Herdr agent.send_keys, with
	// its pane-scoped fallback) — Stop is one "esc".
	SendAgentKeys(ctx context.Context, instance, paneID string, keys []string) error
	// ReadPane returns the pane's visible screen as plain text (pane.read).
	ReadPane(ctx context.Context, instance, paneID string) (string, error)
	// ObserveCommand builds the read-only `terminal session observe` child.
	ObserveCommand(instance, terminalID string, cols, rows int) ([]string, error)
}

// NativeObserver is the optional seam of a runtime whose observer does not speak
// Herdr's `terminal session observe` JSON lines (herdr-core: raw VT from
// `hc attach --observe`, re-wrapped into the same lines). handled is false for
// an instance the backend does not serve this way; the Host then uses
// ObserveCommand. TerminalGrid is the terminal's own cell size, which the
// observer paints at whatever the viewer's size is; ok is false when unknown.
type NativeObserver interface {
	ObserveStream(ctx context.Context, instance, terminalID string) (stream io.ReadCloser, handled bool, err error)
	TerminalGrid(instance, terminalID string) (cols, rows int, ok bool)
}

type managerBackend struct{ m *herdr.Manager }

// NewManagerBackend adapts the app's Herdr Manager to Backend.
func NewManagerBackend(m *herdr.Manager) Backend { return managerBackend{m: m} }

func (b managerBackend) Instances() ([]string, error) {
	all, err := b.m.ListLocalInstances()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, in := range all {
		if in.Machine == nil {
			names = append(names, in.Name)
		}
	}
	return append(names, b.m.BridgedMachineKeys()...), nil
}

func (b managerBackend) Projection(instance string) (herdr.Projection, error) {
	return b.m.Projection(instance)
}

func (b managerBackend) Subscribe(instance string, paneIDs []string) (EventSource, error) {
	return b.m.SubscribeEvents(instance, paneIDs)
}

func (b managerBackend) SendPaneInput(ctx context.Context, instance, paneID, text string, keys []string) error {
	return b.m.SendPaneInput(ctx, instance, paneID, text, keys)
}

// SendPaneText makes the Manager backend a LiteralBackend (see terminal.go handleInput).
func (b managerBackend) SendPaneText(instance, paneID, text string) error {
	return b.m.SendPaneText(instance, paneID, text)
}

func (b managerBackend) ObserveCommand(instance, terminalID string, cols, rows int) ([]string, error) {
	return b.m.TerminalObserveCommand(instance, terminalID, cols, rows)
}

// ObserveStream and TerminalGrid make the Manager backend a NativeObserver for herdr-core instances.
func (b managerBackend) ObserveStream(ctx context.Context, instance, terminalID string) (io.ReadCloser, bool, error) {
	if !herdr.ParseRef(instance).Core {
		return nil, false, nil
	}
	rc, err := b.m.ObserveCoreFrames(ctx, instance, terminalID)
	return rc, true, err
}

func (b managerBackend) TerminalGrid(instance, terminalID string) (int, int, bool) {
	if !herdr.ParseRef(instance).Core {
		return 0, 0, false
	}
	cols, rows, err := b.m.CoreTerminalSize(instance, terminalID)
	return cols, rows, err == nil && cols > 0 && rows > 0
}

// ControlCommand makes the Manager backend a ControlBackend (the phone's takeover).
func (b managerBackend) ControlCommand(instance, terminalID string, cols, rows int) ([]string, error) {
	return b.m.TerminalControlCommand(instance, terminalID, cols, rows)
}

func (b managerBackend) PromptAgent(ctx context.Context, instance, paneID, text string) error {
	return b.m.PromptAgent(ctx, instance, paneID, text)
}

func (b managerBackend) SendAgentKeys(ctx context.Context, instance, paneID string, keys []string) error {
	return b.m.SendAgentKeys(ctx, instance, paneID, keys)
}

func (b managerBackend) ReadPane(ctx context.Context, instance, paneID string) (string, error) {
	return b.m.ReadPane(ctx, instance, paneID, "visible")
}

// ClosePane makes the Manager backend a PaneCloser: Herdr's own pane.close, as the desktop sidebar does.
func (b managerBackend) ClosePane(_ context.Context, instance, paneID string) error {
	_, err := b.m.ClosePane(instance, paneID)
	return err
}

// ReadPaneHistory makes the Manager backend a HistoryBackend: the pane's whole
// retained text (scrollback + screen) through Herdr's pinned selection read.
func (b managerBackend) ReadPaneHistory(ctx context.Context, instance, paneID string) (PaneHistory, error) {
	r, err := b.m.ReadPaneRetainedText(ctx, instance, paneID)
	if err != nil {
		return PaneHistory{}, err
	}
	return PaneHistory{Text: r.Text, Rows: r.RetainedRows, Revision: r.ContentRevision}, nil
}
