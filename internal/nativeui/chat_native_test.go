package nativeui

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/chatsession"
	"github.com/thewei/solco/internal/conversation"
)

func TestMatchNativeComposerTrigger(t *testing.T) {
	cases := []struct {
		in    string
		want  *nativeComposerTrigger
	}{
		{"/mod", &nativeComposerTrigger{Kind: "slash", Start: 0, Query: "mod"}},
		{"hello $sk", &nativeComposerTrigger{Kind: "dollar", Start: 6, Query: "sk"}},
		{"请查看@src/app.go", &nativeComposerTrigger{Kind: "at", Start: len("请查看"), Query: "src/app.go"}},
		{"https://example.com", nil},
		{"5/3", nil},
		{"and/or", nil},
	}
	for _, tc := range cases {
		got := matchNativeComposerTrigger(tc.in)
		if tc.want == nil {
			if got != nil {
				t.Errorf("matchNativeComposerTrigger(%q) = %+v, want nil", tc.in, got)
			}
			continue
		}
		if got == nil || *got != *tc.want {
			t.Errorf("matchNativeComposerTrigger(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestSplitChatTurnPartsSeparatesThinkingAndTools(t *testing.T) {
	initThink := "initial thought"
	turn := chatsession.ChatTurn{
		Thinking: &initThink,
		Steps: []chatsession.ChatStep{
			{Kind: "thinking", Text: "second thought"},
			{Kind: "tool", ToolName: "Bash", ToolInput: "go test ./...", ToolOutput: "PASS", SubagentIDs: []string{"sub-1"}},
		},
	}
	parts := splitChatTurnParts(turn)
	if parts.Thinking != "initial thought\n\nsecond thought" {
		t.Fatalf("Thinking = %q", parts.Thinking)
	}
	if len(parts.Tools) != 1 || parts.Tools[0].Name != "Bash" {
		t.Fatalf("Tools = %+v", parts.Tools)
	}
	if len(parts.SubagentIDs) != 1 || parts.SubagentIDs[0] != "sub-1" {
		t.Fatalf("SubagentIDs = %+v", parts.SubagentIDs)
	}
}

func TestNativeChatBodyRendersHeadless(t *testing.T) {
	s := NewShell()
	s.chatConversationID = "conv-1"
	s.chatPaneID = "w1:p1"
	thinking := "Analyzing the patch"
	s.chatTurns = []conversation.TimelineTurn{
		{UserRow: true, Text: "Please check this"},
		{
			Narration: "Looks **good** to me.\n\n```go\nfmt.Println(1)\n```",
			Thinking:  &thinking,
		},
	}
	tester := ui.NewTester(func(c *ui.Context) {
		s.nativeChatBody(c)
	}, 960, 720)
	tester.Frame()
	if s.chatWebview != nil {
		t.Fatalf("expected nativeChatBody to never instantiate chatWebview")
	}
}
