package herdr

import (
	"encoding/json"
	"testing"
)

func term(address, name string, labels map[string]string) coreTerminal {
	return coreTerminal{Address: address, Name: name, State: "live", Labels: labels, CWD: "/work/" + name}
}

func decodeDoc(t *testing.T, raw string) *coreDocument {
	t.Helper()
	var doc coreDocument
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	return &doc
}

func paneRect(t *testing.T, p Projection, tabID, paneID string) LayoutRect {
	t.Helper()
	for _, layout := range p.Layouts {
		if layout.TabID != tabID {
			continue
		}
		for _, pane := range layout.Panes {
			if pane.PaneID == paneID {
				return pane.Rect
			}
		}
	}
	t.Fatalf("pane %s not in tab %s layout", paneID, tabID)
	return LayoutRect{}
}

// Without the herdr-app document every live terminal still shows: unlabelled
// ones each become a Tab of the "Terminals" Project, finished ones never.
func TestProjectCoreWithoutADocumentListsLiveTerminals(t *testing.T) {
	finished := term("t3", "old", nil)
	finished.State = "finished"
	p := projectCore([]coreTerminal{term("t1", "web", nil), term("t2", "api", nil), finished}, nil)
	if len(p.Projects) != 1 || p.Projects[0].Label != "Terminals" {
		t.Fatalf("projects = %+v", p.Projects)
	}
	if len(p.Tabs) != 2 || len(p.Panes) != 2 {
		t.Fatalf("tabs=%d panes=%d, want 2 and 2", len(p.Tabs), len(p.Panes))
	}
	if p.Projects[0].TabCount != 2 || p.Projects[0].PaneCount != 2 {
		t.Fatalf("project counts = %+v", p.Projects[0])
	}
	if p.FocusedProjectID != "terminals" || p.FocusedTabID != "t1" || p.FocusedPaneID != "t1" {
		t.Fatalf("focus = %q %q %q", p.FocusedProjectID, p.FocusedTabID, p.FocusedPaneID)
	}
	if r := paneRect(t, p, "t1", "t1"); r.Width != coreLayoutWidth || r.Height != coreLayoutHeight {
		t.Fatalf("lone pane rect = %+v, want the whole area", r)
	}
}

// The labels the Herdr app and the automations plugin set place a terminal in
// a space and tab the document may not know yet.
func TestProjectCoreAdoptsByLabelsAndTilesTheTab(t *testing.T) {
	labels := map[string]string{"herdr.space": "sp1", "herdr.tab": "tb1"}
	p := projectCore([]coreTerminal{term("t1", "a", labels), term("t2", "b", labels)}, nil)
	if len(p.Projects) != 1 || p.Projects[0].ID != "sp1" || len(p.Tabs) != 1 || p.Tabs[0].PaneCount != 2 {
		t.Fatalf("projection = %+v", p)
	}
	left, right := paneRect(t, p, "tb1", "t1"), paneRect(t, p, "tb1", "t2")
	if left.X != 0 || right.X != left.Width || left.Width+right.Width != coreLayoutWidth {
		t.Fatalf("a row of two: left=%+v right=%+v", left, right)
	}
	// The adopted row has a divider too: its first drag writes it into the document.
	if splits := p.Layouts[0].Splits; len(splits) != 1 || splits[0].ID != "tb1:0" || splits[0].Direction != "right" || splits[0].Ratio != 0.5 {
		t.Fatalf("adopted row splits = %+v", splits)
	}
	// Terminals gathered under "Terminals" are separate Tabs: nothing to divide.
	if q := projectCore([]coreTerminal{term("t1", "a", nil), term("t2", "b", nil)}, nil); len(q.Layouts[0].Splits) != 0 {
		t.Fatalf("unlabelled terminals have splits: %+v", q.Layouts)
	}
}

const sharedDoc = `{"spaces":[{"id":"sp1","name":"solco","folder":"/work/solco","future":1,"tabs":[
 {"id":"tb1","name":"main","root":{"id":"r","type":"row","children":[
   {"id":"b1","type":"block","size":{"weight":3},"content":{"terminal":"t1"}},
   {"id":"c1","type":"column","size":{"weight":1},"children":[
     {"id":"b2","type":"block","content":{"terminal":"t2"}},
     {"id":"b3","type":"block","content":{"mod":"clock"}},
     {"id":"b4","type":"block","hidden":true,"content":{"terminal":"t4"}}]}]}}]}]}`

// The document wins over labels, weights divide a row, a mod block is no
// Pane, a hidden node is skipped, and an unknown field does not break decoding.
func TestProjectCoreReadsTheSharedDocumentLayout(t *testing.T) {
	terms := []coreTerminal{term("t1", "editor", nil), term("t2", "tests", nil), term("t4", "hidden", nil)}
	p := projectCore(terms, decodeDoc(t, sharedDoc))
	// t4 is hidden in the document, so it is adopted into the Terminals Project
	// after the document's own space.
	if len(p.Projects) != 2 || p.Projects[0].Label != "solco" || p.Projects[0].CWD != "/work/solco" ||
		p.Projects[1].ID != "terminals" || p.Projects[1].PaneCount != 1 {
		t.Fatalf("projects = %+v", p.Projects)
	}
	var inMain int
	for _, pane := range p.Panes {
		if pane.TabID == "tb1" {
			inMain++
		}
	}
	if inMain != 2 {
		t.Fatalf("panes in tb1 = %d, want t1 and t2", inMain)
	}
	if r := paneRect(t, p, "tb1", "t1"); r.X != 0 || r.Width != 150 || r.Height != coreLayoutHeight {
		t.Fatalf("t1 (weight 3 of 4) rect = %+v, want 150 wide", r)
	}
	if r := paneRect(t, p, "tb1", "t2"); r.X != 150 || r.Width != 50 {
		t.Fatalf("t2 rect = %+v, want the last 50 columns", r)
	}
}

func TestProjectCoreStackShowsItsActiveChild(t *testing.T) {
	doc := decodeDoc(t, `{"spaces":[{"id":"s","name":"s","tabs":[{"id":"t","name":"t","root":
	 {"id":"st","type":"stack","active":"b2","children":[
	  {"id":"b1","type":"block","content":{"terminal":"t1"}},
	  {"id":"b2","type":"block","content":{"terminal":"t2"}}]}}]}]}`)
	p := projectCore([]coreTerminal{term("t1", "a", nil), term("t2", "b", nil)}, doc)
	var inTab []string
	for _, pane := range p.Panes {
		if pane.TabID == "t" {
			inTab = append(inTab, pane.ID)
		}
	}
	if len(inTab) != 1 || inTab[0] != "t2" {
		t.Fatalf("stack panes = %v, want only the active t2", inTab)
	}
}

// Agent status is what the program reported (OSC 7501): none when it never
// reported, "blocked" for error, and "done" only while a turn is unseen.
func TestCoreAgentStatus(t *testing.T) {
	status := func(state string) *struct {
		State string `json:"state"`
	} {
		return &struct {
			State string `json:"state"`
		}{state}
	}
	cases := []struct {
		name string
		t    coreTerminal
		want string
	}{
		{"unreported", coreTerminal{Status: status("working")}, ""},
		{"working", coreTerminal{Reported: true, Status: status("working")}, "working"},
		{"error needs you", coreTerminal{Reported: true, Status: status("error")}, "blocked"},
		{"blocked", coreTerminal{Reported: true, Status: status("blocked")}, "blocked"},
		{"idle no seen label", coreTerminal{Reported: true, Status: status("idle")}, "idle"},
		{"unseen turn", coreTerminal{Reported: true, Status: status("idle"), Turn: 3, Labels: map[string]string{"herdr.seen": "2"}}, "done"},
		{"seen turn", coreTerminal{Reported: true, Status: status("done"), Turn: 3, Labels: map[string]string{"herdr.seen": "3"}}, "idle"},
	}
	for _, c := range cases {
		if got := c.t.agentStatus(); got != c.want {
			t.Errorf("%s: status = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestProjectCoreRollsStatusUpAndListsAgents(t *testing.T) {
	working := term("t1", "claude", nil)
	working.Reported = true
	working.Status = &struct {
		State string `json:"state"`
	}{"working"}
	working.Foreground = &struct {
		Name string `json:"name"`
		CWD  string `json:"cwd"`
	}{Name: "claude", CWD: "/work/x"}
	p := projectCore([]coreTerminal{working, term("t2", "shell", nil)}, nil)
	if len(p.Agents) != 1 || p.Agents[0].Kind != "claude" || p.Agents[0].Status != "working" || p.Agents[0].CWD != "/work/x" {
		t.Fatalf("agents = %+v", p.Agents)
	}
	if p.Projects[0].AgentStatus != "working" {
		t.Fatalf("project status = %q, want working", p.Projects[0].AgentStatus)
	}
}
