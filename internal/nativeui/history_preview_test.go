package nativeui

/**
 * [INPUT]: 依赖真实 Codex rollout 夹具、官方 MyGo headless Tester 与 HistoryListView 假体
 * [OUTPUT]: 验证侧栏会话行点击打开 reader 面、详情卡折叠与字段、用量/路由行、命令构造
 * [POS]: Session reader 详情卡回归；用量每次展开现读原始会话文件，不缓存
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/history"
)

const previewTestKey = "codex:22222222-aaaa-bbbb-cccc-000000000002"

// TestHistoryRowClickOpensTheReader pins the sidebar row click (2026-12-06):
// a closed session opens as the workspace's reader surface, not a page.
func TestHistoryRowClickOpensTheReader(t *testing.T) {
	shell, _, _ := newHistoryTestShell(t)
	shell.router.Replace(routeWorkspace)
	tester := ui.NewTester(shell.View, 1200, 800)
	settleFrames(tester, 6)
	if err := tester.Click("Build history"); err != nil {
		t.Fatalf("closed session row missing from the sidebar: %v; texts=%q", err, tester.Texts())
	}
	tester.Frame()
	if shell.router.Path() != routeWorkspace || shell.surface.current() != WorkspaceSurfaceSession || shell.hist.readKey != previewTestKey {
		t.Fatalf("a row click left route=%q surface=%q readKey=%q", shell.router.Path(), shell.surface.current(), shell.hist.readKey)
	}
}

// TestHistoryRowInfoUnfoldsDetailInPlace pins the reader's details card:
// Session details unfolds the metadata table and folds again on a second click.
func TestHistoryRowInfoUnfoldsDetailInPlace(t *testing.T) {
	shell, _, _ := newHistoryTestShell(t)
	shell.router.Replace(routeWorkspace)
	tester := ui.NewTester(shell.View, 1200, 800)
	settleFrames(tester, 6)

	if tester.HasText("Session ID") {
		t.Fatalf("the table must not show before a session is opened; texts=%q", tester.Texts())
	}
	openRowInfo(t, tester, "Build history")
	if shell.surface.current() != WorkspaceSurfaceSession || shell.hist.readKey != previewTestKey {
		t.Fatalf("row click left surface=%q readKey=%q", shell.surface.current(), shell.hist.readKey)
	}
	for _, want := range []string{"Time", "Folder", "Session ID", "Continue", "File", "Transcript", "Export as Markdown", "Copy Resume Command"} {
		if !tester.HasText(want) {
			t.Fatalf("detail table missing %q; texts=%q", want, tester.Texts())
		}
	}

	if err := tester.Click("Session details"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(2 * disclosureMotion.Duration)
	tester.Frame()
	if tester.HasText("Session ID") {
		t.Fatalf("second press did not fold Session details; texts=%q", tester.Texts())
	}
}

// TestHistoryDetailShowsUsageAndRouting pins the usage and routing rows once
// the lazy read has landed inside the reader's Session details card.
func TestHistoryDetailShowsUsageAndRouting(t *testing.T) {
	shell, _, _ := newHistoryTestShell(t)
	shell.router.Replace(routeWorkspace)
	tester := ui.NewTester(shell.View, 1200, 800)
	settleFrames(tester, 6)
	openRowInfo(t, tester, "Build history")
	shell.hist.detailInfo.key = previewTestKey
	shell.hist.detailInfo.usage = &history.SessionUsage{
		Input: 1810, Output: 473, CacheRead: 6500,
		Routes: []history.UsageRoute{{Provider: "zhipu", Model: "glm-5.3-flash", Level: "high", Calls: 2, Tokens: 2283}},
	}
	tester.Frame()
	for _, want := range []string{"Usage", "Input 1.8k · Output 473 · Cache 6.5k", "Routed to", "zhipu/glm-5.3-flash", "high · 2 calls · 2.3k tokens"} {
		if !tester.HasText(want) {
			t.Fatalf("missing %q; texts=%q", want, tester.Texts())
		}
	}
}

// TestHistoryDetailInfoCardStartsFolded pins the reader's card: a strip,
// collapsed by default, that unfolds the same table.
func TestHistoryDetailInfoCardStartsFolded(t *testing.T) {
	shell, _, _ := newHistoryTestShell(t)
	tester := openReader(shell, previewTestKey)
	if !tester.HasText("Session details") || tester.HasText("Session ID") {
		t.Fatalf("the card must start collapsed; texts=%q", tester.Texts())
	}
	if err := tester.Click("Session details"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("Session ID") {
		t.Fatalf("unfolded card wrong; texts=%q", tester.Texts())
	}
}

func TestSessionInfoFormatting(t *testing.T) {
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.Local)
	ms := func(y int, m time.Month, d, h, min int) int64 {
		return time.Date(y, m, d, h, min, 0, 0, time.Local).UnixMilli()
	}
	for _, c := range []struct {
		from, to int64
		want     string
	}{
		{ms(2026, 10, 29, 12, 26), ms(2026, 10, 29, 12, 27), "Oct 29, 12:26 – 12:27"},
		{ms(2026, 10, 29, 12, 26), ms(2026, 10, 29, 12, 26), "Oct 29, 12:26"},
		{ms(2026, 10, 28, 22, 10), ms(2026, 10, 29, 1, 5), "Oct 28, 22:10 – Oct 29, 01:05"},
		{ms(2025, 3, 4, 9, 0), ms(2025, 3, 4, 9, 30), "Mar 4, 2025, 09:00 – 09:30"},
		{0, 0, ""},
	} {
		if got := sessionTimeSpan(c.from, c.to, now); got != c.want {
			t.Fatalf("span = %q, want %q", got, c.want)
		}
	}
	if got := sessionUsageLine(history.SessionUsage{Input: 900, Output: 40}); got != "Input 900 · Output 40" {
		t.Fatalf("no cache must drop the cache part: %q", got)
	}
}

func TestSessionCommands(t *testing.T) {
	pi := history.SessionMeta{Agent: history.AgentPi, ID: "abc", ProjectPath: "/work/it's here", FilePath: "/s/a b.jsonl"}
	if got, want := sessionResumeCommand(pi), `cd '/work/it'\''s here' && pi --session abc`; got != want {
		t.Fatalf("resume = %q, want %q", got, want)
	}
	label, command, ok := sessionSwitchCommand(pi)
	if !ok || label != "Continue in omp" || !strings.HasSuffix(command, `omp --resume '/s/a b.jsonl'`) {
		t.Fatalf("switch = %q %q %v", label, command, ok)
	}
	if _, _, ok := sessionSwitchCommand(history.SessionMeta{Agent: history.AgentCodex, FilePath: "/x"}); ok {
		t.Fatal("only the Pi family has a switch command")
	}
	if got := sessionResumeCommand(history.SessionMeta{Agent: history.AgentCodex, ID: "z"}); got != "codex resume z" {
		t.Fatalf("codex resume = %q", got)
	}
	if got := sessionResumeCommand(history.SessionMeta{Agent: history.AgentCursor, ID: "c1"}); got != "cursor-agent --resume c1" {
		t.Fatalf("cursor resume = %q", got)
	}
	cli := history.SessionMeta{Agent: history.AgentAntigravity, ID: "a1", FilePath: "/h/.gemini/antigravity-cli/brain/a1/.system_generated/logs/transcript_full.jsonl"}
	if got := sessionResumeCommand(cli); got != "agy --conversation a1" {
		t.Fatalf("agy resume = %q", got)
	}
	ide := history.SessionMeta{Agent: history.AgentAntigravity, ID: "a2", FilePath: "/h/.gemini/antigravity/brain/a2/.system_generated/logs/transcript_full.jsonl"}
	if got := sessionResumeCommand(ide); !strings.HasPrefix(got, "# no known resume command") {
		t.Fatalf("an IDE conversation must not offer the CLI resume: %q", got)
	}
}
