package nativeui

/**
 * [INPUT]: 依赖 Sessions 侧栏当前可见条目（会话或回收站条目）与 MyGo Checkbox/Button
 * [OUTPUT]: 提供 Sessions 多选模式（选择状态、可见键集合、侧栏底部紧凑批量条）与批量「移入回收站」/回收站内的批量「放回」「永久删除」
 * [POS]: Sessions 侧栏的批量整理入口；真正的文件搬动在 history_trash.go，本文件只管选择状态与侧栏批量条
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// historySelecting says whether rows are selectable: in select mode, and
// always in the Trash, where every action is about the ticked entries.
func (s *Shell) historySelecting() bool { return s.hist.selecting || s.hist.showTrash }

// selectionBarShown says whether the batch bar is up: while selecting, and
// in the Trash once something is ticked.
func (s *Shell) selectionBarShown() bool {
	if s.hist.showTrash {
		return len(s.hist.selected) > 0
	}
	return s.hist.selecting
}

// setHistorySelecting enters or leaves the multi-select mode; leaving drops
// the selection, and the inline preview never coexists with it.
func (s *Shell) setHistorySelecting(on bool) {
	s.hist.selecting = on
	s.clearHistorySelection()
	if on {
		s.closeHistoryPreview()
	}
}

func (s *Shell) clearHistorySelection() {
	s.hist.selected = nil
}

func (s *Shell) setHistorySelected(keys []string, on bool) {
	if s.hist.selected == nil {
		s.hist.selected = make(map[string]bool, len(keys))
	}
	for _, key := range keys {
		if on {
			s.hist.selected[key] = true
		} else {
			delete(s.hist.selected, key)
		}
	}
}

// visibleHistoryKeys returns the keys currently shown in the Sessions sidebar
// (either normal sessions or Trash rows).
func (s *Shell) visibleHistoryKeys() []string {
	rows := s.sessionsInView()
	keys := make([]string, 0, len(rows))
	for _, summary := range rows {
		if summary.Meta.Archived {
			continue
		}
		keys = append(keys, summary.Meta.Key)
	}
	return keys
}

// selectedHistoryKeys returns the ticked subset of visibleHistoryKeys in order.
func (s *Shell) selectedHistoryKeys() []string {
	var keys []string
	for _, key := range s.visibleHistoryKeys() {
		if s.hist.selected[key] {
			keys = append(keys, key)
		}
	}
	return keys
}

// selectionMark draws a check box that only shows state: its owner handles the
// click. Matches ui.Checkbox's 16×16 face (TestSelectionMarkWearsTheCheckboxFace).
func selectionMark(c *ui.Context, checked bool) {
	t := c.Theme()
	box := ui.Box(c).Size(t.Space(4), t.Space(4)).Radius(t.Space(1)).Shrink(0).PassThrough()
	if checked {
		box.Background(t.Accent)
	} else {
		box.Background(t.Background).Border(1, t.Border.Mix(t.Text, 0.25))
	}
	box.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if !checked {
			return
		}
		var tick ui.Path
		tick.MoveTo(r.X+r.W*0.22, r.Y+r.H*0.52).LineTo(r.X+r.W*0.42, r.Y+r.H*0.71).LineTo(r.X+r.W*0.78, r.Y+r.H*0.31)
		p.StrokePath(&tick, t.Space(0.5), t.AccentText)
	})
}

// historySelectionBar is the compact batch strip pinned at the bottom of the
// Sessions sidebar above the Back foot.
func (s *Shell) historySelectionBar(c *ui.Context) {
	sp := Spacing()
	t := c.Theme()
	tokens := designTokens(t.Dark)
	visible := s.visibleHistoryKeys()
	selected := s.selectedHistoryKeys()
	ui.Column(c).FillWidth().Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(tokens.BorderSubtle).
		Padding(sp.S, sidebarGutter).Gap(sp.S).Children(func() {
		ui.Row(c).FillWidth().Gap(sp.XS).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%d selected", len(selected))).FontSize(Typography().Micro).
				FontWeight(WeightMedium).Grow(1).SingleLine()
			if len(selected) < len(visible) {
				if compactButton(c, "Select All").Clicked() {
					s.setHistorySelected(visible, true)
				}
			}
			if len(selected) > 0 {
				if compactButton(c, "Clear").Clicked() {
					s.clearHistorySelection()
				}
			}
		})
		ui.Row(c).FillWidth().Gap(sp.S).AlignItems(ui.Center).Children(func() {
			if s.hist.showTrash {
				if compactButton(c, "Delete Forever…").Grow(1).Disabled(len(selected) == 0).Clicked() {
					s.confirmDeleteForever(selected)
				}
				if compactPrimaryButton(c, "Put Back").Grow(1).Disabled(len(selected) == 0).Clicked() {
					s.restoreFromTrash(selected)
					s.clearHistorySelection()
				}
				return
			}
			if compactPrimaryButton(c, "Move to Trash").Grow(1).Disabled(len(selected) == 0).Clicked() {
				s.moveSessionsToTrash(s.sessionMetasForKeys(selected))
				s.setHistorySelecting(false)
			}
			if compactButton(c, "Done").Clicked() {
				s.setHistorySelecting(false)
			}
		})
	})
}
