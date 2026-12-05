package nativeui

/**
 * [INPUT]: 依赖只读 HistoryService 的列表状态、Trash 状态和共享 MyGo Design Tokens
 * [OUTPUT]: 提供 Sessions 右侧主内容区降级/空态/加载/错误/回收站详情（historyPage、trashDetailPane）、Provider 枚举与计数、Markdown 导出与恢复命令纯函数
 * [POS]: History 主区域宿主；列表浏览已迁入侧栏 historyNav，具体会话阅读在 history_detail.go
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco-gitkit/filesview"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/history"
)

// distinctAgents returns the agent kinds present in the summaries, in
// first-seen order — the dynamic History filter source (F37).
func distinctAgents(summaries []history.SessionSummary) []history.AgentID {
	seen := make(map[history.AgentID]bool, 4)
	out := make([]history.AgentID, 0, 4)
	for _, summary := range summaries {
		id := summary.Meta.Agent
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// historyPage renders the right content pane for /history when no specific
// session detail is open yet (loading, empty, error, Trash, or prompt to pick).
func (s *Shell) historyPage(c *ui.Context) {
	s.ensureHistoryLoaded()
	if s.hist.showTrash {
		s.trashDetailPane(c)
		return
	}
	ui.Column(c).Grow(1).MinWidth(0).Children(func() {
		if s.hist.errText != "" {
			contentColumn(c, listColumnWidth, func() {
				inlineNotice(c, ToneError, s.hist.errText, func() {
					s.hist.loading = false
					s.hist.errText = ""
					s.requestHistoryList()
				})
			})
		}
		switch {
		case s.hist.service == nil:
			emptyState(c, "Sessions unavailable", "")
		case (s.hist.loading || s.hist.scanning) && len(s.hist.sessions) == 0:
			loadingState(c, "Loading sessions…")
		case s.hist.errText != "" && len(s.hist.sessions) == 0:
			emptyState(c, "Couldn't load sessions", "Try Refresh.")
		case s.hist.loaded && len(s.hist.sessions) == 0 && historyFiltersActive(s.hist.query, s.hist.provider):
			s.noMatchingSessions(c)
		case s.hist.loaded && len(s.hist.sessions) == 0 && s.hist.scopeRoot != "" && s.hist.allTotal > 0:
			s.noProjectSessions(c, "No sessions in this project")
		case s.hist.loaded && len(s.hist.sessions) == 0:
			emptyState(c, "No sessions yet", "")
		default:
			emptyState(c, "Select a session", "Choose a conversation from the sidebar to read its transcript.", func() {
				if len(s.hist.sessions) > 0 {
					if regularPrimaryButton(c, "Open Latest Session").Clicked() {
						s.openHistoryDetail(s.hist.sessions[0].Meta.Key)
					}
				}
			})
		}
	})
}

// trashDetailPane renders the right pane while Trash mode is active in the
// Sessions sidebar: empty/loading state, or the focused trashed entry's metadata.
func (s *Shell) trashDetailPane(c *ui.Context) {
	sp := Spacing()
	t := c.Theme()
	tokens := designTokens(t.Dark)
	rows := s.trashRows()
	switch {
	case !s.hist.trashLoaded:
		loadingState(c, "Loading Trash…")
	case len(rows) == 0 && historyFiltersActive(s.hist.query, s.hist.provider):
		s.noMatchingSessions(c)
	case len(rows) == 0 && s.historyScopeRoot() != "" && len(s.hist.trashItems) > 0:
		s.noProjectSessions(c, "Nothing from this project in the Trash")
	case len(rows) == 0:
		emptyState(c, "Trash is empty", "Deleted sessions wait here until you delete them for good.", func() {
			if regularButton(c, "Back to Sessions").Clicked() {
				s.setHistoryTrashView(false)
			}
		})
	default:
		summary, ok := s.focusedTrashSummary()
		if !ok {
			return
		}
		meta := summary.Meta
		ui.Scroll(c).Grow(1).Children(func() {
			contentColumn(c, formColumnWidth, func() {
				ui.Column(c).FillWidth().Padding(pageTopInset(), sp.XL, sp.XL).Gap(sp.L).Children(func() {
					ui.Column(c).FillWidth().Padding(sp.M, sp.L).Radius(Radius().Card).
						Background(tokens.Panel).Border(1, tokens.BorderSubtle).Gap(sp.S).Children(func() {
						row := func(label string, val func()) {
							ui.Row(c).FillWidth().Gap(sp.M).AlignItems(ui.Center).Children(func() {
								ui.Text(c, label).FontSize(Typography().Caption).TextColor(t.TextMuted).
									Width(infoLabelWidth).Shrink(0).SingleLine()
								val()
							})
						}
						row("Agent", func() { ui.Text(c, meta.Agent.DisplayName()).FontSize(Typography().BodySmall) })
						row("Project", func() {
							ui.Text(c, fallbackText(meta.ProjectName, "No project")).FontSize(Typography().BodySmall)
						})
						if meta.UpdatedAt > 0 {
							row("Deleted", func() {
								ui.Text(c, historyShortDate(meta.UpdatedAt, time.Now())).FontSize(Typography().BodySmall)
							})
						}
						row("Messages", func() {
							ui.Text(c, fmt.Sprintf("%d message%s · %s", meta.MessageCount, pluralS(int(meta.MessageCount)),
								filesview.FormatFileSize(meta.SizeBytes))).FontSize(Typography().BodySmall)
						})
						if meta.FilePath != "" {
							row("Trash file", func() {
								tipped(c, ui.Text(c, meta.FilePath).Font(gdCodeFont()).FontSize(Typography().BodySmall).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0), meta.FilePath)
							})
						}
					})
					ui.Text(c, "Moved to SessionTrash. Put Back restores it to its provider root without overwriting existing files.").
						FontSize(Typography().BodySmall).TextColor(t.TextMuted)
				})
			})
		})
	}
}

// historyTabCount is a Provider's total within the active scope (or Trash).
func (s *Shell) historyTabCount(provider history.AgentID) int {
	if !s.hist.showTrash {
		return s.hist.counts[provider]
	}
	count := 0
	for _, item := range s.trashScoped() {
		if item.Agent == provider {
			count++
		}
	}
	return count
}

// noMatchingSessions is the empty state of a search or Agent filter that matches nothing.
func (s *Shell) noMatchingSessions(c *ui.Context) {
	emptyState(c, "No matching sessions", "Try another search or agent.", func() {
		if regularButton(c, "Clear Filters").Clicked() {
			s.clearHistoryFilters()
		}
	})
}

// sessionsInView is the list the view shows: the catalog's sessions, or the Trash's entries.
func (s *Shell) sessionsInView() []history.SessionSummary {
	if s.hist.showTrash {
		return s.trashRows()
	}
	return s.hist.sessions
}

// sessionMenu is the one action list of a session (row context menu, hover
// menu, and detail header Actions share it).
func (s *Shell) sessionMenu(m *ui.Menu, meta history.SessionMeta, withOpen bool) {
	if withOpen {
		if m.Item("Open").Chosen() {
			s.openHistoryDetail(meta.Key)
		}
		m.Separator()
	}
	s.continueMenuItems(m, meta)
	m.Separator()
	if m.Item("Copy Resume Command").Chosen() {
		s.copySessionResume(meta)
	}
	if m.Item("Copy Session ID").Chosen() {
		s.copyToClipboard(meta.ID)
	}
	if meta.FilePath != "" && m.Item("Reveal Source File in Finder").Chosen() {
		mygo.Shell.ShowItemInFolder(meta.FilePath)
	}
	if m.Item("Export as Markdown…").Chosen() {
		s.exportSessionMarkdown(meta)
	}
	if s.hist.trash != nil {
		m.Separator()
		if m.Item("Move to Trash").Chosen() {
			s.moveSessionsToTrash([]history.SessionMeta{meta})
		}
	}
}

// historyShortDate is the list date: the time today, the month and day this
// year, the full date before that.
func historyShortDate(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	at := time.UnixMilli(ms).Local()
	now = now.Local()
	switch {
	case at.Year() == now.Year() && at.YearDay() == now.YearDay():
		return at.Format("15:04")
	case at.Year() == now.Year():
		return at.Format("Jan 2")
	default:
		return at.Format("Jan 2, 2006")
	}
}

// sessionResumeCommand builds the provider's own resume invocation prefixed
// with the project folder — the copyable "Continue" command.
func sessionResumeCommand(meta history.SessionMeta) string {
	binary := map[history.AgentID]string{
		history.AgentClaudeCode:  "claude",
		history.AgentCodex:       "codex",
		history.AgentPi:          "pi",
		history.AgentOMP:         "omp",
		history.AgentCursor:      "cursor-agent",
		history.AgentAntigravity: "agy",
	}[meta.Agent]
	if meta.Agent == history.AgentAntigravity && !strings.Contains(meta.FilePath, "/antigravity-cli/") {
		binary = ""
	}
	args, err := agent.ResumeArgs(agent.ResumeIntent{Provider: meta.Agent, NativeSessionID: meta.ID})
	if binary == "" || err != nil {
		return sessionCd(meta) + fmt.Sprintf("# no known resume command for %s (session %s)", meta.Agent, meta.ID)
	}
	return sessionCd(meta) + binary + " " + strings.Join(args, " ")
}

// exportSessionMarkdown assembles the full conversation as Markdown over
// paged catalog windows and saves it through the native save dialog.
func (s *Shell) exportSessionMarkdown(meta history.SessionMeta) {
	service := s.hist.service
	if service == nil {
		return
	}
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n", fallbackText(meta.Title, history.Untitled))
		if meta.ProjectPath != "" {
			fmt.Fprintf(&b, "- Project: %s\n", meta.ProjectPath)
		}
		if meta.GitBranch != nil && *meta.GitBranch != "" {
			fmt.Fprintf(&b, "- Branch: %s\n", *meta.GitBranch)
		}
		if meta.Model != nil && *meta.Model != "" {
			fmt.Fprintf(&b, "- Model: %s\n", *meta.Model)
		}
		fmt.Fprintf(&b, "- Session: %s\n- Exported: %s\n\n---\n\n", meta.ID, time.Now().Format("2006-01-02 15:04"))

		for start := 0; ; start += history.WindowLimit {
			pageStart := start
			window, err := service.Open(ctx, history.ConversationWindowRequest{
				ConversationID: meta.Key,
				StartIndex:     &pageStart,
				Limit:          history.WindowLimit,
			})
			if err != nil {
				s.applyOnWindow(func() { s.status = "Export failed: " + err.Error() })
				return
			}
			for _, message := range window.Messages {
				writeSessionMessage(&b, message)
			}
			if len(window.Messages) == 0 || window.Start+len(window.Messages) >= window.TotalMessages {
				break
			}
		}

		markdown := b.String()
		s.applyOnWindow(func() {
			name := strings.Map(func(r rune) rune {
				if r == '/' || r == ':' || r == '\\' {
					return '-'
				}
				return r
			}, fallbackText(meta.Title, history.Untitled))
			path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      s.win,
				Title:       "Export session as Markdown",
				DefaultPath: name + ".md",
				ButtonLabel: "Export",
			})
			if err != nil || path == "" {
				return
			}
			if writeErr := os.WriteFile(path, []byte(markdown), 0o644); writeErr != nil {
				s.status = "Export failed: " + writeErr.Error()
				return
			}
			s.status = "Session exported to " + path
		})
	})
}

// writeSessionMessage renders one transcript message as Markdown.
func writeSessionMessage(b *strings.Builder, message history.TranscriptMessage) {
	switch message.Role {
	case history.RoleUser:
		fmt.Fprintf(b, "## User\n\n%s\n\n", message.Text)
	case history.RoleAssistant:
		fmt.Fprintf(b, "## Assistant\n\n")
		if message.Thinking != nil && *message.Thinking != "" {
			b.WriteString("> " + strings.ReplaceAll(*message.Thinking, "\n", "\n> ") + "\n\n")
		}
		if message.Text != "" {
			b.WriteString(message.Text + "\n\n")
		}
		for _, call := range message.ToolCalls {
			fmt.Fprintf(b, "**%s**", call.Name)
			if call.IsError {
				b.WriteString(" (error)")
			}
			b.WriteString("\n")
			if call.InputPreview != "" {
				fmt.Fprintf(b, "```\n%s\n```\n", call.InputPreview)
			}
			if call.Output != nil && *call.Output != "" {
				fmt.Fprintf(b, "```\n%s\n```\n", *call.Output)
			}
			b.WriteString("\n")
		}
	default:
		if message.Text != "" {
			fmt.Fprintf(b, "> %s\n\n", message.Text)
		}
	}
}

// copySessionResume copies the resume command for one session.
func (s *Shell) copySessionResume(meta history.SessionMeta) {
	s.copyToClipboard(sessionResumeCommand(meta))
}

// historyFiltersActive indicates a scoped view, not an empty catalog.
func historyFiltersActive(query, provider string) bool {
	return strings.TrimSpace(query) != "" || provider != ""
}
