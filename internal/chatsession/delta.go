/**
 * [INPUT]: 前后两份 ChatTurn 切片与尾部窗口上限，以及会话 Provider/转录路径/模型名
 * [OUTPUT]: SuffixDelta（桌面与 Remote Host 共用的尾部增量校验）与 ReadContextWindow（日志自述优先、回退模型表的上下文窗口读取）
 * [POS]: 桌面 nativeui 与手机 remotehost 的单一真相源，消除双端重复实现
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
package chatsession

import (
	"context"
	"errors"
	"reflect"

	"github.com/thewei/solco/internal/agentcatalog"
	"github.com/thewei/solco/internal/history"
)

// SuffixDelta computes a bounded tail replacement from base to next. It fails
// closed when the window shrinks below the previous tail boundary, when the
// slice cannot align, or when any untouched prefix turn changed.
func SuffixDelta(base, next []ChatTurn, tailLimit int) (int, []ChatTurn, bool) {
	if tailLimit <= 0 {
		return 0, nil, false
	}
	start := max(0, len(next)-tailLimit)
	if start < max(0, len(base)-tailLimit) || start > len(base) {
		return 0, nil, false
	}
	for i := 0; i < start; i++ {
		if !reflect.DeepEqual(base[i], next[i]) {
			return 0, nil, false
		}
	}
	return start, next[start:], true
}

// ReadContextWindow reads session token usage and resolves the effective
// context window: a window stated by the session log wins over the provider's
// model catalog listing. When history.ReadUsage returns an unexpected error
// (other than ErrNoUsage), usage is zeroed and err is returned alongside the
// catalog fallback window so callers can choose whether to keep the fallback.
func ReadContextWindow(ctx context.Context, provider history.AgentID, path, model string) (history.SessionUsage, int64, error) {
	var usage history.SessionUsage
	if provider != "" && path != "" {
		read, err := history.ReadUsage(ctx, provider, path)
		if err != nil && !errors.Is(err, history.ErrNoUsage) {
			return history.SessionUsage{}, agentcatalog.ModelWindow(ctx, provider, model), err
		}
		usage = read
	}
	if usage.Window > 0 {
		return usage, usage.Window, nil
	}
	return usage, agentcatalog.ModelWindow(ctx, provider, model), nil
}
