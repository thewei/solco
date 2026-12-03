package nativeui

/**
 * [INPUT]: 依赖 design_gen.go（designRoles）、icons_gen.go（Tabler 矢量图标）、mygo/ui
 * [OUTPUT]: chatStyle（1:1 复刻原 Web theme.css / chat.css / markdown.css 的色阶、圆角与字号）、chatCenteredCol、chatIconBtn、chatSendBtn、chatRunFold、chatMarkdownTheme
 * [POS]: 原生 Chat / Composer / Assistants / Feedback 的统一视觉基元层，确保与原 Web 样式 1:1 对齐
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	chatColMaxWidth    float32 = 748
	chatColPadX        float32 = 24
	chatBubbleRadius   float32 = 18
	chatComposerRadius float32 = 24
	chatCardRadius     float32 = 14
	chatChangesRadius  float32 = 10
	chatPillRadius     float32 = 999
)

// chatStyle mirrors theme.css's ink ramp (--i1..--i4, --hair..--hair3,
// --tint/--tint2) and semantic roles from designRoles(dark) 1:1.
type chatStyle struct {
	Dark           bool
	Content        ui.Color
	Panel          ui.Color
	Grouped        ui.Color
	Menu           ui.Color
	Ink1           ui.Color // --i1: 90% light / 92% dark
	Ink2           ui.Color // --i2: 70% light / 66% dark
	Ink3           ui.Color // --i3: muted
	Ink4           ui.Color // --i4: 38% light / 34% dark
	Hair           ui.Color // --hair: border-subtle
	Hair2          ui.Color // --hair2: 17% light / 15.2% dark
	Hair3          ui.Color // --hair3: 34%
	Tint           ui.Color // --tint: 4%
	Tint2          ui.Color // --tint2: 7% (user bubble, inline code, badges)
	SendDisabledBg ui.Color // --i1 @ 22%
	Accent         ui.Color
	AccentSoft     ui.Color
	Link           ui.Color
	Ok             ui.Color
	Warn           ui.Color
	Danger         ui.Color
	DangerBg       ui.Color
}

func chatStyleFor(dark bool) chatStyle {
	r := designRoles(dark)
	if dark {
		return chatStyle{
			Dark:           true,
			Content:        r.Canvas,
			Panel:          r.Surface,
			Grouped:        r.Grouped,
			Menu:           r.Raised,
			Ink1:           ui.RGBA(245, 245, 245, 0.92),
			Ink2:           ui.RGBA(245, 245, 245, 0.66),
			Ink3:           r.Muted,
			Ink4:           ui.RGBA(245, 245, 245, 0.34),
			Hair:           r.Line,
			Hair2:          ui.RGBA(245, 245, 245, 0.152),
			Hair3:          ui.RGBA(245, 245, 245, 0.34),
			Tint:           ui.RGBA(245, 245, 245, 0.04),
			Tint2:          ui.RGBA(245, 245, 245, 0.07),
			SendDisabledBg: ui.RGBA(245, 245, 245, 0.22),
			Accent:         r.Accent,
			AccentSoft:     r.AccentSoft,
			Link:           r.AccentText,
			Ok:             r.Ok,
			Warn:           r.Warn,
			Danger:         r.Danger,
			DangerBg:       r.DangerSoft,
		}
	}
	return chatStyle{
		Dark:           false,
		Content:        r.Canvas,
		Panel:          r.Surface,
		Grouped:        r.Grouped,
		Menu:           r.Raised,
		Ink1:           ui.RGBA(39, 39, 42, 0.90),
		Ink2:           ui.RGBA(39, 39, 42, 0.70),
		Ink3:           r.Muted,
		Ink4:           ui.RGBA(39, 39, 42, 0.38),
		Hair:           r.Line,
		Hair2:          ui.RGBA(39, 39, 42, 0.17),
		Hair3:          ui.RGBA(39, 39, 42, 0.34),
		Tint:           ui.RGBA(39, 39, 42, 0.04),
		Tint2:          ui.RGBA(39, 39, 42, 0.07),
		SendDisabledBg: ui.RGBA(39, 39, 42, 0.22),
		Accent:         r.Accent,
		AccentSoft:     r.AccentSoft,
		Link:           r.AccentText,
		Ok:             r.Ok,
		Warn:           r.Warn,
		Danger:         r.Danger,
		DangerBg:       r.DangerSoft,
	}
}

// chatMarkdownTheme matches markdown.css 1:1: 15px prose, 1.72 line height,
// weight-only headings (1em, weight 600), --tint2 inline code, --tint fenced
// code blocks with 1px --hair border and 10px radius.
func chatMarkdownTheme(t *ui.Theme, serif bool) *markdown.Theme {
	st := chatStyleFor(t.Dark)
	h := markdown.HeadingStyle{
		Size:   1.0,
		Weight: 600,
		Color:  st.Ink1,
		Top:    1.15,
		Bottom: 0.4,
	}
	th := &markdown.Theme{
		FontSize:            15,
		CodeFont:            gdCodeFont(),
		LineHeight:          1.72,
		CodeLineHeight:      1.62,
		Text:                st.Ink1,
		Muted:               st.Ink3,
		Link:                st.Link,
		Strong:              st.Ink1,
		StrongWeight:        600,
		Code:                st.Ink1,
		CodeBackground:      st.Tint2,
		CodeSize:            0.86,
		BlockSpacing:        0.85,
		ItemSpacing:         0.28,
		ListIndent:          1.4,
		Headings:            [6]markdown.HeadingStyle{h, h, h, h, h, h},
		QuoteBar:            st.Hair2,
		QuoteText:           st.Ink2,
		QuoteBarWidth:       2,
		Rule:                st.Hair,
		CodeBlockBackground: st.Tint,
		CodeBlockBorder:     st.Hair,
		CodeBlockRadius:     chatChangesRadius,
		CodeBlockPadding:    0.85,
		CodeColors:          codeEditorTheme(t),
		TableBorder:         st.Hair,
		TableHeader:         st.Tint,
	}
	if serif {
		th.Font = "Georgia"
	}
	return th
}

// chatCenteredCol centers content in the 748px reading column (.col) with
// horizontal padding padX.
func chatCenteredCol(c *ui.Context, padX float32, fn func()) {
	ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(chatColMaxWidth).Padding(0, padX).Children(fn)
	})
}

// chatIconBtn renders a 26x26 quiet icon button (.ib) with subtle hover tint.
func chatIconBtn(c *ui.Context, st chatStyle, ic *ui.SVG, size float32, tooltip string, disabled bool) bool {
	btn := ui.Row(c).Width(26).Height(26).Radius(8).Center()
	if tooltip != "" {
		tipped(c, btn, tooltip)
	}
	fg := st.Ink3
	if disabled {
		fg = st.Ink4
	} else if btn.Hovered() {
		btn.Background(st.Tint)
		fg = st.Ink1
	}
	btn.Children(func() {
		ui.Icon(c, ic).Size(size, size).TextColor(fg)
	})
	return !disabled && btn.Clicked()
}

// chatSendBtn renders the signature 30x30 circular Send button (.send).
func chatSendBtn(c *ui.Context, st chatStyle, tooltip string, disabled bool) bool {
	bg := st.Ink1
	if disabled {
		bg = st.SendDisabledBg
	}
	btn := ui.Row(c).Width(30).Height(30).Radius(15).Center().Background(bg)
	if tooltip != "" {
		tipped(c, btn, tooltip)
	}
	btn.Children(func() {
		ui.Icon(c, iconArrowUp).Size(15, 15).TextColor(st.Panel)
	})
	return !disabled && btn.Clicked()
}

// chatRunFold renders the quiet inline .run / .runbtn / .runbody disclosure
// row used for strictly separated Thinking and Tool calls sections.
func chatRunFold(c *ui.Context, st chatStyle, key, label, meta string, isErr bool, open *bool, body func()) {
	ui.Column(c.Key(key)).FillWidth().Padding(0, 0, 8, 0).Children(func() {
		btn := ui.Row(c.Key(key+":btn")).Padding(2, 4, 2, 0).Gap(6).AlignItems(ui.Center).Radius(6)
		fg := st.Ink2
		if btn.Hovered() {
			fg = st.Ink1
		}
		chev := iconChevron
		if *open {
			chev = iconChevronDown
		}
		btn.Children(func() {
			ui.Icon(c, chev).Size(13, 13).TextColor(st.Ink3)
			ui.Text(c, label).FontSize(13.5).TextColor(fg).SingleLine()
			if meta != "" {
				mc := st.Ink3
				if isErr {
					mc = st.Danger
				}
				ui.Text(c, meta).FontSize(12).TextColor(mc).SingleLine()
			}
		})
		if btn.Clicked() {
			*open = !*open
		}

		if *open {
			ui.Row(c.Key(key+":body")).FillWidth().Padding(6, 0, 4, 6).Gap(14).Transition(disclosureMotion).Children(func() {
				ui.Box(c).Width(1).FillHeight().Background(st.Hair2)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(body)
			})
		}
	})
}

// formatContextTokens formats token counts compactly (e.g. 850, 132k, 1.2M),
// matching Web context.tsx's tokens().
func formatContextTokens(n int64) string {
	if n >= 1_000_000 {
		if n%1_000_000 == 0 {
			return fmt.Sprintf("%dM", n/1_000_000)
		}
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%dk", int64(math.Round(float64(n)/1e3)))
	}
	return fmt.Sprintf("%d", n)
}

// contextLevel returns "" (<70%), "warn" (70%-89%), or "full" (>=90%).
func contextLevel(fraction float32) string {
	if fraction >= 0.9 {
		return "full"
	}
	if fraction >= 0.7 {
		return "warn"
	}
	return ""
}

// topCirclePath builds a clockwise circle starting at 12 o'clock (cx, cy-r)
// so Path.Trim(0, fraction) sweeps clockwise from the top like SVG rotate(-90).
func topCirclePath(cx, cy, r float32) ui.Path {
	const k = 0.5522847498
	var p ui.Path
	p.MoveTo(cx, cy-r)
	p.CubeTo(cx+r*k, cy-r, cx+r, cy-r*k, cx+r, cy)
	p.CubeTo(cx+r, cy+r*k, cx+r*k, cy+r, cx, cy+r)
	p.CubeTo(cx-r*k, cy+r, cx-r, cy+r*k, cx-r, cy)
	p.CubeTo(cx-r, cy-r*k, cx-r*k, cy-r, cx, cy-r)
	p.Close()
	return p
}

// chatContextRing renders the 18x18 circular context usage indicator (.ringbtn
// SVG in context.tsx). fraction < 0 indicates an unknown context window.
func chatContextRing(c *ui.Context, st chatStyle, fraction float32, level string) {
	stroke := st.Ink3
	if level == "full" {
		stroke = st.Danger
	} else if level == "warn" {
		stroke = st.Warn
	} else if fraction < 0 {
		stroke = st.Ink4
	}
	ui.Box(c).Size(18, 18).Draw(func(p *ui.Painter, r ui.Rect) {
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		rad := float32(6.5)
		track := topCirclePath(cx, cy, rad)
		p.StrokePath(&track, 2.2, st.Hair2)
		if fraction < 0 {
			ring := topCirclePath(cx, cy, rad)
			p.StrokePath(&ring, 2.2, stroke)
			return
		}
		clamped := fraction
		if clamped < 0.02 {
			clamped = 0.02
		}
		if clamped > 1 {
			clamped = 1
		}
		arc := topCirclePath(cx, cy, rad)
		arc.Cap(ui.RoundCap).Trim(0, clamped)
		p.StrokePath(&arc, 2.2, stroke)
	})
}

// chatPopoverShadow applies the Web --float-shadow elevation to floating
// composer popovers (.completions, Model, Effort, .ctxcard).
func chatPopoverShadow(el ui.Element, dark bool) ui.Element {
	if dark {
		return el.Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.34))
	}
	return el.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.12))
}

// chatTaskGlyph draws the 1:1 Web .tasks .tg status indicator for done,
// active, pending, blocked, and dropped plan items.
func chatTaskGlyph(c *ui.Context, st chatStyle, status string) {
	ui.Row(c).Width(18).Height(20).Center().Shrink(0).Children(func() {
		switch status {
		case "done", "completed":
			ui.Row(c).Width(14).Height(14).Radius(7).Center().Background(st.Ink3).Children(func() {
				ui.Icon(c, iconCheck).Size(10, 10).TextColor(st.Panel)
			})
		case "active", "in_progress":
			ui.Row(c).Width(12).Height(12).Radius(6).Center().Border(1.5, st.Ink1).Children(func() {
				ui.Box(c).Width(4).Height(4).Radius(2).Background(st.Ink1)
			})
		case "blocked":
			ui.Icon(c, iconInfo).Size(13, 13).TextColor(st.Warn)
		case "dropped":
			ui.Box(c).Width(9).Height(1.5).Radius(1).Background(st.Ink4)
		default: // pending
			ui.Box(c).Width(12).Height(12).Radius(6).Border(1.5, st.Ink4)
		}
	})
}
