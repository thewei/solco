package history

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgySubagentsUsesUppercaseHexForSQLite(t *testing.T) {
	root := t.TempDir()
	parentID := "abc-123-def"
	brainRoot := filepath.Join(root, "gemini", "antigravity", "brain")
	parentLog := filepath.Join(brainRoot, parentID, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(parentLog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parentLog, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dbPath := agySummaryDB(brainRoot)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, []byte("sqlite"), 0o644); err != nil {
		t.Fatal(err)
	}

	childID := "child-456"
	childLog := filepath.Join(brainRoot, childID, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(childLog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(childLog, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wantUpperHex := strings.ToUpper(hex.EncodeToString([]byte(parentID)))
	prevRunner := agySQLiteRunner
	t.Cleanup(func() { agySQLiteRunner = prevRunner })

	var seenQuery string
	agySQLiteRunner = func(db, sql string) ([]byte, error) {
		seenQuery = sql
		if !strings.Contains(sql, "'"+wantUpperHex+"'") {
			return nil, nil
		}
		row := strings.Join([]string{
			strings.ToUpper(hex.EncodeToString([]byte(childID))),
			strings.ToUpper(hex.EncodeToString([]byte("Inspect logs"))),
			strings.ToUpper(hex.EncodeToString([]byte("explorer"))),
			strings.ToUpper(hex.EncodeToString([]byte("COMPLETED"))),
			"0",
			strings.ToUpper(hex.EncodeToString([]byte("2026-12-01T10:00:00Z"))),
			"1",
		}, "|")
		return []byte(row + "\n"), nil
	}

	got := agySubagents(parentLog)
	if !strings.Contains(seenQuery, "'"+wantUpperHex+"'") {
		t.Fatalf("query did not contain uppercase hex %q: %s", wantUpperHex, seenQuery)
	}
	if len(got) != 1 || got[0].ID != childID {
		t.Fatalf("agySubagents = %+v, want 1 subagent with ID %q", got, childID)
	}
}
