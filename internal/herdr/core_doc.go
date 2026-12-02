package herdr

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// The write side of the shared `herdr-app` document (2026-11-14 decision, P2).
// Solco and the Herdr app edit the same JSON, so every edit works on the
// generic tree: a field or node this build does not understand (look, floating
// blocks, a newer app's keys) is carried through untouched. A write is a
// compare-and-set on the document version; a lost race re-reads and re-applies
// the edit, never overwrites.

var (
	errCoreDocBusy = errors.New("herdr-core layout kept changing underneath this edit; try again")
	// ErrCoreUnplaced marks a terminal the layout document does not place
	// (the "Terminals" Project): it can be closed, not arranged.
	ErrCoreUnplaced = errors.New("this terminal has no place in a herdr-core Workspace yet; give it a Workspace first")
)

type jsonObject = map[string]any

type coreDocHandle struct {
	socket  string
	version uint64
	value   jsonObject
}

func readCoreDocument(socket string) (*coreDocHandle, error) {
	var raw struct {
		Value   json.RawMessage `json:"value"`
		Version uint64          `json:"version"`
	}
	if err := coreCall(socket, "doc.get", map[string]any{"name": coreDocName}, &raw); err != nil {
		return nil, err
	}
	h := &coreDocHandle{socket: socket, version: raw.Version, value: jsonObject{}}
	if len(bytes.TrimSpace(raw.Value)) > 0 && string(bytes.TrimSpace(raw.Value)) != "null" {
		dec := json.NewDecoder(bytes.NewReader(raw.Value))
		dec.UseNumber()
		var value jsonObject
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("herdr-app document is not an object: %w", err)
		}
		h.value = value
	}
	if _, ok := h.value["spaces"].([]any); !ok {
		h.value["spaces"] = []any{}
	}
	return h, nil
}

func (h *coreDocHandle) spaces() []any { return h.value["spaces"].([]any) }

func (h *coreDocHandle) setSpaces(spaces []any) { h.value["spaces"] = spaces }

// editCoreDocument applies edit to the current document and writes it back
// only when it changed. A version conflict re-reads and tries again.
func editCoreDocument(socket string, edit func(*coreDocHandle) error) error {
	for attempt := 0; attempt < 4; attempt++ {
		h, err := readCoreDocument(socket)
		if err != nil {
			return err
		}
		before, _ := json.Marshal(h.value)
		if err := edit(h); err != nil {
			return err
		}
		after, _ := json.Marshal(h.value)
		if bytes.Equal(before, after) {
			return nil
		}
		err = coreCallMutating(socket, "doc.set", map[string]any{"name": coreDocName, "value": h.value, "version": h.version}, nil, coreCallTimeout)
		if err == nil {
			return nil
		}
		if !isCoreVersionConflict(err) {
			return err
		}
	}
	return errCoreDocBusy
}

func isCoreVersionConflict(err error) bool {
	var rpc *coreRPCError
	if !errors.As(err, &rpc) {
		return false
	}
	text := strings.ToLower(rpc.Data.Kind + " " + rpc.Message)
	return strings.Contains(text, "version") || strings.Contains(text, "conflict")
}

// freshCoreID is the app's id shape: a prefix and 32 random hex digits.
func freshCoreID(prefix string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// ---- generic tree helpers ----------------------------------------------------

func asObject(v any) jsonObject {
	o, _ := v.(jsonObject)
	return o
}

func objString(o jsonObject, key string) string {
	s, _ := o[key].(string)
	return s
}

func objChildren(o jsonObject) []any {
	kids, _ := o["children"].([]any)
	return kids
}

func isContainer(o jsonObject) bool {
	t := objString(o, "type")
	return t == "row" || t == "column"
}

// blockTerminal is the terminal address a block shows, or "".
func blockTerminal(o jsonObject) string {
	if objString(o, "type") != "block" {
		return ""
	}
	return objString(asObject(o["content"]), "terminal")
}

func terminalBlock(address string) jsonObject {
	return jsonObject{"id": freshCoreID("p"), "type": "block", "content": jsonObject{"terminal": address}}
}

// treeTerminals lists the terminal addresses a node shows, in tree order.
func treeTerminals(node jsonObject) []string {
	var out []string
	if t := blockTerminal(node); t != "" {
		out = append(out, t)
	}
	for _, kid := range objChildren(node) {
		out = append(out, treeTerminals(asObject(kid))...)
	}
	return out
}

func indexOfID(items []any, id string) int {
	for i, item := range items {
		if objString(asObject(item), "id") == id {
			return i
		}
	}
	return -1
}

func (h *coreDocHandle) space(id string) jsonObject {
	if i := indexOfID(h.spaces(), id); i >= 0 {
		return asObject(h.spaces()[i])
	}
	return nil
}

func spaceTabs(space jsonObject) []any {
	tabs, _ := space["tabs"].([]any)
	return tabs
}

func tabIn(space jsonObject, tabID string) jsonObject {
	if i := indexOfID(spaceTabs(space), tabID); i >= 0 {
		return asObject(spaceTabs(space)[i])
	}
	return nil
}

// sizeWeight is a node's share in its row or column (default 1); px sizes are
// not weights.
func sizeWeight(o jsonObject) (weight float64, isPx bool) {
	size := asObject(o["size"])
	if size == nil {
		return 1, false
	}
	if _, ok := size["px"]; ok {
		return 1, true
	}
	switch w := size["weight"].(type) {
	case json.Number:
		if f, err := w.Float64(); err == nil && f > 0 {
			return f, false
		}
	case float64:
		if w > 0 {
			return w, false
		}
	}
	return 1, false
}

// splitTerminal puts newBlock beside the block that shows target, along axis
// ("row" for right, "column" for down). Like the app's own split: a parent
// already running along that axis takes the new block after the target and the
// two share the target's weight; otherwise the target is wrapped.
func splitTerminal(root jsonObject, target, axis string, newBlock jsonObject) bool {
	parent, idx := findTerminalSlot(root, target)
	if parent != nil && objString(parent, "type") == axis {
		kids := objChildren(parent)
		old := asObject(kids[idx])
		share, isPx := sizeWeight(old)
		allEqual := !isPx
		if allEqual {
			for _, k := range kids {
				w, px := sizeWeight(asObject(k))
				if px || w != share {
					allEqual = false
					break
				}
			}
		}
		if allEqual {
			newBlock["size"] = jsonObject{"weight": share}
		} else {
			if !isPx {
				old["size"] = jsonObject{"weight": share / 2}
			}
			newBlock["size"] = jsonObject{"weight": share / 2}
		}
		next := append([]any{}, kids[:idx+1]...)
		next = append(next, newBlock)
		parent["children"] = append(next, kids[idx+1:]...)
		return true
	}
	if parent == nil {
		if blockTerminal(root) != target {
			return false
		}
		// The block is the root itself: wrap it in place.
		old := cloneShallow(root)
		slot := old["size"]
		delete(old, "size")
		for k := range root {
			delete(root, k)
		}
		root["id"], root["type"], root["children"] = freshCoreID("s"), axis, []any{old, newBlock}
		if slot != nil {
			root["size"] = slot
		}
		return true
	}
	old := asObject(objChildren(parent)[idx])
	slot := old["size"]
	delete(old, "size")
	wrapper := jsonObject{"id": freshCoreID("s"), "type": axis, "children": []any{old, newBlock}}
	if slot != nil {
		wrapper["size"] = slot
	}
	objChildren(parent)[idx] = wrapper
	return true
}

func cloneShallow(o jsonObject) jsonObject {
	out := make(jsonObject, len(o))
	for k, v := range o {
		out[k] = v
	}
	return out
}

// findTerminalSlot is the container holding the block that shows address, and
// its index there. A nil parent with a matching root means the root is the block.
func findTerminalSlot(node jsonObject, address string) (jsonObject, int) {
	for i, kid := range objChildren(node) {
		k := asObject(kid)
		if blockTerminal(k) == address {
			return node, i
		}
		if parent, idx := findTerminalSlot(k, address); parent != nil {
			return parent, idx
		}
	}
	return nil, -1
}

// removeTerminal takes the block that shows address out of the tree. A row or
// column left with one child gives way to it (the child takes the slot's
// size); an emptied one goes. The root stays even with a single child, as the
// app builds every tab.
func removeTerminal(root jsonObject, address string) bool {
	if blockTerminal(root) == address {
		delete(root, "content")
		root["type"] = "row"
		root["children"] = []any{}
		return true
	}
	parent, idx := findTerminalSlot(root, address)
	if parent == nil {
		return false
	}
	kids := objChildren(parent)
	parent["children"] = append(append([]any{}, kids[:idx]...), kids[idx+1:]...)
	collapseEmpty(root)
	return true
}

func collapseEmpty(node jsonObject) {
	kids := objChildren(node)
	if len(kids) == 0 {
		return
	}
	next := make([]any, 0, len(kids))
	for _, kid := range kids {
		k := asObject(kid)
		collapseEmpty(k)
		if isContainer(k) {
			sub := objChildren(k)
			switch len(sub) {
			case 0:
				continue
			case 1:
				only := asObject(sub[0])
				if size, ok := k["size"]; ok {
					only["size"] = size
				} else {
					delete(only, "size")
				}
				next = append(next, only)
				continue
			}
		}
		next = append(next, k)
	}
	node["children"] = next
}

// ---- placing the projection in the document ------------------------------------

// ensureCoreTab makes sure the document places the Project and Tab the
// projection shows (terminals adopted by label, or a tab only partly placed),
// so an edit has a node to work on. The unlabelled "Terminals" Project is
// Solco's own gathering and never goes into the shared document.
func ensureCoreTab(d *coreDocHandle, p Projection, tabID string) (jsonObject, jsonObject, error) {
	var tab *Tab
	for i := range p.Tabs {
		if p.Tabs[i].ID == tabID {
			tab = &p.Tabs[i]
		}
	}
	if tab == nil {
		return nil, nil, fmt.Errorf("herdr-core has no tab %q", tabID)
	}
	if isOrphanSpace(tab.ProjectID) {
		return nil, nil, ErrCoreUnplaced
	}
	var project *Project
	for i := range p.Projects {
		if p.Projects[i].ID == tab.ProjectID {
			project = &p.Projects[i]
		}
	}
	if project == nil {
		return nil, nil, fmt.Errorf("herdr-core has no workspace %q", tab.ProjectID)
	}
	space := d.space(project.ID)
	if space == nil {
		space = jsonObject{"id": project.ID, "name": project.Label, "folder": project.CWD, "tabs": []any{}}
		d.setSpaces(append(d.spaces(), space))
	}
	var addresses []string
	for _, pane := range p.Panes {
		if pane.TabID == tabID {
			addresses = append(addresses, pane.TerminalID)
		}
	}
	doc := tabIn(space, tabID)
	if doc == nil {
		blocks := make([]any, 0, len(addresses))
		for _, a := range addresses {
			blocks = append(blocks, terminalBlock(a))
		}
		doc = jsonObject{"id": tabID, "name": tab.Label, "root": jsonObject{"id": tabID, "type": "row", "children": blocks}}
		space["tabs"] = append(spaceTabs(space), doc)
		return space, doc, nil
	}
	root := asObject(doc["root"])
	if root == nil {
		root = jsonObject{"id": tabID, "type": "row", "children": []any{}}
		doc["root"] = root
	}
	placed := map[string]bool{}
	for _, a := range treeTerminals(root) {
		placed[a] = true
	}
	for _, a := range addresses {
		if placed[a] {
			continue
		}
		if !isContainer(root) {
			wrapped := cloneShallow(root)
			root = jsonObject{"id": freshCoreID("s"), "type": "row", "children": []any{wrapped}}
			doc["root"] = root
		}
		root["children"] = append(objChildren(root), terminalBlock(a))
	}
	return space, doc, nil
}

func ensureCoreProject(d *coreDocHandle, p Projection, projectID string) (jsonObject, error) {
	var space jsonObject
	for _, tab := range p.Tabs {
		if tab.ProjectID != projectID {
			continue
		}
		s, _, err := ensureCoreTab(d, p, tab.ID)
		if err != nil {
			return nil, err
		}
		space = s
	}
	if space == nil {
		return nil, fmt.Errorf("herdr-core has no workspace %q", projectID)
	}
	return space, nil
}

// reorderByID sorts items to follow order; ids not named keep their relative
// place after the named ones.
func reorderByID(items []any, order []string) []any {
	rank := make(map[string]int, len(order))
	for i, id := range order {
		rank[id] = i
	}
	at := func(item any) int {
		if r, ok := rank[objString(asObject(item), "id")]; ok {
			return r
		}
		return len(order)
	}
	out := append([]any{}, items...)
	sort.SliceStable(out, func(i, j int) bool { return at(out[i]) < at(out[j]) })
	return out
}
