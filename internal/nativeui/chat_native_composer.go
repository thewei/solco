package nativeui

/**
 * [INPUT]: 依赖 ChatBridgeState、nativeChatState、chat_native_style.go、ChatBridge（Catalog/ContextUsage/ListFiles/PickAttachment/Send/InterruptAndSend/Stop/SwitchModel）、controls.go（composerTextArea）
 * [OUTPUT]: Shell.renderNativeChatComposer（1:1 复刻 Web 胶囊 Composer：焦点自适应高度、上下文进度圆环+.ctxcard+/compact、模型+独立思考程度切换器与键盘导航、/ $ @ 补全键盘导航）、Shell.ensureNativeChatCatalog、Shell.ensureNativeChatFiles、Shell.ensureNativeContextUsage
 * [POS]: 桌面端 MyGo 原生 Composer 实现，1:1 对齐原 frontend/src/chat.css (.composer/.cmp/.cbar/.send/.completions/.ringbtn/.ctxcard) 与 context.tsx
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agentcatalog"
	"github.com/thewei/solco/internal/chatattach"
	"github.com/thewei/solco/internal/history"
)

func (s *Shell) ensureNativeChatCatalog(provider, root string) {
	nc := &s.nativeChat
	if provider == "" || nc.catalogLoading {
		return
	}
	if nc.catalogProvider == provider && nc.catalogRoot == root {
		return
	}
	nc.catalogLoading = true
	nc.catalogProvider = provider
	nc.catalogRoot = root
	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cat, err := bridge.Catalog(ctx)
		s.applyOnWindow(func() {
			nc.catalogLoading = false
			if err == nil {
				nc.catalog = cat
			}
		})
	})
}

func (s *Shell) ensureNativeContextUsage(convID string, used int64) {
	nc := &s.nativeChat
	if used <= 0 || nc.contextUsageLoading {
		return
	}
	if nc.contextUsage != nil && nc.contextUsageConv == convID && nc.contextUsageTokens == used {
		return
	}
	nc.contextUsageLoading = true
	nc.contextUsageConv = convID
	nc.contextUsageTokens = used
	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		usage, err := bridge.ContextUsage(ctx)
		s.applyOnWindow(func() {
			nc.contextUsageLoading = false
			if err == nil {
				u := usage
				nc.contextUsage = &u
			}
		})
	})
}

func (s *Shell) ensureNativeChatFiles(query string) {
	nc := &s.nativeChat
	if nc.fileQueryPending && nc.fileQuery == query {
		return
	}
	if !nc.fileQueryPending && nc.fileQuery == query && len(nc.fileHits) > 0 {
		return
	}
	nc.fileQuery = query
	nc.fileQueryPending = true
	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hits, _ := bridge.ListFiles(ctx, query)
		s.applyOnWindow(func() {
			if nc.fileQuery != query {
				return
			}
			nc.fileQueryPending = false
			if len(hits) > 12 {
				hits = hits[:12]
			}
			nc.fileHits = hits
		})
	})
}

type nativeSuggestion struct {
	Label  string
	Detail string
	Insert string
}

func (s *Shell) nativeComposerSuggestions(trigger *nativeComposerTrigger) []nativeSuggestion {
	if trigger == nil {
		return nil
	}
	nc := &s.nativeChat
	q := strings.ToLower(trigger.Query)
	if trigger.Kind == "at" {
		s.ensureNativeChatFiles(trigger.Query)
		out := make([]nativeSuggestion, 0, len(nc.fileHits)+8)
		seen := map[string]bool{}
		addFile := func(p, detail string) {
			if p == "" || seen[p] || len(out) >= 14 {
				return
			}
			if q != "" && !strings.Contains(strings.ToLower(p), q) {
				return
			}
			seen[p] = true
			ins := "@" + p + " "
			if strings.ContainsAny(p, " \t") {
				ins = fmt.Sprintf(`@"%s" `, p)
			}
			out = append(out, nativeSuggestion{Label: p, Detail: detail, Insert: ins})
		}
		// Prioritize currently modified Git files first (Cursor / Claude Code UX)
		if s.git != nil {
			for _, f := range s.git.snapshot.Files {
				addFile(f.Path, "changed")
			}
		}
		for _, p := range nc.fileHits {
			addFile(p, "")
		}
		return out
	}
	var pool []ChatCatalogEntry
	if trigger.Kind == "dollar" {
		pool = nc.catalog.Skills
	} else {
		pool = append(pool, nc.catalog.Commands...)
		pool = append(pool, nc.catalog.Skills...)
	}
	var out []nativeSuggestion
	for _, entry := range pool {
		if q != "" && !strings.Contains(strings.ToLower(entry.Name), q) && !strings.Contains(strings.ToLower(entry.Insert), q) {
			continue
		}
		out = append(out, nativeSuggestion{
			Label:  entry.Name,
			Detail: entry.Detail,
			Insert: entry.Insert + " ",
		})
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func (s *Shell) submitNativeChat(convID string, interrupt bool) {
	nc := &s.nativeChat
	if nc.sending {
		return
	}
	attachments := nc.attachmentsFor(convID)
	snippets := nc.pastedSnippets[convID]
	var parts []string
	for _, p := range attachments {
		if strings.ContainsAny(p, " \t") {
			parts = append(parts, fmt.Sprintf(`@"%s"`, p))
		} else {
			parts = append(parts, "@"+p)
		}
	}
	body := strings.TrimSpace(nc.draftFor(convID))
	if body != "" {
		parts = append(parts, body)
	}
	for _, snip := range snippets {
		if t := strings.TrimSpace(snip.Text); t != "" {
			parts = append(parts, t)
		}
	}
	payload := strings.TrimSpace(strings.Join(parts, "\n\n"))
	if len(snippets) == 0 {
		payload = strings.TrimSpace(strings.Join(parts, " "))
	}
	if payload == "" {
		return
	}
	nc.sending = true
	nc.composerError = ""
	if body != "" {
		hist := nc.promptHistory[convID]
		if len(hist) == 0 || hist[len(hist)-1] != body {
			nc.promptHistory[convID] = append(hist, body)
		}
	}
	delete(nc.historyCursor, convID)
	delete(nc.historySavedDraft, convID)
	nc.setDraft(convID, "")
	delete(nc.attachments, convID)
	delete(nc.pastedSnippets, convID)
	nc.expandedPasteID = 0
	// Snap timeline to bottom immediately when the user sends a prompt.
	nc.scroll.Y = math.MaxFloat32
	nc.list.ScrollToEnd()
	// Auto-restore any stashed draft (Ctrl+S) after sending the interrupting prompt.
	nc.restoreStashedDraft(convID)

	// If a KindTerminal command (e.g. /config, /resume, /mcp, /permissions) is
	// submitted from TUI Composer, yield keyboard focus to terminal.View so the
	// user can immediately navigate the TUI's interactive menu.
	provider, _ := s.chatProvider()
	if agentcatalog.Classify(provider, payload) == agentcatalog.KindTerminal {
		s.tuiComposer.focused = false
	}

	// /btw side questions go straight to the pane even while the agent is working
	// (Claude Code handles /btw without interrupting tool execution or queuing).
	if composerInputMode(body) == "btw" && s.runtime != nil && s.chatPaneID != "" {
		paneID := s.chatPaneID
		instance := s.activeInstance
		s.dispatch(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := s.runtime.SendPaneInput(ctx, instance, paneID, payload, []string{"enter"})
			s.applyOnWindow(func() {
				nc.sending = false
				if err != nil {
					nc.composerError = err.Error()
					nc.setDraft(convID, body)
				}
			})
		})
		return
	}

	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatPromptTimeout)
		defer cancel()
		var err error
		if interrupt {
			_, err = bridge.InterruptAndSend(ctx, payload)
		} else {
			_, err = bridge.Send(ctx, payload)
		}
		s.applyOnWindow(func() {
			nc.sending = false
			if err != nil {
				nc.composerError = err.Error()
				nc.setDraft(convID, body)
			}
		})
	})
}

const (
	composerHeightUnfocused float32 = 26
	composerHeightFocused   float32 = 48
	composerHeightMax       float32 = 200
)

// composerInputHeight implements focus-aware auto-growing height:
// unfocused & single-line stays compact (26pt); focused expands to ~2 lines (48pt);
// multi-line input grows dynamically up to a fixed 200pt cap (scrolls internally past cap).
func composerInputHeight(draft string, focused bool) float32 {
	lines := strings.Count(draft, "\n") + 1
	if len(draft) > 80 {
		est := len(draft)/68 + 1
		if est > lines {
			lines = est
		}
	}
	minH := composerHeightUnfocused
	if focused {
		minH = composerHeightFocused
	}
	h := float32(lines) * 24
	if h < minH {
		h = minH
	}
	if h > composerHeightMax {
		h = composerHeightMax
	}
	return h
}

func (s *Shell) applyNativeModelChoice(model ChatCatalogModel) {
	nc := &s.nativeChat
	nc.modelMenuOpen = false
	if model.Pick != "" {
		s.sendChatText(model.Pick)
		return
	}
	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := bridge.SwitchModel(ctx, model.ID)
		if err != nil {
			s.applyOnWindow(func() { nc.composerError = err.Error() })
		}
	})
}

func (s *Shell) applyNativeEffortChoice(convID string, eff ChatCatalogEffort) {
	nc := &s.nativeChat
	nc.ensureMaps()
	nc.effortMenuOpen = false
	nc.selectedEffort[convID] = eff.Label
	s.sendChatText(eff.Send)
}

// tuiComposerInputHeight sizes the TUI overlay textarea tightly to fit inside
// the Agent TUI's own bottom composer height (tuiTargetH) without eating into
// the Agent's main output above, expanding upward only when typing multi-line text.
func tuiComposerInputHeight(draft string, focused bool, tuiTargetH float32) float32 {
	lines := strings.Count(draft, "\n") + 1
	if len(draft) > 100 {
		est := len(draft)/88 + 1
		if est > lines {
			lines = est
		}
	}
	baseH := float32(22)
	if focused {
		baseH = 26
		if tuiTargetH > 68 {
			avail := tuiTargetH - 46
			if avail > baseH {
				baseH = avail
			}
			if baseH > 38 {
				baseH = 38
			}
		}
	}
	h := float32(lines) * 22
	if h < baseH {
		h = baseH
	}
	if h > 160 {
		h = 160
	}
	return h
}

// composerPromptHistoryList merges the conversation's sent user turns with
// locally submitted prompts (newest last, deduplicated adjacent entries).
func (s *Shell) composerPromptHistoryList(convID string, state ChatBridgeState) []string {
	var out []string
	push := func(text string) {
		t := strings.TrimSpace(text)
		if t == "" {
			return
		}
		if len(out) > 0 && out[len(out)-1] == t {
			return
		}
		out = append(out, t)
	}
	for _, turn := range state.Turns {
		if turn.User {
			push(turn.Text)
		}
	}
	for _, item := range s.nativeChat.promptHistory[convID] {
		push(item)
	}
	return out
}

func filteredCatalogModels(models []ChatCatalogModel, query string) []ChatCatalogModel {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return models
	}
	out := make([]ChatCatalogModel, 0, len(models))
	for _, m := range models {
		if strings.Contains(strings.ToLower(m.ID), q) {
			out = append(out, m)
		}
	}
	return out
}

type nativePlusAction struct {
	Label  string
	Detail string
	Run    func()
}

func (s *Shell) nativePlusActions(convID string, state ChatBridgeState) []nativePlusAction {
	nc := &s.nativeChat
	var items []nativePlusAction
	if state.Features.Attach {
		items = append(items, nativePlusAction{
			Label:  "Attach file or image…",
			Detail: "⌘V pastes clipboard image",
			Run: func() {
				nc.plusMenuOpen = false
				bridge := NewChatBridge(s)
				s.dispatch(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					path, err := bridge.PickAttachment(ctx)
					s.applyOnWindow(func() {
						if err != nil {
							nc.composerError = err.Error()
							return
						}
						if path != "" {
							nc.addAttachment(convID, path)
						}
					})
				})
			},
		})
	}
	if s.git != nil && len(s.git.snapshot.Files) > 0 {
		files := s.git.snapshot.Files
		n := len(files)
		items = append(items, nativePlusAction{
			Label:  fmt.Sprintf("Mention changed files (%d)", n),
			Detail: "insert @paths",
			Run: func() {
				nc.plusMenuOpen = false
				limit := min(n, 8)
				var toks []string
				for i := 0; i < limit; i++ {
					p := files[i].Path
					if strings.ContainsAny(p, " \t") {
						toks = append(toks, fmt.Sprintf(`@"%s"`, p))
					} else {
						toks = append(toks, "@"+p)
					}
				}
				cur := nc.draftFor(convID)
				if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
					cur += " "
				}
				nc.setDraft(convID, cur+strings.Join(toks, " ")+" ")
			},
		})
	}
	if len(nc.catalog.Commands) > 0 {
		items = append(items, nativePlusAction{
			Label:  "Commands",
			Detail: fmt.Sprintf("%d available · /", len(nc.catalog.Commands)),
			Run: func() {
				nc.plusMenuOpen = false
				cur := nc.draftFor(convID)
				if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
					cur += " "
				}
				nc.setDraft(convID, cur+"/")
				nc.sugDismissedDraft = ""
			},
		})
	}
	if len(nc.catalog.Skills) > 0 {
		lead := "/"
		if strings.HasPrefix(nc.catalog.Skills[0].Name, "$") {
			lead = "$"
		}
		items = append(items, nativePlusAction{
			Label:  "Skills",
			Detail: fmt.Sprintf("%d available · %s", len(nc.catalog.Skills), lead),
			Run: func() {
				nc.plusMenuOpen = false
				cur := nc.draftFor(convID)
				if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
					cur += " "
				}
				nc.setDraft(convID, cur+lead)
				nc.sugDismissedDraft = ""
			},
		})
	}
	items = append(items, nativePlusAction{
		Label:  "Prompt history",
		Detail: "Ctrl+R",
		Run: func() {
			nc.plusMenuOpen = false
			nc.historySearchOpen = true
			nc.historySearchQuery = ""
			nc.menuPickIdx = 0
		},
	})
	items = append(items, nativePlusAction{
		Label:  "Edit in external editor",
		Detail: "Ctrl+G",
		Run: func() {
			nc.plusMenuOpen = false
			s.openDraftInExternalEditor(convID)
		},
	})
	if strings.TrimSpace(nc.draftFor(convID)) != "" {
		items = append(items, nativePlusAction{
			Label:  "Stash current draft",
			Detail: "Ctrl+S",
			Run: func() {
				nc.plusMenuOpen = false
				nc.stashDraft(convID)
			},
		})
	}
	if catalogHasCompact(nc.catalog) && state.Disposition == "ready" {
		items = append(items, nativePlusAction{
			Label:  "Compact conversation",
			Detail: "/compact",
			Run: func() {
				nc.plusMenuOpen = false
				s.sendChatText("/compact")
			},
		})
	}
	return items
}

// estimateDraftTokens returns a rough token count (~4 chars/token, ~1.5 CJK
// runes/token) for the current draft plus any folded paste snippets.
func estimateDraftTokens(draft string, snippets []nativePastedSnippet) int {
	totalChars := utf8.RuneCountInString(draft)
	for _, s := range snippets {
		totalChars += utf8.RuneCountInString(s.Text)
	}
	if totalChars < 400 {
		return 0
	}
	return max(1, totalChars/4)
}

// formatQuotedReply formats a turn's prose as a compact Markdown blockquote
// for quoting back into the composer.
func formatQuotedReply(prose string) string {
	prose = strings.TrimSpace(prose)
	if prose == "" {
		return ""
	}
	lines := strings.Split(prose, "\n")
	if len(lines) > 6 {
		lines = append(lines[:6], "…")
	}
	for i, l := range lines {
		if len(l) > 120 {
			l = l[:120] + "…"
		}
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n") + "\n\n"
}

// openDraftInExternalEditor writes the current draft to a temp Markdown file,
// opens it in $VISUAL / $EDITOR (or macOS default text editor with -W), and
// reloads the edited content back into the composer on close (Ctrl+G).
func (s *Shell) openDraftInExternalEditor(convID string) {
	nc := &s.nativeChat
	initial := nc.draftFor(convID)
	s.dispatch(func() {
		f, err := os.CreateTemp("", "solco-prompt-*.md")
		if err != nil {
			return
		}
		path := f.Name()
		_, _ = f.WriteString(initial)
		_ = f.Close()
		defer func() { _ = os.Remove(path) }()

		var cmd *exec.Cmd
		editor := strings.TrimSpace(os.Getenv("VISUAL"))
		if editor == "" {
			editor = strings.TrimSpace(os.Getenv("EDITOR"))
		}
		if editor != "" {
			parts := strings.Fields(editor)
			args := append(parts[1:], path)
			cmd = exec.Command(parts[0], args...)
		} else if runtime.GOOS == "darwin" {
			cmd = exec.Command("open", "-W", "-t", path)
		} else {
			return
		}
		if err := cmd.Run(); err != nil {
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		edited := strings.TrimRight(string(data), "\r\n")
		s.applyOnWindow(func() {
			nc.setDraft(convID, edited)
		})
	})
}

func (s *Shell) resolveComposerSuggestions(draft string) (*nativeComposerTrigger, []nativeSuggestion) {
	nc := &s.nativeChat
	if nc.sugDismissedDraft != "" && nc.sugDismissedDraft != draft {
		nc.sugDismissedDraft = ""
	}
	var trigger *nativeComposerTrigger
	var suggestions []nativeSuggestion
	if nc.sugDismissedDraft != draft {
		trigger = matchNativeComposerTrigger(draft)
		suggestions = s.nativeComposerSuggestions(trigger)
	}
	sugKey := ""
	if trigger != nil {
		sugKey = fmt.Sprintf("%s:%d:%s", trigger.Kind, trigger.Start, trigger.Query)
	}
	if sugKey != nc.lastSugKey {
		nc.lastSugKey = sugKey
		nc.sugPickIdx = 0
	}
	if len(suggestions) > 0 && (nc.sugPickIdx < 0 || nc.sugPickIdx >= len(suggestions)) {
		nc.sugPickIdx = 0
	}
	return trigger, suggestions
}

// handleNativeComposerMenuKey routes navigation/confirm/dismiss keys for any
// currently open composer popover (model, effort, plus, history search, context).
func (s *Shell) handleNativeComposerMenuKey(convID string, state ChatBridgeState, efforts []ChatCatalogEffort, key ui.Key, mods ui.Modifiers) bool {
	if mods != 0 {
		return false
	}
	nc := &s.nativeChat
	switch {
	case nc.modelMenuOpen:
		filteredModels := filteredCatalogModels(nc.catalog.Models, nc.modelSearchQuery)
		hasPicker := nc.catalog.ModelPicker != "" && len(nc.catalog.Models) == 0
		total := len(filteredModels)
		if hasPicker {
			total++
		}
		handled := false
		if total > 0 {
			if nc.menuPickIdx < 0 || nc.menuPickIdx >= total {
				nc.menuPickIdx = 0
			}
			switch key {
			case ui.KeyDown:
				nc.menuPickIdx = (nc.menuPickIdx + 1) % total
				handled = true
			case ui.KeyUp:
				nc.menuPickIdx = (nc.menuPickIdx - 1 + total) % total
				handled = true
			case ui.KeyEnter:
				handled = true
				if hasPicker && nc.menuPickIdx == 0 {
					nc.modelMenuOpen = false
					nc.modelSearchQuery = ""
					s.sendChatText(nc.catalog.ModelPicker)
				} else {
					idx := nc.menuPickIdx
					if hasPicker {
						idx--
					}
					if idx >= 0 && idx < len(filteredModels) {
						nc.modelSearchQuery = ""
						s.applyNativeModelChoice(filteredModels[idx])
					}
				}
			}
		}
		if key == ui.KeyEscape {
			nc.modelMenuOpen = false
			nc.modelSearchQuery = ""
			handled = true
		}
		return handled
	case nc.effortMenuOpen:
		total := len(efforts)
		handled := false
		if total > 0 {
			if nc.menuPickIdx < 0 || nc.menuPickIdx >= total {
				nc.menuPickIdx = 0
			}
			switch key {
			case ui.KeyDown:
				nc.menuPickIdx = (nc.menuPickIdx + 1) % total
				handled = true
			case ui.KeyUp:
				nc.menuPickIdx = (nc.menuPickIdx - 1 + total) % total
				handled = true
			case ui.KeyEnter:
				handled = true
				s.applyNativeEffortChoice(convID, efforts[nc.menuPickIdx])
			}
		}
		if key == ui.KeyEscape {
			nc.effortMenuOpen = false
			handled = true
		}
		return handled
	case nc.plusMenuOpen:
		actions := s.nativePlusActions(convID, state)
		total := len(actions)
		handled := false
		if total > 0 {
			if nc.menuPickIdx < 0 || nc.menuPickIdx >= total {
				nc.menuPickIdx = 0
			}
			switch key {
			case ui.KeyDown:
				nc.menuPickIdx = (nc.menuPickIdx + 1) % total
				handled = true
			case ui.KeyUp:
				nc.menuPickIdx = (nc.menuPickIdx - 1 + total) % total
				handled = true
			case ui.KeyEnter:
				handled = true
				actions[nc.menuPickIdx].Run()
			}
		}
		if key == ui.KeyEscape {
			nc.plusMenuOpen = false
			handled = true
		}
		return handled
	case nc.historySearchOpen:
		matches := filterPromptHistory(s.composerPromptHistoryList(convID, state), nc.historySearchQuery)
		total := len(matches)
		handled := false
		if total > 0 {
			if nc.menuPickIdx < 0 || nc.menuPickIdx >= total {
				nc.menuPickIdx = 0
			}
			switch key {
			case ui.KeyDown:
				nc.menuPickIdx = (nc.menuPickIdx + 1) % total
				handled = true
			case ui.KeyUp:
				nc.menuPickIdx = (nc.menuPickIdx - 1 + total) % total
				handled = true
			case ui.KeyEnter, ui.KeyTab:
				nc.setDraft(convID, matches[nc.menuPickIdx])
				nc.historySearchOpen = false
				nc.historySearchQuery = ""
				handled = true
			}
		}
		if key == ui.KeyEscape {
			nc.historySearchOpen = false
			nc.historySearchQuery = ""
			handled = true
		}
		return handled
	case nc.contextCardOpen:
		if key == ui.KeyEscape {
			nc.contextCardOpen = false
			return true
		}
	}
	return false
}

func (s *Shell) renderNativeChatComposer(c *ui.Context, state ChatBridgeState, compactOverlay bool) {
	s.renderNativeChatComposerWithOverlay(c, state, compactOverlay, 0)
}

func (s *Shell) renderNativeChatComposerWithOverlay(c *ui.Context, state ChatBridgeState, compactOverlay bool, tuiTargetH float32) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	nc.ensureMaps()

	convID := state.ConversationID
	if convID == "" {
		convID = state.PaneID
	}
	s.ensureNativeChatCatalog(state.Provider, state.Root)
	if state.ContextTokens != nil && *state.ContextTokens > 0 {
		s.ensureNativeContextUsage(convID, *state.ContextTokens)
	}

	draft := nc.draftFor(convID)
	trigger, suggestions := s.resolveComposerSuggestions(draft)

	efforts := activeCatalogEfforts(nc.catalog, state.Model)

	// Handle keyboard navigation for open popovers (model, effort, context card, autocomplete)
	popoverHandledKey := false
	if nc.modelMenuOpen || nc.effortMenuOpen || nc.plusMenuOpen || nc.historySearchOpen || nc.contextCardOpen {
		for _, key := range []ui.Key{ui.KeyDown, ui.KeyUp, ui.KeyEnter, ui.KeyTab, ui.KeyEscape} {
			if key == ui.KeyTab && !nc.historySearchOpen {
				continue
			}
			if c.Shortcut(0, key) && s.handleNativeComposerMenuKey(convID, state, efforts, key, 0) {
				popoverHandledKey = true
				draft = nc.draftFor(convID)
			}
		}
	} else if len(suggestions) > 0 && trigger != nil {
		if c.Shortcut(0, ui.KeyEscape) {
			nc.sugDismissedDraft = draft
			suggestions = nil
			popoverHandledKey = true
		}
	}

	hasUserTurn := false
	for _, turn := range state.Turns {
		if turn.User {
			hasUserTurn = true
			break
		}
	}
	placeholder := "Message…"
	if !hasUserTurn {
		placeholder = "@ file · / commands · $ skills"
	}

	isWorking := state.Disposition == "queue"
	attachments := nc.attachmentsFor(convID)
	snippets := nc.pastedSnippets[convID]
	canSend := !nc.sending && (strings.TrimSpace(draft) != "" || len(attachments) > 0 || len(snippets) > 0)

	padX := chatColPadX
	padTop := float32(6)
	padBottom := float32(14)
	if compactOverlay {
		padX = 6
		padTop = 2
		padBottom = 4
	}

	renderComposerInner := func() {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			if nc.composerError != "" {
				ui.Row(c).FillWidth().Padding(6, 10).Radius(8).Background(st.DangerBg).Children(func() {
					ui.Text(c, nc.composerError).FontSize(12).TextColor(st.Danger)
				})
			}

			// Stashed draft bar (Ctrl+S)
			if stashed := nc.stashedDraft[convID]; stashed != "" {
				preview := strings.TrimSpace(strings.ReplaceAll(stashed, "\n", " "))
				if len(preview) > 56 {
					preview = preview[:56] + "…"
				}
				stashBar := ui.Row(c.Key("stash-restore:"+convID)).FillWidth().Padding(4, 10).Gap(8).
					AlignItems(ui.Center).Radius(8).Background(st.Tint).Border(1, st.Hair)
				if stashBar.Hovered() {
					stashBar.Background(st.Tint2)
				}
				stashBar.Children(func() {
					ui.Text(c, "Stashed draft:").FontSize(11.5).FontWeight(WeightMedium).TextColor(st.Ink2).SingleLine()
					ui.Text(c, preview).FontSize(11.5).TextColor(st.Ink3).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					ui.Text(c, "Restore").FontSize(11.5).FontWeight(WeightMedium).TextColor(st.Link).SingleLine()
				})
				if stashBar.Clicked() {
					nc.restoreStashedDraft(convID)
					draft = nc.draftFor(convID)
				}
			}

			// Pill composer (.cmp): standard Chat uses 24px radius & 14 12 10 18 padding;
			// TUI overlay uses compact adaptive padding to match the Agent TUI's own box height.
			cmpRadius := chatComposerRadius
			cmpGap := float32(8)
			cmp := ui.Column(c.Key("cmp-box:" + convID)).FillWidth()
			if compactOverlay {
				cmpRadius = 16
				cmpGap = 4
				cmp.Padding(6, 10, 6, 12)
			} else {
				cmp.Padding(14, 12, 10, 18)
			}
			cmp.Gap(cmpGap).Radius(cmpRadius).Background(st.Panel).Border(1, st.Hair2)
			inputMode := composerInputMode(draft)
			if inputMode == "shell" || inputMode == "shell-local" {
				cmp.Border(1, st.Warn)
			} else if inputMode == "btw" {
				cmp.Border(1, st.Accent)
			}

			// Drag-and-drop files/images directly onto composer pill
			if dropped := cmp.DroppedFiles(); len(dropped) > 0 {
				for _, p := range dropped {
					if strings.TrimSpace(p) != "" {
						nc.addAttachment(convID, p)
					}
				}
				attachments = nc.attachmentsFor(convID)
				canSend = !nc.sending && (strings.TrimSpace(draft) != "" || len(attachments) > 0 || len(snippets) > 0)
			}

			cmp.Children(func() {
				// Attachment chips & folded long-paste chips
				if len(attachments) > 0 || len(snippets) > 0 {
					ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
						for _, path := range attachments {
							p := path
							base := filepath.Base(p)
							ui.Row(c.Key("att:"+p)).Padding(3, 6, 3, 10).Gap(6).AlignItems(ui.Center).
								Radius(chatPillRadius).Background(st.Tint2).Children(func() {
								ui.Icon(c, iconFile).Size(12, 12).TextColor(st.Ink3)
								ui.Text(c, base).FontSize(12).TextColor(st.Ink1).SingleLine()
								rm := ui.Row(c.Key("att-rm:" + p)).Width(18).Height(18).Radius(9).Center()
								if rm.Hovered() {
									rm.Background(st.Tint2)
								}
								rm.Children(func() {
									ui.Icon(c, iconClose).Size(11, 11).TextColor(st.Ink3)
								})
								if rm.Clicked() {
									nc.removeAttachment(convID, p)
								}
							})
						}
						for idx, snip := range snippets {
							sn := snip
							chip := ui.Row(c.Key(fmt.Sprintf("paste:%d", sn.ID))).Padding(3, 6, 3, 10).Gap(6).AlignItems(ui.Center).
								Radius(chatPillRadius).Background(st.Tint2)
							if chip.Hovered() {
								chip.Border(1, st.Hair2)
							}
							chip.Children(func() {
								ui.Text(c, fmt.Sprintf("Pasted #%d · %d lines", idx+1, sn.Lines)).
									FontSize(11.5).FontWeight(WeightMedium).TextColor(st.Ink2).SingleLine()
								rm := ui.Row(c.Key(fmt.Sprintf("paste-rm:%d", sn.ID))).Width(18).Height(18).Radius(9).Center()
								if rm.Hovered() {
									rm.Background(st.Tint2)
								}
								rm.Children(func() {
									ui.Icon(c, iconClose).Size(11, 11).TextColor(st.Ink3)
								})
								if rm.Clicked() {
									nc.removePastedSnippet(convID, sn.ID)
									if nc.expandedPasteID == sn.ID {
										nc.expandedPasteID = 0
									}
								}
							})
							if chip.Clicked() {
								if nc.expandedPasteID == sn.ID {
									nc.expandedPasteID = 0
								} else {
									nc.expandedPasteID = sn.ID
								}
							}
						}
					})
					if nc.expandedPasteID != 0 {
						for _, snip := range snippets {
							if snip.ID == nc.expandedPasteID {
								preview := snip.Text
								if len(preview) > 1200 {
									preview = preview[:1200] + "\n…"
								}
								ui.Scroll(c.Key("paste-preview-scroll")).FillWidth().MaxHeight(120).
									Radius(8).Background(st.Tint).Border(1, st.Hair).Padding(6, 8).Children(func() {
									ui.Text(c, preview).FontSize(11.5).Font(gdCodeFont()).TextColor(st.Ink2).Selectable()
								})
								break
							}
						}
					}
				}

				// Borderless transparent 15pt textarea (.cmp textarea) with focus-aware auto-height
				inputVal := draft
				wasFocused := nc.composerFocused[convID]
				fieldH := composerInputHeight(draft, wasFocused)
				if compactOverlay {
					fieldH = tuiComposerInputHeight(draft, wasFocused, tuiTargetH)
				}
				field := composerTextArea(c.Key("chat-composer-input:"+convID), &inputVal).
					FillWidth().Height(fieldH).Placeholder(placeholder).Label("Chat composer")
				if nc.pendingCursorEndConv == convID {
					nc.pendingCursorEndConv = ""
					n := utf8.RuneCountInString(inputVal)
					field.SetTextSelection(n, n)
				}
				field.OnTextKey(func(k ui.TextKey) bool {
					if nc.modelMenuOpen || nc.effortMenuOpen || nc.plusMenuOpen || nc.historySearchOpen || nc.contextCardOpen {
						if s.handleNativeComposerMenuKey(convID, state, efforts, k.Key, k.Mods) {
							if next := nc.draftFor(convID); next != k.Text() {
								k.SetText(next)
								nc.pendingCursorEndConv = convID
							}
							return true
						}
					}
					liveDraft := k.Text()
					liveTrigger, liveSuggestions := s.resolveComposerSuggestions(liveDraft)
					if len(liveSuggestions) > 0 && liveTrigger != nil {
						switch {
						case k.Key == ui.KeyDown && k.Mods == 0:
							nc.sugPickIdx = (nc.sugPickIdx + 1) % len(liveSuggestions)
							return true
						case k.Key == ui.KeyUp && k.Mods == 0:
							nc.sugPickIdx = (nc.sugPickIdx - 1 + len(liveSuggestions)) % len(liveSuggestions)
							return true
						case (k.Key == ui.KeyEnter || k.Key == ui.KeyTab) && k.Mods == 0:
							chosen := liveSuggestions[nc.sugPickIdx]
							next := liveDraft[:liveTrigger.Start] + chosen.Insert
							nc.setDraft(convID, next)
							k.SetText(next)
							nc.pendingCursorEndConv = convID
							return true
						}
					}
					if compactOverlay && isWorking && k.Key == ui.KeyB && k.Mods == ui.Ctrl {
						s.sendTUIAgentKeys(state.PaneID, []string{"ctrl+b"})
						return true
					}
					if k.Key == ui.KeyEnter {
						switch k.Mods {
						case ui.Shift:
							return false
						case ui.Cmd, ui.Ctrl:
							nc.setDraft(convID, liveDraft)
							s.submitNativeChat(convID, true)
							k.SetText(nc.draftFor(convID))
							return true
						case 0, ui.Alt:
							nc.setDraft(convID, liveDraft)
							s.submitNativeChat(convID, false)
							k.SetText(nc.draftFor(convID))
							return true
						}
						return false
					}
					if len(state.QueuedItems) > 0 && ((liveDraft == "" && k.Key == ui.KeyUp && k.Mods == 0) || (k.Key == ui.KeyUp && k.Mods == ui.Alt)) {
						last := state.QueuedItems[len(state.QueuedItems)-1]
						nc.setDraft(convID, last.Text)
						k.SetText(last.Text)
						nc.pendingCursorEndConv = convID
						if last.ID != "" {
							id := last.ID
							bridge := NewChatBridge(s)
							s.dispatch(func() { _, _ = bridge.CancelQueuedItem(context.Background(), id) })
						} else {
							s.cancelChatFollowUp()
						}
						return true
					}
					if (liveDraft == "" || nc.historyCursor[convID] > 0) && k.Key == ui.KeyUp && k.Mods == 0 {
						hist := s.composerPromptHistoryList(convID, state)
						if len(hist) > 0 {
							cur := nc.historyCursor[convID]
							if cur == 0 {
								nc.historySavedDraft[convID] = liveDraft
							}
							if cur < len(hist) {
								cur++
								nc.historyCursor[convID] = cur
								next := hist[len(hist)-cur]
								nc.setDraft(convID, next)
								k.SetText(next)
								nc.pendingCursorEndConv = convID
							}
						}
						return true
					}
					if nc.historyCursor[convID] > 0 && k.Key == ui.KeyDown && k.Mods == 0 {
						hist := s.composerPromptHistoryList(convID, state)
						cur := nc.historyCursor[convID] - 1
						var next string
						if cur <= 0 {
							delete(nc.historyCursor, convID)
							next = nc.historySavedDraft[convID]
							delete(nc.historySavedDraft, convID)
						} else {
							nc.historyCursor[convID] = cur
							next = hist[len(hist)-cur]
						}
						nc.setDraft(convID, next)
						k.SetText(next)
						nc.pendingCursorEndConv = convID
						return true
					}
					return false
				})
				if inputVal != draft {
					if rem, pasted, isLong := extractLongPaste(draft, inputVal); isLong {
						nc.addPastedSnippet(convID, pasted)
						nc.setDraft(convID, rem)
						draft = rem
						snippets = nc.pastedSnippets[convID]
					} else {
						nc.setDraft(convID, inputVal)
						draft = inputVal
					}
					canSend = !nc.sending && (strings.TrimSpace(draft) != "" || len(attachments) > 0 || len(snippets) > 0)
				}
				focused := field.Focused()
				nc.composerFocused[convID] = focused
				if focused {
					cmp.Border(1, st.Hair3)
					// Clipboard image paste (⌘V) -> save to chatattach cache & attach as chip
					if state.Features.Attach && c.Shortcut(ui.Cmd, ui.KeyV) {
						if img := mygo.Clipboard.ReadImage(); len(img) > 0 {
							dir := s.userDataDir
							s.dispatch(func() {
								cache, err := chatattach.Dir(dir)
								if err != nil {
									return
								}
								saved, err := chatattach.Save(cache, img, "image/png", "clipboard.png", time.Now())
								if err == nil && saved != "" {
									s.applyOnWindow(func() { nc.addAttachment(convID, saved) })
								}
							})
						}
					}
					// Draft stash (Ctrl+S) & safe clear (⌘K)
					if draft != "" && (c.Shortcut(ui.Ctrl, ui.KeyS) || c.Shortcut(ui.Cmd, ui.KeyK)) {
						nc.stashDraft(convID)
						draft = ""
					}
					// External editor (Ctrl+G)
					if c.Shortcut(ui.Ctrl, ui.KeyG) {
						s.openDraftInExternalEditor(convID)
					}
					// Reverse fuzzy prompt history search (Ctrl+R)
					if c.Shortcut(ui.Ctrl, ui.KeyR) {
						nextOpen := !nc.historySearchOpen
						nc.closeComposerPopovers()
						nc.historySearchOpen = nextOpen
						nc.menuPickIdx = 0
					}
				}
				if compactOverlay {
					s.tuiComposer.focused = focused
				}
				if focused && !popoverHandledKey {
					if compactOverlay && c.Shortcut(ui.Shift, ui.KeyTab) {
						s.sendTUIAgentKeys(state.PaneID, []string{"shift+tab"})
					} else if compactOverlay && isWorking && draft == "" && c.Shortcut(ui.Ctrl, ui.KeyC) {
						s.sendTUIAgentKeys(state.PaneID, []string{"ctrl+c"})
					} else if c.Shortcut(0, ui.KeyEscape) {
						if compactOverlay && draft == "" {
							if isWorking {
								s.sendTUIAgentKeys(state.PaneID, []string{"esc"})
							} else {
								now := timeNow()
								if !s.tuiComposer.lastEscAt.IsZero() && now.Sub(s.tuiComposer.lastEscAt) < 600*time.Millisecond &&
									history.AgentID(state.Provider) == history.AgentClaudeCode {
									s.tuiComposer.lastEscAt = time.Time{}
									s.sendTUIAgentKeys(state.PaneID, []string{"esc", "esc"})
								} else {
									s.tuiComposer.lastEscAt = now
								}
							}
						}
					}
				}

				// Bottom toolbar (.cbar)
				bar := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4)
				barW := bar.Bounds().W // last frame's width; 0 on the first, which reads as roomy
				barCompact := barW > 0 && surfaceClass(barW) == viewportCompact
				bar.Children(func() {
					if chatIconBtn(c.Key("chat-attach"), st, iconPlus, 15, "Add context, attach, or commands", false) {
						nextOpen := !nc.plusMenuOpen
						nc.closeComposerPopovers()
						nc.plusMenuOpen = nextOpen
						nc.menuPickIdx = 0
					}

					if inputMode == "shell" || inputMode == "shell-local" {
						lbl := "Shell"
						if inputMode == "shell-local" {
							lbl = "Local shell"
						}
						ui.Row(c).Height(22).Padding(0, 7).AlignItems(ui.Center).Radius(chatPillRadius).
							Background(st.Warn.Alpha(0.16)).Children(func() {
							ui.Text(c, lbl).FontSize(11).FontWeight(WeightMedium).TextColor(st.Warn).SingleLine()
						})
					} else if inputMode == "btw" {
						ui.Row(c).Height(22).Padding(0, 7).AlignItems(ui.Center).Radius(chatPillRadius).
							Background(st.AccentSoft).Children(func() {
							ui.Text(c, "Side question").FontSize(11).FontWeight(WeightMedium).TextColor(st.Link).SingleLine()
						})
					}

					// Execution/permission mode capsule (Shift+Tab cycling via Herdr)
					agentID := history.AgentID(state.Provider)
					if compactOverlay && (s.tuiComposer.detectedMode != "" || tuiModeSupportsShiftTab(agentID)) {
						mode := s.tuiComposer.detectedMode
						modeLabel := tuiIdleModeLabel(agentID)
						modeBg := st.Tint
						modeFg := st.Ink2
						switch mode {
						case "plan":
							modeLabel = "Plan"
							modeBg = st.AccentSoft
							modeFg = st.Link
						case "auto":
							modeLabel = "Auto"
							modeBg = st.Ok.Alpha(0.14)
							modeFg = st.Ok
						case "accept-edits":
							modeLabel = "Accept edits"
							modeBg = st.Warn.Alpha(0.15)
							modeFg = st.Warn
						default:
							if label, tone, ok := tuiExtraModeCapsule(mode); ok {
								modeLabel = label
								switch tone {
								case "ok":
									modeBg, modeFg = st.Ok.Alpha(0.14), st.Ok
								case "warn":
									modeBg, modeFg = st.Warn.Alpha(0.15), st.Warn
								default:
									modeBg, modeFg = st.AccentSoft, st.Link
								}
							}
						}
						modeBtn := ui.Row(c.Key("tui-mode-capsule")).Height(24).Padding(0, 8).Gap(4).
							AlignItems(ui.Center).Radius(chatPillRadius).Background(modeBg)
						tipped(c, modeBtn, "Cycle execution mode (Shift+Tab)")
						if modeBtn.Hovered() {
							modeBtn.Border(1, modeFg.Alpha(0.45))
						}
						modeBtn.Children(func() {
							ui.Box(c).Width(6).Height(6).Radius(3).Background(modeFg)
							ui.Text(c, modeLabel).FontSize(11.5).FontWeight(WeightMedium).TextColor(modeFg).SingleLine()
						})
						if modeBtn.Clicked() {
							if tuiModeSupportsShiftTab(agentID) {
								s.sendTUIAgentKeys(state.PaneID, []string{"shift+tab"})
							} else if agentID == history.AgentCodex {
								s.sendChatText("/plan")
							}
						}
					}

					// Quick "/" command & "$" skill triggers in TUI overlay for fast CLI discovery
					if compactOverlay && len(nc.catalog.Commands) > 0 {
						cmdBtn := ui.Row(c.Key("tui-slash-trigger")).Height(26).Padding(0, 7).AlignItems(ui.Center).Radius(8)
						fg := st.Ink3
						if cmdBtn.Hovered() {
							cmdBtn.Background(st.Tint)
							fg = st.Ink1
						}
						tipped(c, cmdBtn, "Commands (/)")
						cmdBtn.Children(func() {
							ui.Text(c, "/").FontSize(12.5).FontWeight(WeightMedium).TextColor(fg).SingleLine()
						})
						if cmdBtn.Clicked() {
							next := draft
							if next != "" && !strings.HasSuffix(next, " ") && !strings.HasSuffix(next, "\n") {
								next += " "
							}
							nc.setDraft(convID, next+"/")
							nc.sugDismissedDraft = ""
						}
					}
					if compactOverlay && len(nc.catalog.Skills) > 0 && strings.HasPrefix(nc.catalog.Skills[0].Name, "$") {
						skBtn := ui.Row(c.Key("tui-dollar-trigger")).Height(26).Padding(0, 7).AlignItems(ui.Center).Radius(8)
						fg := st.Ink3
						if skBtn.Hovered() {
							skBtn.Background(st.Tint)
							fg = st.Ink1
						}
						tipped(c, skBtn, "Skills ($)")
						skBtn.Children(func() {
							ui.Text(c, "$").FontSize(12.5).FontWeight(WeightMedium).TextColor(fg).SingleLine()
						})
						if skBtn.Clicked() {
							next := draft
							if next != "" && !strings.HasSuffix(next, " ") && !strings.HasSuffix(next, "\n") {
								next += " "
							}
							nc.setDraft(convID, next+"$")
							nc.sugDismissedDraft = ""
						}
					}

					// Model + Thinking effort pills: each drops to a short label and then to
					// an icon when the bar is too narrow (chat_native_chips.go).
					modelLabel := shortNativeModelName(state.Model)
					if modelLabel == "" {
						modelLabel = shortNativeModelName(nc.catalog.DefaultModel)
					}
					hasModel := nc.catalog.CanSwitchModel || nc.catalog.ModelPicker != ""
					if modelLabel == "" {
						modelLabel = "Model"
					}
					effLabel := ""
					hasEffort := len(efforts) > 0
					if hasEffort {
						effLabel = currentEffortLabel(efforts, state.Model, nc.selectedEffort[convID])
					}
					var modelW, effortW chipWidths
					if hasModel {
						modelW = modelChipWidths(c, modelLabel)
					}
					if hasEffort {
						effortW = effortChipWidths(c, effLabel)
					}
					modelLevel, effortLevel := composerChipLevels(
						composerChipRoom(barW, composerLeadingReserve(inputMode, compactOverlay, nc.catalog), nc.composerTrailingW),
						modelW, effortW, hasModel, hasEffort)

					if hasModel {
						if s.composerModelChip(c, st, state.PaneID, modelLabel, modelLevel, nc.modelMenuOpen) {
							nextOpen := !nc.modelMenuOpen
							nc.closeComposerPopovers()
							nc.modelMenuOpen = nextOpen
							nc.menuPickIdx = 0
							if nextOpen {
								for i, m := range nc.catalog.Models {
									if m.ID == state.Model {
										nc.menuPickIdx = i
										break
									}
								}
							}
						}
					}
					if hasEffort {
						if s.composerEffortChip(c, st, effLabel, effortLevel, nc.effortMenuOpen) {
							nextOpen := !nc.effortMenuOpen
							nc.closeComposerPopovers()
							nc.effortMenuOpen = nextOpen
							nc.menuPickIdx = 0
							if nextOpen {
								for i, eff := range efforts {
									if eff.Label == effLabel {
										nc.menuPickIdx = i
										break
									}
								}
							}
						}
					}

					ui.Spacer(c)

					// Everything right of the spacer is one cluster whose width
					// (last frame) is taken off the chips' room above.
					trailing := ui.Row(c.Key("composer-trailing")).AlignItems(ui.Center).Gap(4).Shrink(0)
					if w := trailing.Bounds().W; w > 0 {
						nc.composerTrailingW = w
					}
					trailing.Children(func() {

						// Quiet TUI micro-status metadata (replaces clipped native TUI status line)
						if compactOverlay && !barCompact {
							var metaParts []string
							if s.git != nil && s.git.snapshot.Branch != "" {
								b := s.git.snapshot.Branch
								if n := len(s.git.snapshot.Files); n > 0 {
									b = fmt.Sprintf("%s · %d", b, n)
								}
								metaParts = append(metaParts, b)
							}
							if s.tuiComposer.detectedSandbox {
								metaParts = append(metaParts, "sandbox")
							}
							runningSubs := 0
							for _, sub := range state.Subagents {
								if sub.Status == "running" {
									runningSubs++
								}
							}
							if runningSubs > 0 {
								metaParts = append(metaParts, fmt.Sprintf("%d sub", runningSubs))
							}
							if len(metaParts) > 0 {
								ui.Text(c, strings.Join(metaParts, " · ")).
									FontSize(11).TextColor(st.Ink4).SingleLine().Ellipsis("…").MaxWidth(180)
							}
						}

						// Draft token estimate for long prompts (>400 chars)
						if estTok := estimateDraftTokens(draft, snippets); estTok > 0 && !barCompact {
							estEl := ui.Text(c, "~"+formatContextTokens(int64(estTok))).
								FontSize(11).TextColor(st.Ink4).SingleLine()
							tipped(c, estEl, "Estimated draft tokens")
						}

						// Queue count badge in TUI overlay when messages are queued
						if compactOverlay && len(state.QueuedItems) > 0 {
							ui.Row(c).Height(24).Padding(0, 8).AlignItems(ui.Center).Radius(chatPillRadius).
								Background(st.Tint2).Children(func() {
								ui.Text(c, fmt.Sprintf("%d queued", len(state.QueuedItems))).
									FontSize(11.5).TextColor(st.Ink2).SingleLine()
							})
						}

						// Context usage ring button (.ringbtn)
						if state.ContextTokens != nil && *state.ContextTokens > 0 {
							used := *state.ContextTokens
							var window int64
							if nc.contextUsage != nil {
								window = nc.contextUsage.Window
							}
							fraction := float32(-1)
							lv := ""
							pctText := ""
							if window > 0 {
								fraction = float32(math.Min(1, float64(used)/float64(window)))
								lv = contextLevel(fraction)
								pctText = fmt.Sprintf("%d%%", int(math.Round(float64(fraction)*100)))
							}
							ringBtn := ui.Row(c.Key("chat-ctx-ring")).Height(26).Padding(0, 6).Gap(4).
								AlignItems(ui.Center).Radius(chatPillRadius)
							if ringBtn.Hovered() || nc.contextCardOpen {
								ringBtn.Background(st.Tint)
							}
							if pctText != "" {
								tipped(c, ringBtn, fmt.Sprintf("Context window: %s / %s (%s)", formatContextTokens(used), formatContextTokens(window), pctText))
							} else {
								tipped(c, ringBtn, fmt.Sprintf("Context window: %s tokens", formatContextTokens(used)))
							}
							ringBtn.Children(func() {
								chatContextRing(c, st, fraction, lv)
								if lv != "" && pctText != "" {
									pc := st.Warn
									if lv == "full" {
										pc = st.Danger
									}
									ui.Text(c, pctText).FontSize(11.5).FontWeight(WeightMedium).TextColor(pc).SingleLine()
								}
							})
							if ringBtn.Clicked() {
								nextOpen := !nc.contextCardOpen
								nc.closeComposerPopovers()
								nc.contextCardOpen = nextOpen
							}
						}

						if isWorking {
							if compactOverlay && history.AgentID(state.Provider) == history.AgentClaudeCode {
								bgBtn := ui.Row(c.Key("chat-bg-task")).Padding(4, 9).Gap(4).AlignItems(ui.Center).
									Radius(chatPillRadius).Border(1, st.Hair2)
								tipped(c, bgBtn, "Move running task to background (Ctrl+B)")
								bfg := st.Ink2
								if bgBtn.Hovered() {
									bgBtn.Background(st.Tint)
									bfg = st.Ink1
								}
								bgBtn.Children(func() {
									ui.Text(c, "Bg").FontSize(11.5).TextColor(bfg).SingleLine()
								})
								if bgBtn.Clicked() {
									s.sendTUIAgentKeys(state.PaneID, []string{"ctrl+b"})
								}
							}
							stopBtn := ui.Row(c.Key("chat-stop")).Padding(4, 10).Gap(5).AlignItems(ui.Center).
								Radius(chatPillRadius).Border(1, st.Hair2)
							fg := st.Ink2
							if stopBtn.Hovered() {
								stopBtn.Border(1, st.Danger)
								fg = st.Danger
							}
							stopBtn.Children(func() {
								ui.Icon(c, iconSquare).Size(11, 11).TextColor(fg)
								ui.Text(c, "Stop").FontSize(12).TextColor(fg).SingleLine()
							})
							if stopBtn.Clicked() {
								bridge := NewChatBridge(s)
								s.dispatch(func() {
									ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
									defer cancel()
									_, _ = bridge.Stop(ctx)
								})
							}
						}

						sendTip := "Send (↵)"
						if isWorking && state.Features.Queue {
							sendTip = "Queue / Steer (⌥↵ queue · ⌘↵ interrupt)"
						}
						if chatSendBtn(c.Key("chat-send"), st, sendTip, !canSend) {
							s.submitNativeChat(convID, false)
						}
					})
				})
			})
		})
	}

	outer := ui.Column(c.Key("composer-outer:"+convID)).FillWidth().Padding(padTop, 0, padBottom, 0)
	outer.Children(func() {
		if compactOverlay {
			ui.Column(c).FillWidth().Padding(0, padX).Children(renderComposerInner)
		} else {
			chatCenteredCol(c, padX, renderComposerInner)
		}
	})
	if !compactOverlay {
		if h := outer.Bounds().H; h > 0 {
			nc.composerBoxHeight = h
		}
	}
}

// renderNativeChatComposerPopovers renders all composer popovers (.completions,
// Model switcher, Thinking effort switcher, and Context window .ctxcard) in an
// elevated Absolute + ZIndex(30) floating layer anchored above the composer so
// they NEVER push Tasks, Queue, Timeline, or Terminal layout flow upward.
func (s *Shell) renderNativeChatComposerPopovers(c *ui.Context, state ChatBridgeState, compactOverlay bool, bottomOffset float32) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	nc.ensureMaps()

	convID := state.ConversationID
	if convID == "" {
		convID = state.PaneID
	}
	draft := nc.draftFor(convID)
	var trigger *nativeComposerTrigger
	var suggestions []nativeSuggestion
	if nc.sugDismissedDraft != draft {
		trigger = matchNativeComposerTrigger(draft)
		suggestions = s.nativeComposerSuggestions(trigger)
	}
	efforts := activeCatalogEfforts(nc.catalog, state.Model)

	hasSug := len(suggestions) > 0 && trigger != nil
	hasPlus := nc.plusMenuOpen
	hasModel := nc.modelMenuOpen
	hasEffort := nc.effortMenuOpen && len(efforts) > 0
	hasHistory := nc.historySearchOpen
	hasCtx := nc.contextCardOpen && state.ContextTokens != nil && *state.ContextTokens > 0
	if !hasSug && !hasPlus && !hasModel && !hasEffort && !hasHistory && !hasCtx {
		return
	}

	padX := chatColPadX
	if compactOverlay {
		padX = 6
	}

	renderPop := func() {
		if hasPlus {
			s.renderNativePlusPanel(c, convID, state)
		} else if hasModel {
			s.renderNativeModelPanel(c, state)
		} else if hasEffort {
			s.renderNativeEffortPanel(c, convID, state, efforts)
		} else if hasHistory {
			s.renderNativeHistorySearchPanel(c, convID, state)
		} else if hasCtx {
			s.renderNativeContextCard(c, state, *state.ContextTokens)
		} else if hasSug {
			pop := chatPopoverShadow(
				ui.Column(c).FillWidth().Clip().
					Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2),
				t.Dark,
			)
			pop.Children(func() {
				ui.Scroll(c.Key("sug-scroll")).FillWidth().MaxHeight(220).Children(func() {
					ui.Column(c).FillWidth().Padding(4).Gap(1).Children(func() {
						for idx, sug := range suggestions {
							item := sug
							picked := idx == nc.sugPickIdx
							row := ui.Row(c.Key(fmt.Sprintf("sug:%d:%s", idx, item.Label))).
								FillWidth().Padding(5, 10).Gap(8).AlignItems(ui.Center).
								Radius(8)
							if picked || row.Hovered() {
								row.Background(st.Tint2)
								if row.Hovered() {
									nc.sugPickIdx = idx
								}
							}
							row.Children(func() {
								if picked {
									ui.Box(c).Width(2).Height(15).Radius(1).Background(st.Accent)
								}
								ui.Text(c, item.Label).FontSize(12.5).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine()
								if item.Detail != "" {
									ui.Text(c, item.Detail).FontSize(12).TextColor(st.Ink3).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								}
							})
							if row.Clicked() {
								next := draft[:trigger.Start] + item.Insert
								nc.setDraft(convID, next)
							}
						}
					})
				})
			})
		}
	}

	// Transparent click-outside backdrop below ZIndex(30) popovers so clicking
	// anywhere on the timeline/terminal dismisses modal composer popovers cleanly.
	if hasPlus || hasModel || hasEffort || hasHistory || hasCtx {
		backdrop := ui.Box(c.Key("composer-popover-dismiss:" + convID)).
			Absolute().Fill().ZIndex(25)
		if backdrop.Clicked() {
			nc.closeComposerPopovers()
		}
	}

	ui.Column(c.Key("composer-popover-layer:" + convID)).
		Absolute().Left(0).Right(0).Bottom(bottomOffset).ZIndex(30).
		Children(func() {
			if compactOverlay {
				ui.Column(c).FillWidth().Padding(0, padX).Children(renderPop)
			} else {
				chatCenteredCol(c, padX, renderPop)
			}
		})
}

func (s *Shell) renderNativePlusPanel(c *ui.Context, convID string, state ChatBridgeState) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	actions := s.nativePlusActions(convID, state)

	panel := chatPopoverShadow(
		ui.Column(c).FillWidth().Padding(6, 8).Gap(1).Clip().
			Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2),
		t.Dark,
	)
	panel.Children(func() {
		for idx, act := range actions {
			a := act
			i := idx
			picked := nc.menuPickIdx == i
			row := ui.Row(c.Key(fmt.Sprintf("plus:%d:%s", i, a.Label))).FillWidth().Padding(6, 10).Gap(8).
				AlignItems(ui.Center).Radius(8)
			if picked || row.Hovered() {
				row.Background(st.Tint2)
				if row.Hovered() {
					nc.menuPickIdx = i
				}
			}
			row.Children(func() {
				if picked {
					ui.Box(c).Width(2).Height(15).Radius(1).Background(st.Accent)
				}
				ui.Text(c, a.Label).FontSize(12.5).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine().Grow(1)
				if a.Detail != "" {
					ui.Text(c, a.Detail).FontSize(11.5).TextColor(st.Ink3).SingleLine()
				}
			})
			if row.Clicked() {
				a.Run()
			}
		}
	})
}

func (s *Shell) renderNativeHistorySearchPanel(c *ui.Context, convID string, state ChatBridgeState) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	matches := filterPromptHistory(s.composerPromptHistoryList(convID, state), nc.historySearchQuery)

	panel := chatPopoverShadow(
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Clip().
			Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2),
		t.Dark,
	)
	panel.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, "Prompt history").FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1)
			ui.Spacer(c)
			ui.Text(c, "↑↓ · ↵ · Esc").FontSize(11).TextColor(st.Ink4).SingleLine()
			if chatIconBtn(c.Key("hist-panel-close"), st, iconClose, 13, "Close", false) {
				nc.historySearchOpen = false
				nc.historySearchQuery = ""
			}
		})
		q := nc.historySearchQuery
		searchField(c.Key("hist-search-input"), &q).FillWidth().AutoFocus().Placeholder("Search previous prompts…").Label("Search prompt history")
		if q != nc.historySearchQuery {
			nc.historySearchQuery = q
			nc.menuPickIdx = 0
		}
		ui.Scroll(c.Key("hist-panel-scroll")).FillWidth().MaxHeight(220).Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				if len(matches) == 0 {
					ui.Row(c).FillWidth().Padding(8, 10).Children(func() {
						ui.Text(c, "No matching prompts").FontSize(12).TextColor(st.Ink3)
					})
					return
				}
				for idx, item := range matches {
					txt := item
					i := idx
					picked := nc.menuPickIdx == i
					singleLine := strings.ReplaceAll(txt, "\n", " ↵ ")
					row := ui.Row(c.Key(fmt.Sprintf("hist:%d", i))).FillWidth().Padding(6, 10).Gap(8).
						AlignItems(ui.Center).Radius(8)
					if picked || row.Hovered() {
						row.Background(st.Tint2)
						if row.Hovered() {
							nc.menuPickIdx = i
						}
					}
					row.Children(func() {
						if picked {
							ui.Box(c).Width(2).Height(15).Radius(1).Background(st.Accent)
						}
						ui.Text(c, singleLine).FontSize(12.5).TextColor(st.Ink1).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					})
					if row.Clicked() {
						nc.setDraft(convID, txt)
						nc.historySearchOpen = false
						nc.historySearchQuery = ""
					}
				}
			})
		})
	})
}

func (s *Shell) renderNativeModelPanel(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	cat := nc.catalog

	panel := chatPopoverShadow(
		ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Clip().
			Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2),
		t.Dark,
	)
	panel.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, 0, 4, 0).Children(func() {
			ui.Text(c, "Switch model").FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1)
			ui.Spacer(c)
			ui.Text(c, "↑↓ · ↵ · Esc").FontSize(11).TextColor(st.Ink4).SingleLine()
			if chatIconBtn(c.Key("model-panel-close"), st, iconClose, 13, "Close", false) {
				nc.modelMenuOpen = false
			}
		})
		if cat.ModelNote != "" {
			ui.Text(c, cat.ModelNote).FontSize(12).TextColor(st.Ink3)
		}
		if len(cat.Models) > 6 {
			q := nc.modelSearchQuery
			searchField(c.Key("model-search-input"), &q).FillWidth().Placeholder("Search models…").Label("Search models")
			if q != nc.modelSearchQuery {
				nc.modelSearchQuery = q
				nc.menuPickIdx = 0
			}
		}
		models := filteredCatalogModels(cat.Models, nc.modelSearchQuery)
		ui.Scroll(c.Key("model-panel-scroll")).FillWidth().MaxHeight(220).Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				rowIdx := 0
				if cat.ModelPicker != "" && len(cat.Models) == 0 {
					picked := nc.menuPickIdx == rowIdx
					pickBtn := ui.Row(c.Key("model-picker-open")).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).Radius(8).Border(1, st.Hair2)
					if picked || pickBtn.Hovered() {
						pickBtn.Background(st.Tint2)
						if pickBtn.Hovered() {
							nc.menuPickIdx = rowIdx
						}
					}
					pickBtn.Children(func() {
						if picked {
							ui.Box(c).Width(2).Height(15).Radius(1).Background(st.Accent)
						}
						ui.Text(c, "Open "+cat.ModelPicker+" picker").FontSize(12.5).TextColor(st.Ink1)
					})
					if pickBtn.Clicked() {
						nc.modelMenuOpen = false
						nc.modelSearchQuery = ""
						s.sendChatText(cat.ModelPicker)
					}
					rowIdx++
				}
				if len(cat.Models) > 0 && len(models) == 0 {
					ui.Row(c).FillWidth().Padding(8, 10).Children(func() {
						ui.Text(c, "No matching models").FontSize(12).TextColor(st.Ink3)
					})
				}
				for _, m := range models {
					model := m
					idx := rowIdx
					rowIdx++
					selected := model.ID == state.Model || strings.HasSuffix(model.ID, "/"+state.Model)
					picked := nc.menuPickIdx == idx
					providerPrefix := ""
					modelName := model.ID
					if slash := strings.LastIndex(model.ID, "/"); slash >= 0 {
						providerPrefix = model.ID[:slash+1]
						modelName = model.ID[slash+1:]
					}
					row := ui.Row(c.Key("model:"+model.ID)).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).
						Radius(8)
					if picked {
						row.Background(st.Tint2)
					} else if selected {
						row.Background(st.Tint)
					} else if row.Hovered() {
						row.Background(st.Tint2)
					}
					if row.Hovered() {
						nc.menuPickIdx = idx
					}
					row.Children(func() {
						if picked {
							ui.Box(c).Width(2).Height(15).Radius(1).Background(st.Accent)
						}
						ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
							if providerPrefix != "" {
								ui.Text(c, providerPrefix).FontSize(12.5).Font(gdCodeFont()).TextColor(st.Ink3).SingleLine()
							}
							ui.Text(c, modelName).FontSize(12.5).Font(gdCodeFont()).TextColor(st.Ink1).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
						if selected {
							ui.Icon(c, iconCheck).Size(14, 14).TextColor(st.Accent)
						}
					})
					if row.Clicked() {
						s.applyNativeModelChoice(model)
					}
				}
			})
		})
	})
}

func (s *Shell) renderNativeEffortPanel(c *ui.Context, convID string, state ChatBridgeState, efforts []ChatCatalogEffort) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	curLabel := currentEffortLabel(efforts, state.Model, nc.selectedEffort[convID])

	panel := chatPopoverShadow(
		ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Clip().
			Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2),
		t.Dark,
	)
	panel.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Padding(0, 0, 4, 0).Gap(6).Children(func() {
			ui.Icon(c, iconSparkles).Size(13, 13).TextColor(st.Ink3)
			ui.Text(c, "Thinking effort").FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1)
			ui.Spacer(c)
			ui.Text(c, "↑↓ · ↵ · Esc").FontSize(11).TextColor(st.Ink4).SingleLine()
			if chatIconBtn(c.Key("effort-panel-close"), st, iconClose, 13, "Close", false) {
				nc.effortMenuOpen = false
			}
		})
		if nc.catalog.EffortNote != "" {
			ui.Text(c, nc.catalog.EffortNote).FontSize(11.5).TextColor(st.Ink3)
		}
		ui.Scroll(c.Key("effort-panel-scroll")).FillWidth().MaxHeight(220).Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				for idx, eff := range efforts {
					e := eff
					i := idx
					active := e.Label == curLabel
					picked := nc.menuPickIdx == i
					row := ui.Row(c.Key("effort-row:"+e.Label)).FillWidth().Padding(6, 10).Gap(8).
						AlignItems(ui.Center).Radius(8)
					if picked {
						row.Background(st.Tint2)
					} else if active {
						row.Background(st.Tint)
					} else if row.Hovered() {
						row.Background(st.Tint2)
					}
					if row.Hovered() {
						nc.menuPickIdx = i
					}
					row.Children(func() {
						if picked {
							ui.Box(c).Width(2).Height(15).Radius(1).Background(st.Accent)
						}
						ui.Text(c, e.Label).FontSize(13).TextColor(st.Ink1).SingleLine().Grow(1)
						if active {
							ui.Icon(c, iconCheck).Size(14, 14).TextColor(st.Accent)
						}
					})
					if row.Clicked() {
						s.applyNativeEffortChoice(convID, e)
					}
				}
			})
		})
	})
}

// renderNativeContextCard renders the 1:1 Web .ctxcard popover (320px right-aligned
// floating card with progress bar, cache hit rate, token totals, and /compact).
func (s *Shell) renderNativeContextCard(c *ui.Context, state ChatBridgeState, used int64) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	usage := nc.contextUsage
	var window int64
	if usage != nil {
		window = usage.Window
	}
	fraction := float32(-1)
	lv := ""
	summaryText := formatContextTokens(used) + " tokens"
	if window > 0 {
		fraction = float32(math.Min(1, float64(used)/float64(window)))
		lv = contextLevel(fraction)
		summaryText = fmt.Sprintf("%s / %s (%.1f%%)", formatContextTokens(used), formatContextTokens(window), fraction*100)
	}

	ui.Row(c).FillWidth().Children(func() {
		ui.Spacer(c)
		card := chatPopoverShadow(
			ui.Column(c).Width(320).MaxWidthPercent(100).Padding(14, 16).Gap(8).
				Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2),
			t.Dark,
		)
		card.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "Context window").FontSize(14).FontWeight(WeightSemibold).TextColor(st.Ink1)
				ui.Spacer(c)
				ui.Text(c, summaryText).FontSize(12.5).TextColor(st.Ink3).SingleLine()
				if chatIconBtn(c.Key("ctx-card-close"), st, iconClose, 13, "Close", false) {
					nc.contextCardOpen = false
				}
			})

			if fraction >= 0 {
				barColor := st.Ink1
				if lv == "full" {
					barColor = st.Danger
				} else if lv == "warn" {
					barColor = st.Warn
				}
				ui.Box(c).FillWidth().Height(6).Radius(6).Background(st.Tint2).Clip().Draw(func(p *ui.Painter, r ui.Rect) {
					fillW := r.W * fraction
					if fillW < 2 && fraction > 0 {
						fillW = 2
					}
					p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, barColor, 6)
				})
			}

			if usage != nil && usage.CacheHitRate != nil {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Avg. cache hit rate").FontSize(12.5).TextColor(st.Ink3)
					ui.Spacer(c)
					ui.Text(c, fmt.Sprintf("%.1f%%", *usage.CacheHitRate)).FontSize(12.5).FontWeight(WeightMedium).TextColor(st.Ink1)
				})
			}

			if usage != nil && (usage.Input > 0 || usage.Output > 0 || usage.CacheRead > 0 || usage.CacheWrite > 0) {
				ui.Box(c).FillWidth().Height(1).Background(st.Hair)
				rows := [][2]string{
					{"Input", formatContextTokens(usage.Input)},
					{"Output", formatContextTokens(usage.Output)},
					{"Cache read", formatContextTokens(usage.CacheRead)},
					{"Cache write", formatContextTokens(usage.CacheWrite)},
				}
				for _, r := range rows {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, r[0]).FontSize(12.5).TextColor(st.Ink3)
						ui.Spacer(c)
						ui.Text(c, r[1]).FontSize(12.5).FontWeight(WeightMedium).TextColor(st.Ink1)
					})
				}
			}

			if fraction < 0 {
				ui.Text(c, "This agent does not report its window size.").FontSize(11.5).TextColor(st.Ink4)
			}

			if catalogHasCompact(nc.catalog) {
				canCompact := state.Disposition == "ready"
				cmpBtn := ui.Row(c.Key("ctx-compact-btn")).FillWidth().Height(32).Padding(0, 12).Gap(8).
					Center().Radius(10).Border(1, st.Hair2)
				fg := st.Ink1
				subFg := st.Ink3
				if !canCompact {
					fg = st.Ink4
					subFg = st.Ink4
				} else if lv != "" {
					cmpBtn.Background(st.Ink1).Border(0, ui.Transparent)
					fg = st.Panel
					subFg = st.Panel.Alpha(0.65)
				} else if cmpBtn.Hovered() {
					cmpBtn.Background(st.Tint)
				}
				cmpBtn.Children(func() {
					ui.Text(c, "Compact conversation").FontSize(13).FontWeight(WeightMedium).TextColor(fg).SingleLine()
					ui.Text(c, "/compact").FontSize(11.5).Font(gdCodeFont()).TextColor(subFg).SingleLine()
				})
				if canCompact && cmpBtn.Clicked() {
					nc.contextCardOpen = false
					s.sendChatText("/compact")
				}
			}
		})
	})
}
