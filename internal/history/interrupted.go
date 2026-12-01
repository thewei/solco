package history

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
)

/**
 * [INPUT]: 依赖 history/subagents.go (claudeInterruptMarker) 与 history/subagents_omp.go (readTail)
 * [OUTPUT]: 对外提供 SessionInterrupted(provider, sessionPath) bool：只读有界尾读识别会话末尾是否处于 Provider 原生中断态
 * [POS]: internal/history 的会话中断态尾读识别器（Claude Code / Codex / OMP / Pi / Antigravity），被 nativeui 后台状态兜底消费，绝不改写来源文件
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

const sessionInterruptTail = 32 << 10

// SessionInterrupted reports whether the tail of sessionPath ends at the
// provider's own interruption marker without a subsequent turn/reply.
// Bounded read (<=32 KiB), read-only, fail-closed (false on unreadable/ambiguous).
func SessionInterrupted(provider AgentID, sessionPath string) bool {
	if sessionPath == "" {
		return false
	}
	info, err := os.Stat(sessionPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return false
	}
	lines := tailLines(sessionPath, info.Size(), sessionInterruptTail)
	if len(lines) == 0 {
		return false
	}
	switch provider {
	case AgentClaudeCode:
		return claudeTailInterrupted(lines)
	case AgentCodex:
		return codexTailInterrupted(lines)
	case AgentOMP, AgentPi:
		return piTailInterrupted(lines)
	case AgentAntigravity:
		return agyTailInterrupted(lines)
	default:
		return false
	}
}

// tailLines returns complete non-empty lines from the file's last n bytes,
// dropping a potentially mid-line first element when the file exceeds n bytes.
func tailLines(path string, size, n int64) [][]byte {
	tail := readTail(path, size, n)
	if len(tail) == 0 {
		return nil
	}
	raw := bytes.Split(bytes.TrimRight(tail, "\r\n"), []byte("\n"))
	if size > n && len(raw) > 0 {
		raw = raw[1:]
	}
	out := make([][]byte, 0, len(raw))
	for _, line := range raw {
		if len(bytes.TrimSpace(line)) > 0 {
			out = append(out, line)
		}
	}
	return out
}

func claudeTailInterrupted(lines [][]byte) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		var row struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &row) != nil || row.IsSidechain {
			continue
		}
		switch row.Type {
		case "assistant":
			return false
		case "user":
			return claudeContentInterrupted(row.Message.Content)
		}
	}
	return false
}

func claudeContentInterrupted(raw json.RawMessage) bool {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.HasPrefix(strings.TrimSpace(text), claudeInterruptMarker)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		for _, b := range blocks {
			if b.Type == "text" && strings.HasPrefix(strings.TrimSpace(b.Text), claudeInterruptMarker) {
				return true
			}
		}
	}
	return false
}

func codexTailInterrupted(lines [][]byte) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		var row struct {
			Type    string `json:"type"`
			Payload struct {
				Type   string `json:"type"`
				Reason string `json:"reason"`
			} `json:"payload"`
		}
		if json.Unmarshal(lines[i], &row) != nil {
			continue
		}
		switch row.Type {
		case "event_msg":
			switch row.Payload.Type {
			case "turn_aborted":
				reason := strings.ToLower(strings.TrimSpace(row.Payload.Reason))
				return reason == "" || reason == "interrupted"
			case "task_complete", "task_started", "user_message", "agent_message":
				return false
			}
		case "response_item":
			switch row.Payload.Type {
			case "message", "function_call", "function_call_output", "custom_tool_call", "reasoning":
				return false
			}
		}
	}
	return false
}

func piTailInterrupted(lines [][]byte) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		var row struct {
			Type    string `json:"type"`
			Message struct {
				Role       string `json:"role"`
				StopReason string `json:"stopReason"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &row) != nil || row.Type != "message" {
			continue
		}
		switch row.Message.Role {
		case "assistant":
			return row.Message.StopReason == "aborted"
		case "user", "toolResult":
			return false
		}
	}
	return false
}

func agyTailInterrupted(lines [][]byte) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		var row struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		}
		if json.Unmarshal(lines[i], &row) != nil {
			continue
		}
		switch row.Type {
		case "USER_INPUT":
			return false
		case "PLANNER_RESPONSE", "GENERIC", "ERROR_MESSAGE":
			return strings.EqualFold(strings.TrimSpace(row.Status), "CANCELED")
		}
	}
	return false
}
