package nativeui

import (
	"github.com/thewei/solco/internal/agent"
	"testing"
)

func TestNormalizeRuntimeStatus(t *testing.T) {
	cases := map[string]agent.OperationalState{
		"blocked": agent.OpNeedsAttention, "failed": agent.OpNeedsAttention, "ERROR": agent.OpNeedsAttention,
		"working": agent.OpWorking, "pending": agent.OpWorking, "launch_pending": agent.OpWorking,
		"done": agent.OpReadyForReview, "completed": agent.OpReadyForReview,
		"interrupted": agent.OpInterrupted, "aborted": agent.OpInterrupted, "USER_CANCELED": agent.OpInterrupted,
		"idle": agent.OpIdle, "": agent.OpIdle, "mystery": agent.OpIdle,
		"resolved": agent.OpResolved,
	}
	for raw, want := range cases {
		if got := agent.ParseOperationalState(raw); got != want {
			t.Fatalf("agent.ParseOperationalState(%q) = %v, want %v", raw, got, want)
		}
	}
	if agent.OperationalPriority(agent.OpNeedsAttention) >= agent.OperationalPriority(agent.OpWorking) ||
		agent.OperationalPriority(agent.OpWorking) >= agent.OperationalPriority(agent.OpReadyForReview) ||
		agent.OperationalPriority(agent.OpReadyForReview) >= agent.OperationalPriority(agent.OpInterrupted) ||
		agent.OperationalPriority(agent.OpInterrupted) >= agent.OperationalPriority(agent.OpIdle) {
		t.Fatal("attention priority order is wrong")
	}
}
