package nativeui

import (
	"reflect"
	"sync"
	"time"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/remotehost"
)

/**
 * [INPUT]: 依赖 workbench 已调和的 Agent 卡片（标题 = 会话标题 → agent name → provider 显示名；LastActive = 客户端观察到的转换 ∪ 会话文件 mtime）、agent.IsGeneratedAgentName
 * [OUTPUT]: remoteAgentFacts、Shell.publishRemoteAgentFacts（UI 线程，卡片调和后发布快照）、Shell.hostAgentFacts（Host goroutine 读快照）、Shell.remoteService（一个 pane 对外服务的端口；无 Agent 的普通终端也发布成只带 Background 的 fact，手机 Service 视图靠它）
 * [POS]: 手机端侧栏标题与桌面对齐的唯一来源——Host 只转发桌面已算好的标题/最近活动时间，不重新解析会话文件；只覆盖桌面当前显示的 Herdr session，其它 session 由 Host 退回 provider 显示名
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// remoteAgentFacts is the published snapshot: written on the window lane, read
// on the Host's goroutines, so it carries its own lock and is replaced whole.
type remoteAgentFacts struct {
	mu         sync.RWMutex
	instance   string
	byTerminal map[string]remotehost.AgentFact
}

// publishRemoteAgentFacts snapshots the reconciled cards for the Herdr session
// this window shows. A Solco-minted plumbing name (kind-<6hex>) is no title.
func (s *Shell) publishRemoteAgentFacts() {
	s.publishRemoteLiveSessions()
	cards := s.workbenchCards()
	facts := make(map[string]remotehost.AgentFact, len(cards))
	for _, card := range cards {
		if card.Key.TerminalID == "" {
			continue
		}
		title := card.Title
		if agent.IsGeneratedAgentName(title, string(card.Provider)) {
			title = ""
		}
		facts[card.Key.TerminalID] = remotehost.AgentFact{
			Title:        title,
			LastActive:   card.LastActive,
			WorkingSince: card.WorkingSince,
			Background:   s.remoteBackground(card, time.Now()),
		}
	}
	// A pane with no agent still serves what runs in it: the phone's Service list shows these beside the agents' own.
	for _, pane := range s.projection.Panes {
		if pane.TerminalID == "" || pane.Agent != "" {
			continue
		}
		if _, isCard := facts[pane.TerminalID]; isCard {
			continue
		}
		if svc, ok := s.remoteService(pane.ID); ok {
			facts[pane.TerminalID] = remotehost.AgentFact{Background: []remotehost.TreeBackground{svc}}
		}
	}
	s.remoteFacts.mu.Lock()
	changed := s.remoteFacts.instance != s.activeInstance || !reflect.DeepEqual(s.remoteFacts.byTerminal, facts)
	s.remoteFacts.instance, s.remoteFacts.byTerminal = s.activeInstance, facts
	s.remoteFacts.mu.Unlock()
	// A title moves without any Herdr event: tell the phones' open sockets.
	if changed && s.remote.srv != nil {
		s.remote.srv.Poke()
	}
}

// hostAgentFacts serves the snapshot to the Host; another Herdr session gets none.
func (s *Shell) hostAgentFacts(instance string) map[string]remotehost.AgentFact {
	s.remoteFacts.mu.RLock()
	defer s.remoteFacts.mu.RUnlock()
	if instance != s.remoteFacts.instance {
		return nil
	}
	return s.remoteFacts.byTerminal
}

// remoteBackground is what runs beside one agent, as the phone's list shows it:
// the newest sub-agents (read from the provider's own files by the desktop) and
// the service its pane serves. Titles only — never a prompt or result body.
func (s *Shell) remoteBackground(card agent.AgentCardModel, now time.Time) []remotehost.TreeBackground {
	var out []remotehost.TreeBackground
	subs := card.Subagents
	if len(subs) > subagentRowsShown {
		subs = subs[len(subs)-subagentRowsShown:]
	}
	for _, sub := range subs {
		item := remotehost.TreeBackground{Kind: "subagent", ID: sub.ID, Title: fallbackText(sub.Type, "Sub-agent"), Detail: clipRunes(sub.Description, 140), State: subagentWireState(sub, now)}
		if !sub.UpdatedAt.IsZero() {
			item.UpdatedMs = sub.UpdatedAt.UnixMilli()
		}
		out = append(out, item)
	}
	if svc, ok := s.remoteService(card.PaneID); ok {
		out = append(out, svc)
	}
	return out
}

// remoteService is the service a pane serves, as the phone lists it; ok is false when nothing listens in the pane.
func (s *Shell) remoteService(paneID string) (remotehost.TreeBackground, bool) {
	act, ok := s.serviceIndex.Panes[paneID]
	if !ok || len(act.Ports) == 0 || paneID == "" {
		return remotehost.TreeBackground{}, false
	}
	return remotehost.TreeBackground{Kind: "service", ID: "svc:" + paneID, Title: firstText(act.Proc, "service"), Detail: servicePortsText(act), State: "running"}, true
}

func subagentWireState(sub history.Subagent, now time.Time) string {
	switch {
	case sub.Active(now):
		return "working"
	case sub.Stopped:
		return "stopped"
	default:
		return "done"
	}
}

func clipRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
