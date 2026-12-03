package nativeui

/**
 * [INPUT]: nativeFeedbackPage、FeedbackView 的“搜索无结果 / 已选中但详情未到”两种中间态
 * [OUTPUT]: 守住这两态各说各的话：搜不到不说“没有线程”，选中了不说“请选择线程”
 * [POS]: Feedback 页空态文案的回归测试
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/feedback"
)

func feedbackStateShell(view *FeedbackView, selected, query string) *Shell {
	s := NewShell()
	nf := &s.feedback.native
	nf.lastPoll = time.Now()
	nf.view = view
	nf.selected = selected
	nf.query, nf.lastQuery = query, query
	return s
}

func TestFeedbackSearchWithNoHitsSaysSo(t *testing.T) {
	s := feedbackStateShell(&FeedbackView{Online: true, Threads: nil}, "", "zzz")
	tt := ui.NewTester(func(c *ui.Context) { s.nativeFeedbackPage(c) }, 1100, 760)
	tt.Frame()
	if !tt.HasText("No matching threads") || tt.HasText("No threads") {
		t.Fatalf("texts=%q, want the search-specific empty state", tt.Texts())
	}
}

func TestFeedbackChosenThreadLoadsInsteadOfAskingToChoose(t *testing.T) {
	s := feedbackStateShell(&FeedbackView{
		Online:  true,
		Threads: []feedback.ThreadSummary{{ID: "th-1", Title: "Deploy check"}},
	}, "th-1", "")
	tt := ui.NewTester(func(c *ui.Context) { s.nativeFeedbackPage(c) }, 1100, 760)
	tt.Frame()
	if !tt.HasText("Loading thread…") || tt.HasText("Select a thread") {
		t.Fatalf("texts=%q, want the loading state for a chosen thread", tt.Texts())
	}
}

func TestFeedbackNothingChosenAsksToChoose(t *testing.T) {
	s := feedbackStateShell(&FeedbackView{
		Online:  true,
		Threads: []feedback.ThreadSummary{{ID: "th-1", Title: "Deploy check"}},
	}, "", "")
	tt := ui.NewTester(func(c *ui.Context) { s.nativeFeedbackPage(c) }, 1100, 760)
	tt.Frame()
	if !tt.HasText("Select a thread") {
		t.Fatalf("texts=%q, want the select prompt", tt.Texts())
	}
}
