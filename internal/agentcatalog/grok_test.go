package agentcatalog

import (
	"testing"

	"github.com/thewei/solco/internal/history"
)

func TestParseGrokModelsSkipsTheDefaultAlias(t *testing.T) {
	out := "You are logged in with cursor.com.\n\nDefault model: claude-sonnet-5-5\n\nAvailable models:\n  - default\n  - grok-4.7\n  * claude-sonnet-5-5 (default)\n  - gemini-3.8-flash\n"
	got := parseGrokModels(out)
	if len(got) != 3 || got[0].ID != "grok-4.7" || got[1].ID != "claude-sonnet-5-5" || got[2].ID != "gemini-3.8-flash" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseGrokSkillsKeepsInvocableAndDropsBuiltinCollisions(t *testing.T) {
	data := []byte(`{"skills":[
		{"name":"think","description":"Plan first","userInvocable":true},
		{"name":"hidden","description":"x","userInvocable":false},
		{"name":"login","description":"collides with /login"},
		{"name":"model","description":"collides with /model"},
		{"name":"think","description":"dup"},
		{"name":"bare"}]}`)
	got, ok := parseGrokSkills(data)
	if !ok || len(got) != 2 || got[0].Name != "/think" || got[0].Insert != "/think " || got[0].Detail != "Plan first" || got[1].Name != "/bare" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if _, ok := parseGrokSkills([]byte("not json")); ok {
		t.Fatal("garbage must report !ok so the folder scan takes over")
	}
}

func TestGrokDefaultModelReadsTheModelsTable(t *testing.T) {
	config := "default = \"top-level-not-this\"\n\n[ui]\ndefault = \"nope\"\n\n[models]\ndefault = \"claude-sonnet-5-5\"\ndefault_reasoning_effort = \"high\"\n"
	if got := grokDefaultModel(config); got != "claude-sonnet-5-5" {
		t.Fatalf("got %q", got)
	}
	if got := grokDefaultModel("[ui]\npermission_mode = \"ask\"\n"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestGrokClassifyAndVerbs(t *testing.T) {
	g := history.AgentGrok
	cases := map[string]Kind{
		"/model gpt-5.5":    "",
		"/effort low":       "",
		"/models":           KindTerminal,
		"/plan fix the bug": KindTerminal,
		"/hooks":            KindTerminal,
		"/some-skill do it": "",
		"just a prompt":     "",
	}
	for text, want := range cases {
		if got := Classify(g, text); got != want {
			t.Errorf("Classify(%q) = %q, want %q", text, got, want)
		}
	}
	if ModelVerb(g) != "/model " || EffortVerb(g) != "/effort " || !IsCompact("/compact") {
		t.Fatal("verbs")
	}
}

func TestGrokBuiltinsNeverEndTheAgentOrRaiseCost(t *testing.T) {
	for _, entry := range grokBuiltins() {
		switch entry.Name {
		case "/quit", "/exit", "/delete", "/logout", "/always-approve", "/imagine", "/imagine-video", "/deep-research",
			"/model", "/effort", "/context-window":
			t.Errorf("%s must not be offered", entry.Name)
		}
	}
}

func TestGrokCostGuardBlocksLargeWindowAndFast(t *testing.T) {
	g := history.AgentGrok
	blocked := []string{
		"/model", "/m", "/model claude-sonnet-5-5 1m", "/model claude-sonnet-5-5 500k high", "/model claude-sonnet-5-5 300k max",
		"/model composer-2.5 fast", "/model grok-4.7[fast=true]", "/model x 1.5m", "/MODEL X FAST",
		"/context-window 1m", "/context-window",
	}
	for _, text := range blocked {
		if Blocked(g, text) == "" {
			t.Errorf("%q must be blocked", text)
		}
	}
	allowed := []string{
		"/effort", "/effort low", "/effort high", "/effort xhigh", "/effort max", "/model claude-sonnet-5-5", "/model gemini-3.8-flash high",
		"/model Grok 4.6", "/compact", "/plan fix it", "/some-skill do it", "ordinary prompt mentioning /context-window 1m", "",
	}
	for _, text := range allowed {
		if reason := Blocked(g, text); reason != "" {
			t.Errorf("%q must pass, got %q", text, reason)
		}
	}
	// Other agents are untouched.
	for _, p := range []history.AgentID{history.AgentClaudeCode, history.AgentCursor, history.AgentAntigravity, history.AgentCodex} {
		if Blocked(p, "/model x 1m") != "" {
			t.Errorf("%s must not be guarded", p)
		}
	}
	if efforts := efforts(EffortVerb(g), grokEfforts...); len(efforts) != 4 || efforts[0].Send != "/effort low" {
		t.Fatalf("efforts = %+v", efforts)
	}
}
