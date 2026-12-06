package nativeui

/**
 * [INPUT]: 依赖只读 HistoryService、history.SessionMeta、agent.ResumeArgs 与原生保存对话框
 * [OUTPUT]: 提供会话的动作清单 sessionMenu（Open/Continue/复制恢复命令/复制 ID/Finder 定位/导出 Markdown/移入回收站，侧栏历史行右键与悬停 ⋯、读者面标题栏 Actions 共用）、Provider 枚举 distinctAgents、Markdown 导出与恢复命令纯函数
 * [POS]: 会话动作的唯一清单（2026-12-06 起 Sessions 页退役，原 page_history.go 只剩这一层）；动作只读或经 Trash/Herdr 既有通道，不自建运行时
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

// sessionMenu is the one action list of a session (the sidebar row's context
// menu and hover ⋯, and the reader header's Actions share it).
func (s *Shell) sessionMenu(m *ui.Menu, meta history.SessionMeta, withOpen bool) {
	if withOpen {
		if m.Item("Open").Chosen() {
			s.openSessionSurface(meta.Key)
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
