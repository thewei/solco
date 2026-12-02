package herdr

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
)

// Arranging Panes in the herdr-core form (2026-11-14 decision, P2b-3). What a
// Herdr TUI session keeps as runtime state, the core form keeps where it
// belongs: sizes and order are the shared `herdr-app` document (weights and
// child order), a Pane's name is a label on its terminal, and zoom is a
// presentation state of this Solco (the document has no such field, and
// nothing else needs to see it).

// coreTitleLabel is the label Solco puts on a terminal to name its Pane: a
// terminal's own name is unique and restricted to a-z0-9-_., a title is not.
const coreTitleLabel = "solco.title"

// coreZoomStore remembers which Pane of a Tab is maximized, per core session.
type coreZoomStore struct {
	mu     sync.Mutex
	zoomed map[string]string // session + "\x00" + tab id → terminal address
}

func (z *coreZoomStore) get(session, tabID string) string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.zoomed[session+"\x00"+tabID]
}

func (z *coreZoomStore) set(session, tabID, address string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.zoomed == nil {
		z.zoomed = make(map[string]string)
	}
	key := session + "\x00" + tabID
	if address == "" {
		delete(z.zoomed, key)
		return
	}
	z.zoomed[key] = address
}

// applyCoreZoom marks the layouts of zoomed Tabs. A Tab whose zoomed Pane is
// gone, or that has only one Pane left, is not zoomed any more.
func (m *Manager) applyCoreZoom(session string, p *Projection) {
	for i := range p.Layouts {
		layout := &p.Layouts[i]
		address := m.coreZoom.get(session, layout.TabID)
		if address == "" {
			continue
		}
		present := false
		for _, lp := range layout.Panes {
			if lp.PaneID == address {
				present = true
			}
		}
		if !present || len(layout.Panes) < 2 {
			m.coreZoom.set(session, layout.TabID, "")
			continue
		}
		layout.Zoomed = true
		layout.FocusedPaneID = address
	}
}

// coreZoomPane sets or flips one Pane's zoom.
func (m *Manager) coreZoomPane(session string, p Projection, paneID, mode string) error {
	pane := paneOf(p, paneID)
	if pane == nil {
		return fmt.Errorf("herdr-core has no terminal %q", paneID)
	}
	current := m.coreZoom.get(session, pane.TabID)
	on := current == pane.TerminalID
	switch mode {
	case "on":
		on = true
	case "off":
		on = false
	default:
		on = !on
	}
	if on {
		m.coreZoom.set(session, pane.TabID, pane.TerminalID)
	} else if current != "" {
		m.coreZoom.set(session, pane.TabID, "")
	}
	return nil
}

// coreRenamePane titles a Pane: a label on its terminal, or none to go back to
// the terminal's own name.
func coreRenamePane(socket string, p Projection, paneID, label string) error {
	pane := paneOf(p, paneID)
	if pane == nil {
		return fmt.Errorf("herdr-core has no terminal %q", paneID)
	}
	return coreCall(socket, "terminal.label", map[string]any{
		"terminal": pane.TerminalID,
		"labels":   map[string]string{coreTitleLabel: strings.TrimSpace(label)}, // `key=` removes it
	}, nil)
}

// coreBlockPath is the chain of (container, index) from a tab's root down to
// the block that shows address; the last step is the block's own slot.
type coreStep struct {
	container jsonObject
	index     int
}

func coreBlockPath(root jsonObject, address string) []coreStep {
	for i, kid := range objChildren(root) {
		k := asObject(kid)
		if blockTerminal(k) == address {
			return []coreStep{{root, i}}
		}
		if sub := coreBlockPath(k, address); sub != nil {
			return append([]coreStep{{root, i}}, sub...)
		}
	}
	return nil
}

// coreShowsPane: the block, or something under it, is a Pane of the projection.
func coreShowsPane(o jsonObject, p Projection) bool {
	if o == nil {
		return false
	}
	if t := blockTerminal(o); t != "" {
		return paneOf(p, t) != nil
	}
	for _, kid := range objChildren(o) {
		if coreShowsPane(asObject(kid), p) {
			return true
		}
	}
	return false
}

func setWeight(o jsonObject, weight float64) {
	size := asObject(o["size"])
	if size == nil {
		size = jsonObject{}
		o["size"] = size
	}
	delete(size, "px")
	size["weight"] = json.Number(fmt.Sprintf("%.6g", weight))
}

// coreResizePane moves the boundary nearest to the Pane in direction by
// amount, a share of the container the boundary belongs to — the same reading
// Herdr's pane.resize has, so a divider drag means the same thing in both
// forms. It trades weight between the two neighbours of that boundary, and
// keeps each at least a tenth of the pair (Herdr clamps its ratio to 0.1–0.9).
func coreResizePane(socket string, p Projection, paneID, direction string, amount float64) error {
	pane := paneOf(p, paneID)
	if pane == nil {
		return fmt.Errorf("herdr-core has no terminal %q", paneID)
	}
	if amount <= 0 {
		amount = 0.05
	}
	axis, forward := "row", true
	switch direction {
	case "right":
	case "left":
		forward = false
	case "down":
		axis = "column"
	case "up":
		axis, forward = "column", false
	default:
		return fmt.Errorf("unsupported resize direction %q", direction)
	}
	return editCoreDocument(socket, func(d *coreDocHandle) error {
		_, tab, err := ensureCoreTab(d, p, pane.TabID)
		if err != nil {
			return err
		}
		path := coreBlockPath(asObject(tab["root"]), pane.TerminalID)
		for depth := len(path) - 1; depth >= 0; depth-- {
			step := path[depth]
			if objString(step.container, "type") != axis {
				continue
			}
			kids := objChildren(step.container)
			// The nearest neighbour that is drawn: a finished terminal's block
			// stays in the document but takes no room on screen.
			delta := 1
			if !forward {
				delta = -1
			}
			neighbour := step.index + delta
			for neighbour >= 0 && neighbour < len(kids) && !coreShowsPane(asObject(kids[neighbour]), p) {
				neighbour += delta
			}
			if neighbour < 0 || neighbour >= len(kids) {
				continue // no boundary on that side here: look one level up
			}
			mine, other := asObject(kids[step.index]), asObject(kids[neighbour])
			wMine, pxMine := sizeWeight(mine)
			wOther, pxOther := sizeWeight(other)
			if pxMine || pxOther {
				return fmt.Errorf("%w: a pane with a fixed pixel size cannot be resized by dragging", ErrCoreUnsupported)
			}
			total := 0.0
			for _, kid := range kids {
				if o := asObject(kid); o != nil && coreShowsPane(o, p) {
					w, _ := sizeWeight(o)
					total += w
				}
			}
			pair := wMine + wOther
			// The boundary moves toward the neighbour: the pane grows by amount of the container.
			grown := math.Min(math.Max(wMine+amount*total, 0.1*pair), 0.9*pair)
			setWeight(mine, grown)
			setWeight(other, pair-grown)
			return nil
		}
		return fmt.Errorf("pane %s has no boundary toward %s", paneID, direction)
	})
}

// coreSwapPanes exchanges what two Panes show: the blocks keep their slots
// (and so their sizes), the terminals trade places.
func coreSwapPanes(socket string, p Projection, sourceID, targetID string) error {
	source, target := paneOf(p, sourceID), paneOf(p, targetID)
	if source == nil || target == nil {
		return fmt.Errorf("herdr-core has no such terminal pair %q, %q", sourceID, targetID)
	}
	return editCoreDocument(socket, func(d *coreDocHandle) error {
		var blocks [2]jsonObject
		for i, pane := range []*Pane{source, target} {
			_, tab, err := ensureCoreTab(d, p, pane.TabID)
			if err != nil {
				return err
			}
			root := asObject(tab["root"])
			if blockTerminal(root) == pane.TerminalID {
				blocks[i] = root
				continue
			}
			path := coreBlockPath(root, pane.TerminalID)
			if path == nil {
				return fmt.Errorf("the layout does not place terminal %q", pane.TerminalID)
			}
			last := path[len(path)-1]
			blocks[i] = asObject(objChildren(last.container)[last.index])
		}
		blocks[0]["content"], blocks[1]["content"] = blocks[1]["content"], blocks[0]["content"]
		return nil
	})
}

// appendTerminal puts block at the end of a tab's root row or column.
func appendTerminal(tab jsonObject, block jsonObject) {
	root := asObject(tab["root"])
	if !isContainer(root) {
		wrapped := cloneShallow(root)
		root = jsonObject{"id": freshCoreID("s"), "type": "row", "children": []any{wrapped}}
		tab["root"] = root
	}
	root["children"] = append(objChildren(root), block)
}

// coreMovePane takes a Pane out of its Tab and puts it in another Tab (beside
// a chosen Pane, or at the end), in a new Tab, or in a new Workspace. A Tab
// left with nothing goes, and a Workspace left with no Tab with it. It
// returns the Tab the Pane ends up in.
func coreMovePane(socket string, p Projection, paneID string, dest map[string]any) (string, error) {
	pane := paneOf(p, paneID)
	if pane == nil {
		return "", fmt.Errorf("herdr-core has no terminal %q", paneID)
	}
	if isOrphanSpace(pane.ProjectID) {
		return "", ErrCoreUnplaced
	}
	destType := paramString(dest, "type")
	var landed, destSpaceID string
	err := editCoreDocument(socket, func(d *coreDocHandle) error {
		srcSpace, srcTab, err := ensureCoreTab(d, p, pane.TabID)
		if err != nil {
			return err
		}
		srcRoot := asObject(srcTab["root"])
		var block jsonObject
		if blockTerminal(srcRoot) == pane.TerminalID {
			block = cloneShallow(srcRoot)
		} else {
			path := coreBlockPath(srcRoot, pane.TerminalID)
			if path == nil {
				return fmt.Errorf("the layout does not place terminal %q", pane.TerminalID)
			}
			last := path[len(path)-1]
			block = asObject(objChildren(last.container)[last.index])
		}
		delete(block, "size")

		var destSpace jsonObject
		switch destType {
		case "tab":
			tabID := paramString(dest, "tab_id")
			tabInfo := tabOf(p, tabID)
			if tabInfo == nil {
				return fmt.Errorf("herdr-core has no tab %q", tabID)
			}
			target := paramString(dest, "target_pane_id")
			if target == pane.TerminalID {
				return fmt.Errorf("a pane cannot be placed beside itself")
			}
			var destTab jsonObject
			if destSpace, destTab, err = ensureCoreTab(d, p, tabID); err != nil {
				return err
			}
			removeTerminal(srcRoot, pane.TerminalID)
			if target != "" {
				axis := "row"
				if paramString(dest, "split") == "down" {
					axis = "column"
				}
				if !splitTerminal(asObject(destTab["root"]), target, axis, block) {
					return fmt.Errorf("the layout does not place terminal %q", target)
				}
			} else {
				appendTerminal(destTab, block)
			}
			landed = tabID
		case "new_tab":
			spaceID := paramString(dest, "workspace_id")
			if spaceID == "" {
				spaceID = pane.ProjectID
			}
			if destSpace, err = ensureCoreProject(d, p, spaceID); err != nil {
				return err
			}
			removeTerminal(srcRoot, pane.TerminalID)
			landed = freshCoreID("tb")
			tab := newCoreTab(landed, paramString(dest, "label"), pane.TerminalID)
			asObject(tab["root"])["children"] = []any{block}
			destSpace["tabs"] = append(spaceTabs(destSpace), tab)
		case "new_workspace":
			removeTerminal(srcRoot, pane.TerminalID)
			landed = freshCoreID("tb")
			tab := newCoreTab(landed, paramString(dest, "tab_label"), pane.TerminalID)
			asObject(tab["root"])["children"] = []any{block}
			label := paramString(dest, "label")
			if label == "" {
				label = strings.TrimSpace(pane.Label)
			}
			destSpace = jsonObject{"id": freshCoreID("sp"), "name": label, "folder": pane.CWD, "tabs": []any{tab}}
			d.setSpaces(append(d.spaces(), destSpace))
		default:
			return fmt.Errorf("unsupported destination type %q", destType)
		}

		// The source Tab and Workspace go when this was their last Pane.
		if len(treeTerminals(srcRoot)) == 0 {
			id := objString(srcTab, "id")
			var tabs []any
			for _, t := range spaceTabs(srcSpace) {
				if objString(asObject(t), "id") != id {
					tabs = append(tabs, t)
				}
			}
			srcSpace["tabs"] = tabs
			if len(tabs) == 0 && objString(srcSpace, "id") != objString(destSpace, "id") {
				var kept []any
				for _, s := range d.spaces() {
					if objString(asObject(s), "id") != objString(srcSpace, "id") {
						kept = append(kept, s)
					}
				}
				d.setSpaces(kept)
			}
		}
		destSpaceID = objString(destSpace, "id")
		return nil
	})
	if err != nil {
		return "", err
	}
	// The labels follow the document so a terminal the document ever loses is
	// adopted into the place it was moved to (best effort).
	_ = coreCall(socket, "terminal.label", map[string]any{
		"terminal": pane.TerminalID,
		"labels":   map[string]string{coreSpaceLabel: destSpaceID, coreTabLabel: landed},
	}, nil)
	return landed, nil
}
