package nativeui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/feedback"
	"github.com/thewei/solco/internal/personalagent"
)

func TestNativeAssistantsPageRendersHeadless(t *testing.T) {
	s := NewShell()
	s.assistants.native.lastPoll = time.Now()
	s.assistants.native.view = &AssistantsView{
		Available: true,
		Selected:  "asst-1",
		Detail: &AssistantsDetail{
			Assistant: personalagent.Assistant{ID: "asst-1", Name: "Solco"},
			Coordinator: personalagent.Coordinator{
				State: "stopped",
			},
			Approvals: []personalagent.Approval{
				{ID: "ap-1", SubjectKind: "routine", Action: "Enable daily digest", ActionHash: "h1"},
			},
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		s.nativeAssistantsPage(c)
	}, 1100, 760)
	tester.Frame()

	for _, want := range []string{"Solco", "Start Coordinator", "Enable daily digest", "Approve", "Deny"} {
		if !tester.HasText(want) {
			t.Fatalf("native assistants page missing %q; texts=%q", want, tester.Texts())
		}
	}
	if s.assistants.webview != nil {
		t.Fatalf("expected nativeAssistantsPage to never create webview")
	}
}

func TestNativeFeedbackPageRendersHeadless(t *testing.T) {
	s := NewShell()
	s.feedback.native.lastPoll = time.Now()
	s.feedback.native.selected = "th-1"
	s.feedback.native.view = &FeedbackView{
		Online:   true,
		Waiting:  1,
		Selected: "th-1",
		Threads: []feedback.ThreadSummary{
			{ID: "th-1", Title: "Deploy check", Project: "solco", Client: "claude", Waiting: 1},
		},
		Detail: &feedback.Thread{
			ID:      "th-1",
			Title:   "Deploy check",
			Project: "solco",
			Waiting: 1,
			Asks: []*feedback.Ask{
				{
					ID:          "ask-1",
					ThreadID:    "th-1",
					State:       feedback.StatePending,
					Description: "Should we proceed with **release**?",
					Questions: []feedback.Question{
						{ID: "q1", Text: "Approve deploy?", Type: "single", Options: []string{"Yes", "No"}, Required: true},
					},
				},
			},
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		s.nativeFeedbackPage(c)
	}, 1100, 760)
	tester.Frame()

	for _, want := range []string{"Deploy check", "Approve deploy?", "Submit", "End"} {
		if !tester.HasText(want) {
			t.Fatalf("native feedback page missing %q; texts=%q", want, tester.Texts())
		}
	}
	if s.feedback.webview != nil {
		t.Fatalf("expected nativeFeedbackPage to never create webview")
	}
}

func compactFeedbackShell() *Shell {
	s := NewShell()
	s.feedback.native.lastPoll = time.Now()
	s.feedback.native.selected = "th-1"
	s.feedback.native.view = &FeedbackView{
		Online:     true,
		Waiting:    1,
		Selected:   "th-1",
		CanOpenGit: true,
		CanManage:  true,
		Threads: []feedback.ThreadSummary{
			{ID: "th-1", Title: "Deploy check", Project: "solco", Client: "claude", Waiting: 1, LastAt: time.Now().UnixMilli()},
		},
		Detail: &feedback.Thread{
			ID: "th-1", Title: "Deploy check", Project: "solco", ProjectRoot: "/tmp/x",
			Asks: []*feedback.Ask{{
				ID: "ask-1", ThreadID: "th-1", State: feedback.StatePending,
				Questions: []feedback.Question{{ID: "q1", Text: "Approve deploy?", Type: "single", Options: []string{"Yes", "No"}, Required: true}},
			}},
		},
	}
	return s
}

func TestFeedbackPanesStackInACompactPage(t *testing.T) {
	if list, detail := feedbackPanes(false, true); !list || !detail {
		t.Fatal("a roomy page shows both columns")
	}
	if list, detail := feedbackPanes(true, false); !list || detail {
		t.Fatal("a compact page without an open thread shows the list only")
	}
	if list, detail := feedbackPanes(true, true); list || !detail {
		t.Fatal("a compact page with an open thread shows the thread only")
	}
	if w := feedbackListWidth(1000, false); w < 248 || w > 340 {
		t.Fatalf("list width %v outside 248..340", w)
	}
	if w := feedbackListWidth(500, true); w != 0 {
		t.Fatalf("compact list fills the page, got %v", w)
	}
}

func TestNativeFeedbackCompactPageNavigatesListThenThread(t *testing.T) {
	s := compactFeedbackShell()
	tester := ui.NewTester(func(c *ui.Context) { s.nativeFeedbackPage(c) }, 520, 760)
	tester.Frame()
	tester.Frame() // the first frame has no measured width yet
	if !tester.HasText("Deploy check") || tester.HasText("Approve deploy?") {
		t.Fatalf("compact page must open on the thread list; texts=%q", tester.Texts())
	}
	s.feedback.native.detailOpen = true
	tester.Frame()
	if !tester.HasText("Approve deploy?") || tester.HasText("Search threads…") {
		t.Fatalf("compact page with an open thread shows the thread only; texts=%q", tester.Texts())
	}
	if tester.HasText("Open in Solco Git") || tester.HasText("Delete") {
		t.Fatalf("compact header actions are icons; texts=%q", tester.Texts())
	}
}

func TestFeedbackSubmitWaitsForRequiredAnswers(t *testing.T) {
	nf := &nativeFeedbackState{}
	ask := &feedback.Ask{ID: "a", Questions: []feedback.Question{
		{ID: "q1", Type: "single", Required: true, Options: []string{"Yes", "No"}},
		{ID: "q2", Type: "text"},
	}}
	if feedbackAnswersReady(ask, nf) {
		t.Fatal("an unanswered required question must block Submit")
	}
	nf.setAnswer("a", "q1", feedback.Answer{Selected: []string{"Yes"}})
	if !feedbackAnswersReady(ask, nf) {
		t.Fatal("answering the required question unblocks Submit; optional ones may stay empty")
	}
	nf.setAnswer("a", "q1", feedback.Answer{Custom: "   "})
	if feedbackAnswersReady(ask, nf) {
		t.Fatal("blank text is not an answer")
	}
}

// ↵ in a feedback answer's text box sends the answer; ⇧↵ keeps the newline; an unanswered required question leaves ↵
// a newline. With no feedback client the send fails as ErrOffline, which is how the test sees that a send was attempted.
func TestFeedbackEnterSendsTheTextAnswer(t *testing.T) {
	newShell := func(required bool) *Shell {
		s := NewShell()
		s.feedback.native.lastPoll = time.Now()
		s.feedback.native.selected = "th-1"
		s.feedback.native.view = &FeedbackView{
			Online: true, Waiting: 1, Selected: "th-1",
			Threads: []feedback.ThreadSummary{{ID: "th-1", Title: "Deploy check", Project: "solco", Client: "claude", Waiting: 1}},
			Detail: &feedback.Thread{ID: "th-1", Title: "Deploy check", Project: "solco", Waiting: 1, Asks: []*feedback.Ask{{
				ID: "ask-1", ThreadID: "th-1", State: feedback.StatePending,
				Questions: []feedback.Question{
					{ID: "q1", Text: "Why?", Type: "text", Required: true},
					{ID: "q2", Text: "Pick one", Type: "single", Options: []string{"A", "B"}, Required: required},
				},
			}}},
		}
		return s
	}
	attempted := func(s *Shell) bool {
		return s.feedback.native.submitting || s.feedback.native.errMsg != ""
	}

	s := newShell(false)
	tester := ui.NewTester(func(c *ui.Context) { s.nativeFeedbackPage(c) }, 1100, 760)
	tester.Frame()
	tester.Click("Why?")
	tester.Frame()
	tester.Type("line 1")
	tester.Key(ui.Shift, ui.KeyEnter)
	tester.Type("line 2")
	tester.Frame()
	if attempted(s) {
		t.Fatal("⇧↵ must not send")
	}
	if got := s.feedback.native.answerFor("ask-1", "q1").Custom; got != "line 1\nline 2" {
		t.Fatalf("answer after ⇧↵ = %q, want two lines", got)
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !attempted(s) {
		t.Fatal("↵ in the answer box must send the answer")
	}

	blocked := newShell(true) // q2 is required and unanswered
	tester = ui.NewTester(func(c *ui.Context) { blocked.nativeFeedbackPage(c) }, 1100, 760)
	tester.Frame()
	tester.Click("Why?")
	tester.Frame()
	tester.Type("because")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if attempted(blocked) {
		t.Fatal("↵ must not send while a required question is unanswered")
	}
}
