package nativeui

/**
 * [INPUT]: 依赖 responsive.go 的 fitChips/textWidth、chatStyle、ChatCatalog 的模型与思考强度清单、brands.go 的 agentMarkForPane
 * [OUTPUT]: 提供 Composer 底栏的 Model / Thinking effort 两枚胶囊的三档形态（Full 全文 / Short 缩写 / Icon 仅图标，思考强度用颜色表档位）与按剩余宽度分配档位的 composerChipLevels
 * [POS]: chat_native_composer.go 底栏的胶囊层；宽度不够时先缩最宽的一枚，永不被右侧的 Stop/Send 或上下文环挤出屏幕（2026-12-03 窄窗与手机端对齐）
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

const (
	chipFontSize   float32 = 12
	chipPadX       float32 = 8
	chipGap        float32 = 4
	chipGlyph      float32 = 12
	chipIconGlyph  float32 = 14
	modelShortRune         = 12
)

// modelChipLabel is the model name as the chip shows it at a level: the
// whole name, the name with vendor boilerplate removed and cut short, or "".
func modelChipLabel(full string, level chipLevel) string {
	switch level {
	case chipShort:
		return shortenModelName(full, modelShortRune)
	case chipIcon:
		return ""
	}
	return full
}

// shortenModelName drops the vendor prefix and release-channel suffixes that
// every model in a menu shares, then ellipsizes to max runes.
func shortenModelName(name string, max int) string {
	n := strings.TrimSpace(name)
	lower := strings.ToLower(n)
	for _, prefix := range []string{"claude-", "gemini-", "anthropic/", "openai/", "google/"} {
		if strings.HasPrefix(lower, prefix) {
			n, lower = n[len(prefix):], lower[len(prefix):]
		}
	}
	for _, suffix := range []string{"-latest", "-preview"} {
		if strings.HasSuffix(lower, suffix) {
			n, lower = n[:len(n)-len(suffix)], lower[:len(lower)-len(suffix)]
		}
	}
	if utf8.RuneCountInString(n) <= max {
		return n
	}
	r := []rune(n)
	return string(r[:max-1]) + "…"
}

// effortShortLabel is a thinking-effort label cut to a few letters.
func effortShortLabel(label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "minimal":
		return "Min"
	case "medium":
		return "Med"
	case "extra high", "extra-high", "xhigh":
		return "XHigh"
	}
	if utf8.RuneCountInString(label) > 5 {
		return string([]rune(label)[:4]) + "…"
	}
	return label
}

// effortTone colours the effort glyph by how hard the model thinks, so the
// icon-only chip still says "low / medium / high / max" at a glance: grey for
// the lightest, blue for medium, the accent for high, amber for the top tier.
func effortTone(st chatStyle, label string) ui.Color {
	l := strings.ToLower(label)
	switch {
	case strings.Contains(l, "xhigh"), strings.Contains(l, "extra"), strings.Contains(l, "max"), strings.Contains(l, "ultra"):
		return st.Warn
	case strings.Contains(l, "high"):
		return st.Accent
	case strings.Contains(l, "med"):
		return st.Link
	}
	return st.Ink3
}

// modelChipWidths and effortChipWidths measure the chips at every level with
// the real font so fitChips works from facts, not guesses.
func modelChipWidths(c *ui.Context, label string) chipWidths {
	chevron := chipGap + 11
	return chipWidths{
		Full:  2*chipPadX + textWidth(c, label, chipFontSize) + chevron,
		Short: 2*chipPadX + textWidth(c, shortenModelName(label, modelShortRune), chipFontSize) + chevron,
		Icon:  2*chipPadX + chipIconGlyph,
	}
}

func effortChipWidths(c *ui.Context, label string) chipWidths {
	chevron := chipGap + 11
	lead := chipGlyph + chipGap
	return chipWidths{
		Full:  2*chipPadX + lead + textWidth(c, label, chipFontSize) + chevron,
		Short: 2*chipPadX + lead + textWidth(c, effortShortLabel(label), chipFontSize) + chevron,
		Icon:  2*chipPadX + chipIconGlyph,
	}
}

// composerChipLevels decides the level of the Model chip and the Effort chip
// (either may be absent: pass a zero chipWidths and present=false) given the
// room the toolbar has left for them.
func composerChipLevels(avail float32, model, effort chipWidths, hasModel, hasEffort bool) (modelLevel, effortLevel chipLevel) {
	var widths []chipWidths
	if hasModel {
		widths = append(widths, model)
	}
	if hasEffort {
		widths = append(widths, effort)
	}
	levels := fitChips(avail, chipGap, widths)
	i := 0
	if hasModel {
		modelLevel = levels[i]
		i++
	}
	if hasEffort {
		effortLevel = levels[i]
	}
	return
}

// composerChipRoom is what the toolbar can give the two chips: the bar's width
// less everything that stays put — the leading cluster (+, mode pills), the
// trailing cluster (token estimate, context ring, Stop, Send; measured last
// frame) and the gaps between the clusters. Never negative.
func composerChipRoom(barW, leadingW, trailingW float32) float32 {
	return max(barW-leadingW-trailingW-2*chipGap, 0)
}

// composerModelChip draws the Model pill at a level. It reports a click.
func (s *Shell) composerModelChip(c *ui.Context, st chatStyle, paneID, label string, level chipLevel, open bool) bool {
	btn := ui.Row(c.Key("chat-model")).Padding(3, chipPadX).Gap(chipGap).AlignItems(ui.Center).Radius(chatPillRadius).Shrink(0)
	tipped(c, btn, "Model: "+label)
	fg := st.Ink2
	if btn.Hovered() || open {
		btn.Background(st.Tint)
		fg = st.Ink1
	}
	btn.Children(func() {
		switch level {
		case chipIcon:
			mark, _ := s.agentMarkForPane(paneID, st.Dark)
			ui.Box(c).Size(chipIconGlyph, chipIconGlyph).Shrink(0).Children(func() {
				markView(c, mark, chipIconGlyph, st.Ink2)
			})
		default:
			ui.Text(c, modelChipLabel(label, level)).FontSize(chipFontSize).TextColor(fg).SingleLine()
			ui.Icon(c, iconChevronDown).Size(11, 11).TextColor(st.Ink3)
		}
	})
	return btn.Clicked()
}

// composerEffortChip draws the Thinking-effort pill at a level; the glyph is
// tinted by effortTone at every level. It reports a click.
func (s *Shell) composerEffortChip(c *ui.Context, st chatStyle, label string, level chipLevel, open bool) bool {
	btn := ui.Row(c.Key("chat-effort")).Padding(3, chipPadX).Gap(chipGap).AlignItems(ui.Center).Radius(chatPillRadius).Shrink(0)
	tipped(c, btn, "Thinking effort: "+label)
	fg := st.Ink2
	if btn.Hovered() || open {
		btn.Background(st.Tint)
		fg = st.Ink1
	}
	tone := effortTone(st, label)
	btn.Children(func() {
		switch level {
		case chipIcon:
			ui.Icon(c, iconSparkles).Size(chipIconGlyph, chipIconGlyph).TextColor(tone)
		default:
			ui.Icon(c, iconSparkles).Size(chipGlyph, chipGlyph).TextColor(tone)
			text := label
			if level == chipShort {
				text = effortShortLabel(label)
			}
			ui.Text(c, text).FontSize(chipFontSize).TextColor(fg).SingleLine()
			ui.Icon(c, iconChevronDown).Size(11, 11).TextColor(st.Ink3)
		}
	})
	return btn.Clicked()
}

// composerLeadingReserve is the width the toolbar's leading cluster takes before
// the chips: the + button, the Shell / Side-question pill and, in the TUI
// overlay, the mode capsule and the "/" and "$" triggers. Estimates, not
// measurements: the leading cluster holds the chips themselves, so measuring
// it would be circular.
func composerLeadingReserve(inputMode string, compactOverlay bool, cat ChatCatalog) float32 {
	w := float32(26 + chipGap) // the + button
	switch inputMode {
	case "shell", "shell-local":
		w += 76 + chipGap
	case "btw":
		w += 92 + chipGap
	}
	if compactOverlay {
		w += 88 + chipGap // mode capsule
		if len(cat.Commands) > 0 {
			w += 26 + chipGap
		}
		if len(cat.Skills) > 0 && strings.HasPrefix(cat.Skills[0].Name, "$") {
			w += 26 + chipGap
		}
	}
	return w
}
