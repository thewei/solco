package remotehost

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/thewei/solco/internal/chatsession"
	"github.com/thewei/solco/internal/history"
)

/**
 * [INPUT]: 依赖 Options.SessionSource（会话 id → Provider + 转录文件，桌面 Sessions 目录的只读缝，nativeui 提供）、internal/chatsession、server.go 的 chatState/auth/writeJSON
 * [OUTPUT]: 对外提供 SessionRef/SessionSource 与 GET /api/v3/sessions/{id}/conversation?limit=（能力位 sessionConversation；响应 = {sessionId, ...chatsession.State}，与 /panes/{id}/chat 同一份 State，没有 interaction/queued/agentStatus）
 * [POS]: 手机 Sessions 的「历史对话」：已结束的会话也能只读查看，再决定 Continue；路径只来自目录里已有的会话（未知 id 404 unknown_session），文件读不了 409 no_conversation；
 *        不碰 Agent、不写文件；日志只记设备与结果，会话 id、路径、正文永不进日志
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// SessionRef is where one cataloged session's transcript lives.
type SessionRef struct {
	Agent history.AgentID
	Path  string
}

// SessionSource resolves a catalog session id; ok is false for an id the catalog does not hold.
type SessionSource func(sessionID string) (SessionRef, bool)

type sessionConversationBody struct {
	SessionID string `json:"sessionId"`
	chatsession.State
}

func (s *Server) handleSessionConversation(w http.ResponseWriter, r *http.Request, dev Device) {
	if s.opts.SessionSource == nil {
		writeError(w, http.StatusNotFound, "sessions_unavailable", "")
		return
	}
	id := r.PathValue("id")
	if id == "" || len(id) > 256 {
		writeError(w, http.StatusBadRequest, "bad_request", "")
		return
	}
	ref, ok := s.opts.SessionSource(id)
	if !ok || ref.Path == "" {
		writeError(w, http.StatusNotFound, "unknown_session", "")
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	reader, err := chatsession.Open(ref.Agent, ref.Path)
	if err == nil {
		if limit > 0 {
			reader.SetLimit(limit)
		}
		_, err = reader.Sync()
	}
	if err != nil {
		slog.Warn("remote host session conversation: read failed", "device", dev.ID)
		writeError(w, http.StatusConflict, "no_conversation", "")
		return
	}
	state := s.chatState(r.Context(), chatTarget{Provider: ref.Agent, Path: ref.Path}, reader)
	state.Working = false // a stopped session streams nothing, so no tail is "still being written"
	for i := range state.Turns {
		state.Turns[i].Live = false
	}
	slog.Info("remote host session conversation read", "device", dev.ID, "turns", len(state.Turns))
	writeJSON(w, http.StatusOK, sessionConversationBody{SessionID: id, State: state})
}
