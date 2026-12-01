package herdr

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
)

// The herdr-core form's Projection (docs/product-decisions.md, 2026-11-14):
// terminals come from `terminal.list`, the Workspace/Tab/Pane layout from the
// shared `herdr-app` document the Herdr app also writes (github.com/herdrdev/
// herdr-app, src/mirror.rs + src/layout.rs). A terminal the document does not
// place is adopted by its `herdr.space` / `herdr.tab` labels, else it joins the
// "Terminals" Project. Everything is read-only in P1; nothing is written back.

const (
	coreDocName      = "herdr-app"
	coreSpaceLabel   = "herdr.space"
	coreTabLabel     = "herdr.tab"
	coreSeenLabel    = "herdr.seen"
	coreOrphanSpace  = "terminals"
	coreOrphanLabel  = "Terminals"
	coreLayoutWidth  = 200
	coreLayoutHeight = 50
)

// isOrphanSpace says whether a Project id is one of Solco's own gatherings of
// terminals no document places: "Terminals" for this machine's, and one per
// machine added with `hc machine add` ("terminals@<machine>", labelled with the
// machine's name) for the terminals whose address is `machine/t7`.
func isOrphanSpace(id string) bool {
	return id == coreOrphanSpace || strings.HasPrefix(id, coreOrphanSpace+"@")
}

// IsOrphanProjectID reports whether id is a synthetic gathering of unplaced
// herdr-core terminals ("terminals" / "terminals@<machine>") rather than a
// real Workspace in the layout document.
func IsOrphanProjectID(id string) bool {
	return isOrphanSpace(id)
}

// orphanSpaceFor is the gathering an unplaced terminal falls into.
func orphanSpaceFor(address string) (id, label string) {
	if machine, _, ok := strings.Cut(address, "/"); ok && machine != "" {
		return coreOrphanSpace + "@" + machine, machine
	}
	return coreOrphanSpace, coreOrphanLabel
}

type coreTerminal struct {
	Address string            `json:"address"`
	Name    string            `json:"name"`
	State   string            `json:"state"`
	CWD     string            `json:"cwd"`
	Title   string            `json:"title"`
	Turn    uint64            `json:"turn"`
	Argv    []string          `json:"argv"`
	Labels  map[string]string `json:"labels"`
	// Reported is true once the program has reported a status through OSC 7501;
	// the core guesses nothing, so an unreported terminal has no agent status.
	Reported bool `json:"reported"`
	Status   *struct {
		State string `json:"state"`
	} `json:"status"`
	Foreground *struct {
		Name string `json:"name"`
		CWD  string `json:"cwd"`
	} `json:"foreground"`
}

type coreTerminalList struct {
	Terminals []coreTerminal `json:"terminals"`
}

// coreDocument and its parts keep only what Solco reads. P2's writes must
// round-trip unknown fields; the read path does not need them.
type coreDocument struct {
	Spaces []coreSpace `json:"spaces"`
}

type coreSpace struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Folder string    `json:"folder"`
	Tabs   []coreTab `json:"tabs"`
}

type coreTab struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Root coreNode `json:"root"`
}

// coreNode is the app's layout tree: block | row | column | stack. A block's
// content is untagged — `{terminal}`, `{mod,props}`, `{tab|context,pane}` or
// `{agent}`; only the first is a Pane here.
type coreNode struct {
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Content  json.RawMessage `json:"content"`
	Children []coreNode      `json:"children"`
	Active   string          `json:"active"`
	Hidden   bool            `json:"hidden"`
	Size     *struct {
		Weight *float64 `json:"weight"`
	} `json:"size"`
}

type coreDocResult struct {
	Value   *coreDocument `json:"value"`
	Version uint64        `json:"version"`
}

func (m *Manager) coreProjection(session string) (Projection, error) {
	socket := CoreSocketPath(session)
	var list coreTerminalList
	if err := coreCall(socket, "terminal.list", nil, &list); err != nil {
		return Projection{}, err
	}
	var doc coreDocResult
	// A core without the document, or an unreadable one, still has terminals:
	// the labels and the "Terminals" Project carry them.
	if err := coreCall(socket, "doc.get", map[string]any{"name": coreDocName}, &doc); err != nil {
		doc = coreDocResult{}
	}
	projection := projectCore(list.Terminals, doc.Value)
	m.applyCoreZoom(session, &projection)
	return projection, nil
}

func (t coreTerminal) live() bool { return t.State == "" || t.State == "live" }

func (t coreTerminal) agentStatus() string {
	if !t.Reported || t.Status == nil {
		return ""
	}
	switch t.Status.State {
	case "working":
		return "working"
	case "blocked", "error":
		return "blocked"
	}
	// idle, done, …: done only while a turn is unseen (docs/labels.md).
	if seen, ok := t.Labels[coreSeenLabel]; ok {
		if n, err := strconv.ParseUint(seen, 10, 64); err == nil && t.Turn > n {
			return "done"
		}
	}
	return "idle"
}

func (t coreTerminal) paneLabel() string {
	label := firstString(stringPtr(t.Labels[coreTitleLabel]), stringPtr(t.Name), stringPtr(t.Title))
	if label == "" && t.Foreground != nil {
		label = t.Foreground.Name
	}
	if label == "" && len(t.Argv) > 0 {
		label = filepath.Base(t.Argv[0])
	}
	if label == "" {
		label = t.Address
	}
	return label
}

func (t coreTerminal) agentKind() string {
	if !t.Reported {
		return ""
	}
	if t.Foreground != nil && t.Foreground.Name != "" {
		return t.Foreground.Name
	}
	if len(t.Argv) > 0 {
		return filepath.Base(t.Argv[0])
	}
	return ""
}

func (t coreTerminal) cwd() string {
	if t.Foreground != nil && t.Foreground.CWD != "" {
		return t.Foreground.CWD
	}
	return t.CWD
}

// coreTabPlan is one Tab before its geometry: the terminals it shows, in
// layout order, and the layout rectangle each one gets.
type coreTabPlan struct {
	spaceID, spaceLabel, spaceCWD string
	tabID, tabLabel               string
	panes                         []corePanePlan
	splits                        []LayoutSplit
}

type corePanePlan struct {
	address string
	rect    LayoutRect
}

func projectCore(terminals []coreTerminal, doc *coreDocument) Projection {
	live := make(map[string]coreTerminal, len(terminals))
	order := make([]string, 0, len(terminals))
	for _, t := range terminals {
		if t.Address == "" || !t.live() {
			continue
		}
		live[t.Address] = t
		order = append(order, t.Address)
	}

	placed := make(map[string]bool, len(live))
	var plans []coreTabPlan
	if doc != nil {
		for _, space := range doc.Spaces {
			for _, tab := range space.Tabs {
				plan := coreTabPlan{spaceID: space.ID, spaceLabel: space.Name, spaceCWD: space.Folder, tabID: tab.ID, tabLabel: tab.Name}
				area := LayoutRect{Width: coreLayoutWidth, Height: coreLayoutHeight}
				if root, ok := pruneCoreNode(tab.Root, live); ok {
					layoutCoreNode(root, area, func(address string, rect LayoutRect) {
						if !placed[address] {
							placed[address] = true
							plan.panes = append(plan.panes, corePanePlan{address: address, rect: rect})
						}
					}, &plan.splits)
				}
				plans = append(plans, plan)
			}
		}
	}

	// Adopt what the document does not place: labelled terminals join (or open)
	// the space and tab they name; the rest each become a Tab of "Terminals".
	spaceIndex := map[string]string{}
	for _, p := range plans {
		spaceIndex[p.spaceID] = p.spaceLabel
	}
	tabAt := map[string]int{}
	for i, p := range plans {
		tabAt[p.spaceID+"\x00"+p.tabID] = i
	}
	for _, address := range order {
		if placed[address] {
			continue
		}
		t := live[address]
		spaceID, tabID := t.Labels[coreSpaceLabel], t.Labels[coreTabLabel]
		orphanLabel := ""
		if spaceID == "" {
			spaceID, orphanLabel = orphanSpaceFor(address)
			tabID = address
		} else if tabID == "" {
			tabID = spaceID
		}
		key := spaceID + "\x00" + tabID
		i, ok := tabAt[key]
		if !ok {
			label := spaceIndex[spaceID]
			if orphanLabel != "" {
				label = orphanLabel
			}
			if label == "" {
				label = spaceID
			}
			plans = append(plans, coreTabPlan{spaceID: spaceID, spaceLabel: label, tabID: tabID, tabLabel: t.paneLabel()})
			i = len(plans) - 1
			tabAt[key] = i
		}
		plans[i].panes = append(plans[i].panes, corePanePlan{address: address})
		placed[address] = true
	}
	// Terminals the adoption just appended have no rectangle yet: tile them in
	// a row, which is also how a labelled tab with several terminals reads.
	for i := range plans {
		tileUnplaced(&plans[i])
	}
	return buildCoreProjection(plans, live)
}

func tileUnplaced(plan *coreTabPlan) {
	var missing []int
	for i, p := range plan.panes {
		if p.rect.Width == 0 {
			missing = append(missing, i)
		}
	}
	if len(missing) == 0 {
		return
	}
	if len(missing) == len(plan.panes) {
		width := coreLayoutWidth / len(plan.panes)
		for i := range plan.panes {
			plan.panes[i].rect = LayoutRect{X: uint16(i * width), Width: uint16(width), Height: coreLayoutHeight}
		}
		last := len(plan.panes) - 1
		plan.panes[last].rect.Width = uint16(coreLayoutWidth - last*width)
		// A divider between neighbours of an adopted row. The first drag writes
		// the row into the document (ensureCoreTab: equal weights, the tab id
		// as the row id), so these ids are the ones the document will give.
		if !isOrphanSpace(plan.spaceID) {
			for i := 0; i < last; i++ {
				plan.splits = append(plan.splits, LayoutSplit{
					ID: plan.tabID + ":" + strconv.Itoa(i), Direction: "right",
					Ratio: float64(plan.panes[i].rect.X+plan.panes[i].rect.Width) / float64(coreLayoutWidth),
					Rect:  LayoutRect{Width: coreLayoutWidth, Height: coreLayoutHeight},
				})
			}
		}
		return
	}
	// A mixed tab (some placed by the document, some adopted): the adopted
	// ones share a strip under the layout rather than overlapping it.
	height := coreLayoutHeight / 4
	for i := range plan.panes {
		plan.panes[i].rect.Height = max(plan.panes[i].rect.Height*3/4, 1)
	}
	width := coreLayoutWidth / len(missing)
	for n, i := range missing {
		plan.panes[i].rect = LayoutRect{X: uint16(n * width), Y: uint16(coreLayoutHeight - height), Width: uint16(width), Height: uint16(height)}
	}
}

// pruneCoreNode drops the blocks that draw no Pane: a terminal that is not live (the
// document keeps a finished terminal's block until it is removed): a block that
// draws nothing must not keep its share of the row. A container left without
// children goes too. The document itself is never touched.
func pruneCoreNode(node coreNode, live map[string]coreTerminal) (coreNode, bool) {
	switch node.Type {
	case "block":
		var content struct {
			Terminal string `json:"terminal"`
		}
		if json.Unmarshal(node.Content, &content) != nil || content.Terminal == "" {
			return node, false // mod / context / agent blocks are not Panes here
		}
		_, ok := live[content.Terminal]
		return node, ok
	case "row", "column", "stack":
		kept := make([]coreNode, 0, len(node.Children))
		for _, child := range node.Children {
			if c, ok := pruneCoreNode(child, live); ok {
				kept = append(kept, c)
			}
		}
		if len(kept) == 0 {
			return node, false
		}
		node.Children = kept
		return node, true
	}
	return node, true
}

// layoutCoreNode walks the tree handing each Terminal block its rectangle.
// Rows and columns divide their extent by `size.weight` (default 1); a stack
// shows its active (else first visible) child over the whole rectangle; mod,
// context and agent blocks are not Panes here.
//
// Each boundary between two neighbours of a row or column is one LayoutSplit:
// its Rect is the whole container and its Ratio the boundary's place in it, so
// the divider the UI draws lands on the cell where the two panes meet. splits
// may be nil.
func layoutCoreNode(node coreNode, rect LayoutRect, emit func(address string, rect LayoutRect), splits *[]LayoutSplit) {
	if node.Hidden || rect.Width == 0 || rect.Height == 0 {
		return
	}
	switch node.Type {
	case "block":
		var content struct {
			Terminal string `json:"terminal"`
		}
		if json.Unmarshal(node.Content, &content) == nil && content.Terminal != "" {
			emit(content.Terminal, rect)
		}
	case "row", "column":
		var kids []coreNode
		total := 0.0
		for _, child := range node.Children {
			if child.Hidden {
				continue
			}
			kids = append(kids, child)
			total += coreWeight(child)
		}
		if len(kids) == 0 || total <= 0 {
			return
		}
		extent := float64(rect.Width)
		if node.Type == "column" {
			extent = float64(rect.Height)
		}
		offset := 0.0
		for i, child := range kids {
			share := extent * coreWeight(child) / total
			end := offset + share
			if i == len(kids)-1 {
				end = extent
			}
			start := uint16(offset + 0.5)
			length := uint16(end+0.5) - start
			child := child
			if node.Type == "row" {
				layoutCoreNode(child, LayoutRect{X: rect.X + start, Y: rect.Y, Width: length, Height: rect.Height}, emit, splits)
			} else {
				layoutCoreNode(child, LayoutRect{X: rect.X, Y: rect.Y + start, Width: rect.Width, Height: length}, emit, splits)
			}
			if splits != nil && i < len(kids)-1 {
				direction := "right"
				if node.Type == "column" {
					direction = "down"
				}
				*splits = append(*splits, LayoutSplit{
					ID: node.ID + ":" + strconv.Itoa(i), Direction: direction, Ratio: end / extent, Rect: rect,
				})
			}
			offset = end
		}
	case "stack":
		var shown *coreNode
		for i := range node.Children {
			child := &node.Children[i]
			if child.Hidden {
				continue
			}
			if shown == nil {
				shown = child
			}
			if node.Active != "" && child.ID == node.Active {
				shown = child
				break
			}
		}
		if shown != nil {
			layoutCoreNode(*shown, rect, emit, splits)
		}
	}
}

func coreWeight(n coreNode) float64 {
	if n.Size != nil && n.Size.Weight != nil && *n.Size.Weight > 0 {
		return *n.Size.Weight
	}
	return 1
}

func buildCoreProjection(plans []coreTabPlan, live map[string]coreTerminal) Projection {
	projection := Projection{
		Projects: []Project{}, Tabs: []Tab{}, Panes: []Pane{}, Layouts: []Layout{}, Agents: []Agent{},
	}
	projectAt := map[string]int{}
	for _, plan := range plans {
		if len(plan.panes) == 0 {
			continue
		}
		pi, ok := projectAt[plan.spaceID]
		if !ok {
			projection.Projects = append(projection.Projects, Project{
				ID: plan.spaceID, Label: displayLabel(plan.spaceLabel, spaceFallback(plan)),
				Number: uint(len(projection.Projects) + 1), CWD: plan.spaceCWD,
			})
			pi = len(projection.Projects) - 1
			projectAt[plan.spaceID] = pi
		}
		project := &projection.Projects[pi]
		tab := Tab{
			ID: plan.tabID, ProjectID: plan.spaceID, Label: displayLabel(plan.tabLabel, live[plan.panes[0].address].paneLabel()),
			Number: project.TabCount + 1, PaneCount: uint(len(plan.panes)),
		}
		layout := Layout{
			ProjectID: plan.spaceID, TabID: plan.tabID,
			Area:   LayoutRect{Width: coreLayoutWidth, Height: coreLayoutHeight},
			Panes:  make([]LayoutPane, 0, len(plan.panes)),
			Splits: append([]LayoutSplit{}, plan.splits...),
		}
		statuses := make([]string, 0, len(plan.panes))
		for _, p := range plan.panes {
			t := live[p.address]
			status := t.agentStatus()
			statuses = append(statuses, status)
			projection.Panes = append(projection.Panes, Pane{
				ID: p.address, TerminalID: p.address, ProjectID: plan.spaceID, TabID: plan.tabID,
				Label: t.paneLabel(), Agent: t.agentKind(), AgentStatus: status, CWD: t.cwd(),
			})
			layout.Panes = append(layout.Panes, LayoutPane{PaneID: p.address, Rect: p.rect})
			if status != "" {
				projection.Agents = append(projection.Agents, Agent{
					TerminalID: p.address, ProjectID: plan.spaceID, TabID: plan.tabID, PaneID: p.address,
					Name: t.Name, Kind: t.agentKind(), Status: status, CWD: t.cwd(),
				})
			}
			if project.CWD == "" {
				project.CWD = t.cwd()
			}
		}
		tab.AgentStatus = rollupStatus(statuses)
		project.TabCount++
		project.PaneCount += tab.PaneCount
		if project.ActiveTabID == "" {
			project.ActiveTabID = tab.ID
		}
		if rank(tab.AgentStatus) > rank(project.AgentStatus) {
			project.AgentStatus = tab.AgentStatus
		}
		projection.Tabs = append(projection.Tabs, tab)
		projection.Layouts = append(projection.Layouts, layout)
	}
	if len(projection.Projects) > 0 {
		first := &projection.Projects[0]
		first.Focused = true
		projection.FocusedProjectID = first.ID
		for i := range projection.Tabs {
			if projection.Tabs[i].ProjectID == first.ID {
				projection.Tabs[i].Focused = true
				projection.FocusedTabID = projection.Tabs[i].ID
				break
			}
		}
		for i := range projection.Layouts {
			if projection.Layouts[i].TabID == projection.FocusedTabID && len(projection.Layouts[i].Panes) > 0 {
				id := projection.Layouts[i].Panes[0].PaneID
				projection.Layouts[i].FocusedPaneID = id
				projection.Layouts[i].Panes[0].Focused = true
				projection.FocusedPaneID = id
				for j := range projection.Panes {
					if projection.Panes[j].ID == id {
						projection.Panes[j].Focused = true
					}
				}
			}
		}
	}
	return projection
}

// spaceFallback names a Workspace the document gave no name: its folder, as
// the Herdr app does, else its id.
func spaceFallback(plan coreTabPlan) string {
	if plan.spaceCWD != "" {
		return filepath.Base(plan.spaceCWD)
	}
	return plan.spaceID
}

// focusCoreProjection marks the Tab (and Pane) just created as the runtime's
// focus. The core has no focus of its own; the window keeps its selection, and
// reads this only to land on what an action made.
func focusCoreProjection(p *Projection, tabID, paneID string) {
	tab := tabOf(*p, tabID)
	if tab == nil {
		return
	}
	for i := range p.Projects {
		p.Projects[i].Focused = p.Projects[i].ID == tab.ProjectID
	}
	for i := range p.Tabs {
		p.Tabs[i].Focused = p.Tabs[i].ID == tabID
	}
	for i := range p.Panes {
		p.Panes[i].Focused = p.Panes[i].ID == paneID
	}
	for i := range p.Layouts {
		layout := &p.Layouts[i]
		layout.FocusedPaneID = ""
		for j := range layout.Panes {
			layout.Panes[j].Focused = layout.TabID == tabID && layout.Panes[j].PaneID == paneID
			if layout.Panes[j].Focused {
				layout.FocusedPaneID = paneID
			}
		}
	}
	p.FocusedProjectID, p.FocusedTabID, p.FocusedPaneID = tab.ProjectID, tabID, paneID
}

func rank(status string) int {
	switch status {
	case "blocked":
		return 4
	case "working":
		return 3
	case "done":
		return 2
	case "idle":
		return 1
	}
	return 0
}

func rollupStatus(statuses []string) string {
	best := ""
	for _, s := range statuses {
		if rank(s) > rank(best) {
			best = s
		}
	}
	return best
}
