package nativeui

/**
 * [INPUT]: 依赖 history.ReadUsage 的只读用量读取与 Shell 后台车道
 * [OUTPUT]: 提供 historyPreview（一次会话详情的用量读取结果）与 readSessionUsage（离开 UI 车道读用量、回窗口车道交付）
 * [POS]: 读者面「Session details」卡的用量读取层（history_info.go 消费）；每次展开现读原始会话文件，不缓存、不落盘；行内展开预览随 Sessions 页于 2026-12-06 退役
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"log/slog"
	"time"

	"github.com/thewei/solco/internal/history"
)

// usageReadTimeout bounds one lazy usage read.
const usageReadTimeout = 20 * time.Second

// historyPreview is one session's detail read: which session, and the usage
// read from its original file (nil while loading or when the Provider
// reports none). The zero value is closed.
type historyPreview struct {
	key     string
	loading bool
	usage   *history.SessionUsage
}

// readSessionUsage reads one session's usage off the UI lane and hands the
// result (nil when none) to apply on the window lane.
func (s *Shell) readSessionUsage(ctx context.Context, meta history.SessionMeta, apply func(*history.SessionUsage)) {
	s.dispatch(func() {
		readCtx, cancel := context.WithTimeout(ctx, usageReadTimeout)
		defer cancel()
		usage, err := history.ReadUsage(readCtx, meta.Agent, meta.FilePath)
		var result *history.SessionUsage
		switch {
		case err == nil:
			result = &usage
		case ctx.Err() == nil:
			slog.Debug("history usage unavailable", "agent", meta.Agent, "error", err)
		}
		s.applyOnWindow(func() { apply(result) })
	})
}
