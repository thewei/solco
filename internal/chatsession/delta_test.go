package chatsession

import "testing"

func TestSuffixDelta(t *testing.T) {
	turns := func(ids ...string) []ChatTurn {
		out := make([]ChatTurn, len(ids))
		for i, id := range ids {
			out[i] = ChatTurn{Text: id}
		}
		return out
	}

	base := turns("a", "b", "c", "d", "e")
	next := turns("a", "b", "c", "d", "e-updated")
	start, tail, ok := SuffixDelta(base, next, 3)
	if !ok || start != 2 || len(tail) != 3 || tail[2].Text != "e-updated" {
		t.Fatalf("got start=%d len=%d ok=%v, want start=2 len=3 ok=true", start, len(tail), ok)
	}

	// Prefix mutation fails closed.
	mutated := turns("a-changed", "b", "c", "d", "e")
	if _, _, ok := SuffixDelta(base, mutated, 3); ok {
		t.Fatal("expected prefix mutation to reject suffix delta")
	}

	// Large shrink fails closed.
	shrunk := turns("a")
	if _, _, ok := SuffixDelta(base, shrunk, 3); ok {
		t.Fatal("expected shrink below previous tail boundary to reject suffix delta")
	}
}
