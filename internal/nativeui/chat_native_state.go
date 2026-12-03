package nativeui

/**
 * [INPUT]: 依赖 ChatBridgeState / chatsession.ChatTurn / ui.ListState / ui/markdown.Options
 * [OUTPUT]: nativeChatState（原生 Chat View 与 Composer 的全部瞬态 UI 状态）、matchNativeComposerTrigger（/ $ @ 触发器）、shortNativeModelName、splitChatTurnParts（Thinking 与 Tool calls 严格分离）
 * [POS]: 桌面端 MyGo 原生 Chat View & Composer 的状态与纯投影层；不持有第二套会话运行时，权威状态仍归 Shell + ChatBridge
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/thewei/solco/internal/chatsession"
)

type nativeChatState struct {
	list          ui.ListState
	lastConvID    string
	lastTurnCount int

	mdOpts  *markdown.Options
	mdDark  bool
	mdSerif bool

	drafts      map[string]string
	attachments map[string][]string

	catalog         ChatCatalog
	catalogProvider string
	catalogRoot     string
	catalogLoading  bool

	fileHits         []string
	fileQuery        string
	fileQueryPending bool

	modelMenuOpen bool
	tasksOpen     bool
	queueOpen     bool

	editingQueueID   string
	editingQueueText string

	multiPicks       map[string]map[string]bool
	textAnswerID     string
	textAnswerOption string
	textAnswerValue  string

	subagentOpen    bool
	subagentLoading bool
	subagentView    *ChatBridgeSubagentView
	subagentErr     string

	userExpanded  map[string]bool
	toolExpanded  map[string]bool
	copiedKey     string
	copiedUntil   time.Time
	composerError string
	sending       bool
}

func (nc *nativeChatState) ensureMaps() {
	if nc.drafts == nil {
		nc.drafts = map[string]string{}
	}
	if nc.attachments == nil {
		nc.attachments = map[string][]string{}
	}
	if nc.multiPicks == nil {
		nc.multiPicks = map[string]map[string]bool{}
	}
	if nc.userExpanded == nil {
		nc.userExpanded = map[string]bool{}
	}
	if nc.toolExpanded == nil {
		nc.toolExpanded = map[string]bool{}
	}
}

func (nc *nativeChatState) draftFor(convID string) string {
	nc.ensureMaps()
	return nc.drafts[convID]
}

func (nc *nativeChatState) setDraft(convID, text string) {
	nc.ensureMaps()
	if text == "" {
		delete(nc.drafts, convID)
		return
	}
	nc.drafts[convID] = text
}

func (nc *nativeChatState) attachmentsFor(convID string) []string {
	nc.ensureMaps()
	return nc.attachments[convID]
}

func (nc *nativeChatState) addAttachment(convID, path string) {
	nc.ensureMaps()
	for _, existing := range nc.attachments[convID] {
		if existing == path {
			return
		}
	}
	nc.attachments[convID] = append(nc.attachments[convID], path)
}

func (nc *nativeChatState) removeAttachment(convID, path string) {
	nc.ensureMaps()
	cur := nc.attachments[convID]
	out := cur[:0]
	for _, p := range cur {
		if p != path {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		delete(nc.attachments, convID)
		return
	}
	nc.attachments[convID] = out
}

func (nc *nativeChatState) markdownOptions(t *ui.Theme, serif bool) *markdown.Options {
	if nc.mdOpts == nil {
		nc.mdOpts = &markdown.Options{
			Extensions:     markdownExtensions,
			ShareSelection: true,
			OnLink: func(dest string) {
				if safeExternalURL(dest) {
					go func() { _ = mygo.Shell.OpenExternal(dest) }()
				}
			},
		}
	}
	if nc.mdOpts.Theme == nil || nc.mdDark != t.Dark || nc.mdSerif != serif {
		nc.mdOpts.Theme = chatMarkdownTheme(t, serif)
		nc.mdDark = t.Dark
		nc.mdSerif = serif
	}
	return nc.mdOpts
}

type nativeComposerTrigger struct {
	Kind  string // "slash" | "dollar" | "at"
	Start int    // byte offset in text
	Query string
}

var (
	nativeAtTriggerRe  = regexp.MustCompile(`@([^\s$@]*)$`)
	nativeCmdTriggerRe = regexp.MustCompile(`([/$])([^\s/$@]*)$`)
)

func isTriggerBoundary(before string) bool {
	if before == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(before)
	if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
		return true
	}
	return r > 0x7f
}

// matchNativeComposerTrigger detects a trailing `/`, `$`, or `@` token at
// draft start, after whitespace, or after a non-ASCII (CJK) rune.
func matchNativeComposerTrigger(text string) *nativeComposerTrigger {
	if loc := nativeAtTriggerRe.FindStringSubmatchIndex(text); loc != nil {
		start := loc[0]
		if isTriggerBoundary(text[:start]) {
			return &nativeComposerTrigger{
				Kind:  "at",
				Start: start,
				Query: text[loc[2]:loc[3]],
			}
		}
	}
	if loc := nativeCmdTriggerRe.FindStringSubmatchIndex(text); loc != nil {
		start := loc[0]
		if isTriggerBoundary(text[:start]) {
			sigil := text[loc[2]:loc[3]]
			kind := "slash"
			if sigil == "$" {
				kind = "dollar"
			}
			return &nativeComposerTrigger{
				Kind:  kind,
				Start: start,
				Query: text[loc[4]:loc[5]],
			}
		}
	}
	return nil
}

var modelDateSuffixRe = regexp.MustCompile(`-\d{8}$`)

func shortNativeModelName(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if idx := strings.LastIndex(raw, "/"); idx >= 0 {
		raw = raw[idx+1:]
	}
	return modelDateSuffixRe.ReplaceAllString(raw, "")
}

type nativeToolStep struct {
	Name    string
	Input   string
	Output  string
	IsError bool
}

type nativeTurnParts struct {
	Thinking    string
	Tools       []nativeToolStep
	SubagentIDs []string
}

// splitChatTurnParts extracts strictly separated Thinking and Tool calls from
// one ChatTurn (per 2026-12-01 product decision).
func splitChatTurnParts(turn chatsession.ChatTurn) nativeTurnParts {
	var parts nativeTurnParts
	var thinkBlocks []string
	seenThink := map[string]bool{}
	addThink := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seenThink[s] {
			return
		}
		seenThink[s] = true
		thinkBlocks = append(thinkBlocks, s)
	}
	if turn.Thinking != nil {
		addThink(*turn.Thinking)
	}

	seenSub := map[string]bool{}
	if len(turn.Steps) > 0 {
		for _, step := range turn.Steps {
			if step.Kind == "thinking" {
				addThink(step.Text)
			} else if step.Kind == "tool" || step.ToolName != "" {
				name := step.ToolName
				if name == "" {
					name = step.Kind
				}
				parts.Tools = append(parts.Tools, nativeToolStep{
					Name:    name,
					Input:   step.ToolInput,
					Output:  step.ToolOutput,
					IsError: step.ToolError,
				})
			}
			for _, id := range step.SubagentIDs {
				if id != "" && !seenSub[id] {
					seenSub[id] = true
					parts.SubagentIDs = append(parts.SubagentIDs, id)
				}
			}
		}
	} else if len(turn.Tools) > 0 {
		for _, tool := range turn.Tools {
			parts.Tools = append(parts.Tools, nativeToolStep{
				Name:    tool.Name,
				Input:   tool.Input,
				Output:  tool.Output,
				IsError: tool.IsError,
			})
		}
	}
	parts.Thinking = strings.Join(thinkBlocks, "\n\n")
	return parts
}
