package nativeui

/**
 * [INPUT]: 依赖 Herdr 权威排序、pane.swap、pane.move 协议以及 MyGo 原生 Drag/Drop 事件
 * [OUTPUT]: 提供 Workspace/Tab/Panes 安全拖放校验、目标索引计算、跨 Tab/Project 移动与卡片布局放置、Tab 并入 Tab 的合并计划（canMergeTabs/planTabMerge/runTabMerge）、同 Tab 边缘分栏的出去/回来序列（runSplitPane）
 * [POS]: nativeui 拖拽语义桥接层；仅在 Drop 提交 Herdr mutation，预览不修改 runtime
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"sort"

	"github.com/thewei/solco/internal/herdr"
)

// treeNodeDrag is scoped to one Herdr instance and hierarchy node.
// It is the canonical drag payload shared across sidebar tree rows and terminal cards.
type treeNodeDrag struct {
	Instance string
	Kind     string // project, tab, pane
	ParentID string
	ID       string
}

type treeRowDrag struct {
	Value  treeNodeDrag
	Accept func(treeNodeDrag) bool
	Drop   func(treeNodeDrag, bool)
	// CanMerge / Merge are the optional "fold the dragged node into this row"
	// verb (a Tab dropped on the middle of another Tab row).
	CanMerge func(treeNodeDrag) bool
	Merge    func(treeNodeDrag)
}

func (d *treeRowDrag) canMerge(source treeNodeDrag) bool {
	return d.CanMerge != nil && d.Merge != nil && d.CanMerge(source)
}

// treeDragFor binds a row's drop target to the current authoritative
// projection. Invalid/self drags have no preview or mutation.
func (s *Shell) treeDragFor(target treeNodeDrag) *treeRowDrag {
	return &treeRowDrag{
		Value: target,
		Accept: func(source treeNodeDrag) bool {
			return s.canReorderTree(source, target)
		},
		Drop: func(source treeNodeDrag, before bool) {
			s.reorderTree(source, target, before)
		},
		CanMerge: func(source treeNodeDrag) bool { return s.canMergeTabs(source, target) },
		Merge:    func(source treeNodeDrag) { s.mergeTabs(source, target) },
	}
}

func (s *Shell) canReorderTree(from, to treeNodeDrag) bool {
	if s.loading || s.activeInstance == "" || from.Instance != s.activeInstance ||
		to.Instance != s.activeInstance || from.ID == to.ID {
		return false
	}
	switch from.Kind {
	case "project":
		return to.Kind == "project" &&
			containsProject(s.projection, from.ID) &&
			containsProject(s.projection, to.ID)
	case "tab":
		return to.Kind == "tab" &&
			from.ParentID == to.ParentID &&
			tabInProject(s.projection, from.ID, from.ParentID) &&
			tabInProject(s.projection, to.ID, to.ParentID)
	case "pane":
		if !paneBelongsToTab(s.projection, from.ID, from.ParentID) || tabZoomed(s.projection, from.ParentID) {
			return false
		}
		switch to.Kind {
		case "pane":
			return paneBelongsToTab(s.projection, to.ID, to.ParentID) && !tabZoomed(s.projection, to.ParentID)
		case "tab":
			return from.ParentID != to.ID && tabByID(s.projection, to.ID) != nil && !tabZoomed(s.projection, to.ID)
		case "project":
			return containsProject(s.projection, to.ID)
		}
	}
	return false
}

func containsProject(p herdr.Projection, id string) bool {
	for _, project := range p.Projects {
		if project.ID == id {
			return true
		}
	}
	return false
}

func tabInProject(p herdr.Projection, id, projectID string) bool {
	for _, tab := range p.Tabs {
		if tab.ID == id && tab.ProjectID == projectID {
			return true
		}
	}
	return false
}

func tabZoomed(p herdr.Projection, tabID string) bool {
	for _, layout := range p.Layouts {
		if layout.TabID == tabID {
			return layout.Zoomed
		}
	}
	return false
}

// dropInsertionIndex gives Herdr's insert_index: the slot in the CURRENT list
// (before the dragged item is lifted out) the item is inserted ahead of, so a
// rightward move is not shifted down by one (live-probed on Herdr 0.9.5:
// tab.move/workspace.move with insert_index N lands in final slot N-1 when it
// moves right). No-op drops do not roundtrip to Herdr.
func dropInsertionIndex(ids []string, source, target string, before bool) (int, bool) {
	from, to := -1, -1
	for i, id := range ids {
		if id == source {
			from = i
		}
		if id == target {
			to = i
		}
	}
	if from < 0 || to < 0 || from == to {
		return 0, false
	}
	at := to
	if !before {
		at++
	}
	return at, at != from && at != from+1
}

func (s *Shell) reorderTree(from, to treeNodeDrag, before bool) {
	if !s.canReorderTree(from, to) {
		return
	}
	if s.onReorder != nil {
		s.onReorder(from, to, before)
	}
	instance := s.activeInstance
	switch from.Kind {
	case "project":
		projects := orderedProjects(s.projection)
		ids := make([]string, 0, len(projects))
		for _, p := range projects {
			ids = append(ids, p.ID)
		}
		if index, ok := dropInsertionIndex(ids, from.ID, to.ID, before); ok {
			s.mutate(func() (herdr.Projection, error) {
				return s.runtime.MoveProject(instance, from.ID, uint(index))
			})
		}
	case "tab":
		tabs := tabsForProject(s.projection, from.ParentID)
		ids := make([]string, 0, len(tabs))
		for _, tab := range tabs {
			ids = append(ids, tab.ID)
		}
		if index, ok := dropInsertionIndex(ids, from.ID, to.ID, before); ok {
			s.mutate(func() (herdr.Projection, error) {
				return s.runtime.MoveTab(instance, from.ID, uint(index))
			})
		}
	case "pane":
		switch to.Kind {
		case "pane":
			if from.ParentID == to.ParentID {
				s.swapPaneDrop(from.ID, to.ID, from.ParentID)
			} else {
				split := "down"
				if before {
					split = "right"
				}
				s.movePaneDrop(from.ID, herdr.PaneMoveDestination{
					Type:         "tab",
					TabID:        to.ParentID,
					Split:        split,
					TargetPaneID: to.ID,
				})
			}
		case "tab":
			s.movePaneDrop(from.ID, herdr.PaneMoveDestination{
				Type:  "tab",
				TabID: to.ID,
				Split: "right",
			})
		case "project":
			s.movePaneDrop(from.ID, herdr.PaneMoveDestination{
				Type:        "new_tab",
				WorkspaceID: to.ID,
			})
		}
	}
}

// canMergeTabs reports whether dragging Tab from onto Tab to may fold its Panes
// into it: same Herdr instance and Workspace, both present and not zoomed (a
// zoomed layout refuses structural edits, as for Pane drops).
func (s *Shell) canMergeTabs(from, to treeNodeDrag) bool {
	if s.loading || s.activeInstance == "" || from.Instance != s.activeInstance ||
		to.Instance != s.activeInstance || from.Kind != "tab" || to.Kind != "tab" ||
		from.ID == to.ID || from.ParentID != to.ParentID {
		return false
	}
	src, dst := tabByID(s.projection, from.ID), tabByID(s.projection, to.ID)
	return src != nil && dst != nil && src.ProjectID == dst.ProjectID &&
		!tabZoomed(s.projection, src.ID) && !tabZoomed(s.projection, dst.ID) &&
		len(panesForTab(s.projection, src.ID)) > 0
}

// tabMergeStep is one pane.move of a Tab merge, expressed against the
// projection as it was before the first move.
type tabMergeStep struct {
	Pane herdr.Pane
	Dest herdr.PaneMoveDestination
}

// planTabMerge lists the moves that fold every Pane of Tab from into Tab to, in
// the source's spatial order: the first lands to the right of the destination's
// last Pane, each next one stacks under the Pane before it, so the merged Tab
// reads left to right and no Pane lands on top of another. The source Tab
// closes itself when its last Pane leaves (Herdr's own rule). TargetPaneID of
// every step after the first is filled in by the runner from the move's result,
// because the anchor is a Pane that was just moved.
func planTabMerge(p herdr.Projection, from, to string) []tabMergeStep {
	moved := panesForTab(p, from)
	sortPanesByLayout(p, from, moved)
	if len(moved) == 0 {
		return nil
	}
	anchor := ""
	if rest := panesForTab(p, to); len(rest) > 0 {
		sortPanesByLayout(p, to, rest)
		anchor = rest[len(rest)-1].ID
	}
	steps := make([]tabMergeStep, 0, len(moved))
	for i, pane := range moved {
		dest := herdr.PaneMoveDestination{Type: "tab", TabID: to, Split: "right", TargetPaneID: anchor}
		if i > 0 {
			dest.Split, dest.TargetPaneID = "down", ""
		}
		steps = append(steps, tabMergeStep{Pane: pane, Dest: dest})
	}
	return steps
}

// currentPaneID follows a Pane through a move: the id the result projection
// gives its terminal, or the old one when the runtime keeps ids stable.
func currentPaneID(p herdr.Projection, old herdr.Pane) string {
	if old.TerminalID != "" {
		for _, pane := range p.Panes {
			if pane.TerminalID == old.TerminalID {
				return pane.ID
			}
		}
	}
	return old.ID
}

// mergeTabs folds the dragged Tab's Panes into the target Tab: one Herdr
// pane.move per Pane (the runtime owns the layout), the destination selected
// at the end. Nothing happens when the pair is not mergeable.
func (s *Shell) mergeTabs(from, to treeNodeDrag) {
	s.mergeTabsWithSelection(from, to, true)
}

// mergeTabsWithSelection is mergeTabs with explicit control over whether the
// merged destination replaces the center selection (true for titlebar/sidebar,
// false for the right-panel Terminal tab bar).
func (s *Shell) mergeTabsWithSelection(from, to treeNodeDrag, adoptSelection bool) {
	if !s.canMergeTabs(from, to) {
		return
	}
	if s.onMerge != nil {
		s.onMerge(from, to)
	}
	steps := planTabMerge(s.projection, from.ID, to.ID)
	instance := s.activeInstance
	if !adoptSelection {
		s.sidePanel.termTabID = to.ID
		s.sidePanel.termPaneID = ""
		if to.ParentID != "" {
			if s.sidePanel.termTabByProject == nil {
				s.sidePanel.termTabByProject = make(map[string]string)
			}
			s.sidePanel.termTabByProject[to.ParentID] = to.ID
		}
		s.mutate(func() (herdr.Projection, error) {
			return runTabMerge(s.runtime, instance, steps)
		})
		return
	}
	s.mutateSelecting(func() (herdr.Projection, error) {
		return runTabMerge(s.runtime, instance, steps)
	})
}

// paneMover is the slice of the Herdr manager the drop sequences need; tests
// stand a recorder in for it.
type paneMover interface {
	MovePane(session, paneID string, dest herdr.PaneMoveDestination, focus bool) (herdr.Projection, error)
	SwapPanes(session, sourceID, targetID string) (herdr.Projection, error)
}

// runTabMerge performs the plan one pane.move at a time. Each step follows its
// Pane (and the anchor it lands beside) through the previous result, so a
// runtime that renumbers Panes on a move cannot send the next one astray.
func runTabMerge(m paneMover, instance string, steps []tabMergeStep) (herdr.Projection, error) {
	var (
		proj   herdr.Projection
		anchor string
	)
	for i, step := range steps {
		dest, id := step.Dest, step.Pane.ID
		if i > 0 {
			dest.TargetPaneID = anchor
			id = currentPaneID(proj, step.Pane)
		}
		var err error
		if proj, err = m.MovePane(instance, id, dest, i == len(steps)-1); err != nil {
			return proj, err
		}
		anchor = currentPaneID(proj, step.Pane)
	}
	return proj, nil
}

type paneCardDrag struct {
	Instance string
	TabID    string
	PaneID   string
}

func (s *Shell) canDragPaneCard(paneID string) bool {
	return s.canDragPaneCardInTab(paneID, s.selectedTabID)
}

func (s *Shell) canDragPaneCardInTab(paneID, tabID string) bool {
	return !s.loading && s.activeInstance != "" && tabID != "" &&
		!tabZoomed(s.projection, tabID) &&
		paneBelongsToTab(s.projection, paneID, tabID)
}

func (s *Shell) canDropOnPaneCard(from treeNodeDrag, toPaneID, tabID string) bool {
	return !s.loading && s.activeInstance != "" &&
		from.Instance == s.activeInstance &&
		from.Kind == "pane" &&
		from.ID != toPaneID &&
		!tabZoomed(s.projection, tabID) &&
		paneBelongsToTab(s.projection, from.ID, from.ParentID) &&
		!tabZoomed(s.projection, from.ParentID) &&
		paneBelongsToTab(s.projection, toPaneID, tabID)
}

type paneCardDropAction int

const (
	paneCardDropNone paneCardDropAction = iota
	paneCardDropSwap
	paneCardDropSplitLeft
	paneCardDropSplitRight
	paneCardDropSplitTop
	paneCardDropSplitBottom
)

const paneCardDropEdgeRatio float32 = 0.28

// resolvePaneCardDropAction maps a pointer coordinate over a target pane card
// into a 5-zone drop geometry: 28% edge bands split Left/Right/Top/Bottom
// (nearest edge wins in corners), and the central 44%x44% core swaps (or merges
// into the tab when dragged from another tab).
func resolvePaneCardDropAction(from treeNodeDrag, toPaneID, toTabID string, px, py, cardW, cardH float32) (paneCardDropAction, string) {
	if cardW > 0 && cardH > 0 {
		nx := px / cardW
		ny := py / cardH
		bestDist := paneCardDropEdgeRatio
		action := paneCardDropNone
		label := ""
		if nx >= 0 && nx < bestDist {
			bestDist, action, label = nx, paneCardDropSplitLeft, "Split Left"
		}
		if d := 1 - nx; d >= 0 && d < bestDist {
			bestDist, action, label = d, paneCardDropSplitRight, "Split Right"
		}
		if ny >= 0 && ny < bestDist {
			bestDist, action, label = ny, paneCardDropSplitTop, "Split Top"
		}
		if d := 1 - ny; d >= 0 && d < bestDist {
			action, label = paneCardDropSplitBottom, "Split Bottom"
		}
		if action != paneCardDropNone {
			return action, label
		}
	}
	if from.ParentID == toTabID {
		return paneCardDropSwap, "Swap"
	}
	return paneCardDropSwap, "Move to Tab"
}

func (s *Shell) handlePaneCardDrop(from treeNodeDrag, toPaneID, toTabID string, action paneCardDropAction) {
	switch action {
	case paneCardDropSwap:
		if from.ParentID == toTabID {
			s.swapPaneDrop(from.ID, toPaneID, toTabID)
		} else {
			s.movePaneDrop(from.ID, herdr.PaneMoveDestination{
				Type:         "tab",
				TabID:        toTabID,
				Split:        "right",
				TargetPaneID: toPaneID,
			})
		}
	case paneCardDropSplitRight:
		s.splitPaneDrop(from, toPaneID, toTabID, "right", false)
	case paneCardDropSplitBottom:
		s.splitPaneDrop(from, toPaneID, toTabID, "down", false)
	case paneCardDropSplitLeft:
		s.splitPaneDrop(from, toPaneID, toTabID, "right", true)
	case paneCardDropSplitTop:
		s.splitPaneDrop(from, toPaneID, toTabID, "down", true)
	}
}

// splitPaneDrop puts the dragged Pane beside the target one: split "right" /
// "down" places it after the target, and swapAfter then trades the two so it
// ends up left of / above it. Herdr's pane.move onto the Pane's own Tab is a
// silent no-op (changed:false, live-probed on Herdr 0.9.5), and every card
// drop is inside one Tab, so a same-Tab split leaves through a throwaway new
// Tab and comes back beside the target; the throwaway Tab closes itself when
// the Pane leaves it. A failed return takes the Pane back to where it was.
func (s *Shell) splitPaneDrop(from treeNodeDrag, toPaneID, toTabID, split string, swapAfter bool) {
	instance := s.activeInstance
	dest := herdr.PaneMoveDestination{Type: "tab", TabID: toTabID, Split: split, TargetPaneID: toPaneID}
	sameTab := from.ParentID == toTabID
	var moved herdr.Pane
	if p := paneByID(s.projection, from.ID); p != nil {
		moved = *p
	} else {
		moved = herdr.Pane{ID: from.ID}
	}
	workspace := ""
	if tab := tabByID(s.projection, toTabID); tab != nil {
		workspace = tab.ProjectID
	}
	if s.isSidePanelPane(toPaneID) || s.isSidePanelPane(from.ID) || s.isSidePanelTab(toTabID) {
		s.mutate(func() (herdr.Projection, error) {
			return runSplitPane(s.runtime, instance, moved, sameTab, workspace, dest, swapAfter)
		})
		return
	}
	s.mutateSelecting(func() (herdr.Projection, error) {
		return runSplitPane(s.runtime, instance, moved, sameTab, workspace, dest, swapAfter)
	})
}

// runSplitPane is splitPaneDrop's sequence against any paneMover.
func runSplitPane(m paneMover, instance string, moved herdr.Pane, sameTab bool, workspace string,
	dest herdr.PaneMoveDestination, swapAfter bool) (herdr.Projection, error) {
	id := moved.ID
	if sameTab {
		out, err := m.MovePane(instance, id, herdr.PaneMoveDestination{Type: "new_tab", WorkspaceID: workspace}, false)
		if err != nil {
			return out, err
		}
		id = currentPaneID(out, moved)
	}
	proj, err := m.MovePane(instance, id, dest, true)
	if err != nil {
		if sameTab {
			// Best effort: the Pane must not stay stranded in the throwaway Tab.
			back := herdr.PaneMoveDestination{Type: "tab", TabID: dest.TabID, Split: "right", TargetPaneID: dest.TargetPaneID}
			_, _ = m.MovePane(instance, id, back, true)
		}
		return proj, err
	}
	if swapAfter {
		return m.SwapPanes(instance, currentPaneID(proj, moved), dest.TargetPaneID)
	}
	return proj, nil
}

func (s *Shell) swapPaneDrop(from, to, tabID string) {
	if !s.canDropOnPaneCard(treeNodeDrag{
		Instance: s.activeInstance,
		Kind:     "pane",
		ParentID: tabID,
		ID:       from,
	}, to, tabID) {
		return
	}
	instance := s.activeInstance
	s.mutate(func() (herdr.Projection, error) {
		return s.runtime.SwapPanes(instance, from, to)
	})
}

func (s *Shell) movePaneDrop(paneID string, dest herdr.PaneMoveDestination) {
	instance := s.activeInstance
	if s.isSidePanelPane(paneID) || s.isSidePanelTab(dest.TabID) {
		if dest.Type == "tab" && dest.TabID != "" {
			s.sidePanel.termTabID = dest.TabID
			s.sidePanel.termPaneID = paneID
			if tab := tabByID(s.projection, dest.TabID); tab != nil && tab.ProjectID != "" {
				if s.sidePanel.termTabByProject == nil {
					s.sidePanel.termTabByProject = make(map[string]string)
				}
				s.sidePanel.termTabByProject[tab.ProjectID] = dest.TabID
			}
			s.mutate(func() (herdr.Projection, error) {
				return s.runtime.MovePane(instance, paneID, dest, true)
			})
			return
		}
		if dest.Type == "new_tab" && dest.WorkspaceID != "" {
			s.moveSidePanelPaneToNewTab(paneID, dest.WorkspaceID)
			return
		}
		s.mutate(func() (herdr.Projection, error) {
			return s.runtime.MovePane(instance, paneID, dest, true)
		})
		return
	}
	s.mutateSelecting(func() (herdr.Projection, error) {
		return s.runtime.MovePane(instance, paneID, dest, true)
	})
}

func orderedProjects(p herdr.Projection) []herdr.Project {
	result := append([]herdr.Project(nil), p.Projects...)
	sort.SliceStable(result, func(i, j int) bool {
		return result[i].Number < result[j].Number
	})
	return result
}

// sortPanesByLayout puts the Sidebar and breadcrumb in the spatial order of
// Herdr's actual split view; a pane swap stays visible after reconciliation.
// Geometry is read only. Missing layouts retain the snapshot's order.
func sortPanesByLayout(p herdr.Projection, tabID string, panes []herdr.Pane) {
	var layout *herdr.Layout
	for i := range p.Layouts {
		if p.Layouts[i].TabID == tabID {
			layout = &p.Layouts[i]
			break
		}
	}
	if layout == nil {
		return
	}
	rects := make(map[string]herdr.LayoutRect, len(layout.Panes))
	for _, pane := range layout.Panes {
		rects[pane.PaneID] = pane.Rect
	}
	sort.SliceStable(panes, func(i, j int) bool {
		a, okA := rects[panes[i].ID]
		b, okB := rects[panes[j].ID]
		if !okA || !okB {
			return okA && !okB
		}
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		return a.X < b.X
	})
}
