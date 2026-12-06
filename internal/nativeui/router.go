package nativeui

/**
 * [INPUT]: 依赖 Shell 当前路由与 MyGo Router 单实例及 Workspace 主表面
 * [OUTPUT]: 提供单一 Route View、已退役 /history* 路径的落点（重定向到 /workspace）和原生标题同步所需的标题
 * [POS]: 顶层页面路由所有者，控制一级页面身份，不重复实现内层 Surface Router
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"log/slog"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	routeWorkspace   = "/workspace"
	// routeHistory is the Sessions page that retired on 2026-12-06 (sessions
	// live in the sidebar's Agents list and the workspace's reader surface).
	// The path survives only so a saved route or an old link lands on the
	// workspace instead of a Not Found page.
	routeHistory     = "/history"
	routeSettings    = "/settings/general"
	routeHosts       = "/hosts"
	routeQuota       = "/quota"
	routeAutomations = "/automations"
	routeAssistants  = "/assistants"
	// routeFeedback ("/feedback") is declared in feedback_ui.go.
)

// isRetiredHistoryRoute matches the retired Sessions page and its nested
// paths. The slash keeps /history-old a plain Not Found.
func isRetiredHistoryRoute(path string) bool {
	return path == routeHistory || strings.HasPrefix(path, routeHistory+"/")
}

func (s *Shell) routeView(c *ui.Context) {
	// Every route's content rides in a gorex card on the window gradient
	// (2026-10-06): the workspace route stages its own surfaces (terminal
	// pane cards, the diff content card), the others are hosted here. The
	// second-level views Chat/Commit live INSIDE /workspace as primary
	// surfaces (2026-10-07), and so does a closed session's reader (2026-12-06:
	// the Sessions page retired, /history* only redirects). The old /new-task and
	// /status-center pages are gone (2026-10-07 product decision), and so are
	// the Git and Files pages (2026-11-08, G5): changes and files are read in
	// the right panel.
	s.router.View(c, func(r *ui.Route) {
		switch {
		case r.Match(routeWorkspace):
			r.Title("Workspace")
			s.workspacePage(c)
		case r.Match(routeHosts):
			r.Title("Hosts")
			gorexContentCard(c, gorexColorsOf(c.Theme().Dark), func() { s.hostsPage(c) })
		case r.Match(routeQuota):
			s.router.Replace(usageSettingsPath)
			r.Title("Settings · Quota")
			gorexContentCard(c, gorexColorsOf(c.Theme().Dark), func() { s.settingsQuotaPage(c) })
		case r.Match(routeAutomations):
			r.Title("Automations")
			gorexContentCard(c, gorexColorsOf(c.Theme().Dark), func() { s.automationsPage(c) })
		case r.Match(routeAssistants):
			r.Title("Assistants")
			gorexContentCard(c, gorexColorsOf(c.Theme().Dark), func() { s.assistantsPage(c) })
		case r.Match(routeFeedback):
			r.Title("Feedback")
			gorexContentCard(c, gorexColorsOf(c.Theme().Dark), func() { s.feedbackPage(c) })
		case r.Match(routeHistory), r.Match("/history/{id}"):
			// Retired page: land on the workspace; the id is not opened — a
			// session key may point at a file that is gone.
			s.router.Replace(routeWorkspace)
		case r.Match("/settings/{section...}"):
			gorexContentCard(c, gorexColorsOf(c.Theme().Dark), func() { s.settingsLayout(c, r) })
		default:
			r.Title("Not Found")
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Text(c, "Page not found").FontWeight(WeightSemibold)
				if regularButton(c, "Back to Workspace").Clicked() {
					s.router.Replace(routeWorkspace)
				}
			})
		}
	})
}

func (s *Shell) currentRouteTitle() string {
	switch path := s.router.Path(); {
	case path == routeWorkspace:
		return "Workspace"
	case path == routeQuota:
		return "Settings"
	case path == routeOnboarding:
		return "Welcome"
	case path == routeAutomations:
		return "Automations"
	case path == routeAssistants:
		return "Assistants"
	case path == routeFeedback:
		return "Feedback"
	case path == routeHosts:
		return "Hosts"
	case strings.HasPrefix(path, "/settings/"):
		return "Settings"
	default:
		return "Solco"
	}
}

func (s *Shell) syncRouteVisibility() {
	s.syncWindowTitle()
	path := s.router.Path()
	if path == s.visibleRoute {
		return
	}
	wasWorkspace := s.visibleRoute == routeWorkspace
	nowWorkspace := path == routeWorkspace
	slog.Debug("native route changed", "from", s.visibleRoute, "to", path)
	s.visibleRoute = path
	if s.usage != nil {
		s.usage.pageOpen = false // entering /usage reads once
	}
	if wasWorkspace && !nowWorkspace {
		if s.win == nil {
			s.closeAllTerminals()
			return
		}
		if s.terminalIdleTimer != nil {
			s.terminalIdleTimer.Stop()
		}
		instance := s.activeInstance
		var timer *time.Timer
		timer = time.AfterFunc(30*time.Second, func() {
			s.applyOnWindow(func() {
				if s.terminalIdleTimer != timer {
					return
				}
				s.terminalIdleTimer = nil
				if s.activeInstance == instance && s.router.Path() != routeWorkspace {
					s.closeAllTerminals()
				}
			})
		})
		s.terminalIdleTimer = timer
		return
	}
	if !wasWorkspace && nowWorkspace && s.activeInstance != "" {
		if s.terminalIdleTimer != nil {
			s.terminalIdleTimer.Stop()
			s.terminalIdleTimer = nil
		}
		// Restore the prior surface only when its context is still valid;
		// otherwise land on Terminal (GWB-038).
		s.syncWorkspaceForSelection()
		if s.surface.current() == WorkspaceSurfaceTerminal {
			if err := s.syncTerminals(s.projection); err != nil {
				s.errText = err.Error()
				s.status = "Terminal attach failed"
			}
		}
	}
}
