package nativeui

/**
 * [INPUT]: 依赖 mygo/ui 的 ButtonBase/Popover/Scroll/ContextMenu/Menu/Drag/Drop、controls.go 的 searchField、tooltip.go 的 tipped、breadcrumb_switcher 的 crumbItemRow/switcherListMaxHeight、reorder.go 的 orderedProjects/dropInsertionIndex、sidebar_services 的 serviceRowModels、sidebar_sections 的 createWorkspaceFromFolder/createWorkspaceAt、dialogs.go 的 openTextDialog/openConfirm
 * [OUTPUT]: 对外提供 sidebarWorkspaceCounts、sidebarWorkspaceOption、extractHistoryWorkspaceOptions、Shell.sidebarWorkspaceOptions/sidebarWorkspaceTotalCounts/sidebarWorkspaceRoot/sidebarWorkspaceLabel/setSidebarWorkspace/matchesSidebarWorkspace、Shell.sidebarWorkspaceTrigger/sidebarWorkspacePanel（顶部全局工作区选择器：所有工作区 + 当前 Session 活跃工作区含 Agent/Terminal/Service 计数与悬停 ⋯/右键菜单的 Rename/Move Up/Move Down/Close 二次确认与拖拽换位 + 仅在历史 Agent 会话中出现的灰色工作区，点击自动创建工作区并进入）
 * [POS]: Workspace 侧栏顶行工作区选择器呈现与交互层；工作区权威顺序与生命周期仍在 Herdr，历史会话工作区来自只读 history catalog
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/settings"
)

// workspacePanelWidth is the selector popover's minimum width, matching
// devicePanelWidth so names, activity counts, and hover actions sit cleanly
// on one line without crowding.
const workspacePanelWidth float32 = 300

// workspaceRowHeight matches sessionRowHeight for consistent popover row rhythm.
const workspaceRowHeight float32 = 28

// workspaceRowDrag is the typed drag payload for reordering open workspaces
// inside the workspace selector popover.
type workspaceRowDrag struct{ ProjectID string }

// sidebarWorkspaceCounts summarizes live activity inside one open Workspace
// (or aggregated across all open Workspaces for "All Workspaces").
type sidebarWorkspaceCounts struct {
	Agents    int
	Terminals int
	Services  int
}

func (c sidebarWorkspaceCounts) total() int {
	return c.Agents + c.Terminals + c.Services
}

// sidebarWorkspaceOption is one selectable item in the global sidebar
// workspace selector above the Agents section.
type sidebarWorkspaceOption struct {
	Key          string
	Label        string
	ProjectID    string // non-empty for open Herdr Workspaces
	CWD          string // normalized folder path when known
	Live         bool   // true when the workspace exists in s.projection.Projects
	ActiveCount  int    // live Agent count
	Counts       sidebarWorkspaceCounts
	SessionCount int // historical Agent session count for history-only entries
	Latest       time.Time
}

// cleanWorkspaceFilter normalizes a stored workspace filter path.
func cleanWorkspaceFilter(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "project:") {
		return v
	}
	return filepath.Clean(v)
}

// extractHistoryWorkspaceOptions deduplicates project paths from history
// summaries so the workspace selector can discover projects that have Agent
// sessions even when not currently open in this Herdr Session.
func extractHistoryWorkspaceOptions(rows []history.SessionSummary) []sidebarWorkspaceOption {
	byKey := map[string]*sidebarWorkspaceOption{}
	var order []string
	for _, summary := range rows {
		meta := summary.Meta
		if meta.Archived {
			continue
		}
		key := cleanWorkspaceFilter(meta.ProjectPath)
		if key == "" {
			continue
		}
		var at time.Time
		if meta.UpdatedAt > 0 {
			at = time.UnixMilli(meta.UpdatedAt)
		}
		opt, ok := byKey[key]
		if !ok {
			label := strings.TrimSpace(meta.ProjectName)
			if label == "" {
				label = shortDir(key)
			}
			opt = &sidebarWorkspaceOption{
				Key:          key,
				Label:        label,
				CWD:          key,
				Live:         false,
				SessionCount: 1,
				Latest:       at,
			}
			byKey[key] = opt
			order = append(order, key)
		} else {
			opt.SessionCount++
			if at.After(opt.Latest) {
				opt.Latest = at
			}
		}
	}
	out := make([]sidebarWorkspaceOption, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	return out
}

// sidebarWorkspaceOptions returns open Herdr Workspaces in their authoritative
// Herdr order (with live Agent / Terminal / Service counts), followed by
// history-only project paths discovered from Agent sessions that are not yet
// open in the current Session (sorted by most recent activity).
func (s *Shell) sidebarWorkspaceOptions() []sidebarWorkspaceOption {
	agentsByProject := map[string]int{}
	latestByProject := map[string]time.Time{}
	for _, card := range s.workbenchCards() {
		agentsByProject[card.ProjectID]++
		if card.LastActive.After(latestByProject[card.ProjectID]) {
			latestByProject[card.ProjectID] = card.LastActive
		}
	}

	terminalsByProject := map[string]int{}
	for _, pane := range s.projection.Panes {
		if s.paneAgent(pane.ID) == nil {
			terminalsByProject[pane.ProjectID]++
		}
	}

	servicesByProject := map[string]int{}
	for _, row := range s.serviceRowModels() {
		if row.ProjectID != "" {
			servicesByProject[row.ProjectID]++
		}
	}

	projects := orderedProjects(s.projection)
	live := make([]sidebarWorkspaceOption, 0, len(projects))
	liveCWDs := make(map[string]bool, len(projects))
	usedKeys := make(map[string]bool, len(projects))
	for _, prj := range projects {
		cwd := cleanWorkspaceFilter(prj.CWD)
		key := cwd
		if key == "" || usedKeys[key] {
			key = "project:" + prj.ID
		}
		usedKeys[key] = true
		if cwd != "" {
			liveCWDs[cwd] = true
		}
		label := strings.TrimSpace(prj.Label)
		if label == "" {
			label = shortDir(prj.CWD)
		}
		counts := sidebarWorkspaceCounts{
			Agents:    agentsByProject[prj.ID],
			Terminals: terminalsByProject[prj.ID],
			Services:  servicesByProject[prj.ID],
		}
		live = append(live, sidebarWorkspaceOption{
			Key:         key,
			Label:       label,
			ProjectID:   prj.ID,
			CWD:         cwd,
			Live:        true,
			ActiveCount: counts.Agents,
			Counts:      counts,
			Latest:      latestByProject[prj.ID],
		})
	}

	histByKey := map[string]*sidebarWorkspaceOption{}
	var histOrder []string
	addHistory := func(key, label string, sessions int, latest time.Time) {
		key = cleanWorkspaceFilter(key)
		if key == "" || strings.HasPrefix(key, "project:") || liveCWDs[key] {
			return
		}
		opt, ok := histByKey[key]
		if !ok {
			if label == "" {
				label = shortDir(key)
			}
			opt = &sidebarWorkspaceOption{
				Key:          key,
				Label:        label,
				CWD:          key,
				Live:         false,
				SessionCount: sessions,
				Latest:       latest,
			}
			histByKey[key] = opt
			histOrder = append(histOrder, key)
			return
		}
		if opt.Label == "" && label != "" {
			opt.Label = label
		}
		if sessions > opt.SessionCount {
			opt.SessionCount = sessions
		}
		if latest.After(opt.Latest) {
			opt.Latest = latest
		}
	}
	for _, opt := range s.sidebarHistoryWorkspaces {
		addHistory(opt.Key, opt.Label, opt.SessionCount, opt.Latest)
	}
	// Include any sessions loaded in the current page that weren't in the
	// cached scan (for example in tests or before the full scan completes).
	pageCounts := map[string]int{}
	for _, summary := range s.sidebarHistory {
		if summary.Meta.Archived {
			continue
		}
		if k := cleanWorkspaceFilter(summary.Meta.ProjectPath); k != "" {
			pageCounts[k]++
		}
	}
	for _, summary := range s.sidebarHistory {
		meta := summary.Meta
		if meta.Archived || strings.TrimSpace(meta.ProjectPath) == "" {
			continue
		}
		var at time.Time
		if meta.UpdatedAt > 0 {
			at = time.UnixMilli(meta.UpdatedAt)
		}
		k := cleanWorkspaceFilter(meta.ProjectPath)
		addHistory(k, strings.TrimSpace(meta.ProjectName), pageCounts[k], at)
	}

	hist := make([]sidebarWorkspaceOption, 0, len(histOrder))
	for _, key := range histOrder {
		hist = append(hist, *histByKey[key])
	}
	slices.SortStableFunc(hist, func(a, b sidebarWorkspaceOption) int {
		if !a.Latest.Equal(b.Latest) {
			if a.Latest.After(b.Latest) {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})

	return append(live, hist...)
}

// sidebarWorkspaceTotalCounts aggregates Agent, Terminal, and Service counts
// across all open workspaces.
func sidebarWorkspaceTotalCounts(opts []sidebarWorkspaceOption) sidebarWorkspaceCounts {
	var total sidebarWorkspaceCounts
	for _, opt := range opts {
		if !opt.Live {
			continue
		}
		total.Agents += opt.Counts.Agents
		total.Terminals += opt.Counts.Terminals
		total.Services += opt.Counts.Services
	}
	return total
}

// sidebarWorkspaceRoot returns the local folder path corresponding to the
// global sidebar workspace filter, or "" when All Workspaces is selected.
func (s *Shell) sidebarWorkspaceRoot() string {
	if s.sidebarWorkspace == "" {
		return ""
	}
	if strings.HasPrefix(s.sidebarWorkspace, "project:") {
		id := strings.TrimPrefix(s.sidebarWorkspace, "project:")
		for _, prj := range s.projection.Projects {
			if prj.ID == id {
				return cleanWorkspaceFilter(prj.CWD)
			}
		}
		return ""
	}
	return s.sidebarWorkspace
}

// sidebarWorkspaceLabel returns the display name for the current global
// workspace selector.
func (s *Shell) sidebarWorkspaceLabel() string {
	if s.sidebarWorkspace == "" {
		return "All Workspaces"
	}
	for _, opt := range s.sidebarWorkspaceOptions() {
		if opt.Key == s.sidebarWorkspace {
			return opt.Label
		}
	}
	if strings.HasPrefix(s.sidebarWorkspace, "project:") {
		id := strings.TrimPrefix(s.sidebarWorkspace, "project:")
		for _, prj := range s.projection.Projects {
			if prj.ID == id && prj.Label != "" {
				return prj.Label
			}
		}
		return id
	}
	return shortDir(s.sidebarWorkspace)
}

// setSidebarWorkspace updates the global sidebar workspace filter, reloads
// scoped sidebar history, and persists the choice.
func (s *Shell) setSidebarWorkspace(key string) {
	next := cleanWorkspaceFilter(key)
	changed := next != s.sidebarWorkspace
	if changed {
		s.sidebarWorkspace = next
		s.sidebarHistoryLimit = sidebarHistoryInitialLimit
		s.sidebarHistoryLoaded = false
		if s.hist.service != nil {
			s.requestSidebarHistory()
		}
		if s.settingsService != nil {
			s.applySettings(func(v *settings.Settings) error {
				v.Session.SidebarWorkspace = next
				return nil
			})
		}
	}
}

// matchesSidebarWorkspace reports whether an item belonging to projectID /
// dirPath passes the global sidebar workspace selector.
func (s *Shell) matchesSidebarWorkspace(projectID, dirPath string) bool {
	filter := s.sidebarWorkspace
	if filter == "" {
		return true
	}
	if strings.HasPrefix(filter, "project:") {
		return projectID != "" && projectID == strings.TrimPrefix(filter, "project:")
	}
	if projectID != "" {
		for _, prj := range s.projection.Projects {
			if prj.ID == projectID {
				if cwd := cleanWorkspaceFilter(prj.CWD); cwd != "" && (cwd == filter || dirContains(filter, cwd)) {
					return true
				}
				break
			}
		}
	}
	if dirPath != "" {
		cleanDir := cleanWorkspaceFilter(dirPath)
		if cleanDir == filter || dirContains(filter, cleanDir) {
			return true
		}
	}
	return false
}

// openHistoryWorkspace selects a history-only project path in the sidebar and
// automatically creates a new Herdr Workspace for it when a local Session is
// active so the user lands directly in a live workspace panel.
func (s *Shell) openHistoryWorkspace(cwd string) {
	clean := cleanWorkspaceFilter(cwd)
	if clean == "" {
		return
	}
	s.setSidebarWorkspace(clean)
	if s.activeInstance == "" || s.activeIsRemote() {
		return
	}
	for _, prj := range s.projection.Projects {
		if cleanWorkspaceFilter(prj.CWD) == clean {
			return
		}
	}
	s.createWorkspaceAt(clean)
}

// moveWorkspaceProject nudges an open Herdr Workspace one slot up (delta < 0)
// or down (delta > 0) using Herdr's insert_index semantics via dropInsertionIndex.
func (s *Shell) moveWorkspaceProject(projectID string, delta int) {
	if s.loading || s.activeInstance == "" || delta == 0 {
		return
	}
	projects := orderedProjects(s.projection)
	ids := make([]string, len(projects))
	pos := -1
	for i, prj := range projects {
		ids[i] = prj.ID
		if prj.ID == projectID {
			pos = i
		}
	}
	if pos < 0 {
		return
	}
	target := pos + delta
	if target < 0 || target >= len(ids) {
		return
	}
	s.placeWorkspaceProject(projectID, ids[target], delta < 0)
}

// placeWorkspaceProject moves sourceID before or after targetID in the active
// Herdr session, honoring the same dropInsertionIndex contract as project_tree.
func (s *Shell) placeWorkspaceProject(sourceID, targetID string, before bool) {
	if s.loading || s.activeInstance == "" || sourceID == "" || targetID == "" || sourceID == targetID {
		return
	}
	projects := orderedProjects(s.projection)
	ids := make([]string, len(projects))
	for i, prj := range projects {
		ids[i] = prj.ID
	}
	index, ok := dropInsertionIndex(ids, sourceID, targetID, before)
	if !ok {
		return
	}
	instance := s.activeInstance
	if s.onReorder != nil {
		s.onReorder(
			treeNodeDrag{Instance: instance, Kind: "project", ID: sourceID},
			treeNodeDrag{Instance: instance, Kind: "project", ID: targetID},
			before,
		)
	}
	if s.runtime == nil {
		return
	}
	s.mutate(func() (herdr.Projection, error) {
		return s.runtime.MoveProject(instance, sourceID, uint(index))
	})
}

// sidebarWorkspaceTrigger renders the global workspace selector button in the
// sidebar's top row (taking the search bar's slot while Search becomes a
// compact icon button beside it). Clicking opens a searchable popover.
func (s *Shell) sidebarWorkspaceTrigger(c *ui.Context) {
	t := c.Theme()
	tokens := s.tokens(t.Dark)
	typ := Typography()
	sp := Spacing()
	filtered := s.sidebarWorkspace != ""
	label := s.sidebarWorkspaceLabel()
	border := tokens.BorderSubtle
	iconCol := t.TextMuted
	textCol := t.TextMuted
	if filtered {
		border = t.Accent.Alpha(0.45)
		iconCol = t.Accent
		textCol = t.Text
	}
	btn := ui.ButtonBase(c.Key("sidebar-workspace-selector")).Grow(1).MinWidth(0).Height(gorexIconBtn).
		PaddingX(sp.M).Gap(sp.S).Radius(Radius().Control).Border(1, border).
		AlignItems(ui.Center).FocusRing(false).Label("Filter Workspace")
	switch {
	case s.workspaceSelectorOpen:
		btn.Background(tokens.SidebarSelect)
	case btn.Hovered():
		btn.Background(tokens.SidebarHover)
	}
	btn.Transition(rowFade)
	btn.Children(func() {
		ui.Icon(c, iconFolder).Size(13, 13).TextColor(iconCol).Shrink(0)
		ui.Text(c, label).FontSize(typ.BodySmall).FontWeight(WeightMedium).TextColor(textCol).
			Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
		ui.Icon(c, iconChevronDown).Size(10, 10).TextColor(t.TextMuted).Shrink(0)
	})
	wasOpen := s.workspaceSelectorOpen
	toggleMenu(&s.workspaceSelectorOpen, btn)
	if s.workspaceSelectorOpen && !wasOpen {
		s.workspaceSelectorFilter = ""
	}
	if s.workspaceSelectorOpen {
		s.ensureSidebarHistory()
		ui.Popover(c, btn, &s.workspaceSelectorOpen, func() { s.sidebarWorkspacePanel(c, btn.Bounds().W) })
	}
}

// sidebarWorkspacePanel is the searchable popover for the global sidebar
// workspace selector: filter input at top, All Workspaces + open workspaces
// (with live Agent/Terminal/Service counts, reorder, rename, and confirmed
// close) in the middle, muted history-only Agent workspaces below, and New
// Workspace from Folder at the foot.
func (s *Shell) sidebarWorkspacePanel(c *ui.Context, triggerWidth float32) {
	t := c.Theme()
	sp := Spacing()
	opts := s.sidebarWorkspaceOptions()
	totals := sidebarWorkspaceTotalCounts(opts)
	showAll := filterMatches(s.workspaceSelectorFilter, "All Workspaces")
	var liveMatches, histMatches []sidebarWorkspaceOption
	for _, opt := range opts {
		if !filterMatches(s.workspaceSelectorFilter, opt.Label) && !filterMatches(s.workspaceSelectorFilter, opt.Key) {
			continue
		}
		if opt.Live {
			liveMatches = append(liveMatches, opt)
		} else {
			histMatches = append(histMatches, opt)
		}
	}
	chooseLive := func(key string) {
		s.setSidebarWorkspace(key)
		s.workspaceSelectorOpen = false
		s.workspaceSelectorFilter = ""
	}
	chooseHistory := func(cwd string) {
		s.workspaceSelectorOpen = false
		s.workspaceSelectorFilter = ""
		s.openHistoryWorkspace(cwd)
	}
	canReorder := s.workspaceSelectorFilter == "" && len(liveMatches) > 1 && !s.loading && s.activeInstance != ""
	width := max(workspacePanelWidth, triggerWidth-2*(t.Space(1)+1))
	ui.Column(c).Width(width).Padding(sp.S).Gap(sp.XS).Children(func() {
		field := searchField(c, &s.workspaceSelectorFilter).FillWidth().AutoFocus().Label("Filter workspaces")
		if field.Shortcut(0, ui.KeyEscape) {
			s.workspaceSelectorOpen = false
			s.workspaceSelectorFilter = ""
			return
		}
		if field.Submitted() {
			switch {
			case len(liveMatches) > 0 && (s.workspaceSelectorFilter != "" || !showAll):
				chooseLive(liveMatches[0].Key)
				return
			case len(histMatches) > 0 && (s.workspaceSelectorFilter != "" || !showAll):
				chooseHistory(histMatches[0].Key)
				return
			case showAll:
				chooseLive("")
				return
			}
		}
		ui.Scroll(c).FillWidth().MaxHeight(switcherListMaxHeight).Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				if showAll {
					s.workspaceSelectorAllRow(c, totals, chooseLive)
				}
				if !showAll && len(liveMatches) == 0 && len(histMatches) == 0 {
					ui.Text(c, "No matching workspaces").FontSize(Typography().Caption).TextColor(t.TextMuted).Padding(sp.S)
				}
				for i, opt := range liveMatches {
					s.workspaceSelectorLiveRow(c, opt, i, len(liveMatches), canReorder, chooseLive)
				}
				if len(histMatches) > 0 {
					sectionLabel(c, "From Agent Sessions")
					for _, opt := range histMatches {
						s.workspaceSelectorHistoryRow(c, opt, chooseHistory)
					}
				}
			})
		})
		ui.Divider(c)
		var addRow ui.Element
		ui.Box(c.Key("ws-opt:new")).FillWidth().Children(func() {
			addRow = crumbItemRow(c, visualMark{svg: iconPlus}, "New Workspace from Folder…", agent.OpUnknown, false)
		})
		if addRow.Clicked() {
			s.workspaceSelectorOpen = false
			s.workspaceSelectorFilter = ""
			s.createWorkspaceFromFolder()
		}
	})
}

// workspaceSelectorAllRow renders the "All Workspaces" entry with aggregate
// live Agent / Terminal / Service counts.
func (s *Shell) workspaceSelectorAllRow(c *ui.Context, totals sidebarWorkspaceCounts, choose func(string)) {
	t := c.Theme()
	tokens := designTokens(t.Dark)
	selected := s.sidebarWorkspace == ""
	row := ui.ButtonBase(c.Key("ws-opt:all")).
		FillWidth().
		Height(workspaceRowHeight).
		Radius(Radius().Row).
		Padding(0, 8).
		Gap(7).
		AlignItems(ui.Center).
		FocusRing(false).
		Label("All Workspaces")
	if tint, ok := rowTint(tokens, selected, row.Hovered()); ok {
		row.Background(tint)
	}
	row.Transition(rowFade)
	row.Children(func() {
		iconCol := t.TextMuted
		if selected {
			iconCol = t.Accent
		}
		ui.Box(c).Shrink(0).PassThrough().Children(func() {
			markView(c, visualMark{svg: iconFolder}, 14, iconCol)
		})
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
			ui.Text(c, "All Workspaces").FontSize(Typography().Body).Shrink(1).MinWidth(0).
				SingleLine().Ellipsis("…").PassThrough()
			workspaceCountsView(c, totals)
		})
	})
	if row.Clicked() {
		choose("")
	}
}

// workspaceRowMenu builds the shared ⋯ and right-click menu for an open
// Herdr Workspace: Rename, Move Up / Move Down, and Close (with confirmation).
func (s *Shell) workspaceRowMenu(opt sidebarWorkspaceOption, pos, count int, reorder bool) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		if m.Item("Rename Workspace…").Chosen() {
			s.workspaceSelectorOpen = false
			s.workspaceSelectorFilter = ""
			s.openTextDialog("rename-project", opt.ProjectID, "Rename Workspace", "Name", opt.Label)
		}
		if reorder {
			if m.Item("Move Up").Disabled(pos <= 0).Chosen() {
				s.moveWorkspaceProject(opt.ProjectID, -1)
			}
			if m.Item("Move Down").Disabled(pos >= count-1).Chosen() {
				s.moveWorkspaceProject(opt.ProjectID, 1)
			}
		}
		m.Separator()
		if m.Item("Close Workspace…").Chosen() {
			s.workspaceSelectorOpen = false
			s.workspaceSelectorFilter = ""
			s.openConfirm("close-project", opt.ProjectID, "Close Workspace?", "This closes the Herdr runtime workspace and its Tabs/Panes.")
		}
	}
}

// workspaceSelectorLiveRow renders one open Herdr Workspace with its live
// Agent/Terminal/Service counts, drag-and-drop reorder, and hover ⋯ / right-
// click menu.
func (s *Shell) workspaceSelectorLiveRow(c *ui.Context, opt sidebarWorkspaceOption, pos, count int, reorder bool, choose func(string)) {
	t := c.Theme()
	tokens := designTokens(t.Dark)
	selected := s.sidebarWorkspace == opt.Key
	build := s.workspaceRowMenu(opt, pos, count, reorder)

	var row ui.Element
	container := ui.Box(c.Key("ws-opt:" + opt.Key)).FillWidth()
	container.Children(func() {
		before := ui.Box(c).FillWidth().Height(0).Radius(1).PassThrough()
		row = ui.ButtonBase(c).
			FillWidth().
			Height(workspaceRowHeight).
			Radius(Radius().Row).
			Padding(0, 6, 0, 8).
			Gap(6).
			AlignItems(ui.Center).
			FocusRing(false).
			Label(opt.Label)
		if tint, ok := rowTint(tokens, selected, row.Hovered()); ok {
			row.Background(tint)
		}
		row.Transition(rowFade)
		row.ContextMenu(build)
		if reorder {
			row.Drag(workspaceRowDrag{ProjectID: opt.ProjectID}).Cursor(ui.CursorGrab)
		}
		if row.Dragging() {
			row.Opacity(0.38).Cursor(ui.CursorGrabbing)
		}

		value, over := ui.DragOver[workspaceRowDrag](container)
		_, y, _ := container.PointerPosition()
		upper := y < workspaceRowHeight/2
		barAfter := false
		if reorder && over && value.ProjectID != opt.ProjectID {
			row.Background(t.Accent.Alpha(0.13))
			if upper {
				before.Height(sessionDropBar).Background(t.Accent.Alpha(0.65))
			}
			barAfter = !upper
		}
		if reorder {
			if dropped, ok := ui.Drop[workspaceRowDrag](container); ok && dropped.ProjectID != opt.ProjectID {
				s.placeWorkspaceProject(dropped.ProjectID, opt.ProjectID, upper)
			}
		}

		row.Children(func() {
			iconCol := t.TextMuted
			if selected {
				iconCol = t.Accent
			}
			ui.Box(c).Shrink(0).PassThrough().Children(func() {
				markView(c, visualMark{svg: iconFolder}, 14, iconCol)
			})
			ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
				ui.Text(c, opt.Label).FontSize(Typography().Body).Shrink(1).MinWidth(0).
					SingleLine().Ellipsis("…").PassThrough()
				workspaceCountsView(c, opt.Counts)
			})
			var more ui.Element
			ui.Box(c).Size(gorexRowBtn, gorexRowBtn).Shrink(0).Center().Children(func() {
				more = gorexIconButton(c, gorexColorsOf(t.Dark), iconActions, "Workspace Actions", "Workspace Actions", false, gorexRowBtn, gorexRowGlyph)
				if !row.Hovered() && !more.Hovered() {
					more.Opacity(0)
				}
			})
			more.Menu(build)
		})

		after := ui.Box(c).FillWidth().Height(0).Radius(1).PassThrough()
		if barAfter {
			after.Height(sessionDropBar).Background(t.Accent.Alpha(0.65))
		}
	})
	if row.Clicked() {
		choose(opt.Key)
	}
}

// workspaceSelectorHistoryRow renders a muted (gray) workspace discovered from
// historical Agent sessions that is not yet open in this Session. Clicking it
// creates a new Herdr Workspace for that folder and switches into it.
func (s *Shell) workspaceSelectorHistoryRow(c *ui.Context, opt sidebarWorkspaceOption, choose func(string)) {
	t := c.Theme()
	tokens := designTokens(t.Dark)
	selected := s.sidebarWorkspace == opt.Key

	row := ui.ButtonBase(c.Key("ws-opt:hist:"+opt.Key)).
		FillWidth().
		Height(workspaceRowHeight).
		Radius(Radius().Row).
		Padding(0, 8).
		Gap(7).
		AlignItems(ui.Center).
		FocusRing(false).
		Label(opt.Label)
	tipped(c, row, "Open & create workspace: "+opt.Key)
	if tint, ok := rowTint(tokens, selected, row.Hovered()); ok {
		row.Background(tint)
	}
	row.Transition(rowFade)
	row.Children(func() {
		iconCol := t.TextMuted.Alpha(0.55)
		textCol := t.TextMuted.Alpha(0.75)
		if row.Hovered() || selected {
			iconCol = t.TextMuted
			textCol = t.TextMuted
		}
		ui.Box(c).Shrink(0).PassThrough().Children(func() {
			markView(c, visualMark{svg: iconFolder}, 14, iconCol)
		})
		ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
			ui.Text(c, opt.Label).FontSize(Typography().Body).TextColor(textCol).
				Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
			if opt.SessionCount > 0 {
				workspaceCountBadge(c, iconAgent, opt.SessionCount, t.TextMuted.Alpha(0.55))
			}
		})
		if row.Hovered() {
			ui.Icon(c, iconPlus).Size(11, 11).TextColor(t.TextMuted).Shrink(0).PassThrough()
		}
	})
	if row.Clicked() {
		choose(opt.Key)
	}
}

// workspaceCountsView draws compact non-zero Agent, Terminal, and Service
// counts for a workspace row. Zero metrics stay hidden so quiet workspaces
// remain visually clean.
func workspaceCountsView(c *ui.Context, counts sidebarWorkspaceCounts) {
	if counts.total() == 0 {
		return
	}
	col := c.Theme().TextMuted.Alpha(0.75)
	ui.Row(c).Shrink(0).Gap(5).AlignItems(ui.Center).PassThrough().Children(func() {
		if counts.Agents > 0 {
			workspaceCountBadge(c, iconAgent, counts.Agents, col)
		}
		if counts.Terminals > 0 {
			workspaceCountBadge(c, iconTerminal, counts.Terminals, col)
		}
		if counts.Services > 0 {
			workspaceCountBadge(c, iconServer, counts.Services, col)
		}
	})
}

func workspaceCountBadge(c *ui.Context, glyph *ui.SVG, count int, col ui.Color) {
	ui.Row(c).Shrink(0).Gap(2).AlignItems(ui.Center).PassThrough().Children(func() {
		ui.Icon(c, glyph).Size(9, 9).TextColor(col).Shrink(0).PassThrough()
		ui.Text(c, itoa(count)).FontSize(Typography().Micro - 1).TextColor(col).SingleLine().Shrink(0).PassThrough()
	})
}
