package nativeui

/**
 * [INPUT]: 依赖 ChatBridgeState、nativeChatState、chat_native_style.go、ui.List、ui/markdown、chat_native_composer.go、ChatBridge（Older/AnswerInteraction/Queue/ReviewChanges/OpenSubagent/LinkSession）
 * [OUTPUT]: Shell.nativeChatBody（1:1 复刻原 Web 样式的原生 MyGo Chat View + Dock + Composer + Sub-agent 只读抽屉）
 * [POS]: 桌面端 /workspace Chat 与 /history/{id} 详情页的原生 MyGo 表现层，1:1 对齐原 frontend/src/chat.css 与 markdown.css
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/thewei/solco/internal/chatsession"
)

const (
	nativeUserFoldLines    = 10
	nativeUserPreviewLines = 8
)

// nativeChatBody renders the complete native MyGo Chat surface styled 1:1 to
// the original Web chat.css / markdown.css (centered 748px reading column,
// tint2 borderless user bubbles, quiet inline Thinking/Tool disclosure folds,
// 15pt reading prose, tinted Changes cards, 14px Dock cards, and 24px pill
// Composer).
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
		nc.initialScrolledConv = ""
		nc.lastTurnCount = 0
		nc.scroll.Y = 0
		nc.scroll.MaxY = 0
		nc.closeComposerPopovers()
		nc.contextUsage = nil
		nc.contextUsageConv = ""
		nc.composerError = ""
	}
	newTurnsArrived := len(state.Turns) > nc.lastTurnCount && nc.lastTurnCount > 0
	if len(state.Turns) != nc.lastTurnCount {
		nc.lastTurnCount = len(state.Turns)
	}
	_ = newTurnsArrived

	t := c.Theme()
	st := chatStyleFor(t.Dark)

	ui.Row(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(st.Content).Children(func() {
		// Main chat column
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Children(func() {
			s.renderNativeChatTimeline(c, state, convID)
			if !state.ReadOnly {
				s.renderNativeChatDock(c, state)
				s.renderNativeChatComposer(c, state, false)
				popBottom := nc.composerBoxHeight
				if popBottom <= 0 {
					popBottom = 96
				}
				s.renderNativeChatComposerPopovers(c, state, false, popBottom+4)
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
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat

	if state.Loading && len(state.Turns) == 0 {
		loadingState(c, "Loading conversation…")
		return
	}
	if len(state.Turns) == 0 {
		ui.Column(c).Grow(1).Center().Padding(24).Gap(12).Children(func() {
			msg := "Start the conversation below."
			if state.Waiting || state.ConversationID == "" {
				msg = "Waiting for agent session…"
			}
			ui.Text(c, msg).FontSize(14).TextColor(st.Ink3)

			if len(state.LinkCandidates) > 0 {
				ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Or link a recent session:").FontSize(12.5).TextColor(st.Ink3)
					for _, cand := range state.LinkCandidates {
						candKey := cand.Key
						label := cand.Title
						if label == "" {
							label = cand.Key
						}
						btn := ui.Row(c.Key("link-cand:"+candKey)).Padding(5, 12).Radius(chatPillRadius).
							Background(st.Panel).Border(1, st.Hair2)
						if btn.Hovered() {
							btn.Background(st.Tint)
						}
						btn.Children(func() {
							ui.Text(c, label).FontSize(12.5).TextColor(st.Ink1).SingleLine()
						})
						if btn.Clicked() {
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
				btn := ui.Row(c.Key("empty-open-term")).Padding(6, 14).Radius(8).
					Background(st.Panel).Border(1, st.Hair2)
				if btn.Hovered() {
					btn.Background(st.Tint)
				}
				btn.Children(func() {
					ui.Text(c, "Open Terminal").FontSize(13).TextColor(st.Ink1)
				})
				if btn.Clicked() {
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
			ui.Row(c).FillWidth().Shrink(0).Padding(12, 0, 4, 0).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				olderBtn := ui.Row(c.Key("chat-older")).Padding(4, 14).Radius(chatPillRadius).
					Background(st.Panel).Border(1, st.Hair)
				fg := st.Ink3
				if olderBtn.Hovered() {
					olderBtn.Background(st.Tint)
					fg = st.Ink1
				}
				olderBtn.Children(func() {
					ui.Text(c, "Earlier Messages").FontSize(12).TextColor(fg).SingleLine()
				})
				if olderBtn.Clicked() {
					s.chatLoadOlder()
				}
				ui.Spacer(c)
			})
		}

		if len(state.Turns) <= 80 {
			atBottom := nc.scroll.MaxY <= 0 || nc.scroll.Y >= nc.scroll.MaxY-28
			if nc.initialScrolledConv != convID {
				nc.scroll.Y = math.MaxFloat32
				nc.initialScrolledConv = convID
			} else if atBottom {
				nc.scroll.Y = math.MaxFloat32
			}
			ui.Box(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
				ui.Scroll(c.Key("chat-scroll:"+convID)).Fill().TrackScroll(&nc.scroll).Children(func() {
					ui.Column(c).FillWidth().Padding(22, 0, 14, 0).Children(func() {
						chatCenteredCol(c, chatColPadX, func() {
							ui.Column(c).FillWidth().Children(func() {
								for i := range state.Turns {
									s.renderNativeChatTurn(c, state, convID, state.Turns[i], i, subMap)
								}
							})
						})
					})
				})
				if nc.scroll.MaxY > 80 && nc.scroll.Y < nc.scroll.MaxY-40 {
					if chatJumpLatestButton(c, st, "chat-scroll-latest").Clicked() {
						nc.scroll.ScrollTo(0, math.MaxFloat32, ui.Smooth)
					}
				}
			})
		} else {
			nc.list.FollowEnd = true
			if nc.initialScrolledConv != convID {
				nc.list.ScrollToEnd()
				nc.initialScrolledConv = convID
			}
			ui.Box(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
				ui.List(c, &nc.list, len(state.Turns), func(i int) {
					chatCenteredCol(c, chatColPadX, func() {
						s.renderNativeChatTurn(c, state, convID, state.Turns[i], i, subMap)
					})
				}).Fill().Padding(18, 0, 14, 0)
				if !nc.list.AtEnd() {
					if chatJumpLatestButton(c, st, "chat-list-latest").Clicked() {
						nc.list.ScrollToEnd()
					}
				}
			})
		}
	})
}

// chatJumpLatestSize is the diameter of the round "jump to latest" button.
const chatJumpLatestSize float32 = 30

// chatJumpLatestButton is the floating round arrow that returns a scrolled-up
// Chat to its newest message: icon only (the tooltip names it), pinned to the
// bottom-right of the scroll area. One owner for both the plain-scroll and the
// virtual-list paths.
func chatJumpLatestButton(c *ui.Context, st chatStyle, key string) ui.Element {
	btn := ui.Box(c.Key(key)).Absolute().Right(18).Bottom(10).ZIndex(10).
		Size(chatJumpLatestSize, chatJumpLatestSize).Center().Radius(chatJumpLatestSize/2).
		Background(st.Panel).Border(1, st.Hair2).
		Cursor(ui.CursorPointer).Role(ui.RoleButton).Label("Scroll to latest")
	if btn.Hovered() {
		btn.Background(st.Tint2)
	}
	btn.Transition(ui.ElementTransition{Colors: true, Duration: motionColor})
	btn.Children(func() {
		ui.Icon(c, iconArrowDown).Size(15, 15).TextColor(st.Ink1)
	})
	return tipped(c, btn, "Scroll to latest")
}

func (s *Shell) copyNativeChatText(key, text string) {
	if text == "" {
		return
	}
	mygo.Clipboard.WriteText(text)
	s.nativeChat.copiedKey = key
	s.nativeChat.copiedUntil = timeNow().Add(1500 * time.Millisecond)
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
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	isLast := turnIdx == len(state.Turns)-1

	bottomMargin := float32(14)
	if turn.User {
		bottomMargin = 10
	}

	turnCol := ui.Column(c.Key(fmt.Sprintf("turn:%s:%d", convID, turnIdx))).
		FillWidth().Padding(0, 0, bottomMargin, 0).Gap(4)

	turnCol.Children(func() {
		if turn.CompactedBefore {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Padding(12, 0, 6, 0).Children(func() {
				ui.Box(c).Grow(1).Height(1).Background(st.Hair2)
				ui.Text(c, "Context compacted").FontSize(12).TextColor(st.Ink4)
				ui.Box(c).Grow(1).Height(1).Background(st.Hair2)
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

			// Right-aligned tint2 borderless bubble (.turn.user .bubble)
			ui.Row(c).FillWidth().Children(func() {
				ui.Spacer(c)
				ui.Column(c).MaxWidth(580).Padding(9, 16).Gap(6).
					Radius(chatBubbleRadius).Background(st.Tint2).Children(func() {
					ui.Text(c, display).FontSize(15).TextColor(st.Ink1).Selectable()
					if foldable {
						lbl := fmt.Sprintf("Show all %d lines", len(lines))
						if expanded {
							lbl = "Show less"
						}
						foldBtn := ui.Row(c.Key("user-fold:"+expandKey)).Padding(2, 0).AlignItems(ui.Center)
						fg := st.Ink3
						if foldBtn.Hovered() {
							fg = st.Ink1
						}
						foldBtn.Children(func() {
							ui.Text(c, lbl).FontSize(12).TextColor(fg).SingleLine()
						})
						if foldBtn.Clicked() {
							nc.userExpanded[expandKey] = !expanded
						}
					}
				})
			})

			// Minimalist footer outside below the bubble (.turn.user .foot)
			if turnCol.Hovered() || isLast {
				copyKey := "u:" + expandKey
				copied := nc.copiedKey == copyKey && timeNow().Before(nc.copiedUntil)
				ui.Row(c).FillWidth().Height(26).AlignItems(ui.Center).Gap(2).Children(func() {
					ui.Spacer(c)
					ic := iconCopy
					if copied {
						ic = iconCheck
					}
					if chatIconBtn(c.Key("user-copy:"+expandKey), st, ic, 14, "Copy", false) {
						s.copyNativeChatText(copyKey, raw)
					}
					if !state.ReadOnly {
						if chatIconBtn(c.Key("user-reuse:"+expandKey), st, iconEdit, 14, "Reuse in composer", false) {
							nc.setDraft(convID, raw)
						}
					}
				})
			}
			return
		}

		// Assistant turn: chronological timeline segments with adjacent same-kind
		// aggregation, strictly separating Thinking and Tool calls (2026-12-01).
		segs := buildChatTurnSegments(turn, subMap)
		for segIdx, seg := range segs {
			switch seg.Kind {
			case "thinking":
				thinkText := strings.Join(seg.Thinking, "\n\n")
				partKey := fmt.Sprintf("thinking:%d", seg.At)
				open := s.chatTurnPartOpen(turnIdx, partKey)
				chatRunFold(c, st, fmt.Sprintf("think:%d:%d", turnIdx, segIdx), "Thinking", "", false, &open, func() {
					ui.Column(c).FillWidth().Gap(4).Selectable().Children(func() {
						ui.Text(c, thinkText).FontSize(13).TextColor(st.Ink2)
					})
				})
				s.setChatTurnPartOpen(turnIdx, partKey, open)

			case "tools":
				summary := chatToolGroupSummary(seg.Tools)
				errCount := 0
				for _, tool := range seg.Tools {
					if tool.IsError {
						errCount++
					}
				}
				meta := ""
				if errCount > 0 {
					meta = fmt.Sprintf("%d failed", errCount)
				}
				partKey := fmt.Sprintf("tools:%d", seg.At)
				open := s.chatTurnPartOpen(turnIdx, partKey)
				chatRunFold(c, st, fmt.Sprintf("tools:%d:%d", turnIdx, segIdx), summary, meta, errCount > 0, &open, func() {
					for idx, tool := range seg.Tools {
						tKey := fmt.Sprintf("%s:%d:%d:%d", convID, turnIdx, segIdx, idx)
						hasDetail := strings.TrimSpace(tool.Input) != "" || strings.TrimSpace(tool.Output) != ""
						detailOpen := nc.toolExpanded[tKey]

						preview := strings.TrimSpace(tool.Input)
						if nl := strings.IndexByte(preview, '\n'); nl >= 0 {
							preview = preview[:nl]
						}
						if len(preview) > 90 {
							preview = preview[:90] + "…"
						}

						trow := ui.Row(c.Key("trow:"+tKey)).FillWidth().MinHeight(25).
							Padding(2, 6).Gap(8).AlignItems(ui.Center).Radius(6)
						if hasDetail && trow.Hovered() {
							trow.Background(st.Tint)
						}
						verbColor := st.Ink2
						if tool.IsError {
							verbColor = st.Danger
						}
						trow.Children(func() {
							leadIcon := iconTerminal
							if tool.IsError {
								leadIcon = iconInfo
							}
							ui.Icon(c, leadIcon).Size(13, 13).TextColor(st.Ink3)
							ui.Text(c, tool.Name).FontSize(13).FontWeight(WeightMedium).TextColor(verbColor).SingleLine()
							if preview != "" {
								ui.Text(c, preview).FontSize(12.5).TextColor(st.Ink3).SingleLine().Grow(1)
							} else {
								ui.Spacer(c)
							}
							if tool.IsError {
								ui.Text(c, "failed").FontSize(12).TextColor(st.Danger).SingleLine()
							}
						})
						if hasDetail && trow.Clicked() {
							nc.toolExpanded[tKey] = !detailOpen
							detailOpen = !detailOpen
						}

						if hasDetail && detailOpen {
							ui.Column(c.Key("tdet:"+tKey)).FillWidth().Padding(2, 0, 6, 22).Gap(6).Transition(disclosureMotion).Children(func() {
								if strings.TrimSpace(tool.Input) != "" {
									ui.Column(c).FillWidth().Padding(8, 10).Radius(8).
										Background(st.Tint).Border(1, st.Hair).Selectable().Children(func() {
										ui.Text(c, strings.TrimSpace(tool.Input)).
											FontSize(11.5).Font(gdCodeFont()).TextColor(st.Ink2)
									})
								}
								if strings.TrimSpace(tool.Output) != "" {
									outColor := st.Ink2
									if tool.IsError {
										outColor = st.Danger
									}
									ui.Column(c).FillWidth().Padding(8, 10).Radius(8).
										Background(st.Tint).Border(1, st.Hair).Selectable().Children(func() {
										ui.Text(c, strings.TrimSpace(tool.Output)).
											FontSize(11.5).Font(gdCodeFont()).TextColor(outColor)
									})
								}
							})
						}
					}
				})
				s.setChatTurnPartOpen(turnIdx, partKey, open)

			case "agents":
				ui.Column(c.Key(fmt.Sprintf("subgrp:%d:%d", turnIdx, segIdx))).FillWidth().Gap(6).Padding(0, 0, 6, 0).Children(func() {
					for _, subID := range seg.SubagentIDs {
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
						row := ui.Row(c.Key("subcard:"+id)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
							Radius(chatChangesRadius).Background(st.Panel).Border(1, st.Hair)
						if row.Hovered() {
							row.Background(st.Tint)
						}
						row.Children(func() {
							ui.Icon(c, iconAgent).Size(14, 14).TextColor(st.Ink3)
							ui.Text(c, title).FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine().Grow(1)
							ui.Text(c, fmt.Sprintf("%s · %d tools", sub.Status, sub.ToolCalls)).
								FontSize(12).TextColor(st.Ink3).SingleLine()
							ui.Icon(c, iconChevron).Size(13, 13).TextColor(st.Ink3)
						})
						if row.Clicked() {
							s.openNativeSubagent(id)
						}
					}
				})

			case "text":
				if seg.Text != "" {
					opts := nc.markdownOptions(t, state.SerifProse)
					markdown.View(c.Key(fmt.Sprintf("md:%s:%d:%d", convID, turnIdx, segIdx)), seg.Text, opts)
				}
			}
		}

		if turn.Failed {
			ui.Row(c).Padding(6, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconInfo).Size(14, 14).TextColor(st.Danger)
				ui.Text(c, "Stopped").FontSize(13).TextColor(st.Danger)
			})
		}

		// Turn Changes card (.changes)
		if len(turn.Changes) > 0 {
			ui.Column(c).FillWidth().Padding(10, 0, 0, 0).Children(func() {
				ui.Column(c).FillWidth().Radius(chatChangesRadius).Background(st.Panel).Border(1, st.Hair).Children(func() {
					// Tinted header (.chead)
					ui.Row(c).FillWidth().Padding(8, 8, 8, 12).Gap(8).AlignItems(ui.Center).Background(st.Tint).Children(func() {
						ui.Icon(c, iconFileDiff).Size(14, 14).TextColor(st.Ink3)
						ui.Text(c, "Changes").FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine()
						ui.Text(c, fmt.Sprintf("%d", len(turn.Changes))).FontSize(12.5).TextColor(st.Ink3).SingleLine()
						ui.Spacer(c)
						if state.CanReview {
							revBtn := ui.Row(c.Key(fmt.Sprintf("review-all:%d", turnIdx))).
								Height(26).Padding(0, 10).AlignItems(ui.Center).Radius(8).Border(1, st.Hair2)
							if revBtn.Hovered() {
								revBtn.Background(st.Tint2)
							}
							revBtn.Children(func() {
								ui.Text(c, "Review changes").FontSize(12.5).TextColor(st.Ink1).SingleLine()
							})
							if revBtn.Clicked() {
								bridge := NewChatBridge(s)
								s.dispatch(func() { _ = bridge.ReviewChanges(context.Background(), "") })
							}
						}
					})

					// File rows (.crow)
					for _, ch := range turn.Changes {
						path := ch.Path
						ui.Box(c).FillWidth().Height(1).Background(st.Hair)
						crow := ui.Row(c.Key(fmt.Sprintf("chg:%d:%s", turnIdx, path))).
							FillWidth().Padding(6, 12).AlignItems(ui.Center).Gap(10)
						if state.CanReview && crow.Hovered() {
							crow.Background(st.Tint)
						}
						crow.Children(func() {
							ui.Text(c, path).FontSize(13).TextColor(st.Ink2).SingleLine().Grow(1)
							if ch.Counted {
								ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
									if ch.Additions > 0 {
										ui.Text(c, fmt.Sprintf("+%d", ch.Additions)).FontSize(12).TextColor(st.Ok).SingleLine()
									}
									if ch.Deletions > 0 {
										ui.Text(c, fmt.Sprintf("−%d", ch.Deletions)).FontSize(12).TextColor(st.Danger).SingleLine()
									}
								})
							}
						})
						if state.CanReview && crow.Clicked() {
							bridge := NewChatBridge(s)
							s.dispatch(func() { _ = bridge.ReviewChanges(context.Background(), path) })
						}
					}
				})
			})
		}

		// Minimalist assistant footer (.foot)
		prose := strings.TrimSpace(turn.Narration)
		if prose == "" {
			prose = strings.TrimSpace(turn.Text)
		}
		if prose != "" && (turnCol.Hovered() || isLast) {
			copyKey := fmt.Sprintf("a:%s:%d", convID, turnIdx)
			copied := nc.copiedKey == copyKey && timeNow().Before(nc.copiedUntil)
			ui.Row(c).FillWidth().Height(26).AlignItems(ui.Center).Gap(2).Children(func() {
				ic := iconCopy
				if copied {
					ic = iconCheck
				}
				if chatIconBtn(c.Key("asst-copy:"+copyKey), st, ic, 14, "Copy", false) {
					s.copyNativeChatText(copyKey, prose)
				}
				if !state.ReadOnly {
					if chatIconBtn(c.Key("asst-quote:"+copyKey), st, iconEdit, 14, "Quote in composer", false) {
						quoted := formatQuotedReply(prose)
						cur := nc.draftFor(convID)
						if cur != "" && !strings.HasSuffix(cur, "\n") {
							cur += "\n"
						}
						nc.setDraft(convID, cur+quoted)
					}
				}
			})
		}
	})
}

func (s *Shell) renderNativeChatDock(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat

	hasTasks := state.Plan != nil && len(state.Plan.Items) > 0
	hasInteraction := len(state.Interactions) > 0
	hasQueue := len(state.QueuedItems) > 0
	showBlocked := !state.Draft && state.Disposition == "terminal" && !hasInteraction
	isWorking := state.Disposition == "queue" || state.EchoPending

	if state.Outcome == "" && !hasTasks && !hasInteraction && !showBlocked && !hasQueue && !isWorking {
		return
	}

	chatCenteredCol(c, chatColPadX, func() {
		ui.Column(c).FillWidth().Padding(0, 0, 2, 0).Gap(8).Children(func() {
			if state.Outcome != "" {
				ui.Row(c).FillWidth().Padding(6, 10).Radius(8).Background(st.DangerBg).Children(func() {
					ui.Text(c, state.Outcome).FontSize(12).TextColor(st.Danger)
				})
			}

			// Tasks tray (.tasks) — 1:1 Web dock.tsx & chat.css
			if hasTasks && state.Plan != nil {
				done := 0
				counted := 0
				curText := ""
				for _, item := range state.Plan.Items {
					if item.Status != "dropped" {
						counted++
					}
					if item.Status == "completed" || item.Status == "done" {
						done++
					} else if item.Status == "active" || item.Status == "in_progress" {
						curText = item.Text
					} else if curText == "" && item.Status != "dropped" {
						curText = item.Text
					}
				}
				finished := counted > 0 && done >= counted
				if finished {
					curText = "All done"
				}
				ui.Column(c.Key("dock-tasks")).FillWidth().Clip().
					Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2).Children(func() {
					head := ui.Row(c.Key("dock-tasks-head")).FillWidth().
						Padding(9, 12).Gap(8).AlignItems(ui.Center)
					if head.Hovered() {
						head.Background(st.Tint)
					}
					chev := iconChevron
					if nc.tasksOpen {
						chev = iconChevronDown
					}
					head.Children(func() {
						ui.Icon(c, iconTask).Size(15, 15).TextColor(st.Ink3)
						ui.Text(c, "Tasks").FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine()
						ui.Text(c, fmt.Sprintf("%d/%d", done, counted)).
							FontSize(12).TextColor(st.Ink3).SingleLine()
						if !nc.tasksOpen && curText != "" {
							curColor := st.Ink2
							if finished {
								curColor = st.Ink3
							}
							ui.Text(c, curText).FontSize(12.5).TextColor(curColor).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						} else {
							ui.Spacer(c)
						}
						ui.Icon(c, chev).Size(13, 13).TextColor(st.Ink3)
					})
					if head.Clicked() {
						nc.tasksOpen = !nc.tasksOpen
					}
					if nc.tasksOpen {
						ui.Box(c).FillWidth().Height(1).Background(st.Hair)
						ui.Scroll(c.Key("dock-tasks-scroll")).FillWidth().MaxHeight(240).Children(func() {
							ui.Column(c).FillWidth().Padding(4, 12, 10, 12).Gap(2).Children(func() {
								lastPhase := ""
								for idx, item := range state.Plan.Items {
									if item.Phase != "" && item.Phase != lastPhase {
										lastPhase = item.Phase
										ui.Row(c.Key(fmt.Sprintf("tphase:%d", idx))).FillWidth().Padding(8, 0, 2, 28).Children(func() {
											ui.Text(c, item.Phase).FontSize(11).FontWeight(WeightMedium).TextColor(st.Ink3).SingleLine()
										})
									}
									fg := st.Ink1
									switch item.Status {
									case "done", "completed":
										fg = st.Ink3
									case "dropped":
										fg = st.Ink4
									case "pending", "blocked":
										fg = st.Ink2
									}
									ui.Row(c.Key(fmt.Sprintf("titem:%d", idx))).FillWidth().Padding(4, 0).Gap(10).AlignItems(ui.Start).Children(func() {
										chatTaskGlyph(c, st, item.Status)
										ui.Text(c, item.Text).FontSize(13).LineHeight(1.5).TextColor(fg).Grow(1).MinWidth(0)
									})
								}
								if len(state.Subagents) > 0 {
									ui.Row(c).FillWidth().Padding(8, 0, 2, 28).Children(func() {
										ui.Text(c, "Sub-agents").FontSize(11).FontWeight(WeightMedium).TextColor(st.Ink3).SingleLine()
									})
									start := 0
									if len(state.Subagents) > 8 {
										start = len(state.Subagents) - 8
									}
									for _, sub := range state.Subagents[start:] {
										subID := sub.ID
										subTitle := sub.Description
										if subTitle == "" {
											subTitle = sub.Type
										}
										if subTitle == "" {
											subTitle = sub.Provider
										}
										subRow := ui.Row(c.Key("tsub:"+subID)).FillWidth().Padding(4, 6).Gap(8).AlignItems(ui.Center).Radius(6)
										if subRow.Hovered() {
											subRow.Background(st.Tint)
										}
										subRow.Children(func() {
											ui.Icon(c, iconAgent).Size(13, 13).TextColor(st.Ink3)
											ui.Text(c, subTitle).FontSize(12.5).TextColor(st.Ink1).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
											ui.Text(c, sub.Status).FontSize(11.5).TextColor(st.Ink3).SingleLine()
										})
										if subRow.Clicked() {
											s.openNativeSubagent(subID)
										}
									}
								}
							})
						})
					}
				})
			}

			// Interaction card (.ask)
			if hasInteraction {
				s.renderNativeInteractionCard(c, state.Interactions[0])
			}

			// Blocked card (.ask.blocked)
			if showBlocked {
				reason := state.TerminalReason
				if reason == "" {
					reason = "Agent needs attention in Terminal"
				}
				ui.Row(c).FillWidth().Padding(10, 14).AlignItems(ui.Center).Gap(10).
					Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2).Children(func() {
					ui.Icon(c, iconTerminal).Size(14, 14).TextColor(st.Warn)
					ui.Text(c, reason).FontSize(13).TextColor(st.Ink2).Grow(1)
					goBtn := ui.Row(c.Key("dock-open-term")).Padding(4, 11).Radius(8).Border(1, st.Hair2)
					if goBtn.Hovered() {
						goBtn.Background(st.Tint)
					}
					goBtn.Children(func() {
						ui.Text(c, "Open Terminal").FontSize(12).TextColor(st.Ink1).SingleLine()
					})
					if goBtn.Clicked() {
						s.showSurface(WorkspaceSurfaceTerminal)
					}
				})
			}

			// Queued message stack (.queueCard)
			if hasQueue {
				s.renderNativeQueueCard(c, state)
			}

			if isWorking {
				ui.Row(c).Padding(0, 4).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Working…").FontSize(12).TextColor(st.Ink3)
				})
			}
		})
	})
}

func (s *Shell) renderNativeInteractionCard(c *ui.Context, card ChatBridgeInteraction) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	nc.ensureMaps()

	ui.Column(c.Key("interaction:"+card.ID)).FillWidth().Padding(12, 14).Gap(8).
		Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2).Children(func() {
		// Header (.ah)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			title := card.Header
			if title == "" {
				if card.Kind == "permission" {
					title = "Permission required"
				} else {
					title = "Question"
				}
			}
			ui.Row(c).Padding(1, 8).Radius(chatPillRadius).Background(st.Tint2).Children(func() {
				ui.Text(c, title).FontSize(11).FontWeight(WeightMedium).TextColor(st.Ink2).SingleLine()
			})
			ui.Spacer(c)
			if card.Progress != "" {
				ui.Text(c, "Question "+card.Progress).FontSize(11.5).TextColor(st.Ink3)
			}
		})

		if card.Prompt != "" {
			ui.Text(c, card.Prompt).FontSize(15).FontWeight(WeightMedium).TextColor(st.Ink1)
		}

		if nc.textAnswerID == card.ID && nc.textAnswerOption != "" {
			val := nc.textAnswerValue
			textField(c.Key("int-text:"+card.ID), &val).FillWidth().Placeholder(nc.textAnswerOption).Label("Answer")
			nc.textAnswerValue = val
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				cancelBtn := ui.Row(c.Key("int-text-cancel")).Padding(4, 12).Radius(8).Border(1, st.Hair2)
				if cancelBtn.Hovered() {
					cancelBtn.Background(st.Tint)
				}
				cancelBtn.Children(func() {
					ui.Text(c, "Cancel").FontSize(12).TextColor(st.Ink1)
				})
				if cancelBtn.Clicked() {
					nc.textAnswerID = ""
					nc.textAnswerOption = ""
					nc.textAnswerValue = ""
				}

				disabled := strings.TrimSpace(nc.textAnswerValue) == ""
				sendBg := st.Ink1
				if disabled {
					sendBg = st.SendDisabledBg
				}
				sendBtn := ui.Row(c.Key("int-text-send")).Padding(4, 12).Radius(8).Background(sendBg)
				sendBtn.Children(func() {
					ui.Text(c, "Send").FontSize(12).TextColor(st.Panel)
				})
				if !disabled && sendBtn.Clicked() {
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

		ui.Column(c).FillWidth().Gap(2).Children(func() {
			for idx, opt := range card.Options {
				option := opt
				picked := picks[option]
				optRow := ui.Row(c.Key(fmt.Sprintf("int-opt:%s:%d", card.ID, idx))).
					FillWidth().Padding(8, 10).Gap(10).AlignItems(ui.Center).Radius(10)
				if optRow.Hovered() {
					optRow.Background(st.Tint)
				}
				optRow.Children(func() {
					if card.Multi {
						boxBg := ui.Transparent
						boxBorder := st.Hair2
						if picked {
							boxBg = st.Ink1
							boxBorder = st.Ink1
						}
						ui.Row(c).Width(16).Height(16).Radius(5).Center().
							Background(boxBg).Border(1, boxBorder).Children(func() {
							if picked {
								ui.Icon(c, iconCheck).Size(11, 11).TextColor(st.Panel)
							}
						})
					} else {
						ui.Row(c).MinWidth(18).Padding(1, 5).Radius(5).Center().Border(1, st.Hair2).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", idx+1)).FontSize(11).Font(gdCodeFont()).TextColor(st.Ink3)
						})
					}
					ui.Text(c, option).FontSize(13.5).FontWeight(WeightMedium).TextColor(st.Ink1).Grow(1)
				})
				if optRow.Clicked() {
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
				ui.Row(c).FillWidth().Padding(6, 4, 0, 0).Children(func() {
					ui.Spacer(c)
					disabled := len(chosen) == 0
					bg := st.Ink1
					if disabled {
						bg = st.SendDisabledBg
					}
					subBtn := ui.Row(c.Key("int-multi-submit:"+card.ID)).Padding(5, 14).Radius(8).Background(bg)
					subBtn.Children(func() {
						ui.Text(c, fmt.Sprintf("Submit (%d)", len(chosen))).FontSize(12.5).TextColor(st.Panel)
					})
					if !disabled && subBtn.Clicked() {
						delete(nc.multiPicks, card.ID)
						bridge := NewChatBridge(s)
						s.dispatch(func() {
							ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
							defer cancel()
							_, _ = bridge.AnswerInteractionMulti(ctx, card.ID, chosen)
						})
					}
				})
			}
		})
	})
}

func (s *Shell) renderNativeQueueCard(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	items := state.QueuedItems

	ui.Column(c).FillWidth().Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			headBtn := ui.Row(c.Key("queue-toggle")).Grow(1).MinWidth(0).
				Padding(7, 12).Gap(8).AlignItems(ui.Center)
			if headBtn.Hovered() {
				headBtn.Background(st.Tint)
			}
			chev := iconChevron
			if nc.queueOpen {
				chev = iconChevronDown
			}
			headBtn.Children(func() {
				ui.Row(c).MinWidth(18).Height(18).Padding(0, 5).Radius(9).Center().Background(st.Tint2).Children(func() {
					ui.Text(c, fmt.Sprintf("%d", len(items))).FontSize(11).TextColor(st.Ink2).SingleLine()
				})
				ui.Text(c, "Queued").FontSize(12.5).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine()
				if !nc.queueOpen && len(items) > 0 {
					ui.Text(c, items[len(items)-1].Text).FontSize(12.5).TextColor(st.Ink3).SingleLine().Grow(1)
				} else {
					ui.Spacer(c)
				}
				ui.Icon(c, chev).Size(13, 13).TextColor(st.Ink3)
			})
			if headBtn.Clicked() {
				nc.queueOpen = !nc.queueOpen
			}

			clearBtn := ui.Row(c.Key("queue-clear")).Padding(2, 10).Radius(6).Border(1, st.Hair2)
			if clearBtn.Hovered() {
				clearBtn.Background(st.Tint)
			}
			clearBtn.Children(func() {
				ui.Text(c, "Clear all").FontSize(12).TextColor(st.Ink1).SingleLine()
			})
			if clearBtn.Clicked() {
				s.cancelChatFollowUp()
			}
			ui.Box(c).Width(10)
		})

		if nc.queueOpen {
			ui.Scroll(c.Key("queue-list-scroll")).FillWidth().MaxHeight(200).Children(func() {
				ui.Column(c).FillWidth().Padding(0, 6, 6, 6).Gap(2).Children(func() {
					for idx, item := range items {
					it := item
					pos := idx
					qRow := ui.Row(c.Key("qrow:"+it.ID)).FillWidth().Padding(4, 6).Gap(6).AlignItems(ui.Center).Radius(8)
					if qRow.Hovered() {
						qRow.Background(st.Tint)
					}
					qRow.Children(func() {
						if nc.editingQueueID == it.ID && it.ID != "" {
							val := nc.editingQueueText
							textField(c.Key("qedit:"+it.ID), &val).Grow(1).Label("Edit queued message")
							nc.editingQueueText = val
							if chatIconBtn(c.Key("qsave:"+it.ID), st, iconCheck, 13, "Save", false) {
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
							if chatIconBtn(c.Key("qcancel-edit:"+it.ID), st, iconClose, 13, "Cancel", false) {
								nc.editingQueueID = ""
								nc.editingQueueText = ""
							}
							return
						}

						if pos == 0 {
							ui.Row(c).Padding(1, 7).Radius(9).Border(1, st.Hair2).Children(func() {
								ui.Text(c, "next").FontSize(10.5).TextColor(st.Ink2).SingleLine()
							})
						}
						ui.Text(c, it.Text).FontSize(12.5).TextColor(st.Ink1).SingleLine().Grow(1)
						if it.ID != "" {
							if pos > 0 {
								if chatIconBtn(c.Key("qup:"+it.ID), st, iconArrowUp, 12, "Move up", false) {
									bridge := NewChatBridge(s)
									s.dispatch(func() { _, _ = bridge.ReorderQueued(context.Background(), it.ID, pos-1) })
								}
							}
							if pos < len(items)-1 {
								if chatIconBtn(c.Key("qdn:"+it.ID), st, iconArrowDown, 12, "Move down", false) {
									bridge := NewChatBridge(s)
									s.dispatch(func() { _, _ = bridge.ReorderQueued(context.Background(), it.ID, pos+1) })
								}
							}
							if chatIconBtn(c.Key("qedit-btn:"+it.ID), st, iconEdit, 12, "Edit", false) {
								nc.editingQueueID = it.ID
								nc.editingQueueText = it.Text
							}
							if chatIconBtn(c.Key("qnow:"+it.ID), st, iconPlay, 12, "Send now", false) {
								bridge := NewChatBridge(s)
								s.dispatch(func() { _, _ = bridge.SendQueuedNow(context.Background(), it.ID) })
							}
							if chatIconBtn(c.Key("qrm:"+it.ID), st, iconClose, 12, "Remove", false) {
								bridge := NewChatBridge(s)
								s.dispatch(func() { _, _ = bridge.CancelQueuedItem(context.Background(), it.ID) })
							}
						}
					})
				}
				})
			})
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
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat

	ui.Row(c).Width(420).FillHeight().Children(func() {
		ui.Box(c).Width(1).FillHeight().Background(st.Hair)
		ui.Column(c).Grow(1).FillHeight().Background(st.Content).Children(func() {
			ui.Row(c).FillWidth().Padding(10, 14).AlignItems(ui.Center).Gap(8).Children(func() {
				title := "Sub-agent"
				if nc.subagentView != nil {
					if nc.subagentView.Subagent.Description != "" {
						title = nc.subagentView.Subagent.Description
					} else if nc.subagentView.Subagent.Type != "" {
						title = nc.subagentView.Subagent.Type
					}
				}
				ui.Icon(c, iconAgent).Size(14, 14).TextColor(st.Ink3)
				ui.Text(c, title).FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine().Grow(1)
				if chatIconBtn(c.Key("sub-drawer-close"), st, iconClose, 14, "Close", false) {
					nc.subagentOpen = false
				}
			})
			ui.Box(c).FillWidth().Height(1).Background(st.Hair)
			switch {
			case nc.subagentLoading:
				loadingState(c, "Loading sub-agent…")
			case nc.subagentErr != "":
				ui.Column(c).Padding(16).Children(func() {
					ui.Text(c, nc.subagentErr).FontSize(13).TextColor(st.Danger)
				})
			case nc.subagentView != nil:
				ui.Scroll(c).Grow(1).Children(func() {
					ui.Column(c).FillWidth().Padding(16, 16).Children(func() {
						for i, turn := range nc.subagentView.Turns {
							s.renderNativeChatTurn(c, state, "sub:"+nc.subagentView.Subagent.ID, turn, i, nil)
						}
					})
				})
			}
		})
	})
}
