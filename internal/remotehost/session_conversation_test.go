package remotehost

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thewei/solco/internal/history"
)

func conversationHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	path := filepath.Join(t.TempDir(), "old-session.jsonl")
	if err := os.WriteFile(path, []byte(claudeFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	h.srv.opts.SessionSource = func(id string) (SessionRef, bool) {
		if id == "sess-1" {
			return SessionRef{Agent: history.AgentClaudeCode, Path: path}, true
		}
		if id == "sess-gone" {
			return SessionRef{Agent: history.AgentClaudeCode, Path: filepath.Join(t.TempDir(), "missing.jsonl")}, true
		}
		return SessionRef{}, false
	}
	return h
}

func TestSessionConversationReadsAPastSessionAsTheChatState(t *testing.T) {
	h := conversationHarness(t)
	resp := h.get("/api/v3/sessions/sess-1/conversation", h.token, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body struct {
		SessionID string `json:"sessionId"`
		Working   bool   `json:"working"`
		Turns     []struct {
			User bool   `json:"user"`
			Text string `json:"text"`
		} `json:"turns"`
		Path string `json:"path"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.SessionID != "sess-1" || body.Working || len(body.Turns) != 2 || !body.Turns[0].User || body.Turns[0].Text != "Fix the parser" {
		t.Fatalf("body = %+v", body)
	}
	if body.Path != "" {
		t.Fatal("the transcript path must never reach the phone")
	}
}

func TestSessionConversationRefusalsAreNamed(t *testing.T) {
	h := conversationHarness(t)
	for _, c := range []struct {
		path, token string
		status      int
		code        string
	}{
		{"/api/v3/sessions/sess-1/conversation", "", 401, "unauthorized"},
		{"/api/v3/sessions/nope/conversation", h.token, 404, "unknown_session"},
		{"/api/v3/sessions/sess-gone/conversation", h.token, 409, "no_conversation"},
	} {
		resp := h.get(c.path, c.token, nil)
		var body struct {
			Error struct{ Code string } `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if resp.StatusCode != c.status || body.Error.Code != c.code {
			t.Fatalf("%s: got %d %q, want %d %q", c.path, resp.StatusCode, body.Error.Code, c.status, c.code)
		}
	}
	plain := newHarness(t) // no SessionSource: the route answers, the capability is absent
	resp := plain.get("/api/v3/sessions/sess-1/conversation", plain.token, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("without a source the route must be 404, got %d", resp.StatusCode)
	}
	boot, _ := io.ReadAll(plain.get("/api/v3/bootstrap", plain.token, nil).Body)
	if strings.Contains(string(boot), "sessionConversation") {
		t.Fatal("capability must be absent without a source")
	}
	served := conversationHarness(t)
	served.srv.opts.Sessions = func(context.Context, SessionsQuery) (Sessions, error) { return Sessions{}, nil }
	boot, _ = io.ReadAll(served.get("/api/v3/bootstrap", served.token, nil).Body)
	if !strings.Contains(string(boot), `"sessionConversation":true`) {
		t.Fatalf("capability missing with a source and a catalog: %s", boot)
	}
}
