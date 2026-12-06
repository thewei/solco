package nativeui

/**
 * [INPUT]: 依赖 side_panel.go 的右侧面板状态与可用性门控、terminal.go 的 attachTerminalSurface / paneFrames / takenOverBanner、tabbar.go 的 resolveTabDisplay、Herdr 的 CreateTab / CloseTab
 * [OUTPUT]: 对外提供 Shell.sidePanelTerminalPage（右侧栏 Terminal 页：非 Agent 终端标签条 + 新建/关闭 + 终端画布）、prepareSidePanelTerminal（空时自动新建）、syncSidePanelTerminals / closeSidePanelTerminals（隐藏不保活、与中心画布零双重 attach 冲突）
 * [POS]: 当 "Show Tabs in Sidebar" 关闭（TabsInTitleBar）时，右侧面板的第三页（Changes | Files | Terminal），让用户在操作 Agent 时直接在右侧栏打开并操作当前工作区的普通终端，复用中心终端的 attach / 主题 / 链接 / 滚轮逻辑并过滤掉 Agent 窗格
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"log/slog"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
)

// isNonAgentPane reports whether pane does not host a live Agent.
func (s *Shell) isNonAgentPane(p herdr.Pane) bool {
	return s.paneAgent(p.ID) == nil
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
	if project := s.selectedProject(); project != nil {
		if s.sidePanel.termTabByProject == nil {
			s.sidePanel.termTabByProject = make(map[string]string)
		}
		s.sidePanel.termTabByProject[project.ID] = tabID
	}
	s.sidePanel.focusTerminal = true
	s.syncSidePanelTerminals(s.projection)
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

// closeSidePanelTerminalTab closes a non-Agent Terminal tab from the right
// panel's tab strip without switching the center view, and advances the right
// panel selection to a remaining tab if one exists.
func (s *Shell) closeSidePanelTerminalTab(tabID string) {
	if tabID == "" || s.activeInstance == "" || s.runtime == nil {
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
	if s.sidePanel.termTabID == tabID {
		s.sidePanel.termTabID = nextID
		if project := s.selectedProject(); project != nil && s.sidePanel.termTabByProject != nil {
			if nextID != "" {
				s.sidePanel.termTabByProject[project.ID] = nextID
			} else {
				delete(s.sidePanel.termTabByProject, project.ID)
			}
		}
	}
	instance := s.activeInstance
	s.dispatch(func() {
		projection, err := s.runtime.CloseTab(instance, tabID)
		s.applyOnWindow(func() {
			if err != nil {
				slog.Warn("side panel close terminal failed", "tab", tabID, "error", err)
				return
			}
			if s.activeInstance != instance {
				return
			}
			s.applyMutationResult(projection, false)
		})
	})
}

// closeSidePanelTerminals detaches every terminal owned by the right panel.
// Hidden right-panel tabs keep no attachment fleet.
func (s *Shell) closeSidePanelTerminals() {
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
			if s.isNonAgentPane(p) {
				focusedPaneID = p.ID
				break
			}
		}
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

// sidePanelTerminalPage renders the right panel's Terminal page: a compact
// horizontal tab strip of the current workspace's non-Agent terminals (with +
// to open a new one and × to close) above the attached terminal viewport.
func (s *Shell) sidePanelTerminalPage(c *ui.Context) {
	t := c.Theme()
	k := gorexColorsOf(t.Dark)
	project := s.selectedProject()
	tabs := s.sidePanelTerminalTabs()
	activeTab, hasActive := s.sidePanelActiveTerminalTab()

	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		s.sidePanelTerminalTabBar(c, k, project, tabs, activeTab.ID)
		if !hasActive {
			s.sidePanelTerminalEmpty(c, project)
			return
		}
		if s.tabShownInCenterTerminal(activeTab.ID) {
			s.sidePanelTerminalInCenterNotice(c, project)
			return
		}
		s.sidePanelTerminalCanvas(c, k)
	})
}

// sidePanelTerminalTabBar renders the horizontal tab strip for non-Agent
// terminals inside the right panel, plus a trailing "+" button.
func (s *Shell) sidePanelTerminalTabBar(c *ui.Context, k *gorexColors, project *herdr.Project, tabs []herdr.Tab, activeTabID string) {
	t := c.Theme()
	tokens := s.tokens(t.Dark)
	activity := buildSidebarActivity(s.projection, s.serviceIndex, s.paneShellIdle)

	ui.Row(c.Key("side-panel-term-tabs")).FillWidth().Height(30).Shrink(0).
		Padding(0, 6).Gap(4).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(tokens.BorderSubtle).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			ui.Row(c).Gap(3).AlignItems(ui.Center).FillHeight().Children(func() {
				for _, tab := range tabs {
					tab := tab
					panes := panesForTab(s.projection, tab.ID)
					disp := s.resolveTabDisplay(tab, panes, activity, t.Dark, false)
					selected := tab.ID == activeTabID
					chip := ui.Row(c.Key("sp-term-tab:"+tab.ID)).Height(22).Padding(0, 6).Gap(4).
						AlignItems(ui.Center).Radius(Radius().Control).Cursor(ui.CursorPointer).
						Shrink(0).MaxWidth(150).Label(disp.Label)
					switch {
					case selected:
						chip.Background(k.tabActive)
					case chip.Hovered():
						chip.Background(k.hover)
					}
					chip.Transition(rowFade)
					hovered := chip.Hovered()
					var closed bool
					chip.Children(func() {
						markView(c, disp.Mark, 12, k.textMuted)
						ink := t.TextMuted
						if selected || hovered {
							ink = t.Text
						}
						ui.Text(c, disp.Label).FontSize(Typography().BodySmall).TextColor(ink).
							SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).PassThrough()
						if disp.HasState && disp.Tone == ToneWorking {
							statusIndicatorTone(c, disp.Tone, disp.Detail)
						}
						if hovered || selected {
							closeBtn := ui.Box(c.Key("sp-term-close:"+tab.ID)).Size(16, 16).Center().
								Radius(4).Cursor(ui.CursorPointer).Role(ui.RoleButton).Label("Close " + disp.Label)
							if closeBtn.Hovered() {
								closeBtn.Background(k.hover)
							}
							closeBtn.Children(func() {
								ui.Icon(c, iconClose).Size(10, 10).TextColor(k.iconMuted)
							})
							if closeBtn.Clicked() {
								closed = true
							}
						}
					})
					if closed {
						s.closeSidePanelTerminalTab(tab.ID)
						continue
					}
					if chip.Clicked() && !selected {
						s.selectSidePanelTerminalTab(tab.ID)
					}
				}
			})
		})
		if project != nil {
			addBtn := gorexIconButton(c, k, iconPlus, "New Terminal", "New Terminal", false, gorexPaneBtn, gorexPaneGlyph)
			if addBtn.Clicked() {
				s.createSidePanelTerminal(*project)
			}
		}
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

// sidePanelTerminalCanvas lays out the right panel's attached non-Agent
// terminal surface(s), reusing paneFrames, terminal.View, scroll-to-latest
// and takenOverBanner without disturbing the center's selection state.
func (s *Shell) sidePanelTerminalCanvas(c *ui.Context, k *gorexColors) {
	surfaces := make([]*terminalSurface, 0, len(s.sidePanelTerminals))
	for _, surface := range s.sidePanelTerminals {
		if surface != nil && surface.term != nil {
			surfaces = append(surfaces, surface)
		}
	}
	if len(surfaces) == 0 {
		ui.Column(c).Grow(1).FillWidth().Center().Children(func() {
			ui.Text(c, "Connecting…").FontSize(Typography().BodySmall).TextColor(c.Theme().TextMuted)
		})
		return
	}

	canvas := ui.Box(c.Key("side-panel-term-canvas")).Grow(1).FillWidth().MinHeight(0).Padding(4, 5, 6, 5)
	bounds := canvas.Bounds()
	innerW := max(bounds.W-10, 0)
	innerH := max(bounds.H-10, 0)
	if innerW <= 0 || innerH <= 0 {
		// Still mount the view in a filled box on the first frame before
		// bounds are measured so headless tests and initial layout work.
		canvas.Children(func() {
			s.sidePanelTerminalSlot(c, k, surfaces[0])
		})
		return
	}

	frames := paneFrames(surfaces, innerW)
	canvas.Children(func() {
		if len(frames) == 1 {
			s.sidePanelTerminalSlot(c, k, frames[0].surface)
			return
		}
		for _, pf := range frames {
			w := innerW * pf.width / 100
			h := innerH * pf.height / 100
			if w <= 0 || h <= 0 {
				continue
			}
			ui.Box(c.Key("sp-term-frame:" + pf.surface.key)).Absolute().
				Left(5 + innerW*pf.left/100).
				Top(4 + innerH*pf.top/100).
				Width(w).Height(h).
				Children(func() {
					s.sidePanelTerminalSlot(c, k, pf.surface)
				})
		}
	})
}

// sidePanelTerminalSlot mounts one terminal.View inside the right panel with
// its scroll-to-latest button, right-click menu and takeover banner.
func (s *Shell) sidePanelTerminalSlot(c *ui.Context, k *gorexColors, surface *terminalSurface) {
	slot := ui.Box(c.Key("sp-term-slot:" + surface.paneID)).Fill().Clip()
	slot.Children(func() {
		view := terminal.View(c, surface.term).Fill()
		if s.settings.Terminal.EffectiveRightClickAction() == "menu" && (surface.dragSelect || herdr.ParseRef(s.activeInstance).Core) {
			view.ContextMenu(func(m *ui.Menu) {
				s.terminalPaneMenu(c, m, surface)
			})
		}
		if s.sidePanel.focusTerminal {
			view.AutoFocus()
			s.sidePanel.focusTerminal = false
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
}
