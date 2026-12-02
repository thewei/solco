package personalagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Gap R07: a static guard so no new code path can quietly default a Worker to
// another provider. Provider names may appear only where Solco reads the
// user's own provider config (MCP registry, effort flags).
func TestGapR07NoHiddenProviderDefaults(t *testing.T) {
	allowed := map[string]bool{"mcp.go": true, "persona.go": true}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || allowed[f] {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "//") || strings.Contains(line, "`json:") {
				continue
			}
			for _, p := range []string{`"claude"`, `"codex"`, `"cursor"`, `"pi"`} {
				if strings.Contains(line, p) {
					t.Errorf("%s:%d names provider %s outside the OMP rollout allow-list", f, i+1, p)
				}
			}
		}
	}
}
