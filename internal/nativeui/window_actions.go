package nativeui

/**
 * [INPUT]: 依赖 shell.go 的 Shell（setWindowTitle/windowTitleShown/selectedTabID/settings/win）、dialogs.go 的 openConfirm 通道、router.go 的 currentRouteTitle
 * [OUTPUT]: 对外提供 syncWindowTitle、NewTabFromMenu（⌘T 直接开 Terminal Tab）、CloseTabFromMenu、KeepWindowOnTopFromMenu、activateWindow
 * [POS]: window_actions 的原生窗口行为补齐层，处理原生窗口标题同步、窗口置顶、窗口激活与聚焦及菜单关闭 Tab
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"fmt"

	"github.com/egoist/mygo"
)

// syncWindowTitle mirrors the current route into the native window title.
// The in-titlebar route text (F17) fixed the in-app chrome only; Mission
// Control, ⌘Tab and window pickers kept reading the static launch title.
// The workspace route keeps the plain app name so the window does not
// advertise a project that changed underneath it. It runs every frame and
// only hands the window a title that changed: a launch that restores an inner
// page never sees a route change, and used to keep the launch title.
func (s *Shell) syncWindowTitle() {
	if s.setWindowTitle == nil {
		return
	}
	title := "Solco"
	if route := s.currentRouteTitle(); route != "" && route != "Workspace" && route != "Solco" {
		title = fmt.Sprintf("%s — %s", "Solco", route)
	}
	if title == s.windowTitleShown {
		return
	}
	s.windowTitleShown = title
	s.setWindowTitle(title)
}

// CloseTabFromMenu is the menu-bar ⌘W target (F103): the Window role menu
// used to bind ⌘W to closing the whole window while the app model is
// tab-centric. Reuse the same guarded confirm channel as the sidebar's
// Close Tab so the action family stays single-sourced.
func (s *Shell) CloseTabFromMenu() {
	s.applyOnWindow(func() {
		if s.loading {
			return
		}
		// When keyboard focus sits inside the right-panel Terminal, ⌘W closes
		// that right-panel pane/tab instead of accidentally closing the center Agent.
		if s.router.Path() == routeWorkspace && s.sidePanelTerminalVisible() && s.sidePanel.termFocused && s.sidePanel.termTabID != "" {
			if s.sidePanel.termPaneID != "" && s.sidePanelNonAgentPaneCount(s.sidePanel.termTabID) > 1 {
				s.closePaneAction(s.sidePanel.termPaneID)
				return
			}
			s.closeTabAction(s.sidePanel.termTabID)
			return
		}
		if s.selectedTabID == "" {
			return
		}
		if s.router.Path() == routeWorkspace && s.selectedPaneID != "" && len(panesForTab(s.projection, s.selectedTabID)) > 1 {
			s.closePaneAction(s.selectedPaneID)
			return
		}
		s.closeTabAction(s.selectedTabID)
	})
}

// NewTabFromMenu opens a new Terminal Tab in the selected Workspace (⌘T).
func (s *Shell) NewTabFromMenu() {
	s.applyOnWindow(func() {
		if project := s.selectedProject(); project != nil && !s.loading {
			s.newProjectTab(*project)
		}
	})
}

// SelectTabFromMenu selects the nth Tab of the selected Workspace in Herdr's
// order (⌥⌘1–8); lastTab (⌥⌘9) means the last one, as in a browser. A Tab
// that does not exist is a no-op.
func (s *Shell) SelectTabFromMenu(n int) {
	s.applyOnWindow(func() {
		project := s.selectedProject()
		if project == nil || s.loading {
			return
		}
		tabs := tabsForProject(s.projection, project.ID)
		if n == lastTab {
			n = len(tabs)
		}
		if n < 1 || n > len(tabs) {
			return
		}
		if s.holdCommitNavigation() {
			return
		}
		s.selectTab(tabs[n-1].ID)
	})
}

// ShowShortcutsFromMenu opens the Keyboard Shortcuts sheet (⌘/).
func (s *Shell) ShowShortcutsFromMenu() {
	s.applyOnWindow(func() { s.shortcutsOpen = true })
}

// KeepWindowOnTopFromMenu applies the Window menu's checkbox (2026-10-31,
// the titlebar pin's successor): MyGo flips the check before the Click runs,
// so the item's own state is the always-on-top level to set. The window
// comes from the click and is nil in headless sessions, where the platform
// call stays a guarded no-op.
func (s *Shell) KeepWindowOnTopFromMenu(it *mygo.MenuItem, w *mygo.Window) {
	if w != nil {
		w.SetAlwaysOnTop(it.IsChecked())
	}
}

// activateWindow restores the native window if minimized, unhides it if hidden,
// brings it to front, and activates the application. Safe headless (no-op when s.win is nil).
func (s *Shell) activateWindow() {
	if s.win != nil {
		if !s.win.IsVisible() {
			s.win.Show()
		}
		s.win.Restore()
		s.win.Focus()
	}
}
