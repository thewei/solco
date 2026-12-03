package herdr

/**
 * [INPUT]: 一份子进程环境（os.Environ 的拷贝）
 * [OUTPUT]: WithoutColorSuppression —— 去掉 NO_COLOR / FORCE_COLOR / CLICOLOR / CLICOLOR_FORCE 与 TERM=dumb，其余原样保留
 * [POS]: Herdr 服务端与 attach 客户端启动环境里“颜色开关”的唯一清理点。服务端的环境就是每个面板的环境：
 *        从 Agent 的非交互 shell 经 `open` 启动的 App 会带着 NO_COLOR=1、FORCE_COLOR=0、TERM=dumb，
 *        服务端继承后，面板里的 agy 等 TUI 全是黑白（2026-12-03 w8A:pA 复现）。
 *        用户想要的颜色策略写在自己的 shell rc 里，对面板 shell 照样生效；GUI 启动的继承值不是用户的选择
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import "strings"

// colorSwitches are the variables programs read to turn colour off (or force
// it to a fixed level). A GUI app has no business passing the launching
// shell's copy of them on to every terminal pane it creates.
var colorSwitches = map[string]struct{}{
	"NO_COLOR":       {},
	"FORCE_COLOR":    {},
	"CLICOLOR":       {},
	"CLICOLOR_FORCE": {},
}

// WithoutColorSuppression returns env without the colour switches and without
// TERM=dumb (herdr sets a real TERM for its panes). Everything else, a real
// TERM included, is kept in order.
func WithoutColorSuppression(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		if _, drop := colorSwitches[k]; drop {
			continue
		}
		if k == "TERM" && strings.EqualFold(strings.TrimSpace(v), "dumb") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
