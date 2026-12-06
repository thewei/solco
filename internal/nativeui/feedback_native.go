package nativeui

/**
 * [INPUT]: 依赖 FeedbackBridge（Snapshot/Answer/End/DeleteThreads/OpenProject）、ui/markdown、controls.go 统一控件
 * [OUTPUT]: nativeFeedbackState、Shell.nativeFeedbackPage（/feedback 原生 MyGo 收件箱：左侧线程搜索与列表（listNav：↑/↓ 移动并选中、搜索框 ↓ 进列表），右侧时间线与单选/多选/文本作答表单；通知/深链落点把被点名的 Ask（缺省最新一条）滚进视野一次）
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
	// lastSelected is the thread the last snapshot was asked for: a cursor
	// that moved while it was in flight is caught up by the next pass.
	lastSelected string
	loading      bool
	lastPoll     time.Time
	errMsg       string
	submitting   bool
	// detailOpen is the compact (single-column) layout's "showing a thread"
	// flag: the list and the thread are separate screens there, like a phone.
	detailOpen bool
	// landing is a notification/link landing not yet drawn: the thread's
	// timeline brings landAsk (or the newest ask) into view once, then clears.
	landing bool
	landAsk string

	// Per-ask, per-question draft answers: askID -> questionID -> Answer
	drafts map[string]map[string]feedback.Answer
}

// detailBehind reports a selection no snapshot was asked for yet and whose
// timeline is not on screen: the cursor moved while a read was in flight.
func (nf *nativeFeedbackState) detailBehind() bool {
	if nf.selected == "" || nf.selected == nf.lastSelected {
		return false
	}
	return nf.view == nil || nf.view.Detail == nil || nf.view.Detail.ID != nf.selected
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
	if !force && nf.lastQuery == nf.query && !nf.detailBehind() && !nf.lastPoll.IsZero() && now.Sub(nf.lastPoll) < nativeFeedbackPollGap {
		return
	}
	nf.loading = true
	nf.lastPoll = now
	nf.lastQuery = nf.query
	nf.lastSelected = nf.selected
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
				nf.detailOpen = true // a notification lands on the thread itself
				nf.landing, nf.landAsk = true, v.Focus.Ask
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
			emptyState(c, "Couldn't load feedback", nf.errMsg)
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

	page := ui.Row(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(cst.Content)
	pageW := page.Bounds().W // last frame's width; 0 on the first reads as roomy
	compact := feedbackCompact(pageW)
	showList, showDetail := feedbackPanes(compact, nf.detailOpen && nf.selected != "")
	page.Children(func() {
		if showList {
			s.feedbackThreadList(c, cst, view, feedbackListWidth(pageW, compact))
		}
		if showDetail {
			// Right thread detail timeline; in a compact page it pushes in from the right.
			detailCol := ui.Column(c.Key("fb-detail")).Grow(1).FillHeight().MinWidth(0).MinHeight(0)
			if compact {
				detailCol.Transition(paneEnterFrom(24))
			}
			detailCol.Children(func() {
				if nf.errMsg != "" {
					chatCenteredCol(c, chatColPadX, func() {
						ui.Row(c).FillWidth().Padding(8, 12).Radius(8).Background(cst.DangerBg).Children(func() {
							ui.Text(c, nf.errMsg).FontSize(12).TextColor(cst.Danger)
						})
					})
				}
				if view.Detail == nil {
					if nf.selected != "" && nf.errMsg == "" {
						loadingState(c, "Loading thread…") // chosen, not here yet: never say "select one"
						return
					}
					emptyState(c, "Select a thread", "Choose a Feedback thread on the left to inspect or reply.")
					return
				}
				s.renderNativeFeedbackThread(c, view, view.Detail, compact)
			})
		}
	})
}

// followFeedbackCursor selects a thread — a click, Enter, or the list's ↑/↓
// (listNav's OnMove) — and asks for its timeline. The refresh is also asked
// for by the next pass when it was skipped because one was in flight.
func (s *Shell) followFeedbackCursor(id string) {
	nf := &s.feedback.native
	if nf.selected == id {
		return
	}
	nf.selected = id
	s.feedback.current = id
	s.refreshNativeFeedback(true)
}

// feedbackSplitMin is the page width below which the thread list and the
// thread are separate screens instead of two columns.
const feedbackSplitMin float32 = 720

func feedbackCompact(pageW float32) bool { return pageW > 0 && pageW < feedbackSplitMin }

// feedbackPanes says which of the two panes are built: both when there is room;
// in a compact page only the list, or only the thread once one is opened.
func feedbackPanes(compact, detailOpen bool) (list, detail bool) {
	if !compact {
		return true, true
	}
	return !detailOpen, detailOpen
}

// feedbackListWidth is the list column's width: a third of the page, between
// 248 and 340, and the whole page in the compact layout (grown by the caller).
func feedbackListWidth(pageW float32, compact bool) float32 {
	if compact {
		return 0
	}
	if pageW <= 0 {
		return 320
	}
	return min(max(pageW*0.34, 248), 340)
}

// feedbackThreadList is the left column: search, counts and the thread rows.
// width 0 means "fill the page" (the compact layout).
func (s *Shell) feedbackThreadList(c *ui.Context, cst chatStyle, view *FeedbackView, width float32) {
	nf := &s.feedback.native
	col := ui.Row(c).FillHeight().MinWidth(0)
	if width > 0 {
		col.Width(width).Shrink(0)
	} else {
		col.Grow(1)
	}
	col.Children(func() {
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).Background(cst.Content).Children(func() {
			ui.Column(c).FillWidth().Shrink(0).Padding(12, 12, 8, 12).Gap(8).Children(func() {
				q := nf.query
				field := searchField(c.Key("fb-search"), &q).FillWidth().Placeholder("Search threads…")
				// ↓ in the search field steps into the list, as in the sidebar's lists.
				if len(view.Threads) > 0 && field.Shortcut(0, ui.KeyDown) {
					s.nav.feedback.enter(c, view.Threads[0].ID)
				}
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
				if strings.TrimSpace(nf.query) != "" {
					emptyState(c, "No matching threads", "Try a different search.")
					return
				}
				emptyState(c, "No threads", "Questions from external Agents appear here.")
				return
			}

			s.navList(c, &s.nav.feedback, false, ui.Scroll(c).Grow(1).FillWidth(), func() {
				ui.Column(c).FillWidth().Padding(2, 8, 12, 8).Gap(2).Children(func() {
					for _, th := range view.Threads {
						thread := th
						active := nf.selected == thread.ID
						// A button row, so ↑/↓ (listNav) and Enter reach it, not only the pointer.
						row := ui.ButtonBase(c.Key("fb-th:"+thread.ID)).FillWidth().Padding(8, 10).Radius(8).
							Cursor(ui.CursorPointer).FocusRing(false).Label(thread.Title)
						switch {
						case active, s.nav.feedback.showsCursor(row):
							row.Background(cst.Tint2)
						case row.Hovered():
							row.Background(cst.Tint)
						}
						row.Transition(listRowMotion)
						s.nav.feedback.row(c, row, navRow{Key: thread.ID, Pick: active})
						row.Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(3).PassThrough().Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
									if thread.Waiting > 0 {
										ui.Box(c).Size(7, 7).Radius(3.5).Background(cst.Accent).Shrink(0)
									}
									weight := WeightMedium
									if thread.Waiting > 0 {
										weight = WeightSemibold
									}
									ui.Text(c, thread.Title).FontSize(13).FontWeight(weight).TextColor(cst.Ink1).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
									if thread.Waiting > 1 {
										ui.Row(c).Padding(1, 6).Radius(chatPillRadius).Background(cst.AccentSoft).Shrink(0).Children(func() {
											ui.Text(c, fmt.Sprintf("%d", thread.Waiting)).FontSize(11).FontWeight(WeightMedium).TextColor(cst.Accent).SingleLine()
										})
									}
									if thread.LastAt > 0 {
										ui.Text(c, agentAgo(time.UnixMilli(thread.LastAt), timeNow())).FontSize(11).TextColor(cst.Ink4).SingleLine().Shrink(0)
									}
								})
								meta := strings.TrimSpace(strings.Join(nonEmptyStrings([]string{thread.Project, thread.Client}), " · "))
								if meta != "" {
									ui.Text(c, meta).FontSize(11.5).TextColor(cst.Ink3).SingleLine().Ellipsis("…")
								}
								if p := strings.TrimSpace(thread.Preview); p != "" {
									ui.Text(c, p).FontSize(11.5).TextColor(cst.Ink4).SingleLine().Ellipsis("…")
								}
							})
						})
						if row.Clicked() { // the pointer, Enter and Space
							nf.detailOpen = true
							s.followFeedbackCursor(thread.ID)
						}
					}
				})
			})
		})
		ui.Box(c).Width(1).FillHeight().Background(cst.Hair).Shrink(0)
	})
}

func (s *Shell) renderNativeFeedbackThread(c *ui.Context, view *FeedbackView, detail *feedback.Thread, compact bool) {
	t := c.Theme()
	cst := chatStyleFor(t.Dark)
	nf := &s.feedback.native
	mdOpts := s.nativeChat.markdownOptions(t, false)

	// Header with bottom hairline
	ui.Column(c).FillWidth().Shrink(0).Background(cst.Content).Children(func() {
		padX := float32(20)
		if compact {
			padX = 10
		}
		ui.Row(c).FillWidth().Padding(10, padX).AlignItems(ui.Center).Gap(10).Children(func() {
			if compact {
				// The thread is its own screen here: one step back to the list.
				if chatIconBtn(c.Key("fb-back"), cst, iconChevronLeft, 15, "Back to threads", false) {
					nf.detailOpen = false
				}
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, detail.Title).FontSize(14).FontWeight(WeightMedium).TextColor(cst.Ink1).SingleLine().Ellipsis("…")
				meta := strings.Join(nonEmptyStrings([]string{detail.Project, detail.Branch, detail.Client}), " · ")
				if meta != "" {
					ui.Text(c, meta).FontSize(11.5).TextColor(cst.Ink3).SingleLine().Ellipsis("…")
				}
			})
			if view.CanOpenGit && detail.ProjectRoot != "" {
				if feedbackHeaderAction(c, cst, "fb-open-git:"+detail.ID, "Open in Solco Git", iconBranch, false, compact) {
					bridge := NewFeedbackBridge(s)
					id := detail.ID
					s.dispatch(func() { _ = bridge.OpenProject(context.Background(), id, "git") })
				}
			}
			if view.CanManage && detail.Waiting == 0 {
				if feedbackHeaderAction(c, cst, "fb-del:"+detail.ID, "Delete", iconTrash, true, compact) {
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
								nf.detailOpen = false
							}
							s.refreshNativeFeedback(true)
						})
					})
				}
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(cst.Hair)
	})

	// ⌘↵ sends the first open ask once its required questions are answered.
	if !nf.submitting && c.Shortcut(ui.Cmd, ui.KeyEnter) {
		for _, ask := range detail.Asks {
			if ask != nil && (ask.State == feedback.StatePending || ask.State == feedback.StateExpired) {
				if feedbackAnswersReady(ask, nf) {
					s.submitFeedbackAnswer(ask)
				}
				break
			}
		}
	}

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

					target := ""
					if nf.landing && detail.ID == nf.selected {
						target = feedbackLandTarget(detail.Asks, nf.landAsk)
						nf.landing = false
					}
					for _, askPtr := range detail.Asks {
						if askPtr == nil {
							continue
						}
						s.renderNativeFeedbackAsk(c, askPtr, mdOpts, askPtr.ID == target)
					}
				})
			})
		})
	})
}

// feedbackLandTarget picks the ask a landing brings into view: the one the
// notification named, else (a link to the thread, or an ask since deleted)
// the newest.
func feedbackLandTarget(asks []*feedback.Ask, want string) string {
	newest := ""
	for _, a := range asks {
		if a == nil {
			continue
		}
		if want != "" && a.ID == want {
			return a.ID
		}
		newest = a.ID
	}
	return newest
}

// renderNativeFeedbackAsk draws one ask; land scrolls it into view (once).
func (s *Shell) renderNativeFeedbackAsk(c *ui.Context, ask *feedback.Ask, mdOpts *markdown.Options, land bool) {
	t := c.Theme()
	cst := chatStyleFor(t.Dark)
	nf := &s.feedback.native
	canAnswer := ask.State == feedback.StatePending || ask.State == feedback.StateExpired

	// Answered / Ended asks read like the Chat timeline: Agent prose + right-aligned user tint2 bubbles
	if !canAnswer {
		card := ui.Column(c.Key("fb-ask:" + ask.ID)).FillWidth().Gap(10).Children(func() {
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
				ui.Column(c.Key("fb-ans:" + ask.ID + ":" + q.ID)).FillWidth().Gap(6).Children(func() {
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
		if land {
			card.ScrollIntoView()
		}
		return
	}

	// Waiting / Expired ask: .ask card (14px radius, 1px --hair2 border, clean .opt rows)
	card := ui.Column(c.Key("fb-ask:"+ask.ID)).FillWidth().Padding(14, 16).Gap(10).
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
			ui.Column(c.Key("fb-q:" + ask.ID + ":" + q.ID)).FillWidth().Gap(6).Children(func() {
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
					field := textArea(c.Key("fb-txt:"+ask.ID+":"+q.ID), &custom).FillWidth().Height(64).Placeholder(ph).Label(q.Text)
					// ↵ sends the answer once the required questions are answered; ⇧↵ keeps the newline (an IME's
					// composing ↵ never reaches this hook). Unanswered required questions leave ↵ a newline.
					qid := q.ID
					field.OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEnter || k.Mods&ui.Shift != 0 || nf.submitting {
							return false
						}
						draft := nf.answerFor(ask.ID, qid)
						draft.Custom = k.Text()
						nf.setAnswer(ask.ID, qid, draft)
						if !feedbackAnswersReady(ask, nf) {
							return false
						}
						s.submitFeedbackAnswer(ask)
						return true
					})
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
			ready := feedbackAnswersReady(ask, nf)
			subBg := cst.Ink1
			if nf.submitting || !ready {
				subBg = cst.SendDisabledBg
			}
			subBtn := ui.Row(c.Key("fb-submit:"+ask.ID)).Padding(5, 14).Radius(8).Background(subBg)
			if ready {
				subBtn.Cursor(ui.CursorPointer)
			} else {
				tipped(c, subBtn, "Answer the required questions (*) first")
			}
			subBtn.Transition(ui.ElementTransition{Colors: true, Duration: motionColor})
			subBtn.Children(func() {
				ui.Text(c, submitLabel).FontSize(12.5).FontWeight(WeightMedium).TextColor(cst.Panel).SingleLine()
			})
			if !nf.submitting && ready && subBtn.Clicked() {
				s.submitFeedbackAnswer(ask)
			}
		})
	})
	if land {
		card.ScrollIntoView()
	}
}

// feedbackAnswersReady reports whether every required question of the ask has
// an answer (a picked option or non-blank text): Submit stays dim until then.
func feedbackAnswersReady(ask *feedback.Ask, nf *nativeFeedbackState) bool {
	for _, q := range ask.Questions {
		if !q.Required {
			continue
		}
		ans := nf.answerFor(ask.ID, q.ID)
		if len(ans.Selected) == 0 && strings.TrimSpace(ans.Custom) == "" {
			return false
		}
	}
	return true
}

// submitFeedbackAnswer sends the drafted answers of one ask to the broker.
func (s *Shell) submitFeedbackAnswer(ask *feedback.Ask) {
	nf := &s.feedback.native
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

// feedbackHeaderAction is one action in a thread's header: a labelled outline
// button when there is room, an icon button (the label as its tooltip) in the
// compact layout. It reports a click.
func feedbackHeaderAction(c *ui.Context, cst chatStyle, key, label string, icon *ui.SVG, danger, compact bool) bool {
	if compact {
		btn := ui.Row(c.Key(key)).Width(30).Height(30).Radius(8).Center().Shrink(0).Border(1, cst.Hair2)
		tipped(c, btn, label)
		fg := cst.Ink2
		if danger {
			fg = cst.Danger
		}
		if btn.Hovered() {
			btn.Background(cst.Tint)
			if danger {
				btn.Background(cst.DangerBg)
			}
		}
		btn.Children(func() { ui.Icon(c, icon).Size(15, 15).TextColor(fg) })
		return btn.Clicked()
	}
	btn := ui.Row(c.Key(key)).Padding(5, 11).Radius(8).Border(1, cst.Hair2).Shrink(0)
	fg := cst.Ink1
	if danger {
		fg = cst.Danger
	}
	if btn.Hovered() {
		btn.Background(cst.Tint)
		if danger {
			btn.Background(cst.DangerBg)
		}
	}
	btn.Children(func() { ui.Text(c, label).FontSize(12).TextColor(fg).SingleLine() })
	return btn.Clicked()
}
