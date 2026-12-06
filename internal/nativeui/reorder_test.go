package nativeui

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
)

func TestDropInsertionIndex(t *testing.T) {
	ids := []string{"a", "b", "c", "d"}
	for _, tc := range []struct {
		from, to string
		before   bool
		index    int
		ok       bool
	}{
		{"a", "c", true, 2, true},
		{"a", "c", false, 3, true},
		{"d", "b", true, 1, true},
		{"d", "b", false, 2, true},
		{"a", "b", true, 1, false},
		{"b", "a", false, 1, false},
		{"a", "a", true, 0, false},
		{"missing", "c", true, 0, false},
	} {
		got, ok := dropInsertionIndex(ids, tc.from, tc.to, tc.before)
		if got != tc.index || ok != tc.ok {
			t.Errorf("drop %s on %s before=%v: (%d,%v), want (%d,%v)", tc.from, tc.to, tc.before, got, ok, tc.index, tc.ok)
		}
	}
}

func TestReorderOnlyWithinAuthoritativeParentAndSession(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "local-1"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}, {ID: "w2"}},
		Tabs: []herdr.Tab{
			{ID: "t1", ProjectID: "w1"},
			{ID: "t2", ProjectID: "w1"},
			{ID: "t3", ProjectID: "w2"},
		},
		Panes: []herdr.Pane{
			{ID: "p1", TabID: "t1"},
			{ID: "p2", TabID: "t1"},
			{ID: "p3", TabID: "t2"},
		},
		Layouts: []herdr.Layout{{TabID: "t1", Panes: []herdr.LayoutPane{{PaneID: "p1"}, {PaneID: "p2"}}}},
	}
	tree := func(kind, parent, id string) treeNodeDrag { return treeNodeDrag{"local-1", kind, parent, id} }
	for _, tc := range []struct {
		from, to treeNodeDrag
		ok       bool
	}{
		{tree("project", "", "w1"), tree("project", "", "w2"), true},
		{tree("tab", "w1", "t1"), tree("tab", "w1", "t2"), true},
		{tree("tab", "w1", "t1"), tree("tab", "w2", "t3"), false},
		{tree("pane", "t1", "p1"), tree("pane", "t1", "p2"), true},
		{tree("pane", "t1", "p1"), tree("pane", "t2", "p3"), true},  // moving pane to another tab's pane
		{tree("pane", "t1", "p1"), tree("tab", "w1", "t2"), true},   // moving pane to another tab
		{tree("pane", "t1", "p1"), tree("tab", "w1", "t1"), false},  // pane already in t1
		{tree("pane", "t1", "p1"), tree("project", "", "w2"), true}, // moving pane to project as new tab
		{tree("pane", "t1", "p1"), tree("pane", "t1", "p1"), false}, // self drop
		{treeNodeDrag{"other", "project", "", "w1"}, tree("project", "", "w2"), false},
		{tree("tab", "w1", "t1"), tree("project", "", "w2"), false},
	} {
		if got := s.canReorderTree(tc.from, tc.to); got != tc.ok {
			t.Errorf("canReorderTree(%+v, %+v)=%v, want %v", tc.from, tc.to, got, tc.ok)
		}
	}
	if !s.canDropOnPaneCard(treeNodeDrag{"local-1", "pane", "t1", "p1"}, "p3", "t2") {
		t.Fatal("cross-tab canvas card drop rejected")
	}
	s.projection.Layouts[0].Zoomed = true
	if s.canReorderTree(tree("pane", "t1", "p1"), tree("pane", "t1", "p2")) {
		t.Fatal("zoomed layout must not accept reorders")
	}
}

func TestResolvePaneCardDropAction(t *testing.T) {
	sameTab := treeNodeDrag{"local-1", "pane", "t1", "p1"}
	diffTab := treeNodeDrag{"local-1", "pane", "t2", "p9"}

	// Center zone swaps on same tab and moves to tab across tabs.
	act, label := resolvePaneCardDropAction(sameTab, "p2", "t1", 150, 100, 300, 200)
	if act != paneCardDropSwap || label != "Swap" {
		t.Fatalf("same tab center = %v, %q; want swap", act, label)
	}
	act, label = resolvePaneCardDropAction(diffTab, "p1", "t1", 150, 100, 300, 200)
	if act != paneCardDropSwap || label != "Move to Tab" {
		t.Fatalf("diff tab center = %v, %q; want Move to Tab", act, label)
	}

	// Four edge bands work uniformly for both same-tab and cross-tab drops.
	for _, drag := range []treeNodeDrag{sameTab, diffTab} {
		if a, l := resolvePaneCardDropAction(drag, "p2", "t1", 20, 100, 300, 200); a != paneCardDropSplitLeft || l != "Split Left" {
			t.Fatalf("left edge = %v, %q; want Split Left", a, l)
		}
		if a, l := resolvePaneCardDropAction(drag, "p2", "t1", 280, 100, 300, 200); a != paneCardDropSplitRight || l != "Split Right" {
			t.Fatalf("right edge = %v, %q; want Split Right", a, l)
		}
		if a, l := resolvePaneCardDropAction(drag, "p2", "t1", 150, 20, 300, 200); a != paneCardDropSplitTop || l != "Split Top" {
			t.Fatalf("top edge = %v, %q; want Split Top", a, l)
		}
		if a, l := resolvePaneCardDropAction(drag, "p2", "t1", 150, 180, 300, 200); a != paneCardDropSplitBottom || l != "Split Bottom" {
			t.Fatalf("bottom edge = %v, %q; want Split Bottom", a, l)
		}
	}
}

func TestPaneDropGhostRectAndNewTabDropGuard(t *testing.T) {
	// 5-zone ghost preview rectangles stay inside the card body below gorexHeaderH.
	const w, h float32 = 400, 300
	xL, yL, wL, hL := paneDropGhostRect(paneCardDropSplitLeft, w, h)
	xR, _, wR, _ := paneDropGhostRect(paneCardDropSplitRight, w, h)
	if xL >= xR || wL <= 0 || wR <= 0 || yL < float32(gorexHeaderH) || hL <= 0 {
		t.Fatalf("invalid left/right ghost rects: left=(%v,%v,%v,%v) right=(%v,%v)", xL, yL, wL, hL, xR, wR)
	}
	_, yT, _, hT := paneDropGhostRect(paneCardDropSplitTop, w, h)
	_, yB, _, hB := paneDropGhostRect(paneCardDropSplitBottom, w, h)
	if yT >= yB || hT <= 0 || hB <= 0 {
		t.Fatalf("invalid top/bottom ghost rects: top=(%v,%v) bottom=(%v,%v)", yT, hT, yB, hB)
	}

	// canDropPaneToNewTab accepts live panes in unzoomed tabs and rejects tabs/zoomed/foreign instances.
	s := NewShell()
	s.loading = false
	s.activeInstance = "local-1"
	s.projection = herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}},
		Tabs:     []herdr.Tab{{ID: "t1", ProjectID: "w1"}},
		Panes: []herdr.Pane{
			{ID: "p1", TabID: "t1", ProjectID: "w1"},
			{ID: "p2", TabID: "t1", ProjectID: "w1"},
		},
		Layouts: []herdr.Layout{{TabID: "t1", Panes: []herdr.LayoutPane{{PaneID: "p1"}, {PaneID: "p2"}}}},
	}
	if !s.canDropPaneToNewTab(treeNodeDrag{"local-1", "pane", "t1", "p1"}, "w1") {
		t.Fatal("valid pane drop to new tab must be accepted")
	}
	// Splitting the only pane of a tab into a new tab of the same workspace is a no-op.
	solo := s.projection
	solo.Panes = solo.Panes[:1]
	s.projection = solo
	if s.canDropPaneToNewTab(treeNodeDrag{"local-1", "pane", "t1", "p1"}, "w1") {
		t.Fatal("single-pane tab must not split into a new tab of its own workspace")
	}
	s.projection.Panes = []herdr.Pane{
		{ID: "p1", TabID: "t1", ProjectID: "w1"},
		{ID: "p2", TabID: "t1", ProjectID: "w1"},
	}
	if s.canDropPaneToNewTab(treeNodeDrag{"local-1", "tab", "w1", "t1"}, "w1") {
		t.Fatal("tab drag must not trigger new-tab pane drop")
	}
	if s.canDropPaneToNewTab(treeNodeDrag{"other", "pane", "t1", "p1"}, "w1") {
		t.Fatal("foreign instance pane must be rejected")
	}
	s.projection.Layouts[0].Zoomed = true
	if s.canDropPaneToNewTab(treeNodeDrag{"local-1", "pane", "t1", "p1"}, "w1") {
		t.Fatal("zoomed tab pane must be rejected")
	}
}

// TestSplitGrowTargetLiveLayout exercises the divider targeting against the
// pane.resize semantics probed on the live daemon (2026-10-12): the RPC
// moves a pane's nearest boundary in `direction`, so a divider drag must
// target the pane whose edge is that divider — the earlier side's pane when
// growing left/top, the later side's pane when growing right/bottom.
func TestSplitGrowTargetLiveLayout(t *testing.T) {
	// The live probed tab: area 120x40, five panes, four splits.
	panes := []herdr.LayoutPane{
		{PaneID: "p5", Rect: herdr.LayoutRect{X: 0, Y: 0, Width: 60, Height: 20}},
		{PaneID: "pK", Rect: herdr.LayoutRect{X: 60, Y: 0, Width: 30, Height: 20}},
		{PaneID: "pN", Rect: herdr.LayoutRect{X: 90, Y: 0, Width: 30, Height: 20}},
		{PaneID: "pJ", Rect: herdr.LayoutRect{X: 0, Y: 20, Width: 60, Height: 20}},
		{PaneID: "pM", Rect: herdr.LayoutRect{X: 60, Y: 20, Width: 60, Height: 20}},
	}
	rootDown := herdr.LayoutSplit{ID: "split_0_root", Direction: "down", Ratio: 0.5,
		Rect: herdr.LayoutRect{X: 0, Y: 0, Width: 120, Height: 40}}
	topRow := herdr.LayoutSplit{ID: "split_1_0", Direction: "right", Ratio: 0.5,
		Rect: herdr.LayoutRect{X: 0, Y: 0, Width: 120, Height: 20}}
	nested := herdr.LayoutSplit{ID: "split_2_01", Direction: "right", Ratio: 0.5,
		Rect: herdr.LayoutRect{X: 60, Y: 0, Width: 60, Height: 20}}
	bottomRow := herdr.LayoutSplit{ID: "split_3_1", Direction: "right", Ratio: 0.5,
		Rect: herdr.LayoutRect{X: 0, Y: 20, Width: 120, Height: 20}}

	for _, tc := range []struct {
		name                    string
		split                   herdr.LayoutSplit
		polarity                float32
		wantPane, wantDirection string
	}{
		// Dragging the top row's divider right grows p5; dragging it left
		// must target pK (right side), NOT p5: resizing p5 left would move
		// an outer boundary instead of this divider.
		{"top row drag right", topRow, 1, "p5", "right"},
		{"top row drag left", topRow, -1, "pK", "left"},
		{"nested drag right", nested, 1, "pK", "right"},
		{"nested drag left", nested, -1, "pN", "left"},
		{"bottom row drag right", bottomRow, 1, "pJ", "right"},
		{"bottom row drag left", bottomRow, -1, "pM", "left"},
		// The root down-split divider at y=20: several panes end/start
		// there; the widest match wins (first among equals: p5 above, pJ
		// below) and the daemon moves the shared boundary either way.
		{"root drag down", rootDown, 1, "p5", "down"},
		{"root drag up", rootDown, -1, "pJ", "up"},
	} {
		paneID, direction := splitGrowTarget(panes, tc.split, tc.polarity)
		if paneID != tc.wantPane || direction != tc.wantDirection {
			t.Errorf("%s: splitGrowTarget = (%q, %q), want (%q, %q)",
				tc.name, paneID, direction, tc.wantPane, tc.wantDirection)
		}
	}

	// Unknown split directions have no divider to move.
	if paneID, dir := splitGrowTarget(panes, herdr.LayoutSplit{Direction: "sideways"}, 1); paneID != "" || dir != "" {
		t.Errorf("unknown direction = (%q, %q), want empty", paneID, dir)
	}
}

func TestSplitResizeAmount(t *testing.T) {
	// Live probed area (120x40 cells) mapped onto a 1200x400 canvas:
	// 10 canvas pixels are 1 Herdr cell on each axis.
	area := herdr.LayoutRect{X: 0, Y: 0, Width: 120, Height: 40}
	nested := herdr.LayoutSplit{ID: "s", Direction: "right", Ratio: 0.5,
		Rect: herdr.LayoutRect{X: 60, Y: 0, Width: 60, Height: 20}}
	rootDown := herdr.LayoutSplit{ID: "r", Direction: "down", Ratio: 0.5,
		Rect: herdr.LayoutRect{X: 0, Y: 0, Width: 120, Height: 40}}

	// A nested half-width split needs twice the ratio delta per pixel of
	// the full-area split: amount is a ratio of the split's own extent.
	if got := splitResizeAmount(nested, area, 1200, 400, 10, 0); math.Abs(got-1.0/60) > 1e-9 {
		t.Errorf("nested split amount = %v, want %v", got, 1.0/60)
	}
	if got := splitResizeAmount(rootDown, area, 1200, 400, 0, 10); math.Abs(got-0.025) > 1e-9 {
		t.Errorf("root split amount = %v, want 0.025", got)
	}
	if got := splitResizeAmount(herdr.LayoutSplit{Direction: "sideways"}, area, 1200, 400, 10, 10); got != 0 {
		t.Errorf("unknown direction amount = %v, want 0", got)
	}
}

func TestNativeTreeFollowsHerdrOrderAndLayout(t *testing.T) {
	p := herdr.Projection{
		Projects: []herdr.Project{{ID: "w2", Number: 2}, {ID: "w1", Number: 1}},
		Tabs: []herdr.Tab{
			{ID: "t2", ProjectID: "w1", Number: 2},
			{ID: "t1", ProjectID: "w1", Number: 1},
		},
		Panes: []herdr.Pane{
			{ID: "p3", TabID: "t1"}, {ID: "p1", TabID: "t1"}, {ID: "p2", TabID: "t1"},
		},
		Layouts: []herdr.Layout{{
			TabID: "t1", Panes: []herdr.LayoutPane{
				{PaneID: "p1", Rect: herdr.LayoutRect{X: 0, Y: 0}},
				{PaneID: "p2", Rect: herdr.LayoutRect{X: 50, Y: 0}},
				{PaneID: "p3", Rect: herdr.LayoutRect{X: 0, Y: 50}},
			},
		}},
	}
	projects := orderedProjects(p)
	if projects[0].ID != "w1" || projects[1].ID != "w2" {
		t.Fatalf("workspace ordering = %+v", projects)
	}
	tabs := tabsForProject(p, "w1")
	// Tab.Number is a creation number tab.move never renumbers: the snapshot's
	// list order is the Tab order.
	if tabs[0].ID != "t2" || tabs[1].ID != "t1" {
		t.Fatalf("tab ordering = %+v", tabs)
	}
	panes := panesForTab(p, "t1")
	sortPanesByLayout(p, "t1", panes)
	got := []string{panes[0].ID, panes[1].ID, panes[2].ID}
	if !slices.Equal(got, []string{"p1", "p2", "p3"}) {
		t.Fatalf("layout ordering = %v", got)
	}
}

// The same MyGo treeRow used by the sidebar must turn a native pointer drag
// into a drop, not a row click, and expose a live insertion preview.
func TestTreeRowNativeDragPreviewAndDrop(t *testing.T) {
	var moves []string
	var preview bool
	const height = 28
	view := func(c *ui.Context) {
		ui.Column(c).Width(240).Children(func() {
			for _, id := range []string{"Alpha", "Beta", "Gamma"} {
				id := id
				value := treeNodeDrag{"s", "project", "", id}
				r := treeRow(c, treeRowSpec{
					Key: id, Label: id,
					Drag: &treeRowDrag{
						Value:  value,
						Accept: func(from treeNodeDrag) bool { return from.ID != id && from.Kind == "project" },
						Drop: func(from treeNodeDrag, before bool) {
							moves = append(moves, from.ID+"->"+id)
							preview = before
						},
					},
				})
				_ = r
			}
		})
	}
	tt := ui.NewTester(view, 300, 200)
	tt.Frame()
	from, ok := tt.Find("Alpha")
	if !ok {
		t.Fatal("missing Alpha drag source")
	}
	to, ok := tt.Find("Gamma")
	if !ok {
		t.Fatal("missing Gamma drop target")
	}
	tt.Press(from.X+18, from.Y+float32(height)/2)
	tt.Move(from.X+30, from.Y+float32(height)/2+5)
	tt.Move(to.X+20, to.Y+4)
	tt.Release(to.X+20, to.Y+4)
	if !slices.Equal(moves, []string{"Alpha->Gamma"}) || !preview {
		t.Fatalf("drag result = %v before=%v", moves, preview)
	}
}

// moveRecorder stands in for the Herdr manager: it applies pane.move the way
// Herdr does (a move onto the Pane's own Tab changes nothing, a new Tab is
// created and the emptied one closes) and records every call.
type moveRecorder struct {
	panes map[string]string // pane id -> tab id
	calls []string
	fail  string // a call prefix that errors
	tabs  int
}

func (m *moveRecorder) projection() herdr.Projection {
	var p herdr.Projection
	for id, tab := range m.panes {
		p.Panes = append(p.Panes, herdr.Pane{ID: id, TerminalID: "term-" + id, TabID: tab})
	}
	return p
}

func (m *moveRecorder) MovePane(_, id string, dest herdr.PaneMoveDestination, focus bool) (herdr.Projection, error) {
	call := fmt.Sprintf("move %s %s %s %s>%s focus=%v", id, dest.Type, dest.TabID, dest.Split, dest.TargetPaneID, focus)
	m.calls = append(m.calls, call)
	if m.fail != "" && strings.HasPrefix(call, m.fail) {
		return herdr.Projection{}, errors.New("refused")
	}
	switch dest.Type {
	case "new_tab":
		m.tabs++
		m.panes[id] = fmt.Sprintf("tmp%d", m.tabs)
	case "tab":
		if m.panes[id] == dest.TabID {
			return m.projection(), nil // Herdr: changed=false
		}
		m.panes[id] = dest.TabID
	}
	return m.projection(), nil
}

func (m *moveRecorder) SwapPanes(_, a, b string) (herdr.Projection, error) {
	m.calls = append(m.calls, "swap "+a+" "+b)
	m.panes[a], m.panes[b] = m.panes[b], m.panes[a]
	return m.projection(), nil
}

// A same-Tab edge drop must leave through a throwaway Tab and come back beside
// the target: pane.move onto the Pane's own Tab is a silent no-op.
func TestSplitPaneInsideItsOwnTabGoesOutAndBack(t *testing.T) {
	m := &moveRecorder{panes: map[string]string{"p1": "t1", "p2": "t1"}}
	moved := herdr.Pane{ID: "p1", TerminalID: "term-p1", TabID: "t1"}
	dest := herdr.PaneMoveDestination{Type: "tab", TabID: "t1", Split: "down", TargetPaneID: "p2"}
	if _, err := runSplitPane(m, "default", moved, true, "w1", dest, false); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"move p1 new_tab  >",
		"move p1 tab t1 down>p2 focus=true",
	}
	if len(m.calls) != 2 || !strings.HasPrefix(m.calls[0], want[0]) || m.calls[1] != want[1] {
		t.Fatalf("calls = %q, want out then back: %q", m.calls, want)
	}
	if m.panes["p1"] != "t1" {
		t.Fatalf("the Pane did not come back to t1: %v", m.panes)
	}
}

func TestSplitPaneLeftTopTradesPlacesAfterwards(t *testing.T) {
	m := &moveRecorder{panes: map[string]string{"p1": "t1", "p2": "t1"}}
	moved := herdr.Pane{ID: "p1", TerminalID: "term-p1", TabID: "t1"}
	dest := herdr.PaneMoveDestination{Type: "tab", TabID: "t1", Split: "right", TargetPaneID: "p2"}
	if _, err := runSplitPane(m, "default", moved, true, "w1", dest, true); err != nil {
		t.Fatal(err)
	}
	if last := m.calls[len(m.calls)-1]; last != "swap p1 p2" {
		t.Fatalf("a Left/Top drop swaps after the split: %q", m.calls)
	}
}

func TestSplitPaneFromAnotherTabIsOneMove(t *testing.T) {
	m := &moveRecorder{panes: map[string]string{"p1": "t2", "p2": "t1"}}
	moved := herdr.Pane{ID: "p1", TerminalID: "term-p1", TabID: "t2"}
	dest := herdr.PaneMoveDestination{Type: "tab", TabID: "t1", Split: "right", TargetPaneID: "p2"}
	if _, err := runSplitPane(m, "default", moved, false, "w1", dest, false); err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != 1 || m.panes["p1"] != "t1" {
		t.Fatalf("a cross-Tab drop is one pane.move: %q %v", m.calls, m.panes)
	}
}

func TestSplitPaneFailedReturnPutsThePaneBack(t *testing.T) {
	m := &moveRecorder{panes: map[string]string{"p1": "t1", "p2": "t1"}, fail: "move p1 tab t1 down"}
	moved := herdr.Pane{ID: "p1", TerminalID: "term-p1", TabID: "t1"}
	dest := herdr.PaneMoveDestination{Type: "tab", TabID: "t1", Split: "down", TargetPaneID: "p2"}
	if _, err := runSplitPane(m, "default", moved, true, "w1", dest, false); err == nil {
		t.Fatal("the failure must surface")
	}
	if m.panes["p1"] != "t1" {
		t.Fatalf("the Pane is stranded in %q after a failed return: %q", m.panes["p1"], m.calls)
	}
}

func mergeProjection() herdr.Projection {
	return herdr.Projection{
		Projects: []herdr.Project{{ID: "w1"}, {ID: "w2"}},
		Tabs: []herdr.Tab{
			{ID: "t1", ProjectID: "w1"}, {ID: "t2", ProjectID: "w1"}, {ID: "t3", ProjectID: "w2"},
		},
		Panes: []herdr.Pane{
			{ID: "a", TerminalID: "ta", TabID: "t1"},
			{ID: "c", TerminalID: "tc", TabID: "t2"}, {ID: "b", TerminalID: "tb", TabID: "t2"},
			{ID: "z", TerminalID: "tz", TabID: "t3"},
		},
		Layouts: []herdr.Layout{{TabID: "t2", Panes: []herdr.LayoutPane{
			{PaneID: "b", Rect: herdr.LayoutRect{X: 0}}, {PaneID: "c", Rect: herdr.LayoutRect{X: 60}},
		}}},
	}
}

// Tab onto Tab: every Pane of the dragged Tab moves into the target, in the
// source's spatial order, the first beside the target's last Pane and the
// rest stacked under the Pane before them.
func TestPlanTabMergeFollowsTheSourceLayout(t *testing.T) {
	steps := planTabMerge(mergeProjection(), "t2", "t1")
	if len(steps) != 2 {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[0].Pane.ID != "b" || steps[0].Dest.Split != "right" || steps[0].Dest.TargetPaneID != "a" || steps[0].Dest.TabID != "t1" {
		t.Fatalf("first step = %+v", steps[0])
	}
	if steps[1].Pane.ID != "c" || steps[1].Dest.Split != "down" || steps[1].Dest.TargetPaneID != "" {
		t.Fatalf("second step = %+v", steps[1])
	}
	if planTabMerge(mergeProjection(), "nope", "t1") != nil {
		t.Fatal("an unknown source plans nothing")
	}
}

func TestRunTabMergeAnchorsEachPaneOnThePreviousOne(t *testing.T) {
	m := &moveRecorder{panes: map[string]string{"a": "t1", "b": "t2", "c": "t2"}}
	steps := planTabMerge(mergeProjection(), "t2", "t1")
	if _, err := runTabMerge(m, "default", steps); err != nil {
		t.Fatal(err)
	}
	want := []string{"move b tab t1 right>a focus=false", "move c tab t1 down>b focus=true"}
	if !slices.Equal(m.calls, want) {
		t.Fatalf("calls = %q, want %q", m.calls, want)
	}
	if m.panes["b"] != "t1" || m.panes["c"] != "t1" {
		t.Fatalf("panes = %v", m.panes)
	}
}

func TestCanMergeTabsStaysInsideOneWorkspace(t *testing.T) {
	s := NewShell()
	s.loading = false
	s.activeInstance = "i"
	s.projection = mergeProjection()
	tab := func(project, id string) treeNodeDrag { return treeNodeDrag{"i", "tab", project, id} }
	if !s.canMergeTabs(tab("w1", "t2"), tab("w1", "t1")) {
		t.Fatal("two Tabs of one Workspace merge")
	}
	if s.canMergeTabs(tab("w1", "t2"), tab("w1", "t2")) {
		t.Fatal("a Tab does not merge into itself")
	}
	if s.canMergeTabs(tab("w1", "t2"), tab("w2", "t3")) {
		t.Fatal("no merge across Workspaces")
	}
	if s.canMergeTabs(treeNodeDrag{"i", "pane", "t2", "b"}, tab("w1", "t1")) {
		t.Fatal("only a Tab merges as a Tab")
	}
	s.projection.Layouts = append(s.projection.Layouts, herdr.Layout{TabID: "t1", Zoomed: true})
	if s.canMergeTabs(tab("w1", "t2"), tab("w1", "t1")) {
		t.Fatal("a zoomed Tab refuses structural edits")
	}
}

func TestTreeRowZoneGivesTheMiddleToMerge(t *testing.T) {
	for _, tc := range []struct {
		y        float32
		canMerge bool
		want     tabZone
	}{
		{2, true, tabZoneBefore}, {14, true, tabZoneMerge}, {26, true, tabZoneAfter},
		{13, false, tabZoneBefore}, {15, false, tabZoneAfter},
	} {
		if got := treeRowZone(tc.y, 28, tc.canMerge); got != tc.want {
			t.Errorf("treeRowZone(%v, merge=%v) = %v, want %v", tc.y, tc.canMerge, got, tc.want)
		}
	}
}
