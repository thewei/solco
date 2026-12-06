package remotehost

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

/**
 * [INPUT]: 依赖 PaneCloser（可选的 Backend 扩展）、Server（resolveInstance/currentTree/auth/Poke）
 * [OUTPUT]: 对外提供 PaneCloser、POST /api/v3/panes/{paneID}/close?instance=（能力位 paneClose；成功 {"ok":true}，未知 pane 404 unknown_pane，Herdr 拒绝 409 refused）
 * [POS]: 手机上「关闭 Agent」的唯一入口：与桌面侧栏关闭窗格同一个 Herdr pane.close（Agent 进程随窗格结束，不可撤销，会话历史仍在 Sessions）；手机端自己弹确认框；
 *        只认树里已有的 pane，ID 从不直通 argv；日志只记设备与 pane
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

const paneCloseTimeout = 8 * time.Second

// PaneCloser is an optional Backend extension: a Backend that implements it
// makes the Host advertise `paneClose` and serve the close route.
type PaneCloser interface {
	ClosePane(ctx context.Context, instance, paneID string) error
}

func (s *Server) handlePaneClose(w http.ResponseWriter, r *http.Request, dev Device) {
	closer, ok := s.opts.Backend.(PaneCloser)
	if !ok {
		writeError(w, http.StatusNotFound, "unsupported", "")
		return
	}
	instance, ok := s.resolveInstance(w, r)
	if !ok {
		return
	}
	tree, err := s.currentTree(instance)
	if err != nil {
		slog.Warn("remote host pane close: tree failed", "instance", instance, "error", err)
		writeError(w, http.StatusBadGateway, "backend_unavailable", "")
		return
	}
	paneID := r.PathValue("paneID")
	if !tree.hasPane(paneID) {
		writeError(w, http.StatusNotFound, "unknown_pane", "")
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), paneCloseTimeout)
	defer cancel()
	if err := closer.ClosePane(ctx, instance, paneID); err != nil {
		slog.Warn("remote host pane close refused", "device", dev.ID, "pane", paneID, "error", err)
		writeError(w, http.StatusConflict, "refused", truncate(err.Error(), 200))
		return
	}
	slog.Info("remote host pane closed", "device", dev.ID, "pane", paneID)
	s.Poke() // the tree changed without waiting for Herdr's event
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
