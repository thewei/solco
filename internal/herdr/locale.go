package herdr

/**
 * [INPUT]: 一份子进程环境（os.Environ 的拷贝）
 * [OUTPUT]: WithUTF8Locale —— 没有任何 locale 变量时补 LANG=en_US.UTF-8；已有的原样保留
 * [POS]: Herdr 服务端与 attach 客户端启动环境的唯一 locale 兜底。从 Dock/Finder/登录项启动的 App 没有 LANG，
 *        服务端若继承这份空环境，它派生的每个面板 shell 都跑在 C locale：zsh 把多字节字符当控制字节，
 *        粘贴或输入中文变成 �<0080>� 乱码（2026-12-03 w8A:pB 复现）
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import "strings"

// WithUTF8Locale returns env with LANG=en_US.UTF-8 appended when none of LANG,
// LC_ALL and LC_CTYPE is set to a non-empty value. A locale the user (or the
// launching shell) already chose — UTF-8 or not — is left alone.
func WithUTF8Locale(env []string) []string {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "LANG", "LC_ALL", "LC_CTYPE":
			if strings.TrimSpace(v) != "" {
				return env
			}
		}
	}
	return append(env, "LANG=en_US.UTF-8")
}
