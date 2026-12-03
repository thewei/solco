package nativeui

/**
 * [INPUT]: 一个图标、一句 tooltip（同时是无障碍名）、可选的强调/进行中/已完成状态；Shell 的 iconDone 记着刚按下的是哪一个
 * [OUTPUT]: iconAction / iconActionEmphasis（compactButton 的图标形态）、iconCountPrimary（图标 + 数字的主按钮，进行中换转圈）、Shell.copyAction（点后图标变 ✓ 一秒的复制按钮）
 * [POS]: 2026-12-03 文字按钮改图标的唯一实现。名字与说明随图标走（tooltip = 无障碍名 = 原来的文字）；只给文字旁的次要动作，
 *        不给对话框的决策按钮。强调色只给“主动作”（Run Now、New、Let an Agent Draft），其余仍是静色，悬停变深
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// iconDoneFor is how long a pressed copy action shows its check.
const iconDoneFor = time.Second

// iconDoneState remembers the icon action pressed last and until when its
// check shows.
type iconDoneState struct {
	key   string
	until time.Time
}

type iconActionStyle struct {
	emphasis bool // accent glyph: the page's main move
	busy     bool // a spinner instead of the glyph: the work is under way
	done     bool // a check instead of the glyph: it just happened
}

// iconAction is compactButton drawn as its glyph: the action whose picture
// says what it does (copy, refresh, edit, delete, play, pause, a terminal).
// The tooltip carries the words the button used to wear and names the button
// to assistive technology, so nothing is lost; use it only for a secondary
// action beside text, never for a dialog's decision button.
func iconAction(c *ui.Context, svg *ui.SVG, tip string) ui.Element {
	return iconActionFace(c, svg, tip, iconActionStyle{})
}

// iconActionEmphasis is iconAction for the page's main move: the same square,
// the glyph in the accent colour (Run Now, New, Let an Agent Draft).
func iconActionEmphasis(c *ui.Context, svg *ui.SVG, tip string) ui.Element {
	return iconActionFace(c, svg, tip, iconActionStyle{emphasis: true})
}

func iconActionFace(c *ui.Context, svg *ui.SVG, tip string, st iconActionStyle) ui.Element {
	t := c.Theme()
	k := gorexColorsOf(t.Dark)
	size := Controls().CompactHeight
	b := ui.Box(c).Size(size, size).Center().Radius(iconButtonRadius(size)).Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(tip).
		Focusable().KeepFocus()
	tipped(c, b, tip)
	gorexToggleFace(b, k, false)
	b.Transition(ui.ElementTransition{Colors: true, Duration: motionColor})
	pressFeedback(b)
	col := k.iconMuted
	switch {
	case st.done:
		col = designTokens(t.Dark).StatusColor(ToneSuccess, t.Dark)
	case st.emphasis:
		col = t.Accent
	case b.Hovered():
		col = k.text
	}
	b.Children(func() {
		switch {
		case st.busy:
			ui.Spinner(c).Size(gorexPaneGlyph-2, gorexPaneGlyph-2)
		case st.done:
			ui.Icon(c, iconCheck).Size(gorexPaneGlyph, gorexPaneGlyph).TextColor(col)
		default:
			ui.Icon(c, svg).Size(gorexPaneGlyph, gorexPaneGlyph).TextColor(col)
		}
	})
	return b
}

// copyAction is the copy button beside a value: a Copy glyph that turns into a
// check for a second after it is pressed, so the press is confirmed where the
// finger (or pointer) is, not only in a toast. key names this button among the
// others on screen; it reports true on the press.
func (s *Shell) copyAction(c *ui.Context, key, tip string) bool {
	done := s.iconDone.key == key && time.Now().Before(s.iconDone.until)
	if !iconActionFace(c, iconCopy, tip, iconActionStyle{done: done}).Clicked() {
		return false
	}
	s.iconDone = iconDoneState{key: key, until: time.Now().Add(iconDoneFor)}
	time.AfterFunc(iconDoneFor+50*time.Millisecond, func() {
		if s.win != nil {
			s.win.Update(func() {})
		}
	})
	return true
}

// iconCountPrimary is compactPrimaryButton for a verb whose count is the news
// (Push 3 commits, Pull 2 commits): the glyph and the number on the accent
// face, the full sentence in the tooltip and the accessibility name. While
// busy the glyph is a spinner and the button does nothing, so a second press
// cannot start the same work twice.
func iconCountPrimary(c *ui.Context, svg *ui.SVG, count int, tip string, busy bool) ui.Element {
	t := c.Theme()
	b := ui.Row(c).Height(Controls().CompactHeight).Padding(0, Spacing().M).Gap(Spacing().XS).AlignItems(ui.Center).Justify(ui.Center).
		Radius(Radius().Control).Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(tip).Focusable().KeepFocus()
	tipped(c, b, tip)
	switch {
	case b.Pressed():
		b.Background(t.AccentPressed)
	case b.Hovered():
		b.Background(t.AccentHover)
	default:
		b.Background(t.Accent)
	}
	b.Transition(ui.ElementTransition{Colors: true, Duration: motionColor})
	pressFeedback(b)
	ink := ui.RGBA(255, 255, 255, 1)
	b.Children(func() {
		if busy {
			ui.Spinner(c).Size(gorexPaneGlyph-2, gorexPaneGlyph-2)
		} else {
			ui.Icon(c, svg).Size(gorexPaneGlyph, gorexPaneGlyph).TextColor(ink)
		}
		ui.Text(c, itoa(count)).FontSize(Typography().Micro).FontWeight(WeightSemibold).TextColor(ink)
	})
	return b.Disabled(busy)
}
