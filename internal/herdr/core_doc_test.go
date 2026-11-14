package herdr

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func parseObject(t *testing.T, text string) jsonObject {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var o jsonObject
	if err := dec.Decode(&o); err != nil {
		t.Fatal(err)
	}
	return o
}

func compact(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(buf.String())
}

func block(id, terminal string) string {
	return `{"id":"` + id + `","type":"block","content":{"terminal":"` + terminal + `"}}`
}

// A split beside a block whose parent already runs that way adds a sibling and
// halves the share — and a key this build does not know rides through.
func TestSplitTerminalSharesTheTargetsWeightAndKeepsUnknownFields(t *testing.T) {
	root := parseObject(t, `{"id":"r","type":"row","gap":4,"floating":[{"id":"f"}],"children":[`+
		`{"id":"b1","type":"block","content":{"terminal":"t1"},"size":{"weight":2},"background":"#112233"},`+
		block("b2", "t2")+`]}`)
	if !splitTerminal(root, "t1", "row", terminalBlock("t9")) {
		t.Fatal("split refused")
	}
	kids := objChildren(root)
	if len(kids) != 3 || blockTerminal(asObject(kids[0])) != "t1" || blockTerminal(asObject(kids[1])) != "t9" || blockTerminal(asObject(kids[2])) != "t2" {
		t.Fatalf("order = %s", compact(t, root))
	}
	if w, _ := sizeWeight(asObject(kids[0])); w != 1 {
		t.Fatalf("target weight = %v, want 1 (half of 2)", w)
	}
	if w, _ := sizeWeight(asObject(kids[1])); w != 1 {
		t.Fatalf("new weight = %v, want 1", w)
	}
	if asObject(kids[0])["background"] != "#112233" || root["gap"].(json.Number).String() != "4" || root["floating"] == nil {
		t.Fatalf("unknown fields lost: %s", compact(t, root))
	}
}

// Across the parent's axis the target is wrapped, and the wrapper takes the
// slot's size.
func TestSplitTerminalWrapsAcrossTheParentsAxis(t *testing.T) {
	root := parseObject(t, `{"id":"r","type":"column","children":[`+
		`{"id":"b1","type":"block","content":{"terminal":"t1"},"size":{"weight":3}},`+block("b2", "t2")+`]}`)
	if !splitTerminal(root, "t1", "row", terminalBlock("t9")) {
		t.Fatal("split refused")
	}
	wrapper := asObject(objChildren(root)[0])
	if objString(wrapper, "type") != "row" || len(objChildren(wrapper)) != 2 {
		t.Fatalf("wrapper = %s", compact(t, wrapper))
	}
	if w, _ := sizeWeight(wrapper); w != 3 {
		t.Fatalf("wrapper weight = %v, want the slot's 3", w)
	}
	if asObject(objChildren(wrapper)[0])["size"] != nil {
		t.Fatal("the wrapped block kept its own size")
	}
	if got := treeTerminals(root); !reflect.DeepEqual(got, []string{"t1", "t9", "t2"}) {
		t.Fatalf("terminals = %v", got)
	}
}

func TestSplitTerminalOnATerminalTheTreeDoesNotShow(t *testing.T) {
	root := parseObject(t, `{"id":"r","type":"row","children":[`+block("b1", "t1")+`]}`)
	if splitTerminal(root, "t404", "row", terminalBlock("t9")) {
		t.Fatal("split a terminal that is not in the tree")
	}
}

// Removing a block leaves no one-child or empty container behind (the root is
// the app's normal single-child row and stays).
func TestRemoveTerminalCollapsesContainers(t *testing.T) {
	root := parseObject(t, `{"id":"r","type":"row","children":[`+block("b1", "t1")+`,`+
		`{"id":"c","type":"column","size":{"weight":2},"children":[`+block("b2", "t2")+`,`+block("b3", "t3")+`]}]}`)
	if !removeTerminal(root, "t3") {
		t.Fatal("remove refused")
	}
	kids := objChildren(root)
	if len(kids) != 2 || blockTerminal(asObject(kids[1])) != "t2" {
		t.Fatalf("column did not give way to t2: %s", compact(t, root))
	}
	if w, _ := sizeWeight(asObject(kids[1])); w != 2 {
		t.Fatalf("t2 weight = %v, want the column's 2", w)
	}
	if !removeTerminal(root, "t1") || !removeTerminal(root, "t2") {
		t.Fatal("remove refused")
	}
	if objString(root, "type") != "row" || len(objChildren(root)) != 0 {
		t.Fatalf("emptied root = %s", compact(t, root))
	}
	if removeTerminal(root, "t1") {
		t.Fatal("removed a block twice")
	}
}

func adoptedProjection() Projection {
	return projectCore([]coreTerminal{
		{Address: "t1", Name: "a", State: "live", Labels: map[string]string{coreSpaceLabel: "sp1", coreTabLabel: "tb1"}},
		{Address: "t2", Name: "b", State: "live", Labels: map[string]string{coreSpaceLabel: "sp1", coreTabLabel: "tb1"}},
		{Address: "t3", Name: "loose", State: "live"},
	}, nil)
}

// A Workspace and Tab the document does not place yet (adopted by label) are
// written in before an edit; the unlabelled Terminals gathering never is.
func TestEnsureCoreTabPlacesAdoptedTerminals(t *testing.T) {
	p := adoptedProjection()
	d := &coreDocHandle{value: jsonObject{"spaces": []any{}}}
	space, tab, err := ensureCoreTab(d, p, "tb1")
	if err != nil {
		t.Fatal(err)
	}
	if objString(space, "id") != "sp1" || objString(tab, "id") != "tb1" || len(d.spaces()) != 1 {
		t.Fatalf("document = %s", compact(t, d.value))
	}
	if got := treeTerminals(asObject(tab["root"])); !reflect.DeepEqual(got, []string{"t1", "t2"}) {
		t.Fatalf("placed = %v", got)
	}
	// Idempotent: a second call places nothing new.
	before := compact(t, d.value)
	if _, _, err := ensureCoreTab(d, p, "tb1"); err != nil || compact(t, d.value) != before {
		t.Fatalf("second ensure changed the document (%v)", err)
	}
	if _, _, err := ensureCoreTab(d, p, "t3"); !errors.Is(err, ErrCoreUnplaced) {
		t.Fatalf("orphan err = %v, want ErrCoreUnplaced", err)
	}
	if len(d.spaces()) != 1 {
		t.Fatalf("the Terminals gathering reached the document: %s", compact(t, d.value))
	}
}

// A Tab the document places only in part gains the terminals it misses, next
// to what is there.
func TestEnsureCoreTabAddsTheUnplacedBeside(t *testing.T) {
	p := adoptedProjection()
	doc := parseObject(t, `{"spaces":[{"id":"sp1","name":"X","folder":"/w","look":1,"tabs":[{"id":"tb1","name":"main","root":`+
		`{"id":"r","type":"column","children":[`+block("b1", "t1")+`]}}]}]}`)
	d := &coreDocHandle{value: doc}
	_, tab, err := ensureCoreTab(d, p, "tb1")
	if err != nil {
		t.Fatal(err)
	}
	root := asObject(tab["root"])
	if objString(root, "type") != "column" || !reflect.DeepEqual(treeTerminals(root), []string{"t1", "t2"}) {
		t.Fatalf("root = %s", compact(t, root))
	}
	if asObject(d.spaces()[0])["look"] == nil {
		t.Fatal("space keys were lost")
	}
}

func TestMoveInOrderUsesTheSlotBeforeTheLift(t *testing.T) {
	cases := []struct {
		id   string
		slot int
		want string
	}{
		{"a", 2, "b,a,c"}, // right by one needs index+2
		{"a", 3, "b,c,a"},
		{"c", 0, "c,a,b"},
		{"b", 1, "a,b,c"}, // in place
		{"b", 99, "a,c,b"},
		{"z", 0, "a,b,c"}, // unknown id leaves the order alone
	}
	for _, c := range cases {
		got := strings.Join(moveInOrder([]string{"a", "b", "c"}, c.id, c.slot), ",")
		if got != c.want {
			t.Errorf("move %s to %d = %s, want %s", c.id, c.slot, got, c.want)
		}
	}
}

func TestReorderByIDKeepsUnnamedAfterNamed(t *testing.T) {
	items := []any{jsonObject{"id": "x"}, jsonObject{"id": "b"}, jsonObject{"id": "a"}}
	var ids []string
	for _, item := range reorderByID(items, []string{"a", "b"}) {
		ids = append(ids, objString(asObject(item), "id"))
	}
	if strings.Join(ids, ",") != "a,b,x" {
		t.Fatalf("order = %v", ids)
	}
}

func TestMutationsOfACoreInstanceNeverReachTheTUI(t *testing.T) {
	// With no core running, the mutation fails as a core error — it does not
	// fall through to a Herdr session socket.
	t.Setenv("HC_SOCKET", "/tmp/solco-no-such-core.sock")
	m := NewManager()
	if _, err := m.CloseTab("core/default", "tb1"); !errors.Is(err, ErrCoreNotRunning) {
		t.Fatalf("CloseTab err = %v, want ErrCoreNotRunning", err)
	}
	// What the core has no meaning for yet still fails loudly.
	if _, err := m.mutateAndProject("core/default", "pane.focus", map[string]any{"pane_id": "t1"}); !errors.Is(err, ErrCoreUnsupported) {
		t.Fatalf("pane.focus err = %v", err)
	}
}
