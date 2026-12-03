package nativeui

/**
 * [INPUT]: nativeFeedbackPage、FeedbackView 的“搜索无结果 / 已选中但详情未到”两种中间态
 * [OUTPUT]: 守住这两态各说各的话：搜不到不说“没有线程”，选中了不说“请选择线程”；线程列表用 ↑/↓ 移动并跟随选中，搜索框的 ↓ 进入列表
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
	nf.loading = true // a read is "in flight": the tests never reach the broker
	nf.view = view
	nf.selected = selected
	nf.lastSelected = selected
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

func feedbackNavShell() (*Shell, *ui.Tester) {
	s := feedbackStateShell(&FeedbackView{
		Online: true,
		Threads: []feedback.ThreadSummary{
			{ID: "th-1", Title: "Alpha thread"}, {ID: "th-2", Title: "Beta thread"}, {ID: "th-3", Title: "Gamma thread"},
		},
	}, "", "")
	tt := ui.NewTester(func(c *ui.Context) { s.nativeFeedbackPage(c) }, 1100, 760)
	tt.Frame()
	return s, tt
}

// The thread list is a keyboard list like the sidebar's: ↑/↓ move the cursor,
// the open thread follows it, and the ends stop instead of wrapping.
func TestFeedbackThreadListArrowsMoveAndSelect(t *testing.T) {
	s, tt := feedbackNavShell()
	if err := tt.Click("Alpha thread"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, step := range []struct {
		key  ui.Key
		want string
		id   string
	}{
		{ui.KeyDown, "Beta thread", "th-2"},
		{ui.KeyDown, "Gamma thread", "th-3"},
		{ui.KeyDown, "Gamma thread", "th-3"},
		{ui.KeyUp, "Beta thread", "th-2"},
	} {
		pressKey(tt, 0, step.key)
		wantCursor(t, tt, step.want)
		if got := s.feedback.native.selected; got != step.id {
			t.Fatalf("after key %v selected=%q, want %q", step.key, got, step.id)
		}
	}
}

// ↓ in the search field steps into the list on its first row without opening
// anything: only keys inside the list move the selection.
func TestFeedbackSearchFieldDownEntersTheList(t *testing.T) {
	s, tt := feedbackNavShell()
	pressKey(tt, 0, ui.KeyTab) // the first Tab stop on the page is the search field
	pressKey(tt, 0, ui.KeyDown)
	wantCursor(t, tt, "Alpha thread")
	if got := s.feedback.native.selected; got != "" {
		t.Fatalf("entering the list selected %q, want nothing yet", got)
	}
}

// A cursor that moved while a read was in flight is caught up once; a thread
// already asked for (even if the read failed) is not asked again in a loop.
func TestFeedbackDetailBehindCatchesUpOnce(t *testing.T) {
	nf := &nativeFeedbackState{view: &FeedbackView{Detail: &feedback.Thread{ID: "th-1"}}, selected: "th-2", lastSelected: "th-1"}
	if !nf.detailBehind() {
		t.Fatal("th-2 was never asked for and its timeline is not shown: want a catch-up")
	}
	nf.lastSelected = "th-2"
	if nf.detailBehind() {
		t.Fatal("th-2 was asked for: a failed read must not loop")
	}
	nf.lastSelected, nf.view.Detail.ID = "th-1", "th-2"
	if nf.detailBehind() {
		t.Fatal("its timeline is already shown")
	}
}
