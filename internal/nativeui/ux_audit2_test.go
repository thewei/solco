package nativeui

// [INPUT]: 依赖 git_clean_state.go 的 headCommits、sidebar.go 的 workspaceRowSelected、history_detail.go 的 Session details
// [OUTPUT]: 2026-10-30 UX 审计第二轮的纯数据守卫：干净态最近提交沿 HEAD 第一父链、Workspace 行选中态与行/详情展开辅函数
// [POS]: designs/ux-audit-2 议题回归；Sessions 列表已迁入侧栏，原中心项目卡按天分组测试已退役
// [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco-gitkit/gitworkbench"
)

// TestHeadCommitsFollowTheFirstParentLine pins the clean page's "Recent
// Commits": the graph spans every branch, but the list is HEAD's own line —
// a newer commit on another branch must not appear, and the walk stops where
// the loaded window ends.
func TestHeadCommitsFollowTheFirstParentLine(t *testing.T) {
	commits := []gitworkbench.CommitInfo{
		{Hash: "other", Short: "oth", Parents: []string{"c"}},
		{Hash: "a", Short: "a", Parents: []string{"b"}},
		{Hash: "b", Short: "b", Parents: []string{"c", "side"}},
		{Hash: "c", Short: "c", Parents: []string{"gone"}},
	}
	got := headCommits(commits, "a", 5)
	if len(got) != 3 || got[0].Hash != "a" || got[1].Hash != "b" || got[2].Hash != "c" {
		t.Fatalf("headCommits = %+v, want a, b, c", got)
	}
	if got := headCommits(commits, "a", 2); len(got) != 2 {
		t.Fatalf("headCommits(n=2) = %d commits, want 2", len(got))
	}
	if got := headCommits(commits, "missing", 3); len(got) != 0 {
		t.Fatalf("an unknown HEAD listed %d commits, want none", len(got))
	}
}

// TestWorkspaceRowIsSelectedInTabBarMode pins the 2026-10-30 UX audit bug: with
// the Tabs in the title bar the tree has no Tab rows, so a selected Tab left
// the Workspace row unlit.
func TestWorkspaceRowIsSelectedInTabBarMode(t *testing.T) {
	s := NewShell()
	s.selectedTabID = "t1"
	s.settings.General.TabsPlacement = "sidebar"
	if s.workspaceRowSelected(true) {
		t.Fatal("with Tabs in the sidebar the Tab row carries the selection, not the Workspace row")
	}
	s.settings.General.TabsPlacement = "titlebar"
	if !s.workspaceRowSelected(true) {
		t.Fatal("with Tabs in the title bar the selected Workspace row must be lit")
	}
	if s.workspaceRowSelected(false) {
		t.Fatal("another Workspace's row must stay unlit")
	}
}

// openRowInfo clicks a session row in the sidebar to open its detail view and
// unfolds the Session details table on the right.
func openRowInfo(t *testing.T, tester *ui.Tester, title string) {
	t.Helper()
	settleFrames(tester, 6)
	if err := tester.Click(title); err != nil {
		t.Fatalf("session row %q missing: %v; texts=%q", title, err, tester.Texts())
	}
	tester.Advance(time.Second)
	tester.Frame()
	if err := tester.Click("Session details"); err != nil {
		t.Fatalf("detail view for %q has no Session details strip: %v; texts=%q", title, err, tester.Texts())
	}
	tester.Advance(2 * disclosureMotion.Duration)
	tester.Frame()
}
