package herdr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The herdr-core form's mutations (2026-11-14 decision, P2). The UI speaks the
// Herdr TUI's method names through mutateAndProject; here each one becomes what
// the core can do: start or end a terminal (`terminal.run` / `terminal.kill`,
// labelled `herdr.space` / `herdr.tab` as the Herdr app labels them) and edit
// the shared `herdr-app` document (core_doc.go). A method with no core meaning
// yet still returns ErrCoreUnsupported rather than approximating; resize, swap
// and move are document edits, a Pane's title is a label, zoom is Solco's own
// presentation state (core_panes.go).

// coreMethods are the Herdr-shaped mutations the core form implements.
var coreMethods = map[string]bool{
	"workspace.create": true, "workspace.rename": true, "workspace.close": true, "workspace.move": true,
	"tab.create": true, "tab.rename": true, "tab.close": true, "tab.move": true,
	"pane.split": true, "pane.close": true,
	"pane.resize": true, "pane.swap": true, "pane.move": true, "pane.rename": true,
	"pane.zoom": true, "pane.release_agent": true,
}

func (m *Manager) coreMutate(session, method string, params map[string]any) (Projection, error) {
	if !coreMethods[method] {
		return Projection{}, ErrCoreUnsupported
	}
	name, _ := coreSessionOf(session)
	socket := CoreSocketPath(name)
	current, err := m.coreProjection(name)
	if err != nil {
		return Projection{}, err
	}
	var focusTab, focusPane string
	switch method {
	case "workspace.create":
		focusTab, focusPane, err = coreCreateProject(socket, params)
	case "tab.create":
		focusTab, focusPane, err = coreCreateTab(socket, current, params)
	case "pane.split":
		focusTab, focusPane, err = coreSplitPane(socket, current, params)
	case "pane.resize":
		amount, _ := params["amount"].(float64)
		err = coreResizePane(socket, current, paramString(params, "pane_id"), paramString(params, "direction"), amount)
	case "pane.swap":
		err = coreSwapPanes(socket, current, paramString(params, "source_pane_id"), paramString(params, "target_pane_id"))
	case "pane.move":
		dest, _ := params["destination"].(map[string]any)
		focusTab, err = coreMovePane(socket, current, paramString(params, "pane_id"), dest)
		focusPane = paramString(params, "pane_id")
		if focus, _ := params["focus"].(bool); !focus {
			focusTab, focusPane = "", ""
		}
	case "pane.rename":
		label, _ := params["label"].(string)
		err = coreRenamePane(socket, current, paramString(params, "pane_id"), label)
	case "pane.zoom":
		err = m.coreZoomPane(name, current, paramString(params, "pane_id"), paramString(params, "mode"))
	case "pane.release_agent":
		// A core keeps no Agent registry: what Solco can drop is its own hook
		// fact. An Agent that still reports its status shows again.
		m.NoteCoreHook(paramString(params, "pane_id"), "", "released")
	case "pane.close":
		err = coreClosePane(socket, current, paramString(params, "pane_id"))
	case "tab.close":
		err = coreCloseTab(socket, current, paramString(params, "tab_id"))
	case "workspace.close":
		err = coreCloseProject(socket, current, paramString(params, "workspace_id"))
	case "workspace.rename":
		err = coreRenameProject(socket, current, paramString(params, "workspace_id"), paramString(params, "label"))
	case "tab.rename":
		err = coreRenameTab(socket, current, paramString(params, "tab_id"), paramString(params, "label"))
	case "workspace.move":
		err = coreMoveProject(socket, current, paramString(params, "workspace_id"), paramInt(params, "insert_index"))
	case "tab.move":
		err = coreMoveTab(socket, current, paramString(params, "tab_id"), paramInt(params, "insert_index"))
	}
	if err != nil {
		return Projection{}, err
	}
	next, err := m.coreProjection(name)
	if err != nil {
		return Projection{}, err
	}
	if focusTab != "" {
		focusCoreProjection(&next, focusTab, focusPane)
	}
	return next, nil
}

func paramString(params map[string]any, key string) string {
	s, _ := params[key].(string)
	return strings.TrimSpace(s)
}

func paramInt(params map[string]any, key string) int {
	switch v := params[key].(type) {
	case int:
		return v
	case uint:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// coreSpawn starts a shell for a Tab. The labels are how the Herdr app (and
// Solco's adoption) find the terminal's Workspace and Tab even if the document
// write that follows is lost.
func coreSpawn(socket, cwd, spaceID, tabID string) (string, error) {
	params := map[string]any{
		"labels": map[string]string{coreSpaceLabel: spaceID, coreTabLabel: tabID, coreSeenLabel: "0"},
	}
	if cwd != "" {
		params["cwd"] = cwd
	}
	if sock := solcoSocketPath(); sock != "" {
		params["env"] = map[string]string{"SOLCO_SOCKET_PATH": sock}
	}
	var result struct {
		Address string `json:"address"`
	}
	if err := coreCall(socket, "terminal.run", params, &result); err != nil {
		return "", fmt.Errorf("cannot start a terminal: %w", err)
	}
	if result.Address == "" {
		return "", fmt.Errorf("herdr-core started a terminal without an address")
	}
	return result.Address, nil
}

func isCoreTerminalGone(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "no such") ||
		strings.Contains(msg, "exited") ||
		strings.Contains(msg, "dead") ||
		strings.Contains(msg, "closed")
}

func coreKill(socket string, addresses ...string) error {
	var firstErr error
	for _, address := range addresses {
		if err := coreCall(socket, "terminal.kill", map[string]any{"terminal": address}, nil); err != nil {
			if isCoreTerminalGone(err) {
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("cannot end terminal %s: %w", address, err)
			}
		}
	}
	return firstErr
}

func defaultCoreCWD(cwd string) string {
	if cwd = strings.TrimSpace(cwd); cwd != "" {
		return cwd
	}
	home, _ := os.UserHomeDir()
	return home
}

func coreCreateProject(socket string, params map[string]any) (string, string, error) {
	cwd := defaultCoreCWD(paramString(params, "cwd"))
	label := paramString(params, "label")
	if label == "" {
		label = filepath.Base(cwd)
	}
	spaceID, tabID := freshCoreID("sp"), freshCoreID("tb")
	address, err := coreSpawn(socket, cwd, spaceID, tabID)
	if err != nil {
		return "", "", err
	}
	err = editCoreDocument(socket, func(d *coreDocHandle) error {
		d.setSpaces(append(d.spaces(), jsonObject{
			"id": spaceID, "name": label, "folder": cwd,
			"tabs": []any{newCoreTab(tabID, "", address)},
		}))
		return nil
	})
	if err != nil {
		var uncertain *DeliveryUncertainError
		if !errors.As(err, &uncertain) {
			_ = coreKill(socket, address)
		}
	}
	return tabID, address, err
}

func newCoreTab(tabID, name, address string) jsonObject {
	return jsonObject{"id": tabID, "name": name, "root": jsonObject{"id": tabID, "type": "row", "children": []any{terminalBlock(address)}}}
}

func projectOf(p Projection, id string) *Project {
	for i := range p.Projects {
		if p.Projects[i].ID == id {
			return &p.Projects[i]
		}
	}
	return nil
}

func tabOf(p Projection, id string) *Tab {
	for i := range p.Tabs {
		if p.Tabs[i].ID == id {
			return &p.Tabs[i]
		}
	}
	return nil
}

func paneOf(p Projection, id string) *Pane {
	for i := range p.Panes {
		if p.Panes[i].ID == id {
			return &p.Panes[i]
		}
	}
	return nil
}

func tabAddresses(p Projection, tabID string) []string {
	var out []string
	for _, pane := range p.Panes {
		if pane.TabID == tabID {
			out = append(out, pane.TerminalID)
		}
	}
	return out
}

func coreCreateTab(socket string, p Projection, params map[string]any) (string, string, error) {
	projectID := paramString(params, "workspace_id")
	project := projectOf(p, projectID)
	if project == nil {
		return "", "", fmt.Errorf("herdr-core has no workspace %q", projectID)
	}
	if isOrphanSpace(project.ID) {
		return "", "", ErrCoreUnplaced
	}
	cwd := paramString(params, "cwd")
	if cwd == "" {
		cwd = project.CWD
	}
	tabID := freshCoreID("tb")
	address, err := coreSpawn(socket, defaultCoreCWD(cwd), project.ID, tabID)
	if err != nil {
		return "", "", err
	}
	err = editCoreDocument(socket, func(d *coreDocHandle) error {
		space, err := ensureCoreProject(d, p, project.ID)
		if err != nil {
			return err
		}
		space["tabs"] = append(spaceTabs(space), newCoreTab(tabID, "", address))
		return nil
	})
	if err != nil {
		var uncertain *DeliveryUncertainError
		if !errors.As(err, &uncertain) {
			_ = coreKill(socket, address)
		}
	}
	return tabID, address, err
}

func coreSplitPane(socket string, p Projection, params map[string]any) (string, string, error) {
	targetID := paramString(params, "target_pane_id")
	target := paneOf(p, targetID)
	if target == nil {
		return "", "", fmt.Errorf("herdr-core has no terminal %q", targetID)
	}
	axis := "row"
	if paramString(params, "direction") == "down" {
		axis = "column"
	}
	if isOrphanSpace(target.ProjectID) {
		return "", "", ErrCoreUnplaced
	}
	address, err := coreSpawn(socket, defaultCoreCWD(target.CWD), target.ProjectID, target.TabID)
	if err != nil {
		return "", "", err
	}
	err = editCoreDocument(socket, func(d *coreDocHandle) error {
		_, tab, err := ensureCoreTab(d, p, target.TabID)
		if err != nil {
			return err
		}
		if !splitTerminal(asObject(tab["root"]), target.TerminalID, axis, terminalBlock(address)) {
			return fmt.Errorf("the layout does not place terminal %q", target.TerminalID)
		}
		return nil
	})
	if err != nil {
		var uncertain *DeliveryUncertainError
		if !errors.As(err, &uncertain) {
			_ = coreKill(socket, address)
		}
	}
	return target.TabID, address, err
}

// dropFromDocument forgets terminals that have ended: the layout keeps no node
// for a program that is gone, and a Tab or Workspace left with none goes too.
func dropFromDocument(socket string, addresses ...string) error {
	return editCoreDocument(socket, func(d *coreDocHandle) error {
		kept := make([]any, 0, len(d.spaces()))
		for _, s := range d.spaces() {
			space := asObject(s)
			tabs := make([]any, 0, len(spaceTabs(space)))
			for _, t := range spaceTabs(space) {
				tab := asObject(t)
				root := asObject(tab["root"])
				touched := false
				for _, a := range addresses {
					if removeTerminal(root, a) {
						touched = true
					}
				}
				if touched && len(treeTerminals(root)) == 0 {
					continue
				}
				tabs = append(tabs, tab)
			}
			if len(tabs) == 0 && len(spaceTabs(space)) > 0 {
				continue
			}
			space["tabs"] = tabs
			kept = append(kept, space)
		}
		d.setSpaces(kept)
		return nil
	})
}

func coreClosePane(socket string, p Projection, paneID string) error {
	pane := paneOf(p, paneID)
	if pane == nil {
		return fmt.Errorf("herdr-core has no terminal %q", paneID)
	}
	if err := coreKill(socket, pane.TerminalID); err != nil {
		return err
	}
	return dropFromDocument(socket, pane.TerminalID)
}

func coreCloseTab(socket string, p Projection, tabID string) error {
	if tabOf(p, tabID) == nil {
		return fmt.Errorf("herdr-core has no tab %q", tabID)
	}
	addresses := tabAddresses(p, tabID)
	if err := coreKill(socket, addresses...); err != nil {
		return err
	}
	return dropFromDocument(socket, addresses...)
}

func coreCloseProject(socket string, p Projection, projectID string) error {
	if projectOf(p, projectID) == nil {
		return fmt.Errorf("herdr-core has no workspace %q", projectID)
	}
	var addresses []string
	for _, pane := range p.Panes {
		if pane.ProjectID == projectID {
			addresses = append(addresses, pane.TerminalID)
		}
	}
	if err := coreKill(socket, addresses...); err != nil {
		return err
	}
	return dropFromDocument(socket, addresses...)
}

func coreRenameProject(socket string, p Projection, projectID, label string) error {
	if projectID == "" || label == "" {
		return fmt.Errorf("project id and label are required")
	}
	return editCoreDocument(socket, func(d *coreDocHandle) error {
		space, err := ensureCoreProject(d, p, projectID)
		if err != nil {
			return err
		}
		space["name"] = label
		return nil
	})
}

func coreRenameTab(socket string, p Projection, tabID, label string) error {
	if tabID == "" || label == "" {
		return fmt.Errorf("tab id and label are required")
	}
	return editCoreDocument(socket, func(d *coreDocHandle) error {
		_, tab, err := ensureCoreTab(d, p, tabID)
		if err != nil {
			return err
		}
		tab["name"] = label
		return nil
	})
}

// moveInOrder lifts id out of order and puts it at slot, where slot counts in
// the order as it stood before the lift (Herdr's insert_index).
func moveInOrder(order []string, id string, slot int) []string {
	from := -1
	for i, v := range order {
		if v == id {
			from = i
		}
	}
	if from < 0 {
		return order
	}
	rest := append(append([]string{}, order[:from]...), order[from+1:]...)
	if slot > from {
		slot--
	}
	slot = max(0, min(slot, len(rest)))
	return append(append(rest[:slot:slot], id), rest[slot:]...)
}

func coreMoveProject(socket string, p Projection, projectID string, slot int) error {
	order := make([]string, 0, len(p.Projects))
	for _, project := range p.Projects {
		order = append(order, project.ID)
	}
	if projectOf(p, projectID) == nil {
		return fmt.Errorf("herdr-core has no workspace %q", projectID)
	}
	if isOrphanSpace(projectID) {
		return ErrCoreUnplaced
	}
	order = moveInOrder(order, projectID, slot)
	return editCoreDocument(socket, func(d *coreDocHandle) error {
		for _, project := range p.Projects {
			if isOrphanSpace(project.ID) {
				continue
			}
			if _, err := ensureCoreProject(d, p, project.ID); err != nil {
				return err
			}
		}
		d.setSpaces(reorderByID(d.spaces(), order))
		return nil
	})
}

func coreMoveTab(socket string, p Projection, tabID string, slot int) error {
	tab := tabOf(p, tabID)
	if tab == nil {
		return fmt.Errorf("herdr-core has no tab %q", tabID)
	}
	var order []string
	for _, t := range p.Tabs {
		if t.ProjectID == tab.ProjectID {
			order = append(order, t.ID)
		}
	}
	order = moveInOrder(order, tabID, slot)
	return editCoreDocument(socket, func(d *coreDocHandle) error {
		space, err := ensureCoreProject(d, p, tab.ProjectID)
		if err != nil {
			return err
		}
		space["tabs"] = reorderByID(spaceTabs(space), order)
		return nil
	})
}
