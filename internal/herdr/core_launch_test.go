package herdr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCoreAgentStatusFoldsOSCAndHook(t *testing.T) {
	cases := []struct{ osc, hook, want string }{
		{"", "", ""},
		{"working", "", "working"},
		{"", "idle", "idle"},
		{"working", "idle", "idle"}, // either source saying "waits" is enough
		{"done", "", "idle"},
		{"idle", "blocked", "blocked"}, // a person is needed: wins over everything
		{"error", "", "error"},
	}
	for _, c := range cases {
		if got := coreAgentStatus(c.osc, c.hook); got != c.want {
			t.Errorf("coreAgentStatus(%q, %q) = %q, want %q", c.osc, c.hook, got, c.want)
		}
	}
}

func TestCoreKindOfNormalisesNames(t *testing.T) {
	for in, want := range map[string]string{"Claude-Code": "claude", "cursor-agent": "cursor", " pi ": "pi", "": ""} {
		if got := coreKindOf(in); got != want {
			t.Errorf("coreKindOf(%q) = %q, want %q", in, got, want)
		}
	}
	for _, kind := range CoreAgentKinds() {
		if _, ok := coreAgentRuns[kind]; !ok {
			t.Errorf("CoreAgentKinds lists %q without a command line", kind)
		}
	}
}

func TestShellLineQuotesArgv(t *testing.T) {
	got := shellLine([]string{"claude", "--model", "opus 4", "it's", ""})
	want := `claude --model 'opus 4' 'it'\''s' ''`
	if got != want {
		t.Fatalf("shellLine = %q, want %q", got, want)
	}
}

func TestNoteCoreHookKeepsAndForgetsFacts(t *testing.T) {
	m := NewManager()
	m.NoteCoreHook("t1", "claude", "working")
	m.NoteCoreHook("t1", "", "idle") // a status-only report keeps the agent name
	if got := m.coreFact("t1"); got != (coreFact{agent: "claude", status: "idle"}) {
		t.Fatalf("fact = %+v", got)
	}
	m.NoteCoreHook("", "claude", "idle") // no terminal named: nothing to remember
	m.NoteCoreHook("t1", "", "released")
	if got := m.coreFact("t1"); got != (coreFact{}) {
		t.Fatalf("released fact not forgotten: %+v", got)
	}
}

func TestCoreStartAgentRefusesAKindWithoutACommandLine(t *testing.T) {
	_, err := NewManager().coreStartAgent("core/default", AgentStartParams{Kind: "nonsense", PaneID: "t1"})
	if !errors.Is(err, ErrCoreUnsupported) {
		t.Fatalf("err = %v, want ErrCoreUnsupported", err)
	}
}

// A real core: the command line is typed into its terminal's shell, and
// the launch transaction's two questions (identity, readiness) are answered
// from the hook's word and the OSC status.
func TestCoreStartAgentAgainstARealCore(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "argv")
	run := liveCore(t)
	run("run", "--bg", "--name", "sh")

	m := NewManager()
	const key = "core/default"
	ctx := context.Background()

	var address string
	deadline := time.Now().Add(5 * time.Second)
	for {
		ok, err := m.coreSettled(ctx, key, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			address = "t1"
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the shell never settled")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// The user's shell rc may rebuild PATH (a real `claude` would shadow a fake
	// one), so the stand-in Agent is a shell function typed into the session.
	if err := m.coreDeliverLine(key, address, "claude() { echo \"$@\" > "+marker+"; sleep 60; }"); err != nil {
		t.Fatal(err)
	}
	if info, err := m.AgentByPane(ctx, key, address); err != nil || info != nil {
		t.Fatalf("AgentByPane before launch = %+v, %v; want nil, nil", info, err)
	}
	started, err := m.StartAgent(ctx, key, AgentStartParams{Kind: "claude", PaneID: address, Args: []string{"--model", "opus 4"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(started.Argv, []string{"claude", "--model", "opus 4"}) || started.AgentInfo.PaneID != address {
		t.Fatalf("started = %+v", started)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		if got, err := os.ReadFile(marker); err == nil {
			if strings.TrimSpace(string(got)) != "--model opus 4" {
				t.Fatalf("the agent got argv %q", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the command line never reached the shell")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Nothing has said the process is an Agent yet; the hook's word makes it one.
	m.NoteCoreHook(address, "claude", "idle")
	info, err := m.AgentByPane(ctx, key, address)
	if err != nil || info == nil || info.Agent == nil || *info.Agent != "claude" || !info.InteractiveReady {
		t.Fatalf("AgentByPane after the hook = %+v, %v", info, err)
	}
	if err := m.WaitAgentState(ctx, key, address, []string{"idle"}, 2000); err != nil {
		t.Fatalf("WaitAgentState: %v", err)
	}
	if err := m.WaitAgentState(ctx, key, address, []string{"blocked"}, 300); err == nil {
		t.Fatal("WaitAgentState(blocked) returned for an idle agent")
	}
}
