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
