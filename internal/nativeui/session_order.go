package nativeui

/**
 * [INPUT]: 依赖 herdr.Instance（Kind 区分 herdr-core 与 Herdr TUI 会话）、Shell.localInstances / settings / applySettings、settings.SessionSettings.SessionOrder
 * [OUTPUT]: 对外提供 splitLocalSessions（本机会话按 Herdr TUI / herdr-core 分组）、orderSessions（按用户顺序稳定排序）、Shell.tuiSessions / coreSessions（页脚面板两组的显示内容）、Shell.moveSession / Shell.placeSession（上移下移、拖放换位）与顺序的即时落盘
 * [POS]: 设备/会话切换器的顺序语义：Herdr 自己没有会话顺序，这是 Solco 客户端的偏好（settings 的 session.session_order，只存会话名）；只管 Herdr TUI 一组，herdr-core 一组只显示、不参与排序（2026-11-18 用户定）；列表里没有的名字（新建的）排在已排序的后面，已不存在的名字在读取时忽略、下次写入时丢掉
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"slices"

	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/settings"
)

// splitLocalSessions sorts this Mac's sessions into the Herdr TUI's and
// herdr-core's: two runtimes, each with sessions of its own.
func splitLocalSessions(local []herdr.Instance) (tui, core []herdr.Instance) {
	for _, instance := range local {
		if instance.Kind == herdr.InstanceKindCore {
			core = append(core, instance)
		} else {
			tui = append(tui, instance)
		}
	}
	return tui, core
}

// orderSessions returns the sessions in the user's order: those the order
// names first, in its order, then the others as they were listed.
func orderSessions(list []herdr.Instance, order []string) []herdr.Instance {
	rank := make(map[string]int, len(order))
	for i, name := range order {
		if _, seen := rank[name]; !seen {
			rank[name] = i
		}
	}
	out := slices.Clone(list)
	slices.SortStableFunc(out, func(a, b herdr.Instance) int {
		ra, okA := rank[a.Name]
		rb, okB := rank[b.Name]
		switch {
		case okA && okB:
			return ra - rb
		case okA:
			return -1
		case okB:
			return 1
		}
		return 0
	})
	return out
}

// tuiSessions is the Herdr TUI group of the footer panel, in the user's order.
func (s *Shell) tuiSessions() []herdr.Instance {
	tui, _ := splitLocalSessions(s.localInstances())
	return orderSessions(tui, s.settings.Session.SessionOrder)
}

// coreSessions is the herdr-core group: listed as Herdr lists it.
func (s *Shell) coreSessions() []herdr.Instance {
	_, core := splitLocalSessions(s.localInstances())
	return core
}

// moveSession moves a session one place up (delta -1) or down (delta 1)
// within the Herdr TUI group.
func (s *Shell) moveSession(name string, delta int) {
	names := sessionNames(s.tuiSessions())
	from := slices.Index(names, name)
	to := from + delta
	if from < 0 || to < 0 || to >= len(names) {
		return
	}
	names[from], names[to] = names[to], names[from]
	s.saveSessionOrder(names)
}

// placeSession drops a session before or after another one of the Herdr TUI
// group: the drag of a row onto a row.
func (s *Shell) placeSession(name, target string, before bool) {
	if name == target {
		return
	}
	names := sessionNames(s.tuiSessions())
	from := slices.Index(names, name)
	if from < 0 || !slices.Contains(names, target) {
		return
	}
	names = slices.Delete(names, from, from+1)
	at := slices.Index(names, target)
	if !before {
		at++
	}
	names = slices.Insert(names, at, name)
	s.saveSessionOrder(names)
}

func sessionNames(list []herdr.Instance) []string {
	names := make([]string, len(list))
	for i, instance := range list {
		names[i] = instance.Name
	}
	return names
}

// saveSessionOrder writes the new order to the settings file at once: a
// reorder is a deliberate act that must survive a crash, unlike the cosmetics
// the session snapshot saves when the window hides (captureSession carries it).
func (s *Shell) saveSessionOrder(names []string) {
	s.applySettings(func(v *settings.Settings) error {
		v.Session.SessionOrder = slices.Clone(names)
		return nil
	})
}
