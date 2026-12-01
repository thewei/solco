package agentstatus

import (
	"testing"
	"time"
)

// hook feeds a hook status and returns what the caller should apply.
func hook(s *Store, pane, status string, at time.Time) (string, bool) {
	return s.ApplyHookStatus(pane, status, at)
}

func TestStoreProtocolWinsWhileTransient(t *testing.T) {
	s := NewStore()
	// Native working report, then the same agent's own hook fires
	// working seconds later: the hook is dropped, the protocol stream
	// stays authoritative.
	if st, ok := s.ApplyProgramReport("p1", []byte("state=working:app=claude-code"), base); !ok || st != "working" {
		t.Fatalf("report: %q ok=%v", st, ok)
	}
	if st, applied := hook(s, "p1", "working", base.Add(time.Second)); applied {
		t.Fatalf("hook passed mid-flight: %q", st)
	}
	// A blocked transition arrives through the protocol; the hook's
	// blocked is still dropped.
	s.ApplyProgramReport("p1", []byte("state=blocked:kind=permission"), base.Add(2*time.Second))
	if st, applied := hook(s, "p1", "blocked", base.Add(3*time.Second)); applied {
		t.Fatalf("hook passed blocked: %q", st)
	}
	if st := s.Display("p1"); st != "blocked" {
		t.Fatalf("display = %q", st)
	}
}

func TestStoreHookTakesOverAfterSurvivor(t *testing.T) {
	s := NewStore()
	// A native session ends with done; the record survives.
	s.ApplyProgramReport("p1", []byte("state=done:msg=RG9uZQ=="), base)
	// A hook-only program (an older agent) starts in the same pane:
	// nothing transient stands, so the hook takes the pane back.
	if st, applied := hook(s, "p1", "working", base.Add(5*time.Second)); !applied || st != "working" {
		t.Fatalf("hook takeover: %q applied=%v", st, applied)
	}
	// From here the protocol stream re-takes the pane the moment it
	// speaks, and hooks are suppressed again mid-flight.
	s.ApplyProgramReport("p1", []byte("state=working"), base.Add(6*time.Second))
	if _, applied := hook(s, "p1", "blocked", base.Add(7*time.Second)); applied {
		t.Fatal("hook suppressed expectation failed")
	}
}

func TestStoreReleasedDropsTransient(t *testing.T) {
	s := NewStore()
	s.ApplyProgramReport("p1", []byte("state=working"), base)
	// released mirrors process exit: it always passes and clears the
	// transient record.
	if st, applied := hook(s, "p1", "released", base.Add(time.Second)); !applied || st != "released" {
		t.Fatalf("released: %q applied=%v", st, applied)
	}
	// With the working record gone, the next hook event applies.
	if _, applied := hook(s, "p1", "idle", base.Add(2*time.Second)); !applied {
		t.Fatal("hook after released dropped")
	}
}

func TestStoreNoHeartbeatRequiredForNativeTransient(t *testing.T) {
	s := NewStore()
	s.ApplyProgramReport("p1", []byte("state=working"), base)
	// Even after a long-running job is silent, the protocol requires
	// no heartbeat. Only a real lifecycle transition ends its authority.
	for _, age := range []time.Duration{time.Minute, 3 * time.Minute, time.Hour} {
		if st, applied := hook(s, "p1", "idle", base.Add(age)); applied || st != "working" {
			t.Fatalf("false timeout after %s: %q applied=%v", age, st, applied)
		}
	}
}

func TestStoreInvalidBodyNoop(t *testing.T) {
	s := NewStore()
	s.ApplyProgramReport("p1", []byte("state=working"), base)
	if _, ok := s.ApplyProgramReport("p1", []byte("state=thinking"), base); ok {
		t.Fatal("invalid body accepted")
	}
	// The pane still shows the last valid state.
	if st := s.Display("p1"); st != "working" {
		t.Fatalf("display = %q", st)
	}
}

func TestVerifiedAgentEndRetiresOnlyInFlightOSCAndKeepsCompletedRecords(t *testing.T) {
	s := NewStore()
	s.ApplyProgramReport("p1", []byte("state=working:id=active:app=omp"), base)
	s.ApplyProgramReport("p1", []byte("state=done:id=finished:app=omp"), base)
	s.ApplyProgramReport("p1", []byte("state=blocked:id=child:app=omp"), base)
	if got := s.Display("p1"); got != "blocked" {
		t.Fatalf("setup status=%q", got)
	}
	// A simple Herdr/spool idle or Solco hook idle must not defeat OSC
	// until the provider itself emits an identity-verified agent_end.
	if _, applied := s.ApplySolcoHookStatus("p1", "idle", base); applied {
		t.Fatal("unverified hook overrode OSC status")
	}
	if got := s.ApplyVerifiedAgentEnd("p1"); got != "done" {
		t.Fatalf("run completion did not keep finished native record: %q", got)
	}
	if s.HasTransient("p1") {
		t.Fatal("finished run retained in-flight OSC")
	}
	// The next run legitimately reenters working.
	s.ApplyProgramReport("p1", []byte("state=working:id=active:app=omp"), base.Add(time.Second))
	if got := s.Display("p1"); got != "working" {
		t.Fatalf("new run status=%q", got)
	}
}

func TestStorePaneClosed(t *testing.T) {
	s := NewStore()
	s.ApplyProgramReport("p1", []byte("state=working"), base)
	s.PaneClosed("p1")
	// A fresh pane starts from whichever source speaks first; hooks are
	// no longer suppressed by the dead pane's records.
	if _, applied := hook(s, "p1", "idle", base.Add(time.Second)); !applied {
		t.Fatal("closed pane still suppresses hooks")
	}
	if st := s.Display("p1"); st != "idle" {
		t.Fatalf("display = %q", st)
	}
}

func TestOSCPriorityMultiRecordsAndHookOrigins(t *testing.T) {
	s := NewStore()
	s.ApplyProgramReport("p", []byte("state=working:app=claude-code"), base)
	s.ApplyProgramReport("p", []byte("state=blocked:id=child"), base.Add(time.Second))
	if got, ok := s.ApplyProgramReport("p", []byte("state=idle"), base.Add(2*time.Second)); !ok || got != "blocked" {
		t.Fatalf("root idle must preserve blocked child, got %q ok=%v", got, ok)
	}
	if got, applied := s.ApplySolcoHookStatus("p", "idle", base.Add(4*time.Minute)); applied || got != "blocked" {
		t.Fatalf("no heartbeat requirement, got %q applied=%v", got, applied)
	}
	if got, applied := s.ApplyHerdrHookStatus("p", "working", base.Add(5*time.Minute)); applied || got != "blocked" {
		t.Fatalf("Herdr must not override native record: %q %v", got, applied)
	}
	s.ApplyProgramReport("p", []byte("state=clear:id=child"), base.Add(6*time.Minute))
	if got, applied := s.ApplySolcoHookStatus("p", "working", base.Add(7*time.Minute)); !applied || got != "working" {
		t.Fatalf("Solco hook takes over idle native: %q %v", got, applied)
	}
	if got, applied := s.ApplyHerdrHookStatus("p", "blocked", base.Add(8*time.Minute)); applied || got != "working" {
		t.Fatalf("Herdr fallback overrode Solco: %q %v", got, applied)
	}
	if got := s.Display("p"); got != "working" {
		t.Fatalf("read path disagrees with source arbitration: %q", got)
	}
}

func TestOSC7501ControlAndSurvivors(t *testing.T) {
	s := NewStore()
	s.ApplyProgramReport("p", []byte("state=working:id=active"), base)
	s.ApplyProgramReport("p", []byte("state=done:id=finished"), base)
	s.ApplyControl("p", ControlPrompt)
	if got := s.Display("p"); got != "done" {
		t.Fatalf("prompt dropped completed record: %q", got)
	}
	s.ApplyProgramReport("p", []byte("state=blocked"), base)
	s.ApplyControl("p", ControlReset)
	if got := s.Display("p"); got != "" {
		t.Fatalf("full reset retained records: %q", got)
	}
}

// Herdr's runtime-measured `blocked` outranks a Solco `working`: omp/pi have
// no Solco status hook, only the chat stream's run-level working, and that
// stale working used to mask every ask/approval prompt the agent parked on
// (2026-11-06). Only the Solco source yields; a live OSC record keeps its
// authority, and anything but blocked still loses to the Solco hook.
func TestDisplayForLetsRuntimeBlockedOutrankSolcoWorking(t *testing.T) {
	s := NewStore()
	s.ApplySolcoHookStatus("p", "working", base)
	if got := s.DisplayFor("p", "blocked"); got != "blocked" {
		t.Fatalf("runtime blocked masked by Solco working: %q", got)
	}
	if got := s.DisplayFor("p", "idle"); got != "working" {
		t.Fatalf("only blocked may outrank the Solco source: %q", got)
	}
	if got := s.DisplayFor("p", ""); got != "working" {
		t.Fatalf("no runtime fact must keep the Solco word: %q", got)
	}
	s.ApplySolcoHookStatus("p", "idle", base)
	if got := s.DisplayFor("p", "blocked"); got != "idle" {
		t.Fatalf("an idle Solco word is not a working run to outrank: %q", got)
	}
	s.ApplyProgramReport("q", []byte("state=working"), base)
	if got := s.DisplayFor("q", "blocked"); got != "working" {
		t.Fatalf("a live native record keeps its authority: %q", got)
	}
	if got := s.DisplayFor("none", "blocked"); got != "" {
		t.Fatalf("an unknown pane has no override: %q", got)
	}
}

// A chat-stream word is a guess about the run; only a Herdr edge measured
// after it (strictly newer state_change_seq) may retire it. Hook words, live
// OSC records and the first observation (the baseline) never do.
func TestObserveRetiresStreamGuessOnlyOnNewerRuntimeEdge(t *testing.T) {
	s := NewStore()
	s.Observe("p", "idle", 10) // baseline: Herdr last said idle at seq 10
	s.ApplyStreamRunStart("p", base)
	s.Observe("p", "idle", 10) // the same stale idle: not an edge
	if got := s.Display("p"); got != "working" {
		t.Fatalf("a stale idle must not retire the run: %q", got)
	}
	s.Observe("p", "working", 11) // runtime caught up: consistent, no retirement
	if got := s.Display("p"); got != "working" {
		t.Fatalf("runtime working agrees with the guess: %q", got)
	}
	s.Observe("p", "done", 12) // the run ended and agent_end never came
	if got := s.Display("p"); got != "" {
		t.Fatalf("a lost agent_end left the Stop stuck: %q", got)
	}
	if got, applied := s.ApplyHerdrHookStatus("p", "idle", base); !applied || got != "idle" {
		t.Fatalf("after retirement Herdr's spool leads again: %q %v", got, applied)
	}

	// agent_end (idle) then a run the stream never announced.
	s.ApplyStreamRunStart("q", base)
	s.ApplyVerifiedAgentEnd("q")
	s.Observe("q", "idle", 20)
	if got := s.Display("q"); got != "idle" {
		t.Fatalf("first observation after the guess is only the baseline: %q", got)
	}
	s.Observe("q", "working", 21)
	if got := s.Display("q"); got != "" {
		t.Fatalf("a run Herdr measured after agent_end must not read idle: %q", got)
	}

	// Herdr restarted: its counter went back; re-baseline, never retire.
	s.ApplyStreamRunStart("r", base)
	s.Observe("r", "working", 500)
	s.Observe("r", "idle", 3)
	if got := s.Display("r"); got != "working" {
		t.Fatalf("a counter reset is not an edge: %q", got)
	}

	// Real hooks and OSC are not guesses.
	s.ApplySolcoHookStatus("h", "working", base)
	s.Observe("h", "idle", 1)
	s.Observe("h", "idle", 2)
	if got := s.Display("h"); got != "working" {
		t.Fatalf("a provider hook word was retired: %q", got)
	}
	s.ApplyProgramReport("o", []byte("state=working"), base)
	s.Observe("o", "idle", 1)
	s.Observe("o", "idle", 2)
	if got := s.Display("o"); got != "working" {
		t.Fatalf("a live OSC record was retired: %q", got)
	}
}

func TestObserveRetiresHookWorkingAfterRuntimeObservedWorkingThenIdle(t *testing.T) {
	s := NewStore()
	s.ApplySolcoHookStatus("h", "working", base)
	s.Observe("h", "idle", 1)
	s.Observe("h", "working", 2) // runtime entered active phase after hook
	if got := s.Display("h"); got != "working" {
		t.Fatalf("while working: %q", got)
	}
	s.Observe("h", "idle", 3) // runtime returned idle -> stale hook working must retire
	if got := s.Display("h"); got != "" {
		t.Fatalf("stale hook working stayed %q after working->idle edge", got)
	}
}

func TestTranscriptAndVerifiedInterruptedLifecycle(t *testing.T) {
	s := NewStore()
	s.ApplySolcoHookStatus("p", "working", base)
	s.Observe("p", "idle", 10)
	if got, applied := s.ApplyTranscriptInterrupted("p"); !applied || got != "interrupted" {
		t.Fatalf("ApplyTranscriptInterrupted = %q, %v", got, applied)
	}
	// Duplicate call returns applied=false
	if got, applied := s.ApplyTranscriptInterrupted("p"); applied || got != "interrupted" {
		t.Fatalf("duplicate ApplyTranscriptInterrupted = %q, %v", got, applied)
	}
	// Same seq working/idle does not overwrite transcript interrupted
	s.Observe("p", "idle", 11)
	if got := s.Display("p"); got != "interrupted" {
		t.Fatalf("idle after transcript interrupted = %q", got)
	}
	// Strictly newer runtime working retires interrupted
	s.Observe("p", "working", 12)
	if got := s.Display("p"); got != "" {
		t.Fatalf("new runtime working must retire interrupted, got %q", got)
	}

	// Stream aborted run
	s.ApplyStreamRunStart("q", base)
	if got := s.ApplyVerifiedAgentInterrupted("q"); got != "interrupted" {
		t.Fatalf("ApplyVerifiedAgentInterrupted = %q", got)
	}
	s.Observe("q", "idle", 20)
	if got := s.Display("q"); got != "interrupted" {
		t.Fatalf("idle at baseline after stream abort = %q", got)
	}
	s.Observe("q", "working", 21)
	if got := s.Display("q"); got != "" {
		t.Fatalf("new run after stream abort must clear interrupted, got %q", got)
	}
}
