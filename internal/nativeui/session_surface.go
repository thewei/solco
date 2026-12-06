package nativeui

/**
 * [INPUT]: 依赖 commandcenter 的 Action/TargetHistory、workspace_surface.go 的 Session 表面状态、history_detail.go 的只读 Chat 阅读页、history_live.go 的 liveSessionFor/goToPane、history_continue.go 的 Continue、page_history.go 的 sessionMenu、route_header.go 的面包屑规格
 * [OUTPUT]: 提供 openSessionSurface/closeSessionSurface/sessionSurfaceOpen（已关闭会话在 /workspace 中心以只读 Chat 面阅读，2026-12-06 取代 /history 路由页）、openHistoryAgentFromSidebar（侧栏历史行点击：会话仍在运行则直达其 Pane，否则开读者面）、sessionSurfaceHeader（读者面标题栏规格：Agents › 会话标题 + 事实，Go to Pane / Continue 主按钮与 ⋯ 菜单）、sessionRowActions（侧栏行悬停才出现的 Continue / Go to Pane 与 ⋯）、sessionCommandActions/paletteSessions（Command Center 的 Sessions 条目：只用内存里已有的目录切片，输入查询后才出现）
 * [POS]: Sessions 不再是页面：侧栏 Agents 区是唯一入口，读者面是 Terminal/Chat/Detail/Commit 之外的第五个主表面，一次只显示一个；只读，不新增 Herdr 方法，续接走 history_continue.go 的 launch transaction
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/commandcenter"
	"github.com/thewei/solco/internal/history"
)

// openSessionSurface puts one closed session's transcript in the center of
// /workspace. The Router is untouched (the surface lives inside /workspace);
// from another page it first lands on the workspace. A Commit is modal and
// holds the navigation.
func (s *Shell) openSessionSurface(key string) {
	if key == "" || s.holdCommitNavigation() {
		return
	}
	if s.sidePanelOverlayUp() {
		s.closeSidePanel()
	}
	if s.router.Path() != routeWorkspace {
		s.router.Push(routeWorkspace)
	}
	if s.hist.readKey != key {
		s.hist.detailInfo = historyPreview{} // the details card belongs to one session
		s.hist.detailInfoOpen = false
	}
	if s.surface.openSession(s.workspaceContext(), s.selectedPaneID) {
		s.hist.readKey = key
	}
}

// closeSessionSurface leaves the reader for the selected pane's remembered
// surface (Chat or Terminal) — the one "back to the workspace" owner.
func (s *Shell) closeSessionSurface() {
	s.hist.readKey = ""
	if s.surface.current() == WorkspaceSurfaceSession {
		s.showPaneSurface(s.selectedPaneID)
	}
}

// sessionSurfaceOpen reports whether the reader is up on session key.
func (s *Shell) sessionSurfaceOpen(key string) bool {
	return s.router.Path() == routeWorkspace && s.surface.current() == WorkspaceSurfaceSession && s.hist.readKey == key
}

// openHistoryAgentFromSidebar opens a history row of the sidebar's Agents
// list: a session that is still open in a live pane jumps to that pane,
// otherwise its transcript opens in the reader.
func (s *Shell) openHistoryAgentFromSidebar(meta history.SessionMeta) {
	if live, ok := s.liveSessionFor(meta); ok {
		s.goToPane(live.PaneID)
		return
	}
	s.openSessionSurface(meta.Key)
}

// sessionSurfaceHeader names the open session in the title bar: the Agents
// parent leads back to the pane, the facts run on after the title, the
// primary Go to Pane / Continue button sits in tools, and the session's action
// menu is the bar's Actions.
func (s *Shell) sessionSurfaceHeader(key string) routeHeaderSpec {
	spec := routeHeaderSpec{parent: "Agents", onParent: s.closeSessionSurface, title: "Session"}
	meta := s.historyDetailMeta(key)
	if meta == nil {
		return spec
	}
	spec.title = fallbackText(meta.Title, history.Untitled)
	facts := []string{meta.ProjectName, meta.Agent.DisplayName()}
	if s.chatModel != "" && s.chatReadOnly && s.chatConversationID == key {
		facts = append(facts, s.chatModel)
	}
	spec.facts = strings.Join(nonEmptyStrings(facts), " · ")
	snapshot := *meta
	spec.tools = func(c *ui.Context) {
		if live, ok := s.liveSessionFor(snapshot); ok {
			if regularPrimaryButton(c, "Go to Pane").Clicked() {
				s.goToPane(live.PaneID)
			}
			return
		}
		if regularPrimaryButton(c, "Continue").Disabled(!s.canContinue()).Clicked() {
			s.requestContinue(snapshot, nil)
		}
	}
	spec.actions = func(m *ui.Menu) { s.sessionMenu(m, snapshot, false) }
	return spec
}

// sessionRowActions is the sidebar history row's trailing control, drawn only
// under the pointer (2026-12-06: the row's one line has no room for resting
// buttons): the Continue / Go to Pane glyph and the ⋯ menu share the slot the
// age tag leaves. The ⋯ is always built (rowMenuSlot keeps it keyed at zero
// width), so a menu item chosen from its popup still reaches it.
func (s *Shell) sessionRowActions(c *ui.Context, meta history.SessionMeta, shown bool, menu func(*ui.Menu)) {
	k := gorexColorsOf(c.Theme().Dark)
	if shown {
		if live, ok := s.liveSessionFor(meta); ok {
			if gorexIconButton(c, k, iconArrowRight, "Go to Pane", "Go to Pane", false, gorexRowBtn, gorexRowGlyph).Shrink(0).Clicked() {
				s.goToPane(live.PaneID)
			}
		} else if s.canContinue() {
			if gorexIconButton(c, k, iconPlay, "Continue session", "Continue", false, gorexRowBtn, gorexRowGlyph).Shrink(0).Clicked() {
				s.requestContinue(meta, nil)
			}
		}
	}
	rowMenuSlot(c, "session-more:"+meta.Key, "More actions for "+fallbackText(meta.Title, history.Untitled),
		iconActions, shown, gorexRowBtn, gorexRowGlyph, menu)
}

// paletteSessions are the closed sessions the Command Center can offer: the
// sidebar's window and the scanned list, de-duplicated by key, newest first as
// each slice arrived. Both are already in memory — opening the palette reads
// nothing from disk.
func (s *Shell) paletteSessions() []history.SessionSummary {
	seen := make(map[string]bool, len(s.sidebarHistory)+len(s.hist.sessions))
	out := make([]history.SessionSummary, 0, len(s.sidebarHistory)+len(s.hist.sessions))
	for _, list := range [][]history.SessionSummary{s.sidebarHistory, s.hist.sessions} {
		for _, summary := range list {
			if summary.Meta.Archived || seen[summary.Meta.Key] {
				continue
			}
			seen[summary.Meta.Key] = true
			out = append(out, summary)
		}
	}
	return out
}

// paletteSessionMeta resolves a palette result's session key.
func (s *Shell) paletteSessionMeta(key string) (history.SessionMeta, bool) {
	for _, summary := range s.paletteSessions() {
		if summary.Meta.Key == key {
			return summary.Meta, true
		}
	}
	return history.SessionMeta{}, false
}

// sessionCommandActions turns paletteSessions into Command Center entries.
// They surface only once a query is typed (QueryOnly), so the empty palette
// stays short.
func (s *Shell) sessionCommandActions() []commandcenter.Action {
	summaries := s.paletteSessions()
	if len(summaries) == 0 {
		return nil
	}
	live := s.liveAgentIdentities()
	actions := make([]commandcenter.Action, 0, len(summaries))
	for _, summary := range summaries {
		meta := summary.Meta
		if _, running := matchLiveSession(meta, live); running {
			continue
		}
		keywords := []string{"session", "history", "conversation", meta.Agent.DisplayName()}
		if meta.ProjectName != "" {
			keywords = append(keywords, meta.ProjectName)
		}
		actions = append(actions, commandcenter.Action{
			ID: "history." + meta.Key, Title: fallbackText(strings.TrimSpace(meta.Title), history.Untitled),
			Section: "Sessions", Keywords: keywords,
			Kind: commandcenter.TargetHistory, TargetID: meta.Key,
			Available: true, QueryOnly: true,
		})
	}
	return actions
}
