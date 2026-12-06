// Package settings owns Solco client preferences for the MyGo rewrite.
// It is UI- and platform-framework-independent.
package settings

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
)

const CurrentSchemaVersion = 1

type Settings struct {
	SchemaVersion int               `json:"schema_version"`
	General       GeneralSettings   `json:"general"`
	Terminal      TerminalSettings  `json:"terminal"`
	Workbench     WorkbenchSettings `json:"workbench"`
	Shortcuts     ShortcutSettings  `json:"shortcuts"`
	Session       SessionSettings   `json:"session,omitempty"`
	// Voice configures dictation against an OpenAI-compatible
	// transcription endpoint (local proxies included). The API key is a
	// secret: never logged, never echoed.
	Voice VoiceSettings `json:"voice,omitempty"`
	// Usage is the Usage page's switches. Tokens are never kept here: they
	// live in Solco's encrypted credential file (internal/secretstore).
	Usage UsageSettings `json:"usage,omitempty"`
	// Remote is the phone-client Host's listener choice (product decision
	// 2026-10-31). The zero value is off: nothing listens until the user
	// picks a mode in Settings → Remote Access.
	Remote RemoteAccessSettings `json:"remote_access,omitempty"`
	// RemoteDesktop is the phone's view-and-control of this Mac's whole desktop (Settings → Remote
	// Desktop). Off by default; it also needs Remote Access to be on, because the phone reaches the
	// signalling endpoint through the Host.
	RemoteDesktop RemoteDesktopSettings `json:"remote_desktop,omitempty"`

	// Agents is the per-agent launch toggle (Settings → Agents). Absent
	// keys mean enabled; see AgentsSettings.
	Agents AgentsSettings `json:"agents,omitempty"`

	// Notifications are the user's own webhook channels (product decision 2026-11-09): a channel is called when
	// the phone could not be told. The channel's URL and token are secrets and live in the credential file.
	Notifications NotificationSettings `json:"notifications,omitempty"`
}

// NotificationSettings lists the webhook channels and how long the phone gets to answer first.
type NotificationSettings struct {
	Channels []NotificationChannel `json:"channels,omitempty"`
	// GraceSeconds is how long a phone that is connected gets to open a waiting Ask before the channels are
	// called; 0 = the default (DefaultNotificationGrace).
	GraceSeconds int `json:"grace_seconds,omitempty"`
	// Island shows alerts (an Agent that needs you, a finished run, a Feedback question, a failed Automation)
	// in a panel that grows out of the notch, above the menu bar. Off by default (2026-11-12 decision).
	Island bool `json:"island,omitempty"`
	// The island's own options (all off by default, and only read while Island is on): a status on each side of
	// the notch at rest; the island hanging from the top edge of a display without a notch; system banners
	// kept quiet for what the island shows; the island visible in screen sharing and recordings (the default
	// hides it: NSWindow.sharingType = none).
	IslandWings           bool `json:"island_wings,omitempty"`
	IslandVirtual         bool `json:"island_virtual,omitempty"`
	IslandQuiet           bool `json:"island_quiet,omitempty"`
	IslandVisibleInShares bool `json:"island_visible_in_shares,omitempty"`
}

// NotificationChannel is one webhook: only its identity and switch are kept here (URL and token: secretstore,
// key notifyhook.SecretKey(ID)).
type NotificationChannel struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Enabled bool   `json:"enabled"`
}

// Notification grace bounds, in seconds.
const (
	DefaultNotificationGrace = 30
	MinNotificationGrace     = 5
	MaxNotificationGrace     = 600
)

// Grace is the effective grace period in seconds, clamped to the bounds.
func (n NotificationSettings) Grace() int {
	switch {
	case n.GraceSeconds <= 0:
		return DefaultNotificationGrace
	case n.GraceSeconds < MinNotificationGrace:
		return MinNotificationGrace
	case n.GraceSeconds > MaxNotificationGrace:
		return MaxNotificationGrace
	}
	return n.GraceSeconds
}

// AgentsSettings is the per-agent launch toggle (Settings → Agents). Enabled
// maps an agent id (history.AgentID) to off; an absent key means enabled, so
// an upgrade keeps the pre-toggle behavior — every launchable agent was
// offered — until the user turns one off. Only explicit false hides an
// agent; true is never stored.
type AgentsSettings struct {
	Enabled map[string]bool `json:"enabled,omitempty"`
	// GrokCostGuard makes Chat refuse the Grok switches a count-billed plan
	// pays extra for (the large context window, the Fast tier; see
	// agentcatalog.Blocked). A private opt-in with no UI: off for everyone
	// unless settings.json says "grok_cost_guard": true.
	GrokCostGuard bool `json:"grok_cost_guard,omitempty"`
}

// IsEnabled reports the toggle for one agent id: an absent key (or a nil
// map) is enabled — the toggle only ever records opt-outs.
func (a AgentsSettings) IsEnabled(id string) bool {
	if value, ok := a.Enabled[id]; ok {
		return value
	}
	return true
}

// RemoteDesktopSettings is the Remote Desktop page's choice. The zero value is off with approval
// required: a phone connects only after the person at the Mac says yes.
type RemoteDesktopSettings struct {
	Enabled bool `json:"enabled,omitempty"`
	// SkipApproval connects an already-paired phone without asking each time (never the default).
	SkipApproval bool `json:"skip_approval,omitempty"`
	// Tier is the default quality: "smooth" | "standard" | "high" ("" = standard).
	Tier string `json:"tier,omitempty"`
	// Trusted are the phones the user already approved: a phone listed here connects without a prompt
	// at (or below) its Mode until the user forgets it or revokes the phone in Remote Access.
	Trusted []RemoteDesktopTrust `json:"trusted,omitempty"`
	// UnlockSaved says the Mac login password is in the encrypted credential file (never the password itself);
	// AutoUnlock lets a Control session type it by itself when the lock screen is up. Both off by default.
	UnlockSaved bool `json:"unlock_saved,omitempty"`
	AutoUnlock  bool `json:"auto_unlock,omitempty"`
	// IsolatedStage puts a fitted window on the Stage (a phone-shaped virtual display) instead of resizing it on the
	// user's screen. On by default since 2026-11-16: it is the only way a window whose app has a minimum width can be as
	// wide as the phone (a real screen leaves it clamped, and the app's text is then as large as the picture allows), and
	// it never moves the user's own screens. `isolated_stage` absent in an older file therefore means on; a person who
	// turned it off has `false` written, which the pointer keeps.
	IsolatedStage *bool `json:"isolated_stage,omitempty"`
	// PrewarmStage warms and keeps the Stage virtual display ready during a session so the first
	// window fit and window switches do not wait 1-4s for a cold CGVirtualDisplay creation. On by default.
	PrewarmStage *bool `json:"prewarm_stage,omitempty"`
	// TextSteps is the size each app's window is given on the phone, in steps of the app's own ⌘+ (bundle id → 0…8):
	// the last size the person left that app at (2026-11-19, the way Snug's zoom book works). An app that is not in the
	// map starts at DefaultTextSteps; one the person put back to its own size is kept here as 0. Only apps the helper
	// can zoom ever get an entry. Bundle ids and numbers only.
	TextSteps map[string]int `json:"text_steps,omitempty"`
}

// StageIsolated: the IsolatedStage switch, on unless the person turned it off.
func (r RemoteDesktopSettings) StageIsolated() bool {
	return r.IsolatedStage == nil || *r.IsolatedStage
}

// StagePrewarmed: the PrewarmStage switch, on unless the person turned it off (requires IsolatedStage).
func (r RemoteDesktopSettings) StagePrewarmed() bool {
	return r.StageIsolated() && (r.PrewarmStage == nil || *r.PrewarmStage)
}

const (
	// DefaultTextSteps is how far a window of an app never touched on the phone is enlarged (Snug's own default).
	DefaultTextSteps = 2
	// MaxTextSteps is the most the phone can enlarge a window; it only ever undoes what it enlarged, so 0 is the floor.
	MaxTextSteps = 8
)

// TextStepsFor is the size to give this app's window on the phone: what was remembered for it, else the default.
// An empty bundle id is no app at all: 0.
func (r RemoteDesktopSettings) TextStepsFor(bundleID string) int {
	if bundleID == "" {
		return 0
	}
	if n, ok := r.TextSteps[bundleID]; ok {
		return clampTextSteps(n)
	}
	return DefaultTextSteps
}

// RememberTextSteps records the size the person left this app at (0 = its own size, which is a choice too).
func (r *RemoteDesktopSettings) RememberTextSteps(bundleID string, steps int) {
	if bundleID == "" {
		return
	}
	if r.TextSteps == nil {
		r.TextSteps = map[string]int{}
	}
	r.TextSteps[bundleID] = clampTextSteps(steps)
}

func clampTextSteps(n int) int {
	if n < 0 {
		return 0
	}
	if n > MaxTextSteps {
		return MaxTextSteps
	}
	return n
}

// RemoteDesktopTrust is one remembered approval. DeviceID is the Host's paired-device id (a re-paired
// phone is a new id, so it is asked again); Mode is "full" or "view".
type RemoteDesktopTrust struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name,omitempty"`
	Mode     string `json:"mode"`
	Since    int64  `json:"since,omitempty"` // unix seconds
}

// RemoteAccessSettings is the Remote Access page's choice. Mode is "" / "off",
// "loopback", "lan" or "tailscale" (internal/remotehost.Mode); Address is the
// single interface address picked for lan/tailscale. Pairing codes, device
// tokens and the TLS key never live here (internal/remotehost owns them).
// The relay fields are the opt-in route through the user's own self-hosted
// alma-relay: URL is the bare https:// or wss:// base, RegistrationKey is the
// relay's shared key (a relay credential, not a Solco secret). This Mac's own
// relay connect code lives in <userDataDir>/RemoteHost/relay-secret.
type RemoteAccessSettings struct {
	// Enabled is the one Remote Access switch (product decision 2026-11-05, Tailcat-first). nil = a file from before
	// the switch: on exactly when the saved Mode listened on lan/tailscale (Off stays Off, loopback stays a
	// developer-only listener and does not turn the tunnel on). While on, the built-in Tailcat tunnel serves the
	// Host; Mode then only names the optional direct fallback (lan / tailscale) in Advanced.
	Enabled *bool  `json:"enabled,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Port    int    `json:"port,omitempty"`
	Address string `json:"address,omitempty"`

	// TailscaleEnabled / TailscaleAddress let the Host also listen on this Mac's
	// Tailscale interface concurrently alongside ModeLAN (never mutually exclusive).
	TailscaleEnabled bool   `json:"tailscale_enabled,omitempty"`
	TailscaleAddress string `json:"tailscale_address,omitempty"`

	RelayEnabled bool   `json:"relay_enabled,omitempty"`
	RelayURL     string `json:"relay_url,omitempty"`
	RelayKey     string `json:"relay_key,omitempty"`

	// P2P is the WebRTC direct path a phone may open through whichever route
	// already works. It is on by default (zero value) and only does anything
	// while the Host is on; P2PDisabled switches it off. P2PICE are the user's
	// own STUN/TURN URLs (comma separated; empty = Solco's built-in STUN list),
	// P2PTurnUser/P2PTurnPass the credential those turn: URLs share.
	P2PDisabled bool   `json:"p2p_disabled,omitempty"`
	P2PICE      string `json:"p2p_ice,omitempty"`
	P2PTurnUser string `json:"p2p_turn_user,omitempty"`
	P2PTurnPass string `json:"p2p_turn_pass,omitempty"`
}

// IsEnabled reports the Remote Access switch, deriving it for settings written before the switch existed.
func (r RemoteAccessSettings) IsEnabled() bool {
	if r.Enabled != nil {
		return *r.Enabled
	}
	if r.TailscaleEnabled {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(r.Mode)) {
	case "lan", "tailscale":
		return true
	}
	return false
}

// UsageSettings are the Usage page preferences (product decision 2026-10-30):
// which providers Solco may contact (each is opt-in, nothing is read before
// the user switches it on), the Zhipu site, and the Used/Left reading.
type UsageSettings struct {
	// Configured is set once the first-run choice was made.
	Configured bool `json:"configured,omitempty"`
	// Enabled maps a provider id (internal/usage.ID) to its opt-in.
	Enabled map[string]bool `json:"enabled,omitempty"`
	// ZhipuSite is "global" (api.z.ai, the default) or "china" (open.bigmodel.cn).
	ZhipuSite string `json:"zhipu_site,omitempty"`
	// ShowLeft shows what is left instead of what is used.
	ShowLeft bool `json:"show_left,omitempty"`
}

// VoiceSettings points dictation at an OpenAI-compatible
// /audio/transcriptions endpoint. An empty API key falls back to the
// OPENAI_API_KEY environment variable.
type VoiceSettings struct {
	// Source is "" / "api" (the endpoint below) or "chatgpt" (the sign-in
	// Codex already holds). "chatgpt" only takes effect with ChatGPTConsent.
	Source string `json:"source,omitempty"`
	// ChatGPTConsent records the user's explicit yes to using that sign-in;
	// switching back to the API endpoint clears it.
	ChatGPTConsent bool   `json:"chatgpt_consent,omitempty"`
	EndpointURL    string `json:"endpoint_url,omitempty"`
	APIKey         string `json:"api_key,omitempty"`
	Model          string `json:"model,omitempty"`
}

type GeneralSettings struct {
	Appearance    string `json:"appearance"`
	RestoreWindow bool   `json:"restore_window"`
	// Density configures the sidebar spacing (0.9 P19): "compact", "default", "comfortable".
	Density string `json:"density,omitempty"`
	// HighContrast enables accessible higher-contrast borders and text tones (0.9 P19).
	HighContrast bool `json:"high_contrast,omitempty"`
	// ChatSerif sets the Chat reading text (assistant prose) in a serif face;
	// code, tool rows and the interface stay sans. Default off.
	ChatSerif bool `json:"chat_serif,omitempty"`
	// ChatOutline shows the Chat's conversation outline / TOC (the tick rail in the
	// left gutter that jumps between your messages). Default off; always
	// persisted (no omitempty) so an omitted key reads as the default and an
	// explicit on survives, like WebViewChat.
	ChatOutline bool `json:"chat_outline"`
	// TabsPlacement says where a Workspace's Tabs live: "" or "titlebar" (the
	// default — a browser-style Tab bar takes the breadcrumb's place and the
	// sidebar tree lists only Workspaces) or "sidebar" (the tree lists Tabs
	// and Panes too). Stored as a word so an absent key means the default.
	TabsPlacement string `json:"tabs_placement,omitempty"`
	// ShowAssistants controls whether the Assistants section appears in the
	// sidebar when available. Off by default.
	ShowAssistants bool `json:"show_assistants,omitempty"`
	// AgentView is the view an Agent pane opens in when it has no remembered
	// one of its own: "" or "tui" (the terminal, the default) or "chat" (the
	// Chat page). A pane the user has switched keeps its own choice.
	AgentView string `json:"agent_view,omitempty"`
	// Onboarded records that the first-run guide was completed or skipped.
	// It only ever gates the guide on a fresh install (SettingsService
	// FreshInstall); an upgraded settings file never sees it.
	Onboarded bool `json:"onboarded,omitempty"`
	// Opacity controls the transparency of the application window shell
	// (0.50 to 1.00). An unset (0) or out-of-range value defaults to 1.00 (opaque).
	Opacity float64 `json:"opacity,omitempty"`
}

// TabsInTitleBar reports Show Tabs in Sidebar left off (the default).
func (g GeneralSettings) TabsInTitleBar() bool { return g.TabsPlacement != "sidebar" }

// AgentChatFirst reports the Chat default; anything but "chat" keeps the TUI.
func (g GeneralSettings) AgentChatFirst() bool { return g.AgentView == "chat" }

// EffectiveOpacity returns the window shell opacity, clamped to [0.50, 1.00].
// Unset or invalid values (<= 0 or > 1.00) safely default to 1.00 (fully opaque).
func (g GeneralSettings) EffectiveOpacity() float64 {
	if g.Opacity <= 0 || g.Opacity > 1.0 {
		return 1.0
	}
	if g.Opacity < 0.5 {
		return 0.5
	}
	return g.Opacity
}

type TerminalSettings struct {
	FontFamily  string  `json:"font_family"`
	FontSize    float64 `json:"font_size"`
	LineHeight  float64 `json:"line_height"`
	Scrollback  int     `json:"scrollback_bytes"`
	OptionAsAlt bool    `json:"option_as_alt"`
	// ThemeName pins a Ghostty theme by name (terminal.GhosttyTheme):
	// both window kinds use it, as Ghostty's theme = <name> does. Empty
	// follows the window's appearance with the gorex palettes.
	ThemeName string `json:"theme_name"`
	// Transparent leaves newly attached terminal views' background
	// undrawn (MyGo terminal.Transparent, Ghostty background-opacity
	// equivalent) and paints the pane card translucent, so the window's
	// gorex gradient shows through. Presentation only: it never touches
	// Herdr-owned terminal identity or program output.
	Transparent bool `json:"transparent"`
	// TUIComposerButtonY remembers the vertical anchor ratio (0.08..0.88) of
	// the right-edge TUI composer toggle button along Agent terminal cards;
	// 0 uses the default resting position.
	TUIComposerButtonY float64 `json:"tui_composer_button_y,omitempty"`
	// CursorStyle selects the default cursor shape ("block", "bar", "underline").
	// Empty defaults to "block".
	CursorStyle string `json:"cursor_style,omitempty"`
	// CursorBlink controls whether the cursor blinks by default (nil/true = blink,
	// false = steady).
	CursorBlink *bool `json:"cursor_blink,omitempty"`
	// CopyOnSelect copies pointer selections to the clipboard automatically when
	// released, matching Ghostty's copy-on-select = clipboard.
	CopyOnSelect bool `json:"copy_on_select,omitempty"`
	// ClipboardRead governs OSC 52 / OSC 5522 clipboard reads from terminal
	// programs ("ask" default, "allow", or "deny"), matching Ghostty's
	// clipboard-read setting.
	ClipboardRead string `json:"clipboard_read,omitempty"`
	// RightClickAction controls secondary-click behavior on the terminal
	// ("menu" default, "copy_or_paste", or "paste"), matching Ghostty's
	// right-click-action setting.
	RightClickAction string `json:"right_click_action,omitempty"`
	// ScrollMultiplier scales wheel and touchpad scrolling speed (0 = 1.0x
	// default, clamped to [0.5, 3.0]).
	ScrollMultiplier float64 `json:"scroll_multiplier,omitempty"`
}

// EffectiveClipboardRead returns the normalized clipboard-read policy
// ("ask", "allow", or "deny"). Empty defaults to "ask".
func (t TerminalSettings) EffectiveClipboardRead() string {
	switch strings.ToLower(strings.TrimSpace(t.ClipboardRead)) {
	case "allow":
		return "allow"
	case "deny":
		return "deny"
	default:
		return "ask"
	}
}

// EffectiveRightClickAction returns the normalized right-click action
// ("menu", "copy_or_paste", or "paste"). Empty defaults to "menu".
func (t TerminalSettings) EffectiveRightClickAction() string {
	switch strings.ToLower(strings.TrimSpace(t.RightClickAction)) {
	case "copy_or_paste":
		return "copy_or_paste"
	case "paste":
		return "paste"
	default:
		return "menu"
	}
}

// EffectiveScrollMultiplier returns the normalized scroll speed multiplier
// clamped to [0.5, 3.0], defaulting to 1.0 when unset or non-positive.
func (t TerminalSettings) EffectiveScrollMultiplier() float64 {
	if t.ScrollMultiplier <= 0 {
		return 1.0
	}
	if t.ScrollMultiplier < 0.5 {
		return 0.5
	}
	if t.ScrollMultiplier > 3.0 {
		return 3.0
	}
	return t.ScrollMultiplier
}

// EffectiveCursorStyle returns the normalized cursor style ("block", "bar", or "underline").
func (t TerminalSettings) EffectiveCursorStyle() string {
	switch strings.ToLower(strings.TrimSpace(t.CursorStyle)) {
	case "bar":
		return "bar"
	case "underline":
		return "underline"
	default:
		return "block"
	}
}

// EffectiveCursorBlink reports whether the cursor should blink by default.
func (t TerminalSettings) EffectiveCursorBlink() bool {
	return t.CursorBlink == nil || *t.CursorBlink
}

// WorkbenchSettings holds Git Workbench presentation preferences (0.10).
// DefaultCommitPrompt is the editable half of the user's commit-message
// request: style only. The safety rules are fixed in code
// (agent.BuildCommitPrompt), so editing this can't drop them. Plain
// preference text, never a secret/API key.
const DefaultCommitPrompt = `Use Conventional Commits: type(scope): imperative summary, maximum 72 characters.
Choose type from feat, fix, refactor, perf, docs, test, build, ci, chore.
Scope is optional. Prefer a concise English subject without a period.
Add a body only if it explains WHY a change was needed or meaningful tradeoffs; use short bullet points.`

// CommitAPI configures the AI commit-message generator. Endpoint is the
// base URL of an OpenAI-compatible provider; "/chat/completions" is
// appended unless already present. Model is the provider's model name.
type CommitAPI struct {
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
}

// WorkbenchSettings controls presentation and safe AI drafting preferences.
type WorkbenchSettings struct {
	// CommitAPI is the one AI commit-message channel: an OpenAI-compatible
	// chat/completions endpoint. The API key is not stored here — it lives
	// in Solco's encrypted credential file (internal/secretstore, key git.commitapi.token).
	CommitAPI CommitAPI `json:"commit_api,omitempty"`
	// CommitPrompt overrides the default commit convention, never sent
	// automatically. Per-app preferences are separate from Git operations.
	CommitPrompt string `json:"commit_prompt,omitempty"`
	// AutoFetchMinutes, when 5/15/30/60, fetches the open repository's
	// remote that often in the background (Fork's auto-fetch, user-approved
	// 2026-11-03). 0 = off (default). Fetch only: never merges or pushes.
	AutoFetchMinutes int `json:"auto_fetch_minutes,omitempty"`
	// PinnedPanes maps a Herdr instance name to its pinned Pane ids
	// (2026-10-05 sidebar review). Cosmetics only: Herdr owns panes, the
	// client only remembers which ones the user pinned to the sidebar top.
	PinnedPanes map[string][]string `json:"pinned_panes,omitempty"`
}

type ShortcutSettings struct {
	Search   string `json:"search"`
	Settings string `json:"settings"`
	Refresh  string `json:"refresh"`
	Back     string `json:"back"`
	Forward  string `json:"forward"`
}

// SessionSettings is the launch-restore snapshot of the shell's navigation
// and panel cosmetics, captured when the window hides or the app quits.
// Herdr owns every runtime fact: instance/project/tab/pane entries are hints
// that the shell re-validates against the live projection at restore time.
type SessionSettings struct {
	// Route is the shell page restored at launch ("" = /workspace).
	Route string `json:"route,omitempty"`
	// Instance/ProjectID/TabID/PaneID are selection hints.
	Instance  string `json:"instance,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	TabID     string `json:"tab_id,omitempty"`
	PaneID    string `json:"pane_id,omitempty"`
	// PaneSurfaces remembers which surface (terminal/chat) each pane was
	// last used on, so sidebar Agent clicks land where the user left them.
	PaneSurfaces map[string]string `json:"pane_surfaces,omitempty"`
	// Sidebar section visibility and tree expansion cosmetics.
	ProjectsOpen     bool     `json:"projects_open"`
	AgentsOpen       bool     `json:"agents_open"`
	ServicesOpen     bool     `json:"services_open"`
	PinsOpen         bool     `json:"pins_open"`
	ExpandedProjects []string `json:"expanded_projects,omitempty"`
	ExpandedTabs     []string `json:"expanded_tabs,omitempty"`
	TasksClosed      bool     `json:"tasks_closed,omitempty"`  // sidebar Assistants fold, inverted: old sessions stay open
	FoldedAgents     []string `json:"folded_agents,omitempty"` // sidebar Agents groups ("group:<workspace>") and parents' sub-agent lists ("sub:<terminal>") the user folded
	// SidebarTab is the sidebar view the user left on ("agents" | "terminal" |
	// "services"; "" = Agents).
	SidebarTab string `json:"sidebar_tab,omitempty"`
	// SidebarWidth is the dragged left-sidebar width (0 = the default).
	SidebarWidth int `json:"sidebar_width,omitempty"`
	// The right panel beside the Terminal and Chat (2026-11-07): whether the
	// user left it open, its page ("changes" | "files"; "" = none chosen yet)
	// and the dragged width (0 = the default). The retired 0.10 panel's
	// right_panel_* keys are no longer read, so an old session can never open
	// the new panel by itself.
	SidePanelOpen  bool   `json:"side_panel_open,omitempty"`
	SidePanelPage  string `json:"side_panel_page,omitempty"`
	SidePanelWidth int    `json:"side_panel_width,omitempty"`
	// RecentHosts are the ssh aliases last connected from Hosts (newest first).
	RecentHosts []string `json:"recent_hosts,omitempty"`
	// RecentLaunchKinds are the kinds last started from the Tab bar's "+ ▾"
	// (an agent id or "terminal"; newest first): + repeats the first, the
	// menu lists them in this order with Terminal last.
	RecentLaunchKinds []string `json:"recent_launch_kinds,omitempty"`
	// AgentsSort is the sidebar Agents list's grouping mode: "" or "time" (by
	// time with Working pinned first, the default), "workspace" / "group" (by
	// Workspace), or "status" (by status). Anything else reads as the default.
	AgentsSort string `json:"agents_sort,omitempty"`
	// AgentsSortByTime toggles whether cards within groups are sorted by update time
	// instead of the default Pane order.
	AgentsSortByTime bool `json:"agents_sort_by_time,omitempty"`
	// AgentsSortAscending is true for oldest-first when sorting by updated time.
	AgentsSortAscending bool `json:"agents_sort_ascending,omitempty"`
	// SidebarWorkspace is the global workspace filter selected above the
	// sidebar Agents section (cleaned root path; "" = All Workspaces).
	SidebarWorkspace string `json:"sidebar_workspace,omitempty"`
	// HookSessions remember, per "<instance>/<pane>", the session identity an
	// Agent's hooks announced: Herdr's own agent list carries none for some
	// providers (Claude Code), and without it Chat cannot rebind after a
	// restart until the next hook event. No conversation content.
	HookSessions map[string]HookSessionSettings `json:"hook_sessions,omitempty"`
	// ScriptPanes remembers which pane each script/command launch ran in
	// ("<instance>/<pane>" → the command's name), so Services attribution
	// and titles survive a restart. Command names only — never command
	// lines, output or paths beyond the pane's own.
	ScriptPanes map[string]string `json:"script_panes,omitempty"`
	// SessionOrder is the order the user gave this Mac's Herdr TUI sessions in
	// the footer switcher (session names; Herdr has no order of its own). Names
	// it lacks sort after it; names of sessions that are gone are harmless.
	SessionOrder []string `json:"session_order,omitempty"`
}

// HookSessionSettings is one remembered hook-reported session identity.
type HookSessionSettings struct {
	Agent      string `json:"agent"`
	Kind       string `json:"kind"`
	Source     string `json:"source,omitempty"`
	Value      string `json:"value"`
	TerminalID string `json:"terminal_id,omitempty"`
}

func Default() Settings {
	return Settings{
		SchemaVersion: CurrentSchemaVersion,
		General: GeneralSettings{
			Appearance:    "system",
			RestoreWindow: true,
			Density:       "default",
			HighContrast:  false,
			ChatOutline:   false,
			Opacity:       1.0,
		},
		Voice: VoiceSettings{
			EndpointURL: "https://api.openai.com/v1",
			Model:       "whisper-1",
		},
		Terminal: TerminalSettings{
			FontFamily:  "SF Mono",
			FontSize:    13,
			LineHeight:  1.08,
			Scrollback:  10 * 1024 * 1024,
			OptionAsAlt: true,
		},
		Workbench: WorkbenchSettings{},
		Shortcuts: ShortcutSettings{
			Search:   "Cmd+K",
			Settings: "Cmd+,",
			Refresh:  "Cmd+R",
			Back:     "Cmd+[",
			Forward:  "Cmd+]",
		},
	}
}

type Store interface {
	Load(context.Context) (Settings, error)
	Save(context.Context, Settings) error
}

// MemoryStore is useful for app-service and UI tests; production persistence
// uses FileStore.
type MemoryStore struct {
	mu       sync.RWMutex
	settings Settings
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Clone returns a deep copy of Settings so concurrent readers and failed
// updates never share or mutate maps, slices, or pointer fields.
func (s Settings) Clone() Settings {
	out := s
	if s.Workbench.PinnedPanes != nil {
		out.Workbench.PinnedPanes = make(map[string][]string, len(s.Workbench.PinnedPanes))
		for k, v := range s.Workbench.PinnedPanes {
			out.Workbench.PinnedPanes[k] = slices.Clone(v)
		}
	}
	out.Session.PaneSurfaces = maps.Clone(s.Session.PaneSurfaces)
	out.Session.ExpandedProjects = slices.Clone(s.Session.ExpandedProjects)
	out.Session.ExpandedTabs = slices.Clone(s.Session.ExpandedTabs)
	out.Session.FoldedAgents = slices.Clone(s.Session.FoldedAgents)
	out.Session.RecentHosts = slices.Clone(s.Session.RecentHosts)
	out.Session.RecentLaunchKinds = slices.Clone(s.Session.RecentLaunchKinds)
	out.Session.HookSessions = maps.Clone(s.Session.HookSessions)
	out.Session.ScriptPanes = maps.Clone(s.Session.ScriptPanes)
	out.Session.SessionOrder = slices.Clone(s.Session.SessionOrder)
	out.Usage.Enabled = maps.Clone(s.Usage.Enabled)
	out.Terminal.CursorBlink = cloneBoolPtr(s.Terminal.CursorBlink)
	out.Remote.Enabled = cloneBoolPtr(s.Remote.Enabled)
	out.RemoteDesktop.Trusted = slices.Clone(s.RemoteDesktop.Trusted)
	out.RemoteDesktop.IsolatedStage = cloneBoolPtr(s.RemoteDesktop.IsolatedStage)
	out.RemoteDesktop.PrewarmStage = cloneBoolPtr(s.RemoteDesktop.PrewarmStage)
	out.RemoteDesktop.TextSteps = maps.Clone(s.RemoteDesktop.TextSteps)
	out.Agents.Enabled = maps.Clone(s.Agents.Enabled)
	out.Notifications.Channels = slices.Clone(s.Notifications.Channels)
	return out
}

func NewMemoryStore(initial Settings) *MemoryStore {
	return &MemoryStore{settings: initial.Clone()}
}

func (s *MemoryStore) Load(ctx context.Context) (Settings, error) {
	if err := ctx.Err(); err != nil {
		return Settings{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.Clone(), nil
}

func (s *MemoryStore) Save(ctx context.Context, value Settings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.settings = value.Clone()
	s.mu.Unlock()
	return nil
}
