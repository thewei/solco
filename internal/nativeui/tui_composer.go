/**
 * [INPUT]: 依赖 mygo.WebView（透明叠加 /tui-composer 路由）、terminalSurface、ChatBridge、settings.Terminal.TUIComposerButtonY
 * [OUTPUT]: 对外提供 tuiComposerState、tuiComposerFocus 事件、detectTUIComposerRows、clampTUIComposerButtonY、Shell.renderTUIComposerOverlay、Shell.renderTUIComposerToggle、Shell.toggleTUIComposer、Shell.closeTUIComposer、Shell.syncTUIComposerBinding、Shell.tuiComposerOpenFor、Shell.tuiComposerBlocksTerminalFocus
 * [POS]: Agent TUI 窗格卡片上的富输入框叠加层与右侧可拖拽圆矩形开关按钮：默认隐藏，展开时用单个共享透明 WebView 贴底覆盖各 Agent TUI 自身 composer，发送/补全/附件/模型复用 ChatBridge，不触碰 paneSurfaceMemo 也不建第二套运行时
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
package nativeui

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/settings"
)

// tuiComposerFocus asks the /tui-composer page to focus its textarea after
// opening or switching to another open Agent pane.
var tuiComposerFocus = mygo.NewEvent[string]("chat:tui-composer-focus")

const (
	tuiComposerBtnW         float32 = 28
	tuiComposerBtnH         float32 = 36
	tuiComposerBtnRadius    float32 = 8
	tuiComposerBtnRight     float32 = 8
	tuiComposerBtnMarginY   float32 = 8
	tuiComposerBtnDefaultY  float64 = 0.78
	tuiComposerBtnMinY      float64 = 0.08
	tuiComposerBtnMaxY      float64 = 0.88
	tuiComposerDragThresh   float32 = 4
	tuiComposerMinHeightDIP float32 = 56
	tuiComposerMaxRatio     float32 = 0.72
	tuiComposerMinMaxRatio  float32 = 0.35
	tuiComposerScanTTL              = 250 * time.Millisecond
)

type tuiComposerState struct {
	webview       *mygo.WebView
	webviewBroken bool
	// openPanes tracks per-pane overlay visibility; absent/false = hidden (default).
	openPanes map[string]bool
	// reportedHeight is the last CSS pixel height reported by the /tui-composer
	// page's ResizeObserver (composer box + any open completion/model popover).
	reportedHeight float32
	// focused is true while the TUI composer owns keyboard focus so
	// terminal.View yields AutoFocus instead of stealing focus back every frame.
	focused bool
	// boundPaneID is the Agent pane last bound to ChatBridge by the TUI composer.
	boundPaneID string
	// dragging tracks vertical drag gestures on the right-edge toggle button.
	dragging        bool
	dragPaneID      string
	dragDist        float32
	suppressClickID string
	// cached TUI composer height measurement to avoid scanning term.Text() every frame.
	cachedPaneID    string
	cachedRows      int
	cachedBodyH     float32
	cachedTermH     float32
	cachedMinH      float32
	cachedMeasured  time.Time
	detectedMode    string
	detectedSandbox bool
	lastEscAt       time.Time
	rowOffsets      map[history.AgentID]int
}

// clampTUIComposerButtonY normalizes the persisted vertical ratio for the
// right-edge toggle button; <= 0 resolves to the default resting anchor.
func clampTUIComposerButtonY(y float64) float32 {
	if y <= 0 || math.IsNaN(y) || math.IsInf(y, 0) {
		return float32(tuiComposerBtnDefaultY)
	}
	if y < tuiComposerBtnMinY {
		return float32(tuiComposerBtnMinY)
	}
	if y > tuiComposerBtnMaxY {
		return float32(tuiComposerBtnMaxY)
	}
	return float32(y)
}

// tuiComposerOpenFor reports whether the TUI rich composer overlay is currently
// open for paneID. Default is false (hidden).
func (s *Shell) tuiComposerOpenFor(paneID string) bool {
	if paneID == "" || s.tuiComposer.openPanes == nil {
		return false
	}
	return s.tuiComposer.openPanes[paneID]
}

// tuiComposerBlocksTerminalFocus reports whether terminal.View should skip
// AutoFocus for paneID because the TUI composer overlay owns keyboard focus.
func (s *Shell) tuiComposerBlocksTerminalFocus(paneID string) bool {
	return paneID != "" && s.tuiComposerOpenFor(paneID) && s.tuiComposer.focused
}

// tuiComposerWebviewFor lazily creates the single shared transparent WebView
// hosting the /tui-composer route. Call on the UI lane.
func (s *Shell) tuiComposerWebviewFor() *mygo.WebView {
	if s.win == nil || s.tuiComposer.webviewBroken {
		return nil
	}
	if s.tuiComposer.webview == nil {
		view, err := s.win.NewWebView(mygo.WebViewOptions{
			URL:         "/tui-composer",
			Transparent: true,
		})
		if err != nil {
			s.tuiComposer.webviewBroken = true
			slog.Warn("create tui composer webview failed", "error", err)
			return nil
		}
		view.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
			e.PreventDefault()
			if pageNavigationDecision(e.URL, e.UserInitiated) {
				go func() { _ = mygo.Shell.OpenExternal(e.URL) }()
			}
		})
		s.tuiComposer.webview = view
	}
	return s.tuiComposer.webview
}

// syncTUIComposerBinding binds ChatBridge to paneID's Agent card without
// switching surfaces or modifying paneSurfaceMemo.
func (s *Shell) syncTUIComposerBinding(paneID string) {
	if paneID == "" {
		return
	}
	card, ok := s.agentCardForPane(paneID)
	if !ok {
		return
	}
	s.tuiComposer.boundPaneID = paneID
	s.rebindChatForCard(card)
}

// toggleTUIComposer flips the TUI rich composer overlay for an Agent pane.
func (s *Shell) toggleTUIComposer(paneID string) {
	if paneID == "" || s.paneAgent(paneID) == nil {
		return
	}
	if s.tuiComposer.openPanes == nil {
		s.tuiComposer.openPanes = map[string]bool{}
	}
	next := !s.tuiComposer.openPanes[paneID]
	if next {
		s.tuiComposer.openPanes[paneID] = true
		s.tuiComposer.focused = true
		s.tuiComposer.cachedMeasured = time.Time{}
		if paneID != s.selectedPaneID {
			s.selectPane(paneID)
		}
		s.syncTUIComposerBinding(paneID)
		if s.win != nil {
			_ = tuiComposerFocus.Emit(s.win, paneID)
		}
	} else {
		delete(s.tuiComposer.openPanes, paneID)
		s.tuiComposer.focused = false
		s.tuiComposer.reportedHeight = 0
		if s.tuiComposer.boundPaneID == paneID {
			s.tuiComposer.boundPaneID = ""
		}
	}
}

// closeTUIComposer hides the TUI rich composer for paneID and returns focus to
// the terminal.
func (s *Shell) closeTUIComposer(paneID string) {
	if paneID == "" {
		paneID = s.selectedPaneID
	}
	if !s.tuiComposerOpenFor(paneID) {
		return
	}
	delete(s.tuiComposer.openPanes, paneID)
	s.tuiComposer.focused = false
	s.tuiComposer.reportedHeight = 0
	if s.tuiComposer.boundPaneID == paneID {
		s.tuiComposer.boundPaneID = ""
	}
}

// defaultTUIComposerRows returns the baseline terminal row count occupied by
// each Agent TUI's native bottom composer + status bar when screen border
// detection cannot find a clear top border.
func defaultTUIComposerRows(provider history.AgentID) int {
	switch provider {
	case history.AgentClaudeCode:
		return 5
	case history.AgentGrok:
		return grokTUIComposerRows
	case history.AgentCodex, history.AgentPi, history.AgentOMP, history.AgentAntigravity, history.AgentGemini:
		return 4
	default:
		return 4
	}
}

// isTUIBorderLine reports whether a trimmed terminal row looks like a TUI
// horizontal divider or composer box border (e.g. "────", "╭────", "┌────").
func isTUIBorderLine(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	var borderCount, total int
	for _, r := range trimmed {
		if r == ' ' || r == '\t' {
			continue
		}
		total++
		switch r {
		case '─', '━', '═', '-', '_', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘', '├', '┤', '┬', '┴':
			borderCount++
		}
	}
	return total >= 10 && borderCount*10 >= total*7
}

// hasTUIPromptGlyph reports whether a trimmed terminal row starts with a
// common Agent TUI input prompt glyph (e.g. "❯", "›", ">", "│ ❯").
func hasTUIPromptGlyph(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	s := strings.TrimLeft(trimmed, "│┃║ ")
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s)
	return r == '❯' || r == '›' || r == '>' || r == '»'
}

// detectTUIComposerRows estimates how many terminal rows at the bottom of
// screen belong to the Agent TUI's own composer (input box + footer hints),
// clamped to [3, 8]. Falls back to provider defaults when no border/prompt
// pattern is found.
func detectTUIComposerRows(screen string, provider history.AgentID) int {
	if strings.TrimSpace(screen) == "" {
		return defaultTUIComposerRows(provider)
	}
	rawLines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	lastNonEmpty := len(rawLines) - 1
	for lastNonEmpty >= 0 && strings.TrimSpace(rawLines[lastNonEmpty]) == "" {
		lastNonEmpty--
	}
	if lastNonEmpty < 0 {
		return defaultTUIComposerRows(provider)
	}
	// Preserve trailing blank padding rows beneath the TUI footer (up to 2).
	trailingBlanks := len(rawLines) - 1 - lastNonEmpty
	bottomIdx := lastNonEmpty
	if trailingBlanks > 0 && trailingBlanks <= 2 {
		bottomIdx = len(rawLines) - 1
	}

	// Scan upward up to 9 rows from lastNonEmpty looking for the prompt glyph
	// and the top horizontal border that frames the bottom composer box.
	// Stop at the first border immediately above the prompt line so horizontal
	// rules inside the Agent's main output are never swallowed.
	scanStart := max(0, lastNonEmpty-9)
	topBorderIdx := -1
	promptIdx := -1
	for i := lastNonEmpty; i >= scanStart; i-- {
		trimmed := strings.TrimSpace(rawLines[i])
		if isTUIBorderLine(trimmed) {
			topBorderIdx = i
			if promptIdx != -1 && i < promptIdx {
				break
			}
		} else if promptIdx == -1 && hasTUIPromptGlyph(trimmed) {
			promptIdx = i
		}
	}

	rows := 0
	switch {
	case topBorderIdx >= 0:
		rows = bottomIdx - topBorderIdx + 1
		// libghostty's Terminal.Text() uses trim=true, which strips the
		// trailing blank row Grok Build 2.x leaves below its `[unified]`
		// hint footer. Add 1 row back when no trailing blank survived so the
		// top border of Grok's rounded input box never pokes above our dock.
		if provider == history.AgentGrok && trailingBlanks == 0 {
			rows++
		}
	case promptIdx >= 0:
		// No top border, just a prompt row (plus 1 row cushion above).
		rows = bottomIdx - promptIdx + 2
	default:
		return defaultTUIComposerRows(provider)
	}

	if rows < 3 {
		return 3
	}
	if rows > 10 {
		return 10
	}
	return rows
}

// tuiComposerMinHeight computes the minimum DIP height needed to cleanly cover
// the Agent TUI's own bottom composer without leaving a double input bar.
func (s *Shell) tuiComposerMinHeight(surface *terminalSurface, bodyH float32) float32 {
	if bodyH <= 0 {
		return tuiComposerMinHeightDIP
	}
	var rows int
	if surface.term != nil {
		_, rows = surface.term.Size()
	}
	now := time.Now()
	if s.tuiComposer.cachedPaneID == surface.paneID &&
		s.tuiComposer.cachedRows == rows &&
		math.Abs(float64(s.tuiComposer.cachedBodyH-bodyH)) < 2 &&
		now.Sub(s.tuiComposer.cachedMeasured) < tuiComposerScanTTL &&
		s.tuiComposer.cachedMinH > 0 {
		return s.tuiComposer.cachedMinH
	}

	var provider history.AgentID
	if a := s.paneAgent(surface.paneID); a != nil {
		provider = agentProvider(a)
	}
	var screen string
	if surface.term != nil {
		screen = surface.term.Text()
	}
	tuiRows := detectTUIComposerRows(screen, provider)
	if offset := s.tuiComposer.rowOffsets[provider]; offset != 0 {
		tuiRows = max(2, min(10, tuiRows+offset))
	}
	mode, sandbox := detectTUIMode(screen, provider)
	s.tuiComposer.detectedMode = mode
	s.tuiComposer.detectedSandbox = sandbox

	var cellH float32
	if rows > 0 && bodyH > 12 {
		// Use the actual rendered terminal.View height (slotH + last tuiNativeH)
		// when available so cellH is never inflated by the docked composer height.
		termH := bodyH - 6
		if s.tuiComposer.cachedTermH > 20 {
			termH = s.tuiComposer.cachedTermH
		}
		cellH = termH / float32(rows)
	}
	if cellH <= 0 {
		fontSize := s.settings.Terminal.FontSize
		if fontSize <= 0 {
			fontSize = 13
		}
		lineHeight := s.settings.Terminal.LineHeight
		if lineHeight <= 0 {
			lineHeight = 1.08
		}
		cellH = float32(fontSize * lineHeight * 1.15)
	}

	minH := float32(tuiRows) * cellH
	if minH < tuiComposerMinHeightDIP {
		minH = tuiComposerMinHeightDIP
	}
	maxMinH := bodyH * tuiComposerMinMaxRatio
	if maxMinH > tuiComposerMinHeightDIP && minH > maxMinH {
		minH = maxMinH
	}

	s.tuiComposer.cachedPaneID = surface.paneID
	s.tuiComposer.cachedRows = rows
	s.tuiComposer.cachedBodyH = bodyH
	s.tuiComposer.cachedMinH = minH
	s.tuiComposer.cachedMeasured = now
	return minH
}

// tuiComposerOverlayHeight returns the final WebView height in DIPs: at least
// the TUI's own composer height, expanding upward whenever the textarea wraps
// or a completion/model/plus popover opens.
func (s *Shell) tuiComposerOverlayHeight(surface *terminalSurface, bodyH float32) float32 {
	minH := s.tuiComposerMinHeight(surface, bodyH)
	h := max(minH, s.tuiComposer.reportedHeight)
	if bodyH > 0 {
		capH := max(minH, bodyH*tuiComposerMaxRatio)
		if h > capH {
			h = capH
		}
	}
	return h
}

// renderTUIComposerDocked mounts the native MyGo composer in normal layout flow
// at the bottom of the Agent pane card (below the clipped terminal viewport),
// spanning the full pane width with opaque card surface background.
// Returns the composer's rendered DIP height so floating popovers anchor cleanly above it.
func (s *Shell) renderTUIComposerDocked(c *ui.Context, surface *terminalSurface, tuiNativeH float32) float32 {
	if s.tuiComposer.boundPaneID != surface.paneID {
		s.syncTUIComposerBinding(surface.paneID)
	}
	state := s.chatBridgeState()
	maskBg := paneCardFaceOf(c.Theme().Dark, surface.focused, false).paper
	host := ui.Column(c.Key("tui-composer-host:" + surface.paneID)).
		FillWidth().Shrink(0).
		Background(maskBg)
	host.Children(func() {
		s.renderNativeChatComposerWithOverlay(c, state, true, tuiNativeH)
	})
	h := host.Bounds().H
	if h > 0 {
		s.tuiComposer.reportedHeight = h
	}
	return h
}

// renderTUIComposerOverlay is kept as a compatibility entry point for tests.
func (s *Shell) renderTUIComposerOverlay(c *ui.Context, surface *terminalSurface, bodyH float32) {
	if !surface.focused || surface.takenOver || surface.heldElsewhere || surface.disconnected {
		return
	}
	if s.paneAgent(surface.paneID) == nil || !s.tuiComposerOpenFor(surface.paneID) {
		return
	}
	tuiNativeH := s.tuiComposerMinHeight(surface, bodyH)
	s.renderTUIComposerDocked(c, surface, tuiNativeH)
}

// renderTUIComposerHeaderButton renders the TUI rich composer toggle icon
// inside the Agent pane card's title header with clear active/inactive state.
func (s *Shell) renderTUIComposerHeaderButton(c *ui.Context, k *gorexColors, surface *terminalSurface, show bool) {
	s.renderTUIComposerHeaderButtonSized(c, k, surface, show, gorexPaneBtn, gorexPaneGlyph)
}

func (s *Shell) hasTUIComposerHeaderButton(surface *terminalSurface, show bool) bool {
	if surface == nil || surface.takenOver || surface.heldElsewhere || surface.disconnected {
		return false
	}
	if s.paneAgent(surface.paneID) == nil {
		return false
	}
	return show || s.tuiComposerOpenFor(surface.paneID)
}

func (s *Shell) renderTUIComposerHeaderButtonSized(c *ui.Context, k *gorexColors, surface *terminalSurface, show bool, btnSize, glyphSize float32) {
	if !s.hasTUIComposerHeaderButton(surface, show) {
		return
	}
	open := s.tuiComposerOpenFor(surface.paneID)
	tip := "Show rich composer"
	if open {
		tip = "Hide rich composer"
	}
	btn := gorexIconButton(c.Key("tui-composer-hdr:"+surface.paneID), k, iconEdit, tip, tip, open, btnSize, glyphSize)
	if btn.Clicked() {
		s.toggleTUIComposer(surface.paneID)
	}
}

// tuiModeSupportsShiftTab reports whether the agent TUI cycles execution /
// permission modes via Shift+Tab.
func tuiModeSupportsShiftTab(provider history.AgentID) bool {
	switch provider {
	case history.AgentClaudeCode, history.AgentAntigravity, history.AgentGemini, history.AgentGrok:
		return true
	default:
		return false
	}
}

// detectTUIMode scans the bottom 3 non-empty lines of the terminal screen to
// infer the Agent TUI's active execution/permission mode and sandbox status.
func detectTUIMode(screen string, provider history.AgentID) (mode string, sandbox bool) {
	if strings.TrimSpace(screen) == "" {
		return "", false
	}
	if provider == history.AgentGrok {
		return grokTUIMode(screen), false
	}
	rawLines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	var tail []string
	for i := len(rawLines) - 1; i >= 0 && len(tail) < 3; i-- {
		line := strings.TrimSpace(rawLines[i])
		if line != "" {
			tail = append(tail, strings.ToLower(line))
		}
	}
	joined := strings.Join(tail, " ")
	sandbox = strings.Contains(joined, "sandbox")
	switch {
	case strings.Contains(joined, "plan mode") || strings.Contains(joined, "· plan") || strings.Contains(joined, "[plan]") || strings.Contains(joined, "mode: plan"):
		mode = "plan"
	case strings.Contains(joined, "accept edits") || strings.Contains(joined, "accept-edits"):
		mode = "accept-edits"
	case strings.Contains(joined, "auto mode") || strings.Contains(joined, "auto-approve") || strings.Contains(joined, "· auto") || strings.Contains(joined, "[auto]") || strings.Contains(joined, "bypass permissions"):
		mode = "auto"
	case strings.Contains(joined, "manual") || strings.Contains(joined, "default mode") || strings.Contains(joined, "shift+tab"):
		mode = "default"
	}
	return mode, sandbox
}

// sendTUIAgentKeys forwards named terminal keys (e.g. shift+tab, ctrl+b, esc)
// directly to the bound Agent pane via Herdr without leaving the Composer.
func (s *Shell) sendTUIAgentKeys(paneID string, keys []string) {
	if s.runtime == nil || paneID == "" || len(keys) == 0 {
		return
	}
	instance := s.activeInstance
	s.tuiComposer.cachedMeasured = time.Time{} // refresh mode/rows on next frame
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.runtime.SendAgentKeys(ctx, instance, paneID, keys)
	})
}

// adjustTUIComposerRows fine-tunes the clipped TUI composer row count per
// provider (e.g. for custom statusLine setups).
func (s *Shell) adjustTUIComposerRows(provider history.AgentID, delta int) {
	if provider == "" || delta == 0 {
		return
	}
	if s.tuiComposer.rowOffsets == nil {
		s.tuiComposer.rowOffsets = map[history.AgentID]int{}
	}
	next := s.tuiComposer.rowOffsets[provider] + delta
	if next < -3 {
		next = -3
	}
	if next > 4 {
		next = 4
	}
	s.tuiComposer.rowOffsets[provider] = next
	s.tuiComposer.cachedMeasured = time.Time{}
}

// renderTUIComposerToggle draws the vertically draggable rounded-rectangle
// toggle button on the right edge of an Agent terminal pane card.
func (s *Shell) renderTUIComposerToggle(c *ui.Context, surface *terminalSurface, bodyH float32) {
	if surface.takenOver || surface.heldElsewhere || surface.disconnected {
		return
	}
	if s.paneAgent(surface.paneID) == nil {
		return
	}
	t := c.Theme()
	tk := designTokens(t.Dark)
	open := s.tuiComposerOpenFor(surface.paneID)

	yRatio := clampTUIComposerButtonY(s.settings.Terminal.TUIComposerButtonY)
	availH := max(float32(0), bodyH-tuiComposerBtnH-2*tuiComposerBtnMarginY)
	btnTop := tuiComposerBtnMarginY + yRatio*availH

	bg := t.Surface.Alpha(0.92)
	border := tk.BorderSubtle
	fg := t.TextMuted
	if open {
		bg = t.Accent
		border = t.Accent
		fg = t.AccentText
	}

	tip := "Show rich composer (drag vertically to reposition)"
	if open {
		tip = "Hide rich composer (drag vertically to reposition)"
	}

	btn := ui.ButtonBase(c.Key("tui-composer-toggle:"+surface.paneID)).
		Absolute().Right(tuiComposerBtnRight).Top(btnTop).
		Size(tuiComposerBtnW, tuiComposerBtnH).
		Radius(tuiComposerBtnRadius).
		Background(bg).
		Border(1, border).
		Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.16)).
		Center().
		FocusRing(false).
		Label(tip)
	tipped(c, btn, tip)

	if btn.Hovered() && !open {
		btn.Background(t.SurfaceHover).Border(1, t.Accent.Alpha(0.45))
		fg = t.Text
	}

	btn.Children(func() {
		ui.Icon(c, iconEdit).FontSize(14).TextColor(fg).PassThrough()
	})

	dx, dy, held := btn.Dragged()
	if held {
		if !s.tuiComposer.dragging || s.tuiComposer.dragPaneID != surface.paneID {
			s.tuiComposer.dragging = true
			s.tuiComposer.dragPaneID = surface.paneID
			s.tuiComposer.dragDist = 0
		}
		if dx != 0 || dy != 0 {
			s.tuiComposer.dragDist += float32(math.Abs(float64(dx)) + math.Abs(float64(dy)))
			if s.tuiComposer.dragDist > tuiComposerDragThresh && availH > 1 {
				nextTop := btnTop + dy
				nextRatio := clampTUIComposerButtonY(float64((nextTop - tuiComposerBtnMarginY) / availH))
				s.settings.Terminal.TUIComposerButtonY = float64(nextRatio)
			}
		}
	} else if s.tuiComposer.dragging && s.tuiComposer.dragPaneID == surface.paneID {
		wasDrag := s.tuiComposer.dragDist > tuiComposerDragThresh
		s.tuiComposer.dragging = false
		s.tuiComposer.dragPaneID = ""
		s.tuiComposer.dragDist = 0
		if wasDrag {
			s.tuiComposer.suppressClickID = surface.paneID
			savedRatio := float64(clampTUIComposerButtonY(s.settings.Terminal.TUIComposerButtonY))
			s.applySettings(func(v *settings.Settings) error {
				v.Terminal.TUIComposerButtonY = savedRatio
				return nil
			})
		}
	}

	if btn.Clicked() {
		if s.tuiComposer.suppressClickID == surface.paneID {
			s.tuiComposer.suppressClickID = ""
		} else {
			s.toggleTUIComposer(surface.paneID)
		}
	}
}
