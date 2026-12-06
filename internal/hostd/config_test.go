package hostd

import (
	"context"
	"testing"

	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/settings"
)

// TestCostGuardIsAPrivateOptIn: the Grok cost guard applies only after
// settings.json says "agents.grok_cost_guard": true, read per prompt.
func TestCostGuardIsAPrivateOptIn(t *testing.T) {
	dir := t.TempDir()
	guard := CostGuard(dir)
	const text = "/model claude-sonnet-5-5 1m"
	if got := guard(history.AgentGrok, text); got != "" {
		t.Fatalf("no settings file: guard on (%q)", got)
	}
	store := settings.NewFileStore(dir)
	v := settings.Default()
	v.Agents.GrokCostGuard = true
	if err := store.Save(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	if got := guard(history.AgentGrok, text); got == "" {
		t.Fatal("opted in: the 1m window must be refused")
	}
	if got := guard(history.AgentClaudeCode, text); got != "" {
		t.Fatalf("other agents are never guarded, got %q", got)
	}
	if got := guard(history.AgentGrok, "/effort high"); got != "" {
		t.Fatalf("effort is free, got %q", got)
	}
	v.Agents.GrokCostGuard = false
	_ = store.Save(context.Background(), v)
	if got := guard(history.AgentGrok, text); got != "" {
		t.Fatalf("opted out again: %q", got)
	}
}
