package nativeui

/**
 * [INPUT]: 依赖 Sidebar 全局工作区选择器与 HistoryListView 的 Provider 计数
 * [OUTPUT]: 提供会话列表请求的范围真相：historyProjectRoot（工作区选择器的文件夹，否则选中 Tab 的仓库/工作目录）、historyScopeRoot（工作区选择器范围，"" = All Workspaces）与 historyTotals/providerTotal（按范围的 Provider 总数）
 * [POS]: 会话目录请求（history_state.go requestHistoryList）的范围层；Sessions 侧栏 Master-Detail 与其工具行/多选/Trash 视图已于 2026-12-06 随 /history 路由退役，列表与浏览只剩侧栏 Agents 区
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"log/slog"

	"github.com/thewei/solco/internal/history"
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
