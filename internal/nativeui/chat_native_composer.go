package nativeui

/**
 * [INPUT]: 依赖 ChatBridgeState、nativeChatState、chat_native_style.go、ChatBridge（Catalog/ListFiles/PickAttachment/Send/InterruptAndSend/Stop/SwitchModel）、controls.go（composerTextArea）
 * [OUTPUT]: Shell.renderNativeChatComposer（1:1 复刻 Web 胶囊 Composer：Chat 页底部与 TUI 悬浮输入框共用）、Shell.ensureNativeChatCatalog、Shell.ensureNativeChatFiles
 * [POS]: 桌面端 MyGo 原生 Composer 实现，1:1 对齐原 frontend/src/chat.css (.composer/.cmp/.cbar/.send/.completions)
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

func (s *Shell) ensureNativeChatCatalog(provider, root string) {
	nc := &s.nativeChat
	if provider == "" || nc.catalogLoading {
		return
	}
	if nc.catalogProvider == provider && nc.catalogRoot == root {
		return
	}
	nc.catalogLoading = true
	nc.catalogProvider = provider
	nc.catalogRoot = root
	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cat, err := bridge.Catalog(ctx)
		s.applyOnWindow(func() {
			nc.catalogLoading = false
			if err == nil {
				nc.catalog = cat
			}
		})
	})
}

func (s *Shell) ensureNativeChatFiles(query string) {
	nc := &s.nativeChat
	if nc.fileQueryPending && nc.fileQuery == query {
		return
	}
	if !nc.fileQueryPending && nc.fileQuery == query && len(nc.fileHits) > 0 {
		return
	}
	nc.fileQuery = query
	nc.fileQueryPending = true
	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hits, _ := bridge.ListFiles(ctx, query)
		s.applyOnWindow(func() {
			if nc.fileQuery != query {
				return
			}
			nc.fileQueryPending = false
			if len(hits) > 12 {
				hits = hits[:12]
			}
			nc.fileHits = hits
		})
	})
}

type nativeSuggestion struct {
	Label  string
	Detail string
	Insert string
}

func (s *Shell) nativeComposerSuggestions(trigger *nativeComposerTrigger) []nativeSuggestion {
	if trigger == nil {
		return nil
	}
	nc := &s.nativeChat
	q := strings.ToLower(trigger.Query)
	if trigger.Kind == "at" {
		s.ensureNativeChatFiles(trigger.Query)
		out := make([]nativeSuggestion, 0, len(nc.fileHits))
		for _, p := range nc.fileHits {
			ins := "@" + p + " "
			if strings.ContainsAny(p, " \t") {
				ins = fmt.Sprintf(`@"%s" `, p)
			}
			out = append(out, nativeSuggestion{Label: p, Insert: ins})
		}
		return out
	}
	var pool []ChatCatalogEntry
	if trigger.Kind == "dollar" {
		pool = nc.catalog.Skills
	} else {
		pool = append(pool, nc.catalog.Commands...)
		pool = append(pool, nc.catalog.Skills...)
	}
	var out []nativeSuggestion
	for _, entry := range pool {
		if q != "" && !strings.Contains(strings.ToLower(entry.Name), q) && !strings.Contains(strings.ToLower(entry.Insert), q) {
			continue
		}
		out = append(out, nativeSuggestion{
			Label:  entry.Name,
			Detail: entry.Detail,
			Insert: entry.Insert + " ",
		})
		if len(out) >= 12 {
			break
		}
	}
	return out
}

func (s *Shell) submitNativeChat(convID string, interrupt bool) {
	nc := &s.nativeChat
	if nc.sending {
		return
	}
	attachments := nc.attachmentsFor(convID)
	var parts []string
	for _, p := range attachments {
		if strings.ContainsAny(p, " \t") {
			parts = append(parts, fmt.Sprintf(`@"%s"`, p))
		} else {
			parts = append(parts, "@"+p)
		}
	}
	body := strings.TrimSpace(nc.draftFor(convID))
	if body != "" {
		parts = append(parts, body)
	}
	payload := strings.TrimSpace(strings.Join(parts, " "))
	if payload == "" {
		return
	}
	nc.sending = true
	nc.composerError = ""
	nc.setDraft(convID, "")
	delete(nc.attachments, convID)

	bridge := NewChatBridge(s)
	s.dispatch(func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatPromptTimeout)
		defer cancel()
		var err error
		if interrupt {
			_, err = bridge.InterruptAndSend(ctx, payload)
		} else {
			_, err = bridge.Send(ctx, payload)
		}
		s.applyOnWindow(func() {
			nc.sending = false
			if err != nil {
				nc.composerError = err.Error()
				nc.setDraft(convID, body)
			}
		})
	})
}

func composerInputHeight(draft string) float32 {
	lines := strings.Count(draft, "\n") + 1
	if len(draft) > 85 {
		est := len(draft)/70 + 1
		if est > lines {
			lines = est
		}
	}
	h := float32(lines) * 24
	if h < 28 {
		h = 28
	}
	if h > 180 {
		h = 180
	}
	return h
}

func (s *Shell) renderNativeChatComposer(c *ui.Context, state ChatBridgeState, compactOverlay bool) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	nc.ensureMaps()

	convID := state.ConversationID
	if convID == "" {
		convID = state.PaneID
	}
	s.ensureNativeChatCatalog(state.Provider, state.Root)

	draft := nc.draftFor(convID)
	trigger := matchNativeComposerTrigger(draft)
	suggestions := s.nativeComposerSuggestions(trigger)

	hasUserTurn := false
	for _, turn := range state.Turns {
		if turn.User {
			hasUserTurn = true
			break
		}
	}
	placeholder := "Message…"
	if !hasUserTurn {
		placeholder = "@ file · / commands · $ skills"
	}

	isWorking := state.Disposition == "queue"
	attachments := nc.attachmentsFor(convID)
	canSend := !nc.sending && (strings.TrimSpace(draft) != "" || len(attachments) > 0)

	padX := chatColPadX
	padBottom := float32(14)
	if compactOverlay {
		padX = 12
		padBottom = 10
	}

	ui.Column(c).FillWidth().Padding(6, 0, padBottom, 0).Children(func() {
		chatCenteredCol(c, padX, func() {
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				if nc.composerError != "" {
					ui.Row(c).FillWidth().Padding(6, 10).Radius(8).Background(st.DangerBg).Children(func() {
						ui.Text(c, nc.composerError).FontSize(12).TextColor(st.Danger)
					})
				}

				// Autocomplete popover (.completions) above composer
				if len(suggestions) > 0 && trigger != nil {
					ui.Column(c).FillWidth().Padding(4).Gap(1).
						Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2).Children(func() {
						for idx, sug := range suggestions {
							item := sug
							row := ui.Row(c.Key(fmt.Sprintf("sug:%d:%s", idx, item.Label))).
								FillWidth().Padding(5, 10).Gap(8).AlignItems(ui.Center).
								Radius(8).Children(func() {
								ui.Text(c, item.Label).FontSize(12.5).FontWeight(WeightMedium).TextColor(st.Ink1).SingleLine()
								if item.Detail != "" {
									ui.Text(c, item.Detail).FontSize(12).TextColor(st.Ink3).SingleLine().Grow(1)
								}
							})
							if row.Hovered() {
								row.Background(st.Tint2)
							}
							if row.Clicked() {
								next := draft[:trigger.Start] + item.Insert
								nc.setDraft(convID, next)
								draft = next
							}
						}
					})
				}

				// Model & thinking effort popover above composer
				if nc.modelMenuOpen {
					s.renderNativeModelPanel(c, state)
				}

				// Pill composer (.cmp): 24px radius, 1px --hair2 border, 14 12 10 18 padding
				cmp := ui.Column(c.Key("cmp-box:"+convID)).FillWidth().
					Padding(14, 12, 10, 18).Gap(8).
					Radius(chatComposerRadius).Background(st.Panel).Border(1, st.Hair2)

				cmp.Children(func() {
					// Attachment chips
					if len(attachments) > 0 {
						ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
							for _, path := range attachments {
								p := path
								base := filepath.Base(p)
								ui.Row(c.Key("att:"+p)).Padding(3, 6, 3, 10).Gap(6).AlignItems(ui.Center).
									Radius(chatPillRadius).Background(st.Tint2).Children(func() {
									ui.Icon(c, iconFile).Size(12, 12).TextColor(st.Ink3)
									ui.Text(c, base).FontSize(12).TextColor(st.Ink1).SingleLine()
									rm := ui.Row(c.Key("att-rm:"+p)).Width(18).Height(18).Radius(9).Center()
									if rm.Hovered() {
										rm.Background(st.Tint2)
									}
									rm.Children(func() {
										ui.Icon(c, iconClose).Size(11, 11).TextColor(st.Ink3)
									})
									if rm.Clicked() {
										nc.removeAttachment(convID, p)
									}
								})
							}
						})
					}

					// Borderless transparent 15pt textarea (.cmp textarea)
					inputVal := draft
					field := composerTextArea(c.Key("chat-composer-input:"+convID), &inputVal).
						FillWidth().Height(composerInputHeight(draft)).Placeholder(placeholder).Label("Chat composer")
					if inputVal != draft {
						nc.setDraft(convID, inputVal)
						draft = inputVal
						canSend = !nc.sending && (strings.TrimSpace(draft) != "" || len(attachments) > 0)
					}
					if field.Focused() {
						cmp.Border(1, st.Hair3)
					}
					if compactOverlay {
						s.tuiComposer.focused = field.Focused()
					}
					if field.Focused() {
						if c.Shortcut(ui.Cmd, ui.KeyEnter) || c.Shortcut(ui.Ctrl, ui.KeyEnter) {
							s.submitNativeChat(convID, true)
						} else if c.Shortcut(0, ui.KeyEnter) {
							s.submitNativeChat(convID, false)
						} else if c.Shortcut(0, ui.KeyEscape) {
							if nc.modelMenuOpen {
								nc.modelMenuOpen = false
							} else if compactOverlay {
								s.closeTUIComposer(state.PaneID)
							}
						}
					}

					// Bottom toolbar (.cbar)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
						if state.Features.Attach {
							if chatIconBtn(c.Key("chat-attach"), st, iconPlus, 15, "Attach file", false) {
								bridge := NewChatBridge(s)
								s.dispatch(func() {
									ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
									defer cancel()
									path, err := bridge.PickAttachment(ctx)
									s.applyOnWindow(func() {
										if err != nil {
											nc.composerError = err.Error()
											return
										}
										if path != "" {
											nc.addAttachment(convID, path)
										}
									})
								})
							}
						}

						modelLabel := shortNativeModelName(state.Model)
						if modelLabel == "" {
							modelLabel = shortNativeModelName(nc.catalog.DefaultModel)
						}
						if nc.catalog.CanSwitchModel || nc.catalog.ModelPicker != "" {
							btnLabel := "Model"
							if modelLabel != "" {
								btnLabel = modelLabel
							}
							mBtn := ui.Row(c.Key("chat-model")).Padding(3, 8).Gap(4).AlignItems(ui.Center).Radius(chatPillRadius)
							fg := st.Ink2
							if mBtn.Hovered() || nc.modelMenuOpen {
								mBtn.Background(st.Tint)
								fg = st.Ink1
							}
							mBtn.Children(func() {
								ui.Text(c, btnLabel).FontSize(12).TextColor(fg).SingleLine()
								ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(st.Ink3)
							})
							if mBtn.Clicked() {
								nc.modelMenuOpen = !nc.modelMenuOpen
							}
						}

						ui.Spacer(c)

						if state.ContextTokens != nil && *state.ContextTokens > 0 {
							tokText := fmt.Sprintf("%dk", *state.ContextTokens/1000)
							if *state.ContextTokens < 1000 {
								tokText = fmt.Sprintf("%d", *state.ContextTokens)
							}
							ui.Row(c).Height(26).Padding(0, 7).AlignItems(ui.Center).Radius(chatPillRadius).Children(func() {
								ui.Text(c, tokText+" tok").FontSize(11.5).TextColor(st.Ink3).SingleLine()
							})
						}

						if compactOverlay {
							hideBtn := ui.Row(c.Key("tui-composer-close")).Padding(4, 10).AlignItems(ui.Center).
								Radius(chatPillRadius).Border(1, st.Hair2)
							fg := st.Ink2
							if hideBtn.Hovered() {
								hideBtn.Background(st.Tint)
								fg = st.Ink1
							}
							hideBtn.Children(func() {
								ui.Text(c, "Hide").FontSize(12).TextColor(fg).SingleLine()
							})
							if hideBtn.Clicked() {
								s.closeTUIComposer(state.PaneID)
							}
						}

						if isWorking {
							stopBtn := ui.Row(c.Key("chat-stop")).Padding(4, 10).Gap(5).AlignItems(ui.Center).
								Radius(chatPillRadius).Border(1, st.Hair2)
							fg := st.Ink2
							if stopBtn.Hovered() {
								stopBtn.Border(1, st.Danger)
								fg = st.Danger
							}
							stopBtn.Children(func() {
								ui.Icon(c, iconSquare).Size(11, 11).TextColor(fg)
								ui.Text(c, "Stop").FontSize(12).TextColor(fg).SingleLine()
							})
							if stopBtn.Clicked() {
								bridge := NewChatBridge(s)
								s.dispatch(func() {
									ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
									defer cancel()
									_, _ = bridge.Stop(ctx)
								})
							}
						}

						sendTip := "Send"
						if isWorking && state.Features.Queue {
							sendTip = "Queue message"
						}
						if chatSendBtn(c.Key("chat-send"), st, sendTip, !canSend) {
							s.submitNativeChat(convID, false)
						}
					})
				})
			})
		})
	})
}

func (s *Shell) renderNativeModelPanel(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	st := chatStyleFor(t.Dark)
	nc := &s.nativeChat
	cat := nc.catalog

	ui.Column(c).FillWidth().Padding(10, 12).Gap(6).
		Radius(chatCardRadius).Background(st.Panel).Border(1, st.Hair2).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Model & thinking").FontSize(13).FontWeight(WeightMedium).TextColor(st.Ink1)
			ui.Spacer(c)
			if chatIconBtn(c.Key("model-panel-close"), st, iconClose, 13, "Close", false) {
				nc.modelMenuOpen = false
			}
		})
		if cat.ModelNote != "" {
			ui.Text(c, cat.ModelNote).FontSize(12).TextColor(st.Ink3)
		}
		if cat.ModelPicker != "" && len(cat.Models) == 0 {
			pickBtn := ui.Row(c.Key("model-picker-open")).Padding(5, 10).Radius(8).Border(1, st.Hair2)
			if pickBtn.Hovered() {
				pickBtn.Background(st.Tint)
			}
			pickBtn.Children(func() {
				ui.Text(c, "Open "+cat.ModelPicker+" picker").FontSize(12.5).TextColor(st.Ink1)
			})
			if pickBtn.Clicked() {
				nc.modelMenuOpen = false
				s.sendChatText(cat.ModelPicker)
			}
		}
		for _, m := range cat.Models {
			model := m
			selected := model.ID == state.Model
			label := shortNativeModelName(model.ID)
			row := ui.Row(c.Key("model:"+model.ID)).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).
				Radius(8)
			if selected {
				row.Background(st.Tint)
			} else if row.Hovered() {
				row.Background(st.Tint2)
			}
			row.Children(func() {
				ui.Text(c, label).FontSize(13).TextColor(st.Ink1).SingleLine().Grow(1)
				if selected {
					ui.Icon(c, iconCheck).Size(14, 14).TextColor(st.Accent)
				}
			})
			if row.Clicked() {
				nc.modelMenuOpen = false
				if model.Pick != "" {
					s.sendChatText(model.Pick)
				} else {
					bridge := NewChatBridge(s)
					s.dispatch(func() {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_, err := bridge.SwitchModel(ctx, model.ID)
						if err != nil {
							s.applyOnWindow(func() { nc.composerError = err.Error() })
						}
					})
				}
			}
		}

		efforts := cat.Efforts
		for _, m := range cat.Models {
			if m.ID == state.Model && len(m.Efforts) > 0 {
				efforts = m.Efforts
				break
			}
		}
		if len(efforts) > 0 {
			ui.Box(c).FillWidth().Height(1).Background(st.Hair)
			if cat.EffortNote != "" {
				ui.Text(c, cat.EffortNote).FontSize(11.5).TextColor(st.Ink3)
			}
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				for _, eff := range efforts {
					e := eff
					eb := ui.Row(c.Key("effort:"+e.Label)).Padding(4, 10).Radius(chatPillRadius).Border(1, st.Hair2)
					if eb.Hovered() {
						eb.Background(st.Tint2)
					}
					eb.Children(func() {
						ui.Text(c, e.Label).FontSize(12).TextColor(st.Ink1).SingleLine()
					})
					if eb.Clicked() {
						nc.modelMenuOpen = false
						s.sendChatText(e.Send)
					}
				}
			})
		}
	})
}
