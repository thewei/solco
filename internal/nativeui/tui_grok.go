/**
 * [INPUT]: 依赖 history.AgentGrok, Grok TUI 屏幕文本（终端可见行）
 * [OUTPUT]: 对外提供 grokTUIMode, tuiIdleModeLabel, tuiExtraModeCapsule, grokTUIComposerRows
 * [POS]: Grok Build TUI 悬浮 composer 的屏幕解析：输入框边框里的模式标签与框体行数
 * [PROTOCOL]: 变更时更新此头部，然后检查 MEMBERS.md
 */

package nativeui

import (
	"strings"

	"github.com/thewei/solco/internal/history"
)

// grokTUIComposerRows is Grok's bottom block: rounded input box (top border,
// input row, bottom border), one blank row, the hint footer and one cushion
// row. A multi-line draft grows the box upward; detectTUIComposerRows measures
// that from the borders, this is only the fallback.
const grokTUIComposerRows = 6

// grokTUIModes are the permission modes Grok prints after " · " in the bottom
// border of its input box: `╰── Model (effort) · plan ─╯`. Plain Agent mode
// prints no label at all. Order is Shift+Tab's cycle (verified on 2.0.13):
// Agent → plan → ask → auto-review → always-approve → Agent.
var grokTUIModes = map[string]bool{"plan": true, "ask": true, "auto-review": true, "always-approve": true}

// grokTUIMode reads the active mode from the input box's bottom border, "" for
// Agent mode. Only the last four non-empty rows are looked at (border, footer
// and the rows a popup or queue could add), so a `╰── … ─╯` the agent printed
// in its transcript is never mistaken for the box.
func grokTUIMode(screen string) string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	seen := 0
	for i := len(lines) - 1; i >= 0 && seen < 4; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		seen++
		if !strings.HasPrefix(line, "╰") || !strings.HasSuffix(line, "╯") {
			continue
		}
		label := strings.TrimSpace(strings.Trim(line, "╰╯─"))
		if cut := strings.LastIndex(label, " · "); cut >= 0 {
			if mode := strings.TrimSpace(label[cut+len(" · "):]); grokTUIModes[mode] {
				return mode
			}
		}
		return ""
	}
	return ""
}

// tuiIdleModeLabel is the capsule text when no mode label was detected.
func tuiIdleModeLabel(provider history.AgentID) string {
	if provider == history.AgentGrok {
		return "Agent"
	}
	return "Default"
}

// tuiExtraModeCapsule names the Grok-only modes for the capsule; ok is false
// for every mode the shared capsule switch already handles. tone is "accent",
// "ok" or "warn".
func tuiExtraModeCapsule(mode string) (label, tone string, ok bool) {
	switch mode {
	case "ask":
		return "Ask", "accent", true
	case "auto-review":
		return "Auto review", "ok", true
	case "always-approve":
		return "Always approve", "warn", true
	}
	return "", "", false
}
