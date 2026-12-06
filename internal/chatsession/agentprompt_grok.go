package chatsession

import (
	"regexp"
	"strings"

	"github.com/thewei/solco/internal/conversation"
)

/**
 * [INPUT]: 依赖 agentprompt.go 的 screenLines/approvalPrompt/clip/maxOptionLabel
 * [OUTPUT]: 提供 detectGrokApproval（Grok Build 的权限卡 → 带方向键的 PendingInteraction）
 * [POS]: DetectAgentPrompt 的 Grok 分支（2026-12-06 真机 grok 2.0.13，--permission-mode default）；只认已验证的 ┃ 面板形状
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

var (
	grokPromptHead = regexp.MustCompile(`^\s*┃\s+›\s+(\S.*?)\s*$`)
	grokPromptCmd  = regexp.MustCompile(`^\s*┃\s+│\s?(.*?)\s*$`)
	grokOptionRow  = regexp.MustCompile(`^\s*┃\s+(?:\d+\s+)?\((○|●)\)\s+(\S.*?)\s*$`)
	// Only the plain one-shot rows are offered. "Never allow", "don't ask
	// again" (always-approve) and "for this session" widen or persist the
	// grant, so Chat never presses them.
	grokSafeYes = regexp.MustCompile(`^Yes(, proceed)?$`)
	grokSafeNo  = regexp.MustCompile(`^No, reject\b`)
	grokNoHint  = regexp.MustCompile(`\s*\(type to add feedback\)$`)
)

// detectGrokApproval parses
//
//	┃  ›  Allow Edit to /path/x.txt?            (or a tool description)
//	┃  │ <shell command>                         (shell prompts only)
//	┃
//	┃  2 (●) Yes, proceed
//	┃  3 (○) No, reject (type to add feedback)
//	┃  4 (○) Never allow: <command>
//	┃    (○) Yes, and don't ask again for anything (always-approve mode)
//
// The ● row is the highlighted one; Up/Down move it and Enter commits (a No
// rejects at once, no feedback step). Rows are addressed by arrows from the
// highlighted row.
func detectGrokApproval(lines []string) (conversation.PendingInteraction, bool) {
	head := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if grokPromptHead.MatchString(lines[i]) {
			head = i
			break
		}
	}
	if head < 0 {
		return conversation.PendingInteraction{}, false
	}
	question := grokPromptHead.FindStringSubmatch(lines[head])[1]
	var labels []string
	var command []string
	selected := 0
	for i := head + 1; i < len(lines); i++ {
		if match := grokOptionRow.FindStringSubmatch(lines[i]); match != nil {
			if match[1] == "●" {
				selected = len(labels)
			}
			labels = append(labels, match[2])
			continue
		}
		if len(labels) > 0 {
			break
		}
		if match := grokPromptCmd.FindStringSubmatch(lines[i]); match != nil && match[1] != "" {
			command = append(command, match[1])
		}
	}
	if len(labels) < 2 {
		return conversation.PendingInteraction{}, false
	}
	interaction := conversation.PendingInteraction{
		Kind:   conversation.InteractionPermission,
		Prompt: approvalPrompt(question, strings.Join(command, " ")),
	}
	hasYes := false
	for index, raw := range labels {
		label := grokNoHint.ReplaceAllString(raw, "")
		switch {
		case grokSafeYes.MatchString(label):
			hasYes = true
		case grokSafeNo.MatchString(label):
		default:
			continue
		}
		keys := make([]string, 0, 4)
		for step := selected; step < index; step++ {
			keys = append(keys, "down")
		}
		for step := index; step < selected; step++ {
			keys = append(keys, "up")
		}
		interaction.Options = append(interaction.Options, clip(label, maxOptionLabel))
		interaction.OptionKeys = append(interaction.OptionKeys, append(keys, "enter"))
	}
	if !hasYes || len(interaction.Options) < 2 {
		return conversation.PendingInteraction{}, false
	}
	return interaction, true
}
