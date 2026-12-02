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
	tk := designTokens(t.Dark)
	sp := Spacing()

	if st.view == nil {
		if st.errMsg != "" {
			emptyState(c, "Couldn't load Assistants", st.errMsg)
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
	if coord.State == "running" {
		stateLabel = "Ready"
	} else if coord.State == "starting" {
		stateLabel = "Starting…"
	}

	ui.Row(c).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Background(tk.Content).Children(func() {
		// Main column: header + approvals/results + embedded native Chat
		ui.Column(c).Grow(1).FillHeight().MinWidth(0).MinHeight(0).Children(func() {
			// Header bar
			ui.Row(c).FillWidth().Shrink(0).Padding(sp.S, sp.L).AlignItems(ui.Center).Gap(sp.S).
				Border(1, tk.BorderSubtle).Background(t.Surface).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, asst.Name).FontSize(Typography().Section).FontWeight(WeightSemibold).SingleLine()
					sub := stateLabel
					if detail.IdleSleepMin > 0 {
						sub += fmt.Sprintf(" · sleeps after %d min idle", detail.IdleSleepMin)
					}
					ui.Text(c, sub).FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine()
				})

				if coord.State != "running" && !st.starting {
					agentKind := detail.ProfileAgent
					if agentKind == "" {
						agentKind = view.DefaultAgent
					}
					if compactPrimaryButton(c.Key("asst-start:"+asst.ID), "Start Coordinator").Clicked() {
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
					if compactButton(c.Key("asst-stop:"+asst.ID), "Stop").Clicked() {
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

				if compactButton(c.Key("asst-refresh"), "Refresh").Clicked() {
					s.refreshNativeAssistants(true)
				}
				moreLabel := "More"
				if st.drawerOpen {
					moreLabel = "Hide More"
				}
				if compactButton(c.Key("asst-drawer-toggle"), moreLabel).Clicked() {
					st.drawerOpen = !st.drawerOpen
					if st.drawerOpen {
						s.refreshNativeAssistantsDrawer(asst.ID)
					}
				}
			})

			if st.errMsg != "" {
				ui.Row(c).FillWidth().Shrink(0).Padding(sp.XS, sp.L).Background(tk.Panel).Children(func() {
					ui.Text(c, st.errMsg).FontSize(Typography().Micro).TextColor(tk.Danger)
				})
			}

			// Needs-you approval strip
			if len(detail.Approvals) > 0 {
				ui.Column(c).FillWidth().Shrink(0).Padding(sp.S, sp.L, 0, sp.L).Gap(sp.XS).Children(func() {
					for _, ap := range detail.Approvals {
						approval := ap
						ui.Row(c.Key("ap:"+approval.ID)).FillWidth().Padding(sp.S, sp.M).AlignItems(ui.Center).Gap(sp.S).
							Radius(Radius().Row).Background(t.Surface).Border(1, t.Warning).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Children(func() {
								ui.Text(c, "Approval required · "+approval.SubjectKind).
									FontSize(Typography().Micro).FontWeight(WeightSemibold).TextColor(t.TextMuted)
								ui.Text(c, approval.Action).FontSize(Typography().BodySmall)
							})
							if compactButton(c.Key("ap-deny:"+approval.ID), "Deny").Clicked() {
								s.decideNativeApproval(approval.ID, approval.ActionHash, false)
							}
							if compactPrimaryButton(c.Key("ap-ok:"+approval.ID), "Approve").Clicked() {
								s.decideNativeApproval(approval.ID, approval.ActionHash, true)
							}
						})
					}
				})
			}

			// Task result cards
			if len(detail.Results) > 0 {
				ui.Column(c).FillWidth().Shrink(0).Padding(sp.XS, sp.L, 0, sp.L).Gap(sp.XS).Children(func() {
					for _, res := range detail.Results {
						r := res
						ui.Row(c.Key("res:"+r.TaskID)).FillWidth().Padding(sp.XS, sp.M).AlignItems(ui.Center).Gap(sp.S).
							Radius(Radius().Row).Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
							ui.Text(c, strings.ToUpper(r.State)).FontSize(Typography().Micro).TextColor(t.TextMuted)
							ui.Text(c, r.Title).FontSize(Typography().BodySmall).SingleLine().Grow(1)
							if r.PaneID != "" {
								if compactButton(c.Key("res-open:"+r.TaskID), "Open Pane").Clicked() {
									NewAssistantsBridge(s).OpenPane(r.PaneID)
								}
							}
						})
					}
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
	tk := designTokens(t.Dark)
	sp := Spacing()

	if st.drawerFor != assistantID && !st.drawerLoading {
		s.refreshNativeAssistantsDrawer(assistantID)
	}

	ui.Column(c).Width(340).FillHeight().Background(t.Surface).Border(1, tk.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Padding(sp.S, sp.M).AlignItems(ui.Center).Gap(sp.S).Children(func() {
			segmentedControl(c.Key("asst-drawer-tabs"), &st.drawerTab, "Tasks", "Routines", "Facts")
		})
		if st.drawerLoading || st.drawer == nil {
			loadingState(c, "Loading details…")
			return
		}
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(sp.S, sp.M).Gap(sp.S).Children(func() {
				switch st.drawerTab {
				case 0:
					if len(st.drawer.Tasks) == 0 {
						ui.Text(c, "No tasks yet.").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
						return
					}
					for _, task := range st.drawer.Tasks {
						tkRow := task
						ui.Column(c.Key("dtask:"+tkRow.Task.ID)).FillWidth().Padding(sp.S).Gap(2).
							Radius(Radius().Row).Background(tk.Panel).Children(func() {
							ui.Text(c, tkRow.Task.Title).FontSize(Typography().BodySmall).FontWeight(WeightMedium)
							ui.Text(c, tkRow.Task.State).FontSize(Typography().Micro).TextColor(t.TextMuted)
						})
					}
				case 1:
					if len(st.drawer.Routines) == 0 {
						ui.Text(c, "No routines.").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
						return
					}
					for _, r := range st.drawer.Routines {
						ui.Column(c.Key("drout:"+r.Name)).FillWidth().Padding(sp.S).Gap(2).
							Radius(Radius().Row).Background(tk.Panel).Children(func() {
							ui.Text(c, r.Name).FontSize(Typography().BodySmall).FontWeight(WeightMedium)
							ui.Text(c, r.Cron+" · "+r.State).FontSize(Typography().Micro).TextColor(t.TextMuted)
						})
					}
				default:
					if len(st.drawer.Facts) == 0 {
						ui.Text(c, "No records yet.").FontSize(Typography().BodySmall).TextColor(t.TextMuted)
						return
					}
					for _, f := range st.drawer.Facts {
						ui.Text(c, "• "+f.Text).FontSize(Typography().BodySmall).TextColor(t.TextMuted)
					}
				}
			})
		})
	})
}
