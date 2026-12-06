package nativeui

/**
 * [INPUT]: 依赖真实 HistoryService/Catalog 夹具
 * [OUTPUT]: newMultiAgentHistoryShell：三种 Provider 的目录夹具 Shell，供侧栏、页头、版式等测试共用
 * [POS]: 测试夹具；Sessions 页退役（2026-12-06）后从 history_layout_test.go 抽出，不依赖真实 Agent 或用户终端
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/history"
)

// newMultiAgentHistoryShell seeds a real catalog with three Providers: two Pi
// sessions (one with a token total), one Codex and one Claude Code session.
func newMultiAgentHistoryShell(t *testing.T) *Shell {
	t.Helper()
	catalog := history.NewCatalog()
	updated := time.Date(2025, 3, 4, 9, 0, 0, 0, time.Local).UnixMilli()
	tokens := int64(507_000)
	for i, seed := range []struct {
		agent  history.AgentID
		id     string
		title  string
		tokens *int64
	}{
		{history.AgentPi, "p1", "Tighten sidebar spacing", &tokens},
		{history.AgentPi, "p2", "Rename the settings groups", nil},
		{history.AgentCodex, "c1", "Fix the flaky terminal test", nil},
		{history.AgentClaudeCode, "k1", "Review the release notes", nil},
	} {
		meta := history.SessionMeta{
			Key: string(seed.agent) + ":" + seed.id, ID: seed.id, Agent: seed.agent, Title: seed.title,
			ProjectPath: "/work/alpha", ProjectName: "alpha", FilePath: "/nowhere/" + seed.id,
			UpdatedAt: updated - int64(i)*1000, MessageCount: 6, TokensUsed: seed.tokens,
		}
		catalog.Put(meta, meta.UpdatedAt, "")
	}
	return NewShell(WithHistory(history.NewHistoryService(catalog, nil)))
}

// openReader puts the Shell on the workspace and opens the closed session's
// reader surface — the only place a transcript is read since the Sessions
// page retired (2026-12-06).
func openReader(shell *Shell, key string) *ui.Tester {
	shell.router.Replace(routeWorkspace)
	tester := ui.NewTester(shell.View, 1200, 800)
	tester.Frame()
	shell.openSessionSurface(key)
	tester.Frame()
	return tester
}
