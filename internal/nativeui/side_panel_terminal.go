package nativeui

/**
 * [INPUT]: 依赖 side_panel.go 的右侧面板状态与可用性门控、terminal.go 的 attachTerminalSurface / paneFrames / renderSplitDividers / paneCardHeader 动作 / takenOverBanner、tabbar.go 的 resolveTabDisplay / tabZoneAt / tabGap / mergeTabs / tabTipSpec、terminal_menu.go 的 terminalPaneMenu、Herdr 的 CreateTab / CloseTab
 * [OUTPUT]: 对外提供 Shell.sidePanelTerminalPage（右侧栏 Terminal 页：与内容区完全对齐的非 Agent 终端标签条——支持拖拽排序/合并/拖入窗格/右键菜单/关闭/+新建——以及带完整窗格头、运行按钮、更多菜单、分屏拖拽与四边拆分的终端画布）、isSidePanelPane、prepareSidePanelTerminal、syncSidePanelTerminals / closeSidePanelTerminals
 * [POS]: 当 "Show Tabs in Sidebar" 开启时，右侧面板的第三页（Changes | Files | Terminal），完整复用内容区 Terminal 与 Tabbar 的排序/分屏/菜单能力并过滤掉 Agent 窗格，同时与中心区选中态和焦点保持隔离
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"log/slog"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
)

// isNonAgentPane reports whether pane does not host a live Agent.
func (s *Shell) isNonAgentPane(p herdr.Pane) bool {
	return s.paneAgent(p.ID) == nil
}

// isSidePanelTab reports whether tabID is a non-Agent tab currently shown in
// the right panel's Terminal tab bar (so right-panel tab/pane operations stay
// scoped to the right panel and never hijack the center selection).
func (s *Shell) isSidePanelTab(tabID string) bool {
	if tabID == "" || !s.sidePanelTerminalVisible() {
		return false
	}
	for _, tab := range s.sidePanelTerminalTabs() {
		if tab.ID == tabID {
			return true
		}
	}
	return false
}

// moveSidePanelPaneToNewTab extracts paneID into a new tab in workspaceID and
// selects that new tab inside the right panel without touching center selection.
func (s *Shell) moveSidePanelPaneToNewTab(paneID, workspaceID string) {
	s.splitPaneToNewTabAt(paneID, workspaceID, -1, true)
}
func (s *Shell) isSidePanelPane(paneID string) bool {
	if paneID == "" || !s.sidePanelTerminalVisible() {
		return false
	}
	for _, surface := range s.sidePanelTerminals {
		if surface != nil && surface.paneID == paneID {
			return true
		}
	}
	return false
}

// sidePanelTerminalTabs returns the active Workspace's Tabs that contain at
// least one non-Agent Terminal pane, in Herdr's canonical order.
func (s *Shell) sidePanelTerminalTabs() []herdr.Tab {
	project := s.selectedProject()
	if project == nil {
		return nil
	}
	tabs := tabsForProject(s.projection, project.ID)
	out := make([]herdr.Tab, 0, len(tabs))
	for _, tab := range tabs {
		if s.tabMatchesPaneFilter(tab, s.isNonAgentPane) {
			out = append(out, tab)
		}
	}
	return out
}

// tabShownInCenterTerminal reports whether tabID is currently attached and
// displayed on the center Terminal surface (so the right panel must not
// double-attach the exact same PTY).
func (s *Shell) tabShownInCenterTerminal(tabID string) bool {
	if tabID == "" || s.surface.current() != WorkspaceSurfaceTerminal {
		return false
	}
	return s.selectedTabID == tabID
}

// sidePanelActiveTerminalTab resolves the active non-Agent Terminal tab for
// the current workspace: the per-workspace remembered choice if still present,
// else the first non-Agent tab not currently displayed on the center Terminal
// surface, else the first non-Agent tab.
func (s *Shell) sidePanelActiveTerminalTab() (herdr.Tab, bool) {
	project := s.selectedProject()
	if project == nil {
		return herdr.Tab{}, false
	}
	tabs := s.sidePanelTerminalTabs()
	if len(tabs) == 0 {
		return herdr.Tab{}, false
	}
	want := s.sidePanel.termTabID
	if want == "" && s.sidePanel.termTabByProject != nil {
		want = s.sidePanel.termTabByProject[project.ID]
	}
	for _, tab := range tabs {
		if tab.ID == want {
			return tab, true
		}
	}
	// Prefer a tab not currently open on the center Terminal surface so the
	// user immediately gets a live side-by-side terminal when available.
	for _, tab := range tabs {
		if !s.tabShownInCenterTerminal(tab.ID) {
			return tab, true
		}
	}
	return tabs[0], true
}

// selectSidePanelTerminalTab switches the right panel's active Terminal tab
// without touching the center's selectedTabID / selectedPaneID.
func (s *Shell) selectSidePanelTerminalTab(tabID string) {
	if tabID == "" {
		return
	}
	s.sidePanel.termTabID = tabID
	s.sidePanel.termPaneID = ""
	if project := s.selectedProject(); project != nil {
		if s.sidePanel.termTabByProject == nil {
			s.sidePanel.termTabByProject = make(map[string]string)
		}
		s.sidePanel.termTabByProject[project.ID] = tabID
	}
	s.sidePanel.focusTerminal = true
	s.syncSidePanelTerminals(s.projection)
}

// selectSidePanelPane focuses one pane inside the right panel's active tab
// without disturbing the center's selectedPaneID. When the right panel's active
// tab is zoomed, it moves Herdr's zoom focus to paneID via the non-stealing
// navigation zoom seam so hidden panes become visible immediately.
func (s *Shell) selectSidePanelPane(paneID string) {
	if paneID == "" {
		return
	}
	if pane := paneByID(s.projection, paneID); pane != nil {
		if target, mode, ok := navigationZoomMutation(s.projection, pane.TabID, pane.ID); ok {
			s.sidePanel.focusTerminal = true
			s.runNavigationZoom(target, mode)
		}
	}
	s.sidePanel.termPaneID = paneID
	for _, surface := range s.sidePanelTerminals {
		if surface != nil {
			surface.focused = surface.paneID == paneID
		}
	}
}

// prepareSidePanelTerminal runs when the user switches to or opens the right
// panel's Terminal page: if the current workspace has no non-Agent Terminal
// tabs yet, it creates one automatically without disturbing the center view.
func (s *Shell) prepareSidePanelTerminal() {
	project := s.selectedProject()
	if project == nil {
		s.closeSidePanelTerminals()
		return
	}
	if tab, ok := s.sidePanelActiveTerminalTab(); ok {
		s.selectSidePanelTerminalTab(tab.ID)
		return
	}
	s.createSidePanelTerminal(*project)
}

// createSidePanelTerminal spawns a new plain Terminal tab in project for the
// right panel without changing the center's active Agent / Chat / Terminal
// selection.
func (s *Shell) createSidePanelTerminal(project herdr.Project) {
	if s.activeInstance == "" || s.runtime == nil || s.sidePanel.creatingTerm {
		return
	}
	s.sidePanel.creatingTerm = true
	instance := s.activeInstance
	existing := make(map[string]bool)
	for _, tab := range tabsForProject(s.projection, project.ID) {
		existing[tab.ID] = true
	}
	s.dispatch(func() {
		projection, err := s.runtime.CreateTab(instance, project.ID, project.CWD)
		s.applyOnWindow(func() {
			s.sidePanel.creatingTerm = false
			if err != nil {
				slog.Warn("side panel create terminal failed", "project", project.ID, "error", err)
				s.pendingToast = "Could not open Terminal"
				return
			}
			if s.activeInstance != instance {
				return
			}
			// Find the newly created tab before applying projection so we can
			// select it in the right panel without altering center selection.
			newTabID := ""
			for _, tab := range tabsForProject(projection, project.ID) {
				if !existing[tab.ID] {
					newTabID = tab.ID
				}
			}
			if newTabID != "" {
				s.sidePanel.termTabID = newTabID
				s.sidePanel.termPaneID = ""
				if s.sidePanel.termTabByProject == nil {
					s.sidePanel.termTabByProject = make(map[string]string)
				}
				s.sidePanel.termTabByProject[project.ID] = newTabID
				s.sidePanel.focusTerminal = true
			}
			s.applyMutationResult(projection, false)
		})
	})
}

// advanceSidePanelTabBeforeClose advances the right panel's remembered tab
// selection when tabID is about to be closed via the shared confirm dialog.
func (s *Shell) advanceSidePanelTabBeforeClose(tabID string) {
	if tabID == "" || s.sidePanel.termTabID != tabID {
		return
	}
	tabs := s.sidePanelTerminalTabs()
	nextID := ""
	for i, tab := range tabs {
		if tab.ID == tabID {
			if i+1 < len(tabs) {
				nextID = tabs[i+1].ID
			} else if i > 0 {
				nextID = tabs[i-1].ID
			}
			break
		}
	}
	s.sidePanel.termTabID = nextID
	s.sidePanel.termPaneID = ""
	if project := s.selectedProject(); project != nil && s.sidePanel.termTabByProject != nil {
		if nextID != "" {
			s.sidePanel.termTabByProject[project.ID] = nextID
		} else {
			delete(s.sidePanel.termTabByProject, project.ID)
		}
	}
}

// closeSidePanelTerminalTab routes a right-panel tab close through the shared
// confirm dialog so every tab/pane close requires explicit confirmation.
func (s *Shell) closeSidePanelTerminalTab(tabID string) {
	s.closeTabAction(tabID)
}

// sidePanelNonAgentPaneCount returns how many non-Agent panes live in tabID.
func (s *Shell) sidePanelNonAgentPaneCount(tabID string) int {
	if tabID == "" {
		return 0
	}
	count := 0
	for _, p := range panesForTab(s.projection, tabID) {
		if s.isNonAgentPane(p) {
			count++
		}
	}
	return count
}

// splitSidePanelPane splits paneID inside the right panel and focuses the
// newly created pane without disturbing the center selection.
func (s *Shell) splitSidePanelPane(paneID, direction string) {
	if paneID == "" || s.activeInstance == "" || s.runtime == nil || s.loading {
		return
	}
	pane := paneByID(s.projection, paneID)
	if pane == nil {
		return
	}
	tabID := pane.TabID
	instance := s.activeInstance
	existing := make(map[string]bool)
	for _, p := range panesForTab(s.projection, tabID) {
		existing[p.ID] = true
	}
	s.dispatch(func() {
		projection, err := s.runtime.SplitPane(instance, paneID, direction)
		s.applyOnWindow(func() {
			if err != nil {
				slog.Warn("side panel split pane failed", "pane_id", paneID, "direction", direction, "error", err)
				s.pendingToast = "Could not split pane"
				return
			}
			if s.activeInstance != instance {
				return
			}
			for _, p := range panesForTab(projection, tabID) {
				if !existing[p.ID] {
					s.sidePanel.termPaneID = p.ID
					s.sidePanel.focusTerminal = true
					break
				}
			}
			s.applyMutationResult(projection, false)
		})
	})
}

// advanceSidePanelPaneBeforeClose updates the right panel's remembered pane
// (or tab when closing the last non-Agent pane) before a confirmed close-pane.
func (s *Shell) advanceSidePanelPaneBeforeClose(paneID string) {
	if paneID == "" || s.sidePanel.termTabID == "" {
		return
	}
	pane := paneByID(s.projection, paneID)
	if pane == nil || pane.TabID != s.sidePanel.termTabID {
		return
	}
	var nonAgent []herdr.Pane
	for _, p := range panesForTab(s.projection, pane.TabID) {
		if s.isNonAgentPane(p) {
			nonAgent = append(nonAgent, p)
		}
	}
	if len(nonAgent) <= 1 {
		s.advanceSidePanelTabBeforeClose(pane.TabID)
		return
	}
	if s.sidePanel.termPaneID != paneID {
		return
	}
	for i, p := range nonAgent {
		if p.ID == paneID {
			if i+1 < len(nonAgent) {
				s.sidePanel.termPaneID = nonAgent[i+1].ID
			} else if i > 0 {
				s.sidePanel.termPaneID = nonAgent[i-1].ID
			}
			break
		}
	}
}

func (s *Shell) armSidePanelTabSpringLoad(tabID string) {
	if tabID == "" || tabID == s.sidePanel.termTabID || s.sidePanel.springTab == tabID {
		return
	}
	s.clearSidePanelTabSpringLoad()
	s.sidePanel.springTab = tabID
	s.sidePanel.springTimer = time.AfterFunc(tabSpringLoadDelay, func() {
		s.applyOnWindow(func() {
			if s.sidePanel.springTab != tabID {
				return
			}
			s.clearSidePanelTabSpringLoad()
			s.selectSidePanelTerminalTab(tabID)
		})
	})
}

func (s *Shell) clearSidePanelTabSpringLoad() {
	if s.sidePanel.springTimer != nil {
		s.sidePanel.springTimer.Stop()
		s.sidePanel.springTimer = nil
	}
	s.sidePanel.springTab = ""
}

// closeSidePanelTerminals detaches every terminal owned by the right panel.
// Hidden right-panel tabs keep no attachment fleet.
func (s *Shell) closeSidePanelTerminals() {
	s.sidePanel.termFocused = false
	s.sidePanel.termCanvasBounds = ui.Rect{}
	if s.terminalFind.open && s.terminalFind.sidePanel {
		s.closeTerminalFind()
	}
	s.clearSidePanelTabSpringLoad()
	if len(s.sidePanelTerminals) == 0 {
		return
	}
	slog.Debug("close side panel terminal attachments", "instance", s.activeInstance, "count", len(s.sidePanelTerminals))
	for key, surface := range s.sidePanelTerminals {
		if surface != nil && surface.term != nil {
			_ = surface.term.Close()
		}
		delete(s.sidePanelTerminals, key)
	}
}

// syncSidePanelTerminals reconciles the right panel's terminal attachments
// against projection. It attaches ONLY the non-Agent pane(s) of the active
// right-panel tab while the Terminal page is visible, and never double-attaches
// a terminal_id already owned by the center canvas (s.terminals).
func (s *Shell) syncSidePanelTerminals(projection herdr.Projection) {
	if !s.sidePanelTerminalVisible() {
		s.closeSidePanelTerminals()
		return
	}
	tab, ok := s.sidePanelActiveTerminalTab()
	if !ok {
		s.closeSidePanelTerminals()
		return
	}
	// Keep sidePanel.termTabID in sync when workspace switches or tabs close.
	if s.sidePanel.termTabID != tab.ID {
		s.sidePanel.termTabID = tab.ID
		s.sidePanel.termPaneID = ""
		if project := s.selectedProject(); project != nil {
			if s.sidePanel.termTabByProject == nil {
				s.sidePanel.termTabByProject = make(map[string]string)
			}
			s.sidePanel.termTabByProject[project.ID] = tab.ID
		}
	}

	desired := make(map[string]paneGeometry)
	if !s.tabShownInCenterTerminal(tab.ID) {
		panes := panesForTab(projection, tab.ID)
		focusedPaneID := ""
		for _, p := range panes {
			if s.isNonAgentPane(p) && p.ID == s.sidePanel.termPaneID {
				focusedPaneID = p.ID
				break
			}
		}
		if focusedPaneID == "" {
			for _, p := range panes {
				if s.isNonAgentPane(p) {
					focusedPaneID = p.ID
					break
				}
			}
		}
		s.sidePanel.termPaneID = focusedPaneID
		raw := visiblePaneGeometry(projection, tab.ID, focusedPaneID)
		for key, geom := range raw {
			if !s.isNonAgentPane(geom.pane) {
				continue
			}
			// Never double-attach a PTY already attached in the center canvas.
			if _, heldByCenter := s.terminals[key]; heldByCenter {
				continue
			}
			desired[key] = geom
		}
		// If a mixed tab (Agent + non-Agent) is zoomed on its Agent pane,
		// visiblePaneGeometry returns only that Agent pane. Fall back to the
		// right panel's own non-Agent pane so the panel never stalls on
		// "Connecting…".
		if len(desired) == 0 && focusedPaneID != "" {
			if pane := paneByID(projection, focusedPaneID); pane != nil && pane.TerminalID != "" && s.isNonAgentPane(*pane) {
				if _, heldByCenter := s.terminals[pane.TerminalID]; !heldByCenter {
					unit := herdr.LayoutRect{Width: 1, Height: 1}
					desired[pane.TerminalID] = paneGeometry{pane: *pane, area: unit, rect: unit, focused: true}
				}
			}
		}
	}

	if s.sidePanelTerminals == nil {
		s.sidePanelTerminals = make(map[string]*terminalSurface)
	}
	for key, surface := range s.sidePanelTerminals {
		if _, keep := desired[key]; !keep {
			if surface != nil && surface.term != nil {
				_ = surface.term.Close()
			}
			delete(s.sidePanelTerminals, key)
		}
	}
	isCore := herdr.ParseRef(s.activeInstance).Core
	for key, geometry := range desired {
		if surface := s.sidePanelTerminals[key]; surface != nil {
			if want := localDragSelectFor(geometry, isCore); want != surface.dragSelect {
				_ = surface.term.Close()
				delete(s.sidePanelTerminals, key)
			} else {
				surface.area = geometry.area
				surface.rect = geometry.rect
				surface.focused = geometry.focused
				surface.label = geometry.pane.Label
				surface.cwd = geometry.pane.CWD
				surface.agent = geometry.pane.Agent
				surface.agentStatus = geometry.pane.AgentStatus
				s.reconcileSurfaceScroll(surface, geometry.pane)
				continue
			}
		}
		if s.win == nil {
			continue
		}
		surface, err := s.attachTerminalSurface(key, geometry, isCore, s.sidePanelTerminals)
		if err != nil {
			slog.Warn("side panel terminal attach failed", "pane_id", geometry.pane.ID, "error", err)
			continue
		}
		s.sidePanelTerminals[key] = surface
	}
}

// sidePanelTerminalPage renders the right panel's Terminal page: a full
// reorderable/mergeable tab strip of the current workspace's non-Agent
// terminals (with context menu, + to open a new one, pane drop-to-new-tab, and
// × to close) above the full gorex pane-card terminal canvas.
func (s *Shell) sidePanelTerminalPage(c *ui.Context) {
	t := c.Theme()
	k := gorexColorsOf(t.Dark)
	project := s.selectedProject()
	tabs := s.sidePanelTerminalTabs()
	activeTab, hasActive := s.sidePanelActiveTerminalTab()

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		s.sidePanelTerminalTabBar(c, k, project, tabs, activeTab.ID)
		if !hasActive {
			s.sidePanel.termFocused = false
			s.sidePanel.termCanvasBounds = ui.Rect{}
			s.sidePanelTerminalEmpty(c, project)
			return
		}
		if s.tabShownInCenterTerminal(activeTab.ID) {
			s.sidePanel.termFocused = false
			s.sidePanel.termCanvasBounds = ui.Rect{}
			s.sidePanelTerminalInCenterNotice(c, project)
			return
		}
		s.sidePanelTerminalFindBar(c)
		s.sidePanelTerminalCanvas(c, k, activeTab.ID)
	})
}

// sidePanelTerminalTabBar renders the horizontal tab strip for non-Agent
// terminals inside the right panel, reusing tabbar.go's drag-to-reorder,
// drag-to-merge, pane drop, context menu and rich tooltip primitives.
func (s *Shell) sidePanelTerminalTabBar(c *ui.Context, k *gorexColors, project *herdr.Project, tabs []herdr.Tab, activeTabID string) {
	t := c.Theme()
	tokens := s.tokens(t.Dark)
	activity := buildSidebarActivity(s.projection, s.serviceIndex, s.paneShellIdle)
	projectID := ""
	if project != nil {
		projectID = project.ID
	}

	ui.Row(c.Key("side-panel-term-tabs")).FillWidth().Height(32).Shrink(0).
		Padding(0, 6).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(tokens.BorderSubtle).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			ui.Row(c).Gap(2).AlignItems(ui.Center).FillHeight().MinWidthPercent(100).Children(func() {
				for _, herdrTab := range tabs {
					herdrTab := herdrTab
					panes := panesForTab(s.projection, herdrTab.ID)
					disp := s.resolveTabDisplay(herdrTab, panes, activity, t.Dark, false)
					selected := herdrTab.ID == activeTabID
					tab := titlebarTab{
						ID: herdrTab.ID, Label: disp.Label, Dir: disp.Dir, Mark: disp.Mark,
						Selected: selected, Panes: len(panes),
						Tone: disp.Tone, Detail: disp.Detail, HasState: disp.HasState, Service: disp.Service,
					}
					s.sidePanelTabChip(c, k, projectID, tab, herdrTab)
				}
				if projectID != "" {
					tail := ui.Row(c.Key("sp-tabbar-tail-drop")).Grow(1).MinWidth(12).FillHeight().AlignItems(ui.Center)
					tailOver := false
					if dragged, over := ui.DragOver[treeNodeDrag](tail); over && s.canDropPaneToNewTab(dragged, projectID) {
						tailOver = true
					}
					if dragged, dropped := ui.Drop[treeNodeDrag](tail); dropped && s.canDropPaneToNewTab(dragged, projectID) {
						s.splitPaneToNewTabAt(dragged.ID, projectID, -1, true)
					}
					tail.Children(func() {
						pillHost := ui.Row(c.Key("sp-new-tab-drop-host")).Height(24).AlignItems(ui.Center).Shrink(0)
						targetW := float32(0)
						if tailOver {
							targetW = 78
						}
						pillW := pillHost.Animate("w", targetW, dropGhostAnim)
						if pillW > 1 {
							pillHost.Children(func() {
								ui.Row(c.Key("sp-new-tab-drop-pill")).Width(pillW).Height(22).
									Padding(0, 6).Gap(3).Radius(Radius().Control).Clip().
									Justify(ui.Center).AlignItems(ui.Center).Background(t.Accent.Alpha(0.14)).
									Border(1.5, t.Accent).PassThrough().
									Children(func() {
										ui.Icon(c, iconPlus).FontSize(11).TextColor(t.Accent).PassThrough()
										ui.Text(c, "New Tab").FontSize(Typography().Caption).FontWeight(WeightSemibold).
											TextColor(t.Accent).SingleLine().PassThrough()
									})
							})
						}
						ui.Box(c).Grow(1).MinWidth(0).PassThrough()
					})
				}
			})
		})
		if project != nil {
			addBox := ui.Box(c.Key("sp-term-new")).Shrink(0)
			dropNew := false
			if dragged, over := ui.DragOver[treeNodeDrag](addBox); over && s.canDropPaneToNewTab(dragged, projectID) {
				dropNew = true
			}
			if dragged, dropped := ui.Drop[treeNodeDrag](addBox); dropped && s.canDropPaneToNewTab(dragged, projectID) {
				s.splitPaneToNewTabAt(dragged.ID, projectID, -1, true)
			}
			addBox.Children(func() {
				addBtn := gorexIconButton(c, k, iconPlus, "New Terminal", "New Terminal", false, gorexPaneBtn, gorexPaneGlyph)
				if dropNew {
					addBtn.Border(1.5, t.Accent).Background(t.Accent.Alpha(0.14))
				}
				if addBtn.Clicked() {
					s.createSidePanelTerminal(*project)
				}
			})
		}
	})
}

// sidePanelTabChip renders one draggable, reorderable, mergeable tab chip in
// the right panel's Terminal tab bar, matching titlebarTabChip's gestures
// while keeping selection scoped to the right panel.
func (s *Shell) sidePanelTabChip(c *ui.Context, k *gorexColors, projectID string, tab titlebarTab, herdrTab herdr.Tab) {
	t := c.Theme()
	self := treeNodeDrag{Instance: s.activeInstance, Kind: "tab", ParentID: projectID, ID: tab.ID}
	drag := s.treeDragFor(self)

	slot := ui.Row(c.Key("sp-tab-slot:" + tab.ID)).Shrink(0).AlignItems(ui.Center)
	var gapBefore, gapAfter float32
	var dragged treeNodeDrag
	insertBefore := s.tabDrop.id == "sp:"+tab.ID && s.tabDrop.before
	tabMerge := s.tabDrop.id == "sp:"+tab.ID && s.tabDrop.merge
	mergeOver := false
	if drag != nil {
		if value, over := ui.DragOver[treeNodeDrag](slot); over {
			switch value.Kind {
			case "tab":
				if drag.Accept(value) {
					dragged = value
					zone := s.tabZoneAt(slot, "sp:"+tab.ID, s.canMergeTabs(value, self))
					insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
					s.tabDrop = tabDropSide{id: "sp:" + tab.ID, before: insertBefore, merge: tabMerge}
					switch zone {
					case tabZoneMerge:
						mergeOver = true
					case tabZoneBefore:
						gapBefore = tabChipGap
					default:
						gapAfter = tabChipGap
					}
				}
			case "pane":
				canMerge := drag.Accept(value)
				canSplit := s.canDropPaneToNewTab(value, projectID)
				if canSplit {
					dragged = value
					zone := s.tabZoneAt(slot, "sp:"+tab.ID, canMerge)
					insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
					s.tabDrop = tabDropSide{id: "sp:" + tab.ID, before: insertBefore, merge: tabMerge}
					switch zone {
					case tabZoneMerge:
						mergeOver = true
						s.armSidePanelTabSpringLoad(tab.ID)
					case tabZoneBefore:
						gapBefore = tabChipGap
						if s.sidePanel.springTab == tab.ID {
							s.clearSidePanelTabSpringLoad()
						}
					default:
						gapAfter = tabChipGap
						if s.sidePanel.springTab == tab.ID {
							s.clearSidePanelTabSpringLoad()
						}
					}
				} else if canMerge {
					mergeOver = true
					s.armSidePanelTabSpringLoad(tab.ID)
				}
			}
		} else {
			if s.tabDrop.id == "sp:"+tab.ID {
				s.tabDrop = tabDropSide{}
			}
			if s.sidePanel.springTab == tab.ID {
				s.clearSidePanelTabSpringLoad()
			}
		}
	}

	slot.Children(func() {
		before := s.tabGapWithHeight(c, gapBefore, 24, "sp:"+tab.ID+":before", insertBefore && dragged.ID != "")
		if s.tabGapBefore == nil {
			s.tabGapBefore = map[string]float32{}
		}
		s.tabGapBefore["sp:"+tab.ID] = before.Bounds().W

		b := ui.ButtonBase(c.Key("sp-term-tab:"+tab.ID)).Height(24).
			Radius(Radius().Control).Padding(0, 6, 0, 7).Gap(4).
			AlignItems(ui.Center).Shrink(0).MaxWidth(170).Label(tab.Label)
		if s.tabRects == nil {
			s.tabRects = map[string]ui.Rect{}
		}
		s.tabRects["sp:"+tab.ID] = b.Bounds()
		gorexToggleFace(b, k, tab.Selected)
		if mergeOver {
			b.Border(1.5, t.Accent).Background(t.Accent.Alpha(0.14))
		}
		if drag != nil {
			b.Drag(drag.Value).Cursor(ui.CursorGrab)
			if b.Dragging() {
				b.Opacity(0.38).Cursor(ui.CursorGrabbing)
			}
			if value, dropped := ui.Drop[treeNodeDrag](slot); dropped {
				switch value.Kind {
				case "tab":
					if drag.Accept(value) {
						if s.tabDrop.id != "sp:"+tab.ID {
							zone := s.tabZoneAt(slot, "sp:"+tab.ID, s.canMergeTabs(value, self))
							insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
						}
						if tabMerge {
							s.mergeTabsWithSelection(value, self, false)
						} else {
							drag.Drop(value, insertBefore)
						}
						s.tabDrop = tabDropSide{}
					}
				case "pane":
					s.clearSidePanelTabSpringLoad()
					s.draggingPaneID = ""
					canMerge := drag.Accept(value)
					canSplit := s.canDropPaneToNewTab(value, projectID)
					if canSplit {
						if s.tabDrop.id != "sp:"+tab.ID {
							zone := s.tabZoneAt(slot, "sp:"+tab.ID, canMerge)
							insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
						}
						s.tabDrop = tabDropSide{}
						if tabMerge && canMerge {
							drag.Drop(value, false)
						} else {
							idx := tabInsertIndexForProject(s.projection, projectID, tab.ID, insertBefore)
							s.splitPaneToNewTabAt(value.ID, projectID, idx, true)
						}
					} else if canMerge {
						s.tabDrop = tabDropSide{}
						drag.Drop(value, false)
					}
				}
			}
		}
		ink := t.TextMuted
		if tab.Selected || b.Hovered() {
			ink = t.Text
		}
		b.Children(func() {
			if tab.Mark.svg != nil || tab.Mark.bmp != nil {
				ui.Box(c).Size(12, 12).Shrink(0).PassThrough().Children(func() {
					markView(c, tab.Mark, 12, ink)
				})
			}
			ui.Text(c, tab.Label).FontSize(Typography().BodySmall).TextColor(ink).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).PassThrough()
			if tab.Panes > 1 {
				ui.Text(c, itoa(tab.Panes)).Label(itoa(tab.Panes) + " panes").
					FontSize(Typography().Micro).TextColor(t.TextMuted).Shrink(0).PassThrough()
			}
			if tab.HasState {
				if tab.Service {
					statusIndicatorService(c, tab.Tone, tab.Detail)
				} else {
					statusIndicatorTone(c, tab.Tone, tab.Detail)
				}
			}
		})
		tippedCard(c, b, tabTipSpec(tab, s.workspaceLabel()))
		if b.Clicked() && !tab.Selected {
			s.selectSidePanelTerminalTab(tab.ID)
		}
		b.ContextMenu(func(m *ui.Menu) {
			s.tabMenuItems(m, herdrTab)
		})
		s.tabGapWithHeight(c, gapAfter, 24, "sp:"+tab.ID+":after", !insertBefore && dragged.ID != "")
	})
}

// sidePanelTerminalEmpty renders the quiet empty/creating state when a
// workspace has no non-Agent Terminal tabs open.
func (s *Shell) sidePanelTerminalEmpty(c *ui.Context, project *herdr.Project) {
	t := c.Theme()
	ui.Column(c).Grow(1).FillWidth().Center().Gap(Spacing().M).Padding(Spacing().L).Children(func() {
		if s.sidePanel.creatingTerm {
			ui.Spinner(c).Size(18, 18)
			ui.Text(c, "Opening Terminal…").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
			return
		}
		ui.Text(c, "No terminals open").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
		if project != nil {
			if regularButton(c, "New Terminal").Clicked() {
				s.createSidePanelTerminal(*project)
			}
		}
	})
}

// sidePanelTerminalInCenterNotice prevents double-attaching a tab that is
// already open in the center Terminal canvas, offering a one-click New Terminal.
func (s *Shell) sidePanelTerminalInCenterNotice(c *ui.Context, project *herdr.Project) {
	t := c.Theme()
	ui.Column(c).Grow(1).FillWidth().Center().Gap(Spacing().M).Padding(Spacing().L).Children(func() {
		ui.Text(c, "This terminal is open in the main view").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
		if project != nil {
			if regularButton(c, "New Terminal").Clicked() {
				s.createSidePanelTerminal(*project)
			}
		}
	})
}

// sidePanelPaneMinWidth lets right-panel terminal splits stay side-by-side at
// the default 400px right-panel width instead of collapsing into vertical
// stacks under the center canvas's 400px terminalPaneMinWidth floor.
const sidePanelPaneMinWidth float32 = 140

// sidePanelTerminalCanvas lays out the right panel's attached non-Agent
// terminal surface(s) with full pane-card parity: pane headers (logo, stacked
// count badge, drag-to-swap/4-edge split, Run command, ⋯ More menu)
// and draggable Herdr split dividers when multiple panes are visible.
func (s *Shell) sidePanelTerminalCanvas(c *ui.Context, k *gorexColors, activeTabID string) {
	surfaces := make([]*terminalSurface, 0, len(s.sidePanelTerminals))
	for _, surface := range s.sidePanelTerminals {
		if surface != nil && surface.term != nil {
			surfaces = append(surfaces, surface)
		}
	}
	if len(surfaces) == 0 {
		s.sidePanel.termFocused = false
		s.sidePanel.termCanvasBounds = ui.Rect{}
		ui.Column(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, "Connecting…").FontSize(Typography().BodySmall).TextColor(c.Theme().TextMuted)
		})
		return
	}

	canvas := ui.Box(c.Key("side-panel-term-canvas")).Grow(1).FillWidth().MinHeight(0)
	s.sidePanel.termFocused = canvas.FocusWithin()
	bounds := canvas.Bounds()
	s.sidePanel.termCanvasBounds = bounds
	inner := gorexInsetRect(ui.Rect{W: bounds.W, H: bounds.H}, gorexCardsPad)
	if inner.W <= 0 || inner.H <= 0 {
		canvas.Children(func() {
			s.sidePanelPaneCard(c, k, surfaces[0], activeTabID, len(surfaces))
		})
		return
	}

	frames := paneFramesWithMinWidth(surfaces, bounds.W, sidePanelPaneMinWidth)
	canvas.Children(func() {
		if len(frames) == 1 {
			ui.Box(c.Key("sp-term-frame:" + frames[0].surface.key)).Fill().Children(func() {
				s.sidePanelPaneCard(c, k, frames[0].surface, activeTabID, 1)
			})
			return
		}
		for _, pf := range frames {
			w := inner.W*pf.width/100 - 2*gorexFrameInset
			h := inner.H*pf.height/100 - 2*gorexFrameInset
			if w <= 0 || h <= 0 {
				continue
			}
			ui.Box(c.Key("sp-term-frame:" + pf.surface.key)).
				Transition(ui.ElementTransition{Position: true, Duration: motionHandOver}).
				Absolute().
				Left(inner.X + inner.W*pf.left/100 + gorexFrameInset).
				Top(inner.Y + inner.H*pf.top/100 + gorexFrameInset).
				Width(w).Height(h).
				Children(func() {
					s.sidePanelPaneCard(c, k, pf.surface, activeTabID, len(frames))
				})
		}
		if layout, ok := layoutForTab(s.projection, activeTabID); ok && !layout.Zoomed && len(surfaces) > 1 && len(layout.Splits) > 0 && !panesStackedWithMinWidth(surfaces, bounds.W, sidePanelPaneMinWidth) {
			s.renderSplitDividers(c, inner, layout, false, "sp-")
		}
	})
}

// sidePanelPaneCard renders one attached right-panel terminal pane with the
// same header controls, drag-to-swap/split drop preview, right-click menu,
// scroll-to-latest button and takeover banner as the center paneCard, while
// keeping pane focus scoped to the right panel.
func (s *Shell) sidePanelPaneCard(c *ui.Context, k *gorexColors, surface *terminalSurface, tabID string, surfaceCount int) {
	focused := surface.focused
	card := ui.Column(c.Key("sp-pane-card:" + surface.paneID)).Fill().MinWidth(0).MinHeight(0).Clip()
	if surfaceCount > 1 {
		card.Radius(Radius().Row)
		paneCardFaceOf(c.Theme().Dark, focused, s.settings.Terminal.Transparent).dress(card)
	}
	if s.draggingPaneID == surface.paneID {
		card.Opacity(0.45)
	}
	var dropAction paneCardDropAction
	var dropLabel string
	bounds := card.Bounds()
	if dragged, over := ui.DragOver[treeNodeDrag](card); over && s.canDropOnPaneCard(dragged, surface.paneID, tabID) {
		px, py, _ := card.PointerPosition()
		dropAction, dropLabel = resolvePaneCardDropAction(dragged, surface.paneID, tabID, px, py, bounds.W, bounds.H)
	}
	if dragged, dropped := ui.Drop[treeNodeDrag](card); dropped && s.canDropOnPaneCard(dragged, surface.paneID, tabID) {
		px, py, _ := card.PointerPosition()
		action, _ := resolvePaneCardDropAction(dragged, surface.paneID, tabID, px, py, bounds.W, bounds.H)
		s.draggingPaneID = ""
		s.handlePaneCardDrop(dragged, surface.paneID, tabID, action)
	}
	hovered := card.Hovered()

	card.Children(func() {
		s.sidePanelPaneHeader(c, k, surface, tabID, focused, hovered, surfaceCount)
		slot := ui.Box(c.Key("sp-term-slot:"+surface.paneID)).Grow(1).FillWidth().MinHeight(0).Padding(0, 5, 6, 5).Clip()
		slot.Children(func() {
			view := terminal.View(c, surface.term).Fill()
			if s.settings.Terminal.EffectiveRightClickAction() == "menu" && (surface.dragSelect || herdr.ParseRef(s.activeInstance).Core) {
				view.ContextMenu(func(m *ui.Menu) {
					if surface.paneID != s.sidePanel.termPaneID {
						s.selectSidePanelPane(surface.paneID)
					}
					s.terminalPaneMenu(c, m, surface)
				})
			}
			if s.sidePanel.focusTerminal && focused {
				view.AutoFocus()
				s.sidePanel.focusTerminal = false
			}
			if view.Focused() && surface.paneID != s.sidePanel.termPaneID {
				s.selectSidePanelPane(surface.paneID)
			}
			s.takenOverBanner(c, surface)
			if surface.scrollOffset > 0 && !surface.takenOver && !surface.disconnected {
				t := c.Theme()
				btn := tipped(c, ui.ButtonBase(c.Key("sp-scroll-latest:"+surface.paneID)).Absolute().Right(10).Bottom(10).
					Width(28).Height(28).Center().Radius(999).Background(t.Surface).
					Border(1, designTokens(t.Dark).BorderSubtle).FocusRing(false).TextColor(t.Text).Label("Jump to latest"), "Jump to latest")
				btn.Children(func() {
					ui.Icon(c, iconArrowDown).FontSize(14)
				})
				if btn.Clicked() {
					surface.scrollOffset = 0
					s.dispatchPaneScroll(surface.paneID, 0)
				}
			}
		})
		if bounds.W > 0 && bounds.H > 0 {
			targetAlpha := float32(0)
			tx, ty, tw, th := paneDropGhostRectFor(paneCardDropSwap, bounds.W, bounds.H, true)
			if dropAction != paneCardDropNone {
				targetAlpha = 1
				tx, ty, tw, th = paneDropGhostRectFor(dropAction, bounds.W, bounds.H, true)
			}
			ghost := ui.Box(c.Key("sp-drop-ghost:" + surface.paneID))
			alpha := ghost.Animate("alpha", targetAlpha, dropGhostAnim)
			gx := ghost.Animate("x", tx, dropGhostAnim)
			gy := ghost.Animate("y", ty, dropGhostAnim)
			gw := ghost.Animate("w", tw, dropGhostAnim)
			gh := ghost.Animate("h", th, dropGhostAnim)
			if alpha > 0.01 && gw > 0 && gh > 0 {
				t := c.Theme()
				ghost.Absolute().Left(gx).Top(gy).Width(gw).Height(gh).
					Radius(8).Background(t.Accent.Alpha(0.14*alpha)).
					Border(1.5, t.Accent.Alpha(0.72*alpha)).
					Center().PassThrough().Children(func() {
					if dropLabel != "" {
						ui.Row(c.Key("sp-drop-target")).Padding(5, 11).Radius(999).
							Background(t.Surface.Alpha(0.95*alpha)).
							Border(1, t.Accent.Alpha(0.55*alpha)).
							PassThrough().Children(func() {
							ui.Text(c, dropLabel).FontSize(Typography().BodySmall).FontWeight(WeightSemibold).
								TextColor(t.Accent.Alpha(alpha)).SingleLine().PassThrough()
						})
					}
				})
			}
		}
	})
}

// sidePanelPaneHeader renders the pane header inside the right panel's
// Terminal card: brand/stacked logo, draggable title + directory, Run command
// control, full ⋯ Pane menu (Split, Zoom, Clear, Pin, Rename, Move, Close),
// and hover × Close button.
func (s *Shell) sidePanelPaneHeader(c *ui.Context, k *gorexColors, surface *terminalSurface, tabID string, focused, hovered bool, surfaceCount int) {
	dark := c.Theme().Dark
	mark, title, detail := s.paneHeaderVisuals(surface, dark)
	if surfaceCount == 1 {
		detail = ""
	}
	isStacked, stackCount := s.paneStackInfo(surface.paneID)

	h := ui.Row(c.Key("sp-pane-head:"+surface.paneID)).Height(30).Shrink(0).
		Padding(0, 6, 0, 10).Gap(6).AlignItems(ui.Center).MinWidth(0)
	h.ContextMenu(func(m *ui.Menu) {
		if surface.paneID != s.sidePanel.termPaneID {
			s.selectSidePanelPane(surface.paneID)
		}
		s.terminalPaneMenu(c, m, surface)
	})
	if h.DoubleClicked() {
		s.selectSidePanelPane(surface.paneID)
		s.zoomPaneAction(surface.paneID)
	} else if h.Clicked() {
		s.selectSidePanelPane(surface.paneID)
	}
	h.Children(func() {
		s.paneLogoView(c, k, surface, mark, isStacked, stackCount)
		caption := ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).ClipX()
		if caption.DoubleClicked() {
			s.selectSidePanelPane(surface.paneID)
			s.zoomPaneAction(surface.paneID)
		} else if caption.Clicked() {
			s.selectSidePanelPane(surface.paneID)
		}
		if s.canDragPaneCardInTab(surface.paneID, tabID) {
			tipped(c, caption.Drag(treeNodeDrag{
				Instance: s.activeInstance,
				Kind:     "pane",
				ParentID: tabID,
				ID:       surface.paneID,
			}).Cursor(ui.CursorGrab), "Drag to move or swap pane")
			if caption.Dragging() {
				s.draggingPaneID = surface.paneID
				caption.Cursor(ui.CursorGrabbing)
			} else if s.draggingPaneID == surface.paneID {
				s.draggingPaneID = ""
			}
		}
		caption.Children(func() {
			ui.Text(c, title).FontSize(Typography().BodySmall).FontWeight(WeightSemibold).TextColor(k.text).
				SingleLine().Ellipsis("…").Shrink(0).MaxWidthPercent(80)
			if detail != "" {
				ui.Text(c, detail).FontSize(Typography().Caption).TextColor(k.textMuted).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
		})
		s.paneZoomStackPill(c, surface, true)
		show := focused || hovered
		ui.Row(c).Gap(1).AlignItems(ui.Center).Shrink(0).Children(func() {
			if show {
				s.paneRunCommandControl(c, k, surface)
			}
			more := gorexIconButton(c, k, iconActions, "Pane menu", "Pane menu", false, gorexPaneBtn, gorexPaneGlyph)
			if !show {
				more.Opacity(0.5)
			}
			if more.Clicked() && surface.paneID != s.sidePanel.termPaneID {
				s.selectSidePanelPane(surface.paneID)
			}
			more.Menu(func(m *ui.Menu) {
				if surface.paneID != s.sidePanel.termPaneID {
					s.selectSidePanelPane(surface.paneID)
				}
				s.terminalPaneMenu(c, m, surface)
			})
		})
	})
}
