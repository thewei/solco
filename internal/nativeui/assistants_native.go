package nativeui

/**
 * [INPUT]: 依赖 AssistantsBridge（Snapshot/Drawer/EnsureChat/StopCoordinator/DecideApproval/BindCoordinator/OpenPane）、nativeChatBody（原生 Chat 嵌入）、controls.go 统一控件
 * [OUTPUT]: nativeAssistantsState、Shell.nativeAssistantsPage（/assistants 原生 MyGo 页面：顶部状态栏、Needs-you 审批条、Task Results 卡片条、内嵌原生 Chat、右侧 More 抽屉）
 * [POS]: 桌面端 /assistants 的原生 MyGo 表现层，替代 frontend/src/assistants/AssistantsPage.tsx WebView；数据与命令仍完全走 AssistantsBridge → 插件 SQLite 核心
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const nativeAssistantsPollGap = 4 * time.Second

type nativeAssistantsState struct {
	view          *AssistantsView
	loading       bool
	lastPoll      time.Time
	errMsg        string
	drawerOpen    bool
	drawerTab     int // 0: Needs you, 1: Tasks, 2: Routines
	drawer        *AssistantsDrawer
	drawerLoading bool
	drawerFor     string
	boundID       string
	starting      bool
}

func (s *Shell) refreshNativeAssistants(force bool) {
	st := &s.assistants.native
	if st.loading {
		return
	}
	now := timeNow()
	if !force && !st.lastPoll.IsZero() && now.Sub(st.lastPoll) < nativeAssistantsPollGap {
		return
	}
	st.loading = true
	st.lastPoll = now
	bridge := NewAssistantsBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), assistantsCallTimeout)
		defer cancel()
		view, err := bridge.Snapshot(ctx)
		s.applyOnWindow(func() {
			st.loading = false
			if err != nil {
				st.errMsg = err.Error()
				return
			}
			st.errMsg = ""
			v := view
			st.view = &v
			if v.Detail != nil && v.Detail.Assistant.ID != "" && st.boundID != v.Detail.Assistant.ID {
				st.boundID = v.Detail.Assistant.ID
				asstID := v.Detail.Assistant.ID
				s.dispatch(func() {
					bctx, bcancel := context.WithTimeout(context.Background(), assistantsCallTimeout)
					defer bcancel()
					_, _ = bridge.BindCoordinator(bctx, asstID)
				})
			}
		})
	})
}

func (s *Shell) refreshNativeAssistantsDrawer(assistantID string) {
	st := &s.assistants.native
	if assistantID == "" || st.drawerLoading {
		return
	}
	st.drawerLoading = true
	st.drawerFor = assistantID
	bridge := NewAssistantsBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), assistantsCallTimeout)
		defer cancel()
		drawer, err := bridge.Drawer(ctx, assistantID)
		s.applyOnWindow(func() {
			st.drawerLoading = false
			if err != nil {
				st.errMsg = err.Error()
				return
			}
			d := drawer
			st.drawer = &d
		})
	})
}

func (s *Shell) nativeAssistantsPage(c *ui.Context) {
	s.refreshNativeAssistants(false)
	st := &s.assistants.native
	t := c.Theme()
	sp := Spacing()

	if st.view == nil {
		if st.errMsg != "" {
			emptyState(c, "Couldn't load assistants", st.errMsg)
			return
		}
		loadingState(c, "Loading Assistants…")
		return
	}

	view := st.view
	detail := view.Detail
	if detail == nil {
		ui.Column(c).Grow(1).FillWidth().Center().Padding(sp.XL).Gap(sp.M).Children(func() {
			ui.Text(c, "No Assistant selected").FontSize(Typography().Heading).FontWeight(WeightSemibold)
			ui.Text(c, "Pick an Assistant in the sidebar or create one to start a conversation.").
				FontSize(Typography().BodySmall).TextColor(t.TextMuted)
			if compactPrimaryButton(c.Key("asst-refresh-empty"), "Refresh").Clicked() {
				s.refreshNativeAssistants(true)
			}
		})
		return
	}

	asst := detail.Assistant
	coord := detail.Coordinator
	stateLabel := "Sleeping"
	dotColor := chatStyleFor(t.Dark).Ink4
	if coord.State == "running" {
		stateLabel = "Ready"
		dotColor = chatStyleFor(t.Dark).Ok
	} else if coord.State == "starting" {
		stateLabel = "Starting…"
		dotColor = chatStyleFor(t.Dark).Warn
	}
	cst := chatStyleFor(t.Dark)

	ui.Row(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(cst.Content).Children(func() {
		// Main column: header + approvals/results + embedded native Chat
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Children(func() {
			// Quiet header bar with bottom hairline
			ui.Column(c).FillWidth().Shrink(0).Background(cst.Content).Children(func() {
				ui.Row(c).FillWidth().Padding(10, 20).AlignItems(ui.Center).Gap(10).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, asst.Name).FontSize(14).FontWeight(WeightMedium).TextColor(cst.Ink1).SingleLine()
							ui.Box(c).Width(7).Height(7).Radius(4).Background(dotColor)
							ui.Text(c, stateLabel).FontSize(12).TextColor(cst.Ink3).SingleLine()
						})
						if detail.IdleSleepMin > 0 {
							ui.Text(c, fmt.Sprintf("Sleeps after %d min idle", detail.IdleSleepMin)).
								FontSize(11.5).TextColor(cst.Ink3).SingleLine()
						}
					})

					if coord.State != "running" && !st.starting {
						agentKind := detail.ProfileAgent
						if agentKind == "" {
							agentKind = view.DefaultAgent
						}
						startBtn := ui.Row(c.Key("asst-start:"+asst.ID)).Padding(5, 12).Radius(8).Background(cst.Ink1)
						startBtn.Children(func() {
							ui.Text(c, "Start Coordinator").FontSize(12.5).FontWeight(WeightMedium).TextColor(cst.Panel).SingleLine()
						})
						if startBtn.Clicked() {
							st.starting = true
							bridge := NewAssistantsBridge(s)
							reqID := fmt.Sprintf("native-start-%d", time.Now().UnixNano())
							s.dispatch(func() {
								ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
								defer cancel()
								_, err := bridge.EnsureChat(ctx, reqID, asst.ID, agentKind)
								s.applyOnWindow(func() {
									st.starting = false
									if err != nil {
										st.errMsg = err.Error()
									}
									s.refreshNativeAssistants(true)
								})
							})
						}
					} else if coord.State == "running" {
						stopBtn := ui.Row(c.Key("asst-stop:"+asst.ID)).Padding(5, 12).Radius(8).Border(1, cst.Hair2)
						if stopBtn.Hovered() {
							stopBtn.Background(cst.Tint)
						}
						stopBtn.Children(func() {
							ui.Text(c, "Stop").FontSize(12.5).TextColor(cst.Ink1).SingleLine()
						})
						if stopBtn.Clicked() {
							bridge := NewAssistantsBridge(s)
							reqID := fmt.Sprintf("native-stop-%d", time.Now().UnixNano())
							s.dispatch(func() {
								ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
								defer cancel()
								_ = bridge.StopCoordinator(ctx, reqID, asst.ID)
								s.applyOnWindow(func() { s.refreshNativeAssistants(true) })
							})
						}
					}

					if chatIconBtn(c.Key("asst-refresh"), cst, iconRefresh, 14, "Refresh", false) {
						s.refreshNativeAssistants(true)
					}
					moreLabel := "More"
					if st.drawerOpen {
						moreLabel = "Hide More"
					}
					moreBtn := ui.Row(c.Key("asst-drawer-toggle")).Padding(5, 12).Radius(8).Border(1, cst.Hair2)
					if st.drawerOpen || moreBtn.Hovered() {
						moreBtn.Background(cst.Tint)
					}
					moreBtn.Children(func() {
						ui.Text(c, moreLabel).FontSize(12.5).TextColor(cst.Ink1).SingleLine()
					})
					if moreBtn.Clicked() {
						st.drawerOpen = !st.drawerOpen
						if st.drawerOpen {
							s.refreshNativeAssistantsDrawer(asst.ID)
						}
					}
				})
				ui.Box(c).FillWidth().Height(1).Background(cst.Hair)
			})

			if st.errMsg != "" {
				chatCenteredCol(c, chatColPadX, func() {
					ui.Row(c).FillWidth().Padding(8, 12).Radius(8).Background(cst.DangerBg).Children(func() {
						ui.Text(c, st.errMsg).FontSize(12).TextColor(cst.Danger)
					})
				})
			}

			// Needs-you approval strip
			if len(detail.Approvals) > 0 {
				ui.Column(c).FillWidth().Shrink(0).Padding(10, 0, 0, 0).Children(func() {
					chatCenteredCol(c, chatColPadX, func() {
						ui.Column(c).FillWidth().Gap(8).Children(func() {
							for _, ap := range detail.Approvals {
								approval := ap
								ui.Row(c.Key("ap:"+approval.ID)).FillWidth().Padding(10, 14).AlignItems(ui.Center).Gap(10).
									Radius(12).Background(cst.Panel).Border(1, cst.Warn).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Text(c, "Approval required · "+approval.SubjectKind).
											FontSize(11.5).FontWeight(WeightMedium).TextColor(cst.Ink3)
										ui.Text(c, approval.Action).FontSize(13).TextColor(cst.Ink1)
									})
									denyBtn := ui.Row(c.Key("ap-deny:"+approval.ID)).Padding(5, 12).Radius(8).Border(1, cst.Hair2)
									if denyBtn.Hovered() {
										denyBtn.Background(cst.Tint)
									}
									denyBtn.Children(func() {
										ui.Text(c, "Deny").FontSize(12.5).TextColor(cst.Ink1).SingleLine()
									})
									if denyBtn.Clicked() {
										s.decideNativeApproval(approval.ID, approval.ActionHash, false)
									}
									okBtn := ui.Row(c.Key("ap-ok:"+approval.ID)).Padding(5, 12).Radius(8).Background(cst.Ink1)
									okBtn.Children(func() {
										ui.Text(c, "Approve").FontSize(12.5).FontWeight(WeightMedium).TextColor(cst.Panel).SingleLine()
									})
									if okBtn.Clicked() {
										s.decideNativeApproval(approval.ID, approval.ActionHash, true)
									}
								})
							}
						})
					})
				})
			}

			// Task result cards
			if len(detail.Results) > 0 {
				ui.Column(c).FillWidth().Shrink(0).Padding(8, 0, 0, 0).Children(func() {
					chatCenteredCol(c, chatColPadX, func() {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							for _, res := range detail.Results {
								r := res
								ui.Row(c.Key("res:"+r.TaskID)).FillWidth().Padding(8, 12).AlignItems(ui.Center).Gap(8).
									Radius(12).Background(cst.Panel).Border(1, cst.Hair).Children(func() {
									ui.Row(c).Padding(1, 7).Radius(chatPillRadius).Background(cst.Tint2).Children(func() {
										ui.Text(c, strings.ToUpper(r.State)).FontSize(10.5).TextColor(cst.Ink2).SingleLine()
									})
									ui.Text(c, r.Title).FontSize(13).TextColor(cst.Ink1).SingleLine().Grow(1)
									if r.PaneID != "" {
										openBtn := ui.Row(c.Key("res-open:"+r.TaskID)).Padding(4, 10).Radius(8).Border(1, cst.Hair2)
										if openBtn.Hovered() {
											openBtn.Background(cst.Tint)
										}
										openBtn.Children(func() {
											ui.Text(c, "Open Pane").FontSize(12).TextColor(cst.Ink1).SingleLine()
										})
										if openBtn.Clicked() {
											NewAssistantsBridge(s).OpenPane(r.PaneID)
										}
									}
								})
							}
						})
					})
				})
			}

			// Embedded native Chat body
			s.nativeChatBody(c)
		})

		// Optional More drawer
		if st.drawerOpen {
			s.renderNativeAssistantsDrawer(c, asst.ID)
		}
	})
}

func (s *Shell) decideNativeApproval(id, hash string, approve bool) {
	bridge := NewAssistantsBridge(s)
	reqID := fmt.Sprintf("native-ap-%d", time.Now().UnixNano())
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := bridge.DecideApproval(ctx, reqID, id, hash, approve)
		s.applyOnWindow(func() {
			if err != nil {
				s.assistants.native.errMsg = err.Error()
			}
			s.refreshNativeAssistants(true)
		})
	})
}

func (s *Shell) renderNativeAssistantsDrawer(c *ui.Context, assistantID string) {
	st := &s.assistants.native
	t := c.Theme()
	cst := chatStyleFor(t.Dark)

	if st.drawerFor != assistantID && !st.drawerLoading {
		s.refreshNativeAssistantsDrawer(assistantID)
	}

	ui.Row(c).Width(340).FillHeight().Children(func() {
		ui.Box(c).Width(1).FillHeight().Background(cst.Hair)
		ui.Column(c).Grow(1).FillHeight().Background(cst.Content).Children(func() {
			ui.Row(c).FillWidth().Padding(10, 14).AlignItems(ui.Center).Gap(8).Children(func() {
				segmentedControl(c.Key("asst-drawer-tabs"), &st.drawerTab, "Tasks", "Routines", "Facts")
			})
			ui.Box(c).FillWidth().Height(1).Background(cst.Hair)
			if st.drawerLoading || st.drawer == nil {
				loadingState(c, "Loading details…")
				return
			}
			ui.Scroll(c).Grow(1).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Children(func() {
					switch st.drawerTab {
					case 0:
						if len(st.drawer.Tasks) == 0 {
							ui.Text(c, "No tasks yet.").FontSize(13).TextColor(cst.Ink3)
							return
						}
						for _, task := range st.drawer.Tasks {
							tkRow := task
							ui.Column(c.Key("dtask:"+tkRow.Task.ID)).FillWidth().Padding(10, 12).Gap(3).
								Radius(12).Background(cst.Panel).Border(1, cst.Hair).Children(func() {
								ui.Text(c, tkRow.Task.Title).FontSize(13).FontWeight(WeightMedium).TextColor(cst.Ink1)
								ui.Text(c, tkRow.Task.State).FontSize(11.5).TextColor(cst.Ink3)
							})
						}
					case 1:
						if len(st.drawer.Routines) == 0 {
							ui.Text(c, "No routines.").FontSize(13).TextColor(cst.Ink3)
							return
						}
						for _, r := range st.drawer.Routines {
							ui.Column(c.Key("drout:"+r.Name)).FillWidth().Padding(10, 12).Gap(3).
								Radius(12).Background(cst.Panel).Border(1, cst.Hair).Children(func() {
								ui.Text(c, r.Name).FontSize(13).FontWeight(WeightMedium).TextColor(cst.Ink1)
								ui.Text(c, r.Cron+" · "+r.State).FontSize(11.5).TextColor(cst.Ink3)
							})
						}
					default:
						if len(st.drawer.Facts) == 0 {
							ui.Text(c, "No records yet.").FontSize(13).TextColor(cst.Ink3)
							return
						}
						for _, f := range st.drawer.Facts {
							ui.Text(c, "• "+f.Text).FontSize(13).TextColor(cst.Ink2)
						}
					}
				})
			})
		})
	})
}
