package nativeui

import (
	"context"
	"strings"
	"testing"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/conversation"
	"github.com/thewei/solco/internal/herdr"
)

// TestChatBindFillsTurnsFromHistory pins the full bind path over the Codex
// rollout fixture: bounded window → items → derived turns.
func TestChatBindFillsTurnsFromHistory(t *testing.T) {
	shell, _, _ := newHistoryTestShell(t)

	shell.bindChatConversation("codex:22222222-aaaa-bbbb-cccc-000000000002")
	if shell.chatLoading {
		t.Fatal("synchronous dispatch must not leave the chat loading")
	}
	if len(shell.chatTurns) == 0 {
		t.Fatalf("turns not filled: %+v", shell.chatTurns)
	}
	// Fixture: user "Build history", assistant host with the shell tool, "Implemented.".
	foundUser, foundNarration, foundTools := false, false, false
	for _, turn := range shell.chatTurns {
		if turn.UserRow && strings.Contains(turn.Text, "Build history") {
			foundUser = true
		}
		if strings.Contains(turn.Narration, "Implemented.") {
			foundNarration = true
		}
		if len(turn.ToolRuns) > 0 {
			foundTools = true
		}
	}
	if !foundUser || !foundNarration || !foundTools {
		t.Fatalf("turns = %+v", shell.chatTurns)
	}
}

// TestChatBindStaleGenerationCannotApply pins the cancellation semantics:
// switching conversations cancels the obsolete read and a stale late result
// cannot overwrite the newer answer.
func TestChatBindStaleGenerationCannotApply(t *testing.T) {
	shell := NewShell()
	fake := newFakeHistoryView()
	shell.hist.service = fake
	shell.router.Replace("/chat")

	// First bind held in flight.
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		shell.bindChatConversation("codex:first")
	}()
	first := <-fake.openCalls

	// Switch to the second conversation while the first is in flight.
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		shell.bindChatConversation("codex:second")
	}()
	second := <-fake.openCalls
	if second.conversationID != "codex:second" {
		t.Fatalf("second bind = %q", second.conversationID)
	}

	// The latest bind applies immediately (fake Open returns no items).
	second.release <- openResult{}
	<-secondDone

	// The stale first result resolves late; it must not apply.
	first.release <- openResult{}
	<-firstDone
	if first.ctx.Err() == nil {
		t.Fatalf("superseded bind context = %v, want canceled", first.ctx.Err())
	}
	if shell.chatConversationID != "codex:second" {
		t.Fatalf("conversation id = %q", shell.chatConversationID)
	}
	if shell.chatLoading {
		t.Fatal("stale result resurrected the loading state")
	}
}

// TestOpenChatWithoutBindableSourceDegradesToTerminal pins F58 (2026-10-06):
// an agent card with neither a live session identity nor a history
// conversation must not land on /chat's "No conversation selected" empty
// state — the shell degrades to the agent's Terminal with a hint.
func TestOpenChatWithoutBindableSourceDegradesToTerminal(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "default"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1", Label: "demo", CWD: "/tmp"}},
		Tabs:     []herdr.Tab{{ID: "t1", ProjectID: "w1", Label: "main"}},
		Panes:    []herdr.Pane{{ID: "p1", ProjectID: "w1", TabID: "t1", TerminalID: "term-1"}},
	}
	s.router.Replace(routeHistory)

	s.openChat(agent.AgentCardModel{PaneID: "p1"})

	if got := s.router.Path(); got == "/chat" {
		t.Fatal("un-bindable card landed on /chat's empty state")
	}
	if got := s.router.Path(); got != routeWorkspace {
		t.Fatalf("route = %q, want the workspace", got)
	}
	if !strings.Contains(s.status, "No chat source") {
		t.Fatalf("status = %q, want the degrade hint", s.status)
	}
}

// TestChatBridgeQueuedItemsProjectAndMutate pins the page-side queue
// contract: sendChatText stacks two follow-ups, the projection lists them
// in delivery order, ReorderQueued swaps the order, CancelQueuedItem
// withdraws one entry by id and CancelQueued clears the rest.
func TestChatBridgeQueuedItemsProjectAndMutate(t *testing.T) {
	shell := NewShell()
	shell.activeInstance = "inst-1"
	shell.chatPaneID = "p1"
	shell.chatConversationID = "live:claude-code:term-1"
	shell.projection = herdr.Projection{Agents: []herdr.Agent{{
		TerminalID:   "term-1",
		PaneID:       "p1",
		Status:       "working",
		AgentSession: &herdr.AgentSessionIdentity{Agent: "claude-code", Kind: "path", Source: "transcript", Value: "unused.jsonl"},
	}}}
	bridge := NewChatBridge(shell)
	ctx := context.Background()

	if _, err := bridge.Send(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.Send(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	state := shell.chatBridgeState()
	if len(state.QueuedItems) != 2 || state.QueuedItems[0].Text != "first" || state.QueuedItems[1].Text != "second" {
		t.Fatalf("queued projection = %+v", state.QueuedItems)
	}
	for _, item := range state.QueuedItems {
		if item.ID == "" || item.State != string(conversation.Queued) {
			t.Fatalf("queued item = %+v, want id and queued state", item)
		}
	}
	if !state.Features.Reorder {
		t.Fatal("desktop bridge must advertise reorder")
	}
	firstID, secondID := state.QueuedItems[0].ID, state.QueuedItems[1].ID

	// The second entry moves to the head: delivery order follows.
	if _, err := bridge.ReorderQueued(ctx, secondID, 0); err != nil {
		t.Fatal(err)
	}
	state = shell.chatBridgeState()
	if len(state.QueuedItems) != 2 || state.QueuedItems[0].ID != secondID || state.QueuedItems[1].ID != firstID {
		t.Fatalf("queued projection after reorder = %+v", state.QueuedItems)
	}

	// An unclaimed entry's text is rewritten in place; an empty rewrite is refused.
	if !state.Features.Edit {
		t.Fatal("desktop bridge must advertise edit")
	}
	if _, err := bridge.EditQueuedItem(ctx, firstID, "first, edited"); err != nil {
		t.Fatal(err)
	}
	state = shell.chatBridgeState()
	if len(state.QueuedItems) != 2 || state.QueuedItems[1].ID != firstID || state.QueuedItems[1].Text != "first, edited" {
		t.Fatalf("queued projection after edit = %+v", state.QueuedItems)
	}
	if _, err := bridge.EditQueuedItem(ctx, firstID, "  "); err != nil {
		t.Fatal(err)
	}
	if state = shell.chatBridgeState(); state.QueuedItems[1].Text != "first, edited" || state.Outcome == "" {
		t.Fatalf("an empty edit must keep the text and say why: %+v", state)
	}

	// One entry withdraws alone; the other keeps its place.
	if _, err := bridge.CancelQueuedItem(ctx, secondID); err != nil {
		t.Fatal(err)
	}
	state = shell.chatBridgeState()
	if len(state.QueuedItems) != 1 || state.QueuedItems[0].ID != firstID {
		t.Fatalf("queued projection after single cancel = %+v", state.QueuedItems)
	}

	// CancelQueued clears the rest.
	if _, err := bridge.CancelQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if state = shell.chatBridgeState(); len(state.QueuedItems) != 0 {
		t.Fatalf("queued projection after cancel-all = %+v", state.QueuedItems)
	}
}

// TestGrokCostGuardCoversEverySendPath: the count-billed plan's guard
// (agentcatalog.Blocked) refuses the large window and Fast through the plain
// send, the barge-in send and a queued follow-up's edit, never queueing them.
func TestGrokCostGuardCoversEverySendPath(t *testing.T) {
	shell := NewShell()
	shell.activeInstance = "inst-1"
	shell.chatPaneID = "p1"
	shell.chatConversationID = "live:grok:term-1"
	shell.projection = herdr.Projection{Agents: []herdr.Agent{{
		TerminalID:   "term-1",
		PaneID:       "p1",
		Status:       "working",
		AgentSession: &herdr.AgentSessionIdentity{Agent: "grok", Kind: "session", Source: "hook", Value: "s1"},
	}}}
	bridge := NewChatBridge(shell)
	ctx := context.Background()

	// Off by default: the guard is a private opt-in (settings.json).
	if _, err := bridge.Send(ctx, "/model claude-sonnet-5-5 1m"); err != nil {
		t.Fatal(err)
	}
	if got := shell.chatBridgeState(); len(got.QueuedItems) != 1 {
		t.Fatalf("unguarded send must queue, got %+v", got.QueuedItems)
	}
	shell.chatOutcome = ""
	if _, err := bridge.CancelQueued(ctx); err != nil {
		t.Fatal(err)
	}
	shell.settings.Agents.GrokCostGuard = true

	if _, err := bridge.Send(ctx, "/model claude-sonnet-5-5 1m"); err != nil {
		t.Fatal(err)
	}
	if got := shell.chatBridgeState(); len(got.QueuedItems) != 0 || !strings.Contains(shell.chatOutcome, "large context window") {
		t.Fatalf("send: queued=%+v outcome=%q", got.QueuedItems, shell.chatOutcome)
	}

	shell.chatOutcome = ""
	if _, err := bridge.InterruptAndSend(ctx, "/context-window 1m"); err != nil {
		t.Fatalf("interrupt-and-send must refuse quietly, got %v", err)
	}
	if !strings.Contains(shell.chatOutcome, "large context window") || len(shell.chatBridgeState().QueuedItems) != 0 {
		t.Fatalf("interrupt-and-send: outcome=%q", shell.chatOutcome)
	}

	if _, err := bridge.Send(ctx, "ordinary follow-up"); err != nil {
		t.Fatal(err)
	}
	items := shell.chatBridgeState().QueuedItems
	if len(items) != 1 {
		t.Fatalf("ordinary follow-up not queued: %+v", items)
	}
	shell.chatOutcome = ""
	if _, err := bridge.EditQueuedItem(ctx, items[0].ID, "/model x fast"); err != nil {
		t.Fatal(err)
	}
	if got := shell.chatBridgeState().QueuedItems; len(got) != 1 || got[0].Text != "ordinary follow-up" || !strings.Contains(shell.chatOutcome, "Fast tier") {
		t.Fatalf("edit: queued=%+v outcome=%q", got, shell.chatOutcome)
	}
}
