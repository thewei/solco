package nativeui

/**
 * [INPUT]: 依赖 Shell 当前 Router/Workspace/Agent 投影、共享 agentCardRow/agentReviewAction 和 native Quick Panel
 * [OUTPUT]: 提供 Sidebar 的顶部搜索行（sidebarSearchRow：Workspace 侧栏与 Sessions 内页统一为工作区选择器 + Search 图标钮 + Sessions 切换钮 + 新建 `+` 菜单钮；Hosts 保留搜索框，Settings 不渲染）、Workspace 树、Sessions（范围行 historyNav，无旧项目/分支头）/Settings/Hosts 导航、Settings/Sessions（含 Quota）/Hosts 的底部 Back（sidebarBackFoot；Sessions 与 Hosts 落到 landSelectedPane）与其余路由的底部标准页脚（设备/会话切换芯片 deviceSwitcher + Settings 钮）、右侧面板 Changes 页复用的 sidebarFilesView 文件列表与 Agent 行点击/聚焦取消 Review/右键动作（含 Mark Reviewed）；Agents 区排序（头部悬停排序图标 → By Workspace/By Time/By Status 分组菜单，下附 Sort by Updated Time 勾选与升降序切换，默认按 Pane 顺序排序，随 settings.Session.AgentsSort/AgentsSortByTime/AgentsSortAscending 持久；Workspace 分组模式组行悬停 "+" 走 Tab 条同款 startNewTab；时间分组中未运行过回合的活 Agent 依 firstSeen/当前时间归入 Today 而非 Earlier）
 * [POS]: 唯一左栏宿主，Agent 详情复用 Quick Panel；搜索与 Sessions 切换在栏顶搜索行（Settings 无），Workspace/Automations/Assistants 共用标准页脚
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco-gitkit/gitworkbench"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/commandcenter"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/settings"
)

func (s *Shell) sidebar(c *ui.Context) {
	t := c.Theme()
	tokens := s.tokens(t.Dark)
	// No fill of its own: the sidebar column (sidebarSlide) is the vibrancy
	// material or its opaque fallback, one continuous surface with the band
	// beside the traffic lights above this body. The strip at the top owns
	// the view switch (2026-10-14) — except in Settings, where it is hidden
	// (2026-10-15 user request): Settings is no strip destination, and its
	// one way back is the Back foot at the bottom.
	ui.Column(c).Width(s.sidebarW).Grow(1).MinHeight(0).Shrink(0).Children(func() {
		if !s.sidebarInSettings() {
			s.sidebarSearchRow(c)
		}
		// No divider on the plain workspace sidebar: with no row above it
		// the line hung orphaned between the title bar and the tree
		// (2026-10-07 user report) — the sidebar and the header are one
		// continuous gradient surface there.

		// The sidebar body is route-scoped: inner pages use their own
		// navigation, and the default remains the canonical Herdr runtime
		// navigator.
		if isHistoryRoute(s.router.Path()) {
			ui.Column(c).Grow(1).MinHeight(0).Padding(innerSidebarTopUnderTabs-2, 0, 0).Children(func() {
				s.historyNav(c)
			})
		} else if s.sidebarInnerPage() {
			s.sidebarInnerNav(c)
		} else if s.clearSidebarSelectionOnHostedPage(); ui.Sidebar(c, &s.selected, func() {
			// The Agents/Pin/Workspace sections wear the same tree header as
			// the Hosts groups. The Agents header's
			// hover icon opens the list's sort menu (2026-11-02 user request):
			// by time (Working first), by Workspace group, by state.
			agentsCount := len(s.filteredWorkbenchCards())
			if agentsCount == 0 {
				agentsCount = len(s.filteredSidebarHistory())
			}
			s.sidebarSection(c, sidebarSectionSpec{
				Key: "section:agents", Title: "Agents", Count: agentsCount,
				Action: &treeRowAction{Label: "Sort Agents", Glyph: iconSort, Menu: s.agentSortMenu},
				Menu:   s.agentSortMenu,
			}, &s.agentsOpen, func() {
				s.agentItems(c)
			})
			s.servicesSection(c)
			if s.sidebarWorkspace != "" {
				s.terminalSection(c)
			}
			if pins := s.sidebarPinnedPaneIDs(); len(pins) > 0 {
				s.sidebarSection(c, sidebarSectionSpec{Key: "section:pin", Title: "Pin", Count: len(pins)}, &s.pinsOpen, func() {
					s.pinnedItemsView(c)
				})
			}
			if s.settings.General.ShowAssistants && s.assistantsAvailable() {
				s.assistantsSection(c)
			}
			// Hide the Workspace section when a specific global workspace
			// is selected; show it only under All Workspaces.
			if s.sidebarWorkspace == "" {
				s.workspaceSection(c)
			}
			// The widget's own Surface fill is dropped (2026-10-06): the
			// Agents/Workspace blocks sit on the window gradient like the
			// rest of the chrome. Of the widget's uniform inset only the
			// top is zeroed (2026-10-13 user report): the sections start
			// flush under the band, while the sides and the foot keep the
			// framework spacing.
		}).Background(ui.Transparent).Padding(0, t.Space(2.5), t.Space(2.5)).
			Grow(1).Label("Solco sidebar").Changed() {
			s.handleSidebarSelection(s.selected)
		}

		// The sidebar foot. On the workspace sidebar the Workspace is the
		// bound Herdr instance, so switching belongs in the footer rather
		// than nesting Projects under a Workspace tree. Every other route —
		// the strip pages (Sessions, Hosts) — wears the same standard foot
		// (2026-10-15 user requests). Settings keeps its one way back
		// instead: it is not a strip destination and the strip is hidden
		// above it.
		foot := func(content func()) {
			ui.Row(c).Height(42).Padding(5, 8).Gap(6).AlignItems(ui.Center).
				BorderWidth(1, 0, 0, 0).BorderColor(tokens.BorderSubtle).Children(content)
		}
		standardFoot := func() {
			foot(func() {
				s.deviceSwitcher(c)
				btn := gorexIconButton(c, gorexColorsOf(t.Dark), iconSettings, "Settings", "Settings", false, gorexIconBtn, gorexIconGlyph)
				if s.hasUpdate() {
					btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
						drawUpdateDot(p, t, r.X+r.W-8, r.Y+3)
					})
				}
				if btn.Clicked() {
					s.router.Push(routeSettings)
				}
			})
		}
		if s.sidebarBackFoot() {
			foot(func() { s.sidebarBackRow(c) })
		} else {
			standardFoot()
		}
	})
}

// sidebarInnerPage reports whether the current route is an inner page:
// Settings, History (list, detail, by-project) or Hosts. Inner pages swap the
// sidebar body for their own navigation.
func (s *Shell) sidebarInnerPage() bool {
	path := s.router.Path()
	return isHistoryRoute(path) || path == routeHosts || s.sidebarInSettings()
}

// sidebarInSettings reports whether the route is a Settings page — the one
// inner page whose sidebar keeps a Back foot.
func (s *Shell) sidebarInSettings() bool {
	return strings.HasPrefix(s.router.Path(), "/settings/")
}

// sidebarSearchRow is the sidebar's first row (2026-11-08 U9, T3 review round
// 2): a search field that opens the Command Center — a click, or the user's
// own Search shortcut whose keycaps it reads from the current binding — and,
// at the row's right end, the Sessions toggle. It replaced the strip of
// view-tab icons; Hosts and Automations are reached from the Command Center's
// pinned "Go to" group, the Go menu and their shortcuts, Changes and Files
// from the right panel. The row is on every route except Settings (whose way
// out is the Back foot and which has its own search field). The Sessions
// toggle is lit while Sessions is open; pressing it lit returns to the
// Terminal (from a nested Sessions page, first to the list), so a view is
// always one click away and one click out. Accessible labels stay stable for
// shortcuts and assistive technologies; the tooltip describes what happens.
func (s *Shell) sidebarSearchRow(c *ui.Context) {
	t := c.Theme()
	tokens := s.tokens(t.Dark)
	k := gorexColorsOf(t.Dark)
	typ := Typography()
	sp := Spacing()
	_, _, onHistory := s.viewSwitchActive()
	historyTip := "Sessions"
	switch s.router.Path() {
	case routeHistory:
		historyTip = "Back to Terminal"
	default:
		if onHistory {
			historyTip = "All conversations"
		}
	}
	ui.Row(c).FillWidth().Padding(0, sidebarGutter, sp.S).Gap(sp.S).AlignItems(ui.Center).Children(func() {
		searchTip := "Search"
		if keys := strings.Join(s.shortcutKeycaps(shortcutSearch), ""); keys != "" {
			searchTip = "Search (" + keys + ")"
		}
		if !s.sidebarInnerPage() || isHistoryRoute(s.router.Path()) {
			s.sidebarWorkspaceTrigger(c)
			if gorexIconButton(c, k, iconSearch, "Search", searchTip, false, gorexIconBtn, gorexIconGlyph).Clicked() {
				s.openCommandCenter(commandcenter.ScopeAll)
			}
		} else {
			field := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(gorexIconBtn).PaddingX(sp.M).Gap(sp.M).
				Radius(Radius().Control).Border(1, tokens.BorderSubtle).Label("Search")
			if field.Hovered() {
				field.Background(tokens.PanelHover)
			}
			field.Transition(rowFade)
			field.Children(func() {
				ui.Icon(c, iconSearch).Size(14, 14).TextColor(t.TextMuted)
				ui.Text(c, "Search").FontSize(typ.Body).TextColor(t.TextMuted).Grow(1).SingleLine()
				if keys := strings.Join(s.shortcutKeycaps(shortcutSearch), ""); keys != "" {
					ui.Text(c, keys).FontSize(typ.Micro).TextColor(t.TextMuted).SingleLine()
				}
			})
			if field.Clicked() {
				s.openCommandCenter(commandcenter.ScopeAll)
			}
		}
		if gorexIconButton(c, k, iconHistory, "History view", historyTip, onHistory, gorexIconBtn, gorexIconGlyph).Clicked() {
			s.showViewHistory()
		}
		s.sidebarNewTabButton(c, k)
	})
}

// sidebarNewTabButton renders the "+" button at the right end of the sidebar's
// top row, opening the kind menu (Terminal + Agents) for the active/filtered
// workspace.
func (s *Shell) sidebarNewTabButton(c *ui.Context, k *gorexColors) {
	projects := s.sidebarWorkspaceProjects()
	var target *herdr.Project
	switch {
	case s.sidebarWorkspace != "":
		if len(projects) > 0 {
			p := projects[0]
			target = &p
		}
	default:
		if p := s.selectedProject(); p != nil {
			target = p
		} else if len(s.projection.Projects) > 0 {
			p := s.projection.Projects[0]
			target = &p
		}
	}
	if target != nil {
		s.ensureLaunchKinds()
	}
	btn := gorexIconButton(c, k, iconPlus, "New Agent or Terminal", "New Agent or Terminal", false, gorexIconBtn, gorexIconGlyph)
	btn.Menu(func(m *ui.Menu) {
		if target != nil {
			s.newTabMenu(m, *target)
			return
		}
		if s.sidebarWorkspace != "" && !strings.HasPrefix(s.sidebarWorkspace, "project:") &&
			s.activeInstance != "" && !s.activeIsRemote() {
			if m.Item("Open Workspace").Chosen() {
				s.createWorkspaceAt(s.sidebarWorkspace)
			}
			return
		}
		if s.activeInstance != "" && !s.activeIsRemote() {
			if m.Item("New Workspace from Folder…").Chosen() {
				s.createWorkspaceFromFolder()
			}
		}
	})
}

// sidebarSearchRowShown reports whether the sidebar's own search row is on
// screen. The title bar's Search button draws exactly when it is not: with the
// sidebar shut, and on Settings.
func (s *Shell) sidebarSearchRowShown() bool {
	return !s.sidebarCollapsed && !s.sidebarInSettings()
}

// sidebarBackFoot reports whether the sidebar's foot is a Back row in place of
// the standard foot (device switcher chip and Settings button): on Settings
// and on the pages that are left rather than lived in — Sessions (Quota
// included) and Hosts (2026-11-08 U9, amending the 2026-10-15 "one foot on
// every page" request for these pages only). Workspace, Automations and
// Assistants keep the standard foot.
func (s *Shell) sidebarBackFoot() bool {
	path := s.router.Path()
	return s.sidebarInSettings() || isHistoryRoute(path) || path == routeHosts || path == routeFeedback
}

// sidebarBackRow is the Back foot, labelled Back; its tooltip names the
// destination. Settings returns to the Terminal; Sessions and Hosts land where
// the Terminal tab used to land — the selected Pane, in the Chat or the
// Terminal face it last wore (landSelectedPane). The global router history
// shortcut remains independent of this explicit product navigation.
func (s *Shell) sidebarBackRow(c *ui.Context) {
	tip, land := "Back to Terminal", s.showViewTerminal
	if !s.sidebarInSettings() {
		land = s.landSelectedPane
		if s.panePrefersChat(s.selectedPaneID) && s.workspaceChatAvailable() {
			tip = "Back to Chat"
		}
	}
	if tipped(c, navButton(c, iconArrowLeft, "Back", "", false), tip).Clicked() {
		land()
	}
}

// Top insets of the inner pages' sidebar body: Settings (no tab strip) and
// Hosts (under the strip).
const (
	innerSidebarTop          = float32(14)
	innerSidebarTopUnderTabs = float32(6)
)

// sidebarInnerNav is the Settings and Hosts sidebar body: the page's
// navigation lives in the app sidebar while the route owns the content area
// (Sessions carries the project header and builds its own).
func (s *Shell) sidebarInnerNav(c *ui.Context) {
	// Settings has no view tabs above it and keeps the roomier inset; Hosts
	// sits under the tab strip, so its first row starts right below it.
	top := innerSidebarTop
	if s.router.Path() == routeHosts {
		top = innerSidebarTopUnderTabs
	}
	ui.Column(c).Grow(1).MinHeight(0).Padding(top, 9, 9).Gap(3).Children(func() {
		switch path := s.router.Path(); {
		case strings.HasPrefix(path, "/settings/"):
			s.settingsNav(c)
		case path == routeHosts:
			s.hostsNav(c)
		}
	})
}

// sidebarFilesView renders the staged/unstaged file lists: the right panel's
// Changes page body above its diff.
func (s *Shell) sidebarFilesView(c *ui.Context) {
	t := c.Theme()
	pal := gdPaletteFor(t)

	snap := s.gdActiveSnapshot()
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		s.gitListHead(c, &headerSearch{
			Query: &s.changes.filter, Open: &s.changesSearchOpen, Label: "Filter files", Button: "Search files",
			Changed: func() {
				s.changesTree = nil
				s.git.gdRowsDirty = true
			},
		}, 10, func() {
			if snap == nil {
				return
			}
			ui.Text(c, pluralFiles(len(snap.Files))).FontSize(Typography().BodySmall).TextColor(t.TextMuted).SingleLine()
			tipped(c, ui.Row(c).Gap(6).Shrink(0), "Total change: "+gdLines(snap.TotalAdditions, "added")+", "+gdLines(snap.TotalDeletions, "removed")).Children(func() {
				ui.Text(c, "+"+gdThousands(snap.TotalAdditions)).Font(gdCodeFont()).FontSize(Typography().BodySmall).FontWeight(WeightSemibold).TextColor(pal.addText)
				ui.Text(c, "-"+gdThousands(snap.TotalDeletions)).Font(gdCodeFont()).FontSize(Typography().BodySmall).FontWeight(WeightSemibold).TextColor(pal.delText)
			})
			if snap.Truncated {
				ui.Text(c, "partial").FontSize(Typography().Micro).TextColor(t.TextMuted)
			}
		})

		if s.git.root == "" {
			ui.Column(c).Grow(1).Center().Padding(16).Children(func() {
				ui.Text(c, "No Git repository").FontSize(Typography().Body).TextColor(t.TextMuted)
			})
			return
		}
		if snap == nil {
			ui.Column(c).Grow(1).Center().Padding(16).Gap(6).Children(func() {
				if s.git.refreshing {
					ui.Spinner(c).Size(16, 16)
				}
				ui.Text(c, "Reading changes…").FontSize(Typography().Body).TextColor(t.TextMuted)
			})
			return
		}

		// A clean tree: the center's "Working tree clean" says it once; two
		// empty Unstaged/Staged headers would say it again.
		if len(snap.Files) == 0 {
			return
		}
		unstagedFiles, stagedFiles := s.splitSections(snap)
		unstagedRows := s.sectionRows(unstagedFiles)
		stagedRows := s.sectionRows(stagedFiles)
		// Files leave a pane as they are staged, unstaged or filtered away;
		// a choice keyed by a path the pane no longer shows must not quietly
		// feed the pane's action.
		pruneChoice(&s.unstagedChoice, unstagedFiles)
		pruneChoice(&s.stagedChoice, stagedFiles)

		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			// The Unstaged pane (untracked files included) takes the space
			// above the divider. The pane action targets the Cmd/Shift
			// selection when there is one, else the whole pane.
			s.gdSectionHeader(c, "Unstaged Files", len(unstagedFiles), &s.unstagedOpen,
				"Stage", gdActionPaths(&s.unstagedChoice, unstagedFiles), s.stageFiles)
			if s.unstagedOpen && len(unstagedRows) > 0 {
				s.gdChangedTreeList(c, pal, unstagedRows, &s.unstagedList, &s.unstagedSelected,
					&s.unstagedChoice, gdViewUnstaged, func(row gitworkbench.FlatRow) { s.changesClickSide(row, gdViewUnstaged) })
			}

			if s.gdPaneDividerShown(len(unstagedFiles), len(stagedFiles)) {
				s.gdPaneDivider(c)
			}

			// The Staged pane sits below the divider at the dragged height.
			s.gdSectionHeader(c, "Staged Files", len(stagedFiles), &s.stagedOpen,
				"Unstage", gdActionPaths(&s.stagedChoice, stagedFiles), s.unstageFiles)
			if s.stagedOpen && len(stagedRows) > 0 {
				list := s.gdChangedTreeList(c, pal, stagedRows, &s.stagedList, &s.stagedSelected,
					&s.stagedChoice, gdViewStaged, func(row gitworkbench.FlatRow) { s.changesClickSide(row, gdViewStaged) })
				if s.unstagedOpen && len(unstagedFiles) > 0 {
					// The dragged height within the cap (written back, so a drag past
					// it leaves no dead stretch to drag back through), but no taller
					// than its own rows and the list's 3-point padding top and bottom.
					// Basis, not Height: the list's Grow(1) gave it a 0% basis that
					// Height does not override, so both lists shared the room equally
					// whatever the divider said — a one-file Staged list took half the
					// short list and hid an Unstaged row behind its header (2026-11-08
					// run).
					s.stagedPaneHeight = clampF(s.stagedPaneHeight, 60, s.stagedPaneCap())
					own := float32(len(stagedRows))*s.treeRowHeight() + 6
					list.Basis(min(s.stagedPaneHeight, own)).Grow(0)
				} else {
					list.Grow(1).MinHeight(0)
				}
			}
		})
	})
}

// gdRelativeTime writes how long ago t was: just now, 5m ago, 3d ago.
func gdRelativeTime(t time.Time) string {
	d := timeNow().Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d/(30*24*time.Hour)))
	}
	return fmt.Sprintf("%dy ago", int(d/(365*24*time.Hour)))
}

// splitSections partitions the snapshot's files into the unstaged pane
// (worktree changes and untracked files) and the staged pane.
func (s *Shell) splitSections(snap *gitworkbench.ChangesSnapshot) (unstaged, staged []gitworkbench.ChangeFile) {
	for i := range snap.Files {
		cf := snap.Files[i]
		switch {
		case cf.Untracked:
			unstaged = append(unstaged, cf)
		default:
			if cf.Unstaged {
				unstaged = append(unstaged, cf)
			}
			if cf.Staged {
				staged = append(staged, cf)
			}
		}
	}
	return unstaged, staged
}

// sectionRows builds the collapsible tree rows of one pane, honoring the
// shared filter and directory-collapse state.
func (s *Shell) sectionRows(files []gitworkbench.ChangeFile) []gitworkbench.FlatRow {
	tree := gitworkbench.FilterTree(gitworkbench.BuildTree(files, true), s.changes.filter)
	return gitworkbench.Flatten(tree, s.git.collapsedDirs)
}

// panePaths lists a pane's file paths in snapshot order.
func panePaths(files []gitworkbench.ChangeFile) []string {
	paths := make([]string, 0, len(files))
	for _, cf := range files {
		paths = append(paths, cf.Path)
	}
	return paths
}

// pruneChoice drops chosen paths the pane no longer shows, so a staged,
// unstaged or filtered-away file cannot linger in its old pane's choice.
func pruneChoice(choice *ui.Selection[string], files []gitworkbench.ChangeFile) {
	if choice.Len() == 0 {
		return
	}
	shown := make(map[string]bool, len(files))
	for _, cf := range files {
		shown[cf.Path] = true
	}
	for path := range choice.All() {
		if !shown[path] {
			choice.Remove(path)
		}
	}
}

// gdActionPaths returns the paths a pane's Stage/Unstage action targets:
// the Cmd/Shift selection when there is one, else every file of the pane.
func gdActionPaths(choice *ui.Selection[string], files []gitworkbench.ChangeFile) []string {
	if choice.Len() == 0 {
		return panePaths(files)
	}
	paths := make([]string, 0, choice.Len())
	for _, cf := range files {
		if choice.Has(cf.Path) {
			paths = append(paths, cf.Path)
		}
	}
	return paths
}

// gdSectionHeader is one pane's title row: the shared tree header (chevron,
// semibold title, count) with the pane's Stage/Unstage action kept visible at
// its right edge.
func (s *Shell) gdSectionHeader(c *ui.Context, title string, count int, open *bool, actionLabel string, paths []string, action func([]string)) {
	spec := sidebarSectionSpec{Key: "changes:" + title, Title: title, Count: count, Closed: !*open}
	if count > 0 && !s.git.opBusy {
		spec.Trailing = func() {
			if sectionTextAction(c, actionLabel, actionLabel+" ("+pluralFiles(len(paths))+")").Clicked() {
				action(paths)
			}
		}
	}
	if _, clicked := s.sidebarSectionHeader(c, spec); clicked {
		*open = !*open
	}
}

// gdPaneDividerHeight is the divider's height — a row of the list's column
// between the Unstaged and Staged panes.
const gdPaneDividerHeight float32 = 7

// gdPaneDividerShown reports whether the divider stands between the two lists:
// both open and both with rows.
func (s *Shell) gdPaneDividerShown(unstaged, staged int) bool {
	return s.unstagedOpen && s.stagedOpen && unstaged > 0 && staged > 0
}

// gdPaneDivider is the draggable line between the two panes: dragging it
// hands the space to the pane above or below. Dragging down grows the
// unstaged pane above, so the staged pane below shrinks by the same delta.
func (s *Shell) gdPaneDivider(c *ui.Context) {
	pal := gdPaletteFor(c.Theme())
	divider := ui.Box(c).Height(gdPaneDividerHeight).Shrink(0).Cursor(ui.CursorResizeNS).Label("Resize panes").
		Children(func() {
			ui.Box(c).Height(1).Margin(3, 8).Background(pal.cardBorder)
		})
	if _, dy, held := divider.Dragged(); held {
		s.stagedPaneHeight = clampF(s.stagedPaneHeight-dy, 80, 4000)
	}
}

// clampF bounds a pane dimension.
func clampF(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (s *Shell) activeInstanceInfo() *herdr.Instance {
	for index := range s.instances {
		if s.instances[index].Name == s.activeInstance {
			return &s.instances[index]
		}
	}
	return nil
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

// sidebarWorkspaceOption is one selectable item in the global sidebar
// workspace selector above the Agents section.
type sidebarWorkspaceOption struct {
	Key         string
	Label       string
	ActiveCount int
	Latest      time.Time
}

// extractHistoryWorkspaceOptions deduplicates project paths from history
// summaries so the workspace selector can search across older projects.
func extractHistoryWorkspaceOptions(rows []history.SessionSummary) []sidebarWorkspaceOption {
	byKey := map[string]*sidebarWorkspaceOption{}
	var order []string
	for _, summary := range rows {
		meta := summary.Meta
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
			opt = &sidebarWorkspaceOption{Key: key, Label: label, Latest: at}
			byKey[key] = opt
			order = append(order, key)
		} else if at.After(opt.Latest) {
			opt.Latest = at
		}
	}
	out := make([]sidebarWorkspaceOption, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	return out
}

// sidebarWorkspaceOptions collects distinct workspaces from the live Herdr
// projection and the cached sidebar history, active workspaces first.
func (s *Shell) sidebarWorkspaceOptions() []sidebarWorkspaceOption {
	byKey := map[string]*sidebarWorkspaceOption{}
	var order []string
	add := func(key, label string, active int, latest time.Time) {
		key = cleanWorkspaceFilter(key)
		if key == "" {
			return
		}
		opt, ok := byKey[key]
		if !ok {
			if label == "" {
				label = shortDir(key)
			}
			opt = &sidebarWorkspaceOption{Key: key, Label: label}
			byKey[key] = opt
			order = append(order, key)
		}
		if opt.Label == "" && label != "" {
			opt.Label = label
		}
		opt.ActiveCount += active
		if latest.After(opt.Latest) {
			opt.Latest = latest
		}
	}
	cards := s.workbenchCards()
	activeByProject := map[string]int{}
	latestByProject := map[string]time.Time{}
	for _, card := range cards {
		activeByProject[card.ProjectID]++
		if card.LastActive.After(latestByProject[card.ProjectID]) {
			latestByProject[card.ProjectID] = card.LastActive
		}
	}
	for _, prj := range s.projection.Projects {
		key := cleanWorkspaceFilter(prj.CWD)
		if key == "" {
			key = "project:" + prj.ID
		}
		label := strings.TrimSpace(prj.Label)
		if label == "" {
			label = shortDir(prj.CWD)
		}
		add(key, label, activeByProject[prj.ID], latestByProject[prj.ID])
	}
	for _, opt := range s.sidebarHistoryWorkspaces {
		add(opt.Key, opt.Label, 0, opt.Latest)
	}
	for _, summary := range s.sidebarHistory {
		meta := summary.Meta
		if strings.TrimSpace(meta.ProjectPath) == "" {
			continue
		}
		var at time.Time
		if meta.UpdatedAt > 0 {
			at = time.UnixMilli(meta.UpdatedAt)
		}
		add(meta.ProjectPath, strings.TrimSpace(meta.ProjectName), 0, at)
	}
	out := make([]sidebarWorkspaceOption, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	slices.SortStableFunc(out, func(a, b sidebarWorkspaceOption) int {
		aLive, bLive := a.ActiveCount > 0, b.ActiveCount > 0
		if aLive != bLive {
			if aLive {
				return -1
			}
			return 1
		}
		if !a.Latest.Equal(b.Latest) {
			if a.Latest.After(b.Latest) {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})
	return out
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
	onHistory := isHistoryRoute(s.router.Path())
	switch {
	case next != "":
		if s.hist.scopeAll {
			s.hist.scopeAll = false
			if onHistory {
				s.hist.provider = ""
				s.applyHistoryFilters()
			}
		}
	case onHistory && !s.hist.scopeAll:
		s.hist.scopeAll = true
		s.hist.provider = ""
		s.applyHistoryFilters()
	}
	if strings.HasPrefix(s.router.Path(), routeHistory+"/") {
		s.showHistoryIndex()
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
	if btn.Hovered() || s.workspaceSelectorOpen {
		btn.Background(tokens.PanelHover)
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
		ui.Popover(c, btn, &s.workspaceSelectorOpen, func() { s.sidebarWorkspacePanel(c) })
	}
}

// sidebarWorkspacePanel is the searchable popover for the global sidebar
// workspace selector: filter input at top, All Workspaces + matching
// workspaces in the middle, and New Workspace from Folder at the foot.
func (s *Shell) sidebarWorkspacePanel(c *ui.Context) {
	t := c.Theme()
	sp := Spacing()
	opts := s.sidebarWorkspaceOptions()
	showAll := filterMatches(s.workspaceSelectorFilter, "All Workspaces")
	var matches []sidebarWorkspaceOption
	for _, opt := range opts {
		if filterMatches(s.workspaceSelectorFilter, opt.Label) || filterMatches(s.workspaceSelectorFilter, opt.Key) {
			matches = append(matches, opt)
		}
	}
	choose := func(key string) {
		s.setSidebarWorkspace(key)
		s.workspaceSelectorOpen = false
		s.workspaceSelectorFilter = ""
	}
	ui.Column(c).Width(260).Padding(sp.S).Gap(sp.XS).Children(func() {
		field := searchField(c, &s.workspaceSelectorFilter).FillWidth().AutoFocus().Label("Filter workspaces")
		if field.Shortcut(0, ui.KeyEscape) {
			s.workspaceSelectorOpen = false
			s.workspaceSelectorFilter = ""
			return
		}
		if field.Submitted() {
			switch {
			case len(matches) > 0 && (s.workspaceSelectorFilter != "" || !showAll):
				choose(matches[0].Key)
				return
			case showAll:
				choose("")
				return
			}
		}
		ui.Scroll(c).FillWidth().MaxHeight(switcherListMaxHeight).Children(func() {
			ui.Column(c).FillWidth().Gap(1).Children(func() {
				if showAll {
					var row ui.Element
					ui.Box(c.Key("ws-opt:all")).FillWidth().Children(func() {
						row = crumbItemRow(c, visualMark{svg: iconFolder}, "All Workspaces", agent.OpUnknown, s.sidebarWorkspace == "")
					})
					if row.Clicked() {
						choose("")
					}
				}
				if !showAll && len(matches) == 0 {
					ui.Text(c, "No matching workspaces").FontSize(Typography().Caption).TextColor(t.TextMuted).Padding(sp.S)
				}
				for _, opt := range matches {
					key := opt.Key
					var row ui.Element
					ui.Box(c.Key("ws-opt:" + key)).FillWidth().Children(func() {
						row = crumbItemRow(c, visualMark{svg: iconFolder}, opt.Label, agent.OpUnknown, s.sidebarWorkspace == key)
					})
					if row.Clicked() {
						choose(key)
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

// filteredWorkbenchCards returns active Agent cards matching the global
// sidebar workspace selector.
func (s *Shell) filteredWorkbenchCards() []agent.AgentCardModel {
	cards := s.workbenchCards()
	if s.sidebarWorkspace == "" {
		return cards
	}
	out := make([]agent.AgentCardModel, 0, len(cards))
	for _, card := range cards {
		if s.matchesSidebarWorkspace(card.ProjectID, s.agentCWD(card)) {
			out = append(out, card)
		}
	}
	return out
}

// filteredSidebarHistory returns closed historical sessions matching the
// global sidebar workspace selector, strictly deduplicated against live panes
// via matchLiveSession.
func (s *Shell) filteredSidebarHistory() []history.SessionSummary {
	if len(s.sidebarHistory) == 0 {
		return nil
	}
	live := s.liveAgentIdentities()
	out := make([]history.SessionSummary, 0, len(s.sidebarHistory))
	for _, summary := range s.sidebarHistory {
		if summary.Meta.Archived {
			continue
		}
		if _, running := matchLiveSession(summary.Meta, live); running {
			continue
		}
		if !s.matchesSidebarWorkspace("", summary.Meta.ProjectPath) {
			continue
		}
		out = append(out, summary)
	}
	return out
}

// sidebarAgentEntry is one row in the unified sidebar Agents list: either a
// live Agent card or a closed historical session from the read-only catalog.
type sidebarAgentEntry struct {
	Card    *agent.AgentCardModel
	History *history.SessionSummary
}

func (e sidebarAgentEntry) isLive() bool { return e.Card != nil }

func (e sidebarAgentEntry) updatedAt() time.Time {
	if e.Card != nil {
		return e.Card.LastActive
	}
	if e.History != nil && e.History.Meta.UpdatedAt > 0 {
		return time.UnixMilli(e.History.Meta.UpdatedAt)
	}
	return time.Time{}
}

func (e sidebarAgentEntry) title() string {
	if e.Card != nil {
		return e.Card.Title
	}
	if e.History != nil {
		return fallbackText(strings.TrimSpace(e.History.Meta.Title), history.Untitled)
	}
	return ""
}

func (e sidebarAgentEntry) projectName() string {
	if e.Card != nil {
		return e.Card.ProjectName
	}
	if e.History != nil {
		return fallbackText(strings.TrimSpace(e.History.Meta.ProjectName), shortDir(e.History.Meta.ProjectPath))
	}
	return ""
}

func (e sidebarAgentEntry) tieKey() string {
	if e.Card != nil {
		return "live:" + e.Card.Key.TerminalID + ":" + e.Card.PaneID
	}
	if e.History != nil {
		return "hist:" + e.History.Meta.Key
	}
	return ""
}

func (s *Shell) agentItems(c *ui.Context) {
	// Kick off the one-time background history fetch when a HistoryService is
	// attached (zero I/O on the render path).
	s.ensureSidebarHistory()

	// Two-line Agent cards (2026-10-05 round two) via the shared card
	// builder (2026-10-07), followed by deduplicated closed history sessions
	// along the same timeline.
	cards := s.filteredWorkbenchCards()
	histRows := s.filteredSidebarHistory()
	if len(cards) == 0 && len(histRows) == 0 {
		if s.sidebarWorkspace != "" {
			ui.Column(c).Padding(Spacing().M, Spacing().L).Gap(Spacing().S).Children(func() {
				ui.Text(c, "No agents in this workspace").TextColor(c.Theme().TextMuted)
				btn := ui.ButtonBase(c.Key("clear-workspace-filter")).Height(22).PaddingX(8).
					Radius(Radius().Control).Border(1, s.tokens(c.Theme().Dark).BorderSubtle).
					AlignItems(ui.Center).Label("Show All Workspaces")
				if btn.Hovered() {
					btn.Background(c.Theme().SurfaceHover)
				}
				btn.Children(func() {
					ui.Text(c, "Show All Workspaces").FontSize(Typography().Micro).TextColor(c.Theme().TextMuted).SingleLine()
				})
				if btn.Clicked() {
					s.setSidebarWorkspace("")
				}
			})
			return
		}
		ui.Text(c, "No active agents").Padding(Spacing().M, Spacing().L).TextColor(c.Theme().TextMuted)
		return
	}
	if len(cards) > 0 {
		s.refreshSubagents() // throttled, background; keeps the nested rows live
	}
	dupProjects := duplicateAgentProjectLabels(cards)
	paneOrder := s.paneOrderMap()

	entries := make([]sidebarAgentEntry, 0, len(cards)+len(histRows))
	for i := range cards {
		card := cards[i]
		entries = append(entries, sidebarAgentEntry{Card: &card})
	}
	for i := range histRows {
		row := histRows[i]
		entries = append(entries, sidebarAgentEntry{History: &row})
	}

	var groups []agentGroup
	switch s.agentsSortMode() {
	case agentSortWorkspace:
		groups = s.groupAgentEntriesByWorkspace(entries, paneOrder)
	case agentSortStatus:
		groups = s.groupAgentEntriesByStatus(entries, paneOrder)
	default:
		groups = s.groupAgentEntriesByTime(entries, paneOrder)
	}

	// One Tab stop for the whole list; ↑/↓ walk the rows, ←/→ fold and unfold
	// a group or a parent's sub-agents / nested server (list_nav.go).
	s.navList(c, &s.nav.agents, false, ui.Column(c).FillWidth(), func() {
		s.agentGroupItems(c, groups, dupProjects)
	})
	if s.sidebarHistoryHasMore {
		more := ui.ButtonBase(c.Key("sidebar-history-more")).FillWidth().Height(24).Radius(6).
			Padding(0, agentCardPadX).AlignItems(ui.Center).FocusRing(false).Label("Show more sessions")
		if more.Hovered() {
			more.Background(c.Theme().SurfaceHover)
		}
		more.Transition(rowFade)
		more.Children(func() {
			ui.Text(c, "Show more…").FontSize(Typography().Micro).TextColor(c.Theme().TextMuted).SingleLine().PassThrough()
		})
		if more.Clicked() {
			if s.sidebarWorkspace != "" {
				s.showHistoryScope(false)
			} else {
				s.showHistoryScope(true)
			}
		}
	}
}

// agentGroupItems draws the grouped list: Time (Working first), Workspace, or
// Status headers, with foldable sections. Under Workspace mode, hover on the
// group header shows "+" to start a new Pane in that project (2026-11-02).
func (s *Shell) agentGroupItems(c *ui.Context, groups []agentGroup, dupProjects map[string]bool) {
	s.ensureLaunchKinds() // the group "+" starts the kind last used, as ⌘T does
	isWorkspaceMode := s.agentsSortMode() == agentSortWorkspace
	hideProject := isWorkspaceMode || s.sidebarWorkspace != ""
	for _, group := range groups {
		groupRoot, groupCWD := "", ""
		if isWorkspaceMode {
			for _, entry := range group.Entries {
				if entry.Card == nil {
					continue
				}
				if root := s.agentGitRoot(*entry.Card); root != "" {
					groupRoot, groupCWD = root, s.agentCWD(*entry.Card)
					break
				}
			}
		}
		foldKey := agentFoldKey("group", group.Key)
		groupFolded := group.Name != "" && s.foldedAgents[foldKey]
		if group.Name != "" {
			t := c.Theme()
			project := group.Project
			groupCards := group.liveCards()
			ui.Box(c.Key("agent-group-gap:" + group.Key)).Height(5).Shrink(0)
			head := ui.ButtonBase(c.Key("agent-group:"+group.Key)).FillWidth().Height(24).Radius(treeRowRadius).
				Padding(0, agentCardPadX, 0, 2).Gap(4).AlignItems(ui.Center).FocusRing(false).Label("Toggle " + group.Name)
			switch {
			case s.nav.agents.showsCursor(head):
				head.Background(designTokens(t.Dark).SidebarSelect)
			case head.Hovered():
				head.Background(t.SurfaceHover)
			}
			head.Transition(rowFade)
			if s.nav.agents.row(c, head, navRow{Key: "agent-group:" + group.Key, Section: true, Folder: true, Expanded: !groupFolded}) {
				s.toggleAgentFold(foldKey)
			}
			head.Children(func() {
				treeChevron(c, true, !groupFolded, t.TextMuted)
				ui.Text(c, group.Name).FontSize(Typography().Micro).
					TextColor(t.TextMuted.Alpha(0.75)).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).PassThrough()
				resting := func() {
					switch {
					case groupFolded:
						ui.Text(c, itoa(len(group.Entries))).FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine().Shrink(0).PassThrough()
						if group.State != agent.OpUnknown {
							statusIndicator(c, group.State)
						} else if len(groupCards) > 0 {
							statusIndicator(c, groupIndicatorState(groupCards, s.clock()))
						}
					case isWorkspaceMode && groupRoot != "":
						branch, adds, dels, files, ok := s.gitMetaForCWD(groupCWD)
						gitFactsView(c, branch, adds, dels, files, ok)
					default:
						ui.Text(c, itoa(len(group.Entries))).FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine().Shrink(0).PassThrough()
						if group.State != agent.OpUnknown {
							statusIndicator(c, group.State)
						} else if len(groupCards) > 0 {
							statusIndicator(c, groupIndicatorState(groupCards, s.clock()))
						}
					}
				}
				if project == nil {
					resting()
					return
				}
				// The "+" is the kind menu. Its button is built on every frame — the glyph's size under
				// the pointer, no width at rest — so the item chosen from the popup (the pointer is on
				// the popup, not the row) still reaches it, and what the row shows at rest stays a
				// plain label that toggles the fold.
				hovered := head.Hovered()
				if !hovered {
					resting()
				}
				w := float32(0)
				if hovered {
					w = gorexRowBtn
				}
				slot := tipped(c, ui.ButtonBase(c.Key("agent-group-add:"+group.Key)).Size(w, gorexRowBtn).Shrink(0).
					Radius(iconButtonRadius(gorexRowBtn)).Center().FocusRing(false).Label("New Pane in "+group.Name), "New Pane in "+group.Name)
				slot.Menu(func(m *ui.Menu) { s.newTabMenu(m, *project) })
				if hovered && slot.Hovered() {
					slot.Background(t.SurfaceHover)
				}
				slot.Children(func() {
					if hovered {
						ui.Icon(c, iconPlus).FontSize(gorexRowGlyph).TextColor(t.TextMuted)
					}
				})
			})
			head.ContextMenu(func(m *ui.Menu) {
				if m.Item("Fold All Groups").Chosen() {
					s.setAgentFolds(groups, "group", true)
				}
				if m.Item("Unfold All Groups").Chosen() {
					s.setAgentFolds(groups, "group", false)
				}
				m.Separator()
				if m.Item("Fold All Sub-agents").Chosen() {
					s.setAgentFolds(groups, "sub", true)
				}
				if m.Item("Unfold All Sub-agents").Chosen() {
					s.setAgentFolds(groups, "sub", false)
				}
				m.Separator()
				if m.Item("Fold All Services").Chosen() {
					s.setAgentFolds(groups, "svc", true)
				}
				if m.Item("Unfold All Services").Chosen() {
					s.setAgentFolds(groups, "svc", false)
				}
			})
			if head.Clicked() {
				s.toggleAgentFold(foldKey)
			}
		}
		if groupFolded {
			continue
		}
		for _, entry := range group.Entries {
			if entry.Card != nil {
				s.agentCardItem(c, *entry.Card, dupProjects, hideProject, groupRoot)
			} else if entry.History != nil {
				s.historyAgentItem(c, *entry.History, hideProject)
			}
		}
	}
}

// agentCardItem draws one Agent card row and its wiring: keyboard row, click
// (to the pane's remembered surface), context menu and the nested sub-agent /
// server rows. hideProject hides the project label under a Workspace group or
// single-workspace filter; groupRoot is the group's shared repository root,
// whose git facts the group label already carries.
func (s *Shell) agentCardItem(c *ui.Context, card agent.AgentCardModel, dupProjects map[string]bool, hideProject bool, groupRoot string) {
	label, _ := agentCardLabel(card, dupProjects)
	selected := card.PaneID != "" && card.PaneID == s.selectedPaneID
	row := s.agentCardRow(c, card, selected, dupProjects, hideProject, hideProject && groupRoot != "" && s.agentGitRoot(card) == groupRoot, func() {
		s.agentReviewAction(c, card, nil)
	})
	subKey := subagentFoldKey(card)
	_, hasSvc := s.hasCardService(card)
	hasFolder := len(card.Subagents) > 0 || hasSvc
	isExpanded := (len(card.Subagents) > 0 && !s.subagentsFolded(card, time.Now())) || (hasSvc && s.agentServiceExpanded(card))
	if s.nav.agents.row(c, row, navRow{Key: "agent:" + strings.TrimPrefix(subKey, "sub:"), Folder: hasFolder, Expanded: isExpanded}) {
		if isExpanded {
			if len(card.Subagents) > 0 {
				if s.foldedAgents == nil {
					s.foldedAgents = map[string]bool{}
				}
				s.foldedAgents[subagentFoldKey(card)] = true
			}
			if hasSvc && s.expandedAgentServices != nil {
				delete(s.expandedAgentServices, serviceFoldKey(card))
			}
		} else {
			if len(card.Subagents) > 0 {
				if s.foldedAgents == nil {
					s.foldedAgents = map[string]bool{}
				}
				s.foldedAgents[subagentFoldKey(card)] = false
			}
			if hasSvc {
				if s.expandedAgentServices == nil {
					s.expandedAgentServices = map[string]bool{}
				}
				s.expandedAgentServices[serviceFoldKey(card)] = true
			}
		}
	}
	row.FocusRing(false)
	if s.nav.agents.showsCursor(row) || row.Focused() {
		row.Background(designTokens(c.Theme().Dark).SidebarSelect)
	}
	if row.Clicked() {
		// N19 #4: a sidebar Agent click jumps straight to the pane's
		// remembered surface (Chat or Terminal) instead of the detail
		// popover; the popover stays on the tray and header entry
		// points.
		s.openAgentFromSidebar(card)
	}
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item("Open Chat").Chosen() {
			s.openChat(card)
		}
		if card.PaneID != "" {
			s.paneOverflowItems(m, card.PaneID, label)
		}
		if hasSvc {
			m.Separator()
			svcLabel := "Show Service"
			if s.agentServiceExpanded(card) {
				svcLabel = "Hide Service"
			}
			if m.Item(svcLabel).Chosen() {
				s.toggleAgentServiceFold(card)
			}
		}
		if card.ReviewPending {
			m.Separator()
			if m.Item("Mark Reviewed").Chosen() {
				s.markAgentReviewed(card.Key)
			}
		}
	})
	// Sub-agents and expanded servers hang under the agent that spawned them.
	s.nestedSubagentRows(c, card, &s.nav.agents,
		func(sub history.Subagent) { s.openSubagentDrawer(card, sub) },
		func() { s.openChat(card) },
		nil)
}

// openHistoryAgentFromSidebar opens a history row from the sidebar Agents
// timeline: if the session is already open in a live pane, jump straight to
// that panel; otherwise open its read-only detail page so the user can browse
// the transcript and optionally choose to continue it.
func (s *Shell) openHistoryAgentFromSidebar(meta history.SessionMeta) {
	if live, ok := s.liveSessionFor(meta); ok {
		s.goToPane(live.PaneID)
		return
	}
	s.router.Push("/history/" + meta.Key)
}

// historyAgentItem renders one closed historical conversation in the sidebar
// Agents timeline. Left click opens its detail view (or live panel if already
// running); the context menu also offers Continue, Continue in another Agent,
// and Move to Trash.
func (s *Shell) historyAgentItem(c *ui.Context, summary history.SessionSummary, hideProject bool) {
	meta := summary.Meta
	row := s.historyAgentRow(c, summary, hideProject)
	if s.nav.agents.row(c, row, navRow{Key: "hist:" + meta.Key}) {
		s.openHistoryAgentFromSidebar(meta)
	}
	row.FocusRing(false)
	if s.nav.agents.showsCursor(row) || row.Focused() {
		row.Background(designTokens(c.Theme().Dark).SidebarSelect)
	}
	if row.Clicked() {
		s.openHistoryAgentFromSidebar(meta)
	}
	row.ContextMenu(func(m *ui.Menu) {
		s.continueMenuItems(m, meta)
		m.Separator()
		if m.Item("View Transcript").Chosen() {
			s.router.Push("/history/" + meta.Key)
		}
		if s.hist.trash != nil {
			m.Separator()
			if m.Item("Move to Trash").Chosen() {
				s.moveSessionsToTrash([]history.SessionMeta{meta})
			}
		}
	})
}

// agentGroup is one group of entries in the sidebar Agents list (grouped by
// Time with Working first, Workspace, or Status).
type agentGroup struct {
	Key     string
	Name    string
	Entries []sidebarAgentEntry
	Project *herdr.Project
	State   agent.OperationalState
}

func (g agentGroup) liveCards() []agent.AgentCardModel {
	var cards []agent.AgentCardModel
	for _, entry := range g.Entries {
		if entry.Card != nil {
			cards = append(cards, *entry.Card)
		}
	}
	return cards
}

// groupAgentCards splits cards by Workspace; retained for backward compatibility.
func groupAgentCards(cards []agent.AgentCardModel) []agentGroup {
	var groups []agentGroup
	at := map[string]int{}
	for _, card := range cards {
		c := card
		key := card.ProjectID
		i, ok := at[key]
		if !ok {
			i = len(groups)
			at[key] = i
			groups = append(groups, agentGroup{Key: key, Name: card.ProjectName})
		}
		groups[i].Entries = append(groups[i].Entries, sidebarAgentEntry{Card: &c})
	}
	return groups
}

// agentSortMode is the sidebar Agents list's grouping mode (settings.Session.
// AgentsSort).
type agentSortMode string

const (
	agentSortTime      agentSortMode = "time"
	agentSortWorkspace agentSortMode = "workspace"
	agentSortGroup     agentSortMode = "group" // alias / backward compatibility
	agentSortStatus    agentSortMode = "status"
)

// agentSortModes is the sort menu's grouping rows, in menu order.
var agentSortModes = []struct {
	Mode  agentSortMode
	Label string
}{
	{agentSortTime, "By Time"},
	{agentSortWorkspace, "By Workspace"},
	{agentSortStatus, "By Status"},
}

// normalizeAgentSort maps a stored sort onto a mode; empty or unknown reads as
// the default (By Time, with Working pinned first).
func normalizeAgentSort(v string) agentSortMode {
	switch agentSortMode(v) {
	case agentSortWorkspace, agentSortGroup:
		return agentSortWorkspace
	case agentSortStatus:
		return agentSortStatus
	case agentSortTime, "":
		return agentSortTime
	}
	return agentSortTime
}

func (s *Shell) agentsSortMode() agentSortMode { return normalizeAgentSort(s.agentsSort) }

func (s *Shell) setAgentsSort(mode agentSortMode) { s.agentsSort = string(mode) }

// agentSortMenu fills both of the Agents header's menus — the hover sort
// icon's dropdown and the header's right-click menu; the checked row is the
// current grouping mode, followed by an orthogonal toggle for sorting by updated time.
func (s *Shell) agentSortMenu(m *ui.Menu) {
	for _, opt := range agentSortModes {
		if m.Item(opt.Label).Checked(s.agentsSortMode() == opt.Mode).Chosen() {
			s.setAgentsSort(opt.Mode)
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

// paneOrderMap builds a stable index for all panes based on their spatial
// and hierarchical layout (Workspace -> Tab -> LayoutPane).
func (s *Shell) paneOrderMap() map[string]int {
	order := make(map[string]int, len(s.projection.Panes))
	idx := 0
	for _, prj := range s.projection.Projects {
		for _, tab := range tabsForProject(s.projection, prj.ID) {
			panes := panesForTab(s.projection, tab.ID)
			sortPanesByLayout(s.projection, tab.ID, panes)
			for _, p := range panes {
				if _, ok := order[p.ID]; !ok {
					order[p.ID] = idx
					idx++
				}
			}
		}
	}
	for _, p := range s.projection.Panes {
		if _, ok := order[p.ID]; !ok {
			order[p.ID] = idx
			idx++
		}
	}
	for _, a := range s.projection.Agents {
		if a.PaneID != "" {
			if _, ok := order[a.PaneID]; !ok {
				order[a.PaneID] = idx
				idx++
			}
		}
	}
	return order
}

// compareCardsByPaneOrder orders cards by the index of their owning pane,
// falling back to title and key for deterministic tie-breaking.
func compareCardsByPaneOrder(a, b agent.AgentCardModel, order map[string]int) int {
	idxA, okA := order[a.PaneID]
	idxB, okB := order[b.PaneID]
	switch {
	case okA && okB:
		if idxA != idxB {
			return idxA - idxB
		}
	case okA && !okB:
		return -1
	case !okA && okB:
		return 1
	}
	if a.Title != b.Title {
		if a.Title < b.Title {
			return -1
		}
		return 1
	}
	if a.Key.TerminalID < b.Key.TerminalID {
		return -1
	}
	if a.Key.TerminalID > b.Key.TerminalID {
		return 1
	}
	return 0
}

// compareCardsByTime orders cards chronologically by LastActive.
func compareCardsByTime(a, b agent.AgentCardModel, ascending bool) int {
	if a.LastActive.IsZero() && b.LastActive.IsZero() {
		return 0
	}
	if a.LastActive.IsZero() {
		return 1
	}
	if b.LastActive.IsZero() {
		return -1
	}
	if ascending {
		switch {
		case a.LastActive.Before(b.LastActive):
			return -1
		case a.LastActive.After(b.LastActive):
			return 1
		default:
			return 0
		}
	}
	switch {
	case a.LastActive.After(b.LastActive):
		return -1
	case a.LastActive.Before(b.LastActive):
		return 1
	default:
		return 0
	}
}

func (s *Shell) entryUpdatedAt(e sidebarAgentEntry) time.Time {
	if at := e.updatedAt(); !at.IsZero() {
		return at
	}
	if e.Card != nil {
		return s.workbench.firstSeen[e.Card.Key]
	}
	return time.Time{}
}

// compareEntriesByTime orders entries chronologically by updatedAt.
func compareEntriesByTime(a, b sidebarAgentEntry, ascending bool, atFn func(sidebarAgentEntry) time.Time) int {
	atA, atB := atFn(a), atFn(b)
	if atA.IsZero() && atB.IsZero() {
		return 0
	}
	if atA.IsZero() {
		return 1
	}
	if atB.IsZero() {
		return -1
	}
	if ascending {
		switch {
		case atA.Before(atB):
			return -1
		case atA.After(atB):
			return 1
		default:
			return 0
		}
	}
	switch {
	case atA.After(atB):
		return -1
	case atA.Before(atB):
		return 1
	default:
		return 0
	}
}

// compareEntriesByPaneOrder orders live entries by their owning pane index
// ahead of closed history entries (which fall back to newest-first time).
func compareEntriesByPaneOrder(a, b sidebarAgentEntry, order map[string]int) int {
	switch {
	case a.Card != nil && b.Card != nil:
		return compareCardsByPaneOrder(*a.Card, *b.Card, order)
	case a.Card != nil && b.Card == nil:
		return -1
	case a.Card == nil && b.Card != nil:
		return 1
	}
	if c := compareEntriesByTime(a, b, false, sidebarAgentEntry.updatedAt); c != 0 {
		return c
	}
	return strings.Compare(a.tieKey(), b.tieKey())
}

// sortGroupEntries orders entries within a single group according to the
// active sort mode.
func (s *Shell) sortGroupEntries(entries []sidebarAgentEntry, paneOrder map[string]int, defaultByTime bool) {
	useTime := s.agentsSortByTime || defaultByTime
	asc := s.agentsSortByTime && s.agentsSortAscending
	if useTime {
		slices.SortStableFunc(entries, func(a, b sidebarAgentEntry) int {
			if c := compareEntriesByTime(a, b, asc, s.entryUpdatedAt); c != 0 {
				return c
			}
			return compareEntriesByPaneOrder(a, b, paneOrder)
		})
	} else {
		slices.SortStableFunc(entries, func(a, b sidebarAgentEntry) int {
			return compareEntriesByPaneOrder(a, b, paneOrder)
		})
	}
}

// groupAgentEntriesByWorkspace partitions live + history entries by Workspace.
func (s *Shell) groupAgentEntriesByWorkspace(entries []sidebarAgentEntry, paneOrder map[string]int) []agentGroup {
	groupsByKey := make(map[string]*agentGroup)
	var keysInOrder []string
	// Map cleaned project CWD -> ProjectID so history entries join their
	// matching live workspace group.
	cwdToProjectID := map[string]string{}
	for _, prj := range s.projection.Projects {
		if cwd := cleanWorkspaceFilter(prj.CWD); cwd != "" {
			cwdToProjectID[cwd] = prj.ID
		}
	}
	for _, entry := range entries {
		var key, name string
		if entry.Card != nil {
			key = entry.Card.ProjectID
			name = entry.Card.ProjectName
		} else if entry.History != nil {
			cleanPath := cleanWorkspaceFilter(entry.History.Meta.ProjectPath)
			if pid, ok := cwdToProjectID[cleanPath]; ok {
				key = pid
			} else if cleanPath != "" {
				key = "path:" + cleanPath
			}
			name = entry.projectName()
		}
		g, exists := groupsByKey[key]
		if !exists {
			if name == "" {
				name = "Workspace"
			}
			g = &agentGroup{Key: key, Name: name}
			groupsByKey[key] = g
			keysInOrder = append(keysInOrder, key)
		}
		g.Entries = append(g.Entries, entry)
	}

	for _, g := range groupsByKey {
		s.sortGroupEntries(g.Entries, paneOrder, false)
	}

	groups := make([]agentGroup, 0, len(keysInOrder))
	for _, k := range keysInOrder {
		g := *groupsByKey[k]
		g.Project = s.groupProject(g)
		groups = append(groups, g)
	}

	if s.agentsSortByTime {
		slices.SortStableFunc(groups, func(a, b agentGroup) int {
			if len(a.Entries) == 0 || len(b.Entries) == 0 {
				return len(b.Entries) - len(a.Entries)
			}
			return compareEntriesByTime(a.Entries[0], b.Entries[0], s.agentsSortAscending, s.entryUpdatedAt)
		})
	} else {
		slices.SortStableFunc(groups, func(a, b agentGroup) int {
			if len(a.Entries) == 0 || len(b.Entries) == 0 {
				return len(b.Entries) - len(a.Entries)
			}
			return compareEntriesByPaneOrder(a.Entries[0], b.Entries[0], paneOrder)
		})
	}

	return groups
}

// groupAgentEntriesByTime partitions live + history entries into timeline
// buckets: Working (strictly live cards where card.Working() is true, always
// pinned first), followed by Today, Yesterday, Last 7 Days, Earlier.
func (s *Shell) groupAgentEntriesByTime(entries []sidebarAgentEntry, paneOrder map[string]int) []agentGroup {
	now := s.clock().Local()
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()) }
	nowDay := day(now)

	var working []sidebarAgentEntry
	buckets := map[string][]sidebarAgentEntry{
		"time:today":     nil,
		"time:yesterday": nil,
		"time:week":      nil,
		"time:earlier":   nil,
	}

	for _, entry := range entries {
		if entry.Card != nil && entry.Card.Working() {
			working = append(working, entry)
			continue
		}
		at := s.entryUpdatedAt(entry)
		if at.IsZero() && entry.isLive() {
			at = now
		}
		if at.IsZero() {
			buckets["time:earlier"] = append(buckets["time:earlier"], entry)
			continue
		}
		localAt := at.Local()
		days := int(nowDay.Sub(day(localAt)).Hours()/24 + 0.5)
		switch {
		case days <= 0:
			buckets["time:today"] = append(buckets["time:today"], entry)
		case days == 1:
			buckets["time:yesterday"] = append(buckets["time:yesterday"], entry)
		case days < 7:
			buckets["time:week"] = append(buckets["time:week"], entry)
		default:
			buckets["time:earlier"] = append(buckets["time:earlier"], entry)
		}
	}

	var groups []agentGroup
	if len(working) > 0 {
		s.sortGroupEntries(working, paneOrder, true)
		groups = append(groups, agentGroup{
			Key:     "time:working",
			Name:    "Working",
			Entries: working,
			State:   agent.OpWorking,
		})
	}

	defs := []struct {
		Key   string
		Label string
	}{
		{"time:today", "Today"},
		{"time:yesterday", "Yesterday"},
		{"time:week", "Last 7 Days"},
		{"time:earlier", "Earlier"},
	}

	if s.agentsSortByTime && s.agentsSortAscending {
		defs = []struct {
			Key   string
			Label string
		}{
			{"time:earlier", "Earlier"},
			{"time:week", "Last 7 Days"},
			{"time:yesterday", "Yesterday"},
			{"time:today", "Today"},
		}
	}

	for _, def := range defs {
		bEntries := buckets[def.Key]
		if len(bEntries) == 0 {
			continue
		}
		s.sortGroupEntries(bEntries, paneOrder, true)
		if def.Key == "time:earlier" {
			// Keep still-open (live) Agents ahead of closed history sessions
			// inside Earlier so older active Agents are never buried below
			// closed history rows.
			slices.SortStableFunc(bEntries, func(a, b sidebarAgentEntry) int {
				if a.isLive() != b.isLive() {
					if a.isLive() {
						return -1
					}
					return 1
				}
				return 0
			})
		}
		groups = append(groups, agentGroup{
			Key:     def.Key,
			Name:    def.Label,
			Entries: bEntries,
		})
	}
	return groups
}

// agentCardStatusState maps an agent card onto its status group bucket.
func agentCardStatusState(card agent.AgentCardModel) (key string, label string, state agent.OperationalState) {
	switch {
	case card.Attention == agent.OpNeedsAttention || card.RuntimePhase == agent.PhaseBlocked || card.RuntimePhase == agent.PhaseFailed:
		return "status:attention", "Needs Attention", agent.OpNeedsAttention
	case card.Working():
		return "status:working", "Working", agent.OpWorking
	case card.ReviewPending || card.Attention == agent.OpReadyForReview:
		return "status:review", "Ready for Review", agent.OpReadyForReview
	case card.Attention == agent.OpResolved:
		return "status:resolved", "Resolved", agent.OpResolved
	default:
		return "status:idle", "Idle", agent.OpIdle
	}
}

// groupAgentEntriesByStatus partitions live cards by their operational state
// and places closed historical sessions in a trailing History bucket.
func (s *Shell) groupAgentEntriesByStatus(entries []sidebarAgentEntry, paneOrder map[string]int) []agentGroup {
	buckets := map[string][]sidebarAgentEntry{}
	for _, entry := range entries {
		if entry.Card != nil {
			k, _, _ := agentCardStatusState(*entry.Card)
			buckets[k] = append(buckets[k], entry)
		} else {
			buckets["status:history"] = append(buckets["status:history"], entry)
		}
	}

	defs := []struct {
		Key   string
		Label string
		State agent.OperationalState
	}{
		{"status:attention", "Needs Attention", agent.OpNeedsAttention},
		{"status:working", "Working", agent.OpWorking},
		{"status:review", "Ready for Review", agent.OpReadyForReview},
		{"status:idle", "Idle", agent.OpIdle},
		{"status:resolved", "Resolved", agent.OpResolved},
		{"status:history", "History", agent.OpUnknown},
	}

	var groups []agentGroup
	for _, def := range defs {
		bEntries := buckets[def.Key]
		if len(bEntries) == 0 {
			continue
		}
		s.sortGroupEntries(bEntries, paneOrder, def.Key == "status:history")
		groups = append(groups, agentGroup{
			Key:     def.Key,
			Name:    def.Label,
			Entries: bEntries,
			State:   def.State,
		})
	}
	return groups
}

// agentCardsByTime orders the cards by when they last worked, newest first;
// unknown instants sink, ties keep the directory's stable order.
func agentCardsByTime(cards []agent.AgentCardModel) []agent.AgentCardModel {
	out := append([]agent.AgentCardModel(nil), cards...)
	slices.SortStableFunc(out, func(a, b agent.AgentCardModel) int {
		switch {
		case a.LastActive.After(b.LastActive):
			return -1
		case a.LastActive.Before(b.LastActive):
			return 1
		}
		return 0
	})
	return out
}

// groupProject resolves a group's Herdr Workspace from the live projection;
// nil when the runtime no longer reports it — then the group carries no "+".
func (s *Shell) groupProject(group agentGroup) *herdr.Project {
	for i := range s.projection.Projects {
		if s.projection.Projects[i].ID == group.Key {
			return &s.projection.Projects[i]
		}
	}
	return nil
}

func (s *Shell) handleSidebarSelection(selected string) {
	kind, id, ok := strings.Cut(selected, ":")
	if !ok || id == "" {
		return
	}
	// No bare workspace push beside the selection: selectProject/selectTab/
	// selectPane record the landing as /workspace?pane=… themselves, so a
	// row click is one history entry, not two.
	switch kind {
	case "instance":
		s.openInstance(id)
	case "project":
		s.selectProject(id)
	case "tab":
		s.selectTab(id)
	case "pane", "agent":
		s.selectPane(id)
	case "recent":
		s.router.Push("/history/" + id)
	}
}

// clearSidebarSelectionOnHostedPage keeps the Workspace tree from holding a
// selection while a page that shares it is up (treeHostedPage): the page is
// not that Workspace, and a tree row can only fire its click when it is not
// already the selected one — so leaving the page by clicking the Workspace you
// came from works.
func (s *Shell) clearSidebarSelectionOnHostedPage() {
	if treeHostedPage(s.router.Path()) {
		s.selected = ""
	}
}
