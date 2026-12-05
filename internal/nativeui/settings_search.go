package nativeui

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/usage"
)

/**
 * [INPUT]: 依赖 settingsSections 导航表、usage.All 的家名、controls.go 的 searchField、components.go 的 navTileButtonDetail
 * [OUTPUT]: settingsEntry、settingsEntries（设置项标签索引：每个页面一条 + 每个静态设置行一条 + 配额每家一条）、matchSettings（大小写不敏感子串过滤）、Shell.settingsSearch（侧栏顶的搜索框与命中列表）
 * [POS]: 设置侧栏搜索（2026-10-30 UX audit 3，议题 4）：命中项是「设置项 + 所在页」，点击进入该页并清空搜索；索引是手写标签表，TestSettingsIndexCoversEveryRow 扫描源码里的 row("…") 防止漂移；动态行（Agents 的每个 agent、Work Board 插件设置）只以页面级条目出现
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// settingsEntry is one searchable setting: its label, the group it sits in
// and the page that holds it.
type settingsEntry struct {
	Path  string
	Group string
	Label string
}

// settingsLabels are the static rows of each page, by path. Keep in step
// with the row("…") calls; the index test enforces it.
var settingsLabels = map[string][][2]string{
	"/settings/general": {
		{"Appearance", "Theme"}, {"Appearance", "Sidebar density"},
		{"Window", "Show Tabs in Sidebar"},
		{"Window", "Show Assistants in Sidebar"},
		{"System & CLI", "Command-line tool (solco)"}, {"System & CLI", "Default Terminal for scripts"},
		{"Advanced", "Increase contrast"}, {"Advanced", "Serif chat text"},
		{"Advanced", "Chat outline (TOC)"}, {"Advanced", "TOC"},
		{"Advanced", "Window opacity"}, {"Advanced", "Restore window position"},
	},
	"/settings/terminal": {
		{"Font", "Font family"}, {"Font", "Font size"},
		{"Appearance", "Transparent background"}, {"Appearance", "Theme"},
		{"Behavior", "Line height"}, {"Behavior", "Scrollback (MB)"}, {"Behavior", "Use Option as Alt"},
		{"Behavior", "Copy on select"}, {"Behavior", "Cursor style"}, {"Behavior", "Blinking cursor"},
		{"Behavior", "Clipboard read (OSC 52)"}, {"Behavior", "Right-click action"}, {"Behavior", "Scroll speed"},
	},
	"/settings/voice": {
		{"Transcription", "Source"}, {"Transcription", "Account"}, {"Transcription", "What is sent"}, {"Transcription", "Endpoint"}, {"Transcription", "API key"}, {"Transcription", "Model"},
	},
	"/settings/notifications": {
		{"Webhook channels", "No channels"}, {"", "Add a channel"}, {"Timing", "Phone grace"}, {"Delivery", "Check"},
	},
	"/settings/remote": {
		{"Phone access", "Remote Access"}, {"Phone access", "Pair a phone"}, {"Phone access", "Keep Running When Solco Quits"}, {"Paired phones", "Revoke Access"},
		{"Advanced", "Built-in Secure Connection"}, {"Advanced", "Allow Local Network Fallback"}, {"Advanced", "Existing Tailscale Address"},
		{"Advanced", "Address"}, {"Advanced", "Port"},
		{"Advanced", "Alma Relay"}, {"Advanced", "Relay Address"}, {"Advanced", "Registration Key"},
		{"Advanced", "WebRTC P2P"}, {"Advanced", "ICE Servers"}, {"Advanced", "TURN Username"}, {"Advanced", "TURN Credential"},
		{"Advanced", "Connection Diagnostics"},
		{"Remote Desktop", "Allow remote desktop"},
		{"Permissions", "Screen Recording"}, {"Permissions", "Accessibility"},
		{"Connection", "Ask before connecting"}, {"Connection", "Isolated stage"}, {"Connection", "Quality"},
		{"Lock screen", "Mac login password"},
	},
	"/settings/providers": {
		{"View", "Default Agent view"},
		{"", "Integration"}, {"", "Status hook"},
		{"", "Archived Assistants"},
	},
	"/settings/git": {
		{"Repository", "Auto-fetch"},
		{"Commit message rules", "Commit message rules"}, {"Commit message generator", "Status"},
		{"Commit message generator", "Endpoint"}, {"Commit message generator", "Model"},
		{"Commit message generator", "API key"}, {"Commit message generator", "Check"},
	},
	"/settings/about": {
		{"Links", "Software Update"}, {"Links", "GitHub Repository"}, {"Links", "Release Notes"},
		{"What's new", "What's new in this version"},
		{"Runtime & Diagnostics", "Solco"}, {"Runtime & Diagnostics", "System"}, {"Runtime & Diagnostics", "Herdr"},
		{"Runtime & Diagnostics", "Session"}, {"Runtime & Diagnostics", "Log file"},
		{"Runtime & Diagnostics", "Copy Diagnostics"}, {"Runtime & Diagnostics", "View recent logs"},
	},
}

// settingsEntries is the whole index: each page by name, its rows, and one
// "Show in Quota" per provider.
func (s *Shell) settingsEntries() []settingsEntry {
	var out []settingsEntry
	add := func(section settingsSection) {
		out = append(out, settingsEntry{Path: section.path, Label: section.label})
		for _, pair := range settingsLabels[section.path] {
			out = append(out, settingsEntry{Path: section.path, Group: pair[0], Label: pair[1]})
		}
		if section.path == usageSettingsPath {
			for _, id := range usage.All {
				out = append(out, settingsEntry{Path: section.path, Group: id.Title(), Label: "Show " + id.Title() + " in Quota"})
			}
		}
	}
	for _, section := range settingsSections {
		add(section)
	}
	return out
}

// matchSettings keeps the entries whose label, group or page name contains
// q (case-insensitive), in index order.
func matchSettings(entries []settingsEntry, q string) []settingsEntry {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	var out []settingsEntry
	for _, e := range entries {
		page := strings.ToLower(settingsSectionFor(e.Path).label)
		if strings.Contains(strings.ToLower(e.Label), q) || strings.Contains(strings.ToLower(e.Group), q) || strings.Contains(page, q) {
			out = append(out, e)
		}
	}
	return out
}

// settingsSearch draws the search box at the head of the Settings sidebar
// and, while it holds text, the matching settings in place of the page list.
// It reports whether it replaced the list. Return opens the first hit.
func (s *Shell) settingsSearch(c *ui.Context) bool {
	field := sidebarSearchField(c, s.tokens(c.Theme().Dark), &s.settingsQuery).Label("Search settings").Placeholder("Search settings…")
	hits := matchSettings(s.settingsEntries(), s.settingsQuery)
	if strings.TrimSpace(s.settingsQuery) == "" {
		return false
	}
	open := func(e settingsEntry) {
		s.settingsQuery = ""
		s.revealSettingsEntry(e)
		s.router.Push(e.Path)
	}
	if field.Submitted() && len(hits) > 0 {
		open(hits[0])
		return true
	}
	if len(hits) == 0 {
		ui.Text(c, "No matching settings").FontSize(Typography().BodySmall).TextColor(c.Theme().TextMuted).Padding(6, 8)
		return true
	}
	for i, e := range hits {
		section := settingsSectionFor(e.Path)
		detail := section.label
		if e.Label == section.label {
			detail = ""
		}
		btn := navTileButtonDetail(c.Key("settings-hit:"+itoa(i)), section.icon, section.tone, e.Label, detail, false)
		if btn.Clicked() {
			open(e)
			break
		}
	}
	return true
}

// revealSettingsEntry opens the matching collapsible disclosure when a search
// hit targets a setting folded under Advanced, Timing, or View recent logs.
func (s *Shell) revealSettingsEntry(e settingsEntry) {
	switch e.Path {
	case "/settings/general":
		if e.Group == "Advanced" {
			s.generalAdvancedOpen = true
		}
	case "/settings/terminal":
		if e.Group == "Behavior" {
			s.terminalAdvancedOpen = true
		}
	case "/settings/notifications":
		if e.Group == "Timing" {
			s.notifAdvancedOpen = true
		}
	case remoteSettingsPath:
		if e.Group == "Advanced" {
			s.remote.advancedOpen = true
		}
	case "/settings/about":
		if e.Label == "View recent logs" {
			s.diagLogsOpen = true
		}
	}
}
