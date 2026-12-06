package nativeui

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/diagnostics"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/platform"
	"github.com/thewei/solco/internal/settings"
)

/**
 * [INPUT]: 依赖 github.com/egoist/mygo, github.com/egoist/mygo/ui, settings, diagnostics
 * [OUTPUT]: 对外提供 Shell.settingsLayout/settingsGeneral/settingsTerminal/settingsDiagnostics 与 Herdr 运行时行 herdrRuntimeRow（版本检查/就地升级）
 * [POS]: nativeui 设置页面宿主与分组行容器（settingsGroup），呈现并持久化用户外观与运行时偏好
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

var appearanceOptions = []string{"System", "Light", "Dark"}

func appearanceIndex(value string) int {
	switch value {
	case "light":
		return 1
	case "dark":
		return 2
	default:
		return 0
	}
}

func appearanceFromIndex(index int) string {
	if index < 0 || index >= len(appearanceOptions) {
		return "system"
	}
	return strings.ToLower(appearanceOptions[index])
}

// settingsSection is one entry of the Settings navigation.
type settingsSection struct {
	path  string
	label string
	icon  *ui.SVG
	tone  TileTone
}

// settingsSections is the Settings inner-page navigation; it renders in the
// app sidebar while the section content owns the route area. The title bar
// names the open section from the same table (route_header.go).
var settingsSections = []settingsSection{
	{"/settings/general", "General", iconSettings, TileGray},
	{"/settings/terminal", "Terminal", iconTerminal, TileGreen},
	{"/settings/voice", "Voice", iconMic, TilePink},
	{"/settings/providers", "Agents", iconAgent, TilePurple},
	{"/settings/git", "Git", iconBranch, TileOrange},
	{usageSettingsPath, "Quota", iconQuota, TileTeal},
	{"/settings/notifications", "Notifications", iconBell, TileBlue},
	{"/settings/sessions", "Sessions", iconTrash, TileRed},
	{remoteSettingsPath, "Remote", iconGlobe, TileIndigo},
	{"/settings/about", "About", iconAbout, TileGray},
}

// settingsNav is the Settings sidebar body: the section navigation that used
// to be the page's own inner column (inner-page style). The title bar names
// the page, so the list starts at its first section.
func (s *Shell) settingsNav(c *ui.Context) {
	if s.settingsSearch(c) {
		return
	}
	for _, section := range settingsSections {
		section := section
		selected := s.router.Path() == section.path
		btn := navTileButton(c, section.icon, section.tone, section.label, selected)
		if section.path == "/settings/about" && s.hasUpdate() {
			btn.DrawOver(func(p *ui.Painter, r ui.Rect) {
				drawUpdateDot(p, c.Theme(), r.X+r.W-14, r.Y+r.H/2-3)
			})
		}
		if btn.Clicked() && !selected {
			s.router.Push(section.path)
		}
	}
}

// settingsPage is the one layout owner for Settings. The title bar names the
// open section, so the page is the scroll viewport and each section renders
// only controls.

func settingsPage(c *ui.Context, body func()) {
	ui.Column(c).Grow(1).MinWidth(0).Children(func() {
		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			contentColumn(c, formColumnWidth, func() {
				ui.Column(c).FillWidth().Padding(pageTopInset(), Spacing().XL, Spacing().XL).Gap(Spacing().XL).Children(body)
			})
		})
	})
}

func (s *Shell) settingsLayout(c *ui.Context, r *ui.Route) {
	ui.Column(c).Grow(1).MinWidth(0).Children(func() {
		r.View(c, func(r *ui.Route) {
			switch {
			case r.Match("/general") || r.Match("/"):
				r.Title("Settings · General")
				settingsPage(c, func() { s.settingsGeneral(c) })
			case r.Match("/terminal"):
				r.Title("Settings · Terminal")
				settingsPage(c, func() { s.settingsTerminal(c) })
			case r.Match("/voice"):
				r.Title("Settings · Voice")
				settingsPage(c, func() { s.settingsVoice(c) })
			case r.Match("/providers"):
				r.Title("Settings · Agents")
				settingsPage(c, func() { s.settingsProviders(c) })
			case r.Match("/git"):
				r.Title("Settings · Git")
				settingsPage(c, func() { s.settingsGit(c) })
			case r.Match("/quota"), r.Match("/usage"):
				if s.router.Path() == "/settings/usage" {
					s.router.Replace(usageSettingsPath)
				}
				r.Title("Settings · Quota")
				s.settingsQuotaPage(c)
			case r.Match("/notifications"):
				r.Title("Settings · Notifications")
				settingsPage(c, func() { s.settingsNotifications(c) })
			case r.Match("/sessions"):
				r.Title("Settings · Sessions")
				settingsPage(c, func() { s.settingsSessions(c) })
			case r.Match("/remote"), r.Match("/remote-desktop"):
				if s.router.Path() == remoteDesktopSettingsPath {
					s.router.Replace(remoteSettingsPath)
				}
				r.Title("Settings · Remote")
				settingsPage(c, func() { s.settingsRemote(c) })
			case r.Match("/about"), r.Match("/diagnostics"):
				if s.router.Path() == "/settings/diagnostics" {
					s.router.Replace("/settings/about")
				}
				r.Title("Settings · About")
				settingsPage(c, func() { s.settingsAbout(c) })
			default:
				r.Title("Settings · General")
				// Unknown sections stay usable through the canonical fallback.
				settingsPage(c, func() { s.settingsGeneral(c) })
			}
		})
	})
}

// settingSwitch is a labeled on/off preference: it reports whether the user
// flipped it this frame and the new value.
func settingSwitch(c *ui.Context, label string, on bool) (bool, bool) {
	value := on
	changed := ui.Switch(c, &value).Label(label).Changed()
	return value, changed
}

// settingCombobox is a labeled combobox preference: like settingSwitch,
// it edits a draft and reports the new value with changed.
func settingCombobox(c *ui.Context, label string, draft *string, choices []string) (string, bool) {
	value := *draft
	changed := comboField(c, &value, choices).Label(label).Changed()
	if changed {
		*draft = value
	}
	return value, changed
}

// settingText is a labeled text preference committed with Return; while it
// is not being edited it mirrors the stored value.
func (s *Shell) settingText(c *ui.Context, label, placeholder string, draft *string, stored string, password bool, commit func(v *settings.Settings, text string)) {
	field := textField(c, draft).Width(240).Label(label).Placeholder(placeholder)
	if password {
		field.Password()
	}
	if field.Submitted() {
		text := strings.TrimSpace(*draft)
		s.applySettings(func(v *settings.Settings) error {
			commit(v, text)
			return nil
		})
	}
	if !field.Focused() {
		*draft = stored
	}
}

func (s *Shell) settingsGeneral(c *ui.Context) {
	t := c.Theme()
	settingsGroup(c, "Appearance",
		row("Theme", "", func() {
			chosen := appearanceIndex(s.settings.General.Appearance)
			if segmentedControl(c, &chosen, appearanceOptions...).Label("Theme").Changed() {
				s.applySettings(func(v *settings.Settings) error {
					v.General.Appearance = appearanceFromIndex(chosen)
					return nil
				})
			}
		}),
		row("Sidebar density", "", func() {
			densityOpts := []string{"Compact", "Default", "Comfortable"}
			idx := 1
			switch s.settings.General.Density {
			case "compact":
				idx = 0
			case "comfortable":
				idx = 2
			}
			if segmentedControl(c, &idx, densityOpts...).Label("Sidebar density").Changed() {
				s.applySettings(func(v *settings.Settings) error {
					switch idx {
					case 0:
						v.General.Density = "compact"
					case 2:
						v.General.Density = "comfortable"
					default:
						v.General.Density = "default"
					}
					return nil
				})
			}
		}),
	)
	settingsGroup(c, "Window",
		row("Show Tabs in Sidebar", "On lists each Workspace's Tabs in the sidebar tree. Off (default) puts them in a Tab bar across the top of the window, like a browser.", func() {
			if on, changed := settingSwitch(c, "Show Tabs in Sidebar", !s.settings.General.TabsInTitleBar()); changed {
				s.applySettings(func(v *settings.Settings) error {
					v.General.TabsPlacement = map[bool]string{true: "sidebar", false: ""}[on]
					return nil
				})
			}
		}),
		row("Show Assistants in Sidebar", "On shows the Assistants section in the sidebar when available. Off (default) keeps it hidden.", func() {
			if on, changed := settingSwitch(c, "Show Assistants in Sidebar", s.settings.General.ShowAssistants); changed {
				s.applySettings(func(v *settings.Settings) error {
					v.General.ShowAssistants = on
					return nil
				})
			}
		}),
	)
	settingsGroup(c, "System & CLI",
		row("Command-line tool (solco)", "Installs the `solco` command in /usr/local/bin (or ~/.local/bin) to open folders and manage Solco from any terminal.", func() {
			st := platform.InspectCLIStatus()
			ui.Row(c).AlignItems(ui.Center).Gap(Spacing().M).Children(func() {
				label := "Install CLI"
				if st.Installed {
					label = "Reinstall CLI"
				}
				if regularButton(c, label).Clicked() {
					src, err := platform.FindBundledCLI()
					if err != nil {
						s.status = err.Error()
						return
					}
					res, err := platform.InstallCLI(src)
					if err != nil {
						s.status = err.Error()
						return
					}
					if res.InPath {
						s.status = fmt.Sprintf("Installed solco CLI at %s", res.InstallPath)
					} else {
						s.status = fmt.Sprintf("Installed at %s (add %s to PATH)", res.InstallPath, filepath.Dir(res.InstallPath))
					}
				}
				if st.Installed {
					ui.Text(c, st.InstallPath).FontSize(Typography().Body).TextColor(t.TextMuted)
				}
			})
		}),
		row("Default Terminal for scripts", "Sets Solco as the default application for .command and .sh shell scripts.", func() {
			isDef, _, _ := platform.DefaultTerminalStatus()
			ui.Row(c).AlignItems(ui.Center).Gap(Spacing().M).Children(func() {
				if isDef {
					ui.Text(c, "Solco is Default").FontSize(Typography().Body).TextColor(t.TextMuted)
				} else if regularButton(c, "Set as Default").Clicked() {
					if err := platform.SetDefaultTerminal(); err != nil {
						s.status = err.Error()
					} else {
						s.status = "Solco set as default terminal for shell scripts"
					}
				}
			})
		}),
	)
	if settingsDisclosure(c, "general-advanced", "Advanced", "contrast, reading, opacity, window", &s.generalAdvancedOpen) {
		settingsGroup(c, "Advanced",
			row("Increase contrast", "", func() {
				if hc, changed := settingSwitch(c, "Increase contrast", s.settings.General.HighContrast); changed {
					s.applySettings(func(v *settings.Settings) error {
						v.General.HighContrast = hc
						return nil
					})
				}
			}),
			row("Serif chat text", "Sets the assistant's reading text in Chat in a serif face. Code, tool rows and the interface stay sans.", func() {
				if on, changed := settingSwitch(c, "Serif chat text", s.settings.General.ChatSerif); changed {
					s.applySettings(func(v *settings.Settings) error {
						v.General.ChatSerif = on
						return nil
					})
				}
			}),
			row("Chat outline (TOC)", "Shows a tick rail beside the conversation that jumps between your messages. It appears once a chat has three or more of them. Default off.", func() {
				if on, changed := settingSwitch(c, "Chat outline (TOC)", s.settings.General.ChatOutline); changed {
					s.applySettings(func(v *settings.Settings) error {
						v.General.ChatOutline = on
						return nil
					})
				}
			}),
			row("Window opacity", "", func() {
				pct := math.Round(s.settings.General.EffectiveOpacity() * 100)
				ui.Row(c).AlignItems(ui.Center).Gap(Spacing().M).Children(func() {
					if ui.Slider(c, &pct, 50, 100).Step(1).Width(160).Label("Window opacity").Changed() {
						s.applySettings(func(v *settings.Settings) error {
							v.General.Opacity = pct / 100
							return nil
						})
					}
					ui.Text(c, fmt.Sprintf("%d%%", int(pct))).Width(36).FontSize(Typography().Body).TextColor(t.TextMuted)
				})
			}),
			row("Restore window position", "", func() {
				if restore, changed := settingSwitch(c, "Restore window position", s.settings.General.RestoreWindow); changed {
					s.applySettings(func(v *settings.Settings) error {
						v.General.RestoreWindow = restore
						return nil
					})
				}
			}),
		).Transition(disclosureMotion) // opens in place, as every disclosure does
	}
}

func (s *Shell) settingsTerminal(c *ui.Context) {
	settingsGroup(c, "Font",
		row("Font family", "", func() {
			s.settingText(c, "Font family", "", &s.settingsFontDraft, s.settings.Terminal.FontFamily, false,
				func(v *settings.Settings, text string) { v.Terminal.FontFamily = text })
		}),
		row("Font size", "", func() {
			size := s.settings.Terminal.FontSize
			if ui.NumberInput(c, &size, 6, 32, 1).Label("Font size").Changed() {
				s.applySettings(func(v *settings.Settings) error {
					v.Terminal.FontSize = size
					return nil
				})
			}
		}),
	)
	settingsGroup(c, "Appearance",
		row("Transparent background", "", func() {
			if transparent, changed := settingSwitch(c, "Transparent background", s.settings.Terminal.Transparent); changed {
				s.applySettings(func(v *settings.Settings) error {
					v.Terminal.Transparent = transparent
					return nil
				})
			}
		}),
		row("Theme", "", func() {
			if theme, changed := settingCombobox(c, "Theme", &s.settingsThemeDraft, terminalThemeChoices()); changed {
				name := theme
				if name == terminalThemeDefault {
					name = ""
				}
				s.applySettings(func(v *settings.Settings) error {
					v.Terminal.ThemeName = name
					return nil
				})
			}
		}),
	)
	if settingsDisclosure(c, "terminal-advanced", "Advanced", "line height, scrollback, keyboard", &s.terminalAdvancedOpen) {
		settingsGroup(c, "Behavior",
			row("Line height", "", func() {
				height := s.settings.Terminal.LineHeight
				if ui.NumberInput(c, &height, 1.0, 2.5, 0.02).Label("Line height").Changed() {
					s.applySettings(func(v *settings.Settings) error {
						v.Terminal.LineHeight = height
						return nil
					})
				}
			}),
			row("Scrollback (MB)", "", func() {
				megabytes := float64(s.settings.Terminal.Scrollback) / (1024 * 1024)
				if ui.NumberInput(c, &megabytes, 1, 1024, 1).Label("Scrollback").Changed() {
					s.applySettings(func(v *settings.Settings) error {
						v.Terminal.Scrollback = int(megabytes) * 1024 * 1024
						return nil
					})
				}
			}),
			row("Use Option as Alt", "", func() {
				if alt, changed := settingSwitch(c, "Use Option as Alt", s.settings.Terminal.OptionAsAlt); changed {
					s.applySettings(func(v *settings.Settings) error {
						v.Terminal.OptionAsAlt = alt
						return nil
					})
				}
			}),
			row("Copy on select", "Automatically copy selected terminal text to the clipboard.", func() {
				if copyOnSel, changed := settingSwitch(c, "Copy on select", s.settings.Terminal.CopyOnSelect); changed {
					s.applySettings(func(v *settings.Settings) error {
						v.Terminal.CopyOnSelect = copyOnSel
						return nil
					})
				}
			}),
			row("Cursor style", "", func() {
				cur := 0
				switch s.settings.Terminal.EffectiveCursorStyle() {
				case "bar":
					cur = 1
				case "underline":
					cur = 2
				}
				if segmentedControl(c, &cur, "Block", "Bar", "Underline").Label("Cursor style").Changed() {
					vals := []string{"block", "bar", "underline"}
					if cur >= 0 && cur < len(vals) {
						chosen := vals[cur]
						s.applySettings(func(v *settings.Settings) error {
							v.Terminal.CursorStyle = chosen
							return nil
						})
					}
				}
			}),
			row("Blinking cursor", "", func() {
				if blink, changed := settingSwitch(c, "Blinking cursor", s.settings.Terminal.EffectiveCursorBlink()); changed {
					s.applySettings(func(v *settings.Settings) error {
						b := blink
						v.Terminal.CursorBlink = &b
						return nil
					})
				}
			}),
			row("Clipboard read (OSC 52)", "Control how terminal programs read your clipboard.", func() {
				cur := 0
				switch s.settings.Terminal.EffectiveClipboardRead() {
				case "allow":
					cur = 1
				case "deny":
					cur = 2
				}
				if segmentedControl(c, &cur, "Ask", "Allow", "Deny").Label("Clipboard read").Changed() {
					vals := []string{"ask", "allow", "deny"}
					if cur >= 0 && cur < len(vals) {
						chosen := vals[cur]
						s.applySettings(func(v *settings.Settings) error {
							v.Terminal.ClipboardRead = chosen
							return nil
						})
					}
				}
			}),
			row("Right-click action", "", func() {
				cur := 0
				switch s.settings.Terminal.EffectiveRightClickAction() {
				case "copy_or_paste":
					cur = 1
				case "paste":
					cur = 2
				}
				if segmentedControl(c, &cur, "Menu", "Copy or Paste", "Paste").Label("Right-click action").Changed() {
					vals := []string{"menu", "copy_or_paste", "paste"}
					if cur >= 0 && cur < len(vals) {
						chosen := vals[cur]
						s.applySettings(func(v *settings.Settings) error {
							v.Terminal.RightClickAction = chosen
							return nil
						})
					}
				}
			}),
			row("Scroll speed", "Multiplier for mouse wheel and trackpad scrolling.", func() {
				mult := s.settings.Terminal.EffectiveScrollMultiplier()
				if ui.NumberInput(c, &mult, 0.5, 3.0, 0.25).Label("Scroll speed").Changed() {
					s.applySettings(func(v *settings.Settings) error {
						v.Terminal.ScrollMultiplier = mult
						return nil
					})
				}
			}),
		).Transition(disclosureMotion) // opens in place, as every disclosure does
	}
	ui.Text(c, "Changes apply to terminals opened afterwards.").
		FontSize(Typography().Caption).TextColor(c.Theme().TextMuted).Padding(0, 0, 0, Spacing().XS)
}

// herdrRuntimeRow is the Settings runtime row: the connected Herdr identity
// in user language, a live check, and the in-place update when the runtime
// predates the supported protocol. F173 holds here too: the wire protocol
// itself stays in the diagnostics export, never on the panel.
func (s *Shell) herdrRuntimeRow(c *ui.Context, knownVersion string) {
	t := c.Theme()
	version, protocol := knownVersion, int(s.projection.Protocol)
	if s.herdrProbe != nil {
		version, protocol = s.herdrProbe.Version, s.herdrProbe.Protocol
	}
	ui.Row(c).Gap(Spacing().S).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fallbackText(version, "connected")).FontSize(Typography().Body).TextColor(t.TextMuted)
		if protocol > 0 {
			if protocol >= herdr.MinSupportedProtocol {
				statusPill(c, "Compatible", ToneSuccess)
			} else {
				statusPill(c, "Update available", ToneWarning)
			}
		}
		ui.Box(c).Grow(1)
		switch {
		case s.herdrUpdating:
			ui.Spinner(c).Size(16, 16)
			ui.Text(c, "Updating Herdr…").FontSize(Typography().Caption).TextColor(t.Text)
		case s.herdrProbing:
			ui.Spinner(c).Size(16, 16)
		default:
			if _, local := s.herdrUpgradeTarget(); local {
				if regularButton(c, "Check").Clicked() {
					s.checkHerdrRuntime()
				}
			}
			if protocol > 0 && protocol < herdr.MinSupportedProtocol {
				if regularPrimaryButton(c, "Update Herdr").Clicked() {
					s.updateHerdrFromSettings()
				}
			}
		}
	})
	if s.herdrProbeErr != "" {
		ui.Text(c, s.herdrProbeErr).FontSize(Typography().Caption).TextColor(t.TextMuted)
	}
	if s.herdrUpdateErr != "" {
		if s.herdrUpdateNotWrbl {
			ui.Row(c).Gap(Spacing().S).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Updating Herdr needs the administrator permission, and it wasn't granted. Update it from a terminal instead, then press Check.").FontSize(Typography().Caption).TextColor(t.TextMuted)
				if s.copyAction(c, "settings-herdr-update", "Copy Update Command") {
					s.copyToClipboard(herdr.UpdateAsRootCommand)
				}
			})
		} else {
			ui.Text(c, s.herdrUpdateErr).FontSize(Typography().Caption).TextColor(t.TextMuted)
		}
	}
}

// systemName is the platform's product name for GOOS.
func systemName(goos string) string {
	if goos == "darwin" {
		return "macOS"
	}
	return goos
}

// diagLogLevels are the log filter values and the labels shown for them.
var (
	diagLogLevelValues = []string{"ALL", "INFO", "WARN", "ERROR", "DEBUG"}
	diagLogLevelLabels = []string{"All", "Info", "Warning", "Error", "Debug"}
)

// settingsDisclosure renders a collapsible strip matching remote_status.go's
// Advanced toggle (chevron + label + muted hint) and returns whether open.
func settingsDisclosure(c *ui.Context, key, label, hint string, open *bool) bool {
	return settingsDisclosureForced(c, key, label, hint, open, false)
}

func settingsDisclosureForced(c *ui.Context, key, label, hint string, open *bool, forced bool) bool {
	t := c.Theme()
	sp := Spacing()
	tokens := designTokens(t.Dark)
	shown := *open || forced
	strip := ui.ButtonBase(c.Key(key)).FillWidth().Padding(sp.S, sp.XS).Gap(sp.S).AlignItems(ui.Center).
		Justify(ui.Start).Radius(Radius().Row).FocusRing(false).Label(label)
	if strip.Hovered() {
		strip.Background(tokens.PanelHover)
	}
	strip.Children(func() {
		treeChevron(c, true, shown, t.TextMuted)
		ui.Text(c, label).FontSize(Typography().BodySmall).FontWeight(WeightMedium).TextColor(t.TextMuted)
		if hint != "" {
			ui.Text(c, hint).FontSize(Typography().Caption).TextColor(t.TextMuted)
		}
	})
	if strip.Clicked() && !forced {
		*open = !*open
	}
	return shown
}

// settingsDiagnostics renders the Runtime & Diagnostics section inside About,
// with the raw log viewer folded behind "View recent logs" by default (UX-R08).
func (s *Shell) settingsDiagnostics(c *ui.Context) {
	t := c.Theme()
	sp := Spacing()
	home, _ := os.UserHomeDir()
	snap := diagnostics.BuildSnapshot(s.projection.Version, s.projection.Protocol, s.activeInstance, home)

	settingsGroup(c, "Runtime & Diagnostics",
		row("Solco", "", func() { valueText(c, snap.SolcoVersion) }),
		row("System", "", func() { valueText(c, fmt.Sprintf("%s · %s", systemName(snap.OS), snap.Arch)) }),
		row("Herdr", "", func() { s.herdrRuntimeRow(c, snap.HerdrVersion) }),
		row("Session", "", func() { valueText(c, fallbackText(snap.ActiveInstance, "none")) }),
		row("Log file", compactSearchPath(snap.LogPath), func() {
			if snap.LogPath != "" && iconAction(c, iconFolder, "Reveal in Finder").Clicked() {
				mygo.Shell.ShowItemInFolder(snap.LogPath)
			}
		}),
	)

	ui.Row(c).Gap(sp.M).AlignItems(ui.Center).Children(func() {
		if s.copyAction(c, "settings-diagnostics", "Copy Diagnostics") {
			logs, _ := diagnostics.ReadRecentLogs(500)
			exported, err := diagnostics.BuildExportArchive(snap, logs, home)
			if err == nil {
				s.copyToClipboard(exported)
				s.diagExportStatus = "Copied to the clipboard. Secrets are redacted."
			} else {
				s.diagExportStatus = "Couldn't copy diagnostics: " + err.Error()
			}
		}
		if s.diagExportStatus != "" {
			ui.Text(c, s.diagExportStatus).FontSize(Typography().Caption).TextColor(t.TextMuted)
		}
	})

	if !settingsDisclosure(c, "about-recent-logs", "View recent logs", "filterable runtime log", &s.diagLogsOpen) {
		return
	}

	settingsCard(c, "Logs", func() {
		rawLogs, _ := diagnostics.ReadRecentLogs(5000)
		filtered := diagnostics.FilterLogs(rawLogs, s.diagLogLevelFilter, s.diagSearchQuery)

		ui.Row(c).FillWidth().Gap(sp.S).AlignItems(ui.Center).Children(func() {
			levelIdx := 0
			for i, lvl := range diagLogLevelValues {
				if lvl == s.diagLogLevelFilter {
					levelIdx = i
					break
				}
			}
			if segmentedControl(c, &levelIdx, diagLogLevelLabels...).Label("Log level").Changed() {
				s.diagLogLevelFilter = diagLogLevelValues[levelIdx]
			}

			ui.Box(c).Grow(1)
			ui.Text(c, fmt.Sprintf("%d of %d entries", len(filtered), len(rawLogs))).
				FontSize(Typography().Caption).TextColor(t.TextMuted)
		})

		ui.Scroll(c).Height(300).Background(designTokens(t.Dark).Content).
			Radius(Radius().Control).Padding(sp.S).Children(func() {
			if len(filtered) == 0 {
				ui.Text(c, "No matching entries").FontSize(Typography().Caption).TextColor(t.TextMuted)
				return
			}
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				displayLimit := len(filtered)
				if displayLimit > 100 {
					displayLimit = 100
				}
				for i := 0; i < displayLimit; i++ {
					entry := filtered[i]
					ui.Row(c).FillWidth().Gap(sp.S).AlignItems(ui.Center).Children(func() {
						tone := ToneMuted
						switch entry.Level {
						case "ERROR":
							tone = ToneError
						case "WARN":
							tone = ToneWarning
						case "INFO":
							tone = ToneInfo
						}
						statusPill(c, entry.Level, tone)
						msgText := entry.Message
						if msgText == "" {
							msgText = entry.Raw
						}
						ui.Text(c, msgText).FontSize(Typography().Caption).SingleLine().Grow(1)
					})
				}
			})
		})
	})
}
