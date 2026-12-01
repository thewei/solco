package remotehost

import (
	"time"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/herdr"
)

/**
 * [INPUT]: 依赖 herdr.Projection、internal/agent.ParseRuntimePhase、Options.Now、Server.mu
 * [OUTPUT]: Server.stampAgents（每个 Herdr session 里「正跑着 Agent 的终端」→ 首次出现时刻与当前 working 起始时刻）
 * [POS]: 手机 Chats 对「还没跑过一轮的会话」（TreeAgent.FirstSeenMs，2026-11-07）与「正在工作的会话持续时长」（TreeAgent.WorkingSinceMs）的 Host 内存时钟；只在内存、不落盘，Host 重启后重新计时
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// stampAgents returns, for one Herdr session, when this Host first saw each terminal that runs an agent
// and when each currently working agent terminal entered its current working run.
func (s *Server) stampAgents(instance string, p herdr.Projection) (map[string]time.Time, map[string]time.Time) {
	now := s.opts.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.seen[instance]
	prevWorking := s.working[instance]
	next := make(map[string]time.Time, len(prev)+1)
	nextWorking := make(map[string]time.Time, len(prevWorking)+1)
	for _, pane := range p.Panes {
		if pane.Agent == "" || pane.TerminalID == "" {
			continue
		}
		if at, ok := prev[pane.TerminalID]; ok {
			next[pane.TerminalID] = at
		} else {
			next[pane.TerminalID] = now
		}
		if agent.ParseRuntimePhase(pane.AgentStatus, false) == agent.PhaseWorking {
			if at, ok := prevWorking[pane.TerminalID]; ok {
				nextWorking[pane.TerminalID] = at
			} else {
				nextWorking[pane.TerminalID] = now
			}
		}
	}
	s.seen[instance] = next
	s.working[instance] = nextWorking
	return next, nextWorking
}
