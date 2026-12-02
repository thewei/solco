package nativeui

/**
 * [INPUT]: 依赖 ChatBridgeState、nativeChatState、ui.List、ui/markdown、chat_native_composer.go、ChatBridge（Older/AnswerInteraction/Queue/ReviewChanges/OpenSubagent/LinkSession）
 * [OUTPUT]: Shell.nativeChatBody（原生 MyGo Chat View + Dock + Composer + Sub-agent 只读抽屉）
 * [POS]: 桌面端 /workspace Chat 与 /history/{id} 详情页的原生 MyGo 表现层，彻底替代 chatWebviewBody
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/thewei/solco/internal/chatsession"
)

const (
	nativeUserFoldLines    = 10
	nativeUserPreviewLines = 8
)

// nativeChatBody renders the complete native MyGo Chat surface (virtualized
// turns, Thinking/Tools separate folds, Markdown prose, Changes cards,
// Dock stack, Composer, and optional Sub-agent read-only drawer).
func (s *Shell) nativeChatBody(c *ui.Context) {
	state := s.chatBridgeState()
	nc := &s.nativeChat
	nc.ensureMaps()

	convID := state.ConversationID
	if convID == "" {
		convID = state.PaneID
	}
	if nc.lastConvID != convID {
		nc.lastConvID = convID
		nc.lastTurnCount = 0
		nc.modelMenuOpen = false
		nc.composerError = ""
	}
	if len(state.Turns) > nc.lastTurnCount {
		nc.lastTurnCount = len(state.Turns)
	}

	t := c.Theme()
	tk := designTokens(t.Dark)

	ui.Row(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(tk.Content).Children(func() {
		// Main chat column
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Children(func() {
			s.renderNativeChatTimeline(c, state, convID)
			if !state.ReadOnly {
				s.renderNativeChatDock(c, state)
				s.renderNativeChatComposer(c, state, false)
			}
		})

		// Optional read-only Sub-agent drawer on the right
		if nc.subagentOpen {
			s.renderNativeSubagentDrawer(c, state)
		}
	})
}

func (s *Shell) renderNativeChatTimeline(c *ui.Context, state ChatBridgeState, convID string) {
	t := c.Theme()
	sp := Spacing()
	nc := &s.nativeChat

	if state.Loading && len(state.Turns) == 0 {
		loadingState(c, "Loading conversation…")
		return
	}
	if len(state.Turns) == 0 {
		ui.Column(c).Grow(1).Center().Padding(sp.XL).Gap(sp.M).Children(func() {
			msg := "Start the conversation below."
			if state.Waiting || state.ConversationID == "" {
				msg = "Waiting for agent session…"
			}
			ui.Text(c, msg).FontSize(Typography().Body).TextColor(t.TextMuted)

			if len(state.LinkCandidates) > 0 {
				ui.Column(c).Gap(sp.XS).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Or link a recent session:").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
					for _, cand := range state.LinkCandidates {
						candKey := cand.Key
						label := cand.Title
						if label == "" {
							label = cand.Key
						}
						if compactButton(c.Key("link-cand:"+candKey), label).Clicked() {
							bridge := NewChatBridge(s)
							s.dispatch(func() {
								ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
								defer cancel()
								_, _ = bridge.LinkSession(ctx, candKey)
							})
						}
					}
				})
			}

			if !state.Draft && state.Disposition == "terminal" {
				if compactPrimaryButton(c.Key("empty-open-term"), "Open Terminal").Clicked() {
					s.showSurface(WorkspaceSurfaceTerminal)
				}
			}
		})
		return
	}

	subMap := make(map[string]chatsession.SubagentCard, len(state.Subagents))
	for _, sub := range state.Subagents {
		subMap[sub.ID] = sub
	}

	ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
		if state.HasOlder {
			ui.Row(c).FillWidth().Shrink(0).Padding(sp.S, sp.L, 0, sp.L).Children(func() {
				if regularButton(c.Key("chat-older"), "Earlier Messages").Clicked() {
					s.chatLoadOlder()
				}
			})
		}

		if len(state.Turns) <= 80 {
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(sp.M, sp.L).Gap(sp.XS).Children(func() {
					for i := range state.Turns {
						s.renderNativeChatTurn(c, state, convID, state.Turns[i], i, subMap)
					}
				})
			})
		} else {
			ui.List(c, &nc.list, len(state.Turns), func(i int) {
				s.renderNativeChatTurn(c, state, convID, state.Turns[i], i, subMap)
			}).Grow(1).FillWidth().Padding(sp.M, sp.L)
		}
	})
}

func (s *Shell) renderNativeChatTurn(
	c *ui.Context,
	state ChatBridgeState,
	convID string,
	turn chatsession.ChatTurn,
	turnIdx int,
	subMap map[string]chatsession.SubagentCard,
) {
	t := c.Theme()
	tk := designTokens(t.Dark)
	sp := Spacing()
	nc := &s.nativeChat

	ui.Column(c.Key(fmt.Sprintf("turn:%s:%d", convID, turnIdx))).
		FillWidth().Padding(sp.XS, 0).Gap(sp.S).Children(func() {
		if turn.CompactedBefore {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(sp.S).Padding(sp.XS, 0).Children(func() {
				ui.Box(c).Grow(1).Height(1).Background(tk.BorderSubtle)
				ui.Text(c, "Context compacted").FontSize(Typography().Micro).TextColor(t.TextMuted)
				ui.Box(c).Grow(1).Height(1).Background(tk.BorderSubtle)
			})
		}

		if turn.User {
			raw := turn.Text
			lines := strings.Split(raw, "\n")
			foldable := len(lines) > nativeUserFoldLines
			expandKey := fmt.Sprintf("%s:%d", convID, turnIdx)
			expanded := nc.userExpanded[expandKey]
			display := raw
			if foldable && !expanded {
				display = strings.Join(lines[:nativeUserPreviewLines], "\n")
			}

			ui.Row(c).FillWidth().Children(func() {
				ui.Spacer(c)
				ui.Column(c).Padding(sp.S, sp.M).Gap(sp.XS).
					Radius(Radius().Card).Background(tk.Panel).Border(1, tk.BorderSubtle).Children(func() {
					ui.Text(c, display).FontSize(Typography().Body)
					ui.Row(c).Gap(sp.S).AlignItems(ui.Center).Children(func() {
						if foldable {
							lbl := fmt.Sprintf("Show all %d lines", len(lines))
							if expanded {
								lbl = "Show less"
							}
							if compactButton(c.Key("user-fold:"+expandKey), lbl).Clicked() {
								nc.userExpanded[expandKey] = !expanded
							}
						}
						if !state.ReadOnly {
							if compactButton(c.Key("user-reuse:"+expandKey), "Reuse").Clicked() {
								nc.setDraft(convID, raw)
							}
						}
					})
				})
			})
			return
		}

		// Assistant turn: strictly separated Thinking and Tool calls folds (2026-12-01 decision).
		parts := splitChatTurnParts(turn)

		if parts.Thinking != "" {
			open := s.chatTurnPartOpen(turnIdx, "thinking")
			col := ui.Collapsible(c.Key(fmt.Sprintf("think:%d", turnIdx)), "Thinking", &open, func() {
				ui.Text(c, parts.Thinking).FontSize(Typography().BodySmall).TextColor(t.TextMuted)
			})
			col.Changed()
			s.setChatTurnPartOpen(turnIdx, "thinking", open)
		}

		if len(parts.Tools) > 0 {
			summary := fmt.Sprintf("%d tool calls", len(parts.Tools))
			if len(parts.Tools) == 1 {
				summary = "1 tool call · " + parts.Tools[0].Name
			}
			open := s.chatTurnPartOpen(turnIdx, "tools")
			col := ui.Collapsible(c.Key(fmt.Sprintf("tools:%d", turnIdx)), summary, &open, func() {
				ui.Column(c).FillWidth().Gap(sp.XS).Children(func() {
					for _, tool := range parts.Tools {
						var outPtr *string
						if tool.Output != "" {
							o := tool.Output
							outPtr = &o
						}
						toolCard(c, tool.Name, tool.Input, outPtr, tool.IsError)
					}
				})
			})
			col.Changed()
			s.setChatTurnPartOpen(turnIdx, "tools", open)
		}

		// Linked Sub-agent cards
		if len(parts.SubagentIDs) > 0 {
			ui.Column(c).FillWidth().Gap(sp.XS).Children(func() {
				for _, subID := range parts.SubagentIDs {
					sub, ok := subMap[subID]
					if !ok {
						continue
					}
					id := sub.ID
					title := sub.Description
					if title == "" {
						title = sub.Type
					}
					if title == "" {
						title = sub.Provider
					}
					row := ui.Row(c.Key("subcard:"+id)).FillWidth().Padding(sp.S, sp.M).Gap(sp.S).AlignItems(ui.Center).
						Radius(Radius().Row).Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
						ui.Text(c, title).FontSize(Typography().BodySmall).FontWeight(WeightMedium).SingleLine().Grow(1)
						ui.Text(c, fmt.Sprintf("%s · %d tools", sub.Status, sub.ToolCalls)).
							FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine()
					})
					if row.Hovered() {
						row.Background(tk.PanelHover)
					}
					if row.Clicked() {
						s.openNativeSubagent(id)
					}
				}
			})
		}

		// Assistant Markdown prose
		prose := strings.TrimSpace(turn.Narration)
		if prose == "" {
			prose = strings.TrimSpace(turn.Text)
		}
		if prose != "" {
			opts := nc.markdownOptions(t, state.SerifProse)
			markdown.View(c.Key(fmt.Sprintf("md:%s:%d", convID, turnIdx)), prose, opts)
		}

		if turn.Failed {
			statusPill(c, "Stopped", ToneError)
		}

		// Turn Changes card
		if len(turn.Changes) > 0 {
			ui.Column(c).FillWidth().Padding(sp.S, sp.M).Gap(sp.XS).
				Radius(Radius().Row).Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("Changes (%d)", len(turn.Changes))).
						FontSize(Typography().BodySmall).FontWeight(WeightSemibold)
					ui.Spacer(c)
					if state.CanReview {
						if compactButton(c.Key(fmt.Sprintf("review-all:%d", turnIdx)), "Review changes").Clicked() {
							bridge := NewChatBridge(s)
							s.dispatch(func() { _ = bridge.ReviewChanges(context.Background(), "") })
						}
					}
				})
				for _, ch := range turn.Changes {
					path := ch.Path
					ui.Row(c.Key(fmt.Sprintf("chg:%d:%s", turnIdx, path))).FillWidth().AlignItems(ui.Center).Gap(sp.S).Children(func() {
						row := ui.Row(c).Grow(1).MinWidth(0).Children(func() {
							ui.Text(c, path).FontSize(Typography().BodySmall).TextColor(t.TextMuted).SingleLine()
						})
						if state.CanReview && row.Clicked() {
							bridge := NewChatBridge(s)
							s.dispatch(func() { _ = bridge.ReviewChanges(context.Background(), path) })
						}
						if ch.Counted {
							ui.Text(c, fmt.Sprintf("+%d -%d", ch.Additions, ch.Deletions)).
								FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine()
						}
					})
				}
			})
		}
	})
}

func (s *Shell) renderNativeChatDock(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	tk := designTokens(t.Dark)
	sp := Spacing()
	nc := &s.nativeChat

	hasTasks := state.Plan != nil && len(state.Plan.Items) > 0
	hasInteraction := len(state.Interactions) > 0
	hasQueue := len(state.QueuedItems) > 0
	showBlocked := !state.Draft && state.Disposition == "terminal" && !hasInteraction
	isWorking := state.Disposition == "queue" || state.EchoPending

	if state.Outcome == "" && !hasTasks && !hasInteraction && !showBlocked && !hasQueue && !isWorking {
		return
	}

	ui.Column(c).FillWidth().Padding(0, sp.L, sp.XS, sp.L).Gap(sp.XS).Children(func() {
		if state.Outcome != "" {
			ui.Row(c).FillWidth().Padding(sp.XS, sp.S).Radius(Radius().Control).Background(tk.Panel).Children(func() {
				ui.Text(c, state.Outcome).FontSize(Typography().Micro).TextColor(tk.Danger)
			})
		}

		// Tasks tray
		if hasTasks && state.Plan != nil {
			done := 0
			for _, item := range state.Plan.Items {
				if item.Status == "completed" || item.Status == "done" {
					done++
				}
			}
			label := fmt.Sprintf("Tasks (%d/%d)", done, len(state.Plan.Items))
			col := ui.Collapsible(c.Key("dock-tasks"), label, &nc.tasksOpen, func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					for _, item := range state.Plan.Items {
						mark := "○ "
						if item.Status == "completed" || item.Status == "done" {
							mark = "✓ "
						}
						ui.Text(c, mark+item.Text).FontSize(Typography().BodySmall).TextColor(t.TextMuted)
					}
				})
			})
			col.Changed()
		}

		// Interaction card (Question / Permission / Picker)
		if hasInteraction {
			s.renderNativeInteractionCard(c, state.Interactions[0])
		}

		// Blocked card
		if showBlocked {
			reason := state.TerminalReason
			if reason == "" {
				reason = "Agent needs attention in Terminal"
			}
			ui.Row(c).FillWidth().Padding(sp.S, sp.M).AlignItems(ui.Center).Gap(sp.S).
				Radius(Radius().Row).Background(t.Surface).Border(1, t.Warning).Children(func() {
				ui.Text(c, reason).FontSize(Typography().BodySmall).Grow(1)
				if compactPrimaryButton(c.Key("dock-open-term"), "Open Terminal").Clicked() {
					s.showSurface(WorkspaceSurfaceTerminal)
				}
			})
		}

		// Queued message stack
		if hasQueue {
			s.renderNativeQueueCard(c, state)
		}

		if isWorking {
			ui.Text(c, "Working…").FontSize(Typography().Micro).TextColor(t.TextMuted)
		}
	})
}

func (s *Shell) renderNativeInteractionCard(c *ui.Context, card ChatBridgeInteraction) {
	t := c.Theme()
	sp := Spacing()
	nc := &s.nativeChat
	nc.ensureMaps()

	ui.Column(c.Key("interaction:"+card.ID)).FillWidth().Padding(sp.S, sp.M).Gap(sp.XS).
		Radius(Radius().Row).Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			title := card.Header
			if title == "" {
				if card.Kind == "permission" {
					title = "Permission required"
				} else {
					title = "Question"
				}
			}
			ui.Text(c, title).FontSize(Typography().BodySmall).FontWeight(WeightSemibold)
			ui.Spacer(c)
			if card.Progress != "" {
				ui.Text(c, "Question "+card.Progress).FontSize(Typography().Micro).TextColor(t.TextMuted)
			}
		})

		if card.Prompt != "" {
			ui.Text(c, card.Prompt).FontSize(Typography().BodySmall)
		}

		if nc.textAnswerID == card.ID && nc.textAnswerOption != "" {
			val := nc.textAnswerValue
			textField(c.Key("int-text:"+card.ID), &val).FillWidth().Placeholder(nc.textAnswerOption).Label("Answer")
			nc.textAnswerValue = val
			ui.Row(c).FillWidth().Gap(sp.S).Children(func() {
				ui.Spacer(c)
				if compactButton(c.Key("int-text-cancel"), "Cancel").Clicked() {
					nc.textAnswerID = ""
					nc.textAnswerOption = ""
					nc.textAnswerValue = ""
				}
				if compactPrimaryButton(c.Key("int-text-send"), "Send").Disabled(strings.TrimSpace(nc.textAnswerValue) == "").Clicked() {
					opt := nc.textAnswerOption
					txt := strings.TrimSpace(nc.textAnswerValue)
					nc.textAnswerID = ""
					nc.textAnswerOption = ""
					nc.textAnswerValue = ""
					bridge := NewChatBridge(s)
					s.dispatch(func() {
						ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
						defer cancel()
						_, _ = bridge.AnswerInteractionText(ctx, card.ID, opt, txt)
					})
				}
			})
			return
		}

		picks := nc.multiPicks[card.ID]
		if picks == nil {
			picks = map[string]bool{}
			nc.multiPicks[card.ID] = picks
		}

		ui.Column(c).FillWidth().Gap(sp.XS).Children(func() {
			for idx, opt := range card.Options {
				option := opt
				label := option
				if card.Multi {
					if picks[option] {
						label = "☑ " + label
					} else {
						label = "☐ " + label
					}
				}
				if compactButton(c.Key(fmt.Sprintf("int-opt:%s:%d", card.ID, idx)), label).FillWidth().Clicked() {
					if card.Multi {
						picks[option] = !picks[option]
					} else if strings.Contains(strings.ToLower(option), "type your own") ||
						strings.Contains(strings.ToLower(option), "write-in") {
						nc.textAnswerID = card.ID
						nc.textAnswerOption = option
						nc.textAnswerValue = ""
					} else {
						bridge := NewChatBridge(s)
						s.dispatch(func() {
							ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
							defer cancel()
							_, _ = bridge.AnswerInteraction(ctx, card.ID, option)
						})
					}
				}
			}
			if card.Multi {
				var chosen []string
				for _, opt := range card.Options {
					if picks[opt] {
						chosen = append(chosen, opt)
					}
				}
				if compactPrimaryButton(c.Key("int-multi-submit:"+card.ID), fmt.Sprintf("Submit (%d)", len(chosen))).
					Disabled(len(chosen) == 0).Clicked() {
					delete(nc.multiPicks, card.ID)
					bridge := NewChatBridge(s)
					s.dispatch(func() {
						ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
						defer cancel()
						_, _ = bridge.AnswerInteractionMulti(ctx, card.ID, chosen)
					})
				}
			}
		})
	})
}

func (s *Shell) renderNativeQueueCard(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	tk := designTokens(t.Dark)
	sp := Spacing()
	nc := &s.nativeChat
	items := state.QueuedItems

	ui.Column(c).FillWidth().Padding(sp.S, sp.M).Gap(sp.XS).
		Radius(Radius().Row).Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(sp.S).Children(func() {
			summary := fmt.Sprintf("Queued (%d)", len(items))
			if !nc.queueOpen && len(items) > 0 {
				summary += " · " + items[len(items)-1].Text
			}
			if compactButton(c.Key("queue-toggle"), summary).Grow(1).Clicked() {
				nc.queueOpen = !nc.queueOpen
			}
			if compactButton(c.Key("queue-clear"), "Clear all").Clicked() {
				s.cancelChatFollowUp()
			}
		})
		if nc.queueOpen {
			for idx, item := range items {
				it := item
				pos := idx
				ui.Row(c.Key("qrow:"+it.ID)).FillWidth().AlignItems(ui.Center).Gap(sp.XS).Children(func() {
					if nc.editingQueueID == it.ID && it.ID != "" {
						val := nc.editingQueueText
						textField(c.Key("qedit:"+it.ID), &val).Grow(1).Label("Edit queued message")
						nc.editingQueueText = val
						if compactPrimaryButton(c.Key("qsave:"+it.ID), "Save").Clicked() {
							txt := strings.TrimSpace(nc.editingQueueText)
							nc.editingQueueID = ""
							nc.editingQueueText = ""
							if txt != "" {
								bridge := NewChatBridge(s)
								s.dispatch(func() {
									_, _ = bridge.EditQueuedItem(context.Background(), it.ID, txt)
								})
							}
						}
						if compactButton(c.Key("qcancel-edit:"+it.ID), "Cancel").Clicked() {
							nc.editingQueueID = ""
							nc.editingQueueText = ""
						}
						return
					}

					prefix := ""
					if pos == 0 {
						prefix = "[next] "
					}
					ui.Text(c, prefix+it.Text).FontSize(Typography().BodySmall).SingleLine().Grow(1)
					if it.ID != "" {
						if pos > 0 {
							if compactButton(c.Key("qup:"+it.ID), "↑").Clicked() {
								bridge := NewChatBridge(s)
								s.dispatch(func() { _, _ = bridge.ReorderQueued(context.Background(), it.ID, pos-1) })
							}
						}
						if pos < len(items)-1 {
							if compactButton(c.Key("qdn:"+it.ID), "↓").Clicked() {
								bridge := NewChatBridge(s)
								s.dispatch(func() { _, _ = bridge.ReorderQueued(context.Background(), it.ID, pos+1) })
							}
						}
						if compactButton(c.Key("qedit-btn:"+it.ID), "Edit").Clicked() {
							nc.editingQueueID = it.ID
							nc.editingQueueText = it.Text
						}
						if compactButton(c.Key("qnow:"+it.ID), "Send now").Clicked() {
							bridge := NewChatBridge(s)
							s.dispatch(func() { _, _ = bridge.SendQueuedNow(context.Background(), it.ID) })
						}
						if compactButton(c.Key("qrm:"+it.ID), "×").Clicked() {
							bridge := NewChatBridge(s)
							s.dispatch(func() { _, _ = bridge.CancelQueuedItem(context.Background(), it.ID) })
						}
					}
				})
			}
		}
	})
}

func (s *Shell) openNativeSubagent(id string) {
	nc := &s.nativeChat
	nc.subagentOpen = true
	nc.subagentLoading = true
	nc.subagentErr = ""
	nc.subagentView = nil
	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		view, err := bridge.OpenSubagent(ctx, id)
		s.applyOnWindow(func() {
			nc.subagentLoading = false
			if err != nil {
				nc.subagentErr = err.Error()
				return
			}
			v := view
			nc.subagentView = &v
			if view.Error != "" {
				nc.subagentErr = view.Error
			}
		})
	})
}

func (s *Shell) renderNativeSubagentDrawer(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	tk := designTokens(t.Dark)
	sp := Spacing()
	nc := &s.nativeChat

	ui.Column(c).Width(380).FillHeight().Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Padding(sp.S, sp.M).AlignItems(ui.Center).Children(func() {
			title := "Sub-agent"
			if nc.subagentView != nil {
				if nc.subagentView.Subagent.Description != "" {
					title = nc.subagentView.Subagent.Description
				} else if nc.subagentView.Subagent.Type != "" {
					title = nc.subagentView.Subagent.Type
				}
			}
			ui.Text(c, title).FontSize(Typography().BodySmall).FontWeight(WeightSemibold).SingleLine().Grow(1)
			if compactButton(c.Key("sub-drawer-close"), "×").Clicked() {
				nc.subagentOpen = false
			}
		})
		switch {
		case nc.subagentLoading:
			loadingState(c, "Loading sub-agent…")
		case nc.subagentErr != "":
			ui.Column(c).Padding(sp.M).Children(func() {
				ui.Text(c, nc.subagentErr).FontSize(Typography().BodySmall).TextColor(tk.Danger)
			})
		case nc.subagentView != nil:
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).FillWidth().Padding(sp.S, sp.M).Gap(sp.S).Children(func() {
					for i, turn := range nc.subagentView.Turns {
						s.renderNativeChatTurn(c, state, "sub:"+nc.subagentView.Subagent.ID, turn, i, nil)
					}
				})
			})
		}
	})
}
