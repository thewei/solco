package nativeui

/**
 * [INPUT]: 依赖 Herdr 权威 Workspace/Tab 顺序及 Pane layout、reorder.go 的受限拖动规则、markAgentReviewedForPane 聚焦取消 Review
 * [OUTPUT]: 提供侧栏 Workspace → Tab → Pane 交互树（项目行悬停 ⋯ = 右键同一份 projectMenuItems，2026-11-08）、排序与原生拖放入口，Pane 行聚焦时取消对应 Agent 的 Review 状态
 * [POS]: nativeui 的运行时导航树；状态标识不再干扰用户持久化的拖动顺序；单 Pane Tab 行的身份图取该 Pane 绑定 Agent 的品牌图（次选可识别程序品牌，其余 tab 字形，tabRowMark）；Agent working 的行（单 Pane Tab 行与 pane 行）行尾画 Agents 区卡片同款 Spinner（treeRowSpec.Working，Working 桶同语义）；pane 实测回 shell 提示符时死绑定不再上色（paneAgent 门控、liveAgentStatus 清空行 Status）；有活 Agent 的 pane 行与单 Pane Tab 行标签取 Agents 区同款标题（agentCardTitleForPane，会话标题优先）
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"fmt"
	"github.com/thewei/solco/internal/agent"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/app"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/solcogit"
)

func (s *Shell) projectItems(c *ui.Context) {
	dark := c.Theme().Dark
	if s.activeInstance == "" {
		ui.Text(c, "Choose a Workspace first").Padding(8, 10).TextColor(c.Theme().TextMuted)
		return
	}
	projects := orderedProjects(s.projection)
	activity := buildSidebarActivity(s.projection, s.serviceIndex, s.paneShellIdle)
	for _, project := range projects {
		project := project
		// On /assistants nothing is selected in the tree, so a click always selects
		// (and leaves the page) instead of toggling the row it would be on.
		selectedProject := project.ID == s.selectedProjectID && s.treeShowsSelection()
		tabs := tabsForProject(s.projection, project.ID)
		expandedProject := s.projectExpanded(project.ID)
		// The pane tally (2026-10-07, widened 2026-10-15 user request): the
		// project row shows how many panes run beneath it whether it is
		// folded or expanded, so the nesting depth never hides the load.
		projectPaneCount := 0
		projectPanes := make([]herdr.Pane, 0, 8)
		for _, tab := range tabs {
			tabPanes := panesForTab(s.projection, tab.ID)
			projectPaneCount += len(tabPanes)
			projectPanes = append(projectPanes, tabPanes...)
		}
		projectCount := projectPaneCount
		branch, _, _, dirtyFiles, _ := s.gitMetaForCWD(project.CWD)
		row := treeRow(c, treeRowSpec{
			Height:     s.sidebarRowHeight(),
			Key:        "project:" + project.ID,
			Depth:      0,
			Selected:   s.workspaceRowSelected(selectedProject),
			Expandable: len(tabs) > 0,
			Expanded:   expandedProject,
			Tile:       project.Label,
			Branch:     branch,
			Dirty:      dirtyFiles > 0,
			StatusSlot: true,
			Label:      project.Label,
			Status:     s.liveAgentStatus(project.AgentStatus, projectPanes),
			Activity:   activity[project.ID],
			Count:      projectCount,
			// The hover icon is the row's own menu (2026-11-08 U9/U10): the "⋯"
			// opens exactly what the right click does, so New Tab ▸ is one
			// level in; the Tab bar's "+" and ⌘T are unchanged.
			Action: &treeRowAction{Label: "Actions for " + project.Label, Glyph: iconActions, Menu: func(m *ui.Menu) { s.projectMenuItems(m, project) }},
			Drag:   s.treeDragFor(treeNodeDrag{s.activeInstance, "project", "", project.ID}),
		})
		if row.Clicked() {
			if selectedProject {
				s.setProjectExpanded(project.ID, !expandedProject)
			} else {
				// The selection lands as /workspace?project=… (one history
				// entry); no bare page push beside it.
				s.setProjectExpanded(project.ID, true)
				s.selectProject(project.ID)
			}
		}
		row.ContextMenu(func(m *ui.Menu) { s.projectMenuItems(m, project) })
		if !expandedProject || s.tabsInTitleBar() {
			// With the Tab bar in the title bar the tree lists Workspaces only.
			continue
		}
		s.renderProjectTabs(c, project, tabs, activity, dark, 1, nil)
	}
	if len(projects) == 0 && !s.loading {
		ui.Text(c, "No Workspaces in this Session").Padding(8, 10).TextColor(c.Theme().TextMuted)
	}
}

// tabMatchesPaneFilter reports whether tab has at least one pane matching
// paneFilter (or, when a fixture seeds no panes, has no live Agent bound to it).
func (s *Shell) tabMatchesPaneFilter(tab herdr.Tab, paneFilter func(herdr.Pane) bool) bool {
	if paneFilter == nil {
		return true
	}
	panes := panesForTab(s.projection, tab.ID)
	if len(panes) == 0 {
		for _, a := range s.projection.Agents {
			if a.TabID == tab.ID && !s.paneShellIdle[a.PaneID] {
				return false
			}
		}
		return true
	}
	for _, p := range panes {
		if paneFilter(p) {
			return true
		}
	}
	return false
}

// renderProjectTabs renders a project's Tabs and (when expanded and split)
// their child Panes starting at baseDepth (1 under a Workspace row, 0 inside
// the workspace-scoped Terminal section). When paneFilter is non-nil, only
// panes passing it (and Tabs owning at least one such pane) are shown.
func (s *Shell) renderProjectTabs(c *ui.Context, project herdr.Project, tabs []herdr.Tab, activity map[string]sidebarActivity, dark bool, baseDepth int, paneFilter func(herdr.Pane) bool) {
	var filteredTabs []herdr.Tab
	if paneFilter == nil {
		filteredTabs = tabs
	} else {
		filteredTabs = make([]herdr.Tab, 0, len(tabs))
		for _, tab := range tabs {
			if s.tabMatchesPaneFilter(tab, paneFilter) {
				filteredTabs = append(filteredTabs, tab)
			}
		}
	}
	for tabIndex, tab := range filteredTabs {
		tab := tab
		lastTab := tabIndex == len(filteredTabs)-1
		selectedTab := tab.ID == s.selectedTabID && s.treeShowsSelection()
		allPanes := panesForTab(s.projection, tab.ID)
		sortPanesByLayout(s.projection, tab.ID, allPanes)
		panes := allPanes
		if paneFilter != nil && len(allPanes) > 0 {
			panes = make([]herdr.Pane, 0, len(allPanes))
			for _, p := range allPanes {
				if paneFilter(p) {
					panes = append(panes, p)
				}
			}
		}
		expandedTab := s.tabExpanded(tab.ID)
		// A folded tab shows its pane tally; an expanded one (and a
		// single-pane leaf) shows none.
		tabCount := 0
		if !expandedTab {
			tabCount = len(panes)
		}
		disp := s.resolveTabDisplay(tab, panes, activity, dark, false)
		tabAct := activity[tab.ID]
		if disp.FromBusy {
			tabAct = sidebarActivity{On: true, Tone: disp.Tone, Detail: disp.Detail, Service: disp.Service}
		}
		singleFilteredPane := paneFilter != nil && len(panes) == 1 && len(allPanes) > 1
		rowSelected := s.treeShowsSelection() && selectedTab && tab.PaneCount <= 1
		rowLabel := disp.Label
		if singleFilteredPane {
			rowSelected = s.treeShowsSelection() && panes[0].ID == s.selectedPaneID
			if runName, _, _ := s.paneRunningLabel(panes[0]); runName == "" && !isDefaultPaneLabel(panes[0]) && !isKnownAgentProviderLabel(panes[0].Label) {
				rowLabel = panes[0].Label
			}
		}
		tabDrag := s.treeDragFor(treeNodeDrag{s.activeInstance, "tab", project.ID, tab.ID})
		tabDrag.AcceptPaneSplit = func(source treeNodeDrag) bool {
			return s.canDropPaneToNewTab(source, project.ID)
		}
		tabDrag.DropPaneSplit = func(source treeNodeDrag, before bool) {
			idx := tabInsertIndexForProject(s.projection, project.ID, tab.ID, before)
			s.splitPaneToNewTabAt(source.ID, project.ID, idx, false)
		}
		row := treeRow(c, treeRowSpec{
			Height:     s.sidebarRowHeight(),
			Key:        "tab:" + tab.ID,
			Depth:      baseDepth,
			Last:       lastTab,
			Selected:   rowSelected,
			Expandable: len(panes) > 1,
			Expanded:   expandedTab,
			Mark:       disp.Mark,
			Label:      rowLabel,
			Status:     s.liveAgentStatus(tab.AgentStatus, panes),
			StatusSlot: true,
			Activity:   tabAct,
			Count:      tabCount,
			Drag:       tabDrag,
		})
		if row.Clicked() {
			if singleFilteredPane {
				s.selectPane(panes[0].ID)
			} else if selectedTab && len(panes) > 1 {
				s.setTabExpanded(tab.ID, !expandedTab)
			} else if !selectedTab {
				s.setTabExpanded(tab.ID, true)
				s.selectTab(tab.ID)
			}
		}
		row.ContextMenu(func(m *ui.Menu) {
			if singleFilteredPane {
				s.paneOverflowItems(m, panes[0].ID, disp.Label)
				return
			}
			s.tabMenuItems(m, tab)
		})
		if !expandedTab || len(panes) <= 1 {
			continue
		}

		for paneIndex, pane := range panes {
			pane := pane
			label := fallbackText(pane.Label, "Pane")
			// A pane with a live Agent introduces itself by the same
			// title the Agents section carries (session title first).
			if title, ok := s.agentCardTitleForPane(pane.ID); ok {
				label = title
			}
			mark, isAgent := s.agentMarkForPane(pane.ID, dark)
			if !isAgent {
				if isKnownAgentProviderLabel(pane.Label) {
					label = fallbackText(dirSuffixForCWD(pane.CWD), "Terminal")
				}
				// A Pane running a recognizable program shows that
				// program's brand (2026-10-06 A11); the rest keep the
				// terminal glyph.
				if brand, ok := s.procMarkForPaneWithTheme(pane.ID, dark); ok {
					mark = brand
				}
			}
			dot := agent.OpUnknown
			if isAgent {
				if a := s.paneAgent(pane.ID); a != nil {
					dot = agent.ParseOperationalState(a.Status)
				}
			}
			paneStatus := pane.AgentStatus
			if s.paneShellIdle[pane.ID] {
				// Measured at its shell prompt: Herdr's status belongs
				// to a dead binding, not to anything running here.
				paneStatus = ""
			}
			paneAct := activity[pane.ID]
			if !isAgent {
				if runName, runDetail, isBusy := s.paneRunningLabel(pane); runName != "" {
					label = withDirSuffix(pane.CWD, runName)
					if isBusy && !paneAct.On && runDetail != "" {
						paneAct = sidebarActivity{On: true, Tone: ToneWorking, Detail: runDetail}
					}
				}
			}
			var ancestors []bool
			if baseDepth > 0 {
				ancestors = []bool{!lastTab}
			}
			row := treeRow(c, treeRowSpec{
				Height:            s.sidebarRowHeight(),
				Key:               "pane:" + pane.ID,
				Depth:             baseDepth + 1,
				AncestorContinues: ancestors,
				Last:              paneIndex == len(panes)-1,
				Selected:          s.treeShowsSelection() && pane.ID == s.selectedPaneID,
				Mark:              mark,
				Dot:               dot,
				StatusSlot:        true,
				Label:             label,
				Status:            paneStatus,
				Activity:          paneAct,
				Drag:              s.treeDragFor(treeNodeDrag{s.activeInstance, "pane", tab.ID, pane.ID}),
			})
			if row.Clicked() {
				s.selectPane(pane.ID)
			}
			if row.Focused() {
				s.markAgentReviewedForPane(pane.ID)
			}
			row.ContextMenu(func(m *ui.Menu) { s.paneOverflowItems(m, pane.ID, label) })
		}
	}
	// Trailing drop slot for the sidebar tab list: when dragging a pane from a
	// multi-pane tab, dropping here splits it out as a new tab at the end.
	s.sidebarTabsTailDropZone(c, project.ID, baseDepth)
}

func (s *Shell) sidebarTabsTailDropZone(c *ui.Context, projectID string, baseDepth int) {
	if projectID == "" {
		return
	}
	draggingMulti := false
	if s.draggingPaneID != "" {
		if p := paneByID(s.projection, s.draggingPaneID); p != nil {
			draggingMulti = s.canDropPaneToNewTab(treeNodeDrag{
				Instance: s.activeInstance,
				Kind:     "pane",
				ParentID: p.TabID,
				ID:       p.ID,
			}, projectID)
		}
	}
	t := c.Theme()
	zone := ui.Row(c.Key(fmt.Sprintf("sidebar-tabs-tail-drop:%d:%s", baseDepth, projectID))).FillWidth().
		Padding(0, treeRowPad, 0, treeRowPad+float32(baseDepth)*14).
		AlignItems(ui.Center).Gap(Spacing().XS).Radius(6).Clip()
	paneOver := false
	if dragged, over := ui.DragOver[treeNodeDrag](zone); over && s.canDropPaneToNewTab(dragged, projectID) {
		paneOver = true
	}
	if dragged, dropped := ui.Drop[treeNodeDrag](zone); dropped && s.canDropPaneToNewTab(dragged, projectID) {
		s.splitPaneToNewTabAt(dragged.ID, projectID, -1, false)
	}
	targetH := float32(0)
	if draggingMulti || paneOver {
		targetH = 26
	}
	h := zone.Animate("h", targetH, dropGhostAnim)
	zone.Height(h)
	if h <= 2 {
		return
	}
	if paneOver {
		zone.Background(t.Accent.Alpha(0.16)).Border(1.5, t.Accent)
	} else {
		zone.Background(t.Accent.Alpha(0.06)).Border(1, t.Accent.Alpha(0.30))
	}
	zone.Children(func() {
		ui.Icon(c, iconPlus).Size(12, 12).TextColor(t.Accent).Shrink(0).PassThrough()
		ui.Text(c, "Drop to New Tab").FontSize(Typography().Caption).FontWeight(WeightSemibold).
			TextColor(t.Accent).SingleLine().PassThrough()
	})
}

// tabRowMark picks a single-pane Tab row's leading mark (2026-10-06 A5):
// a Tab presenting one Pane wears that Pane's identity — the bound
// Agent's brand first (2026-10-30: matching the breadcrumb switcher and
// the pane rows; a single-pane Tab renders no pane row, so the Tab row is
// where the Agent's icon shows), then a recognized program's brand for a
// long-lived service. Multi-pane Tabs and unrecognized shells keep the
// plain tab glyph; the icon-corner dot carries the running state.
func (s *Shell) tabRowMark(panes []herdr.Pane, dark bool) visualMark {
	if len(panes) == 1 {
		if mark, isAgent := s.agentMarkForPane(panes[0].ID, dark); isAgent {
			return mark
		}
		if brand, ok := s.procMarkForPaneWithTheme(panes[0].ID, dark); ok {
			return brand
		}
	}
	return visualMark{svg: iconTab}
}

// liveAgentStatus returns Herdr's rolled-up status only while some pane
// beneath it may still carry a live agent: when every pane is measured at
// its bare shell prompt (paneShellIdle), the rollup is a dead binding's
// leftover and the row must not paint it. Unmeasured panes keep Herdr's
// status.
func (s *Shell) liveAgentStatus(status string, panes []herdr.Pane) string {
	for _, pane := range panes {
		if !s.paneShellIdle[pane.ID] {
			return status
		}
	}
	return ""
}

// workspaceRowSelected tells whether the selected Workspace's own row carries
// the selection: when no Tab is selected, and always in the Tab bar mode,
// where the tree lists no Tab rows for the selection to land on.
func (s *Shell) workspaceRowSelected(isSelectedProject bool) bool {
	return s.treeShowsSelection() && isSelectedProject && (s.selectedTabID == "" || s.tabsInTitleBar())
}

// treeShowsSelection is whether the Workspace tree lights its selected rows:
// not on a page that shares the tree but is not a Workspace (treeHostedPage).
func (s *Shell) treeShowsSelection() bool { return !treeHostedPage(s.router.Path()) }

// treeHostedPage reports whether path is a page that shares the sidebar's
// Workspace tree without being a Workspace: Assistants (2026-11-04), Feedback
// and Automations (2026-11-09 user report: a Workspace click on Feedback did
// nothing and Back was the only way out). Nothing is lit in the tree there,
// and a row click selects and leaves the page.
func treeHostedPage(path string) bool {
	return path == routeAssistants || path == routeFeedback || path == routeAutomations
}

// newProjectTab opens a Terminal Tab in project: the "+" menu's Terminal item,
// ⌘T when Terminal was last used, the project row's hover "+", and its context
// menu's New Tab share it. It holds the Terminal surface from the click so
// opening a shell never flashes an Agent or Chat waiting screen.
func (s *Shell) newProjectTab(project herdr.Project) {
	if s.activeInstance == "" || s.loading {
		return
	}
	if s.runtime == nil {
		s.pendingLaunch = nil
		s.pendingAgentOpen = nil
		s.surface.resetToTerminal(s.workspaceContext())
		return
	}
	requestID := fmt.Sprintf("tab-terminal-%d", time.Now().UnixNano())
	s.beginLaunch(project.ID, app.SessionKind{ID: app.TerminalKind, Label: "Terminal"}, requestID)
	generation := s.generation.Add(1)
	s.loading = true
	s.errText = ""
	instance := s.activeInstance
	s.dispatch(func() {
		projection, err := s.runtime.CreateTab(instance, project.ID, project.CWD)
		s.applyOnWindow(func() {
			if generation != s.generation.Load() {
				return
			}
			s.loading = false
			if err != nil {
				s.failLaunch("Terminal", err)
				s.errText = err.Error()
				s.status = "Could not open Terminal"
				return
			}
			if s.activeInstance != instance {
				s.finishLaunch()
				return
			}
			s.offline = false
			s.status = ""
			s.finishLaunch()
			s.applyMutationResult(projection, true)
		})
	})
}

// projectMenuItems is the shared New Tab / Rename / Open in Solco Git / Close
// builder behind the project row's right-click menu and its hover "⋯".
func (s *Shell) projectMenuItems(m *ui.Menu, project herdr.Project) {
	m.Submenu("New Tab", func(sub *ui.Menu) { s.newTabMenu(sub, project) })
	if m.Item("Rename Project…").Chosen() {
		s.openTextDialog("rename-project", project.ID, "Rename Project", "Name", project.Label)
	}
	m.Separator()
	// The row's own project, not the selected one; drawn once Solco Git is found.
	if s.solcoGitReady() {
		if m.Item("Open in Solco Git").Disabled(project.CWD == "").Chosen() {
			s.openInSolcoGit(project.CWD, solcogit.Changes, "")
		}
		m.Separator()
	}
	if m.Item("Close Project…").Chosen() {
		s.openConfirm("close-project", project.ID, "Close Project?", "This closes the Herdr runtime workspace and its Tabs/Panes.")
	}
}

// tabMenuItems is the shared Rename / Close Tab builder.
func (s *Shell) tabMenuItems(m *ui.Menu, tab herdr.Tab) {
	if m.Item("Rename Tab…").Chosen() {
		s.openTextDialog("rename-tab", tab.ID, "Rename Tab", "Name", tab.Label)
	}
	m.Separator()
	if m.Item("Close Tab…").Chosen() {
		s.closeTabAction(tab.ID)
	}
}

func tabsForProject(projection herdr.Projection, projectID string) []herdr.Tab {
	result := make([]herdr.Tab, 0, 4)
	for _, tab := range projection.Tabs {
		if tab.ProjectID == projectID {
			result = append(result, tab)
		}
	}
	// Herdr's snapshot lists a workspace's Tabs in their real order; Tab.Number
	// is a stable creation number that tab.move never renumbers, so sorting by
	// it would undo every reorder.
	return result
}

func panesForTab(projection herdr.Projection, tabID string) []herdr.Pane {
	result := make([]herdr.Pane, 0, 4)
	for _, pane := range projection.Panes {
		if pane.TabID == tabID {
			result = append(result, pane)
		}
	}
	return result
}
