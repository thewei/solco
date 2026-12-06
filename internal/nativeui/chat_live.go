/**
 * [INPUT]: 依赖 agent.AgentKey, herdr.Agent, history.ResolveLiveSource, history.NewLivePump, chatsession.Fold, markAgentReviewedIfPending
 * [OUTPUT]: 对外提供 Shell.openChat（打开 Chat 并清除 Review 状态）, Shell.bindLiveAgent, Shell.bindLiveFile, Shell.stopLiveTail, Shell.applyLiveSync, Shell.wakeLiveTail
 * [POS]: Chat 增量尾部绑定与实时数据流调度器，负责活体 Agent 转录与 Shell 聊天视图的生命周期同步
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
package nativeui

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/chatsession"
	"github.com/thewei/solco/internal/conversation"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
)

// liveChatBackstop is the production live-tail timer backstop (0.6 §7.4):
// projection reconciles send the event wake; the timer only catches missed
// events. No high-frequency polling anywhere.
const liveChatBackstop = 2 * time.Second

// agentSessionIdentity returns the measured provider session identity of one
// live Agent from the current Herdr projection, falling back to Grok Build's
// `~/.grok/active_sessions.json` when Herdr has not populated agent_session
// for a live Grok pane.
func (s *Shell) agentSessionIdentity(key agent.AgentKey) (history.AgentID, *herdr.AgentSessionIdentity) {
	for _, runtimeAgent := range s.projection.Agents {
		if runtimeAgent.TerminalID != key.TerminalID {
			continue
		}
		if runtimeAgent.AgentSession != nil {
			provider, ok := history.ParseAgentID(runtimeAgent.AgentSession.Agent)
			if !ok {
				return "", nil
			}
			return provider, runtimeAgent.AgentSession
		}
		if agentProvider(&runtimeAgent) == history.AgentGrok {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", nil
			}
			if sessionID := history.ResolveGrokActiveSessionID(home, s.paneForegroundPID[runtimeAgent.PaneID], runtimeAgent.CWD); sessionID != "" {
				return history.AgentGrok, &herdr.AgentSessionIdentity{
					Agent:  string(history.AgentGrok),
					Kind:   "id",
					Source: "grok:active_sessions",
					Value:  sessionID,
				}
			}
		}
	}
	return "", nil
}

// openChat routes to the Chat surface bound to one card through the single
// bind path: live agents stream their provider transcript tail; history
// conversations read through HistoryService. It activates WorkspaceSurfaceChat
// inside the workspace for a seamless in-situ experience and records the
// pane-surface memory (Chat on success; the no-source fallback lands through
// showPaneSurface and never rewrites the memory — 2026-11-03 unification).
func (s *Shell) openChat(card agent.AgentCardModel) {
	if s.holdCommitNavigation() {
		return
	}
	s.markAgentReviewedIfPending(card.Key)
	if card.PaneID != "" {
		// The selection sync may land the remembered surface; never stamp
		// chatPaneID before selectPane/rebindChatForCard reconciles the
		// previous pane's binding (otherwise switching to a session-less
		// same-provider agent tricks rebindChatForCard into keeping the old
		// agent's conversation).
		s.selectPane(card.PaneID)
	}
	s.checkTerminalDialog()
	_, _, _, liveReady := s.resolveLiveAgentSource(card.Key)
	hasInteraction := s.interactionBroker != nil && card.PaneID != "" && len(s.interactionBroker.PendingForPane(card.PaneID)) > 0
	if liveReady || card.ConversationID != "" || s.liveSourcePending(card.Key) || s.panePrefersChat(card.PaneID) || hasInteraction {
		if s.router.Path() != routeWorkspace {
			s.router.Push(routeWorkspace)
		}
		s.surface.openChat(s.workspaceContext())
		s.rememberPaneSurface(card.PaneID, WorkspaceSurfaceChat)
		s.rebindChatForCard(card)
		return
	}
	// Nothing to read and no Chat preference: land the Terminal with a hint
	// instead of an empty page behind the user's back (2026-10-06 F58).
	// showPaneSurface is the shared landing — it writes no memory, so an
	// incidental fallback can never corrupt a pin (the old stamp recorded
	// Terminal without even showing one).
	s.status = "No chat source for this agent yet — opened its Terminal."
	s.pendingToast = s.status // the status strip only renders on the empty-terminal branch
	if s.router.Path() != routeWorkspace {
		s.router.Push(routeWorkspace)
	}
	s.showPaneSurface(card.PaneID)
}

// resolveLiveAgentSource resolves the live transcript path and identity
// fingerprint for one live Agent without mutating any binding state.
func (s *Shell) resolveLiveAgentSource(key agent.AgentKey) (history.AgentID, string, string, bool) {
	provider, identity := s.agentSessionIdentity(key)
	if provider == "" || identity == nil {
		return "", "", "", false
	}
	cap, ok := history.LiveCapabilityFor(provider)
	if !ok || cap.Mode == history.LiveModeNone || !cap.DecoderReady {
		return "", "", "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", "", false
	}
	path, err := history.ResolveLiveSource(home, provider, identity.Kind, identity.Source, identity.Value)
	if err != nil {
		return "", "", "", false
	}
	if _, err := os.Stat(path); err != nil {
		return "", "", "", false
	}
	fingerprint := conversation.SessionIdentity{
		Provider: string(provider),
		Kind:     identity.Kind,
		Source:   identity.Source,
		Value:    identity.Value,
	}.Fingerprint()
	return provider, path, fingerprint, true
}

// bindLiveAgent streams one live Agent's provider-owned transcript into the
// Chat timeline (CONV-08, CONV-11..19): the measured session identity
// resolves to the exact source file and the incremental decoder pump owns
// the tail until the conversation switches. It reports whether the live
// binding took over; unresolvable or unsupported identities fall back to the
// history bind path instead of guessing a source.
func (s *Shell) bindLiveAgent(key agent.AgentKey) bool {
	provider, path, fingerprint, ok := s.resolveLiveAgentSource(key)
	if !ok {
		return false
	}
	if s.chatLiveCancel != nil && s.chatLiveFingerprint == fingerprint &&
		s.chatConversationID == liveConversationKey(provider, key.TerminalID) {
		// Already bound to this exact session; the pane rule still decides
		// whether the pending submission survives the rebind (0.6 §12).
		s.retainPendingEchoForPane(s.chatPaneID)
		return true
	}
	return s.bindLiveFile(key, provider, path, fingerprint)
}

// liveSourcePending reports an agent that named its session transcript but
// has not written it yet (a fresh session before the first prompt).
func (s *Shell) liveSourcePending(key agent.AgentKey) bool {
	provider, identity := s.agentSessionIdentity(key)
	if provider == "" || identity == nil {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	path, err := history.ResolveLiveSource(home, provider, identity.Kind, identity.Source, identity.Value)
	if err != nil {
		// A source that cannot even be located yet (Cursor's chat store
		// appears with the first prompt) is pending, not absent for good.
		return errors.Is(err, fs.ErrNotExist)
	}
	_, err = os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// liveConversationKey is the conversation id a live bind carries
// ("live:<provider>:<terminal>"); the drawer ask matches against it.
func liveConversationKey(provider history.AgentID, terminalID string) string {
	return "live:" + string(provider) + ":" + terminalID
}

// bindLiveFile starts the incremental tail of one provider transcript file
// for the card's pane. bindLiveAgent resolves the file from the measured
// session identity; linkChatSession (chat_link.go) hands it a file the user
// confirmed — the one tail path either way.
func (s *Shell) bindLiveFile(key agent.AgentKey, provider history.AgentID, path, fingerprint string) bool {
	decoder, err := history.NewLiveDecoder(provider)
	if err != nil {
		return false
	}

	s.stopLiveTail()
	if s.chatOpenCancel != nil {
		s.chatOpenCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	generation := s.chatGen.Add(1)
	wake := make(chan struct{}, 1)
	backstop := liveChatBackstop
	if s.chatLiveBackstopOverride > 0 {
		backstop = s.chatLiveBackstopOverride
	}
	var firstSyncDone atomic.Bool
	pump := history.NewLivePump(history.NewLiveWatcher(history.NewLiveSource(provider, path), decoder), wake)
	pump.Backstop = backstop
	pump.OnSync = func(sync history.LiveSync, syncErr error) {
		if ctx.Err() != nil {
			return
		}
		first := firstSyncDone.CompareAndSwap(false, true)
		if syncErr != nil || !sync.HasUpdates() {
			if first {
				s.applyOnWindow(func() {
					if ctx.Err() != nil || generation != s.chatGen.Load() {
						return
					}
					if s.chatLoading {
						s.chatLoading = false
						s.publishChatBridge()
					}
				})
			}
			return
		}
		s.applyOnWindow(func() {
			if ctx.Err() != nil || generation != s.chatGen.Load() {
				return
			}
			s.applyLiveSync(decoder)
		})
	}
	s.chatLiveCancel = cancel
	s.chatLiveWake = wake
	s.chatLivePump = pump
	s.chatLiveFingerprint = fingerprint
	s.chatLivePath = path
	s.chatLiveProvider = provider
	s.clearChatSubagents()
	s.chatConversationID = liveConversationKey(provider, key.TerminalID)
	if strings.HasPrefix(s.chatOutcome, "Cannot queue") {
		// The unlinked-window refusal is moot once the transcript is bound.
		s.chatOutcome = ""
	}
	s.chatLoading = true
	s.chatTurns = nil
	s.chatWindowMessages = nil
	s.chatWindowStart = 0
	s.chatHasOlder = false
	s.chatLiveStart = -1
	s.chatLiveDecoder = decoder
	s.chatContextTokens = nil
	s.chatModel = ""
	// A same-pane rebind preserves the pending submission (0.6 §12); any
	// other pane's rebind dropped it at openChat's pane assignment.
	s.retainPendingEchoForPane(s.chatPaneID)
	s.appendPendingEchoTurn()
	s.consumeSubagentDrawerAsk()
	s.publishChatBridge()
	// The first hydration runs synchronously in headless tests (no window)
	// and on the pump goroutine in the real app so reading/decoding large
	// JSONL files never blocks the UI thread.
	if s.win == nil {
		pump.PumpOnce()
		go pump.Run(ctx)
	} else {
		go func() {
			pump.PumpOnce()
			pump.Run(ctx)
		}()
	}
	slog.Info("chat bound", "pane", s.chatPaneID, "provider", string(provider), "source", "live")
	return true
}

// wakeLiveTail nudges the bound live pump after a projection change (the
// event wake of 0.6 §7.4; the timer backstop stays the safety net).
// Non-blocking by contract: the UI lane never waits on the pump.
func (s *Shell) wakeLiveTail() {
	if s.chatLiveWake == nil {
		return
	}
	select {
	case s.chatLiveWake <- struct{}{}:
	default:
	}
}

// liveFingerprintForPane resolves the current occupant's session
// fingerprint for one pane — the enqueue-time identity coordinate the
// delivery worker revalidates against (0.6 §11.3).
func (s *Shell) liveFingerprintForPane(paneID string) string {
	for _, runtimeAgent := range s.projection.Agents {
		if runtimeAgent.PaneID != paneID {
			continue
		}
		provider, identity := s.agentSessionIdentity(agent.AgentKey{
			InstanceID: s.activeInstance,
			TerminalID: runtimeAgent.TerminalID,
		})
		if provider == "" || identity == nil {
			return ""
		}
		return conversation.SessionIdentity{
			Provider: string(provider),
			Kind:     identity.Kind,
			Source:   identity.Source,
			Value:    identity.Value,
		}.Fingerprint()
	}
	return ""
}

// stopLiveTail cancels a bound live pump and clears its binding facts.
func (s *Shell) stopLiveTail() {
	if s.chatLiveCancel != nil {
		s.chatLiveCancel()
		s.chatLiveCancel = nil
	}
	s.chatLiveWake = nil
	s.chatLivePump = nil
	s.chatLiveFingerprint = ""
	s.chatLivePath = ""
	s.chatLiveProvider = ""
	s.chatStream = nil
	s.stopChatDeltaTimer()
	s.clearChatSubagents()
	s.chatLiveCommitted = 0
	s.chatLiveDecoder = nil
	s.chatModel = ""
	// The loading flag belongs to the pump lifecycle, not to the binding:
	// a pump that died before its first hydration landed (cancelled mid-
	// flight, generation dropped, source read error) otherwise leaves the
	// pane stuck at Loading — the render-path rebind is gated on
	// !chatLoading and would never fire again (2026-11-06 report). Every
	// immediate rebind (bindLiveFile, bindChatWindow) re-sets true right
	// after this teardown, so only real teardowns release it.
	// A read-only binding (the Assistants preview, a History detail)
	// likewise leaves no trace on a live pane: the leak kept the preview's
	// stand-down guard dead and fed the 2026-11-07 bind/teardown storm;
	// an explicit read-only bind re-sets true right after this teardown.
	s.chatContextTokens = nil
	s.chatReadOnly = false
	s.chatLoading = false
}

// retainPendingEchoForPane keeps a pending submission across a rebind only
// when the identity pins the same pane (0.6 §12, the History Composer
// continuation case); any other rebind drops the unrelated echo.
func (s *Shell) retainPendingEchoForPane(paneID string) {
	if s.chatPendingEcho != nil && s.chatPendingEcho.PaneID != paneID {
		s.chatPendingEcho = nil
	}
}

// applyLiveSync refolds the bounded live tail window into chat turns: the
// pending echo is reconciled against the committed projection first (0.6
// §12), then the windowed projection is mapped through the shared timeline
// derivation, the provisional streaming tail renders uncommitted, and an
// unconsumed pending submission renders as the tail row.
func (s *Shell) applyLiveSync(decoder *history.LiveDecoder) {
	s.chatLoading = false
	projection := decoder.Projection()
	s.chatLiveCommitted = len(projection)
	if echo, consumed := conversation.ReconcilePendingEcho(projection, s.chatPendingEcho); consumed {
		s.chatPendingEcho = echo
	}
	// The same window a history-bound chat opens with (chatsession.Fold): the
	// newest page, earlier ones behind "Earlier messages"; the start is fixed
	// once chosen (new messages extend it) until it outgrows the render bound.
	window := chatsession.Fold(projection, decoder.PendingTail(), s.chatLiveStart)
	s.chatLiveStart = window.Start
	s.chatWindowStart = window.Start
	s.chatHasOlder = window.HasOlder
	s.chatTurns = window.Turns
	if s.chatStream != nil && s.chatStream.Completed && s.chatStream.Reconciled(chatsession.Turns(s.chatTurns, "", nil)) {
		s.chatStream = nil
	}
	s.chatModel = window.Model
	s.chatContextTokens = window.ContextTokens
	s.appendPendingEchoTurn()
	s.reconcileChatQuestion()
	s.publishChatBridge()
	s.pokeChatSubagents()
	s.refreshInterruptedPanes(true)
}

// chatLiveLoadOlder pulls the previous page of a live-followed chat out of
// the decoder's own projection (it already holds the whole transcript, so no
// history read is needed) and refolds the window.
func (s *Shell) chatLiveLoadOlder() {
	if s.chatLiveDecoder == nil || s.chatLiveStart <= 0 {
		return
	}
	s.chatLiveStart = max(0, s.chatLiveStart-chatOlderPage)
	s.applyLiveSync(s.chatLiveDecoder)
}

// chatPaneSourceless reports a bound Agent pane that has no chat source yet
// (a fresh agent before its first prompt).
func (s *Shell) chatPaneSourceless() bool {
	return s.chatPaneID != "" && s.chatSourcelessPaneID == s.chatPaneID && s.chatConversationID == ""
}

// appendPendingEchoTurn renders the unconsumed pending submission as the
// timeline tail; once consumed, the committed provider row is the only
// visible User row — never a duplicate.
func (s *Shell) appendPendingEchoTurn() {
	if s.chatPendingEcho == nil {
		return
	}
	s.chatTurns = append(s.chatTurns, conversation.TimelineTurn{
		UserRow: true,
		Text:    s.chatPendingEcho.Text,
	})
}
