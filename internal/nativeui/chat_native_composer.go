package nativeui

/**
 * [INPUT]: 依赖 ChatBridgeState、nativeChatState、ChatBridge（Catalog/ListFiles/PickAttachment/Send/InterruptAndSend/Stop/SwitchModel）、controls.go（textArea/compactButton/compactPrimaryButton）
 * [OUTPUT]: Shell.renderNativeChatComposer（共享原生 Composer：Chat 页底部与 TUI 悬浮输入框共用）、Shell.ensureNativeChatCatalog、Shell.ensureNativeChatFiles
 * [POS]: 桌面端 MyGo 原生 Composer 实现，替代 frontend/src/composer.tsx 与 /tui-composer 透明 WebView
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

func (s *Shell) renderNativeChatComposer(c *ui.Context, state ChatBridgeState, compactOverlay bool) {
	t := c.Theme()
	tk := designTokens(t.Dark)
	sp := Spacing()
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

	padH := sp.L
	if compactOverlay {
		padH = sp.M
	}

	ui.Column(c).FillWidth().Padding(sp.S, padH, sp.M, padH).Gap(sp.XS).Children(func() {
		if nc.composerError != "" {
			ui.Text(c, nc.composerError).FontSize(Typography().Micro).TextColor(tk.Danger)
		}

		// Autocomplete popover tray above the composer
		if len(suggestions) > 0 && trigger != nil {
			ui.Column(c).FillWidth().Padding(sp.XS).Gap(2).
				Radius(Radius().Row).Background(t.Surface).Border(1, t.Border).Children(func() {
				for idx, sug := range suggestions {
					item := sug
					row := ui.Row(c.Key(fmt.Sprintf("sug:%d:%s", idx, item.Label))).
						FillWidth().Padding(sp.XS, sp.S).Gap(sp.S).AlignItems(ui.Center).
						Radius(Radius().Control).Children(func() {
						ui.Text(c, item.Label).FontSize(Typography().BodySmall).FontWeight(WeightMedium).SingleLine()
						if item.Detail != "" {
							ui.Text(c, item.Detail).FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine().Grow(1)
						}
					})
					if row.Hovered() {
						row.Background(tk.PanelHover)
					}
					if row.Clicked() {
						next := draft[:trigger.Start] + item.Insert
						nc.setDraft(convID, next)
						draft = next
					}
				}
			})
		}

		// Model & thinking effort panel above the composer
		if nc.modelMenuOpen {
			s.renderNativeModelPanel(c, state)
		}

		// Main composer container
		ui.Column(c).FillWidth().Padding(sp.S, sp.M).Gap(sp.XS).
			Radius(Radius().Card).Background(t.Surface).Border(1, t.Border).Children(func() {
			// Attachment chips
			if len(attachments) > 0 {
				ui.Row(c).FillWidth().Gap(sp.XS).Wrap().Children(func() {
					for _, path := range attachments {
						p := path
						base := filepath.Base(p)
						ui.Row(c.Key("att:"+p)).Padding(2, sp.S).Gap(sp.XS).AlignItems(ui.Center).
							Radius(Radius().Control).Background(tk.Panel).Border(1, tk.BorderSubtle).Children(func() {
							ui.Text(c, base).FontSize(Typography().Micro).SingleLine()
							if compactButton(c.Key("att-rm:"+p), "×").Clicked() {
								nc.removeAttachment(convID, p)
							}
						})
					}
				})
			}

			// Multi-line input (via controls.go textArea)
			inputVal := draft
			field := textArea(c.Key("chat-composer-input:"+convID), &inputVal).
				FillWidth().Height(64).Placeholder(placeholder).Label("Chat composer")
			if inputVal != draft {
				nc.setDraft(convID, inputVal)
				draft = inputVal
				canSend = !nc.sending && (strings.TrimSpace(draft) != "" || len(attachments) > 0)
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

			// Bottom toolbar
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(sp.S).Children(func() {
				if state.Features.Attach {
					if compactButton(c.Key("chat-attach"), "+ Attach").Clicked() {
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
					if compactButton(c.Key("chat-model"), btnLabel+" ▾").Clicked() {
						nc.modelMenuOpen = !nc.modelMenuOpen
					}
				}

				if state.ContextTokens != nil && *state.ContextTokens > 0 {
					ui.Text(c, fmt.Sprintf("%dk tok", *state.ContextTokens/1000)).
						FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine()
				}

				ui.Spacer(c)

				if compactOverlay {
					if compactButton(c.Key("tui-composer-close"), "Hide").Clicked() {
						s.closeTUIComposer(state.PaneID)
					}
				}

				if isWorking {
					if compactButton(c.Key("chat-stop"), "Stop").Clicked() {
						bridge := NewChatBridge(s)
						s.dispatch(func() {
							ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
							defer cancel()
							_, _ = bridge.Stop(ctx)
						})
					}
				}

				sendLabel := "Send"
				if isWorking && state.Features.Queue {
					sendLabel = "Queue"
				}
				if compactPrimaryButton(c.Key("chat-send"), sendLabel).Disabled(!canSend).Clicked() {
					s.submitNativeChat(convID, false)
				}
			})
		})
	})
}

func (s *Shell) renderNativeModelPanel(c *ui.Context, state ChatBridgeState) {
	t := c.Theme()
	tk := designTokens(t.Dark)
	sp := Spacing()
	nc := &s.nativeChat
	cat := nc.catalog

	ui.Column(c).FillWidth().Padding(sp.S, sp.M).Gap(sp.XS).
		Radius(Radius().Row).Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Model & thinking").FontSize(Typography().BodySmall).FontWeight(WeightSemibold)
			ui.Spacer(c)
			if compactButton(c.Key("model-panel-close"), "×").Clicked() {
				nc.modelMenuOpen = false
			}
		})
		if cat.ModelNote != "" {
			ui.Text(c, cat.ModelNote).FontSize(Typography().Micro).TextColor(t.TextMuted)
		}
		if cat.ModelPicker != "" && len(cat.Models) == 0 {
			if compactButton(c.Key("model-picker-open"), "Open "+cat.ModelPicker+" picker").Clicked() {
				nc.modelMenuOpen = false
				s.sendChatText(cat.ModelPicker)
			}
		}
		for _, m := range cat.Models {
			model := m
			label := shortNativeModelName(model.ID)
			if model.ID == state.Model {
				label = "✓ " + label
			}
			row := ui.Row(c.Key("model:"+model.ID)).FillWidth().Padding(sp.XS, sp.S).
				Radius(Radius().Control).Children(func() {
				ui.Text(c, label).FontSize(Typography().BodySmall).SingleLine()
			})
			if row.Hovered() {
				row.Background(tk.PanelHover)
			}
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
			if cat.EffortNote != "" {
				ui.Text(c, cat.EffortNote).FontSize(Typography().Micro).TextColor(t.TextMuted)
			}
			ui.Row(c).FillWidth().Gap(sp.XS).Wrap().Children(func() {
				for _, eff := range efforts {
					e := eff
					if compactButton(c.Key("effort:"+e.Label), e.Label).Clicked() {
						nc.modelMenuOpen = false
						s.sendChatText(e.Send)
					}
				}
			})
		}
	})
}
