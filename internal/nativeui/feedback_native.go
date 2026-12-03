package nativeui

/**
 * [INPUT]: 依赖 FeedbackBridge（Snapshot/Answer/End/DeleteThreads/OpenProject）、ui/markdown、controls.go 统一控件
 * [OUTPUT]: nativeFeedbackState、Shell.nativeFeedbackPage（/feedback 原生 MyGo 收件箱：左侧线程搜索与列表，右侧时间线与单选/多选/文本作答表单）
 * [POS]: 桌面端 /feedback 的原生 MyGo 表现层，替代 frontend/src/feedback/FeedbackPage.tsx WebView；broker 仍为唯一数据所有者
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/thewei/solco/internal/feedback"
)

const nativeFeedbackPollGap = 3 * time.Second

type nativeFeedbackState struct {
	view      *FeedbackView
	selected  string
	query     string
	lastQuery string
	loading   bool
	lastPoll  time.Time
	errMsg    string
	submitting bool

	// Per-ask, per-question draft answers: askID -> questionID -> Answer
	drafts map[string]map[string]feedback.Answer
}

func (nf *nativeFeedbackState) ensureDrafts() {
	if nf.drafts == nil {
		nf.drafts = map[string]map[string]feedback.Answer{}
	}
}

func (nf *nativeFeedbackState) answerFor(askID, qID string) feedback.Answer {
	nf.ensureDrafts()
	if nf.drafts[askID] == nil {
		nf.drafts[askID] = map[string]feedback.Answer{}
	}
	return nf.drafts[askID][qID]
}

func (nf *nativeFeedbackState) setAnswer(askID, qID string, ans feedback.Answer) {
	nf.ensureDrafts()
	if nf.drafts[askID] == nil {
		nf.drafts[askID] = map[string]feedback.Answer{}
	}
	nf.drafts[askID][qID] = ans
}

func (s *Shell) refreshNativeFeedback(force bool) {
	nf := &s.feedback.native
	if nf.loading {
		return
	}
	now := timeNow()
	if !force && nf.lastQuery == nf.query && !nf.lastPoll.IsZero() && now.Sub(nf.lastPoll) < nativeFeedbackPollGap {
		return
	}
	nf.loading = true
	nf.lastPoll = now
	nf.lastQuery = nf.query
	sel := nf.selected
	q := nf.query
	bridge := NewFeedbackBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), feedbackCallTimeout)
		defer cancel()
		view, err := bridge.Snapshot(ctx, sel, q)
		s.applyOnWindow(func() {
			nf.loading = false
			if err != nil {
				nf.errMsg = err.Error()
				return
			}
			nf.errMsg = ""
			v := view
			nf.view = &v
			if v.Focus != nil && v.Focus.Thread != "" {
				nf.selected = v.Focus.Thread
			} else if nf.selected == "" && v.Selected != "" {
				nf.selected = v.Selected
			}
			s.feedback.current = nf.selected
		})
	})
}

func (s *Shell) nativeFeedbackPage(c *ui.Context) {
	s.refreshNativeFeedback(false)
	nf := &s.feedback.native
	t := c.Theme()

	if nf.view == nil {
		if nf.errMsg != "" {
			emptyState(c, "Couldn't load Feedback", nf.errMsg)
			return
		}
		loadingState(c, "Loading Feedback…")
		return
	}

	view := nf.view
	if !view.Online && len(view.Threads) == 0 {
		emptyState(c, "Feedback service is offline", "The local feedback broker is not running yet.")
		return
	}

	cst := chatStyleFor(t.Dark)

	ui.Row(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(cst.Content).Children(func() {
		// Left thread list column (320px, right hairline)
		ui.Row(c).Width(320).FillHeight().Children(func() {
			ui.Column(c).Grow(1).FillHeight().Background(cst.Content).Children(func() {
				ui.Column(c).FillWidth().Shrink(0).Padding(12, 12, 8, 12).Gap(8).Children(func() {
					q := nf.query
					searchField(c.Key("fb-search"), &q).FillWidth().Placeholder("Search threads…")
					if q != nf.query {
						nf.query = q
						s.refreshNativeFeedback(true)
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("%d threads · %d waiting", len(view.Threads), view.Waiting)).
							FontSize(11.5).TextColor(cst.Ink3).Grow(1)
						if chatIconBtn(c.Key("fb-refresh"), cst, iconRefresh, 13, "Refresh", false) {
							s.refreshNativeFeedback(true)
						}
					})
				})

				if len(view.Threads) == 0 {
					emptyState(c, "No threads", "Questions from external Agents appear here.")
					return
				}

				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(2, 8, 12, 8).Gap(2).Children(func() {
						for _, th := range view.Threads {
							thread := th
							active := nf.selected == thread.ID
							row := ui.Column(c.Key("fb-th:"+thread.ID)).FillWidth().Padding(8, 10).Gap(3).Radius(8)
							if active {
								row.Background(cst.Tint2)
							} else if row.Hovered() {
								row.Background(cst.Tint)
							}
							row.Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Text(c, thread.Title).FontSize(13).FontWeight(WeightMedium).TextColor(cst.Ink1).SingleLine().Grow(1)
									if thread.Waiting > 0 {
										ui.Row(c).Padding(1, 6).Radius(chatPillRadius).Background(cst.AccentSoft).Children(func() {
											ui.Text(c, fmt.Sprintf("%d", thread.Waiting)).FontSize(11).FontWeight(WeightMedium).TextColor(cst.Accent).SingleLine()
										})
									}
								})
								meta := strings.TrimSpace(strings.Join(nonEmptyStrings([]string{thread.Project, thread.Client}), " · "))
								if meta != "" {
									ui.Text(c, meta).FontSize(11.5).TextColor(cst.Ink3).SingleLine()
								}
							})
							if row.Clicked() && nf.selected != thread.ID {
								nf.selected = thread.ID
								s.feedback.current = thread.ID
								s.refreshNativeFeedback(true)
							}
						}
					})
				})
			})
			ui.Box(c).Width(1).FillHeight().Background(cst.Hair)
		})

		// Right thread detail timeline
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Children(func() {
			if nf.errMsg != "" {
				chatCenteredCol(c, chatColPadX, func() {
					ui.Row(c).FillWidth().Padding(8, 12).Radius(8).Background(cst.DangerBg).Children(func() {
						ui.Text(c, nf.errMsg).FontSize(12).TextColor(cst.Danger)
					})
				})
			}
			if view.Detail == nil {
				emptyState(c, "Select a thread", "Choose a Feedback thread on the left to inspect or reply.")
				return
			}
			s.renderNativeFeedbackThread(c, view, view.Detail)
		})
	})
}

func (s *Shell) renderNativeFeedbackThread(c *ui.Context, view *FeedbackView, detail *feedback.Thread) {
	t := c.Theme()
	cst := chatStyleFor(t.Dark)
	nf := &s.feedback.native
	mdOpts := s.nativeChat.markdownOptions(t, false)

	// Header with bottom hairline
	ui.Column(c).FillWidth().Shrink(0).Background(cst.Content).Children(func() {
		ui.Row(c).FillWidth().Padding(10, 20).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, detail.Title).FontSize(14).FontWeight(WeightMedium).TextColor(cst.Ink1).SingleLine()
				meta := strings.Join(nonEmptyStrings([]string{detail.Project, detail.Branch, detail.Client}), " · ")
				if meta != "" {
					ui.Text(c, meta).FontSize(11.5).TextColor(cst.Ink3).SingleLine()
				}
			})
			if view.CanOpenGit && detail.ProjectRoot != "" {
				gitBtn := ui.Row(c.Key("fb-open-git:"+detail.ID)).Padding(5, 11).Radius(8).Border(1, cst.Hair2)
				if gitBtn.Hovered() {
					gitBtn.Background(cst.Tint)
				}
				gitBtn.Children(func() {
					ui.Text(c, "Open in Solco Git").FontSize(12).TextColor(cst.Ink1).SingleLine()
				})
				if gitBtn.Clicked() {
					bridge := NewFeedbackBridge(s)
					id := detail.ID
					s.dispatch(func() { _ = bridge.OpenProject(context.Background(), id, "git") })
				}
			}
			if view.CanManage && detail.Waiting == 0 {
				delBtn := ui.Row(c.Key("fb-del:"+detail.ID)).Padding(5, 11).Radius(8).Border(1, cst.Hair2)
				if delBtn.Hovered() {
					delBtn.Background(cst.DangerBg)
				}
				delBtn.Children(func() {
					ui.Text(c, "Delete").FontSize(12).TextColor(cst.Danger).SingleLine()
				})
				if delBtn.Clicked() {
					bridge := NewFeedbackBridge(s)
					id := detail.ID
					s.dispatch(func() {
						_, err := bridge.DeleteThreads(context.Background(), []string{id})
						s.applyOnWindow(func() {
							if err != nil {
								nf.errMsg = err.Error()
								return
							}
							if nf.selected == id {
								nf.selected = ""
							}
							s.refreshNativeFeedback(true)
						})
					})
				}
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(cst.Hair)
	})

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(20, 0, 24, 0).Children(func() {
			chatCenteredCol(c, chatColPadX, func() {
				ui.Column(c).FillWidth().Gap(16).Children(func() {
					if strings.TrimSpace(detail.Task) != "" {
						ui.Column(c).FillWidth().Padding(12, 14).Gap(6).
							Radius(12).Background(cst.Tint).Border(1, cst.Hair).Children(func() {
							ui.Text(c, "Task").FontSize(11.5).FontWeight(WeightMedium).TextColor(cst.Ink3)
							markdown.View(c.Key("fb-task:"+detail.ID), detail.Task, mdOpts)
						})
					}

					for _, askPtr := range detail.Asks {
						if askPtr == nil {
							continue
						}
						s.renderNativeFeedbackAsk(c, askPtr, mdOpts)
					}
				})
			})
		})
	})
}

func (s *Shell) renderNativeFeedbackAsk(c *ui.Context, ask *feedback.Ask, mdOpts *markdown.Options) {
	t := c.Theme()
	cst := chatStyleFor(t.Dark)
	nf := &s.feedback.native
	canAnswer := ask.State == feedback.StatePending || ask.State == feedback.StateExpired

	// Answered / Ended asks read like the Chat timeline: Agent prose + right-aligned user tint2 bubbles
	if !canAnswer {
		ui.Column(c.Key("fb-ask:"+ask.ID)).FillWidth().Gap(10).Children(func() {
			if strings.TrimSpace(ask.Description) != "" {
				markdown.View(c.Key("fb-desc:"+ask.ID), ask.Description, mdOpts)
			}
			for _, q := range ask.Questions {
				ans := ask.Answers[q.ID]
				parts := append([]string{}, ans.Selected...)
				if strings.TrimSpace(ans.Custom) != "" {
					parts = append(parts, ans.Custom)
				}
				val := strings.Join(parts, ", ")
				if val == "" {
					val = "—"
				}
				ui.Column(c.Key("fb-ans:"+ask.ID+":"+q.ID)).FillWidth().Gap(6).Children(func() {
					ui.Text(c, q.Text).FontSize(13).TextColor(cst.Ink3)
					ui.Row(c).FillWidth().Children(func() {
						ui.Spacer(c)
						ui.Column(c).MaxWidth(580).Padding(9, 16).Radius(chatBubbleRadius).Background(cst.Tint2).Children(func() {
							ui.Text(c, val).FontSize(15).TextColor(cst.Ink1)
						})
					})
				})
			}
		})
		return
	}

	// Waiting / Expired ask: .ask card (14px radius, 1px --hair2 border, clean .opt rows)
	ui.Column(c.Key("fb-ask:"+ask.ID)).FillWidth().Padding(14, 16).Gap(10).
		Radius(chatCardRadius).Background(cst.Panel).Border(1, cst.Hair2).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Row(c).Padding(1, 8).Radius(chatPillRadius).Background(cst.Tint2).Children(func() {
				ui.Text(c, strings.ToUpper(string(ask.State))).FontSize(11).FontWeight(WeightMedium).TextColor(cst.Ink2).SingleLine()
			})
			if ask.Disconnected {
				ui.Text(c, "agent disconnected").FontSize(11.5).TextColor(cst.Warn)
			}
		})

		if strings.TrimSpace(ask.Description) != "" {
			markdown.View(c.Key("fb-desc:"+ask.ID), ask.Description, mdOpts)
		}

		// Interactive answer form
		for _, question := range ask.Questions {
			q := question
			cur := nf.answerFor(ask.ID, q.ID)
			ui.Column(c.Key("fb-q:"+ask.ID+":"+q.ID)).FillWidth().Gap(6).Children(func() {
				label := q.Text
				if q.Required {
					label += " *"
				}
				ui.Text(c, label).FontSize(14.5).FontWeight(WeightMedium).TextColor(cst.Ink1)

				if len(q.Options) > 0 {
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						for idx, opt := range q.Options {
							option := opt
							chosen := sliceContains(cur.Selected, option)
							optRow := ui.Row(c.Key(fmt.Sprintf("fb-opt:%s:%s:%d", ask.ID, q.ID, idx))).
								FillWidth().Padding(8, 10).Gap(10).AlignItems(ui.Center).Radius(10)
							if chosen {
								optRow.Background(cst.Tint)
							} else if optRow.Hovered() {
								optRow.Background(cst.Tint)
							}
							optRow.Children(func() {
								boxRadius := float32(8)
								if q.Type == "multiple" {
									boxRadius = 5
								}
								boxBg := ui.Transparent
								boxBorder := cst.Hair2
								if chosen {
									boxBg = cst.Ink1
									boxBorder = cst.Ink1
								}
								ui.Row(c).Width(16).Height(16).Radius(boxRadius).Center().
									Background(boxBg).Border(1, boxBorder).Children(func() {
									if chosen {
										ui.Icon(c, iconCheck).Size(11, 11).TextColor(cst.Panel)
									}
								})
								ui.Text(c, option).FontSize(13.5).FontWeight(WeightMedium).TextColor(cst.Ink1).Grow(1)
							})
							if optRow.Clicked() {
								if q.Type == "multiple" {
									cur.Selected = toggleString(cur.Selected, option)
								} else {
									cur.Selected = []string{option}
								}
								nf.setAnswer(ask.ID, q.ID, cur)
							}
						}
					})
				}

				if q.Type == "text" || q.AllowCustom {
					custom := cur.Custom
					ph := q.Placeholder
					if ph == "" {
						ph = "Type your answer…"
					}
					textArea(c.Key("fb-txt:"+ask.ID+":"+q.ID), &custom).FillWidth().Height(64).Placeholder(ph).Label(q.Text)
					if custom != cur.Custom {
						cur.Custom = custom
						nf.setAnswer(ask.ID, q.ID, cur)
					}
				}
			})
		}

		ui.Row(c).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			if ask.State == feedback.StatePending {
				endBtn := ui.Row(c.Key("fb-end:"+ask.ID)).Padding(5, 12).Radius(8).Border(1, cst.Hair2)
				if endBtn.Hovered() {
					endBtn.Background(cst.Tint)
				}
				endBtn.Children(func() {
					ui.Text(c, "End").FontSize(12.5).TextColor(cst.Ink1).SingleLine()
				})
				if !nf.submitting && endBtn.Clicked() {
					nf.submitting = true
					bridge := NewFeedbackBridge(s)
					id := ask.ID
					s.dispatch(func() {
						err := bridge.End(context.Background(), id)
						s.applyOnWindow(func() {
							nf.submitting = false
							if err != nil {
								nf.errMsg = err.Error()
							}
							s.refreshNativeFeedback(true)
						})
					})
				}
			}
			submitLabel := "Submit"
			if ask.State == feedback.StateExpired {
				submitLabel = "Send late answer"
			}
			subBg := cst.Ink1
			if nf.submitting {
				subBg = cst.SendDisabledBg
			}
			subBtn := ui.Row(c.Key("fb-submit:"+ask.ID)).Padding(5, 14).Radius(8).Background(subBg)
			subBtn.Children(func() {
				ui.Text(c, submitLabel).FontSize(12.5).FontWeight(WeightMedium).TextColor(cst.Panel).SingleLine()
			})
			if !nf.submitting && subBtn.Clicked() {
				payload := map[string]feedback.Answer{}
				for _, q := range ask.Questions {
					a := nf.answerFor(ask.ID, q.ID)
					a.Custom = strings.TrimSpace(a.Custom)
					payload[q.ID] = a
				}
				nf.submitting = true
				bridge := NewFeedbackBridge(s)
				id := ask.ID
				s.dispatch(func() {
					err := bridge.Answer(context.Background(), id, payload, nil, nil)
					s.applyOnWindow(func() {
						nf.submitting = false
						if err != nil {
							nf.errMsg = err.Error()
							return
						}
						delete(nf.drafts, id)
						s.refreshNativeFeedback(true)
					})
				})
			}
		})
	})
}

func sliceContains(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func toggleString(list []string, target string) []string {
	for i, s := range list {
		if s == target {
			return append(append([]string{}, list[:i]...), list[i+1:]...)
		}
	}
	return append(append([]string{}, list...), target)
}
