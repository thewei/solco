package nativeui

import (
	"github.com/thewei/solco/internal/remotehost"
)

/**
 * [INPUT]: 只读 sessionLookup.Session（桌面 Sessions 目录元数据：Agent + 转录文件）
 * [OUTPUT]: Shell.hostSessionSource（remotehost.SessionSource）
 * [POS]: 手机 Sessions 的「历史对话」只读缝：会话 id → 转录文件，路径只来自目录已有条目（手机传不进任意路径）；与 Continue/Trash 同一份目录查询，不读文件内容（读交给 remotehost 的 chatsession）
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// hostSessionSource builds the Host's past-conversation seam; nil when the
// catalog cannot look a session up, so the phone is told there is no history view.
func (s *Shell) hostSessionSource(service HistoryListView) remotehost.SessionSource {
	lookup, ok := service.(sessionLookup)
	if !ok {
		return nil
	}
	return func(sessionID string) (remotehost.SessionRef, bool) {
		meta, found := lookup.Session(sessionID)
		if !found || meta.FilePath == "" {
			return remotehost.SessionRef{}, false
		}
		return remotehost.SessionRef{Agent: meta.Agent, Path: meta.FilePath}, true
	}
}
