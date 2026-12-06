package nativeui

/**
 * [INPUT]: 依赖 history_trash.go 的 Trash 状态与动作（restoreFromTrash、confirmDeleteForever、confirmEmptyTrash）、ds_components 的 settingsGroup/emptyState/loadingState、brands 的 Agent mark
 * [OUTPUT]: 提供 Shell.settingsSessions（/settings/sessions：会话回收站的浏览、Put Back、Delete Forever…、Empty Trash…）
 * [POS]: 2026-12-06 Sessions 页退役后，回收站的唯一浏览处；移入回收站留在侧栏历史行的 ⋯ 与读者面 Actions，这里只做恢复与彻底删除；一行一条、无多选
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/history"
)

// settingsSessions is Settings › Sessions: what was moved to the Trash, with
// the two ways out of it.
func (s *Shell) settingsSessions(c *ui.Context) {
	s.ensureTrashLoaded()
	switch {
	case s.hist.trash == nil:
		emptyState(c, "Trash unavailable", "Sessions can't be moved to the Trash on this Mac.")
		return
	case !s.hist.trashLoaded:
		loadingState(c, "Loading Trash…")
		return
	}
	rows := s.trashRows()
	n := len(rows)
	note := "Sessions you delete wait here until you put them back or delete them forever."
	settingsGroup(c, "Trash", settingsRow{
		label: "Deleted sessions",
		note:  note,
		control: func() {
			if regularButton(c, "Empty Trash…").Disabled(n == 0).Clicked() {
				s.confirmEmptyTrash()
			}
		},
	})
	if n == 0 {
		emptyState(c, "Trash is empty", "Sessions you move to the Trash show up here.")
		return
	}
	t := c.Theme()
	items := make([]settingsRow, 0, n)
	for _, summary := range rows {
		meta := summary.Meta
		items = append(items, settingsRow{
			lead:  func() { markView(c, agentMark(meta.Agent, t.Dark), agentCardMark, t.TextMuted) },
			label: fallbackText(strings.TrimSpace(meta.Title), history.Untitled),
			note:  trashRowNote(meta, s.clock().Local()),
			control: func() {
				ui.Row(c).Gap(Spacing().S).AlignItems(ui.Center).Shrink(0).Children(func() {
					if regularButton(c, "Delete Forever…").Clicked() {
						s.confirmDeleteForever([]string{meta.Key})
					}
					if regularPrimaryButton(c, "Put Back").Clicked() {
						s.restoreFromTrash([]string{meta.Key})
					}
				})
			},
		})
	}
	settingsGroup(c, "Sessions", items...)
}

// trashRowNote is the muted line under a Trash row: where the session was
// worked on, with which Agent, and when it was deleted (the row's UpdatedAt
// carries the deletion time, see trashSummary).
func trashRowNote(meta history.SessionMeta, now time.Time) string {
	facts := []string{fallbackText(strings.TrimSpace(meta.ProjectName), shortDir(meta.ProjectPath)), meta.Agent.DisplayName()}
	if meta.UpdatedAt > 0 {
		facts = append(facts, "deleted "+agentAgo(time.UnixMilli(meta.UpdatedAt), now)+" ago")
	}
	return strings.Join(nonEmptyStrings(facts), " · ")
}
