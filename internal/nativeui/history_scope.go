package nativeui

/**
 * [INPUT]: 依赖 Sidebar 全局工作区选择器、HistoryListView、agent_card 共享卡片行与 sidebar.go 共享分组器
 * [OUTPUT]: Sessions 侧栏导航与范围真相：historyNav（顶部紧凑过滤/筛选排序/Select/Trash/Refresh 工具行、与侧栏 Agents 同构的分组列表、底部批量操作条）、historyScopeRoot/historyProjectRoot、showHistoryScope、syncHistoryScope、trashScoped
 * [POS]: Sessions 侧栏 Master-Detail 列表宿主；范围由顶部工作区选择器统一驱动，不再单独渲染旧 This project / All sessions / Quota 入口
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/sessiontrash"
)

// historyProjectRoot is the folder of the selected workspace, else the
// selected Tab's repository or working directory. Sessions are read from this
// Mac, so a remote Herdr instance has no local project to match.
func (s *Shell) historyProjectRoot() string {
	if s.activeIsRemote() {
		return ""
	}
	if root := s.sidebarWorkspaceRoot(); root != "" {
		return root
	}
	if s.git != nil && s.git.root != "" {
		return s.git.root
	}
	return s.selectedTabCWD()
}

// historyScopeRoot is the folder the Sessions list is scoped to: the global
// sidebar workspace selector's folder, or "" for All Workspaces.
func (s *Shell) historyScopeRoot() string {
	if s.activeIsRemote() {
		return ""
	}
	return s.sidebarWorkspaceRoot()
}

// showHistoryScope opens the Sessions list at one scope by updating the shared
// sidebar workspace filter.
func (s *Shell) showHistoryScope(all bool) {
	if all {
		s.setSidebarWorkspace("")
	} else if root := s.historyProjectRoot(); root != "" {
		s.setSidebarWorkspace(root)
	}
	s.showHistoryIndex()
}

// syncHistoryScope reloads the list when the workspace filter has moved under it.
func (s *Shell) syncHistoryScope() {
	if !s.hist.loaded || s.hist.scopeRoot == s.historyScopeRoot() {
		return
	}
	s.hist.provider = ""
	s.applyHistoryFilters()
}

// ensureHistoryLoaded triggers initial catalog/trash loads and auto-selects the
// newest session when entering /history via user navigation.
func (s *Shell) ensureHistoryLoaded() {
	s.syncHistoryScope()
	if !s.hist.loaded && !s.hist.loading && s.hist.errText == "" {
		s.requestHistoryList()
	}
	if s.hist.trash != nil && !s.hist.trashRequested {
		s.requestTrashList()
	}
	if s.router.Path() == routeHistory && s.hist.autoSelect && !s.hist.showTrash && s.hist.loaded {
		s.hist.autoSelect = false
		if len(s.hist.sessions) > 0 {
			s.router.Replace(routeHistory + "/" + s.hist.sessions[0].Meta.Key)
		}
	}
}

// openHistoryDetail switches the right pane to one session without leaving the
// Sessions sidebar. Subsequent detail switches replace the detail entry so Back
// returns straight to Workspace.
func (s *Shell) openHistoryDetail(key string) {
	target := routeHistory + "/" + key
	if s.router.Path() == target {
		return
	}
	if strings.HasPrefix(s.router.Path(), routeHistory+"/") {
		s.router.Replace(target)
		return
	}
	s.router.Push(target)
}

// historyTotals reads the Provider totals the filter menu needs.
func historyTotals(ctx context.Context, service HistoryListView, projectRoot string) (all, project []history.ProviderCount) {
	if source, ok := service.(HistoryProviderCountView); ok {
		if totals, err := source.ProviderCounts(ctx); err == nil {
			all = totals
		} else if ctx.Err() == nil {
			slog.Warn("history provider counts unavailable", "error", err)
		}
	}
	if source, ok := service.(HistoryProjectCountView); ok && projectRoot != "" {
		if totals, err := source.ProviderCountsIn(ctx, projectRoot); err == nil {
			project = totals
		} else if ctx.Err() == nil {
			slog.Warn("history project counts unavailable", "error", err)
		}
	}
	return all, project
}

// providerTotal sums every Provider's count.
func providerTotal(totals []history.ProviderCount) int {
	sum := 0
	for _, total := range totals {
		sum += total.Count
	}
	return sum
}

// trashScoped is what the Trash view shows: the entries of the scope's
// project, or all of them under All Workspaces.
func (s *Shell) trashScoped() []sessiontrash.Item {
	root := s.historyScopeRoot()
	if root == "" {
		return s.hist.trashItems
	}
	scoped := make([]sessiontrash.Item, 0, len(s.hist.trashItems))
	for _, item := range s.hist.trashItems {
		if history.ProjectContains(root, item.Summary.Meta.ProjectPath) {
			scoped = append(scoped, item)
		}
	}
	return scoped
}

// focusedTrashSummary returns the Trash item shown in the right detail pane:
// the user's clicked row if still present, else the first visible Trash entry.
func (s *Shell) focusedTrashSummary() (history.SessionSummary, bool) {
	rows := s.trashRows()
	if len(rows) == 0 {
		return history.SessionSummary{}, false
	}
	for _, row := range rows {
		if row.Meta.Key == s.hist.trashFocusKey {
			return row, true
		}
	}
	return rows[0], true
}

// noProjectSessions is the empty state of a project scope that holds nothing
// while other projects do, with the way out.
func (s *Shell) noProjectSessions(c *ui.Context, title string) {
	ui.Column(c).Grow(1).Center().Gap(Spacing().M).Children(func() {
		ui.Text(c, title).FontWeight(WeightSemibold)
		if regularButton(c, "Show All Sessions").Clicked() {
			s.showHistoryScope(true)
		}
	})
}

// historyNav is the Sessions sidebar body: a compact toolbar (filter input,
// Provider/Sort menu, Select, Trash, Refresh), an Agent-spec grouped session
// list (or Trash list), and the compact batch bar above the Back footer.
func (s *Shell) historyNav(c *ui.Context) {
	s.ensureHistoryLoaded()
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		s.historySidebarToolbar(c)
		s.historySidebarList(c)
		if s.selectionBarShown() {
			s.historySelectionBar(c)
		}
	})
}

func (s *Shell) historySidebarToolbar(c *ui.Context) {
	t := c.Theme()
	k := gorexColorsOf(t.Dark)
	sp := Spacing()
	tokens := designTokens(t.Dark)
	ui.Column(c).FillWidth().Padding(0, sidebarGutter, sp.XS).Gap(sp.XS).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Gap(sp.XS).AlignItems(ui.Center).Children(func() {
			field := searchField(c, &s.hist.query).Grow(1).MinWidth(0).Label("Filter sessions").Placeholder("Filter sessions")
			if field.Changed() || field.Submitted() {
				s.applyHistoryFilters()
			}
			filterActive := s.hist.provider != "" || s.agentsSortMode() != agentSortTime
			filterBtn := gorexIconButton(c, k, iconSort, "Filter and sort sessions", "Filter & Sort", filterActive, gorexPaneBtn, gorexPaneGlyph)
			filterBtn.Menu(s.sessionsFilterSortMenu)

			if s.hist.trash != nil && !s.hist.showTrash && (len(s.hist.sessions) > 0 || s.hist.selecting) {
				if gorexIconButton(c, k, iconTask, "Select sessions", "Select sessions", s.hist.selecting, gorexPaneBtn, gorexPaneGlyph).Clicked() {
					s.setHistorySelecting(!s.hist.selecting)
				}
			}
			if s.trashAvailable() {
				trashCount := len(s.trashScoped())
				tip := "Trash"
				if trashCount > 0 {
					tip = fmt.Sprintf("Trash (%d)", trashCount)
				}
				trashBtn := gorexIconButton(c, k, iconTrash, "Trash", tip, s.hist.showTrash, gorexPaneBtn, gorexPaneGlyph)
				if trashCount > 0 && !s.hist.showTrash {
					trashBtn.DrawOver(func(p *ui.Painter, r ui.Rect) {
						p.Fill(ui.Rect{X: r.X + r.W - 6, Y: r.Y + 2, W: 5, H: 5}, t.Accent, 2.5)
					})
				}
				if trashBtn.Clicked() {
					s.setHistoryTrashView(!s.hist.showTrash)
				}
			}
			if gorexIconButton(c, k, iconRefresh, "Refresh sessions", "Refresh sessions", false, gorexPaneBtn, gorexPaneGlyph).Clicked() {
				s.refreshHistoryScan()
			}
		})

		if s.hist.provider != "" || s.agentsSortMode() != agentSortTime {
			ui.Row(c).FillWidth().Gap(sp.XS).Wrap().AlignItems(ui.Center).Children(func() {
				if s.hist.provider != "" {
					label := history.AgentID(s.hist.provider).DisplayName() + " ×"
					if compactButton(c, label).Clicked() {
						s.hist.provider = ""
						s.applyHistoryFilters()
					}
				}
				if mode := s.agentsSortMode(); mode != agentSortTime {
					label := "By Workspace ×"
					if mode == agentSortStatus {
						label = "By Status ×"
					}
					if compactButton(c, label).Clicked() {
						s.setAgentsSort(agentSortTime)
					}
				}
			})
		}

		if s.hist.showTrash {
			count := len(s.trashScoped())
			ui.Row(c).FillWidth().Padding(sp.XS, sp.S).Gap(sp.S).Radius(Radius().Control).
				Background(tokens.PanelHover).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%d in Trash", count)).FontSize(Typography().Micro).
					FontWeight(WeightSemibold).TextColor(t.Text).Grow(1).SingleLine()
				if count > 0 {
					if compactButton(c, "Empty Trash").Clicked() {
						s.confirmEmptyTrash()
					}
				}
			})
		}
	})
}

// sessionsFilterSortMenu combines Agent-spec grouping/sorting with Provider filtering.
func (s *Shell) sessionsFilterSortMenu(m *ui.Menu) {
	for _, opt := range agentSortModes {
		if m.Item(opt.Label).Checked(s.agentsSortMode() == opt.Mode).Chosen() {
			s.setAgentsSort(opt.Mode)
		}
	}
	if providers := s.historyProviders(); len(providers) > 1 {
		m.Separator()
		allCount := 0
		for _, id := range providers {
			allCount += s.historyTabCount(id)
		}
		allLabel := "All Agents"
		if allCount > 0 {
			allLabel = fmt.Sprintf("All Agents (%d)", allCount)
		}
		if m.Item(allLabel).Checked(s.hist.provider == "").Chosen() {
			s.hist.provider = ""
			s.applyHistoryFilters()
		}
		for _, id := range providers {
			label := id.DisplayName()
			if n := s.historyTabCount(id); n > 0 {
				label = fmt.Sprintf("%s (%d)", label, n)
			}
			if m.Item(label).Checked(s.hist.provider == string(id)).Chosen() {
				s.hist.provider = string(id)
				s.applyHistoryFilters()
			}
		}
	}
	m.Separator()
	if m.Item("Sort by Updated Time").Checked(s.agentsSortByTime).Chosen() {
		s.agentsSortByTime = !s.agentsSortByTime
	}
	if s.agentsSortByTime {
		if m.Item("Newest First").Checked(!s.agentsSortAscending).Chosen() {
			s.agentsSortAscending = false
		}
		if m.Item("Oldest First").Checked(s.agentsSortAscending).Chosen() {
			s.agentsSortAscending = true
		}
	}
}

func (s *Shell) historySidebarList(c *ui.Context) {
	t := c.Theme()
	sp := Spacing()
	if s.hist.service == nil {
		ui.Column(c).Grow(1).Center().Padding(sp.L).Children(func() {
			ui.Text(c, "Sessions unavailable").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
		})
		return
	}
	if s.hist.showTrash {
		s.trashSidebarList(c)
		return
	}
	if (s.hist.loading || s.hist.scanning) && len(s.hist.sessions) == 0 {
		ui.Column(c).Grow(1).Center().Gap(sp.S).Padding(sp.L).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "Loading sessions…").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
		})
		return
	}
	if len(s.hist.sessions) == 0 {
		ui.Column(c).Grow(1).Center().Gap(sp.S).Padding(sp.L).Children(func() {
			msg := "No sessions yet"
			if historyFiltersActive(s.hist.query, s.hist.provider) {
				msg = "No matching sessions"
			} else if s.hist.scopeRoot != "" && s.hist.allTotal > 0 {
				msg = "No sessions in this workspace"
			}
			ui.Text(c, msg).FontSize(Typography().BodySmall).TextColor(t.TextMuted)
		})
		return
	}

	entries := make([]sidebarAgentEntry, 0, len(s.hist.sessions))
	var liveCards []agent.AgentCardModel
	for i := range s.hist.sessions {
		row := s.hist.sessions[i]
		entry := sidebarAgentEntry{History: &row}
		if live, ok := s.liveSessionFor(row.Meta); ok {
			if card, ok := s.agentCardForPane(live.PaneID); ok {
				cardCopy := card
				entry.Card = &cardCopy
				liveCards = append(liveCards, cardCopy)
			}
		}
		entries = append(entries, entry)
	}
	dupProjects := duplicateAgentProjectLabels(liveCards)
	paneOrder := s.paneOrderMap()

	var groups []agentGroup
	switch s.agentsSortMode() {
	case agentSortWorkspace:
		groups = s.groupAgentEntriesByWorkspace(entries, paneOrder)
	case agentSortStatus:
		groups = s.groupAgentEntriesByStatus(entries, paneOrder)
	default:
		groups = s.groupAgentEntriesByTime(entries, paneOrder)
	}

	s.navList(c, &s.nav.sessions, true, ui.Scroll(c).Grow(1).MinHeight(0), func() {
		ui.Column(c).FillWidth().Padding(0, sidebarGutter, sp.M).Gap(1).Children(func() {
			s.agentGroupItemsWith(c, groups, &s.nav.sessions, true, func(entry sidebarAgentEntry, hideProject bool, groupRoot string) {
				if entry.History == nil {
					return
				}
				summary := *entry.History
				meta := summary.Meta
				key := meta.Key
				selecting := s.historySelecting()
				ticked := selecting && s.hist.selected[key]
				selected := !selecting && s.router.Path() == routeHistory+"/"+key
				var leading func()
				if selecting {
					leading = func() { selectionMark(c, ticked) }
				}
				menu := func(m *ui.Menu) { s.sessionMenu(m, meta, false) }
				trailing := func(hovered bool) {
					if selecting {
						return
					}
					rowMenuSlot(c, "session-more:"+key, "More actions for "+fallbackText(meta.Title, history.Untitled),
						iconActions, hovered, gorexRowBtn, gorexRowGlyph, menu)
				}
				var row ui.Element
				if entry.Card != nil {
					card := *entry.Card
					hideFacts := hideProject && groupRoot != "" && s.agentGitRoot(card) == groupRoot
					row = s.agentCardRowWith(c, card, selected || ticked, dupProjects, hideProject, hideFacts, leading, trailing)
				} else {
					row = s.historyAgentRowWith(c, summary, selected, ticked, hideProject, leading, trailing)
				}
				row.FocusRing(false)
				activated := s.nav.sessions.row(c, row, navRow{Key: "hist:" + key, Pick: selected || ticked})
				if s.nav.sessions.showsCursor(row) {
					row.Background(designTokens(t.Dark).SidebarSelect)
				}
				row.ContextMenu(menu)
				if row.Clicked() || activated {
					if selecting {
						s.setHistorySelected([]string{key}, !ticked)
					} else {
						s.openHistoryDetail(key)
					}
				}
			})
			if s.hist.loading || s.hist.scanning {
				ui.Text(c, "Updating…").FontSize(Typography().Micro).TextColor(t.TextMuted).Padding(sp.S, agentCardPadX)
			}
		})
	})
}

func (s *Shell) trashSidebarList(c *ui.Context) {
	t := c.Theme()
	sp := Spacing()
	rows := s.trashRows()
	if !s.hist.trashLoaded {
		ui.Column(c).Grow(1).Center().Gap(sp.S).Padding(sp.L).Children(func() {
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "Loading Trash…").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
		})
		return
	}
	if len(rows) == 0 {
		ui.Column(c).Grow(1).Center().Padding(sp.L).Children(func() {
			msg := "Trash is empty"
			if historyFiltersActive(s.hist.query, s.hist.provider) {
				msg = "No matching sessions"
			}
			ui.Text(c, msg).FontSize(Typography().BodySmall).TextColor(t.TextMuted)
		})
		return
	}
	hideProject := s.sidebarWorkspace != ""
	focused, _ := s.focusedTrashSummary()
	s.navList(c, &s.nav.sessions, true, ui.Scroll(c).Grow(1).MinHeight(0), func() {
		ui.Column(c).FillWidth().Padding(0, sidebarGutter, sp.M).Gap(1).Children(func() {
			for _, summary := range rows {
				summary := summary
				meta := summary.Meta
				key := meta.Key
				ticked := s.hist.selected[key]
				isFocused := focused.Meta.Key == key
				leading := func() { selectionMark(c, ticked) }
				menu := func(m *ui.Menu) { s.trashMenu(m, meta) }
				trailing := func(hovered bool) {
					rowMenuSlot(c, "trash-more:"+key, "Actions for "+fallbackText(meta.Title, history.Untitled),
						iconChevronDown, hovered, gorexRowBtn, gorexRowGlyph, menu)
				}
				row := s.historyAgentRowWith(c, summary, isFocused, ticked, hideProject, leading, trailing)
				row.FocusRing(false)
				activated := s.nav.sessions.row(c, row, navRow{Key: "trash:" + key, Pick: isFocused || ticked})
				if s.nav.sessions.showsCursor(row) {
					row.Background(designTokens(t.Dark).SidebarSelect)
				}
				row.ContextMenu(menu)
				if row.Clicked() || activated {
					s.hist.trashFocusKey = key
					s.setHistorySelected([]string{key}, !ticked)
				}
			}
		})
	})
}
