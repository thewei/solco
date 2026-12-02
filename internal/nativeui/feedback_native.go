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
	tk := designTokens(t.Dark)
	sp := Spacing()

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

	ui.Row(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(tk.Content).Children(func() {
		// Left thread list column
		ui.Column(c).Width(300).FillHeight().Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
			ui.Column(c).FillWidth().Shrink(0).Padding(sp.S, sp.M).Gap(sp.XS).Children(func() {
				q := nf.query
				searchField(c.Key("fb-search"), &q).FillWidth().Placeholder("Search threads…")
				if q != nf.query {
					nf.query = q
					s.refreshNativeFeedback(true)
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("%d threads · %d waiting", len(view.Threads), view.Waiting)).
						FontSize(Typography().Micro).TextColor(t.TextMuted).Grow(1)
					if compactButton(c.Key("fb-refresh"), "Refresh").Clicked() {
						s.refreshNativeFeedback(true)
					}
				})
			})

			if len(view.Threads) == 0 {
				emptyState(c, "No threads", "Questions from external Agents appear here.")
				return
			}

			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(sp.XS, sp.S).Gap(sp.XS).Children(func() {
					for _, th := range view.Threads {
						thread := th
						active := nf.selected == thread.ID
						bg := tk.Panel
						if active {
							bg = tk.SidebarSelect
						}
						border := tk.BorderSubtle
						if thread.Waiting > 0 {
							border = t.Accent
						}
						row := ui.Column(c.Key("fb-th:"+thread.ID)).FillWidth().Padding(sp.S, sp.M).Gap(2).
							Radius(Radius().Row).Background(bg).Border(1, border).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(sp.XS).Children(func() {
								ui.Text(c, thread.Title).FontSize(Typography().BodySmall).FontWeight(WeightSemibold).SingleLine().Grow(1)
								if thread.Waiting > 0 {
									statusPill(c, fmt.Sprintf("%d", thread.Waiting), ToneInfo)
								}
							})
							meta := strings.TrimSpace(strings.Join(nonEmptyStrings([]string{thread.Project, thread.Client}), " · "))
							if meta != "" {
								ui.Text(c, meta).FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine()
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

		// Right thread detail timeline
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Children(func() {
			if nf.errMsg != "" {
				ui.Row(c).FillWidth().Shrink(0).Padding(sp.XS, sp.L).Background(tk.Panel).Children(func() {
					ui.Text(c, nf.errMsg).FontSize(Typography().Micro).TextColor(tk.Danger)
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
	tk := designTokens(t.Dark)
	sp := Spacing()
	nf := &s.feedback.native
	mdOpts := s.nativeChat.markdownOptions(t, false)

	// Header
	ui.Row(c).FillWidth().Shrink(0).Padding(sp.S, sp.L).AlignItems(ui.Center).Gap(sp.S).
		Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, detail.Title).FontSize(Typography().Section).FontWeight(WeightSemibold).SingleLine()
			meta := strings.Join(nonEmptyStrings([]string{detail.Project, detail.Branch, detail.Client}), " · ")
			if meta != "" {
				ui.Text(c, meta).FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine()
			}
		})
		if view.CanOpenGit && detail.ProjectRoot != "" {
			if compactButton(c.Key("fb-open-git:"+detail.ID), "Open in Solco Git").Clicked() {
				bridge := NewFeedbackBridge(s)
				id := detail.ID
				s.dispatch(func() { _ = bridge.OpenProject(context.Background(), id, "git") })
			}
		}
		if view.CanManage && detail.Waiting == 0 {
			if compactButton(c.Key("fb-del:"+detail.ID), "Delete").Clicked() {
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

	ui.Scroll(c).Grow(1).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(sp.M, sp.L).Gap(sp.M).Children(func() {
			if strings.TrimSpace(detail.Task) != "" {
				ui.Column(c).FillWidth().Padding(sp.S, sp.M).Gap(sp.XS).
					Radius(Radius().Row).Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
					ui.Text(c, "Task").FontSize(Typography().Micro).FontWeight(WeightSemibold).TextColor(t.TextMuted)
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
}

func (s *Shell) renderNativeFeedbackAsk(c *ui.Context, ask *feedback.Ask, mdOpts *markdown.Options) {
	t := c.Theme()
	tk := designTokens(t.Dark)
	sp := Spacing()
	nf := &s.feedback.native
	canAnswer := ask.State == feedback.StatePending || ask.State == feedback.StateExpired

	border := tk.BorderSubtle
	if ask.State == feedback.StatePending {
		border = t.Accent
	}

	ui.Column(c.Key("fb-ask:"+ask.ID)).FillWidth().Padding(sp.M).Gap(sp.S).
		Radius(Radius().Row).Background(t.Surface).Border(1, border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(sp.S).Children(func() {
			ui.Text(c, strings.ToUpper(string(ask.State))).FontSize(Typography().Micro).FontWeight(WeightSemibold).TextColor(t.TextMuted)
			if ask.Disconnected {
				ui.Text(c, "agent disconnected").FontSize(Typography().Micro).TextColor(t.Warning)
			}
		})

		if strings.TrimSpace(ask.Description) != "" {
			markdown.View(c.Key("fb-desc:"+ask.ID), ask.Description, mdOpts)
		}

		if !canAnswer {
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
				ui.Column(c.Key("fb-ans:"+ask.ID+":"+q.ID)).FillWidth().Gap(2).Children(func() {
					ui.Text(c, q.Text).FontSize(Typography().Micro).TextColor(t.TextMuted)
					ui.Text(c, val).FontSize(Typography().BodySmall)
				})
			}
			return
		}

		// Interactive answer form
		for _, question := range ask.Questions {
			q := question
			cur := nf.answerFor(ask.ID, q.ID)
			ui.Column(c.Key("fb-q:"+ask.ID+":"+q.ID)).FillWidth().Gap(sp.XS).Children(func() {
				label := q.Text
				if q.Required {
					label += " *"
				}
				ui.Text(c, label).FontSize(Typography().BodySmall).FontWeight(WeightSemibold)

				if len(q.Options) > 0 {
					ui.Column(c).FillWidth().Gap(sp.XS).Children(func() {
						for idx, opt := range q.Options {
							option := opt
							chosen := sliceContains(cur.Selected, option)
							prefix := "○ "
							if q.Type == "multiple" {
								prefix = "☐ "
								if chosen {
									prefix = "☑ "
								}
							} else if chosen {
								prefix = "● "
							}
							if compactButton(c.Key(fmt.Sprintf("fb-opt:%s:%s:%d", ask.ID, q.ID, idx)), prefix+option).FillWidth().Clicked() {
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

		ui.Row(c).FillWidth().Gap(sp.S).Children(func() {
			ui.Spacer(c)
			if ask.State == feedback.StatePending {
				if compactButton(c.Key("fb-end:"+ask.ID), "End").Disabled(nf.submitting).Clicked() {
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
			if compactPrimaryButton(c.Key("fb-submit:"+ask.ID), submitLabel).Disabled(nf.submitting).Clicked() {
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
