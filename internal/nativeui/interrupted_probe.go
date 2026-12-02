package nativeui

import (
	"os"
	"path/filepath"
	"time"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
)

/**
 * [INPUT]: 依赖 history.SessionInterrupted（有界只读尾读）、resolveSubagentSource、Shell.statusStore 与 Herdr 投影
 * [OUTPUT]: 对外提供 Shell.refreshInterruptedPanes（节流的后台会话尾部中断态探测）、refreshInterruptedPanesSync（无头同步测试入口）
 * [POS]: nativeui 的 Layer-3 中断态兜底：针对跳过 Stop hook 的 Agent（如 Claude Esc / Codex turn_aborted）或遗留 working，后台探测尾行并收敛为 "interrupted"；渲染路径零 IO
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

const interruptedProbeThrottle = 2 * time.Second

type interruptFileSig struct {
	path    string
	size    int64
	modNano int64
}

type interruptProbeEntry struct {
	sig         interruptFileSig
	interrupted bool
}

type interruptedProbeTarget struct {
	paneID       string
	provider     history.AgentID
	id           *herdr.AgentSessionIdentity
	explicitPath string
	hasPrev      bool
	prev         interruptProbeEntry
}

type interruptedProbeResult struct {
	paneID      string
	valid       bool
	unchanged   bool
	sig         interruptFileSig
	interrupted bool
}

// refreshInterruptedPanes schedules a throttled background check of live Agent
// transcript tails so aborted runs whose hooks were skipped (for instance
// Claude/Codex Esc) settle to "interrupted" instead of staying stuck on working.
// When s.win is nil (headless tests), nothing is spawned in the background.
func (s *Shell) refreshInterruptedPanes(force bool) {
	if s.win == nil || s.interruptProbeBusy {
		return
	}
	if !force && time.Since(s.interruptProbeAt) < interruptedProbeThrottle {
		s.scheduleInterruptedProbeTick()
		return
	}
	targets := s.collectInterruptedProbeTargets()
	s.interruptProbeAt = time.Now()
	if len(targets) == 0 {
		s.interruptProbeCache = nil
		s.scheduleInterruptedProbeTick()
		return
	}
	s.interruptProbeBusy = true
	go func() {
		home, _ := os.UserHomeDir()
		results := probeInterruptedTargets(home, targets)
		s.applyOnWindow(func() {
			s.interruptProbeBusy = false
			s.applyInterruptedProbeResults(results)
			s.scheduleInterruptedProbeTick()
		})
	}()
}

func (s *Shell) scheduleInterruptedProbeTick() {
	if s.win == nil || s.interruptProbeTick != nil || !anyWorkingProbeCard(s.workbenchCards()) {
		return
	}
	s.interruptProbeTick = time.AfterFunc(interruptedProbeThrottle, func() {
		s.applyOnWindow(func() {
			s.interruptProbeTick = nil
			s.refreshInterruptedPanes(true)
		})
	})
}

func anyWorkingProbeCard(cards []agent.AgentCardModel) bool {
	for _, card := range cards {
		if card.Working() && supportsTranscriptInterruptProbe(card.Provider) {
			return true
		}
	}
	return false
}

// refreshInterruptedPanesSync runs one tail-probe pass inline for headless tests.
func (s *Shell) refreshInterruptedPanesSync() {
	targets := s.collectInterruptedProbeTargets()
	if len(targets) == 0 {
		s.interruptProbeCache = nil
		s.scheduleInterruptedProbeTick()
		return
	}
	home, _ := os.UserHomeDir()
	results := probeInterruptedTargets(home, targets)
	s.applyInterruptedProbeResults(results)
}

func (s *Shell) collectInterruptedProbeTargets() []interruptedProbeTarget {
	cards := s.workbenchCards()
	if len(cards) == 0 {
		return nil
	}
	targets := make([]interruptedProbeTarget, 0, len(cards))
	for _, card := range cards {
		if !card.Working() {
			continue
		}
		runtimeAgent, ok := s.paneRuntimeAgent(card.PaneID)
		if !ok {
			continue
		}
		var provider history.AgentID
		var id *herdr.AgentSessionIdentity
		var explicitPath string
		if runtimeAgent.AgentSession != nil {
			parsed, parsedOK := history.ParseAgentID(runtimeAgent.AgentSession.Agent)
			if parsedOK {
				provider = parsed
				id = runtimeAgent.AgentSession
			}
		} else if card.PaneID == s.chatPaneID && s.chatLivePath != "" && s.chatLiveProvider != "" {
			provider = s.chatLiveProvider
			explicitPath = s.chatLivePath
		}
		if !supportsTranscriptInterruptProbe(provider) {
			continue
		}
		prev, hasPrev := s.interruptProbeCache[card.PaneID]
		targets = append(targets, interruptedProbeTarget{
			paneID:       card.PaneID,
			provider:     provider,
			id:           id,
			explicitPath: explicitPath,
			hasPrev:      hasPrev,
			prev:         prev,
		})
	}
	return targets
}

func supportsTranscriptInterruptProbe(provider history.AgentID) bool {
	switch provider {
	case history.AgentClaudeCode, history.AgentCodex, history.AgentOMP, history.AgentPi, history.AgentAntigravity:
		return true
	default:
		return false
	}
}

func probeInterruptedTargets(home string, targets []interruptedProbeTarget) []interruptedProbeResult {
	results := make([]interruptedProbeResult, 0, len(targets))
	for _, t := range targets {
		path := t.explicitPath
		if path == "" && t.id != nil {
			resolved, err := resolveSubagentSource(home, t.provider, t.id)
			if err != nil {
				results = append(results, interruptedProbeResult{paneID: t.paneID})
				continue
			}
			path = resolved
		}
		if path == "" {
			results = append(results, interruptedProbeResult{paneID: t.paneID})
			continue
		}
		path = filepath.Clean(path)
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() == 0 {
			results = append(results, interruptedProbeResult{paneID: t.paneID})
			continue
		}
		sig := interruptFileSig{
			path:    path,
			size:    info.Size(),
			modNano: info.ModTime().UnixNano(),
		}
		if t.hasPrev && t.prev.sig == sig {
			results = append(results, interruptedProbeResult{
				paneID:      t.paneID,
				valid:       true,
				unchanged:   true,
				sig:         sig,
				interrupted: t.prev.interrupted,
			})
			continue
		}
		interrupted := history.SessionInterrupted(t.provider, path)
		results = append(results, interruptedProbeResult{
			paneID:      t.paneID,
			valid:       true,
			unchanged:   false,
			sig:         sig,
			interrupted: interrupted,
		})
	}
	return results
}

func (s *Shell) applyInterruptedProbeResults(results []interruptedProbeResult) {
	nextCache := make(map[string]interruptProbeEntry, len(results))
	for _, r := range results {
		if !r.valid {
			continue
		}
		nextCache[r.paneID] = interruptProbeEntry{sig: r.sig, interrupted: r.interrupted}
		if r.unchanged || !r.interrupted || s.statusStore == nil {
			continue
		}
		if card, ok := s.agentCardForPane(r.paneID); ok && !card.Working() {
			continue
		}
		if status, applied := s.statusStore.ApplyTranscriptInterrupted(r.paneID); applied {
			s.upsertProjectionAgent(r.paneID, func(a *herdr.Agent) {
				a.Status = status
			})
			s.applyPaneStatus(r.paneID, status)
		}
	}
	s.interruptProbeCache = nextCache
}
