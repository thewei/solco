package nativeui

/**
 * [INPUT]: 依赖共享分段控件脸（segmentedTrack/segmentFace）、motion.go 的 motionPanel 档与 paneEnterFrom、Shell 的 Agent 卡片投影、设计 token 的状态色、settings.Session.SidebarTab
 * [OUTPUT]: 对外提供 sidebarTab（Agents / Workspace｜Terminal / Services / Assistants 五个侧栏视图，第二槽随工作区选择器：全部工作区=Workspace 树，选中单个=该工作区的普通终端；Assistants 仅在功能开启且就绪时有槽）、Shell.visibleSidebarTabs/currentSidebarTab、Shell.sidebarTabStrip（栏顶分段条：选中段 图标+名字 撑满余量，其余只留图标；段宽/底色走过渡，需要处理的 Agent 在未选中的 Agents 段上亮一个点）、Shell.sidebarTabBody（内容按切换方向推入）、normalizeSidebarTab、sidebarTabEmpty（空视图的一行提示）
 * [POS]: 侧栏各区（Agents、Workspace/Terminal、Services、Assistants）合成一个视图开关，一次只画一个，只有 Pin 仍在列表下方；所选视图随会话保存（2026-12-06 用户要求，Sessions 并入 Agents 后列表变长；同日追加 Workspace/Assistants 两个视图，使各区解耦）
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
)

// sidebarTab is one view of the sidebar body.
type sidebarTab string

const (
	sidebarTabAgents     sidebarTab = "agents"
	sidebarTabWorkspace  sidebarTab = "workspace"
	sidebarTabTerminal   sidebarTab = "terminal"
	sidebarTabServices   sidebarTab = "services"
	sidebarTabAssistants sidebarTab = "assistants"
)

// sidebarTabSpec names a tab and the glyph that stands for it once it is not
// the chosen one.
type sidebarTabSpec struct {
	tab   sidebarTab
	label string
	svg   *ui.SVG
}

// sidebarTabSpecs are all the views the app knows. The strip shows four at
// most (visibleSidebarTabs): Workspace and Terminal share the second slot.
var sidebarTabSpecs = []sidebarTabSpec{
	{sidebarTabAgents, "Agents", iconAgent},
	{sidebarTabWorkspace, "Workspace", iconWorkspace},
	{sidebarTabTerminal, "Terminal", iconTerminal},
	{sidebarTabServices, "Services", iconServer},
	{sidebarTabAssistants, "Assistants", iconSparkles},
}

func sidebarTabSpecOf(tab sidebarTab) sidebarTabSpec {
	for _, spec := range sidebarTabSpecs {
		if spec.tab == tab {
			return spec
		}
	}
	return sidebarTabSpecs[0]
}

// visibleSidebarTabs is the strip, in order; the order decides which way a
// switch pushes the body in. Under All Workspaces the second slot is the
// Workspace tree, with one Workspace chosen it is that Workspace's plain
// terminals; Assistants has a slot only while the feature is on and ready.
func (s *Shell) visibleSidebarTabs() []sidebarTabSpec {
	second := sidebarTabTerminal
	if s.sidebarWorkspace == "" {
		second = sidebarTabWorkspace
	}
	tabs := []sidebarTabSpec{
		sidebarTabSpecOf(sidebarTabAgents),
		sidebarTabSpecOf(second),
		sidebarTabSpecOf(sidebarTabServices),
	}
	if s.settings.General.ShowAssistants && s.assistantsAvailable() {
		tabs = append(tabs, sidebarTabSpecOf(sidebarTabAssistants))
	}
	return tabs
}

// sidebarTabMotion is a segment growing into the chosen one or shrinking back
// to a glyph: its width, its raised chip and its ink ease together.
var sidebarTabMotion = ui.ElementTransition{Duration: motionPanel, Width: true, Colors: true, Shadows: true}

// sidebarTabBodyPush is how far the body slides in as it fades in.
const sidebarTabBodyPush float32 = 14

// normalizeSidebarTab is the saved name as a known tab; anything else (an old
// session, a hand edit) is Agents.
func normalizeSidebarTab(name string) sidebarTab {
	for _, spec := range sidebarTabSpecs {
		if string(spec.tab) == name {
			return spec.tab
		}
	}
	return sidebarTabAgents
}

// currentSidebarTab is the tab on show: the chosen one, as the strip has it
// now — the second slot follows the Workspace selector (a Workspace choice
// under one Workspace is the Terminal tab, and back), and a tab whose
// feature is gone (Assistants off) is Agents.
func (s *Shell) currentSidebarTab() sidebarTab {
	chosen := normalizeSidebarTab(string(s.sidebarTab))
	tabs := s.visibleSidebarTabs()
	for _, spec := range tabs {
		if spec.tab == chosen {
			return chosen
		}
	}
	if chosen == sidebarTabWorkspace || chosen == sidebarTabTerminal {
		return tabs[1].tab
	}
	return sidebarTabAgents
}

func sidebarTabIndexIn(tabs []sidebarTabSpec, tab sidebarTab) int {
	for i, spec := range tabs {
		if spec.tab == tab {
			return i
		}
	}
	return 0
}

// setSidebarTab switches the view and remembers which way, so the body pushes
// in from the side the new tab sits on.
func (s *Shell) setSidebarTab(tab sidebarTab) {
	tabs := s.visibleSidebarTabs()
	from, to := sidebarTabIndexIn(tabs, s.currentSidebarTab()), sidebarTabIndexIn(tabs, tab)
	switch {
	case to > from:
		s.sidebarTabDir = 1
	case to < from:
		s.sidebarTabDir = -1
	}
	s.sidebarTab = tab
}

// sidebarListHead is what stands above the workspace sidebar's list: the
// hosted pages' selection reset, then the tab strip.
func (s *Shell) sidebarListHead(c *ui.Context) {
	s.clearSidebarSelectionOnHostedPage()
	s.sidebarTabStrip(c)
}

// agentsSection is the Agents tab: live Agents and closed sessions in one
// list under the header that carries the count and the Sort menu.
func (s *Shell) agentsSection(c *ui.Context) {
	// Kick off the one-time background history fetch before checking whether
	// Agents is empty so closed sessions can populate it.
	s.ensureSidebarHistory()
	cards := s.filteredWorkbenchCards()
	histRows := s.filteredSidebarHistory()
	count := len(cards)
	if count == 0 {
		count = len(histRows)
	}
	if count == 0 {
		sidebarTabEmpty(c, "No agents yet")
		return
	}
	s.sidebarSection(c, sidebarSectionSpec{
		Key: "section:agents", Title: "Agents", Count: count,
		Action: &treeRowAction{Label: "Sort Agents", Glyph: iconSort, Menu: s.agentSortMenu},
		Menu:   s.agentSortMenu,
	}, &s.agentsOpen, func() {
		s.agentItemsWith(c, cards, histRows)
	})
}

// sidebarTabStrip is the switch above the list: the chosen segment carries its
// glyph and name and takes the spare width, the others shrink to their glyph.
// A live Agent that wants the user shows as a dot on the Agents glyph while
// another tab is open, so it is not lost behind the switch.
func (s *Shell) sidebarTabStrip(c *ui.Context) {
	t := c.Theme()
	tabsOnShow := s.visibleSidebarTabs()
	idx := sidebarTabIndexIn(tabsOnShow, s.currentSidebarTab())
	attention := s.agentsWantAttention()
	tokens := designTokens(t.Dark)
	hc := highContrast.Load()

	// Translucent vibrancy-friendly fills so the strip blends with a
	// translucent sidebar in both dark and light appearances instead of
	// reading as an opaque near-black or stark-white block.
	var trackBg, trackBorder, chosenBg, chosenShadow, hoverBg ui.Color
	if t.Dark {
		trackBg = ui.RGBA(255, 255, 255, 0.06)
		trackBorder = tokens.BorderSubtle
		chosenBg = ui.RGBA(255, 255, 255, 0.14)
		chosenShadow = ui.RGBA(0, 0, 0, 0.18)
		hoverBg = ui.RGBA(255, 255, 255, 0.08)
		if hc {
			trackBg = ui.RGBA(255, 255, 255, 0.10)
			chosenBg = ui.RGBA(255, 255, 255, 0.22)
		}
	} else {
		trackBg = ui.RGBA(0, 0, 0, 0.055)
		trackBorder = ui.RGBA(0, 0, 0, 0.05)
		chosenBg = ui.RGBA(255, 255, 255, 0.72)
		chosenShadow = ui.RGBA(0, 0, 0, 0.08)
		hoverBg = ui.RGBA(0, 0, 0, 0.045)
		if hc {
			trackBg = ui.RGBA(0, 0, 0, 0.09)
			trackBorder = tokens.BorderSubtle
			chosenBg = ui.RGBA(255, 255, 255, 0.88)
		}
	}

	ui.Row(c).FillWidth().Shrink(0).Padding(t.Space(1.5), t.Space(2.5), t.Space(1)).Children(func() {
		tabs := ui.SegmentedBase(c, &idx, len(tabsOnShow))
		segmentedTrack(c, tabs, "Sidebar view")
		tabs.Track.Background(trackBg).Border(1, trackBorder)
		tabs.Track.FillWidth().Children(func() {
			for i, spec := range tabsOnShow {
				chosen := i == idx
				seg := segmentFace(c, tabs, i, chosen, spec.label+" list").Transition(sidebarTabMotion)
				switch {
				case chosen:
					seg.Background(chosenBg).Shadow(0, 1, 2, 0, chosenShadow)
				case seg.Hovered():
					seg.Background(hoverBg)
				}
				ink := t.TextMuted
				if chosen || seg.Hovered() {
					ink = t.Text
				}
				// The name in a tooltip: an unchosen segment shows none, and a
				// chosen one may be clipped in the narrowest sidebar.
				tipped(c, seg, spec.label)
				if chosen {
					seg.Grow(1).MinWidth(0).Justify(ui.Center).Padding(t.Space(1), t.Space(2))
				} else {
					seg.Shrink(0).Padding(t.Space(1), t.Space(2))
					if spec.tab == sidebarTabAgents && attention {
						dot := tokens.StatusColor(ToneAttention, t.Dark)
						seg.DrawOver(func(p *ui.Painter, r ui.Rect) {
							const size float32 = 6
							p.Fill(ui.Rect{X: r.X + r.W - size - 4, Y: r.Y + 3, W: size, H: size}, dot, size/2)
						})
					}
				}
				seg.Children(func() {
					ui.Icon(c, spec.svg).Size(gorexPaneGlyph, gorexPaneGlyph).TextColor(ink).Shrink(0)
					if chosen {
						ui.Text(c, spec.label).SingleLine().Ellipsis("…").TextColor(ink).MinWidth(0)
					}
				})
			}
		})
		if tabs.Track.Changed() {
			s.setSidebarTab(tabsOnShow[idx].tab)
		}
	})
}

// sidebarTabBody hosts the chosen tab's list. Each tab is its own keyed
// column, so a switch builds a new one and it pushes in from the side the tab
// sits on while it fades in; the old one is gone at once.
func (s *Shell) sidebarTabBody(c *ui.Context, body func()) {
	tab := s.currentSidebarTab()
	col := ui.Column(c.Key("sidebar-tab:" + string(tab))).Shrink(0)
	if s.sidebarTabDir != 0 {
		col.Transition(paneEnterFrom(s.sidebarTabDir * sidebarTabBodyPush))
	}
	col.Children(body)
}

// sidebarTabEmpty is the one quiet line an empty tab says.
func sidebarTabEmpty(c *ui.Context, text string) {
	ui.Text(c, text).Padding(Spacing().M, Spacing().L).TextColor(c.Theme().TextMuted)
}

// agentsWantAttention reports whether a live Agent in view asks for the user.
func (s *Shell) agentsWantAttention() bool {
	for _, card := range s.filteredWorkbenchCards() {
		if agentIndicatorState(card) == agent.OpNeedsAttention {
			return true
		}
	}
	return false
}
