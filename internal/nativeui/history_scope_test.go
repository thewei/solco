package nativeui

/**
 * [INPUT]: 依赖 trashFixture（真实临时 Provider 会话文件 + 真实 HistoryService / sessiontrash.Store）、站在项目文件夹上的 Shell 与官方 MyGo headless Tester
 * [OUTPUT]: 验证会话范围：远程实例不按本机项目取范围、Recent 不被范围污染、侧栏 Agents 里的已结束会话跟随全局工作区选择器
 * [POS]: 会话范围的回归（Sessions 页已于 2026-12-06 退役，范围只剩侧栏 Agents 区）；全程只动临时目录里的夹具会话
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
)

// standOn puts the Shell on a project folder the way a selected Tab does: its
// pane's working directory is what the sidebar head — and the Sessions
// scope — follow.
func standOn(s *Shell, cwd string) {
	s.activeInstance = "inst-1"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "demo", CWD: cwd}},
		Tabs:     []herdr.Tab{{ID: "t1", Label: "main", ProjectID: "w1"}},
		Panes:    []herdr.Pane{{ID: "p1", TerminalID: "term-1", Label: "editor", TabID: "t1", CWD: cwd}},
	}
	s.reconcileLocalSelection(s.projection)
}

// The fixture's sessions: alpha holds k1, k2 and the Codex one, beta holds k3.
// The list groups by project and opens only the newest group (alpha), so a
// project's presence in a list is read off its group card.
const (
	scopeTitleRelease  = "Review the release notes"
	scopeTitleSpacing  = "Tighten sidebar spacing"
	scopeTitleFlaky    = "Fix the flaky terminal test"
	scopeTitleSettings = "Rename the settings groups"
	scopeCardAlpha     = "Project alpha"
	scopeCardBeta      = "Project beta"
)

func scopedTrashFixture(t *testing.T, cwd string) *trashFixture {
	t.Helper()
	f := newTrashFixture(t)
	standOn(f.shell, cwd)
	return f
}

func hasAll(tester *ui.Tester, titles ...string) bool {
	for _, title := range titles {
		if !tester.HasText(title) {
			return false
		}
	}
	return true
}

func hasAny(tester *ui.Tester, titles ...string) bool {
	for _, title := range titles {
		if tester.HasText(title) {
			return true
		}
	}
	return false
}

// TestRemoteInstanceHasNoProjectToScopeTo pins that Sessions — read from this
// Mac — never scope to a path of another machine.
func TestRemoteInstanceHasNoProjectToScopeTo(t *testing.T) {
	f := scopedTrashFixture(t, "/work/alpha")
	if f.shell.historyProjectRoot() != "/work/alpha" {
		t.Fatalf("setup: project root = %q", f.shell.historyProjectRoot())
	}
	f.shell.instances = []herdr.Instance{{Name: "inst-1", Machine: &herdr.Machine{ID: "m1"}}}
	if root := f.shell.historyProjectRoot(); root != "" {
		t.Fatalf("a remote instance scoped Sessions to %q", root)
	}
}

// TestRecentFeedIgnoresTheProjectScope pins the feed's contract: the
// unfiltered latest sessions of the whole catalog, never a project's slice.
func TestRecentFeedIgnoresTheProjectScope(t *testing.T) {
	f := newTrashFixture(t)
	f.shell.setSidebarWorkspace("/work/beta")
	tester := f.page()
	f.shell.requestHistoryList()
	settleFrames(tester, 3)
	if len(f.shell.recentItems) != 0 {
		t.Fatalf("a workspace-scoped list fed the Recent rows: %+v", f.shell.recentItems)
	}
	f.shell.setSidebarWorkspace("")
	f.shell.requestHistoryList()
	settleFrames(tester, 3)
	if len(f.shell.recentItems) != 4 {
		t.Fatalf("the unscoped list must feed every session, got %d", len(f.shell.recentItems))
	}
}

// TestSidebarAgentsFollowTheWorkspaceSelector verifies the closed sessions in
// the sidebar Agents list follow the global workspace selector: switching
// workspaces narrows them, All Workspaces brings every session back.
func TestSidebarAgentsFollowTheWorkspaceSelector(t *testing.T) {
	f := scopedTrashFixture(t, "/work/alpha")
	tester := f.page()
	settleFrames(tester, 4)

	f.shell.setSidebarWorkspace("/work/beta")
	settleFrames(tester, 4)
	if !hasAll(tester, scopeTitleSettings) || hasAny(tester, scopeTitleRelease) {
		t.Fatalf("switching the workspace selector must narrow the Agents list to /work/beta; texts=%q", tester.Texts())
	}

	f.shell.setSidebarWorkspace("")
	settleFrames(tester, 4)
	if !hasAll(tester, scopeTitleRelease, scopeTitleSettings) {
		t.Fatalf("All Workspaces must bring every session back; texts=%q", tester.Texts())
	}
}
