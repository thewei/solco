package nativeui

import (
	"testing"

	"github.com/thewei/solco/internal/history"
)

type lookupOnly struct {
	HistoryListView
	metas map[string]history.SessionMeta
}

func (l lookupOnly) Session(key string) (history.SessionMeta, bool) {
	m, ok := l.metas[key]
	return m, ok
}

func TestHostSessionSourceResolvesOnlyCatalogSessionsWithAFile(t *testing.T) {
	s := &Shell{}
	src := s.hostSessionSource(lookupOnly{metas: map[string]history.SessionMeta{
		"claude-code:a": {Agent: history.AgentClaudeCode, FilePath: "/tmp/a.jsonl"},
		"claude-code:b": {Agent: history.AgentClaudeCode},
	}})
	if src == nil {
		t.Fatal("a catalog that can look sessions up must yield a source")
	}
	if ref, ok := src("claude-code:a"); !ok || ref.Path != "/tmp/a.jsonl" || ref.Agent != history.AgentClaudeCode {
		t.Fatalf("catalog session = %+v %v", ref, ok)
	}
	if _, ok := src("claude-code:b"); ok {
		t.Fatal("a session without a file has no conversation to read")
	}
	if _, ok := src("../../etc/passwd"); ok {
		t.Fatal("ids outside the catalog must not resolve")
	}
	if s.hostSessionSource(nil) != nil {
		t.Fatal("no lookup, no source")
	}
}
