package herdr

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCoreFindMatchesSmartCase(t *testing.T) {
	text := "Hello world\nhello again\nno match here\n"
	if got := coreFindMatches(text, "hello"); len(got) != 2 {
		t.Fatalf("lower-case query is case-insensitive: want 2, got %d", len(got))
	}
	got := coreFindMatches(text, "Hello")
	if len(got) != 1 || got[0].Start.Row != 0 || got[0].Start.Col != 0 || got[0].End.Col != 4 {
		t.Fatalf("a query with a capital is exact: %+v", got)
	}
	if got := coreFindMatches("aaaa", "aa"); len(got) != 2 {
		t.Fatalf("matches do not overlap: %d", len(got))
	}
	if got := coreFindMatches("日本語 日本", "日本"); len(got) != 2 || got[1].Start.Col != 4 {
		t.Fatalf("columns count characters: %+v", got)
	}
}

func TestCoreFindStepsAndWraps(t *testing.T) {
	var s coreFindStore
	seq := func(dir string) int { return s.step("k", 3, dir) }
	if got := []int{seq("forward"), seq("forward"), seq("forward"), seq("forward")}; got[0] != 0 || got[1] != 1 || got[2] != 2 || got[3] != 0 {
		t.Fatalf("forward wraps: %v", got)
	}
	if got := seq("backward"); got != 2 {
		t.Fatalf("backward from the first wraps to the last: %d", got)
	}
	s.forget("k")
	if got := seq("backward"); got != 2 {
		t.Fatalf("a first backward search starts at the last match: %d", got)
	}
}

func TestCoreHistoryAndFindAgainstARealCore(t *testing.T) {
	run := liveCore(t)
	run("run", "--bg", "--name", "h", "--", "sh", "-c", "for i in $(seq 1 300); do echo needle-$i; done; sleep 60")
	m := NewManager()
	const key = "core/default"
	ctx := context.Background()

	var rt *PaneRetainedText
	deadline := time.Now().Add(8 * time.Second)
	for {
		var err error
		rt, err = m.ReadPaneRetainedText(ctx, key, "t1")
		if err == nil && strings.Contains(rt.Text, "needle-300") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("history never held the last line: %v / %d bytes", err, len(rt.Text))
		}
		time.Sleep(100 * time.Millisecond)
	}
	// 300 lines on a screen of far fewer rows: the first line is history.
	if !strings.Contains(rt.Text, "needle-1\n") || rt.RetainedRows < 300 || rt.ContentRevision == 0 {
		t.Fatalf("retained text lost history: rows=%d", rt.RetainedRows)
	}

	r1, err := m.CopySearch(ctx, key, PaneCopySearchParams{PaneID: "t1", Query: "needle-1", Direction: "forward"})
	if err != nil {
		t.Fatal(err)
	}
	// needle-1, needle-10..19, needle-100..199 .
	if r1.Total < 111 || r1.Current == nil || *r1.Current != 0 {
		t.Fatalf("first search: total=%d current=%v", r1.Total, r1.Current)
	}
	r2, _ := m.CopySearch(ctx, key, PaneCopySearchParams{PaneID: "t1", Query: "needle-1", Direction: "forward"})
	if r2.Current == nil || *r2.Current != 1 {
		t.Fatalf("second forward search steps on: %v", r2.Current)
	}
	none, err := m.CopySearch(ctx, key, PaneCopySearchParams{PaneID: "t1", Query: "absent-xyz", Direction: "forward"})
	if err != nil || none.Total != 0 || none.Current != nil {
		t.Fatalf("no match: %+v %v", none, err)
	}
}

func TestCoreKeysOfText(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"ls -la", "l s space - l a", true},
		{"Git", "G i t", true},
		{"a.b/c;d", "a . b / c ; d", true},
		{"\r", "enter", true},
		{"\x7f", "backspace", true},
		{"50%", "", false},
		{"日本", "", false},
		{"", "", false},
	} {
		keys, ok := coreKeysOfText(tc.in)
		if ok != tc.ok || strings.Join(keys, " ") != tc.want {
			t.Errorf("coreKeysOfText(%q) = %v, %v; want %q, %v", tc.in, keys, ok, tc.want, tc.ok)
		}
	}
}
