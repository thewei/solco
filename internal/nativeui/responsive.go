package nativeui

/**
 * [INPUT]: 依赖窗口/容器宽度（c.Size()、Element.Bounds()）与 c.MeasureText 量出的真实文字宽
 * [OUTPUT]: 提供响应式的三件通用件——viewportClassOf（宽度分档：Compact/Regular/Wide）、
 *           autoFold（带回差的自动折叠：窄了自动收、宽了自动还原，用户手动操作后不再替他还原）、
 *           fitChips（一排可降级的胶囊在给定宽度里各选 Full/Short/Icon 哪一档）与 textWidth（量文字宽）
 * [POS]: nativeui 的响应式单一来源：侧栏随窗口折叠、Composer 胶囊随宽度降级、各页的窄屏分支都从这里取断点与算法，禁止页面里各写一套魔法数字
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import "github.com/egoist/mygo/ui"

// viewportClass is how much room a surface has. One scale for the whole app, so
// "narrow" means the same thing on the sidebar, the Composer and a settings page.
type viewportClass int

const (
	// viewportCompact: phone-like. Navigation folds away, bars shed labels.
	viewportCompact viewportClass = iota
	// viewportRegular: a typical split window.
	viewportRegular
	// viewportWide: room for every label and side panel.
	viewportWide
)

// Breakpoints in DIPs. They are measured on the thing that is actually
// narrow: the WINDOW for the shell chrome, the surface's own box for content.
const (
	// windowCompactBelow: under this the sidebar folds (autoFold) and
	// the window reads as Compact.
	windowCompactBelow float32 = 880
	// windowRestoreAbove is the width that brings an auto-folded sidebar back; the
	// gap to windowCompactBelow is the hysteresis that stops flicker at the edge.
	windowRestoreAbove float32 = 960
	// windowWideFrom: from here on every label and docked panel fits.
	windowWideFrom float32 = 1280

	// surfaceCompactBelow: a content surface (Feedback, Settings, Chat) this
	// narrow stacks its columns and drops secondary labels.
	surfaceCompactBelow float32 = 560
	surfaceWideFrom     float32 = 840

	// terminalPaneMinWidth: a terminal pane narrower than this has too few
	// columns for a shell or an agent TUI (about 55 at 13pt), so a split that
	// would make one is laid out as a single column (paneFrames).
	terminalPaneMinWidth float32 = 400
)

// viewportClassOf maps a width onto the three classes using the given
// compact/wide bounds (windowCompactBelow/windowWideFrom for the window,
// surfaceCompactBelow/surfaceWideFrom for a surface). A width of 0 — the first
// frame, before layout has reported — reads as Regular so nothing flashes.
func viewportClassOf(w, compactBelow, wideFrom float32) viewportClass {
	switch {
	case w <= 0:
		return viewportRegular
	case w < compactBelow:
		return viewportCompact
	case w >= wideFrom:
		return viewportWide
	}
	return viewportRegular
}

// windowClass and surfaceClass are the two named readings of the scale.
func windowClass(w float32) viewportClass {
	return viewportClassOf(w, windowCompactBelow, windowWideFrom)
}

func surfaceClass(w float32) viewportClass {
	return viewportClassOf(w, surfaceCompactBelow, surfaceWideFrom)
}

// autoFold folds a panel when the window narrows past collapseBelow and gives
// it back when the window passes restoreAbove — but only if the fold was
// automatic. It acts on the crossing, not on every frame, so a panel the user
// opened (or closed) inside the narrow band stays as they left it until the
// next crossing.
type autoFold struct {
	narrow bool // the last reading was below the band
	auto   bool // the panel is folded because of the window, not the user
}

// step feeds the current width and moves *collapsed on a crossing. A width of
// 0 (first frame) changes nothing.
func (f *autoFold) step(w, collapseBelow, restoreAbove float32, collapsed *bool) {
	if w <= 0 {
		return
	}
	switch {
	case !f.narrow && w < collapseBelow:
		f.narrow = true
		if !*collapsed {
			*collapsed = true
			f.auto = true
		}
	case f.narrow && w > restoreAbove:
		f.narrow = false
		if f.auto && *collapsed {
			*collapsed = false
		}
		f.auto = false
	}
}

// userToggled records that the user, not the window, set the state: the next
// widening will not undo it.
func (f *autoFold) userToggled() { f.auto = false }

// chipLevel is how much of a chip is drawn: its label in full, a shortened
// label, or just its glyph (the tooltip carries the words).
type chipLevel int

const (
	chipFull chipLevel = iota
	chipShort
	chipIcon
)

// chipWidths are one chip's drawn widths at each level. Short <= Full and
// Icon <= Short; a chip with no short form repeats Full in Short.
type chipWidths struct {
	Full, Short, Icon float32
}

func (w chipWidths) at(l chipLevel) float32 {
	switch l {
	case chipShort:
		return w.Short
	case chipIcon:
		return w.Icon
	}
	return w.Full
}

// fitChips picks a level for every chip so the row, with gap between chips,
// fits in avail. It starts with everything Full and keeps degrading the widest
// chip that can still shrink, one level at a time, until the row fits or every
// chip is an icon. The widest-first order keeps long model names from starving
// the small chips, and equal widths degrade left to right, so the result is
// deterministic.
func fitChips(avail, gap float32, chips []chipWidths) []chipLevel {
	levels := make([]chipLevel, len(chips))
	total := func() float32 {
		sum := float32(0)
		for i, chip := range chips {
			sum += chip.at(levels[i])
		}
		if n := len(chips); n > 1 {
			sum += gap * float32(n-1)
		}
		return sum
	}
	for total() > avail {
		pick, widest := -1, float32(-1)
		for i, chip := range chips {
			if levels[i] == chipIcon {
				continue
			}
			// A level that saves nothing is skipped over, not spent.
			next := levels[i] + 1
			for next < chipIcon && chip.at(next) >= chip.at(levels[i]) {
				next++
			}
			if chip.at(next) >= chip.at(levels[i]) {
				continue
			}
			if w := chip.at(levels[i]); w > widest {
				pick, widest = i, w
			}
		}
		if pick < 0 {
			break
		}
		next := levels[pick] + 1
		for next < chipIcon && chips[pick].at(next) >= chips[pick].at(levels[pick]) {
			next++
		}
		levels[pick] = next
	}
	return levels
}

// textWidth is the drawn width of one line of text at the given size, from the
// real font metrics (the same call the segment tabs and breadcrumbs use).
func textWidth(c *ui.Context, text string, size float32) float32 {
	if text == "" {
		return 0
	}
	w, _ := c.MeasureText(0, ui.Span{Text: text, Size: size})
	return w
}
