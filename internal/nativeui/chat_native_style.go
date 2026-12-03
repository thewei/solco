package nativeui

/**
 * [INPUT]: 依赖 design_gen.go（designRoles）、icons_gen.go（Tabler 矢量图标）、mygo/ui
 * [OUTPUT]: chatStyle（1:1 复刻原 Web theme.css / chat.css / markdown.css 的色阶、圆角与字号）、chatCenteredCol、chatIconBtn、chatSendBtn、chatRunFold、chatMarkdownTheme
 * [POS]: 原生 Chat / Composer / Assistants / Feedback 的统一视觉基元层，确保与原 Web 样式 1:1 对齐
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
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
		btn.Tooltip(tooltip)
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
		btn.Tooltip(tooltip)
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
			ui.Row(c.Key(key+":body")).FillWidth().Padding(6, 0, 4, 6).Gap(14).Children(func() {
				ui.Box(c).Width(1).FillHeight().Background(st.Hair2)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(body)
			})
		}
	})
}
