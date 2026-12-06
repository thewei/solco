package nativeui

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/herdr"
)

/**
 * [INPUT]: 依赖 mygo/ui 的 ScrollHorizontal/ScrollState（滚动与跟随选中）、Herdr 投影的 Tab/Pane、project_tree 的 tabRowMark/liveAgentStatus/tabMenuItems、service_index 的 sidebarActivity 汇总、status_indicator 的状态槽位、gorex_style 的 chip 面
 * [OUTPUT]: 对外提供 Shell.tabsInTitleBar（设置开关的读法）、Shell.resolveTabDisplay / Shell.focusedPaneForTab / Shell.paneRunningLabel（跟随 Tab 聚焦 Pane 的运行脚本/应用名称、目录后缀与状态投影，Tab 条/树/面包屑共用）、Shell.titlebarTabs（当前 Workspace 的 Tab 清单模型，纯数据）、Shell.tabBarRow（标题栏浏览器式 Tab 条：每个 Tab 一枚 chip——品牌图/标题/状态槽位/悬停关闭，拥挤时等宽收缩到仅图标+状态、悬停信息卡、All Tabs ▾ 菜单、chip 拖拽：两端各 25% 排序走 reorderTree→tab.move、中段 50% 并入该 Tab 走 mergeTabs，过了地板才滚动+‹ ›，末尾 + 新建）
 * [POS]: 设置「Show Tabs in Sidebar」关闭时占据面包屑位置的 Tab 条（2026-10-30 用户拍板，design: designs/agent-surfaces，Flat 样式——与面包屑 ghost chip 同族）；Tab 仍是 Herdr 的 Tab：点击走 selectTab、关闭走同一个 close-tab 确认、新建走 newProjectTab，没有第二套 Tab 状态；此时侧栏 Workspace 树只列 Workspace
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// tabsInTitleBar reports the Show Tabs in Sidebar switch turned off.
func (s *Shell) tabsInTitleBar() bool { return s.settings.General.TabsInTitleBar() }

// titlebarTab is one chip of the bar: everything the chip draws, resolved
// once from the live projection.
type titlebarTab struct {
	ID       string
	Label    string
	Dir      string
	Mark     visualMark
	Selected bool
	Panes    int
	Tone     StatusTone
	Detail   string
	HasState bool
	Service  bool
	Keys     []string // the Select Tab shortcut as keycaps; nil past the ninth Tab
}

type tabDisplaySpec struct {
	Label    string
	Dir      string
	Mark     visualMark
	Tone     StatusTone
	Detail   string
	HasState bool
	Service  bool
	FromBusy bool
}

// focusedPaneForTab returns the Pane currently focused inside tab: the window's
// selectedPaneID when tab is active, else Herdr's per-tab layout FocusedPaneID,
// falling back to projection focus or the first Pane.
func (s *Shell) focusedPaneForTab(tab herdr.Tab, panes []herdr.Pane) *herdr.Pane {
	if len(panes) == 0 {
		return nil
	}
	pick := func(id string) *herdr.Pane {
		if id == "" {
			return nil
		}
		for i := range panes {
			if panes[i].ID == id {
				return &panes[i]
			}
		}
		return nil
	}
	if tab.ID == s.selectedTabID {
		if p := pick(s.selectedPaneID); p != nil {
			return p
		}
	}
	if tab.ID == s.sidePanel.termTabID && s.sidePanelTerminalVisible() {
		if p := pick(s.sidePanel.termPaneID); p != nil {
			return p
		}
	}
	if layout, ok := layoutForTab(s.projection, tab.ID); ok {
		if p := pick(layout.FocusedPaneID); p != nil {
			return p
		}
	}
	if p := pick(s.projection.FocusedPaneID); p != nil {
		return p
	}
	for i := range panes {
		if panes[i].Focused {
			return &panes[i]
		}
	}
	return &panes[0]
}

// paneRunningLabel resolves a non-Agent Pane's concise running script/app name,
// tooltip detail, and whether an active foreground non-shell command is running.
func (s *Shell) paneRunningLabel(pane herdr.Pane) (name, detail string, running bool) {
	if s.paneShellIdle[pane.ID] {
		return "", "", false
	}
	busy, isBusy := s.paneBusyIndex[pane.ID]
	act, hasService := s.serviceIndex.Panes[pane.ID]
	if isBusy || hasService {
		if script := s.scriptPaneNames()[pane.ID]; script != "" {
			name = s.scriptTitleFor(script, pane.CWD)
		}
	}
	if name == "" && isBusy {
		name = firstText(s.busyOrigins[pane.ID], s.serviceOrigins[pane.ID], busy.Primary)
		if name == "" && len(busy.Procs) > 0 && !isShell(busy.Procs[0]) {
			name = procFriendlyName(busy.Procs[0])
		}
	}
	if name == "" && hasService && act.Proc != "" && !isShell(act.Proc) {
		name = firstText(s.serviceOrigins[pane.ID], procFriendlyName(act.Proc))
	}
	if isBusy && (len(busy.Procs) > 0 || busy.Primary != "" || busy.Detail != "") {
		running = true
		summary := firstText(name, busy.Primary, busy.Detail)
		if summary != "" {
			detail = "Running " + summary
			if busy.Detail != "" && busy.Detail != summary && busy.Detail != busy.Primary {
				detail += " (" + busy.Detail + ")"
			}
		}
	}
	return name, detail, running
}

func dirSuffixForCWD(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || cwd == "/" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && samePath(cwd, home) {
		return "~"
	}
	base := filepath.Base(filepath.Clean(cwd))
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return base
}

func withDirSuffix(cwd, label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return ""
	}
	suffix := dirSuffixForCWD(cwd)
	if suffix == "" || label == suffix || titleSpellsOutDir(label, cwd) || strings.HasSuffix(label, " · "+suffix) {
		return label
	}
	return label + " · " + suffix
}

// isKnownAgentProviderLabel reports whether label is an auto-assigned Agent
// launch display name (such as "Oh My Pi", "Claude Code", "Codex"). Once the
// Agent exits back to a bare shell, that label is stale and should fall back
// to the pane's directory / "Terminal".
func isKnownAgentProviderLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "oh my pi", "omp", "pi", "claude", "claude code", "codex",
		"cursor", "cursor agent", "grok", "grok build", "antigravity",
		"antigravity cli", "agy", "gemini", "gemini cli", "opencode",
		"copilot", "github copilot", "kiro", "kimi", "deepseek", "command code":
		return true
	default:
		return false
	}
}

func isDefaultTabLabel(tab herdr.Tab, focused *herdr.Pane) bool {
	l := strings.TrimSpace(tab.Label)
	if l == "" || l == "Tab" || l == tab.ID || l == "Terminal" || l == "Shell" || isShell(l) {
		return true
	}
	if focused != nil {
		if l == focused.ID || l == focused.TerminalID {
			return true
		}
		if focused.CWD != "" && titleSpellsOutDir(l, focused.CWD) {
			return true
		}
	}
	return false
}

func isDefaultPaneLabel(pane herdr.Pane) bool {
	l := strings.TrimSpace(pane.Label)
	return l == "" || l == pane.ID || l == pane.TerminalID || l == "Pane" || l == "Terminal" || l == "Shell" || isShell(l)
}

func (s *Shell) resolveTabDisplay(tab herdr.Tab, panes []herdr.Pane, activity map[string]sidebarActivity, dark bool, allowMultiPaneAgentTitle bool) tabDisplaySpec {
	focused := s.focusedPaneForTab(tab, panes)
	label := tab.Label
	dir := ""
	if focused != nil {
		if focused.CWD != "" {
			dir = shortDir(focused.CWD)
		}
		if a := s.paneAgent(focused.ID); a != nil {
			if len(panes) == 1 || allowMultiPaneAgentTitle {
				if title, ok := s.agentCardTitleForPane(focused.ID); ok {
					label = title
				} else if isDefaultTabLabel(tab, focused) {
					if a.Name != "" && !agent.IsGeneratedAgentName(a.Name, a.Kind) {
						label = a.Name
					} else if provider := agentProvider(a); provider != "" {
						label = provider.DisplayName()
					}
				}
			}
		} else if runName, _, _ := s.paneRunningLabel(*focused); runName != "" {
			label = withDirSuffix(focused.CWD, runName)
		} else if isDefaultTabLabel(tab, focused) || isKnownAgentProviderLabel(tab.Label) {
			customPaneLabel := ""
			customPaneCWD := focused.CWD
			if !isDefaultPaneLabel(*focused) && !isKnownAgentProviderLabel(focused.Label) && !titleSpellsOutDir(focused.Label, focused.CWD) {
				customPaneLabel = focused.Label
			} else if len(panes) > 1 {
				for _, p := range panes {
					if !isDefaultPaneLabel(p) && !isKnownAgentProviderLabel(p.Label) && !titleSpellsOutDir(p.Label, p.CWD) {
						customPaneLabel = p.Label
						customPaneCWD = p.CWD
						break
					}
				}
			}
			if customPaneLabel != "" {
				label = withDirSuffix(customPaneCWD, customPaneLabel)
			} else if suffix := dirSuffixForCWD(focused.CWD); suffix != "" {
				label = suffix
			} else if isKnownAgentProviderLabel(tab.Label) {
				label = "Terminal"
			}
		}
	}

	spec := treeRowSpec{Status: s.liveAgentStatus(tab.AgentStatus, panes), Activity: activity[tab.ID]}
	tone, detail, hasState := spec.indicator()
	service := spec.serviceSlot()
	fromBusy := false
	if focused != nil && s.paneAgent(focused.ID) == nil {
		if _, runDetail, isBusy := s.paneRunningLabel(*focused); isBusy && runDetail != "" {
			if !hasState || tone == ToneMuted {
				tone, detail, hasState, service, fromBusy = ToneWorking, runDetail, true, false, true
			} else {
				detail = joinDetails(detail, runDetail)
			}
		}
	}
	return tabDisplaySpec{
		Label: fallbackText(label, "Tab"), Dir: dir, Mark: s.tabRowMark(panes, dark),
		Tone: tone, Detail: detail, HasState: hasState, Service: service, FromBusy: fromBusy,
	}
}

// titlebarTabs lists the selected Workspace's Tabs in Herdr's order, each
// following its focused Pane's running script/app/agent and state.
func (s *Shell) titlebarTabs(dark bool) []titlebarTab {
	project := s.selectedProject()
	if project == nil {
		return nil
	}
	activity := buildSidebarActivity(s.projection, s.serviceIndex, s.paneShellIdle)
	tabs := tabsForProject(s.projection, project.ID)
	out := make([]titlebarTab, 0, len(tabs))
	for i, tab := range tabs {
		panes := panesForTab(s.projection, tab.ID)
		disp := s.resolveTabDisplay(tab, panes, activity, dark, true)
		out = append(out, titlebarTab{
			ID: tab.ID, Label: disp.Label, Dir: disp.Dir, Mark: disp.Mark,
			Selected: tab.ID == s.selectedTabID, Panes: len(panes),
			Tone: disp.Tone, Detail: disp.Detail, HasState: disp.HasState, Service: disp.Service,
			Keys: selectTabKeycaps(i+1, len(tabs)),
		})
	}
	return out
}

// selectTabKeycaps is the Select Tab shortcut of the nth of count Tabs: ⌥⌘n
// up to the eighth, ⌥⌘9 for the last when there are more than eight (Last
// Tab), none for the Tabs between.
func selectTabKeycaps(n, count int) []string {
	switch {
	case n < lastTab:
		return acceleratorKeycaps(selectTabAccelerator(n))
	case n == count:
		return acceleratorKeycaps(selectTabAccelerator(lastTab))
	}
	return nil
}

const (
	tabChipMaxWidth float32 = 180
	tabChipMinWidth float32 = 120
	// The selected chip is allowed more, so its title survives the state
	// slot and the close × that share its row (2026-10-30 UX audit 3).
	tabChipSelectedMinWidth float32 = 160
	tabChipSelectedMaxWidth float32 = 240
	tabScrollStep           float32 = 180
	tabRevealWindow                 = 1500 * time.Millisecond
	// Equal-width shrink (2026-11-02, designs/tab-strip, hybrid A+B): once the
	// natural chips no longer fit, every unselected chip gets the same width
	// down to the compact floor, where it keeps only the brand mark and the
	// state slot; below that the strip scrolls and the All Tabs menu is the
	// way to reach any Tab by name.
	tabChipCompactWidth float32 = 48
	tabChipCompactBelow float32 = 96
	tabStripGap         float32 = 2
	// tabStripReserve is what the bar's other controls (+ and ▾) take beside the
	// strip, with a margin: a strip that overshoots by even a few points grows
	// the ‹ › buttons and steals ~50 more.
	tabStripReserve float32 = 80
	// tabAllMenuSearchFrom is the Tab count from which the All Tabs menu carries a filter.
	tabAllMenuSearchFrom = 8
)

// tabStripPlan is how the strip lays its chips out for one width.
type tabStripPlan struct {
	Width    []float32 // per chip; 0 = natural (the min/max range)
	Compact  []bool    // icon + state only
	Shrunk   bool      // any chip is narrower than natural
	Overflow bool      // even the compact floor does not fit: the strip scrolls
}

// needsMenu reports a strip whose titles are no longer readable (a chip went
// icon-only, or the strip scrolls): only then is the All Tabs menu worth a
// button. Chips that merely truncate a long title do not need it.
func (p tabStripPlan) needsMenu() bool {
	if p.Overflow {
		return true
	}
	for _, compact := range p.Compact {
		if compact {
			return true
		}
	}
	return false
}

// planTabStrip decides the chip widths for avail points of strip room. An
// unknown width (the first frame) and a strip that fits at the widest chips
// keep every chip natural.
func planTabStrip(avail float32, tabs []titlebarTab) tabStripPlan {
	n := len(tabs)
	plan := tabStripPlan{Width: make([]float32, n), Compact: make([]bool, n)}
	selected := -1
	for i, tab := range tabs {
		if tab.Selected {
			selected = i
		}
	}
	others := n
	if selected >= 0 {
		others--
	}
	if avail <= 0 || others <= 0 {
		return plan
	}
	gaps := tabStripGap * float32(n-1)
	ideal := tabChipMaxWidth*float32(others) + gaps
	if selected >= 0 {
		ideal += tabChipSelectedMaxWidth
	}
	if ideal <= avail {
		return plan
	}
	plan.Shrunk = true
	w := (avail - gaps - tabChipSelectedMinWidth) / float32(others)
	w = float32(int(min(w, tabChipMaxWidth)))
	sel := tabChipSelectedMinWidth
	if w < tabChipCompactWidth {
		w = tabChipCompactWidth
		plan.Overflow = true
	} else {
		sel = min(tabChipSelectedMaxWidth, avail-gaps-w*float32(others))
		sel = max(sel, tabChipSelectedMinWidth)
	}
	for i := range tabs {
		if i == selected {
			plan.Width[i] = sel
			continue
		}
		plan.Width[i] = w
		plan.Compact[i] = w < tabChipCompactBelow
	}
	return plan
}

// tabTipSpec is the hover card of a chip, one fact per line: the full title,
// the Workspace with its pane count, and the state in words (a line the chip
// has no room to say, or no word for), plus the Select Tab keycaps.
func tabTipSpec(tab titlebarTab, workspace string) tipCardSpec {
	meta := itoa(max(tab.Panes, 1)) + " pane"
	if tab.Panes > 1 {
		meta += "s"
	}
	if tab.Dir != "" {
		meta = tab.Dir + " · " + meta
	}
	if workspace != "" {
		meta = workspace + " · " + meta
	}
	spec := tipCardSpec{Title: tab.Label, Meta: meta, Keys: tab.Keys}
	if tab.HasState && tab.Detail != "" {
		spec.State, spec.Tone, spec.HasTone = tab.Detail, tab.Tone, true
	}
	return spec
}

// tabBarRow draws the title-bar Tab strip and reports whether it drew one.
func (s *Shell) tabBarRow(c *ui.Context) bool {
	t := c.Theme()
	k := gorexColorsOf(t.Dark)
	tabs := s.titlebarTabs(t.Dark)
	project := s.selectedProject()
	if project == nil || len(tabs) == 0 {
		ui.Text(c, "Herdr").TextColor(t.TextMuted).Grow(1).SingleLine()
		return false
	}
	// The selected chip is revealed for a moment after it is chosen, not just
	// once: the strip's own ‹ › appear only once it overflows (narrowing it),
	// and state dots / brand marks land after the first frames, so a single
	// reveal ends with the chip's close × clipped.
	if s.tabBarSelected != s.selectedTabID {
		s.tabBarRevealUntil = time.Now().Add(tabRevealWindow)
	}
	s.tabBarSelected = s.selectedTabID
	selectionMoved := time.Now().Before(s.tabBarRevealUntil)

	bar := ui.Row(c).Grow(1).MinWidth(0).Gap(2).AlignItems(ui.Center)
	// The previous frame's width sizes this frame's chips; a change settles in
	// one frame.
	s.tabBarWidth = bar.Bounds().W
	plan := planTabStrip(s.tabBarWidth-tabStripReserve, tabs)
	bar.Children(func() {
		// The ‹ › exist only once the compact floor itself overflows: tied to
		// the scroll state they would shrink the strip, overflow it again and
		// keep themselves alive.
		overflowLeft := plan.Overflow && s.tabBarScroll.X > 1
		overflowRight := plan.Overflow && s.tabBarScroll.MaxX-s.tabBarScroll.X > 1
		if overflowLeft || overflowRight {
			scrollButton(c, k, iconChevronLeft, "Scroll Tabs Left", overflowLeft, func() {
				s.tabBarScroll.X = max(0, s.tabBarScroll.X-tabScrollStep)
			})
		}
		strip := ui.ScrollHorizontal(c).TrackScroll(&s.tabBarScroll).Height(Controls().RegularHeight).
			MinWidth(0).Shrink(1).Gap(2).AlignItems(ui.Center)
		strip.Children(func() {
			for i, tab := range tabs {
				s.tabChip(c, k, tab, selectionMoved && tab.Selected, plan.Width[i], plan.Compact[i])
			}
		})
		if overflowLeft || overflowRight {
			scrollButton(c, k, iconChevron, "Scroll Tabs Right", overflowRight, func() {
				s.tabBarScroll.X = min(s.tabBarScroll.MaxX, s.tabBarScroll.X+tabScrollStep)
			})
		}
		if plan.needsMenu() {
			s.allTabsControl(c, k, tabs)
		}
		s.newTabDropZone(c, k, *project)
	})
	return true
}

// scrollButton is the bar's ‹ / › : the shared small icon button while there
// is more to reach, the disabled face when the strip is at that end.
func scrollButton(c *ui.Context, k *gorexColors, glyph *ui.SVG, label string, can bool, move func()) {
	if !can {
		gorexIconButtonDisabled(c, k, glyph, label, label, gorexPaneBtn, gorexPaneGlyph)
		return
	}
	b := gorexIconButton(c, k, glyph, label, label, false, gorexPaneBtn, gorexPaneGlyph)
	if b.Clicked() {
		move()
	}
}

// tabChipMotion moves the strip as it changes: a new Tab opens its width in, a
// closed one folds away, the chips beside slide, and the chosen chip's resize
// and face ease instead of jumping.
var tabChipMotion = ui.ElementTransition{
	Duration: motionPanel,
	Enter:    &ui.Motion{Collapse: true},
	Exit:     &ui.Motion{Collapse: true},
}

// tabChip is one Tab: brand mark, title, the pane tally when it is split, the
// shared state slot, and a close × that shows under the pointer or on the
// selected chip. The selected chip keeps the neutral chip face. width is the
// strip plan's (0 = natural); a compact chip keeps only mark and state.
// Dragging a chip reorders it through the tree's own tab drop (Herdr
// tab.move, same Workspace only); the insertion bar shows on the half the
// pointer is over.
func (s *Shell) tabChip(c *ui.Context, k *gorexColors, tab titlebarTab, reveal bool, width float32, compact bool) {
	t := c.Theme()
	glyph := Controls().IconRegular
	minW, maxW := tabChipMinWidth, tabChipMaxWidth
	if tab.Selected {
		minW, maxW = tabChipSelectedMinWidth, tabChipSelectedMaxWidth
	}
	slot := ui.Row(c.Key("tabslot:" + tab.ID)).AlignItems(ui.Center).Shrink(0).Transition(tabChipMotion)
	drag := s.treeDragFor(treeNodeDrag{s.activeInstance, "tab", s.selectedProjectID, tab.ID})
	// The chips beside a dragged one make way: the half of the slot the pointer
	// is over opens a gap (the dragged chip's own ghost follows the pointer),
	// and the gap holds the insertion bar. The side is read from the chip's
	// own box, which the gap moves, so the gap cannot flip the side it opened on.
	var dragged treeNodeDrag
	var mergeOver bool // a dragged Pane or Tab would fold into this chip
	gapBefore, gapAfter := float32(0), float32(0)
	self := treeNodeDrag{s.activeInstance, "tab", s.selectedProjectID, tab.ID}
	// A drop frame no longer reports the drag as over: the zone of the last
	// hovering frame is the answer.
	insertBefore := s.tabDrop.id == tab.ID && s.tabDrop.before
	tabMerge := s.tabDrop.id == tab.ID && s.tabDrop.merge
	if drag != nil {
		if value, over := ui.DragOver[treeNodeDrag](slot); over {
			switch value.Kind {
			case "tab":
				if drag.Accept(value) {
					dragged = value
					// The pointer against where the chip rests, not where the open
					// gap pushed it: a gap before the chip slides the chip away from
					// the pointer, and judging by the moved chip would make a drag
					// to the right need an ever longer reach to land after it.
					// The middle of the chip folds the dragged Tab's Panes into it;
					// the outer quarters reorder.
					zone := s.tabZoneAt(slot, tab.ID, s.canMergeTabs(value, self))
					insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
					s.tabDrop = tabDropSide{id: tab.ID, before: insertBefore, merge: tabMerge}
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
				canSplit := s.canDropPaneToNewTab(value, s.selectedProjectID)
				if canSplit {
					dragged = value
					zone := s.tabZoneAt(slot, tab.ID, canMerge)
					insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
					s.tabDrop = tabDropSide{id: tab.ID, before: insertBefore, merge: tabMerge}
					switch zone {
					case tabZoneMerge:
						mergeOver = true
						s.armTabSpringLoad(tab.ID)
					case tabZoneBefore:
						gapBefore = tabChipGap
						if s.tabSpringTab == tab.ID {
							s.clearTabSpringLoad()
						}
					default:
						gapAfter = tabChipGap
						if s.tabSpringTab == tab.ID {
							s.clearTabSpringLoad()
						}
					}
				} else if canMerge {
					mergeOver = true
					s.armTabSpringLoad(tab.ID)
				}
			}
		} else {
			if s.tabDrop.id == tab.ID {
				s.tabDrop = tabDropSide{} // the pointer left this chip
			}
			if s.tabSpringTab == tab.ID {
				s.clearTabSpringLoad()
			}
		}
	}
	slot.Children(func() {
		before := s.tabGap(c, gapBefore, tab.ID+":before", insertBefore && dragged.ID != "")
		if s.tabGapBefore == nil {
			s.tabGapBefore = map[string]float32{}
		}
		s.tabGapBefore[tab.ID] = before.Bounds().W
		b := ui.ButtonBase(c.Key("tab:"+tab.ID)).
			Height(Controls().RegularHeight).
			Radius(Radius().Row).Padding(0, Spacing().S, 0, Spacing().M).Gap(Spacing().S).
			AlignItems(ui.Center).Label(tab.Label)
		if width > 0 {
			b.Width(width).MinWidth(width).MaxWidth(width).Shrink(0)
		} else {
			b.MinWidth(minW).MaxWidth(maxW).Shrink(0)
		}
		if compact {
			b.Padding(0, 0).Justify(ui.Center).Gap(4)
		}
		if s.tabRects == nil {
			s.tabRects = map[string]ui.Rect{}
		}
		s.tabRects[tab.ID] = b.Bounds() // last frame's box: the drop side is read against it
		gorexToggleFace(b, k, tab.Selected)
		// On the light ground the neutral chip is a grey on grey: the chosen
		// Tab wears the white chip with its soft lift instead (2026-11-08), the
		// same face as the panel's chosen segment.
		if tab.Selected && !t.Dark && s.contentGround(false) != s.tokens(false).Content {
			b.Background(t.Surface).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.12))
		}
		ink := t.TextMuted
		if tab.Selected || b.Hovered() {
			ink = t.Text
		}
		if reveal {
			b.ScrollIntoView()
		}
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
						if s.tabDrop.id != tab.ID {
							// Released with no hovering frame on this chip (a jump
							// straight onto it): read the zone from the release point.
							zone := s.tabZoneAt(slot, tab.ID, s.canMergeTabs(value, self))
							insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
						}
						if tabMerge {
							s.mergeTabs(value, self)
						} else {
							drag.Drop(value, insertBefore)
						}
						s.tabDrop = tabDropSide{}
					}
				case "pane":
					s.clearTabSpringLoad()
					s.draggingPaneID = ""
					canMerge := drag.Accept(value)
					canSplit := s.canDropPaneToNewTab(value, s.selectedProjectID)
					if canSplit {
						if s.tabDrop.id != tab.ID {
							zone := s.tabZoneAt(slot, tab.ID, canMerge)
							insertBefore, tabMerge = zone == tabZoneBefore, zone == tabZoneMerge
						}
						s.tabDrop = tabDropSide{}
						if tabMerge && canMerge {
							drag.Drop(value, false)
						} else {
							idx := tabInsertIndexForProject(s.projection, s.selectedProjectID, tab.ID, insertBefore)
							s.splitPaneToNewTabAt(value.ID, s.selectedProjectID, idx, false)
						}
					} else if canMerge {
						s.tabDrop = tabDropSide{}
						drag.Drop(value, false)
					}
				}
			}
		}
		b.Children(func() {
			if tab.Mark.svg != nil || tab.Mark.bmp != nil {
				ui.Box(c).Size(glyph, glyph).Shrink(0).PassThrough().Children(func() {
					markView(c, tab.Mark, glyph, ink)
				})
			} else if compact {
				ui.Text(c, firstLetter(tab.Label)).FontSize(Typography().Section).TextColor(ink).Shrink(0).PassThrough()
			}
			if !compact {
				ui.Text(c, tab.Label).FontSize(Typography().Section).TextColor(ink).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).Grow(1).PassThrough()
				if tab.Panes > 1 {
					ui.Text(c, itoa(tab.Panes)).Label(itoa(tab.Panes) + " panes").FontSize(Typography().Micro).
						TextColor(t.TextMuted).Shrink(0).PassThrough()
				}
			}
			if tab.HasState {
				if tab.Service {
					statusIndicatorService(c, tab.Tone, tab.Detail)
				} else {
					statusIndicatorTone(c, tab.Tone, tab.Detail)
				}
			}
			if !compact && (tab.Selected || b.Hovered()) {
				closeBtn := gorexIconButton(c, k, iconClose, "Close Tab", "Close Tab", false, gorexRowBtn, gorexRowGlyph)
				if closeBtn.Clicked() {
					s.closeTabChip(tab)
				}
			}
		})
		tippedCard(c, b, tabTipSpec(tab, s.workspaceLabel()))
		if b.Clicked() {
			if !tab.Selected {
				s.selectTab(tab.ID)
			} else if s.router.Path() != routeWorkspace {
				s.landSelectedPane()
			}
		}
		b.ContextMenu(func(m *ui.Menu) {
			if herdrTab := tabByID(s.projection, tab.ID); herdrTab != nil {
				s.tabMenuItems(m, *herdrTab)
			}
		})
		s.tabGap(c, gapAfter, tab.ID+":after", !insertBefore && dragged.ID != "")
	})
}

// tabZone is where a dragged Tab lands on a chip: ahead of it, folded into it,
// or after it.
type tabZone int

const (
	tabZoneBefore tabZone = iota
	tabZoneMerge
	tabZoneAfter
)

// tabMergeEdge is the share of a chip's width at each end that still means
// "reorder"; the middle (1 - 2*edge) means "merge into this Tab".
const tabMergeEdge float32 = 0.25

// tabZoneAt reads the pointer against the chip as it rests (the open gap that
// pushed it is taken back out). Without merge rights (another Workspace, a
// zoomed Tab) the chip is just two halves, as before.
func (s *Shell) tabZoneAt(slot ui.Element, id string, canMerge bool) tabZone {
	x, _, _ := slot.PointerPosition()
	rel := float32(0.5)
	if chip, ok := s.tabRects[id]; ok && chip.W > 0 {
		rel = (slot.Bounds().X + x - (chip.X - s.tabGapBefore[id])) / chip.W
	} else if w := slot.Bounds().W; w > 0 {
		rel = x / w
	}
	switch {
	case canMerge && rel < tabMergeEdge:
		return tabZoneBefore
	case canMerge && rel > 1-tabMergeEdge:
		return tabZoneAfter
	case canMerge:
		return tabZoneMerge
	case rel < 0.5:
		return tabZoneBefore
	}
	return tabZoneAfter
}

// tabSpringLoadDelay matches macOS Spring-loaded Folders: hovering a dragged
// Pane over another Tab chip for 500ms switches to that Tab so the user can
// drop directly onto a specific pane inside it.
const tabSpringLoadDelay = 500 * time.Millisecond

func (s *Shell) armTabSpringLoad(tabID string) {
	if tabID == "" || tabID == s.selectedTabID || s.tabSpringTab == tabID {
		return
	}
	s.clearTabSpringLoad()
	s.tabSpringTab = tabID
	s.tabSpringTimer = time.AfterFunc(tabSpringLoadDelay, func() {
		s.applyOnWindow(func() {
			if s.tabSpringTab != tabID {
				return
			}
			s.clearTabSpringLoad()
			s.selectTab(tabID)
		})
	})
}

func (s *Shell) clearTabSpringLoad() {
	if s.tabSpringTimer != nil {
		s.tabSpringTimer.Stop()
		s.tabSpringTimer = nil
	}
	s.tabSpringTab = ""
}

func (s *Shell) canDropPaneToNewTab(from treeNodeDrag, projectID string) bool {
	if s.loading || s.activeInstance == "" || projectID == "" ||
		from.Instance != s.activeInstance ||
		from.Kind != "pane" ||
		!paneBelongsToTab(s.projection, from.ID, from.ParentID) ||
		tabZoomed(s.projection, from.ParentID) {
		return false
	}
	srcTab := tabByID(s.projection, from.ParentID)
	if srcTab == nil {
		return false
	}
	// Within the same workspace, splitting a single-pane tab into a new tab is
	// a no-op; require at least two panes in the source tab.
	if srcTab.ProjectID == projectID && len(panesForTab(s.projection, from.ParentID)) <= 1 {
		return false
	}
	return true
}

// newTabDropZone hosts the + button and trailing empty bar space, accepting a
// dragged Pane to split it out into a brand-new Tab in the current Workspace.
func (s *Shell) newTabDropZone(c *ui.Context, k *gorexColors, project herdr.Project) {
	t := c.Theme()
	zone := ui.Row(c.Key("tabbar-new-tab-drop")).Grow(1).MinWidth(0).Height(Controls().RegularHeight).
		Gap(Spacing().XS).AlignItems(ui.Center)
	var paneOver bool
	if dragged, over := ui.DragOver[treeNodeDrag](zone); over && s.canDropPaneToNewTab(dragged, project.ID) {
		paneOver = true
	}
	if dragged, dropped := ui.Drop[treeNodeDrag](zone); dropped && s.canDropPaneToNewTab(dragged, project.ID) {
		s.clearTabSpringLoad()
		s.draggingPaneID = ""
		dest := treeNodeDrag{Instance: s.activeInstance, Kind: "project", ID: project.ID}
		if s.onReorder != nil {
			s.onReorder(dragged, dest, false)
		} else {
			s.splitPaneToNewTabAt(dragged.ID, project.ID, -1, false)
		}
	}
	zone.Children(func() {
		pillHost := ui.Row(c.Key("new-tab-drop-host")).Height(Controls().RegularHeight).AlignItems(ui.Center).Shrink(0)
		targetW := float32(0)
		if paneOver {
			targetW = 86
		}
		pillW := pillHost.Animate("w", targetW, dropGhostAnim)
		if pillW > 1 {
			pillHost.Children(func() {
				ui.Row(c.Key("new-tab-drop-pill")).Width(pillW).Height(Controls().RegularHeight-2).
					Padding(0, Spacing().S).Gap(Spacing().XS).Radius(Radius().Row).Clip().
					Justify(ui.Center).AlignItems(ui.Center).Background(t.Accent.Alpha(0.14)).
					Border(1.5, t.Accent).PassThrough().
					Children(func() {
						ui.Icon(c, iconPlus).FontSize(12).TextColor(t.Accent).PassThrough()
						ui.Text(c, "New Tab").FontSize(Typography().BodySmall).FontWeight(WeightSemibold).
							TextColor(t.Accent).SingleLine().PassThrough()
					})
			})
		} else {
			pillHost.Children(func() {
				s.newTabControl(c, k, project)
			})
		}
		ui.Box(c).Grow(1).MinWidth(0).PassThrough()
	})
}

// tabDropSide remembers which zone of a chip the dragged Tab hovers.
type tabDropSide struct {
	id     string
	before bool
	merge  bool // the middle of the chip: a dropped Tab folds into it
}

// tabChipGap is the room a dragged chip's drop opens beside its target.
const tabChipGap float32 = 28

// tabGap is the animated hole beside a chip: closed (0) it takes no room,
// open it holds the insertion bar.
func (s *Shell) tabGap(c *ui.Context, w float32, key string, bar bool) ui.Element {
	return s.tabGapWithHeight(c, w, Controls().RegularHeight, key, bar)
}

func (s *Shell) tabGapWithHeight(c *ui.Context, w, h float32, key string, bar bool) ui.Element {
	t := c.Theme()
	gap := ui.Box(c.Key("tabgap:" + key)).Width(w).Height(h).Shrink(0).PassThrough().Center().
		Transition(ui.ElementTransition{Size: true, Duration: motionRow})
	if w > 0 && bar {
		barH := max(h-8, 12)
		gap.Children(func() {
			ui.Box(c).Width(3).Height(barH).Radius(1.5).Background(t.Accent.Alpha(0.85)).PassThrough()
		})
	}
	return gap
}

// closeTabAction routes every Tab close entry (titlebar chip, sidebar tree,
// right panel tab bar, titlebar Actions menu, ⌘W) through one shared confirm
// dialog that warns when active or waiting agents live inside the Tab.
func (s *Shell) closeTabAction(tabID string) {
	if tabID == "" {
		return
	}
	body := "This closes the selected Herdr Tab and all Panes in it."
	active := 0
	for _, pane := range panesForTab(s.projection, tabID) {
		if a := s.paneAgent(pane.ID); a != nil && (a.Status == "working" || a.Status == "blocked") {
			active++
		}
	}
	if active > 0 {
		body = "This closes the selected Herdr Tab and all Panes in it (" + itoa(active) + " active or waiting agent" + pluralS(active) + " will be stopped)."
	}
	s.openConfirm("close-tab", tabID, "Close Tab?", body)
}

// closeTabChip is a chip's ×: a Herdr Tab goes through the shared close confirm.
func (s *Shell) closeTabChip(tab titlebarTab) {
	s.closeTabAction(tab.ID)
}

// firstLetter is the glyph a compact chip falls back to when it has no mark.
func firstLetter(label string) string {
	for _, r := range label {
		return strings.ToUpper(string(r))
	}
	return "·"
}

// allTabsControl is the bar's ▾: once chips shrink it lists every Tab by name
// (filterable from tabAllMenuSearchFrom of them), the way to reach a Tab whose
// title the strip has no room for.
func (s *Shell) allTabsControl(c *ui.Context, k *gorexColors, tabs []titlebarTab) {
	t := c.Theme()
	btn := gorexIconButton(c, k, iconChevronDown, "All Tabs", "", s.allTabs.open, gorexIconBtn, gorexIconGlyph)
	tipped(c, btn, "All Tabs")
	wasOpen := s.allTabs.open
	toggleMenu(&s.allTabs.open, btn)
	if s.allTabs.open && !wasOpen {
		s.allTabs.filter = ""
	}
	if !s.allTabs.open {
		return
	}
	ui.Popover(c, btn, &s.allTabs.open, func() {
		sp := Spacing()
		ui.Column(c).Width(280).Padding(sp.S).Gap(sp.XS).Children(func() {
			var shown []titlebarTab
			for _, tab := range tabs {
				if filterMatches(s.allTabs.filter, tab.Label) {
					shown = append(shown, tab)
				}
			}
			if len(tabs) >= tabAllMenuSearchFrom {
				if switcherSearch(c, &s.allTabs.filter, "Search Tabs") && len(shown) > 0 {
					s.selectTab(shown[0].ID)
					s.allTabs.open = false
					return
				}
			}
			ui.Scroll(c).FillWidth().MaxHeight(switcherListMaxHeight).Children(func() {
				ui.Column(c).FillWidth().Gap(1).Children(func() {
					if len(shown) == 0 {
						ui.Text(c, "No matches").FontSize(Typography().BodySmall).TextColor(t.TextMuted).Padding(6, 8)
					}
					for _, tab := range shown {
						s.allTabsRow(c, tab)
					}
				})
			})
		})
	})
}

// allTabsRow is one line of the All Tabs menu: mark, title, panes, state.
func (s *Shell) allTabsRow(c *ui.Context, tab titlebarTab) {
	t := c.Theme()
	tokens := designTokens(t.Dark)
	row := ui.ButtonBase(c.Key("alltabs:"+tab.ID)).FillWidth().Height(28).Radius(6).
		Padding(0, 8).Gap(6).AlignItems(ui.Center).Label(tab.Label)
	if tint, ok := rowTint(tokens, tab.Selected, row.Hovered()); ok {
		row.Background(tint)
	}
	row.Children(func() {
		if tab.Mark.svg != nil || tab.Mark.bmp != nil {
			ui.Box(c).Size(16, 16).Shrink(0).PassThrough().Children(func() { markView(c, tab.Mark, 14, t.TextMuted) })
		}
		ui.Text(c, tab.Label).FontSize(Typography().Body).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").PassThrough()
		if tab.Panes > 1 {
			ui.Text(c, itoa(tab.Panes)).FontSize(Typography().Micro).TextColor(t.TextMuted).Shrink(0).PassThrough()
		}
		if tab.HasState {
			if tab.Service {
				statusIndicatorService(c, tab.Tone, tab.Detail)
			} else {
				statusIndicatorTone(c, tab.Tone, tab.Detail)
			}
		}
	})
	if row.Clicked() {
		if !tab.Selected {
			s.selectTab(tab.ID)
		} else if s.router.Path() != routeWorkspace {
			s.landSelectedPane()
		}
		s.allTabs.open = false
	}
}

// workspaceLabel is the selected Workspace's name ("" with none).
func (s *Shell) workspaceLabel() string {
	if project := s.selectedProject(); project != nil {
		return project.Label
	}
	return ""
}
