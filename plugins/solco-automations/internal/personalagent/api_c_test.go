package personalagent

import (
	"testing"
)

// The CLI surface of stage C: events and progress.
func TestAPIStageCCommands(t *testing.T) {
	s, _ := openTest(t)
	api := &API{Store: s}
	created, _ := call(t, api, `{"requestId":"r1","name":"Ada"}`, "assistant", "create")
	id := created["assistant"].(map[string]any)["id"].(string)

	// Events and progress.
	g, _ := call(t, api, `{"requestId":"g1","assistantId":"`+id+`","title":"Be useful"}`, "assistant", "goal", "create")
	gid := g["goal"].(map[string]any)["id"].(string)
	if _, err := call(t, api, `{"requestId":"p1","note":"checked"}`, "assistant", "goal", "progress", gid); err != nil {
		t.Fatal(err)
	}
	evs, err := call(t, api, ``, "assistant", "event", "list", id, "--after", "0")
	if err != nil || len(evs["events"].([]any)) != 1 {
		t.Fatalf("events = %v %v", evs, err)
	}
}
