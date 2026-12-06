package history

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

/**
 * [INPUT]: 依赖 grok.go / cursor_store.go 的 grokDialect、cursor_test.go 的假仓库与消息夹具、（可用时）真实 sqlite3 命令行
 * [OUTPUT]: TestGrokStoreMatchesCursorStream, TestGrokListRefs, TestGrokStoreFile, TestResolveLiveSourceGrok, TestGrokLiveMatchesBatch
 * [POS]: Grok Build 2.0.13 session.sqlite 形状（真机 2026-12-06：cursorDiskKV `agentKv:blob:<hex>`、ItemTable `agentHost:sessionManifest.latestRootBlobIdHex` / `agentHost:turnModel.modelId`、meta.json `workspacePaths/isArchived`）的回归锁；
 *        核心断言：同一份消息图经 Grok 落表读出，与经 Cursor 落表读出的合成流逐字节相同
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

// seedGrokSQLite writes the fake store as Grok Build's host keeps it.
func seedGrokSQLite(t *testing.T, store *fakeCursorStore, path string) {
	t.Helper()
	binary, err := sqlite3Binary()
	if err != nil {
		t.Skip("no sqlite3 on this machine")
	}
	manifest, _ := json.Marshal(map[string]any{"sessionId": "s", "origin": "host-native", "latestRootBlobIdHex": store.root})
	turn, _ := json.Marshal(map[string]any{"modelId": store.model, "parameters": []any{}})
	var script strings.Builder
	script.WriteString("pragma journal_mode=wal; create table ItemTable (key text unique on conflict replace, value blob); create table cursorDiskKV (key text unique on conflict replace, value blob);")
	for id, data := range store.blobs {
		script.WriteString("insert into cursorDiskKV values('agentKv:blob:" + id + "', X'" + hex.EncodeToString(data) + "');")
	}
	script.WriteString("insert into ItemTable values('agentHost:sessionManifest','" + string(manifest) + "');")
	script.WriteString("insert into ItemTable values('agentHost:turnModel','" + string(turn) + "');")
	if out, err := exec.Command(binary, path, script.String()).CombinedOutput(); err != nil {
		t.Fatalf("seed: %v: %s", err, out)
	}
}

func TestGrokStoreMatchesCursorStream(t *testing.T) {
	store := newFakeCursorStore()
	store.model = "gemini-3.8-flash"
	store.setRoot(cursorFixtureMessages(store)...)
	dir := t.TempDir()
	cursorPath := filepath.Join(dir, "store.db")
	grokPath := filepath.Join(dir, "sess", grokStoreName)
	_ = os.MkdirAll(filepath.Dir(grokPath), 0o755)
	seedCursorSQLite(t, store, cursorPath)
	seedGrokSQLite(t, store, grokPath)

	cursor := readAll(t, NewCursorStoreSource(cursorPath))
	grok := readAll(t, NewCursorStoreSource(grokPath))
	if cursor == "" || cursor != grok {
		t.Fatalf("the same message graph must read identically through both dialects\ncursor: %q\ngrok:   %q", cursor, grok)
	}
	state := parseCursorStream(t, grok)
	if len(state.messages) != 3 || state.messages[1].Text != "Run the tests" || state.unknownLines != 0 {
		t.Fatalf("grok read: %+v (unknown %d)", state.messages, state.unknownLines)
	}
	if state.model == nil || *state.model != "gemini-3.8-flash" {
		t.Fatalf("model comes from agentHost:turnModel: %v", state.model)
	}
}

func TestGrokSummaryMatchesFullParse(t *testing.T) {
	store := newFakeCursorStore()
	store.model = "gemini-3.8-flash"
	store.setRoot(cursorFixtureMessages(store)...)
	dir := filepath.Join(t.TempDir(), "sess-1")
	_ = os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, grokStoreName)
	seedGrokSQLite(t, store, path)
	_ = os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"title":"Run the tests please","workspacePaths":["/work/app"],"createdAtMs":1000,"updatedAtMs":2000,"isArchived":true,"latestRootBlobIdHex":"`+store.root+`"}`), 0o600)
	ref := SessionFileRef{Agent: AgentGrok, NativeID: "sess-1", FilePath: path}

	full, err := ParseCursorTranscript(ref)
	if err != nil {
		t.Fatal(err)
	}
	light, err := summarizeCursorTranscript(ref)
	if err != nil {
		t.Fatal(err)
	}
	if full.Meta.Key != "grok:sess-1" || full.Meta.Title != "Run the tests please" || full.Meta.ProjectPath != "/work/app" || !full.Meta.Archived {
		t.Fatalf("meta.json rules the row: %+v", full.Meta)
	}
	if light.Meta.Title != full.Meta.Title || light.Meta.MessageCount != full.Meta.MessageCount || light.Meta.Archived != full.Meta.Archived {
		t.Fatalf("list-row read must match the full parse: light %+v full %+v", light.Meta, full.Meta)
	}
}

func TestGrokListRefs(t *testing.T) {
	root := t.TempDir()
	mk := func(id, meta string, wal bool) {
		dir := filepath.Join(root, id)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, grokStoreName), []byte("12345"), 0o600)
		if meta != "" {
			_ = os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o600)
		}
		if wal {
			_ = os.WriteFile(filepath.Join(dir, grokStoreName+"-wal"), []byte("123"), 0o600)
		}
	}
	mk("used", `{"title":"x","latestRootBlobIdHex":"`+strings.Repeat("ab", 32)+`"}`, true)
	mk("blank", `{"title":"","latestRootBlobIdHex":"`+emptyBlobHex+`"}`, false)
	mk("nometa", "", false)
	refs, err := grokListRefs(SourceRoot{Agent: AgentGrok, Directory: root})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, ref := range refs {
		if ref.Agent != AgentGrok {
			t.Fatalf("ref carries its provider: %+v", ref)
		}
		got[ref.NativeID] = ref.SizeBytes
	}
	if len(got) != 2 || got["used"] != 8 || got["nometa"] != 5 {
		t.Fatalf("refs: %v (WAL counts, a session still on the empty root is skipped)", got)
	}
}

func TestGrokStoreFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "0a43349d-baa0-4053-b7ac-b71d037801af")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, grokStoreName), []byte("x"), 0o600)
	if got, ok := grokStoreFile(root, "0a43349d-baa0-4053-b7ac-b71d037801af"); !ok || got != filepath.Join(dir, grokStoreName) {
		t.Fatalf("lookup by id: %q %v", got, ok)
	}
	for _, bad := range []string{"", ".", "..", "../x", "a/b", "missing"} {
		if _, ok := grokStoreFile(root, bad); ok {
			t.Fatalf("%q must not resolve", bad)
		}
	}
}

func TestResolveLiveSourceGrok(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GROK_HOME", "")
	dir := filepath.Join(home, ".grok", "agent-host", "sessions", "sess-1")
	_ = os.MkdirAll(dir, 0o755)
	store := filepath.Join(dir, grokStoreName)
	_ = os.WriteFile(store, []byte("x"), 0o600)
	got, err := ResolveLiveSource(home, AgentGrok, "id", "herdr:grok", "sess-1")
	if err != nil || got != store {
		t.Fatalf("by id: %q, %v", got, err)
	}
	if _, err := ResolveLiveSource(home, AgentGrok, "id", "herdr:grok", "unknown"); !errors.Is(err, ErrLiveSourceUnresolved) {
		t.Fatalf("unknown session must fail closed: %v", err)
	}
	// The transcript export path a Grok hook reports maps onto the store.
	got, err = ResolveLiveSource(home, AgentGrok, "path", "solco", "/x/projects/p/agent-transcripts/sess-1/sess-1.jsonl")
	if err != nil || got != store {
		t.Fatalf("by transcript path: %q, %v", got, err)
	}
}

func TestGrokHomeOverride(t *testing.T) {
	t.Setenv("GROK_HOME", "/custom/grok")
	if got := grokSessionsRoot("/home/me"); got != "/custom/grok/agent-host/sessions" {
		t.Fatalf("GROK_HOME moves the root: %q", got)
	}
	t.Setenv("GROK_HOME", "")
	if got := grokSessionsRoot("/home/me"); got != "/home/me/.grok/agent-host/sessions" {
		t.Fatalf("default root: %q", got)
	}
}

// Live tail of a Grok session folds to the same rows as parsing it whole.
func TestGrokLiveMatchesBatch(t *testing.T) {
	store := newFakeCursorStore()
	store.model = "gemini-3.8-flash"
	store.setRoot(cursorFixtureMessages(store)...)
	dir := filepath.Join(t.TempDir(), "sess-1")
	_ = os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, grokStoreName)
	seedGrokSQLite(t, store, path)

	decoder, err := NewLiveDecoder(AgentGrok)
	if err != nil {
		t.Fatalf("Grok has a live decoder: %v", err)
	}
	if _, ok := NewLiveSource(AgentGrok, path).(*CursorStoreSource); !ok {
		t.Fatal("Grok live source is the store source")
	}
	watcher := NewLiveWatcher(NewLiveSource(AgentGrok, path), decoder)
	if _, err := watcher.Poll(); err != nil {
		t.Fatalf("poll: %v", err)
	}
	batch, err := ParseCursorTranscript(SessionFileRef{Agent: AgentGrok, NativeID: "sess-1", FilePath: path})
	if err != nil {
		t.Fatal(err)
	}
	live := decoder.current()
	if len(live) != len(batch.Mainline) || len(live) != 3 {
		t.Fatalf("live %d rows vs batch %d", len(live), len(batch.Mainline))
	}
	for i := range live {
		if live[i].Role != batch.Mainline[i].Role || live[i].Text != batch.Mainline[i].Text || len(live[i].ToolCalls) != len(batch.Mainline[i].ToolCalls) {
			t.Fatalf("row %d differs: live %+v batch %+v", i, live[i], batch.Mainline[i])
		}
	}
}

func TestResolveGrokActiveSessionID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GROK_HOME", "")
	sessionsRoot := grokSessionsRoot(home)
	for _, id := range []string{"sess-old", "sess-new", "sess-cwd"} {
		dir := filepath.Join(sessionsRoot, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, grokStoreName), []byte("sqlite"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	activeJSON := `[
		{"session_id":"sess-old","pid":1001,"cwd":"/repo/a","opened_at":"2026-12-06T00:00:00Z"},
		{"session_id":"sess-new","pid":1001,"cwd":"/repo/a","opened_at":"2026-12-06T00:05:00Z"},
		{"session_id":"sess-cwd","pid":2002,"cwd":"/repo/b","opened_at":"2026-12-06T00:10:00Z"}
	]`
	if err := os.WriteFile(filepath.Join(grokHome(home), "active_sessions.json"), []byte(activeJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	// Exact PID match picks the newest session opened by that PID.
	if got := ResolveGrokActiveSessionID(home, []int{1001}, "/repo/a"); got != "sess-new" {
		t.Fatalf("PID match = %q, want sess-new", got)
	}
	// Unambiguous CWD fallback works before foreground PIDs are populated.
	if got := ResolveGrokActiveSessionID(home, nil, "/repo/b"); got != "sess-cwd" {
		t.Fatalf("CWD fallback = %q, want sess-cwd", got)
	}
	// Unknown CWD returns empty.
	if got := ResolveGrokActiveSessionID(home, nil, "/repo/none"); got != "" {
		t.Fatalf("unknown CWD = %q, want empty", got)
	}
}
