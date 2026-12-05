package nativeui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/chatsession"
	"github.com/thewei/solco/internal/conversation"
)

func TestMatchNativeComposerTrigger(t *testing.T) {
	cases := []struct {
		in   string
		want *nativeComposerTrigger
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

func TestBuildChatTurnSegmentsChronologicalAndAdjacentAggregation(t *testing.T) {
	turn := chatsession.ChatTurn{
		Steps: []chatsession.ChatStep{
			{Kind: "thinking", Text: "plan step 1"},
			{Kind: "thinking", Text: "plan step 2"},
			{Kind: "tool", ToolName: "Read", ToolInput: "a.go"},
			{Kind: "tool", ToolName: "Read", ToolInput: "b.go"},
			{Kind: "narration", Text: "Intermediate explanation"},
			{Kind: "thinking", Text: "verify edit"},
			{Kind: "tool", ToolName: "Bash", ToolInput: "go test ./..."},
			{Kind: "narration", Text: "All green."},
		},
	}
	segs := buildChatTurnSegments(turn, nil)
	wantKinds := []string{"thinking", "tools", "text", "thinking", "tools", "text"}
	if len(segs) != len(wantKinds) {
		t.Fatalf("len(segs) = %d, want %d (%+v)", len(segs), len(wantKinds), segs)
	}
	for i, want := range wantKinds {
		if segs[i].Kind != want {
			t.Fatalf("segs[%d].Kind = %q, want %q", i, segs[i].Kind, want)
		}
	}
	if len(segs[0].Thinking) != 2 {
		t.Fatalf("adjacent thinking not aggregated: %+v", segs[0].Thinking)
	}
	if len(segs[1].Tools) != 2 {
		t.Fatalf("adjacent tools not aggregated: %+v", segs[1].Tools)
	}
	if got := chatToolGroupSummary(segs[1].Tools); got != "2 tool calls · Read ×2" {
		t.Fatalf("chatToolGroupSummary = %q, want %q", got, "2 tool calls · Read ×2")
	}
}

func TestComposerInputHeightFocusAware(t *testing.T) {
	if got := composerInputHeight("", false); got != composerHeightUnfocused {
		t.Fatalf("unfocused empty = %v, want %v", got, composerHeightUnfocused)
	}
	if got := composerInputHeight("single line", false); got != composerHeightUnfocused {
		t.Fatalf("unfocused single line = %v, want %v", got, composerHeightUnfocused)
	}
	if got := composerInputHeight("", true); got != composerHeightFocused {
		t.Fatalf("focused empty = %v, want %v", got, composerHeightFocused)
	}
	if got := composerInputHeight("a\nb\nc\nd", true); got <= composerHeightFocused || got >= composerHeightMax {
		t.Fatalf("4-line height = %v, want between %v and %v", got, composerHeightFocused, composerHeightMax)
	}
	long := ""
	for i := 0; i < 30; i++ {
		long += "line\n"
	}
	if got := composerInputHeight(long, true); got != composerHeightMax {
		t.Fatalf("very long height = %v, want cap %v", got, composerHeightMax)
	}
}

func TestContextAndEffortHelpers(t *testing.T) {
	if got := formatContextTokens(850); got != "850" {
		t.Fatalf("formatContextTokens(850) = %q", got)
	}
	if got := formatContextTokens(132400); got != "132k" {
		t.Fatalf("formatContextTokens(132400) = %q", got)
	}
	if got := formatContextTokens(1_200_000); got != "1.2M" {
		t.Fatalf("formatContextTokens(1.2M) = %q", got)
	}
	if got := contextLevel(0.5); got != "" {
		t.Fatalf("contextLevel(0.5) = %q", got)
	}
	if got := contextLevel(0.75); got != "warn" {
		t.Fatalf("contextLevel(0.75) = %q", got)
	}
	if got := contextLevel(0.92); got != "full" {
		t.Fatalf("contextLevel(0.92) = %q", got)
	}

	cat := ChatCatalog{
		Commands: []ChatCatalogEntry{{Name: "/compact", Insert: "/compact"}},
		Efforts:  []ChatCatalogEffort{{Label: "Low", Send: "/effort low"}, {Label: "High", Send: "/effort high"}},
	}
	if !catalogHasCompact(cat) {
		t.Fatal("expected catalogHasCompact to detect /compact")
	}
	effs := activeCatalogEfforts(cat, "claude-opus")
	if len(effs) != 2 {
		t.Fatalf("activeCatalogEfforts = %+v, want 2", effs)
	}
	if got := currentEffortLabel(effs, "claude-opus", "High"); got != "High" {
		t.Fatalf("currentEffortLabel = %q, want High", got)
	}
}

func TestExtractLongPasteAndDraftStash(t *testing.T) {
	var big string
	for i := 0; i < 20; i++ {
		big += "stack frame line\n"
	}
	rem, pasted, ok := extractLongPaste("Fix this: ", "Fix this: "+big)
	if !ok || rem != "Fix this: " || pasted != big {
		t.Fatalf("extractLongPaste = (%q, len=%d, %v)", rem, len(pasted), ok)
	}
	// A paste at the very end of a CJK draft must not index past the prefix.
	if _, _, ok := extractLongPaste("你好", "你好"+big); !ok {
		t.Fatal("paste appended after multibyte text must fold")
	}
	if _, _, shortOk := extractLongPaste("hi", "hi there"); shortOk {
		t.Fatal("short edit must not trigger long paste fold")
	}

	var nc nativeChatState
	nc.setDraft("c1", "work in progress")
	if !nc.stashDraft("c1") {
		t.Fatal("expected stashDraft to succeed")
	}
	if nc.draftFor("c1") != "" {
		t.Fatalf("draft should be cleared after stash, got %q", nc.draftFor("c1"))
	}
	if !nc.restoreStashedDraft("c1") || nc.draftFor("c1") != "work in progress" {
		t.Fatalf("restoreStashedDraft failed, draft=%q", nc.draftFor("c1"))
	}
}

func TestFilterPromptHistory(t *testing.T) {
	items := []string{"first prompt", "fix build error", "first prompt", "deploy release"}
	all := filterPromptHistory(items, "")
	if len(all) != 3 || all[0] != "deploy release" || all[1] != "first prompt" {
		t.Fatalf("newest-first dedup failed: %+v", all)
	}
	hits := filterPromptHistory(items, "BUILD")
	if len(hits) != 1 || hits[0] != "fix build error" {
		t.Fatalf("fuzzy filter failed: %+v", hits)
	}
}

func TestComposerInputMode(t *testing.T) {
	if got := composerInputMode("!git status"); got != "shell" {
		t.Fatalf("got %q, want shell", got)
	}
	if got := composerInputMode("!!ls -la"); got != "shell-local" {
		t.Fatalf("got %q, want shell-local", got)
	}
	if got := composerInputMode("/btw what does this flag do?"); got != "btw" {
		t.Fatalf("got %q, want btw", got)
	}
	if got := composerInputMode("normal prompt"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestEstimateDraftTokensAndQuoteReply(t *testing.T) {
	if got := estimateDraftTokens("short", nil); got != 0 {
		t.Fatalf("short draft tokens = %d, want 0", got)
	}
	long := strings.Repeat("abcd", 200) // 800 runes -> 200 tokens
	if got := estimateDraftTokens(long, nil); got != 200 {
		t.Fatalf("long draft tokens = %d, want 200", got)
	}
	q := formatQuotedReply("line 1\nline 2")
	if q != "> line 1\n> line 2\n\n" {
		t.Fatalf("formatQuotedReply = %q", q)
	}
}

func TestNativeComposerEnterSubmitsAndShiftEnterBreaksLine(t *testing.T) {
	s := NewShell()
	s.chatConversationID = "conv-1"
	s.chatPaneID = "w1:p1"
	s.nativeChat.catalogProvider = "claude"
	s.nativeChat.catalogRoot = "/tmp"
	s.nativeChat.catalog = ChatCatalog{
		Commands: []ChatCatalogEntry{
			{Name: "/compact", Detail: "Compact", Insert: "/compact"},
			{Name: "/model", Detail: "Model", Insert: "/model"},
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		s.nativeChatBody(c)
	}, 960, 720)
	tester.Frame()

	// 1. Focus composer, type text, press Enter -> must submit and clear draft (not insert newline).
	tester.Click("Chat composer")
	tester.Frame()
	tester.Type("hello world")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()

	if got := s.nativeChat.draftFor("conv-1"); got != "" {
		t.Fatalf("draft after Enter = %q, want empty (submitted)", got)
	}
	hist := s.nativeChat.promptHistory["conv-1"]
	if len(hist) != 1 || hist[0] != "hello world" {
		t.Fatalf("promptHistory = %+v, want [\"hello world\"]", hist)
	}

	// 2. Shift+Enter must insert a newline without submitting; Enter submits both lines.
	tester.Type("line 1")
	tester.Key(ui.Shift, ui.KeyEnter)
	tester.Type("line 2")
	tester.Frame()
	if got := s.nativeChat.draftFor("conv-1"); got != "line 1\nline 2" {
		t.Fatalf("draft after Shift+Enter = %q, want %q", got, "line 1\\nline 2")
	}
	if len(s.nativeChat.promptHistory["conv-1"]) != 1 {
		t.Fatalf("Shift+Enter must not submit, promptHistory = %+v", s.nativeChat.promptHistory["conv-1"])
	}

	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if got := s.nativeChat.draftFor("conv-1"); got != "" {
		t.Fatalf("draft after multiline Enter = %q, want empty", got)
	}
	hist = s.nativeChat.promptHistory["conv-1"]
	if len(hist) != 2 || hist[1] != "line 1\nline 2" {
		t.Fatalf("promptHistory = %+v, want 2nd entry \"line 1\\nline 2\"", hist)
	}

	// 3. Up arrow on empty draft recalls previous prompt; Down returns to empty.
	tester.Key(0, ui.KeyUp)
	tester.Frame()
	if got := s.nativeChat.draftFor("conv-1"); got != "line 1\nline 2" {
		t.Fatalf("draft after Up history recall = %q, want %q", got, "line 1\\nline 2")
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if got := s.nativeChat.draftFor("conv-1"); got != "" {
		t.Fatalf("draft after Down back to present = %q, want empty", got)
	}

	// 4. Autocomplete open: Down moves selection, Enter inserts completion (does not submit or add newline).
	tester.Type("/")
	tester.Frame()
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if got := s.nativeChat.draftFor("conv-1"); got != "/model " {
		t.Fatalf("draft after Down+Enter on slash menu = %q, want %q", got, "/model ")
	}
	if len(s.nativeChat.promptHistory["conv-1"]) != 2 {
		t.Fatalf("autocomplete Enter must not submit, promptHistory = %+v", s.nativeChat.promptHistory["conv-1"])
	}
}
