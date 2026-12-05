package nativeui

/**
 * [INPUT]: 依赖 ChatBridgeState / chatsession.ChatTurn / ui.ListState / ui/markdown.Options
 * [OUTPUT]: nativeChatState（原生 Chat View 与 Composer 的全部瞬态 UI 状态）、matchNativeComposerTrigger（/ $ @ 触发器）、shortNativeModelName、splitChatTurnParts（Thinking 与 Tool calls 严格分离）
 * [POS]: 桌面端 MyGo 原生 Chat View & Composer 的状态与纯投影层；不持有第二套会话运行时，权威状态仍归 Shell + ChatBridge
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/thewei/solco/internal/chatsession"
)

type nativePastedSnippet struct {
	ID    int
	Text  string
	Lines int
}

type nativeChatState struct {
	list                ui.ListState
	scroll              ui.ScrollState
	lastConvID          string
	initialScrolledConv string
	lastTurnCount       int

	mdOpts  *markdown.Options
	mdDark  bool
	mdSerif bool

	drafts      map[string]string
	attachments map[string][]string

	catalog         ChatCatalog
	catalogProvider string
	catalogRoot     string
	catalogLoading  bool

	contextUsage        *ChatContextUsage
	contextUsageConv    string
	contextUsageTokens  int64
	contextUsageLoading bool
	contextCardOpen     bool

	fileHits         []string
	fileQuery        string
	fileQueryPending bool

	modelMenuOpen        bool
	modelSearchQuery     string
	effortMenuOpen       bool
	plusMenuOpen         bool
	selectedEffort       map[string]string
	menuPickIdx          int
	sugPickIdx           int
	lastSugKey           string
	sugDismissedDraft    string
	pendingCursorEndConv string
	composerFocused      map[string]bool
	composerBoxHeight    float32
	// composerTrailingW is the width of the toolbar's right cluster (token
	// estimate, context ring, Stop, Send) as last laid out: what the Model /
	// Effort chips must leave free (chat_native_chips.go).
	composerTrailingW float32

	promptHistory      map[string][]string
	historyCursor      map[string]int
	historySavedDraft  map[string]string
	historySearchOpen  bool
	historySearchQuery string
	pastedSnippets     map[string][]nativePastedSnippet
	nextPasteSeq       int
	expandedPasteID    int
	stashedDraft       map[string]string

	tasksOpen bool
	queueOpen bool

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
	if nc.selectedEffort == nil {
		nc.selectedEffort = map[string]string{}
	}
	if nc.composerFocused == nil {
		nc.composerFocused = map[string]bool{}
	}
	if nc.promptHistory == nil {
		nc.promptHistory = map[string][]string{}
	}
	if nc.historyCursor == nil {
		nc.historyCursor = map[string]int{}
	}
	if nc.historySavedDraft == nil {
		nc.historySavedDraft = map[string]string{}
	}
	if nc.pastedSnippets == nil {
		nc.pastedSnippets = map[string][]nativePastedSnippet{}
	}
	if nc.stashedDraft == nil {
		nc.stashedDraft = map[string]string{}
	}
}

// closeComposerPopovers enforces the one-open-surface rule across all floating
// composer popovers (Model, Effort, Plus, History search, Context card).
func (nc *nativeChatState) closeComposerPopovers() {
	nc.modelMenuOpen = false
	nc.modelSearchQuery = ""
	nc.effortMenuOpen = false
	nc.plusMenuOpen = false
	nc.historySearchOpen = false
	nc.historySearchQuery = ""
	nc.contextCardOpen = false
}

func (nc *nativeChatState) addPastedSnippet(convID, text string) {
	nc.ensureMaps()
	nc.nextPasteSeq++
	lines := strings.Count(text, "\n") + 1
	nc.pastedSnippets[convID] = append(nc.pastedSnippets[convID], nativePastedSnippet{
		ID:    nc.nextPasteSeq,
		Text:  text,
		Lines: lines,
	})
}

func (nc *nativeChatState) removePastedSnippet(convID string, id int) {
	nc.ensureMaps()
	cur := nc.pastedSnippets[convID]
	out := cur[:0]
	for _, s := range cur {
		if s.ID != id {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		delete(nc.pastedSnippets, convID)
		return
	}
	nc.pastedSnippets[convID] = out
}

func (nc *nativeChatState) stashDraft(convID string) bool {
	nc.ensureMaps()
	cur := strings.TrimSpace(nc.drafts[convID])
	if cur == "" {
		return false
	}
	nc.stashedDraft[convID] = nc.drafts[convID]
	delete(nc.drafts, convID)
	return true
}

func (nc *nativeChatState) restoreStashedDraft(convID string) bool {
	nc.ensureMaps()
	stashed, ok := nc.stashedDraft[convID]
	if !ok || strings.TrimSpace(stashed) == "" {
		return false
	}
	nc.drafts[convID] = stashed
	delete(nc.stashedDraft, convID)
	return true
}

const (
	longPasteMinLines = 15
	longPasteMinBytes = 1200
)

// extractLongPaste detects a large single-frame paste into the composer and
// extracts the pasted chunk so it can be folded into a compact chip instead of
// flooding the textarea (1:1 with Claude Code's [Pasted text #N +M lines]).
func extractLongPaste(prev, next string) (remaining, pasted string, ok bool) {
	delta := len(next) - len(prev)
	if delta < 200 {
		return next, "", false
	}
	// Find longest common prefix & suffix (UTF-8 safe via byte scan + rune clamp).
	p := 0
	for p < len(prev) && p < len(next) && prev[p] == next[p] {
		p++
	}
	// p == len(prev) when the paste lands at the end of the draft: nothing to clamp.
	for p > 0 && p < len(prev) && !utf8.RuneStart(prev[p]) {
		p--
	}
	sPrev := len(prev)
	sNext := len(next)
	for sPrev > p && sNext > p && prev[sPrev-1] == next[sNext-1] {
		sPrev--
		sNext--
	}
	for sPrev < len(prev) && !utf8.RuneStart(prev[sPrev]) {
		sPrev++
		sNext++
	}
	if sNext <= p {
		return next, "", false
	}
	inserted := next[p:sNext]
	lines := strings.Count(inserted, "\n") + 1
	if lines < longPasteMinLines && len(inserted) < longPasteMinBytes {
		return next, "", false
	}
	rem := prev[:p] + prev[sPrev:]
	return rem, inserted, true
}

// filterPromptHistory returns matching prompts newest-first, deduplicated,
// filtered by case-insensitive substring query (for Ctrl+R fuzzy search).
func filterPromptHistory(items []string, query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	seen := map[string]bool{}
	var out []string
	for i := len(items) - 1; i >= 0; i-- {
		txt := strings.TrimSpace(items[i])
		if txt == "" || seen[txt] {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(txt), q) {
			continue
		}
		seen[txt] = true
		out = append(out, txt)
		if len(out) >= 30 {
			break
		}
	}
	return out
}

// composerInputMode classifies special TUI prompt prefixes:
// "!!" -> local-only shell (Pi), "!" -> shell-to-context (Claude/Pi/agy),
// "/btw" -> non-blocking side question (Claude Code).
func composerInputMode(draft string) string {
	trimmed := strings.TrimLeft(draft, " \t")
	if strings.HasPrefix(trimmed, "!!") {
		return "shell-local"
	}
	if strings.HasPrefix(trimmed, "!") {
		return "shell"
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "/btw ") || strings.EqualFold(strings.TrimSpace(trimmed), "/btw") {
		return "btw"
	}
	return ""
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
			ShareSelection: false,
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

// nativeTurnSegment represents one contiguous chronological segment in an
// assistant turn (1:1 mirror of Web turn.tsx segments(): thinking, tools,
// agents, and text never merge across kinds).
type nativeTurnSegment struct {
	Kind        string // "thinking" | "tools" | "agents" | "text"
	At          int
	Thinking    []string
	Tools       []nativeToolStep
	SubagentIDs []string
	Text        string
}

// buildChatTurnSegments projects a ChatTurn's steps in chronological order,
// aggregating ONLY consecutive same-kind steps while strictly keeping
// Thinking and Tool calls in separate segments.
func buildChatTurnSegments(turn chatsession.ChatTurn, subMap map[string]chatsession.SubagentCard) []nativeTurnSegment {
	var out []nativeTurnSegment

	if len(turn.Steps) == 0 {
		if turn.Thinking != nil && strings.TrimSpace(*turn.Thinking) != "" {
			out = append(out, nativeTurnSegment{
				Kind:     "thinking",
				At:       0,
				Thinking: []string{strings.TrimSpace(*turn.Thinking)},
			})
		}
		if len(turn.Tools) > 0 {
			tools := make([]nativeToolStep, 0, len(turn.Tools))
			for _, tool := range turn.Tools {
				tools = append(tools, nativeToolStep{
					Name:    tool.Name,
					Input:   tool.Input,
					Output:  tool.Output,
					IsError: tool.IsError,
				})
			}
			out = append(out, nativeTurnSegment{Kind: "tools", At: 1, Tools: tools})
		}
		prose := strings.TrimSpace(turn.Narration)
		if prose == "" {
			prose = strings.TrimSpace(turn.Text)
		}
		if prose != "" {
			out = append(out, nativeTurnSegment{Kind: "text", At: 2, Text: prose})
		}
		return out
	}

	var curThink *nativeTurnSegment
	var curTools *nativeTurnSegment
	var curAgents *nativeTurnSegment
	hasThink := false
	hasText := false

	for idx, step := range turn.Steps {
		var spawned []string
		if step.Kind == "tool" || step.ToolName != "" {
			for _, id := range step.SubagentIDs {
				if id == "" {
					continue
				}
				if subMap == nil {
					spawned = append(spawned, id)
				} else if _, ok := subMap[id]; ok {
					spawned = append(spawned, id)
				}
			}
		}
		if len(spawned) > 0 {
			curThink = nil
			curTools = nil
			if curAgents == nil {
				out = append(out, nativeTurnSegment{Kind: "agents", At: idx})
				curAgents = &out[len(out)-1]
			}
			for _, id := range spawned {
				dup := false
				for _, ex := range curAgents.SubagentIDs {
					if ex == id {
						dup = true
						break
					}
				}
				if !dup {
					curAgents.SubagentIDs = append(curAgents.SubagentIDs, id)
				}
			}
			continue
		}

		if step.Kind == "thinking" {
			curTools = nil
			curAgents = nil
			txt := strings.TrimSpace(step.Text)
			if txt == "" {
				continue
			}
			hasThink = true
			if curThink == nil {
				out = append(out, nativeTurnSegment{Kind: "thinking", At: idx})
				curThink = &out[len(out)-1]
			}
			curThink.Thinking = append(curThink.Thinking, txt)
			continue
		}

		if step.Kind == "tool" || step.ToolName != "" {
			curThink = nil
			curAgents = nil
			name := step.ToolName
			if name == "" {
				name = step.Kind
			}
			if curTools == nil {
				out = append(out, nativeTurnSegment{Kind: "tools", At: idx})
				curTools = &out[len(out)-1]
			}
			curTools.Tools = append(curTools.Tools, nativeToolStep{
				Name:    name,
				Input:   step.ToolInput,
				Output:  step.ToolOutput,
				IsError: step.ToolError,
			})
			continue
		}

		curThink = nil
		curTools = nil
		curAgents = nil
		txt := strings.TrimSpace(step.Text)
		if txt != "" {
			hasText = true
			out = append(out, nativeTurnSegment{Kind: "text", At: idx, Text: txt})
		}
	}

	if !hasThink && turn.Thinking != nil && strings.TrimSpace(*turn.Thinking) != "" {
		out = append([]nativeTurnSegment{{
			Kind:     "thinking",
			At:       -1,
			Thinking: []string{strings.TrimSpace(*turn.Thinking)},
		}}, out...)
	}
	if !hasText {
		prose := strings.TrimSpace(turn.Narration)
		if prose == "" {
			prose = strings.TrimSpace(turn.Text)
		}
		if prose != "" {
			out = append(out, nativeTurnSegment{Kind: "text", At: len(turn.Steps), Text: prose})
		}
	}
	return out
}

func chatToolCategory(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "todo") || strings.Contains(lower, "plan") || strings.Contains(lower, "update_steps"):
		return "plan"
	case lower == "wait_agent" || lower == "close_agent" || lower == "resume_agent" ||
		lower == "manage_task" || lower == "define_subagent" || lower == "manage_subagents":
		return "step"
	case lower == "swarm" || lower == "run_workflow" ||
		strings.Contains(lower, "task") || strings.Contains(lower, "agent") ||
		strings.Contains(lower, "dispatch") || strings.Contains(lower, "spawn"):
		return "agent"
	case strings.Contains(lower, "web") || strings.Contains(lower, "fetch") ||
		strings.Contains(lower, "http") || strings.Contains(lower, "browse"):
		return "web"
	case strings.Contains(lower, "edit") || strings.Contains(lower, "write") ||
		strings.Contains(lower, "patch") || strings.Contains(lower, "apply") ||
		strings.Contains(lower, "replace") || strings.Contains(lower, "delete"):
		return "edit"
	case strings.Contains(lower, "read") || strings.Contains(lower, "view") || strings.Contains(lower, "open"):
		return "read"
	case strings.Contains(lower, "grep") || strings.Contains(lower, "glob") ||
		strings.Contains(lower, "search") || strings.Contains(lower, "find") || strings.Contains(lower, "list"):
		return "search"
	case strings.Contains(lower, "bash") || strings.Contains(lower, "command") ||
		strings.Contains(lower, "exec") || strings.Contains(lower, "shell") ||
		strings.Contains(lower, "terminal") || strings.Contains(lower, "run") || strings.Contains(lower, "cmd"):
		return "command"
	default:
		return "step"
	}
}

func chatToolVerb(cat string) string {
	switch cat {
	case "read":
		return "Read"
	case "search":
		return "Searched"
	case "edit":
		return "Edited"
	case "command":
		return "Ran"
	case "web":
		return "Fetched"
	case "agent":
		return "Delegated"
	case "plan":
		return "Updated"
	default:
		return "Used"
	}
}

// chatToolGroupSummary builds a compact summary for a contiguous tools segment,
// aggregating repeated operations (e.g. "3 tool calls · Read ×2, Ran").
func chatToolGroupSummary(tools []nativeToolStep) string {
	if len(tools) == 0 {
		return ""
	}
	if len(tools) == 1 {
		return "1 tool call · " + tools[0].Name
	}
	type verbCount struct {
		verb  string
		count int
	}
	var order []verbCount
	index := map[string]int{}
	for _, tool := range tools {
		v := chatToolVerb(chatToolCategory(tool.Name))
		if i, ok := index[v]; ok {
			order[i].count++
		} else {
			index[v] = len(order)
			order = append(order, verbCount{verb: v, count: 1})
		}
	}
	parts := make([]string, 0, min(3, len(order)))
	for i, vc := range order {
		if i >= 3 {
			break
		}
		if vc.count > 1 {
			parts = append(parts, fmt.Sprintf("%s ×%d", vc.verb, vc.count))
		} else {
			parts = append(parts, vc.verb)
		}
	}
	return fmt.Sprintf("%d tool calls · %s", len(tools), strings.Join(parts, ", "))
}

// activeCatalogEfforts returns the thinking-effort options for the active
// model (model-specific efforts win over catalog-level defaults).
func activeCatalogEfforts(cat ChatCatalog, currentModel string) []ChatCatalogEffort {
	if currentModel != "" {
		for _, m := range cat.Models {
			if m.ID == currentModel || strings.HasSuffix(m.ID, "/"+currentModel) || strings.HasPrefix(currentModel, m.ID+" (") {
				if len(m.Efforts) > 0 {
					return m.Efforts
				}
				break
			}
		}
	}
	return cat.Efforts
}

// currentEffortLabel derives the display label for the standalone Thinking
// Effort button from the current model string or last selected effort.
func currentEffortLabel(efforts []ChatCatalogEffort, currentModel, remembered string) string {
	if currentModel != "" {
		for _, eff := range efforts {
			if eff.Send == "/model "+currentModel || strings.Contains(currentModel, "("+eff.Label+")") {
				return eff.Label
			}
		}
	}
	if remembered != "" {
		for _, eff := range efforts {
			if eff.Label == remembered {
				return remembered
			}
		}
	}
	if len(efforts) > 0 {
		return "Effort"
	}
	return ""
}

// catalogHasCompact reports whether the bound agent exposes a /compact command.
func catalogHasCompact(cat ChatCatalog) bool {
	for _, cmd := range cat.Commands {
		if strings.EqualFold(strings.TrimSpace(cmd.Name), "/compact") ||
			strings.EqualFold(strings.TrimSpace(cmd.Insert), "/compact") {
			return true
		}
	}
	return false
}
