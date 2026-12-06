/**
 * [INPUT]: 依赖 history.AgentGrok, `grok models` / `grok inspect --json` 只读命令, ~/.grok/config.toml
 * [OUTPUT]: 对外提供 Blocked（Grok 成本护栏）, grokBuiltins, grokModels, grokSkills, grokDefaultModel（由 Load / builtins / defaultModel 调用）
 * [POS]: Grok Build 的 Composer 目录：内置 `/` 命令表、可切模型、技能（斜杠命令）与默认模型
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

package agentcatalog

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/usage"
)

// grokEfforts are the levels `/effort` accepts. Effort is not billed extra on
// the user's plan (the large window and the Fast tier are), so it is left free;
// Blocked guards the billed switches instead.
var grokEfforts = []string{"low", "medium", "high", "xhigh"}

// grokBuiltins is the `/` popup of Grok Build 2.0.13, read from its user guide
// and the live popup. Left out on purpose: /quit, /delete, /logout (end the
// process or destroy data), /always-approve (lowers the approval level),
// /imagine, /imagine-video, /deep-research (bill extra) and the cosmetic
// toggles. `/model <id>` and `/effort <level>` are typed commands handled in
// Chat (ModelVerb / EffortVerb). The bare `/model` picker and `/context-window`
// are left out too: their steps offer the 1M window and the Fast tier, which
// the cost guard (Blocked) refuses.
func grokBuiltins() []Entry {
	return []Entry{
		{"/compact", "/compact ", "Summarize the conversation to free context", KindText},
		terminal("/resume", "Switch to another session"),
		terminal("/models", "Refresh the model list"),
		terminal("/new", "Start a new session"),
		terminal("/fork", "Fork the session at this point"),
		terminal("/rewind", "Rewind to an earlier message"),
		terminal("/tree", "Navigate the session tree"),
		terminal("/rename ", "Rename the session"),
		terminal("/context", "Show context usage"),
		terminal("/session-info", "Show session info"),
		terminal("/copy", "Copy the last response"),
		terminal("/export", "Export the conversation"),
		terminal("/history", "Search this session's prompts"),
		terminal("/plan ", "Enter plan mode"),
		terminal("/view-plan", "Preview the saved plan"),
		terminal("/goal", "Set or check an autonomous goal"),
		terminal("/loop ", "Run a prompt on an interval"),
		terminal("/btw ", "Ask a side question"),
		terminal("/memory", "Browse and manage memories"),
		terminal("/remember ", "Save a note to global memory"),
		terminal("/flush", "Wait for memory capture to finish"),
		terminal("/dream", "Run memory consolidation"),
		terminal("/hooks", "View hook configurations"),
		terminal("/mcps", "Manage MCP servers"),
		terminal("/plugins", "Manage plugins"),
		terminal("/marketplace", "Browse the plugin marketplace"),
		terminal("/skills", "Enable or disable skills"),
		terminal("/workflows", "Browse workflows"),
		terminal("/personas", "Choose a persona"),
		terminal("/config-agents", "Configure agents"),
		terminal("/settings", "Open settings"),
		terminal("/usage", "Show plan usage"),
		terminal("/privacy", "Privacy settings"),
		terminal("/doctor", "Diagnose the installation"),
		terminal("/release-notes", "View release notes"),
		terminal("/docs", "Open the user guide"),
		terminal("/feedback ", "Send feedback"),
		terminal("/import-claude", "Import Claude Code configuration"),
		terminal("/dashboard", "Open the dashboard"),
	}
}

// grokOmitted are Grok built-ins the popup does not offer (see grokBuiltins);
// their names stay reserved, so a skill of the same name is not listed either.
var grokOmitted = []string{"/login", "/logout", "/quit", "/delete", "/home", "/always-approve", "/auto-review", "/multiline",
	"/compact-mode", "/density", "/vim-mode", "/edit-prompt", "/minimal", "/theme", "/timestamps", "/tutorial",
	"/imagine", "/imagine-video", "/deep-research", "/workflow", "/model", "/m", "/effort", "/context-window"}

// grokModels lists `grok models` ("  - id" rows; the default is "  * id (default)").
func grokModels(ctx context.Context) []Model {
	return cachedModels(ctx, "grok", func(ctx context.Context) []Model {
		return parseGrokModels(string(runList(ctx, "grok", "models")))
	})
}

func parseGrokModels(out string) []Model {
	var models []Model
	for _, line := range strings.Split(out, "\n") {
		text := strings.TrimSpace(line)
		if len(text) < 3 || (text[0] != '-' && text[0] != '*') || text[1] != ' ' {
			continue
		}
		id, _, _ := strings.Cut(strings.TrimSpace(text[2:]), " ")
		// "default" is Grok's alias for the configured default, not a model.
		if id == "" || id == "default" || len(models) >= maxSkills {
			continue
		}
		models = append(models, Model{ID: id})
	}
	return models
}

// grokSkills asks Grok itself what it would load from root (`grok inspect
// --json`: project, user, plugin and bundled skills, the Claude/Cursor
// compatibility layers included) and keeps the user-invocable ones as `/name`
// rows. Falls back to scanning the common folders when the CLI is missing.
func grokSkills(ctx context.Context, home, root string) []Entry {
	if path, err := usage.FindTool("grok"); err == nil {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "inspect", "--json")
		cmd.Env = usage.ToolEnv(path)
		if root != "" {
			cmd.Dir = root
		}
		if out, err := cmd.Output(); err == nil {
			if entries, ok := parseGrokSkills(out); ok {
				return entries
			}
		}
	}
	return skills("/",
		filepath.Join(root, ".grok", "skills"), filepath.Join(root, ".agents", "skills"), filepath.Join(root, ".claude", "skills"),
		filepath.Join(home, ".grok", "skills"), filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".claude", "skills"))
}

func parseGrokSkills(data []byte) ([]Entry, bool) {
	var inspect struct {
		Skills []struct {
			Name          string `json:"name"`
			Description   string `json:"description"`
			UserInvocable *bool  `json:"userInvocable"`
		} `json:"skills"`
	}
	if json.Unmarshal(data, &inspect) != nil {
		return nil, false
	}
	builtin := map[string]bool{}
	for _, name := range grokOmitted {
		builtin[name] = true
	}
	for _, entry := range grokBuiltins() {
		builtin[entry.Name] = true
	}
	seen := map[string]bool{}
	var out []Entry
	for _, sk := range inspect.Skills {
		name := "/" + sk.Name
		// A skill that reuses a built-in name stays reachable only as
		// /plugin:name in Grok; the plain row would run the built-in.
		if sk.Name == "" || seen[name] || builtin[name] || len(out) >= maxSkills {
			continue
		}
		if sk.UserInvocable != nil && !*sk.UserInvocable {
			continue
		}
		seen[name] = true
		out = append(out, Entry{Name: name, Insert: name + " ", Detail: sk.Description, Kind: KindSkill})
	}
	return out, true
}

// grokDefaultModel reads `default = "…"` under [models] of config.toml.
func grokDefaultModel(config string) string {
	inModels := false
	for _, line := range strings.Split(config, "\n") {
		text := strings.TrimSpace(line)
		if strings.HasPrefix(text, "[") {
			inModels = text == "[models]"
			continue
		}
		if key, value, ok := strings.Cut(text, "="); inModels && ok && strings.TrimSpace(key) == "default" {
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return ""
}

// grokBlockedReason is shown when Blocked refuses a typed command.
const grokBlockedReason = "Solco blocks Grok's large context window and Fast tier: they cost extra on this plan."

var grokWindowToken = regexp.MustCompile(`^\d+(\.\d+)?[km]$`)

// Blocked reports why text must not be sent to provider's TUI ("" = fine).
// Only Grok has a guard: the user is on a count-billed plan where the large
// context window and the Fast tier cost extra. Refused: `/context-window`, a
// bare `/model` (its picker walks the same steps), and a `/model` whose
// trailing words name a window (300k, 1m, ...), Fast, or a `[setting=value]`.
// Reasoning effort is left free.
func Blocked(provider history.AgentID, text string) string {
	if provider != history.AgentGrok {
		return ""
	}
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(text)))
	if len(fields) == 0 {
		return ""
	}
	args := fields[1:]
	switch fields[0] {
	case "/context-window":
		return grokBlockedReason
	case "/model", "/m":
		if len(args) == 0 || strings.Contains(strings.Join(args, " "), "[") {
			return grokBlockedReason
		}
		for _, word := range args {
			if grokCostWord(word) {
				return grokBlockedReason
			}
		}
	}
	return ""
}

// grokCostWord is a /model argument that selects a window or the Fast tier.
func grokCostWord(word string) bool {
	return word == "fast" || grokWindowToken.MatchString(word)
}
