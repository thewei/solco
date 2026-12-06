/**
 * [INPUT]: 依赖 cursor_store.go（storeDialect/CursorStoreSource）、cursor.go（storeListRefs、消息解析）
 * [OUTPUT]: 对外提供 grokHome、grokSessionsRoot、grokListRefs、grokStoreFile、usesCursorStore
 * [POS]: Grok Build（2.x unified）会话定位——对话在 `~/.grok/agent-host/sessions/<id>/session.sqlite`，与 Cursor 同一份内容寻址消息图（OpenAI 风格 JSON + protobuf 根），
 *        只是落表不同（cursorDiskKV `agentKv:blob:<hex>` + ItemTable 清单）；解析与 live 追尾复用 Cursor 解析器，本文件只负责「在哪、列哪些」。标题/工作区/归档来自同目录 meta.json
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

package history

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// grokHome is Grok's data root: GROK_HOME when set, else `~/.grok`.
func grokHome(home string) string {
	if override := strings.TrimSpace(os.Getenv("GROK_HOME")); override != "" {
		return override
	}
	return filepath.Join(home, ".grok")
}

// grokSessionsRoot is where the Grok Build host keeps one directory per
// session (`<id>/session.sqlite` + `meta.json`).
func grokSessionsRoot(home string) string {
	return filepath.Join(grokHome(home), "agent-host", "sessions")
}

// grokListRefs lists the sessions of the host store, one reference per
// `<id>/session.sqlite`.
func grokListRefs(root SourceRoot) ([]SessionFileRef, error) {
	return storeListRefs(root, filepath.Join("*", grokStoreName))
}

// grokStoreFile is the store of one session under the sessions root.
func grokStoreFile(sessionsRoot, sessionID string) (string, bool) {
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) || sessionID == "." || sessionID == ".." {
		return "", false
	}
	path := filepath.Join(sessionsRoot, sessionID, grokStoreName)
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return path, true
	}
	return "", false
}

// usesCursorStore reports whether a provider's conversation is a Cursor-format
// SQLite message graph (read through CursorStoreSource).
func usesCursorStore(agent AgentID) bool {
	return agent == AgentCursor || agent == AgentGrok
}

type grokActiveSessionEntry struct {
	SessionID string `json:"session_id"`
	PID       int    `json:"pid"`
	CWD       string `json:"cwd"`
	OpenedAt  string `json:"opened_at"`
}

// ResolveGrokActiveSessionID resolves the active Grok Build session ID from
// `~/.grok/active_sessions.json` when Herdr has not yet reported agent_session
// for a live `grok` pane. It prefers an exact foreground PID match (choosing
// the most recently opened session when one PID switched sessions), falling
// back to an unambiguous CWD match whose `session.sqlite` exists on disk.
func ResolveGrokActiveSessionID(home string, fgPIDs []int, cwd string) string {
	if strings.TrimSpace(home) == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(grokHome(home), "active_sessions.json"))
	if err != nil {
		return ""
	}
	var entries []grokActiveSessionEntry
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) == 0 {
		return ""
	}
	sessionsRoot := grokSessionsRoot(home)

	if len(fgPIDs) > 0 {
		pidSet := make(map[int]bool, len(fgPIDs))
		for _, pid := range fgPIDs {
			if pid > 0 {
				pidSet[pid] = true
			}
		}
		var best grokActiveSessionEntry
		for _, entry := range entries {
			if !pidSet[entry.PID] {
				continue
			}
			if _, ok := grokStoreFile(sessionsRoot, entry.SessionID); !ok {
				continue
			}
			if best.SessionID == "" || entry.OpenedAt >= best.OpenedAt {
				best = entry
			}
		}
		if best.SessionID != "" {
			return best.SessionID
		}
	}

	cleanCWD := filepath.Clean(strings.TrimSpace(cwd))
	if cleanCWD == "" || cleanCWD == "." {
		return ""
	}
	matchedPIDs := make(map[int]bool)
	var best grokActiveSessionEntry
	for _, entry := range entries {
		if filepath.Clean(strings.TrimSpace(entry.CWD)) != cleanCWD {
			continue
		}
		if _, ok := grokStoreFile(sessionsRoot, entry.SessionID); !ok {
			continue
		}
		matchedPIDs[entry.PID] = true
		if best.SessionID == "" || entry.OpenedAt >= best.OpenedAt {
			best = entry
		}
	}
	// Only fall back to CWD when unambiguous (at most one Grok process in this CWD).
	if len(matchedPIDs) == 1 && best.SessionID != "" {
		return best.SessionID
	}
	return ""
}
