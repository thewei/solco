/**
 * [INPUT]: 依赖 OMP/Pi Extension 上报的 typed delta 与 chatsession.ChatTurn（唯一 UI 线格式）
 * [OUTPUT]: Event.Validate、Buffer.Apply/Overlay/Reconciled/Reset，提供有界、去重、可丢弃的 Chat 临时投影
 * [POS]: internal/chatstream 不持久化、不拥有 Agent 生命周期/提示词/会话；在 Provider JSONL 真值到来前临时补齐增量
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
package chatstream

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/thewei/solco/internal/chatsession"
)

const (
	MaxDeltaBytes = 4096
	MaxTextBytes  = 32 * 1024
	MaxTools      = 64
)

// Event is one bounded, same-session OMP or Pi extension notification.
type Event struct {
	Agent       string `json:"agent"`
	PaneID      string `json:"pane_id"`
	SessionPath string `json:"session_path"`
	Epoch       string `json:"epoch"`
	Seq         uint64 `json:"seq"`
	Kind        string `json:"kind"`
	MessageID   string `json:"message_id,omitempty"`
	Delta       string `json:"delta,omitempty"`
	ToolCallID  string `json:"tool_call_id,omitempty"`
	ToolName    string `json:"tool_name,omitempty"`
	ToolError   bool   `json:"tool_error,omitempty"`
	StopReason  string `json:"stop_reason,omitempty"`
}

var ErrInvalidEvent = errors.New("invalid chat stream event")

func (e Event) Validate() error {
	if (e.Agent != "omp" && e.Agent != "pi") || len(e.PaneID) == 0 || len(e.PaneID) > 128 ||
		len(e.SessionPath) == 0 || len(e.SessionPath) > 4096 || !filepath.IsAbs(e.SessionPath) ||
		len(e.Epoch) == 0 || len(e.Epoch) > 128 || e.Seq == 0 ||
		len(e.MessageID) > 128 || len(e.ToolCallID) > 128 || len(e.ToolName) > 128 ||
		len(e.StopReason) > 64 ||
		len(e.Delta) > MaxDeltaBytes {
		return ErrInvalidEvent
	}
	switch e.Kind {
	case "message_start", "text_delta", "thinking_delta", "message_end", "agent_end":
		if e.MessageID == "" || e.ToolCallID != "" || e.ToolName != "" {
			return ErrInvalidEvent
		}
		if (e.Kind == "text_delta" || e.Kind == "thinking_delta") && e.Delta == "" {
			return ErrInvalidEvent
		}
	case "tool_start", "tool_end":
		if e.MessageID == "" || e.ToolCallID == "" || e.ToolName == "" || e.Delta != "" {
			return ErrInvalidEvent
		}
	default:
		return ErrInvalidEvent
	}
	if (e.Kind != "text_delta" && e.Kind != "thinking_delta") && e.Delta != "" {
		return ErrInvalidEvent
	}
	return nil
}

type tool struct {
	id, name     string
	done, failed bool
}

// Buffer belongs to one Chat-bound Pane and session; it is UI-thread confined.
type Buffer struct {
	Epoch     string
	Seq       uint64
	MessageID string
	Text      string
	Thinking  string
	Tools     []tool
	Ended     bool
	// Completed is set only by agent_end (whole run), not message_end.
	Completed bool
	// lostMessageID preserves only the identity after a dropped delta. The
	// provisional contents remain invalid, but the provider's final run-end
	// event can still retire a stale working UI for this exact message.
	lostMessageID string
	// Desynced disables provisional rendering after a missing event. The
	// provider transcript is the recovery source until a new message starts.
	Desynced bool
}

func (b *Buffer) Reset() { *b = Buffer{} }

// invalidate retires an untrustworthy provisional turn, without pretending
// it completed. The provider transcript is always the recovery authority.
func (b *Buffer) invalidate(seq uint64) {
	if b.MessageID != "" {
		b.lostMessageID = b.MessageID
	}
	b.MessageID, b.Text, b.Thinking, b.Tools, b.Ended, b.Completed = "", "", "", nil, false, false
	b.Desynced = true
	b.Seq = seq
}

// Apply returns false for invalid, stale or unrelated events. The caller
// independently validates pane/session identity before reaching this method.
func (b *Buffer) Apply(e Event) bool {
	if e.Validate() != nil {
		return false
	}
	if b.Epoch != "" && e.Epoch != b.Epoch {
		// New process epochs must move forward and begin with a new message
		// (or an early abort before message_start). A delayed frame from the
		// previous process must never erase the newer stream. Epochs use
		// fixed-width process-start timestamps.
		if e.Epoch < b.Epoch || (e.Kind != "message_start" && !(e.Kind == "agent_end" && e.StopReason == "aborted")) {
			return false
		}
		b.Reset()
	}
	if b.Epoch == e.Epoch && e.Seq <= b.Seq {
		return false
	}
	// agent_end is a *run* boundary, not an assistant-message boundary. Even
	// if the final message_end or a tool result packet was dropped, the
	// provider itself knows the run is over. Accept that status fact only
	// when the epoch and original message identity still match (or when an
	// early ESC abort occurs before any message_start). Do not reconstruct
	// any dropped text or tool result from it.
	if e.Kind == "agent_end" {
		identity := b.MessageID
		if b.Desynced {
			identity = b.lostMessageID
		}
		if e.StopReason == "aborted" && (identity == "" || (b.Completed && e.MessageID != identity)) {
			if b.Epoch != "" && b.Epoch != e.Epoch {
				return false
			}
			b.MessageID, b.Text, b.Thinking, b.Tools, b.Desynced, b.lostMessageID = e.MessageID, "", "", nil, false, ""
			b.Epoch, b.Seq, b.Ended, b.Completed = e.Epoch, e.Seq, true, true
			return true
		}
		if identity == "" || e.MessageID != identity || b.Completed || b.Epoch != e.Epoch {
			return false
		}
		if b.Seq != 0 && e.Seq != b.Seq+1 {
			b.invalidate(e.Seq)
		}
		b.Completed, b.Ended, b.Seq = true, true, e.Seq
		return true
	}
	// Never concatenate tokens across a dropped frame. Losing one delta is
	// inevitable under backpressure; until the next message_start we show
	// only the provider-owned JSONL transcript rather than corrupted text.
	if b.Epoch == e.Epoch && b.Seq != 0 && e.Seq != b.Seq+1 && e.Kind != "message_start" {
		b.invalidate(e.Seq)
		return true
	}
	if b.Desynced && e.Kind != "message_start" {
		b.Seq = e.Seq
		return false
	}
	// Failed event preconditions must not move the high watermark.
	switch e.Kind {
	case "text_delta", "thinking_delta", "message_end":
		if e.MessageID != b.MessageID {
			return false
		}
	case "tool_start", "tool_end":
		// Tool execution may begin after the finished assistant message
		// has already reconciled into JSONL. In that case the stream can
		// restart from the tool's measured message identity.
		if b.MessageID == "" {
			if e.Kind != "tool_start" {
				return false
			}
		} else if e.MessageID != b.MessageID {
			return false
		}
	}
	switch e.Kind {
	case "message_start":
		b.MessageID, b.Text, b.Thinking, b.Tools, b.Ended, b.Completed, b.Desynced, b.lostMessageID = e.MessageID, "", "", nil, false, false, false, ""
	case "text_delta":
		if len(b.Text)+len(e.Delta) > MaxTextBytes {
			b.invalidate(e.Seq)
			b.Epoch = e.Epoch
			return true
		}
		b.Text += e.Delta
	case "thinking_delta":
		if len(b.Thinking)+len(e.Delta) > MaxTextBytes {
			b.invalidate(e.Seq)
			b.Epoch = e.Epoch
			return true
		}
		b.Thinking += e.Delta
	case "tool_start":
		if b.MessageID == "" {
			b.MessageID = e.MessageID
		}
		for _, item := range b.Tools {
			if item.id == e.ToolCallID {
				return false
			}
		}
		if len(b.Tools) >= MaxTools {
			b.invalidate(e.Seq)
			b.Epoch = e.Epoch
			return true
		}
		b.Tools = append(b.Tools, tool{id: e.ToolCallID, name: e.ToolName})
	case "tool_end":
		found := false
		for i := range b.Tools {
			if b.Tools[i].id == e.ToolCallID && !b.Tools[i].done {
				b.Tools[i].done, b.Tools[i].failed, found = true, e.ToolError, true
				break
			}
		}
		if !found {
			return false
		}
	case "message_end":
		b.Ended = true
	}
	b.Epoch, b.Seq = e.Epoch, e.Seq
	return true
}

// Reconciled reports that the authoritative transcript already contains the
// provisional assistant content. Only completed messages can be retired.
func (b *Buffer) Reconciled(base []chatsession.ChatTurn) bool {
	if b.Desynced || !b.Ended || (b.Text == "" && b.Thinking == "" && len(b.Tools) == 0) {
		return false
	}
	for _, item := range b.Tools {
		if !item.done {
			return false
		}
	}
	for i := len(base) - 1; i >= 0 && i >= len(base)-3; i-- {
		if base[i].User {
			continue
		}
		if b.Text != "" && !strings.Contains(base[i].Narration, b.Text) {
			continue
		}
		if b.Thinking != "" && (base[i].Thinking == nil || !strings.Contains(*base[i].Thinking, b.Thinking)) {
			continue
		}
		// A tool-end notification is not a persisted result. Do not retire
		// the overlay until the canonical transcript records each completion.
		settled := make(map[string]int)
		for _, step := range base[i].Steps {
			if step.Kind == "tool" && step.ToolDone {
				settled[step.ToolName]++
			}
		}
		matches := true
		for _, item := range b.Tools {
			if settled[item.name] == 0 {
				matches = false
				break
			}
			settled[item.name]--
		}
		if matches {
			return true
		}
	}
	return false
}

func allToolsDone(tools []tool) bool {
	for _, item := range tools {
		if !item.done {
			return false
		}
	}
	return true
}

// Overlay is presentation only. It never mutates base or writes source files.
// If the transcript contains a prefix of the same assistant reply, extend
// that row rather than adding a duplicate; otherwise render a transient row.
func (b *Buffer) Overlay(base []chatsession.ChatTurn) []chatsession.ChatTurn {
	if b.Desynced || b.MessageID == "" || (b.Text == "" && b.Thinking == "" && len(b.Tools) == 0) {
		return base
	}
	if b.Reconciled(base) {
		return base
	}
	for i := len(base) - 1; i >= 0 && i >= len(base)-2; i-- {
		if !base[i].User && ((b.Text != "" && strings.Contains(base[i].Narration, b.Text)) ||
			(b.Text == "" && len(b.Tools) > 0 && i == len(base)-1)) {
			if len(b.Tools) == 0 {
				return base
			}
			// The transcript may have committed narration before an executing
			// tool finished. Patch that exact assistant row, never duplicate it.
			out := append([]chatsession.ChatTurn(nil), base...)
			row := out[i]
			row.Steps = append([]chatsession.ChatStep(nil), row.Steps...)
			row.Tools = append([]chatsession.ChatTool(nil), row.Tools...)
			matched := make([]bool, len(row.Steps))
			for _, item := range b.Tools {
				found := false
				for j := range row.Steps {
					if !matched[j] && row.Steps[j].Kind == "tool" && row.Steps[j].ToolName == item.name {
						row.Steps[j].ToolDone = row.Steps[j].ToolDone || item.done
						row.Steps[j].ToolError = row.Steps[j].ToolError || item.failed
						matched[j] = true
						found = true
						break
					}
				}
				if !found {
					row.Tools = append(row.Tools, chatsession.ChatTool{Name: item.name, IsError: item.failed})
					row.Steps = append(row.Steps, chatsession.ChatStep{Kind: "tool", ToolName: item.name, ToolDone: item.done, ToolError: item.failed})
					matched = append(matched, true)
				}
			}
			row.Live = !b.Completed && (!b.Ended || !allToolsDone(b.Tools))
			out[i] = row
			return out
		}
	}
	row := chatsession.ChatTurn{Live: !b.Completed, Narration: b.Text}
	if b.Thinking != "" {
		thinking := b.Thinking
		row.Thinking = &thinking
		row.Steps = append(row.Steps, chatsession.ChatStep{Kind: "thinking", Text: thinking})
	}
	if b.Text != "" {
		row.Steps = append(row.Steps, chatsession.ChatStep{Kind: "narration", Text: b.Text})
	}
	for _, t := range b.Tools {
		row.Tools = append(row.Tools, chatsession.ChatTool{Name: t.name, IsError: t.failed})
		row.Steps = append(row.Steps, chatsession.ChatStep{Kind: "tool", ToolName: t.name, ToolDone: t.done, ToolError: t.failed})
	}
	// Preserve an already rendered assistant row if its narration is an exact
	// prefix of the live text and it is the tail. The new row takes over only
	// its visual text; the canonical turn is never edited in-place.
	if len(base) > 0 && !base[len(base)-1].User &&
		b.Text != "" && base[len(base)-1].Narration != "" &&
		strings.HasPrefix(b.Text, base[len(base)-1].Narration) {
		out := append([]chatsession.ChatTurn(nil), base...)
		previous := base[len(base)-1]
		previous.Live = !b.Completed && (!b.Ended || !allToolsDone(b.Tools))
		previous.Narration = b.Text
		previous.Steps = append([]chatsession.ChatStep(nil), previous.Steps...)
		previous.Tools = append([]chatsession.ChatTool(nil), previous.Tools...)
		if b.Thinking != "" {
			thinking := b.Thinking
			previous.Thinking = &thinking
			foundThinking := false
			for i := len(previous.Steps) - 1; i >= 0; i-- {
				if previous.Steps[i].Kind == "thinking" {
					previous.Steps[i].Text = thinking
					foundThinking = true
					break
				}
			}
			if !foundThinking {
				previous.Steps = append([]chatsession.ChatStep{{Kind: "thinking", Text: thinking}}, previous.Steps...)
			}
		}
		// Update the existing narration step in the same position; when
		// no step matches, add the suffix as a final narration step.
		replaced := false
		for i := len(previous.Steps) - 1; i >= 0; i-- {
			if previous.Steps[i].Kind == "narration" && strings.HasPrefix(b.Text, previous.Steps[i].Text) {
				previous.Steps[i].Text = b.Text
				replaced = true
				break
			}
		}
		if !replaced {
			previous.Steps = append(previous.Steps, chatsession.ChatStep{Kind: "narration", Text: b.Text[len(base[len(base)-1].Narration):]})
		}
		matched := make([]bool, len(previous.Steps))
		for _, item := range b.Tools {
			found := false
			for j := range previous.Steps {
				if !matched[j] && previous.Steps[j].Kind == "tool" && previous.Steps[j].ToolName == item.name {
					previous.Steps[j].ToolDone = previous.Steps[j].ToolDone || item.done
					previous.Steps[j].ToolError = previous.Steps[j].ToolError || item.failed
					matched[j] = true
					found = true
					break
				}
			}
			if !found {
				previous.Tools = append(previous.Tools, chatsession.ChatTool{Name: item.name, IsError: item.failed})
				previous.Steps = append(previous.Steps, chatsession.ChatStep{Kind: "tool", ToolName: item.name, ToolDone: item.done, ToolError: item.failed})
				matched = append(matched, true)
			}
		}
		out[len(out)-1] = previous
		return out
	}
	return append(append([]chatsession.ChatTurn(nil), base...), row)
}
