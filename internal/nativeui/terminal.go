package nativeui

import (
	"cmp"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/settings"
)

/**
 * [INPUT]: 依赖 mygo/plugins/terminal, mygo/ui, herdr, settings, gorex_style, brands 的 agentProvider/agentMark、markAgentReviewedForPane 聚焦取消 Review
 * [OUTPUT]: 对外提供 terminalCanvas（浅色窗口铺 paneGround 灰底，顶行卡片贴齐侧栏搜索栏）, paneCard（纸色/边/阴影来自 paneCardFaceOf，选中态使用中性细边）, paneCardHeader, paneStackInfo, paneLogoView, syncTerminals, closeAllTerminals, paneHeaderVisuals；画布内另渲染可拖拽的 split 分隔条（renderSplitDividers → splitGrowTarget/splitResizeAmount → resizePane），把拖拽解析成 Herdr pane.resize；终端聚焦时自动清除对应 Agent 的 Review 状态
 * [POS]: nativeui 的终端画布与 Gorex 窗格卡片主渲染器；可见 Pane 的 Herdr attach 与 OSC 回调通过 applyOnWindow + terminal identity 防迟到事件（隐藏不会删除状态记录），布局权威始终在 Herdr
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// terminalOptionsFromSettings maps persisted presentation preferences onto the
// official MyGo terminal options. It never carries Herdr terminal identity or
// runtime state; Herdr owns the PTY, scrollback semantics and process.
func terminalOptionsFromSettings(value settings.TerminalSettings) terminal.Options {
	cursor := terminal.CursorBlock
	switch value.EffectiveCursorStyle() {
	case "bar":
		cursor = terminal.CursorBar
	case "underline":
		cursor = terminal.CursorUnderline
	}
	copyOnSelect := terminal.CopyOnSelectNone
	if value.CopyOnSelect {
		copyOnSelect = terminal.CopyOnSelectClipboard
	}
	clipboardRead := terminal.ClipboardAsk
	switch value.EffectiveClipboardRead() {
	case "allow":
		clipboardRead = terminal.ClipboardAllow
	case "deny":
		clipboardRead = terminal.ClipboardDeny
	}
	rightClick := terminal.RightClickContextMenu
	switch value.EffectiveRightClickAction() {
	case "copy_or_paste":
		rightClick = terminal.RightClickCopyOrPaste
	case "paste":
		rightClick = terminal.RightClickPaste
	}
	mult := float32(value.EffectiveScrollMultiplier())
	return terminal.Options{
		Font: terminal.Font{
			Family:     fontStack(value.FontFamily),
			Size:       float32(value.FontSize),
			LineHeight: float32(value.LineHeight),
		},
		Cursor:  cursor,
		NoBlink: !value.EffectiveCursorBlink(),
		ScrollMultiplier: terminal.ScrollMultiplier{
			Precision: mult,
			Discrete:  3 * mult,
		},
		Scrollback:    value.Scrollback,
		OptionAsAlt:   value.OptionAsAlt,
		CopyOnSelect:  copyOnSelect,
		RightClick:    rightClick,
		ClipboardRead: clipboardRead,
		PaddingColor:  terminal.PaddingExtend,
		Transparent:   value.Transparent,
	}
}

// LocalDragSelect is a per-pane decision, not a setting:
//   - Under herdr-core (`hc attach`), the stream is a plain native terminal
//     stream — mouse tracking reflects the inner program directly, so keeping
//     LocalDragSelect false lets shells drag-select & right-click normally
//     while full-screen TUIs (vim, nvim, tmux, htop, pi) receive clicks/drags
//     natively and Shift+drag stays local, matching Ghostty / macOS Terminal.
//   - Under Herdr TUI (`herdr terminal attach`), the daemon force-enables
//     mouse tracking on every pane; scrollback-backed panes (shells, agy,
//     claude, codex) therefore keep LocalDragSelect true while true
//     alt-screen Agent TUIs (pi, omp) keep full reporting.
func localDragSelectFor(geometry paneGeometry, isCore bool) bool {
	if isCore {
		return false
	}
	if isInteractiveMouseAgent(geometry.pane.Agent) {
		return geometry.pane.Scroll != nil && geometry.pane.Scroll.MaxOffsetFromBottom > 0
	}
	return true
}

// macTerminalLineEditSeq translates standard macOS native-terminal Cmd+key
// line-editing shortcuts into readline/zle control sequences. Cmd+K stays
// owned by Solco's global Search shortcut.
func macTerminalLineEditSeq(mods ui.Modifiers, key ui.Key) []byte {
	if mods != ui.Super {
		return nil
	}
	switch key {
	case ui.KeyLeft:
		return []byte{0x01} // Ctrl+A: beginning of line
	case ui.KeyRight:
		return []byte{0x05} // Ctrl+E: end of line
	case ui.KeyBackspace:
		return []byte{0x15} // Ctrl+U: delete to beginning of line
	case ui.KeyDelete:
		return []byte{0x0b} // Ctrl+K: delete to end of line
	default:
		return nil
	}
}

// zoomTerminalFontSize computes the next persisted terminal font size from a
// MyGo zoom event, clamped to [9, 28] with 13 as the reset baseline.
func zoomTerminalFontSize(current float64, z terminal.Zoom) float64 {
	const (
		minFontSize     = 9.0
		maxFontSize     = 28.0
		defaultFontSize = 13.0
	)
	if z.Reset {
		return defaultFontSize
	}
	next := current + float64(z.Steps)
	if next < minFontSize {
		return minFontSize
	}
	if next > maxFontSize {
		return maxFontSize
	}
	return next
}

// parseTerminalFileLink resolves a Cmd+clicked terminal file path (with
// optional :line or :line:col suffix) against cwd. URLs with schemes return
// ok=false so MyGo opens them via the system URL handler.
func parseTerminalFileLink(link, cwd string) (absPath string, line, col int, ok bool) {
	link = strings.TrimSpace(link)
	if link == "" || strings.Contains(link, "://") || strings.HasPrefix(link, "mailto:") {
		return "", 0, 0, false
	}
	rawPath := link
	// Peel optional trailing :line or :line:col (only when numeric).
	if i := strings.LastIndexByte(rawPath, ':'); i > 0 {
		if n, err := strconv.Atoi(rawPath[i+1:]); err == nil && n > 0 {
			prefix := rawPath[:i]
			if j := strings.LastIndexByte(prefix, ':'); j > 0 {
				if n2, err2 := strconv.Atoi(prefix[j+1:]); err2 == nil && n2 > 0 {
					rawPath = prefix[:j]
					line, col = n2, n
				} else {
					rawPath = prefix
					line = n
				}
			} else {
				rawPath = prefix
				line = n
			}
		}
	}
	if strings.HasPrefix(rawPath, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			rawPath = filepath.Join(home, rawPath[2:])
		}
	} else if !filepath.IsAbs(rawPath) {
		if strings.TrimSpace(cwd) == "" {
			return "", 0, 0, false
		}
		rawPath = filepath.Join(cwd, rawPath)
	}
	clean := filepath.Clean(rawPath)
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
		return "", 0, 0, false
	}
	return clean, line, col, true
}

// syncLiveTerminalSettings pushes live-updatable terminal preferences (font,
// theme, copy-on-select) to every currently attached terminal surface without
// reattaching its PTY.
func (s *Shell) syncLiveTerminalSettings() {
	if len(s.terminals) == 0 && len(s.sidePanelTerminals) == 0 {
		return
	}
	opts := terminalOptionsFromSettings(s.settings.Terminal)
	applyGorexTerminalTheme(&opts, s.settings.General.Appearance, s.settings.Terminal.ThemeName)
	isCore := herdr.ParseRef(s.activeInstance).Core
	wantMenu := s.settings.Terminal.EffectiveRightClickAction() == "menu"
	apply := func(surfaces map[string]*terminalSurface) {
		for _, surface := range surfaces {
			if surface == nil || surface.term == nil {
				continue
			}
			surface.term.SetFont(opts.Font)
			surface.term.SetCopyOnSelect(opts.CopyOnSelect)
			surface.term.SetScrollMultiplier(opts.ScrollMultiplier)
			surface.term.SetRightClick(opts.RightClick)
			surface.term.SetNoContextMenu(wantMenu && (surface.dragSelect || isCore))
			surface.term.SetTheme(opts.Theme, opts.DarkTheme)
		}
	}
	apply(s.terminals)
	apply(s.sidePanelTerminals)
}

// fontStack keeps one user-chosen family first and proven monospace
// fallbacks behind it. The Nerd Font families only serve glyphs the
// earlier fonts lack — the Private Use Area icons CLIs like eza and lsd
// print, which the system cascade never resolves — and are skipped when
// not installed.
func fontStack(family string) string {
	return family + ", Menlo, Cascadia Mono, JetBrainsMono Nerd Font Mono, SauceCodePro Nerd Font Mono, Hack Nerd Font Mono, Symbols Nerd Font, monospace"
}

type terminalSurface struct {
	key     string
	paneID  string
	label   string
	term    *terminal.Terminal
	area    herdr.LayoutRect
	rect    herdr.LayoutRect
	focused bool
	// dragSelect mirrors the LocalDragSelect option the surface's terminal
	// was created with; syncTerminals reattaches when the classification
	// flips (fresh Agent panes gain their scroll metrics after first
	// output). The view reads the option per pointer event, but the
	// Terminal's opts are fixed at New.
	dragSelect bool
	// cwd, agent and agentStatus feed the gorex pane card header; all are
	// presentation snapshots from the last projection. agent is Herdr's
	// own classification of the pane's Agent TUI (pi and friends): it
	// routes the wheel, not just the label.
	cwd         string
	agent       string
	agentStatus string
	// scrollOffset mirrors the Herdr viewport offset this window last asked
	// for (pane.scroll is absolute); scrollMax is the runtime's clamp.
	// reconcileSurfaceScroll keeps both honest from projections, and
	// routeAttachMouse steps the offset per reported wheel event.
	scrollOffset uint64
	scrollMax    uint64
	// conn is the app-owned pty Conn of this attachment (nil on the plugin's
	// own spawn); takenOver is set on the window lane once the attach
	// process exited because a phone controller replaced it (Host takeover,
	// 2026-11-07): the card then offers "Take Back" instead of a dead
	// "[Disconnected]" view.
	conn      *attachConn
	takenOver bool
	// heldElsewhere: the card's attach was refused because another client (the phone's takeover) already held the
	// terminal; the banner says so instead of claiming a takeover it did not see.
	heldElsewhere bool
	// disconnected is set when an attach exits unexpectedly without a takeover.
	disconnected bool
}

type paneGeometry struct {
	pane    herdr.Pane
	area    herdr.LayoutRect
	rect    herdr.LayoutRect
	focused bool
}

// terminalCanvas lays the visible Panes out over the workspace canvas as
// gorex cards. The geometry is computed in DIPs from the canvas bounds —
// percent frames cannot carry the gutter reliably, and the daemon's pane
// rects are contiguous cells. 顶行卡片贴齐 Header 下沿；其余边沿保留一格 gorexGap。
// The card itself must NOT carry a Margin: a filled child
// overflows its box by the margin (mygo fills the parent's content box
// and shifts, it does not shrink), which painted every card through the
// right/bottom gutter and glued adjacent cards together (2026-10-07
// spacing report, pixel-measured).
func (s *Shell) terminalCanvas(c *ui.Context) {
	k := gorexColorsOf(c.Theme().Dark)
	canvas := ui.Box(c).Grow(1).MinWidth(0).MinHeight(0)
	if ground, ok := paneGround(c.Theme().Dark); ok {
		canvas.Background(ground)
	}
	bounds := canvas.Bounds()
	s.terminalCanvasBounds = bounds
	surfaces := s.visibleSurfaces()
	// Absolute children position relative to the canvas, while Bounds()
	// reports window coordinates: only the size carries over.
	inner := gorexInsetRect(ui.Rect{W: bounds.W, H: bounds.H}, gorexCardsPad)
	// 顶行卡片贴齐 Header 下沿；只移除画布上沿的半格 gutter。
	inner.Y = 0
	inner.H += gorexCardsPad
	if inner.W <= 0 || inner.H <= 0 {
		return
	}
	canvas.Children(func() {
		showHeader := s.tabsInTitleBar() || len(surfaces) > 1
		for _, pf := range paneFrames(surfaces, bounds.W) {
			surface, left, top, width, height := pf.surface, pf.left, pf.top, pf.width, pf.height
			topInset := float32(gorexFrameInset)
			if top == 0 {
				topInset = 0
			}
			w := inner.W*width/100 - 2*gorexFrameInset
			h := inner.H*height/100 - topInset - gorexFrameInset
			if w <= 0 || h <= 0 {
				continue
			}
			frame := ui.Box(c.Key(surface.key)).
				Transition(ui.ElementTransition{Position: true, Duration: motionHandOver}).
				Absolute().
				Left(inner.X + inner.W*left/100 + gorexFrameInset).
				Top(inner.Y + inner.H*top/100 + topInset).
				Width(w).
				Height(h)
			frame.Children(func() {
				s.paneCard(c, k, surface, showHeader)
			})
		}
		if layout, ok := layoutForTab(s.projection, s.selectedTabID); ok && !layout.Zoomed && len(surfaces) > 1 && len(layout.Splits) > 0 && !panesStacked(surfaces, bounds.W) {
			s.renderSplitDividers(c, inner, layout, true, "")
		}
	})
}

// gorexInsetRect shrinks r by d on every side (DIPs).
func gorexInsetRect(r ui.Rect, d float32) ui.Rect {
	return ui.Rect{X: r.X + d, Y: r.Y + d, W: r.W - 2*d, H: r.H - 2*d}
}

// renderSplitDividers draws the draggable handles between split panes.
// Herdr stays the layout authority: a drag never moves anything locally.
// Each gesture resolves into pane.resize RPCs that move exactly the grabbed
// divider, and the returned projection repaints the cards. The daemon
// semantics were probed against the live session (2026-10-12): pane.resize
// moves the target pane's nearest boundary in `direction` by `amount`, a
// ratio delta of the boundary's controlling split, clamped to [0.1, 0.9].
func (s *Shell) renderSplitDividers(c *ui.Context, inner ui.Rect, layout herdr.Layout, flushTop bool, keyPrefix string) {
	area := layout.Area
	if area.Width == 0 || area.Height == 0 || len(layout.Splits) == 0 {
		return
	}
	const grip = float32(10)
	type splitDivider struct {
		split         herdr.LayoutSplit
		x, y, w, h    float32
		vertical      bool
		dx, dy        float32
		held, clicked bool
	}
	dividers := make([]splitDivider, 0, len(layout.Splits))
	for _, split := range layout.Splits {
		if split.Rect.Width == 0 || split.Rect.Height == 0 {
			continue
		}
		var d splitDivider
		switch split.Direction {
		case "right":
			ratioX := (float32(split.Rect.X) + float32(split.Rect.Width)*float32(split.Ratio) - float32(area.X)) / float32(area.Width)
			topPct := float32(split.Rect.Y-area.Y) / float32(area.Height)
			hPct := float32(split.Rect.Height) / float32(area.Height)
			topInset := float32(gorexFrameInset)
			if flushTop && topPct == 0 {
				topInset = 0
			}
			d = splitDivider{split: split, vertical: true,
				x: inner.X + inner.W*ratioX - grip/2,
				y: inner.Y + inner.H*topPct + topInset,
				w: grip,
				h: inner.H*hPct - topInset - gorexFrameInset,
			}
		case "down":
			ratioY := (float32(split.Rect.Y) + float32(split.Rect.Height)*float32(split.Ratio) - float32(area.Y)) / float32(area.Height)
			leftPct := float32(split.Rect.X-area.X) / float32(area.Width)
			wPct := float32(split.Rect.Width) / float32(area.Width)
			d = splitDivider{split: split,
				x: inner.X + inner.W*leftPct + gorexFrameInset,
				y: inner.Y + inner.H*ratioY - grip/2,
				w: inner.W*wPct - 2*gorexFrameInset,
				h: grip,
			}
		default:
			continue
		}
		if d.w <= 0 || d.h <= 0 {
			continue
		}
		dividers = append(dividers, d)
	}
	if len(dividers) == 0 {
		return
	}

	// Build every handle and read its gesture state in one pass, then
	// process the drags afterwards: a sibling handle that is not under the
	// pointer must not zero an active drag's accumulator (two vertical
	// splits are enough to break per-divider resets).
	anyVerticalHeld, anyHorizontalHeld := false, false
	for i := range dividers {
		d := &dividers[i]
		handle := ui.Box(c.Key(keyPrefix + "split-div-" + d.split.ID)).
			Absolute().
			Left(d.x).
			Top(d.y).
			Width(d.w).
			Height(d.h).
			Label("Resize pane split")
		if d.vertical {
			handle = handle.Cursor(ui.CursorResizeEW)
		} else {
			handle = handle.Cursor(ui.CursorResizeNS)
		}
		d.dx, d.dy, d.held = handle.Dragged()
		d.clicked = handle.DoubleClicked()
		if d.held {
			if d.vertical {
				anyVerticalHeld = true
			} else {
				anyHorizontalHeld = true
			}
		}
		hovered := handle.Hovered()
		handle.Children(func() {
			line := ui.Box(c).Absolute()
			if d.vertical {
				line = line.Left((grip - 2) / 2).Width(2).
					Top(0).Bottom(0)
			} else {
				line = line.Top((grip - 2) / 2).Height(2).
					Left(0).Right(0)
			}
			line.Radius(1).PassThrough()
			if hovered || d.held {
				line.Background(c.Theme().Accent).Shadow(0, 0, 6, 0, c.Theme().Accent.Alpha(0.6))
			}
		})
	}

	// Double click brings the grabbed split back to an even 50/50.
	for i := range dividers {
		if dividers[i].clicked {
			s.resetSplitRatio(layout, dividers[i].split)
		}
	}

	// Fold this frame's drag deltas into the per-axis ratio accumulators.
	// Deltas keep accumulating while a previous pane.resize round trip is
	// still in flight (mutate drops concurrent mutations), so a fast drag
	// coalesces and catches up instead of losing the gesture.
	var dragged []*splitDivider
	for i := range dividers {
		d := &dividers[i]
		if !d.held {
			continue
		}
		amount := splitResizeAmount(d.split, area, inner.W, inner.H, d.dx, d.dy)
		if d.vertical {
			s.accumulatedResizeX = clampAbs(s.accumulatedResizeX+float32(amount), resizeDispatchCap)
		} else {
			s.accumulatedResizeY = clampAbs(s.accumulatedResizeY+float32(amount), resizeDispatchCap)
		}
		dragged = append(dragged, d)
	}
	if !anyVerticalHeld {
		s.accumulatedResizeX = 0
	}
	if !anyHorizontalHeld {
		s.accumulatedResizeY = 0
	}
	for _, d := range dragged {
		accumulated := s.accumulatedResizeY
		if d.vertical {
			accumulated = s.accumulatedResizeX
		}
		if math.Abs(float64(accumulated)) < float64(resizeGestureFloor) {
			continue
		}
		paneID, direction := splitGrowTarget(layout.Panes, d.split, accumulated)
		if paneID == "" {
			continue
		}
		if s.resizePane(paneID, direction, math.Abs(float64(accumulated))) {
			if d.vertical {
				s.accumulatedResizeX = 0
			} else {
				s.accumulatedResizeY = 0
			}
		}
	}
}

// splitResizeAmount converts one frame of canvas-pixel drag deltas into the
// pane.resize ratio delta for the grabbed split. Herdr's amount is a ratio
// of the split's own extent, so nested splits scale by their own rect, not
// the whole canvas: dragging the divider of a half-width sub-split moves
// twice as many ratio points per pixel as the root split's divider.
func splitResizeAmount(split herdr.LayoutSplit, area herdr.LayoutRect, innerW, innerH, dx, dy float32) float64 {
	switch split.Direction {
	case "right":
		if innerW <= 0 || split.Rect.Width == 0 {
			return 0
		}
		return float64(dx) * float64(area.Width) / (float64(innerW) * float64(split.Rect.Width))
	case "down":
		if innerH <= 0 || split.Rect.Height == 0 {
			return 0
		}
		return float64(dy) * float64(area.Height) / (float64(innerH) * float64(split.Rect.Height))
	}
	return 0
}

// splitGrowTarget resolves which pane and direction a divider gesture must
// target so Herdr moves exactly this divider. polarity > 0 means the
// divider moved right/down (the earlier side grows); < 0 means left/up.
// Growing the earlier side targets the pane whose far edge is the divider
// (resize right/down); growing the later side targets the pane whose near
// edge is the divider (resize left/up). Targeting the wrong side would
// move an outer boundary instead (probed 2026-10-12).
func splitGrowTarget(panes []herdr.LayoutPane, split herdr.LayoutSplit, polarity float32) (string, string) {
	horizontal := split.Direction == "right"
	switch split.Direction {
	case "right":
		cell := int(math.Round(float64(split.Rect.X) + float64(split.Rect.Width)*split.Ratio))
		if polarity >= 0 {
			return paneEndingAt(panes, split.Rect, cell, horizontal), "right"
		}
		return paneStartingAt(panes, split.Rect, cell, horizontal), "left"
	case "down":
		cell := int(math.Round(float64(split.Rect.Y) + float64(split.Rect.Height)*split.Ratio))
		if polarity >= 0 {
			return paneEndingAt(panes, split.Rect, cell, horizontal), "down"
		}
		return paneStartingAt(panes, split.Rect, cell, horizontal), "up"
	}
	return "", ""
}

// paneEndingAt returns the pane whose right (horizontal) or bottom edge
// sits at cell inside span, with a 1-cell tolerance for integer rounding;
// this is the pane whose boundary Herdr moves when a divider's earlier
// side grows. Prefer the widest match when rounding produces ties.
func paneEndingAt(panes []herdr.LayoutPane, span herdr.LayoutRect, cell int, horizontal bool) string {
	return paneAtEdge(panes, span, cell, horizontal, true)
}

// paneStartingAt returns the pane whose left (horizontal) or top edge sits
// at cell inside span: the pane Herdr moves when a divider's later side
// grows.
func paneStartingAt(panes []herdr.LayoutPane, span herdr.LayoutRect, cell int, horizontal bool) string {
	return paneAtEdge(panes, span, cell, horizontal, false)
}

func paneAtEdge(panes []herdr.LayoutPane, span herdr.LayoutRect, cell int, horizontal, ending bool) string {
	const cellSlack = 1
	bestID := ""
	bestExtent := -1
	for _, p := range panes {
		r := p.Rect
		if horizontal {
			if r.Y+r.Height <= span.Y || r.Y >= span.Y+span.Height {
				continue
			}
		} else if r.X+r.Width <= span.X || r.X >= span.X+span.Width {
			continue
		}
		var edge, extent int
		if horizontal {
			edge, extent = int(r.X), int(r.Width)
		} else {
			edge, extent = int(r.Y), int(r.Height)
		}
		if ending {
			edge += extent
		}
		if absInt(edge-cell) > cellSlack {
			continue
		}
		if extent > bestExtent {
			bestID, bestExtent = p.PaneID, extent
		}
	}
	return bestID
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func clampAbs(v, limit float32) float32 {
	if v > limit {
		return limit
	}
	if v < -limit {
		return -limit
	}
	return v
}

// resetSplitRatio brings the two panes adjacent to the grabbed split to equal
// size with one pane.resize: in a 2-pane split this is 50/50, and in a 3+ pane
// coaxial split it centers the boundary between its two immediate neighbours
// without squeezing outer panes.
func (s *Shell) resetSplitRatio(layout herdr.Layout, split herdr.LayoutSplit) {
	delta := 0.5 - split.Ratio
	firstID, _ := splitGrowTarget(layout.Panes, split, 1)
	secondID, _ := splitGrowTarget(layout.Panes, split, -1)
	if firstID != "" && secondID != "" {
		var firstPane, secondPane *herdr.LayoutPane
		for i := range layout.Panes {
			if layout.Panes[i].PaneID == firstID {
				firstPane = &layout.Panes[i]
			}
			if layout.Panes[i].PaneID == secondID {
				secondPane = &layout.Panes[i]
			}
		}
		if firstPane != nil && secondPane != nil {
			var total, firstExtent, secondExtent float64
			if split.Direction == "down" {
				total = float64(split.Rect.Height)
				firstExtent = float64(firstPane.Rect.Height)
				secondExtent = float64(secondPane.Rect.Height)
			} else {
				total = float64(split.Rect.Width)
				firstExtent = float64(firstPane.Rect.Width)
				secondExtent = float64(secondPane.Rect.Width)
			}
			if total > 0 {
				delta = (secondExtent - firstExtent) / (2 * total)
			}
		}
	}
	if math.Abs(delta) < 0.001 {
		return
	}
	polarity := float32(1)
	if delta < 0 {
		polarity = -1
	}
	paneID, direction := splitGrowTarget(layout.Panes, split, polarity)
	if paneID == "" {
		return
	}
	s.resizePane(paneID, direction, math.Abs(delta))
}

// resizePane submits one pane.resize against Herdr's authoritative layout.
// It reports whether the mutation was dispatched: while another mutation is
// in flight the drag keeps accumulating and retries on a later frame.
func (s *Shell) resizePane(paneID, direction string, amount float64) bool {
	if s.loading || s.activeInstance == "" || paneID == "" {
		return false
	}
	instance := s.activeInstance
	s.mutate(func() (herdr.Projection, error) {
		return s.runtime.ResizePane(instance, paneID, direction, amount)
	})
	return true
}

// dropGhostAnim is the 140ms ease-out duration for the pane drop-zone ghost
// preview; MyGo's host.Animate automatically honors system Reduce Motion.
const dropGhostAnim = 140 * time.Millisecond

// paneDropGhostRect returns the target overlay rectangle inside a pane card for
// each of the 5 drop zones (inset swap frame or 50% split half).
func paneDropGhostRect(action paneCardDropAction, cardW, cardH float32) (x, y, w, h float32) {
	return paneDropGhostRectFor(action, cardW, cardH, true)
}

func paneDropGhostRectFor(action paneCardDropAction, cardW, cardH float32, hasHeader bool) (x, y, w, h float32) {
	headerH := float32(0)
	if hasHeader {
		headerH = float32(gorexHeaderH)
	}
	bodyY := headerH + 6
	bodyW := max(0, cardW-12)
	bodyH := max(0, cardH-bodyY-6)
	switch action {
	case paneCardDropSplitLeft:
		return 6, bodyY, max(0, bodyW/2-3), bodyH
	case paneCardDropSplitRight:
		half := max(0, bodyW/2-3)
		return 6 + bodyW - half, bodyY, half, bodyH
	case paneCardDropSplitTop:
		return 6, bodyY, bodyW, max(0, bodyH/2-3)
	case paneCardDropSplitBottom:
		half := max(0, bodyH/2-3)
		return 6, bodyY + bodyH - half, bodyW, half
	default: // paneCardDropSwap
		return 8, headerH + 8, max(0, cardW-16), max(0, cardH-headerH-16)
	}
}

// paneCard draws one attached Herdr Pane as a card: a rounded, opaque
// surface with a hairline border — accent-tinted when the Pane is the
// selected one — the pane header over its terminal. The gutter lives in the
// frame (see terminalCanvas); the card fills its frame exactly.
func (s *Shell) paneCard(c *ui.Context, k *gorexColors, surface *terminalSurface, showHeader bool) {
	focused := surface.focused
	card := ui.Column(c).Fill().Radius(gorexCardR).Clip().MinWidth(0).MinHeight(0)
	// 纸色、边和阴影都由 paneCardFaceOf 提供。选中卡片只增加中性细边，阴影与同组一致。
	// The
	// Transparent-terminal preference swaps in a deliberately see-through
	// paper — the user's opt-in look.
	paneCardFaceOf(c.Theme().Dark, focused, s.settings.Terminal.Transparent).dress(card)
	if s.draggingPaneID == surface.paneID {
		card.Opacity(0.45)
	}
	var dropAction paneCardDropAction
	var dropLabel string
	bounds := card.Bounds()
	if dragged, over := ui.DragOver[treeNodeDrag](card); over && s.canDropOnPaneCard(dragged, surface.paneID, s.selectedTabID) {
		// Native drag ghost follows the pointer; preview action (swap vs 4-edge
		// split) with an animated ghost rectangle without resizing the live PTY.
		px, py, _ := card.PointerPosition()
		dropAction, dropLabel = resolvePaneCardDropAction(dragged, surface.paneID, s.selectedTabID, px, py, bounds.W, bounds.H)
	}
	if dragged, dropped := ui.Drop[treeNodeDrag](card); dropped && s.canDropOnPaneCard(dragged, surface.paneID, s.selectedTabID) {
		px, py, _ := card.PointerPosition()
		action, _ := resolvePaneCardDropAction(dragged, surface.paneID, s.selectedTabID, px, py, bounds.W, bounds.H)
		s.draggingPaneID = ""
		s.handlePaneCardDrop(dragged, surface.paneID, s.selectedTabID, action)
	}
	card.Transition(ui.ElementTransition{Colors: true, Duration: motionPanel})
	hovered := card.Hovered()
	card.Children(func() {
		if showHeader {
			s.paneCardHeader(c, k, surface, focused, hovered)
		}
		tuiOpen := surface.focused && !surface.takenOver && !surface.heldElsewhere && !surface.disconnected &&
			s.paneAgent(surface.paneID) != nil && s.tuiComposerOpenFor(surface.paneID)
		topPad := float32(0)
		if !showHeader {
			topPad = 6
		}
		body := ui.Column(c).Grow(1).MinHeight(0).Padding(topPad, 5, 6, 5)
		bodyBounds := body.Bounds()
		body.Children(func() {
			tuiNativeH := float32(0)
			if tuiOpen {
				tuiNativeH = s.tuiComposerMinHeight(surface, bodyBounds.H)
			}
			termSlot := ui.Box(c.Key("term-slot:" + surface.paneID)).Grow(1).FillWidth().MinHeight(0).Clip()
			slotH := termSlot.Bounds().H
			termSlot.Children(func() {
				// Real-terminal semantics (F144, routing in attach_mouse.go):
				// the view owns every pointer event — no overlay child. It
				// reports clicks, wheel and drags back through the conn;
				// Shift+drag selects locally (⌘C copies). Right click is a
				// program event; the pane menu lives on the card header, the
				// sidebar rows and the title-bar Actions menu.
				//
				// When the TUI rich composer is open, size terminal.View to
				// slotH + tuiNativeH inside the clipped slotH viewport: the
				// Agent TUI's own bottom composer renders in the clipped-out
				// bottom strip, while 100% of the Agent's main output (and
				// scrollback bottom) stays flush above our docked Composer.
				var view ui.Element
				if tuiOpen && slotH > 0 && tuiNativeH > 0 {
					s.tuiComposer.cachedTermH = slotH + tuiNativeH
					view = terminal.View(c, surface.term).Absolute().Left(0).Right(0).Top(0).Height(slotH + tuiNativeH)
				} else {
					if slotH > 0 {
						s.tuiComposer.cachedTermH = slotH
					}
					view = terminal.View(c, surface.term).Fill()
				}
				if s.settings.Terminal.EffectiveRightClickAction() == "menu" && (surface.dragSelect || herdr.ParseRef(s.activeInstance).Core) {
					view.ContextMenu(func(m *ui.Menu) {
						if surface.paneID != s.selectedPaneID {
							s.selectPane(surface.paneID)
						}
						s.terminalPaneMenu(c, m, surface)
					})
				}
				if surface.focused && !s.terminalFind.open && !s.tuiComposerBlocksTerminalFocus(surface.paneID) &&
					!s.sidePanel.termFocused && !s.sidePanel.focusTerminal {
					view.AutoFocus()
				}
				if view.Focused() {
					if surface.paneID != s.selectedPaneID {
						s.selectPane(surface.paneID)
					}
					if s.tuiComposer.focused {
						s.tuiComposer.focused = false
					}
					s.markAgentReviewedForPane(surface.paneID)
				}
				s.takenOverBanner(c, surface)
				if surface.scrollOffset > 0 && !surface.takenOver && !surface.disconnected {
					t := c.Theme()
					btn := tipped(c, ui.ButtonBase(c.Key("scroll-latest")).Absolute().Right(14).Bottom(12).
						Width(28).Height(28).Center().Radius(999).Background(t.Surface).
						Border(1, designTokens(t.Dark).BorderSubtle).FocusRing(false).TextColor(t.Text).Label("Jump to latest"), "Jump to latest")
					btn.Children(func() {
						ui.Icon(c, iconArrowDown).FontSize(14)
					})
					if btn.Clicked() {
						surface.scrollOffset = 0
						s.dispatchPaneScroll(surface.paneID, 0)
					}
				}
			})
			if tuiOpen {
				composerH := s.renderTUIComposerDocked(c, surface, tuiNativeH)
				if composerH <= 0 {
					composerH = s.tuiComposer.reportedHeight
				}
				if composerH <= 0 {
					composerH = 68
				}
				s.renderNativeChatComposerPopovers(c, s.chatBridgeState(), true, composerH+4)
			}
		})
		// Persistent animated drop-zone ghost overlay (140ms ease-out via
		// host.Animate; automatically snaps when Reduce Motion is enabled).
		ghostHost := ui.Box(c.Key("drop-ghost:" + surface.paneID)).Absolute().Fill().PassThrough()
		targetAlpha := float32(0)
		tx, ty, tw, th := paneDropGhostRectFor(paneCardDropSwap, bounds.W, bounds.H, showHeader)
		if dropAction != paneCardDropNone {
			targetAlpha = 1
			tx, ty, tw, th = paneDropGhostRectFor(dropAction, bounds.W, bounds.H, showHeader)
		}
		gx := ghostHost.Animate("x", tx, dropGhostAnim)
		gy := ghostHost.Animate("y", ty, dropGhostAnim)
		gw := ghostHost.Animate("w", tw, dropGhostAnim)
		gh := ghostHost.Animate("h", th, dropGhostAnim)
		alpha := ghostHost.Animate("a", targetAlpha, dropGhostAnim)
		if alpha > 0.02 && gw > 2 && gh > 2 {
			t := c.Theme()
			ghostHost.Children(func() {
				ui.Box(c.Key("drop-ghost-rect")).Absolute().Left(gx).Top(gy).Width(gw).Height(gh).
					Radius(8).Background(t.Accent.Alpha(0.14*alpha)).
					Border(1.5, t.Accent.Alpha(0.72*alpha)).
					Center().PassThrough().Children(func() {
					if dropLabel != "" {
						ui.Row(c.Key("card-drop-target")).Padding(5, 11).Radius(999).
							Background(t.Surface.Alpha(0.95*alpha)).
							Border(1, t.Accent.Alpha(0.55*alpha)).
							PassThrough().Children(func() {
							ui.Text(c, dropLabel).FontSize(Typography().BodySmall).FontWeight(WeightSemibold).
								TextColor(t.Accent.Alpha(alpha)).SingleLine().PassThrough()
						})
					}
				})
			})
		}
	})
}

// paneCardHeader is a gorex pane header: the terminal glyph, the Pane's
// label and working directory, its Agent's status badge, and — focused or
// hovered — the pane action buttons. The buttons call the same shared
// actions as the pane menu (splitPaneAction and friends), never a second
// implementation.
// paneHeaderVisuals resolves the visual mark, primary title, and subtitle/detail
// for one attached terminal surface. If the pane runs an Agent, it prioritizes
// the Agent's brand icon and the shared agent title (agentCardTitleForPane:
// session title first, generated names never); if it runs a recognizable dev
// tool/server, it uses the program's brand and friendly name; otherwise it
// defaults to the terminal glyph, pane label, and shortened directory.
func (s *Shell) paneHeaderVisuals(surface *terminalSurface, dark bool) (visualMark, string, string) {
	if a := s.paneAgent(surface.paneID); a != nil {
		mark, _ := s.agentMarkForPane(surface.paneID, dark)
		title, titled := s.agentCardTitleForPane(surface.paneID)
		if !titled {
			title = a.Name
			if title == "" || agent.IsGeneratedAgentName(title, a.Kind) {
				provider := agentProvider(a)
				if provider != "" {
					title = provider.DisplayName()
				} else {
					title = "Agent"
				}
			}
		}
		detail := shortDir(surface.cwd)
		return mark, title, detail
	}

	if act, ok := s.serviceIndex.Panes[surface.paneID]; ok && act.Proc != "" && !isShell(act.Proc) {
		if mark, ok := s.procMarkForPaneWithTheme(surface.paneID, dark); ok {
			title := procFriendlyName(act.Proc)
			detail := shortDir(surface.cwd)
			return mark, title, detail
		}
	}

	title := surface.label
	if title == "" || isKnownAgentProviderLabel(title) {
		if suffix := dirSuffixForCWD(surface.cwd); suffix != "" && isKnownAgentProviderLabel(title) {
			title = suffix
		} else {
			title = "Terminal"
		}
	}
	detail := shortDir(surface.cwd)
	// Shell labels are already "host:cwd" — repeating the same path in the
	// dim slot only doubles the truncation (F168).
	if detail != "" && titleSpellsOutDir(title, surface.cwd) {
		detail = ""
	}
	return visualMark{svg: iconTerminal}, title, detail
}

// titleSpellsOutDir reports whether a pane label already carries its working
// directory: in full, from ~, or by the tail shortDir keeps. Matching only
// shortDir's own output (F168) missed every deep path — its leading "…"
// never appears in the label that spells the path out.
func titleSpellsOutDir(title, cwd string) bool {
	if cwd == "" {
		return false
	}
	for _, form := range []string{cwd, tildePath(cwd), shortDir(cwd), strings.TrimPrefix(shortDir(cwd), "…")} {
		if form != "" && strings.Contains(title, form) {
			return true
		}
	}
	return false
}

// paneStackInfo reports whether surface's pane belongs to a multi-pane split
// tab currently maximized (zoomed), along with total pane count in that tab.
func (s *Shell) paneStackInfo(paneID string) (bool, int) {
	pane := paneByID(s.projection, paneID)
	if pane == nil {
		return false, 1
	}
	layout, ok := layoutForTab(s.projection, pane.TabID)
	if !ok || len(layout.Panes) <= 1 {
		return false, 1
	}
	return layout.Zoomed, len(layout.Panes)
}

// paneZoomStackInfo resolves the ordered sibling panes of a zoomed multi-pane
// tab along with the 1-based index of paneID. In the right panel only
// non-Agent panes are included so the pill never offers hidden Agent panes.
func (s *Shell) paneZoomStackInfo(paneID string, sidePanel bool) (bool, int, []herdr.Pane) {
	pane := paneByID(s.projection, paneID)
	if pane == nil {
		return false, 0, nil
	}
	layout, ok := layoutForTab(s.projection, pane.TabID)
	if !ok || !layout.Zoomed || len(layout.Panes) <= 1 {
		return false, 0, nil
	}
	all := panesForTab(s.projection, pane.TabID)
	sortPanesByLayout(s.projection, pane.TabID, all)
	panes := all
	if sidePanel {
		panes = make([]herdr.Pane, 0, len(all))
		for _, p := range all {
			if s.isNonAgentPane(p) {
				panes = append(panes, p)
			}
		}
	}
	if len(panes) <= 1 {
		return false, 0, nil
	}
	currentIdx := 1
	for i, p := range panes {
		if p.ID == paneID {
			currentIdx = i + 1
			break
		}
	}
	return true, currentIdx, panes
}

func (s *Shell) paneZoomMenuTitle(pane herdr.Pane, index int) string {
	if a := s.paneAgent(pane.ID); a != nil {
		if title, ok := s.agentCardTitleForPane(pane.ID); ok && title != "" {
			return fmt.Sprintf("%d. %s", index, title)
		}
	}
	if runName, _, _ := s.paneRunningLabel(pane); runName != "" {
		return fmt.Sprintf("%d. %s", index, withDirSuffix(pane.CWD, runName))
	}
	label := strings.TrimSpace(pane.Label)
	if isDefaultPaneLabel(pane) || isKnownAgentProviderLabel(label) {
		if suffix := dirSuffixForCWD(pane.CWD); suffix != "" {
			label = suffix
		} else {
			label = "Terminal"
		}
	}
	return fmt.Sprintf("%d. %s", index, label)
}

// paneZoomStackPill renders an interactive stacked-panes pill ([layers 1/3])
// in the pane header when a multi-pane tab is zoomed. Clicking opens a compact
// menu to switch directly to any hidden sibling pane or restore the split.
func (s *Shell) paneZoomStackPill(c *ui.Context, surface *terminalSurface, sidePanel bool) {
	if surface == nil {
		return
	}
	s.paneZoomStackPillByID(c, surface.paneID, sidePanel)
}

func (s *Shell) paneZoomStackPillByID(c *ui.Context, paneID string, sidePanel bool) {
	zoomed, currentIdx, panes := s.paneZoomStackInfo(paneID, sidePanel)
	if !zoomed {
		return
	}
	t := c.Theme()
	countText := fmt.Sprintf("%d/%d", currentIdx, len(panes))
	tooltip := fmt.Sprintf("Zoomed pane %d of %d · Click to switch panes or restore split", currentIdx, len(panes))
	keyPrefix := "zoom-pill:"
	if sidePanel {
		keyPrefix = "sp-zoom-pill:"
	}
	pill := ui.ButtonBase(c.Key(keyPrefix+paneID)).
		Height(20).Radius(999).Padding(0, 7).Gap(4).
		AlignItems(ui.Center).Shrink(0).FocusRing(false).
		Cursor(ui.CursorPointer).
		Label(fmt.Sprintf("Zoomed pane %d of %d", currentIdx, len(panes))).
		Transition(ui.ElementTransition{Colors: true, Duration: motionRow})
	baseAlpha := float32(0.13)
	if t.Dark {
		baseAlpha = 0.18
	}
	switch {
	case pill.Pressed():
		pill.Background(t.Accent.Alpha(baseAlpha+0.12)).Border(1, t.Accent.Alpha(0.60))
	case pill.Hovered():
		pill.Background(t.Accent.Alpha(baseAlpha+0.08)).Border(1, t.Accent.Alpha(0.50))
	default:
		pill.Background(t.Accent.Alpha(baseAlpha)).Border(1, t.Accent.Alpha(0.32))
	}
	pill.Children(func() {
		ui.Icon(c, iconCopy).Size(11, 11).TextColor(t.Accent).Shrink(0).PassThrough()
		ui.Text(c, countText).FontSize(Typography().Caption).FontWeight(WeightSemibold).
			TextColor(t.Accent).SingleLine().Shrink(0).PassThrough()
	})
	tipped(c, pill, tooltip)
	pill.Menu(func(m *ui.Menu) {
		for i, p := range panes {
			p := p
			title := s.paneZoomMenuTitle(p, i+1)
			if m.Item(title).Checked(p.ID == paneID).Chosen() && p.ID != paneID {
				if sidePanel {
					s.selectSidePanelPane(p.ID)
				} else {
					s.selectPane(p.ID)
				}
			}
		}
		m.Separator()
		if m.Item("Restore Split (Unzoom)").Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter).Chosen() {
			if sidePanel {
				s.selectSidePanelPane(paneID)
			} else {
				if paneID != s.selectedPaneID {
					s.selectPane(paneID)
				}
				if s.surface.current() == WorkspaceSurfaceChat {
					s.showViewTerminal()
				}
			}
			s.zoomPaneAction(paneID)
		}
	})
}

// paneLogoView renders the pane card's clean 15×15 visual identity mark.
// Zoomed multi-pane state is presented by the interactive paneZoomStackPill.
func (s *Shell) paneLogoView(c *ui.Context, k *gorexColors, surface *terminalSurface, mark visualMark, isStacked bool, stackCount int) {
	ui.Box(c).Size(15, 15).Shrink(0).Children(func() {
		markView(c, mark, 14.5, k.text)
	})
}

// paneCardCaption is what a card's header says about its Pane:
// paneHeaderVisuals, less the directory when the card stands alone. The title
// bar's second row already shows the selected Pane's directory (2026-10-14
// duplicate audit), so a lone card — which is that Pane — repeats it only
// when siblings need telling apart from each other.
func (s *Shell) paneCardCaption(surface *terminalSurface, dark bool) (visualMark, string, string) {
	mark, title, detail := s.paneHeaderVisuals(surface, dark)
	if len(s.terminals) == 1 {
		detail = ""
	}
	return mark, title, detail
}

func (s *Shell) paneCardHeader(c *ui.Context, k *gorexColors, surface *terminalSurface, focused, hovered bool) {
	dark := c.Theme().Dark
	mark, title, detail := s.paneCardCaption(surface, dark)
	isStacked, stackCount := s.paneStackInfo(surface.paneID)
	h := ui.Row(c).Height(gorexHeaderH).Padding(0, gorexGap, 0, 12).Gap(7).AlignItems(ui.Center).MinWidth(0)
	// The pane menu lives here since the F144 real-terminal round: the
	// terminal surface's right click is a program event now, so the card
	// header is the pointer-owned pane-menu affordance (with the sidebar
	// rows and the title-bar Actions menu; one paneOverflowItems builder).
	h.ContextMenu(func(m *ui.Menu) {
		if surface.paneID != s.selectedPaneID {
			s.selectPane(surface.paneID)
		}
		s.terminalPaneMenu(c, m, surface)
	})
	if h.DoubleClicked() {
		s.selectPane(surface.paneID)
		s.zoomPaneAction(surface.paneID)
	} else if h.Clicked() {
		s.selectPane(surface.paneID)
	}
	h.Children(func() {
		s.paneLogoView(c, k, surface, mark, isStacked, stackCount)
		caption := ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).ClipX()
		if caption.DoubleClicked() {
			s.selectPane(surface.paneID)
			s.zoomPaneAction(surface.paneID)
		} else if caption.Clicked() {
			s.selectPane(surface.paneID)
		}
		if s.canDragPaneCard(surface.paneID) {
			tipped(c, caption.Drag(treeNodeDrag{
				Instance: s.activeInstance,
				Kind:     "pane",
				ParentID: s.selectedTabID,
				ID:       surface.paneID,
			}).Cursor(ui.CursorGrab), "Drag to move or swap pane")
			if caption.Dragging() {
				s.draggingPaneID = surface.paneID
				caption.Cursor(ui.CursorGrabbing)
			} else if s.draggingPaneID == surface.paneID {
				s.draggingPaneID = ""
			}
		}
		caption.Children(func() {
			ui.Text(c, title).FontSize(Typography().Body).FontWeight(WeightSemibold).TextColor(k.text).
				SingleLine().Ellipsis("…").Shrink(0).MaxWidthPercent(80)
			// The Agent's state follows the title (2026-11-08), the same
			// indicator the sidebar rows use.
			if s.paneHeaderShowsStatus(surface) {
				statusIndicator(c, agent.ParseOperationalState(surface.agentStatus))
			}
			if detail != "" {
				ui.Text(c, detail).FontSize(Typography().BodySmall).TextColor(k.textMuted).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			}
		})
		s.paneZoomStackPill(c, surface, false)
		show := focused || hovered
		ui.Row(c).Gap(1).AlignItems(ui.Center).Shrink(0).Children(func() {
			// Unified right-edge action cluster (matching chatSurfaceHeader):
			// TUI-only buttons (Run, TUI Rich Composer toggle) sit to the LEFT
			// of the shared [detailReturn] [surfaceToggle] [⋯] [×] tail so
			// toggling Terminal⇄Chat keeps surfaceToggle & ⋯ at the exact same
			// horizontal pixel coordinate under the cursor.
			if show {
				s.paneRunCommandControl(c, k, surface)
			}
			s.renderTUIComposerHeaderButton(c, k, surface, show)
			if show {
				if surface.paneID == s.selectedPaneID {
					s.detailReturnButton(c, k, gorexPaneBtn, gorexPaneGlyph)
				}
				if s.paneAgent(surface.paneID) != nil {
					s.surfaceToggle(c, k, WorkspaceSurfaceTerminal, surface.paneID)
				}
			}
			more := gorexIconButton(c, k, iconActions, "Pane menu", "Pane menu", false, gorexPaneBtn, gorexPaneGlyph)
			if !show {
				more.Opacity(0.5)
			}
			if more.Clicked() && surface.paneID != s.selectedPaneID {
				s.selectPane(surface.paneID)
			}
			more.Menu(func(m *ui.Menu) {
				if surface.paneID != s.selectedPaneID {
					s.selectPane(surface.paneID)
				}
				s.terminalPaneMenu(c, m, surface)
			})
		})
	})
}

// paneHeaderShowsStatus is U12 (2026-11-08, T3 review round 2): a Pane's
// header carries its Agent's state only when something else would not
// already say it. A lone card in the default layout is the whole Tab, and the
// Tab bar's chip (the rolled-up state of the Tab) is that same state; split
// cards need telling apart, and with Tabs listed in the sidebar there is no
// chip above the Terminal, so the card keeps its own. A Pane without an Agent
// has no state at all.
func (s *Shell) paneHeaderShowsStatus(surface *terminalSurface) bool {
	if surface.agentStatus == "" {
		return false
	}
	return len(s.terminals) > 1 || !s.settings.General.TabsInTitleBar()
}

func (s *Shell) syncTerminals(projection herdr.Projection) error {
	started := time.Now()
	spawned, closed := 0, 0
	desired := visiblePaneGeometry(projection, s.selectedTabID, s.selectedPaneID)
	for key, surface := range s.terminals {
		if _, ok := desired[key]; !ok {
			slog.Debug("detach native terminal", "instance", s.activeInstance, "pane_id", surface.paneID, "terminal_id", key)
			// Visibility detach is not a Herdr Pane deletion and must not
			// erase OSC records (done/error survive a shell prompt too).
			_ = surface.term.Close()
			delete(s.terminals, key)
			closed++
		}
	}
	isCore := herdr.ParseRef(s.activeInstance).Core
	for key, geometry := range desired {
		if surface := s.terminals[key]; surface != nil {
			if want := localDragSelectFor(geometry, isCore); want != surface.dragSelect {
				// The classification flipped (fresh Agent pane gained its
				// scroll metrics, or its scrollback emptied): the option is
				// fixed at New, so reattach once rather than behaving
				// wrongly until the next natural reattach.
				_ = surface.term.Close()
				delete(s.terminals, key)
			} else {
				surface.area = geometry.area
				surface.rect = geometry.rect
				surface.focused = geometry.focused
				surface.label = geometry.pane.Label
				surface.cwd = geometry.pane.CWD
				surface.agent = geometry.pane.Agent
				surface.agentStatus = geometry.pane.AgentStatus
				s.reconcileSurfaceScroll(surface, geometry.pane)
				continue
			}
		}
		if s.win == nil {
			// Headless (tests): there is no surface to host an attachment,
			// and spawning a real `herdr terminal attach` child from a unit
			// test would leak processes into the developer's runtime.
			continue
		}
		surface, err := s.attachTerminalSurface(key, geometry, isCore, s.terminals)
		if err != nil {
			return err
		}
		s.terminals[key] = surface
		spawned++
	}
	s.prunePaneScrolls(desired)
	s.pruneAgentMouse(desired)
	// Attachment churn is the switching-lag suspect; one bounded line per
	// churn sync (timings per attach come from attachFrameTiming).
	if spawned > 0 || closed > 0 {
		slog.Info("native terminals synced", "instance", s.activeInstance, "spawned", spawned, "closed", closed, "duration_ms", time.Since(started).Milliseconds())
	}
	s.syncSidePanelTerminals(projection)
	return nil
}

// attachTerminalSurface creates one MyGo terminal attachment wired to Herdr's
// PTY attach command, mouse routing, OSC 7501 status, link opening, zoom and
// takeover callbacks. Both the center canvas (s.terminals) and the right-panel
// Terminal view (s.sidePanelTerminals) share this exact attachment path.
func (s *Shell) attachTerminalSurface(key string, geometry paneGeometry, isCore bool, owner map[string]*terminalSurface) (*terminalSurface, error) {
	command, err := s.runtime.TerminalAttachCommand(s.activeInstance, geometry.pane.TerminalID)
	if s.takeBack[key] { // the user's explicit "Take Back": the only attach that takes over
		delete(s.takeBack, key)
		command, err = s.runtime.TerminalTakeoverCommand(s.activeInstance, geometry.pane.TerminalID)
	}
	if err != nil {
		return nil, err
	}
	slog.Info("attach native terminal", "instance", s.activeInstance, "pane_id", geometry.pane.ID, "terminal_id", geometry.pane.TerminalID)
	options := terminalOptionsFromSettings(s.settings.Terminal)
	options.LocalDragSelect = localDragSelectFor(geometry, isCore)
	options.NoContextMenu = s.settings.Terminal.EffectiveRightClickAction() == "menu" && (options.LocalDragSelect || isCore)
	applyGorexTerminalTheme(&options, s.settings.General.Appearance, s.settings.Terminal.ThemeName)
	var conn *attachConn
	if c, err := newAttachConn(command, s.activeInstance, geometry.pane.ID, geometry.pane.TerminalID); err == nil {
		conn = c
		options.Conn = conn
		options.Command = nil
	} else {
		slog.Warn("native attach pty unavailable; unfiltered attach", "error", err)
		options.Command = command
	}
	surface := &terminalSurface{
		key:         key,
		paneID:      geometry.pane.ID,
		label:       geometry.pane.Label,
		area:        geometry.area,
		rect:        geometry.rect,
		focused:     geometry.focused,
		cwd:         geometry.pane.CWD,
		agent:       geometry.pane.Agent,
		agentStatus: geometry.pane.AgentStatus,
		dragSelect:  options.LocalDragSelect,
		conn:        conn,
	}
	instance := s.activeInstance
	options.OnProgramStatus = func(body []byte) {
		s.applyOnWindow(func() {
			if s.activeInstance == instance && owner[key] == surface {
				s.applyProgramStatus(surface.paneID, body)
			}
		})
	}
	options.OnProgramStatusControl = func(control terminal.ProgramStatusControl) {
		s.applyOnWindow(func() {
			if s.activeInstance == instance && owner[key] == surface {
				s.applyProgramStatusControl(surface.paneID, control)
			}
		})
	}
	options.OnExit = func(int) {
		var takenOver, heldElsewhere bool
		if conn != nil {
			for i := 0; i < 20 && !conn.takenOver.Load(); i++ {
				time.Sleep(25 * time.Millisecond)
			}
			takenOver = conn.takenOver.Load()
			heldElsewhere = conn.heldElsewhere.Load()
		}
		s.applyOnWindow(func() {
			if s.activeInstance != instance || owner[key] != surface {
				return
			}
			if takenOver {
				surface.takenOver = true
				surface.heldElsewhere = heldElsewhere
				return
			}
			surface.disconnected = true
		})
	}
	if conn != nil && !isCore {
		conn.onMouse = func(seq string) {
			s.applyOnWindow(func() { s.routeAttachMouse(surface, seq) })
		}
	}
	options.OnKey = func(mods ui.Modifiers, k ui.Key) bool {
		if seq := macTerminalLineEditSeq(mods, k); len(seq) > 0 && surface.term != nil {
			surface.term.Send(seq)
			return true
		}
		return false
	}
	options.OpenLink = func(link string) bool {
		absPath, line, col, ok := parseTerminalFileLink(link, surface.cwd)
		if !ok {
			return false
		}
		if line > 0 {
			s.openFileAt(absPath, line-1, max(0, col-1), 0)
		} else {
			s.openFileDetail(absPath)
		}
		return true
	}
	options.OnZoom = func(z terminal.Zoom) bool {
		next := zoomTerminalFontSize(s.settings.Terminal.FontSize, z)
		if next == s.settings.Terminal.FontSize {
			return true
		}
		s.applySettings(func(v *settings.Settings) error {
			v.Terminal.FontSize = next
			return nil
		})
		return true
	}
	options.OnCopy = func(text string, by terminal.CopySource) {
		if text != "" && by != terminal.CopyProgram {
			s.pendingToast = "Copied to clipboard"
		}
	}
	options.OnNotify = func(title, body string) {
		msg := strings.TrimSpace(title)
		if b := strings.TrimSpace(body); b != "" {
			if msg != "" {
				msg += ": " + b
			} else {
				msg = b
			}
		}
		if msg == "" {
			return
		}
		s.applyOnWindow(func() {
			if s.activeInstance == instance && owner[key] == surface {
				s.pendingToast = msg
			}
		})
	}
	options.OnSearch = func(st terminal.SearchStatus) {
		if s.activeInstance != instance || owner[key] != surface {
			return
		}
		s.applyNativeTerminalSearchStatus(key, st)
	}
	options.OnClear = func(terminal.Clear) bool {
		if isCore {
			return false
		}
		if surface.scrollOffset > 0 {
			surface.scrollOffset = 0
			s.dispatchPaneScroll(surface.paneID, 0)
		}
		if surface.term != nil {
			surface.term.Send([]byte{0x0c})
		}
		return true
	}
	options.OnBell = func() {
		s.applyOnWindow(func() {
			if s.activeInstance == instance && owner[key] == surface {
				s.status = "Terminal bell"
			}
		})
	}
	term, err := terminal.New(options)
	if err != nil {
		return nil, fmt.Errorf("open Pane %s terminal: %w", geometry.pane.ID, err)
	}
	surface.term = term
	if ps := geometry.pane.Scroll; ps != nil {
		surface.scrollOffset = ps.OffsetFromBottom
		surface.scrollMax = ps.MaxOffsetFromBottom
	}
	return surface, nil
}

func visiblePaneGeometry(projection herdr.Projection, selectedTabID, selectedPaneID string) map[string]paneGeometry {
	result := make(map[string]paneGeometry)
	paneByID := make(map[string]herdr.Pane, len(projection.Panes))
	for _, pane := range projection.Panes {
		paneByID[pane.ID] = pane
	}
	layout, ok := layoutForTab(projection, selectedTabID)
	if ok && len(layout.Panes) > 0 && layout.Area.Width > 0 && layout.Area.Height > 0 {
		if layout.Zoomed {
			if pane, exists := paneByID[layout.FocusedPaneID]; exists && pane.TerminalID != "" {
				key := pane.TerminalID
				result[key] = paneGeometry{pane: pane, area: layout.Area, rect: layout.Area, focused: true}
			}
			return result
		}
		for _, lp := range layout.Panes {
			pane, exists := paneByID[lp.PaneID]
			if !exists || pane.TerminalID == "" {
				continue
			}
			key := pane.TerminalID
			result[key] = paneGeometry{
				pane: pane, area: layout.Area, rect: lp.Rect,
				focused: pane.ID == selectedPaneID,
			}
		}
		return result
	}
	if pane, exists := paneByID[selectedPaneID]; exists && pane.TerminalID != "" && pane.TabID == selectedTabID {
		unit := herdr.LayoutRect{Width: 1, Height: 1}
		result[pane.TerminalID] = paneGeometry{pane: pane, area: unit, rect: unit, focused: true}
	}
	return result
}

func (s *Shell) visibleSurfaces() []*terminalSurface {
	visible := make([]*terminalSurface, 0, len(s.terminals))
	for _, surface := range s.terminals {
		visible = append(visible, surface)
	}
	return visible
}

// paneFrame is where one visible pane sits on the canvas, in percent of it.
type paneFrame struct {
	surface                  *terminalSurface
	left, top, width, height float32
}

// panesStacked reports whether Herdr's split would leave a pane narrower than
// terminalPaneMinWidth on a canvas canvasW wide: then the panes are laid out
// locally as one column, since a terminal that narrow has too few columns to
// use. The test reads Herdr's own rects, not the stacked geometry, so it cannot
// feed back on itself; Herdr's layout is untouched and returns as the canvas widens.
func panesStacked(surfaces []*terminalSurface, canvasW float32) bool {
	return panesStackedWithMinWidth(surfaces, canvasW, terminalPaneMinWidth)
}

func panesStackedWithMinWidth(surfaces []*terminalSurface, canvasW, minW float32) bool {
	if len(surfaces) < 2 || canvasW <= 0 || minW <= 0 {
		return false
	}
	narrowest := float32(100)
	for _, surface := range surfaces {
		_, _, width, _ := surfacePercent(surface.area, surface.rect)
		narrowest = min(narrowest, width)
	}
	return canvasW*narrowest/100 < minW
}

// paneFrames is the one owner of pane geometry on the canvas: terminalCanvas
// draws from it and terminalAtPoint (file drop) hit-tests with it, so they
// cannot disagree about where a pane is. It follows Herdr's layout, except
// that a canvas too narrow for the split stacks the panes in reading order (top, then left).
func paneFrames(surfaces []*terminalSurface, canvasW float32) []paneFrame {
	return paneFramesWithMinWidth(surfaces, canvasW, terminalPaneMinWidth)
}

func paneFramesWithMinWidth(surfaces []*terminalSurface, canvasW, minW float32) []paneFrame {
	frames := make([]paneFrame, 0, len(surfaces))
	if panesStackedWithMinWidth(surfaces, canvasW, minW) {
		ordered := slices.Clone(surfaces)
		slices.SortFunc(ordered, func(a, b *terminalSurface) int {
			return cmp.Or(cmp.Compare(a.rect.Y, b.rect.Y), cmp.Compare(a.rect.X, b.rect.X), strings.Compare(a.key, b.key))
		})
		h := 100 / float32(len(ordered))
		for i, surface := range ordered {
			frames = append(frames, paneFrame{surface: surface, left: 0, top: float32(i) * h, width: 100, height: h})
		}
		return frames
	}
	for _, surface := range surfaces {
		left, top, width, height := surfacePercent(surface.area, surface.rect)
		frames = append(frames, paneFrame{surface: surface, left: left, top: top, width: width, height: height})
	}
	return frames
}

func surfacePercent(area, rect herdr.LayoutRect) (left, top, width, height float32) {
	if area.Width == 0 || area.Height == 0 {
		return 0, 0, 100, 100
	}
	left = float32(int(rect.X)-int(area.X)) / float32(area.Width) * 100
	top = float32(int(rect.Y)-int(area.Y)) / float32(area.Height) * 100
	width = float32(rect.Width) / float32(area.Width) * 100
	height = float32(rect.Height) / float32(area.Height) * 100
	return
}

func (s *Shell) closeAllTerminals() {
	if len(s.terminals) > 0 {
		slog.Debug("close native terminal attachments", "instance", s.activeInstance, "count", len(s.terminals))
	}
	for key, surface := range s.terminals {
		_ = surface.term.Close()
		delete(s.terminals, key)
	}
	s.closeSidePanelTerminals()
}
