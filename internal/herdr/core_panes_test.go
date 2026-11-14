package herdr

import (
	"encoding/json"
	"math"
	"testing"
)

func TestCoreLayoutEmitsOneSplitPerBoundary(t *testing.T) {
	two := 2.0
	root := coreNode{ID: "r", Type: "row", Children: []coreNode{
		{ID: "a", Type: "block", Content: []byte(`{"terminal":"t1"}`)},
		{ID: "c", Type: "column", Size: &struct {
			Weight *float64 `json:"weight"`
		}{Weight: &two}, Children: []coreNode{
			{ID: "b", Type: "block", Content: []byte(`{"terminal":"t2"}`)},
			{ID: "d", Type: "block", Content: []byte(`{"terminal":"t3"}`)},
		}},
	}}
	var splits []LayoutSplit
	layoutCoreNode(root, LayoutRect{Width: 150, Height: 50}, func(string, LayoutRect) {}, &splits)
	if len(splits) != 2 {
		t.Fatalf("splits = %+v", splits)
	}
	byID := map[string]LayoutSplit{}
	for _, s := range splits {
		byID[s.ID] = s
	}
	row, col := byID["r:0"], byID["c:0"]
	if row.Direction != "right" || math.Abs(row.Ratio-1.0/3) > 0.01 || row.Rect.Width != 150 {
		t.Fatalf("row split = %+v", row)
	}
	if col.Direction != "down" || math.Abs(col.Ratio-0.5) > 0.01 || col.Rect.X != 50 || col.Rect.Width != 100 {
		t.Fatalf("column split = %+v", col)
	}
}

func TestCoreResizeSwapMoveRenameZoomAgainstARealCore(t *testing.T) {
	run := liveCore(t)
	run("server", "status")
	m := NewManager()
	const key = "core/default"
	cwd := t.TempDir()

	p, err := m.CreateProject(key, cwd, "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	first := p.FocusedPaneID
	if p, err = m.SplitPane(key, first, "right"); err != nil {
		t.Fatal(err)
	}
	second := p.FocusedPaneID
	tab := p.FocusedTabID
	if len(p.Layouts[0].Splits) != 1 {
		t.Fatalf("one boundary, one split: %+v", p.Layouts[0].Splits)
	}

	// Resize: the first pane grows toward the right by 0.2 of the row.
	before := layoutRect(p, first).Width
	if p, err = m.ResizePane(key, first, "right", 0.2); err != nil {
		t.Fatal(err)
	}
	if after := layoutRect(p, first).Width; after <= before+30 {
		t.Fatalf("first pane width %d → %d, want about 40 more", before, after)
	}
	// No boundary toward the left of the first pane: an error, not a no-op.
	if _, err = m.ResizePane(key, first, "left", 0.1); err == nil {
		t.Fatal("resize toward an outer edge must fail")
	}
	// A tiny pane stays at least a tenth.
	if p, err = m.ResizePane(key, first, "right", 5); err != nil {
		t.Fatal(err)
	}
	if w := layoutRect(p, second).Width; w < 15 {
		t.Fatalf("second pane squeezed to %d", w)
	}

	// Swap: positions trade, so the first terminal is on the right now.
	if p, err = m.SwapPanes(key, first, second); err != nil {
		t.Fatal(err)
	}
	if layoutRect(p, first).X <= layoutRect(p, second).X {
		t.Fatalf("swap did not trade places: %+v", p.Layouts[0].Panes)
	}

	// Rename: a title label, and none brings the terminal's own name back.
	if p, err = m.RenamePane(key, first, "My Title"); err != nil {
		t.Fatal(err)
	}
	if got := paneOf(p, first).Label; got != "My Title" {
		t.Fatalf("label = %q", got)
	}
	if p, err = m.RenamePane(key, first, ""); err != nil {
		t.Fatal(err)
	}
	if got := paneOf(p, first).Label; got == "My Title" || got == "" {
		t.Fatalf("label after clearing = %q", got)
	}

	// Zoom is presentation: on, the layout says so; off, it does not.
	if p, err = m.ZoomPane(key, second, "on"); err != nil {
		t.Fatal(err)
	}
	if l := p.Layouts[0]; !l.Zoomed || l.FocusedPaneID != second {
		t.Fatalf("zoom on: %+v", l)
	}
	if p, err = m.TogglePaneZoom(key, second); err != nil {
		t.Fatal(err)
	}
	if p.Layouts[0].Zoomed {
		t.Fatal("toggle should have turned zoom off")
	}

	// Move: to a new Tab; the source keeps the other pane. Then to a new
	// Workspace, which empties nothing but gains a Project.
	if p, err = m.MovePane(key, second, PaneMoveDestination{Type: "new_tab"}, true); err != nil {
		t.Fatal(err)
	}
	if paneOf(p, second).TabID == tab || paneOf(p, first).TabID != tab || len(p.Tabs) != 2 {
		t.Fatalf("after move to new tab: %+v", p.Tabs)
	}
	moved := paneOf(p, second).TabID
	// Back beside the first pane: the emptied Tab goes.
	if p, err = m.MovePane(key, second, PaneMoveDestination{Type: "tab", TabID: tab, Split: "down", TargetPaneID: first}, true); err != nil {
		t.Fatal(err)
	}
	if paneOf(p, second).TabID != tab || len(p.Tabs) != 1 || tabOf(p, moved) != nil {
		t.Fatalf("after move back: tabs=%+v", p.Tabs)
	}
	if layoutRect(p, second).Y <= layoutRect(p, first).Y {
		t.Fatalf("beside, down: %+v", p.Layouts[0].Panes)
	}
	if p, err = m.MovePane(key, second, PaneMoveDestination{Type: "new_workspace", Label: "Beta"}, true); err != nil {
		t.Fatal(err)
	}
	if len(p.Projects) != 2 || projectOf(p, paneOf(p, second).ProjectID).Label != "Beta" {
		t.Fatalf("after move to new workspace: %+v", p.Projects)
	}

	// Release an agent: only Solco's own fact goes, and it is not an error.
	if _, err = m.ReleaseAgent(key, first, "claude"); err != nil {
		t.Fatal(err)
	}
}

// A finished terminal keeps its block in the document, but draws nothing: the
// others must fill the row, and a drag must not trade width with the hole.
func TestCoreFinishedTerminalTakesNoRoom(t *testing.T) {
	live := map[string]coreTerminal{"t1": {Address: "t1"}, "t2": {Address: "t2"}}
	root := coreNode{ID: "r", Type: "row", Children: []coreNode{
		{ID: "a", Type: "block", Content: []byte(`{"terminal":"t1"}`)},
		{ID: "b", Type: "block", Content: []byte(`{"terminal":"t2"}`)},
		{ID: "c", Type: "block", Content: []byte(`{"terminal":"t3"}`)},
		{ID: "m", Type: "block", Content: []byte(`{"mod":"x"}`)},
	}}
	pruned, ok := pruneCoreNode(root, live)
	if !ok || len(pruned.Children) != 2 {
		t.Fatalf("pruned = %+v, %v", pruned, ok)
	}
	var splits []LayoutSplit
	widths := map[string]uint16{}
	layoutCoreNode(pruned, LayoutRect{Width: 100, Height: 40}, func(a string, r LayoutRect) { widths[a] = r.Width }, &splits)
	if widths["t1"] != 50 || widths["t2"] != 50 || len(splits) != 1 {
		t.Fatalf("widths = %v, splits = %+v", widths, splits)
	}
	if _, ok := pruneCoreNode(coreNode{ID: "r", Type: "row", Children: root.Children[2:3]}, live); ok {
		t.Fatal("a container with nothing drawn must go")
	}
}

func TestCoreResizeSkipsAFinishedNeighbour(t *testing.T) {
	run := liveCore(t)
	run("server", "status")
	m := NewManager()
	const key = "core/default"
	p, err := m.CreateProject(key, t.TempDir(), "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	first := p.FocusedPaneID
	if p, err = m.SplitPane(key, first, "right"); err != nil {
		t.Fatal(err)
	}
	second := p.FocusedPaneID
	if p, err = m.SplitPane(key, second, "right"); err != nil {
		t.Fatal(err)
	}
	third := p.FocusedPaneID
	run("kill", third)
	if p, err = m.Projection(key); err != nil {
		t.Fatal(err)
	}
	if paneOf(p, third) != nil {
		t.Fatalf("a killed terminal is still a pane: %+v", p.Panes)
	}
	if w := layoutRect(p, first).Width + layoutRect(p, second).Width; w != coreLayoutWidth {
		t.Fatalf("two live panes fill %d of %d", w, coreLayoutWidth)
	}
	// Right of the second pane there is only the hole: no boundary.
	if _, err = m.ResizePane(key, second, "right", 0.1); err == nil {
		t.Fatal("resize toward a finished terminal must fail")
	}
	before := layoutRect(p, first).Width
	if p, err = m.ResizePane(key, first, "right", 0.1); err != nil {
		t.Fatal(err)
	}
	if layoutRect(p, first).Width <= before {
		t.Fatal("first pane did not grow")
	}
}

// A row of terminals adopted by labels has no place in the document yet: its
// divider is already there, and the first drag writes the row and moves it.
func TestCoreResizeOfAnAdoptedRowWritesTheDocument(t *testing.T) {
	run := liveCore(t)
	run("server", "status")
	for _, name := range []string{"a", "b"} {
		run("run", "--bg", "--name", name, "--", "sleep", "60")
	}
	var ls struct {
		Terminals []struct {
			Address string `json:"address"`
		} `json:"terminals"`
	}
	if err := json.Unmarshal([]byte(run("ls", "--json")), &ls); err != nil || len(ls.Terminals) != 2 {
		t.Fatalf("ls = %v, %+v", err, ls)
	}
	for _, term := range ls.Terminals {
		run("label", term.Address, "herdr.space=sx", "herdr.tab=tx")
	}
	m := NewManager()
	const key = "core/default"
	p, err := m.Projection(key)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Layouts) != 1 || len(p.Layouts[0].Splits) != 1 {
		t.Fatalf("adopted row: %+v", p.Layouts)
	}
	first := p.Layouts[0].Panes[0].PaneID
	before := layoutRect(p, first).Width
	if p, err = m.ResizePane(key, first, "right", 0.2); err != nil {
		t.Fatal(err)
	}
	if after := layoutRect(p, first).Width; after <= before+30 {
		t.Fatalf("width %d → %d, want about 40 more", before, after)
	}
	// Now the document places them: still one divider, same id.
	if len(p.Layouts[0].Splits) != 1 || p.Layouts[0].Splits[0].ID != "tx:0" {
		t.Fatalf("after the first drag: %+v", p.Layouts[0].Splits)
	}
}
