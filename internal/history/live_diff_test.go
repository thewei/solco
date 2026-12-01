package history

import "testing"

func TestTranscriptMessageEqualCoversStoppedContextPartsAndToolDetails(t *testing.T) {
	ctx1, ctx2 := int64(1000), int64(2000)
	det1, det2 := `{"tasks":[{"done":false}]}`, `{"tasks":[{"done":true}]}`
	ts1, ts2 := int64(10), int64(20)

	base := TranscriptMessage{
		Seq:           1,
		Role:          RoleAssistant,
		Kind:          MessageText,
		Text:          "hi",
		Stopped:       false,
		ContextTokens: &ctx1,
		Parts:         []MessagePart{{Kind: PartText, Text: "hi", Timestamp: &ts1}},
		ToolCalls:     []ToolCall{{ID: "c1", Name: "todo", Details: &det1}},
	}

	if !transcriptMessageEqual(base, base) {
		t.Fatal("identical messages must compare equal")
	}

	stopped := base
	stopped.Stopped = true
	if transcriptMessageEqual(base, stopped) {
		t.Fatal("Stopped change must be detected")
	}

	ctxChanged := base
	ctxChanged.ContextTokens = &ctx2
	if transcriptMessageEqual(base, ctxChanged) {
		t.Fatal("ContextTokens change must be detected")
	}

	partsChanged := base
	partsChanged.Parts = []MessagePart{{Kind: PartText, Text: "hi!", Timestamp: &ts1}}
	if transcriptMessageEqual(base, partsChanged) {
		t.Fatal("Parts text change must be detected")
	}

	partTSChanged := base
	partTSChanged.Parts = []MessagePart{{Kind: PartText, Text: "hi", Timestamp: &ts2}}
	if transcriptMessageEqual(base, partTSChanged) {
		t.Fatal("Parts timestamp change must be detected")
	}

	detailsChanged := base
	detailsChanged.ToolCalls = []ToolCall{{ID: "c1", Name: "todo", Details: &det2}}
	if transcriptMessageEqual(base, detailsChanged) {
		t.Fatal("ToolCall.Details change must be detected")
	}
}

func TestLiveDecoderPendingDetectsThinkingAndToolChanges(t *testing.T) {
	dec, err := NewLiveDecoder(AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	// First chunk: Claude streaming thinking block with empty Text.
	chunk1 := `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"thinking","thinking":"step 1"}]}}` + "\n"
	s1 := dec.Append([]byte(chunk1))
	if !s1.PendingChanged || s1.Pending == nil {
		t.Fatalf("first pending chunk not reported: %+v", s1)
	}

	// Second chunk: additional thinking block, Text still empty.
	chunk2 := `{"type":"assistant","timestamp":"2026-12-01T10:00:01Z","message":{"id":"m1","role":"assistant","content":[{"type":"thinking","thinking":"step 2"}]}}` + "\n"
	s2 := dec.Append([]byte(chunk2))
	if !s2.PendingChanged {
		t.Fatalf("pending thinking growth was missed: %+v", s2)
	}

	// Third chunk: tool_use block added, Text still empty.
	chunk3 := `{"type":"assistant","timestamp":"2026-12-01T10:00:02Z","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}` + "\n"
	s3 := dec.Append([]byte(chunk3))
	if !s3.PendingChanged {
		t.Fatalf("pending tool_use growth was missed: %+v", s3)
	}

	// Duplicate empty append must not report PendingChanged.
	s4 := dec.Append(nil)
	if s4.PendingChanged {
		t.Fatalf("unchanged pending should not report PendingChanged: %+v", s4)
	}
}
