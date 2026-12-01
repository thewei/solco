package usage

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func jsonServer(t *testing.T, status int, body string, check func(r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func ctx5(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// ---- Claude ----

const claudeBlob = `{"claudeAiOauth":{"accessToken":"tok-claude","expiresAt":%d,"subscriptionType":"max","rateLimitTier":"default_claude_max_5x"}}`

const claudeBody = `{
 "five_hour": {"utilization": 41.0, "resets_at": "2026-10-30T15:12:00Z"},
 "seven_day": {"utilization": 87.0, "resets_at": "2026-11-01T17:00:00Z"},
 "seven_day_opus": {"utilization": 63.0, "resets_at": "2026-11-01T17:00:00Z"},
 "seven_day_sonnet": null,
 "extra_usage": {"is_enabled": false}
}`

func newTestClaude(t *testing.T, endpoint string, blob string, env map[string]string) *claude {
	t.Helper()
	home := t.TempDir()
	return &claude{
		client: newHTTPClient(), endpoint: endpoint, home: home,
		getenv:   func(k string) string { return env[k] },
		keychain: func(context.Context) ([]byte, error) { return []byte(blob), nil },
	}
}

func TestClaudeFetch(t *testing.T) {
	var gotAuth, gotBeta string
	srv := jsonServer(t, 200, claudeBody, func(r *http.Request) {
		gotAuth, gotBeta = r.Header.Get("Authorization"), r.Header.Get("anthropic-beta")
	})
	blob := fmt.Sprintf(claudeBlob, time.Now().Add(time.Hour).UnixMilli())
	snap, err := newTestClaude(t, srv.URL, blob, nil).Fetch(ctx5(t))
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer tok-claude" || gotBeta == "" {
		t.Errorf("auth = %q, beta = %q", gotAuth, gotBeta)
	}
	if snap.Plan != "Max 5×" {
		t.Errorf("plan = %q", snap.Plan)
	}
	names := []string{}
	for _, w := range snap.Windows {
		names = append(names, w.Name)
	}
	if strings.Join(names, ",") != "5-hour,Weekly,Weekly · Opus" {
		t.Errorf("windows = %v", names)
	}
	if snap.Windows[1].UsedPct != 87 || snap.Windows[1].Span != 7*24*time.Hour || snap.Windows[1].Resets.IsZero() {
		t.Errorf("weekly = %+v", snap.Windows[1])
	}
	if len(snap.Notes) != 1 || snap.Notes[0] != "Extra usage is off" {
		t.Errorf("notes = %v", snap.Notes)
	}
}

func TestClaudeCustomEndpointNeverCallsOut(t *testing.T) {
	called := false
	srv := jsonServer(t, 200, claudeBody, func(*http.Request) { called = true })
	blob := fmt.Sprintf(claudeBlob, time.Now().Add(time.Hour).UnixMilli())
	for name, c := range map[string]*claude{
		"env": newTestClaude(t, srv.URL, blob, map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:3425"}),
	} {
		if _, err := c.Fetch(ctx5(t)); !errors.Is(err, ErrCustomEndpoint) {
			t.Errorf("%s: err = %v, want ErrCustomEndpoint", name, err)
		}
	}
	// The same through ~/.claude/settings.json.
	c := newTestClaude(t, srv.URL, blob, nil)
	if err := os.MkdirAll(filepath.Join(c.home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := `{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425"}}`
	if err := os.WriteFile(filepath.Join(c.home, ".claude", "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Fetch(ctx5(t)); !errors.Is(err, ErrCustomEndpoint) {
		t.Errorf("settings.json: err = %v, want ErrCustomEndpoint", err)
	}
	if called {
		t.Fatal("a custom endpoint must not send the token to the vendor")
	}
}

func TestClaudeExpiredTokenIsNeverRefreshed(t *testing.T) {
	called := false
	srv := jsonServer(t, 200, claudeBody, func(*http.Request) { called = true })
	blob := fmt.Sprintf(claudeBlob, time.Now().Add(-time.Hour).UnixMilli())
	if _, err := newTestClaude(t, srv.URL, blob, nil).Fetch(ctx5(t)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
	if called {
		t.Fatal("an expired token must not be sent")
	}
}

func TestClaudeStatusMapping(t *testing.T) {
	blob := fmt.Sprintf(claudeBlob, time.Now().Add(time.Hour).UnixMilli())
	srv := jsonServer(t, 429, `{}`, nil)
	_, err := newTestClaude(t, srv.URL, blob, nil).Fetch(ctx5(t))
	var limited *RateLimitedError
	if !errors.As(err, &limited) {
		t.Fatalf("429: err = %v", err)
	}
	srv = jsonServer(t, 401, `{}`, nil)
	if _, err := newTestClaude(t, srv.URL, blob, nil).Fetch(ctx5(t)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401: err = %v", err)
	}
	if _, err := parseClaudeCredentials([]byte(`not json`)); !errors.Is(err, ErrSetup) {
		t.Fatalf("garbage credentials: err = %v, want ErrSetup", err)
	}
}

// ---- Cursor ----

func jwt(sub string, exp time.Time) string {
	payload := fmt.Sprintf(`{"sub":%q,"exp":%d}`, sub, exp.Unix())
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".s"
}

func TestCursorCookie(t *testing.T) {
	token := jwt("auth0|user_01ABC", time.Now().Add(time.Hour))
	got, err := cursorCookie(token)
	if err != nil {
		t.Fatal(err)
	}
	if want := "WorkosCursorSessionToken=user_01ABC%3A%3A" + token; got != want {
		t.Errorf("cookie = %q", got)
	}
	// A pasted full cookie value passes through, both spellings.
	if got, _ := cursorCookie("user_1::abc.def.ghi"); got != "WorkosCursorSessionToken=user_1%3A%3Aabc.def.ghi" {
		t.Errorf(":: form = %q", got)
	}
	if got, _ := cursorCookie("WorkosCursorSessionToken=user_1%3A%3Aabc"); got != "WorkosCursorSessionToken=user_1%3A%3Aabc" {
		t.Errorf("encoded form = %q", got)
	}
	if _, err := cursorCookie(jwt("auth0|user_1", time.Now().Add(-time.Hour))); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("expired: err = %v", err)
	}
	if _, err := cursorCookie("not-a-token"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("garbage: err = %v", err)
	}
}

const cursorBodyJSON = `{
 "billingCycleStart": "2026-10-01T00:00:00Z", "billingCycleEnd": "2026-11-01T00:00:00Z",
 "membershipType": "pro",
 "individualUsage": {
  "plan": {"enabled": true, "used": 496, "limit": 2000, "autoPercentUsed": 0, "apiPercentUsed": 44.09, "totalPercentUsed": 1.08},
  "onDemand": {"enabled": true, "used": 120, "limit": 1000}
 }
}`

func TestCursorFetch(t *testing.T) {
	var cookie string
	srv := jsonServer(t, 200, cursorBodyJSON, func(r *http.Request) { cookie = r.Header.Get("Cookie") })
	token := jwt("auth0|user_01ABC", time.Now().Add(time.Hour))
	c := &cursor{client: newHTTPClient(), endpoint: srv.URL, manual: func() string { return token },
		auto: func(context.Context) (string, error) { return "", ErrSetup }}
	snap, err := c.Fetch(ctx5(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cookie, "WorkosCursorSessionToken=user_01ABC%3A%3A") {
		t.Errorf("cookie = %q", cookie)
	}
	if snap.Plan != "Pro" || len(snap.Windows) != 3 {
		t.Fatalf("snap = %+v", snap)
	}
	total, api, od := snap.Windows[0], snap.Windows[1], snap.Windows[2]
	if api.Name != "API · monthly" || math.Abs(api.UsedPct-44.09) > 0.001 {
		t.Errorf("api = %+v", api)
	}
	if total.Name != "Total · monthly" || math.Abs(total.UsedPct-1.08) > 0.001 || total.Span != 31*24*time.Hour {
		t.Errorf("total = %+v", total)
	}
	if od.Name != "On-demand" || od.Amount != "$1.20 of $10" || math.Abs(od.UsedPct-12) > 0.001 {
		t.Errorf("on-demand = %+v", od)
	}
}

func TestCursorLegacyPlanUsesRequestCount(t *testing.T) {
	var query string
	legacy := jsonServer(t, 200, `{"gpt-4":{"maxRequestUsage":500,"numRequests":124,"numRequestsTotal":124},"startOfMonth":"2026-10-17T02:00:23.000Z"}`,
		func(r *http.Request) { query = r.URL.RawQuery })
	summary := jsonServer(t, 200, cursorBodyJSON, nil)
	token := jwt("auth0|user_01ABC", time.Now().Add(time.Hour))
	c := &cursor{client: newHTTPClient(), endpoint: summary.URL, legacyEndpoint: legacy.URL, manual: func() string { return token },
		auto: func(context.Context) (string, error) { return "", ErrSetup }}
	snap, err := c.Fetch(ctx5(t))
	if err != nil {
		t.Fatal(err)
	}
	if query != "user=user_01ABC" {
		t.Errorf("legacy query = %q", query)
	}
	if snap.Plan != "Pro · 500 requests" || len(snap.Windows) != 2 {
		t.Fatalf("snap = %+v", snap)
	}
	req, od := snap.Windows[0], snap.Windows[1]
	if req.Name != "Requests · monthly" || req.Amount != "124 of 500" || math.Abs(req.UsedPct-24.8) > 0.001 || req.Resets.IsZero() {
		t.Errorf("requests = %+v", req)
	}
	if od.Name != "On-demand" {
		t.Errorf("on-demand kept? %+v", od)
	}
}

func TestCursorNewPlanIgnoresLegacyEndpoint(t *testing.T) {
	legacy := jsonServer(t, 200, `{"gpt-4":{"maxRequestUsage":null,"numRequests":0},"startOfMonth":"2026-10-17T02:00:23.000Z"}`, nil)
	summary := jsonServer(t, 200, cursorBodyJSON, nil)
	token := jwt("auth0|user_01ABC", time.Now().Add(time.Hour))
	c := &cursor{client: newHTTPClient(), endpoint: summary.URL, legacyEndpoint: legacy.URL, manual: func() string { return token },
		auto: func(context.Context) (string, error) { return "", ErrSetup }}
	snap, err := c.Fetch(ctx5(t))
	if err != nil || snap.Plan != "Pro" || len(snap.Windows) != 3 {
		t.Fatalf("snap = %+v, err = %v", snap, err)
	}
	// A failing legacy call leaves the summary standing too.
	bad := jsonServer(t, 500, `{}`, nil)
	c.legacyEndpoint = bad.URL
	if snap, err = c.Fetch(ctx5(t)); err != nil || len(snap.Windows) != 3 {
		t.Fatalf("legacy failure broke the summary: %+v, %v", snap, err)
	}
}

func TestCursorFallsBackToAutoToken(t *testing.T) {
	srv := jsonServer(t, 200, cursorBodyJSON, nil)
	token := jwt("auth0|user_9", time.Now().Add(time.Hour))
	c := &cursor{client: newHTTPClient(), endpoint: srv.URL, manual: func() string { return "  " },
		auto: func(context.Context) (string, error) { return token, nil }}
	if _, err := c.Fetch(ctx5(t)); err != nil {
		t.Fatal(err)
	}
	c.auto = func(context.Context) (string, error) { return "", fmt.Errorf("%w: none", ErrSetup) }
	if _, err := c.Fetch(ctx5(t)); !errors.Is(err, ErrSetup) {
		t.Fatalf("no token anywhere: err = %v, want ErrSetup", err)
	}
}

// ---- Copilot ----

const copilotBodyJSON = `{
 "copilot_plan": "individual_pro", "access_type_sku": "copilot_pro_subscriber", "quota_reset_date": "2026-11-01",
 "quota_snapshots": {
  "premium_interactions": {"entitlement": 300, "remaining": 114, "percent_remaining": 38.0, "unlimited": false},
  "chat": {"entitlement": 0, "remaining": 0, "percent_remaining": 100, "unlimited": true},
  "completions": {"entitlement": 0, "remaining": 0, "percent_remaining": 100, "unlimited": true}
 }
}`

func TestCopilotFetch(t *testing.T) {
	var auth string
	srv := jsonServer(t, 200, copilotBodyJSON, func(r *http.Request) { auth = r.Header.Get("Authorization") })
	c := &copilot{client: newHTTPClient(), endpoint: srv.URL, manual: func() string { return "" },
		gh: func(context.Context) (string, error) { return "gho_x", nil }}
	snap, err := c.Fetch(ctx5(t))
	if err != nil {
		t.Fatal(err)
	}
	if auth != "token gho_x" {
		t.Errorf("auth = %q", auth)
	}
	if snap.Plan != "Pro" || len(snap.Windows) != 1 {
		t.Fatalf("snap = %+v", snap)
	}
	w := snap.Windows[0]
	if w.Name != "Premium requests · monthly" || w.Amount != "186 of 300" || w.UsedPct != 62 || w.Resets.IsZero() {
		t.Errorf("premium = %+v", w)
	}
	// A PAT saved in Settings wins over gh.
	c.manual = func() string { return "ghp_pat" }
	if _, err := c.Fetch(ctx5(t)); err != nil || auth != "token ghp_pat" {
		t.Errorf("manual token: err = %v, auth = %q", err, auth)
	}
}

func TestCopilotFreePlan(t *testing.T) {
	snap, err := parseCopilot(copilotBody{Plan: "individual", SKU: "free_limited_copilot"})
	if err == nil {
		t.Fatalf("no quotas must be an error, got %+v", snap)
	}
	var b copilotBody
	b.Plan, b.SKU = "individual", "free_limited_copilot"
	b.QuotaSnapshots.Chat = &copilotQuota{Entitlement: 200, Remaining: 200, PercentRemaining: 100}
	if snap, err = parseCopilot(b); err != nil || snap.Plan != "Free" || len(snap.Windows) != 1 {
		t.Fatalf("snap = %+v, err = %v", snap, err)
	}
}

func TestCopilotNeedsSignIn(t *testing.T) {
	c := &copilot{client: newHTTPClient(), endpoint: "http://unused", manual: func() string { return "" },
		gh: func(context.Context) (string, error) { return "", fmt.Errorf("%w: sign in", ErrSetup) }}
	if _, err := c.Fetch(ctx5(t)); !errors.Is(err, ErrSetup) {
		t.Fatalf("err = %v, want ErrSetup", err)
	}
}

// ---- Zhipu ----

const zhipuBodyJSON = `{"code":200,"success":true,"data":{"level":"pro","limits":[
 {"type":"TOKENS_LIMIT","unit":3,"number":5,"usage":1000,"currentValue":230,"percentage":23,"nextResetTime":1793362966000},
 {"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":35,"nextResetTime":1793886543000},
 {"type":"TIME_LIMIT","unit":5,"number":1,"usage":1000,"currentValue":90,"percentage":9,"nextResetTime":1796000000000}
]}}`

func TestZhipuFetch(t *testing.T) {
	var auth string
	srv := jsonServer(t, 200, zhipuBodyJSON, func(r *http.Request) { auth = r.Header.Get("Authorization") })
	z := &zhipu{client: newHTTPClient(), key: func() string { return " k-123 " }, site: func() string { return ZhipuGlobal }, endpoint: srv.URL}
	snap, err := z.Fetch(ctx5(t))
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer k-123" {
		t.Errorf("auth = %q", auth)
	}
	var names []string
	for _, w := range snap.Windows {
		names = append(names, w.Name+"="+strconv.Itoa(int(w.UsedPct)))
	}
	if got := strings.Join(names, ","); got != "5-hour=23,Weekly=35,MCP · monthly=9" {
		t.Errorf("windows = %s", got)
	}
	if snap.Plan != "Pro" || snap.Windows[2].Amount != "90 of 1000" {
		t.Errorf("snap = %+v", snap)
	}
}

func TestZhipuNeedsKey(t *testing.T) {
	z := &zhipu{client: newHTTPClient(), key: func() string { return "" }, site: func() string { return ZhipuChina }}
	if _, err := z.Fetch(ctx5(t)); !errors.Is(err, ErrSetup) {
		t.Fatalf("err = %v, want ErrSetup", err)
	}
}

func TestZhipuSitePicksHost(t *testing.T) {
	for site, host := range map[string]string{ZhipuGlobal: "api.z.ai", ZhipuChina: "open.bigmodel.cn"} {
		u, err := url.Parse(zhipuEndpoints[site])
		if err != nil || u.Host != host {
			t.Errorf("%s endpoint = %v", site, zhipuEndpoints[site])
		}
	}
}

// ---- Antigravity ----

func TestParseAntigravityPS(t *testing.T) {
	ps := `  101 /usr/sbin/cfprefsd agent
  4242 /Applications/Antigravity.app/Contents/Resources/app/extensions/antigravity/bin/language_server_macos_arm --enable_lsp --csrf_token abc-123 --extension_server_port 5555 --app_data_dir antigravity
  4300 /Applications/Windsurf.app/language_server_macos_arm --csrf_token other`
	pid, csrf, ok := parseAntigravityPS(ps)
	if !ok || pid != 4242 || csrf != "abc-123" {
		t.Fatalf("pid=%d csrf=%q ok=%v", pid, csrf, ok)
	}
	if _, _, ok := parseAntigravityPS("  1 /sbin/launchd"); ok {
		t.Fatal("no language server must report not running")
	}
}

func TestParseLsofPorts(t *testing.T) {
	out := `COMMAND  PID USER FD TYPE DEVICE SIZE/OFF NODE NAME
language 4242 w 12u IPv4 0x1 0t0 TCP 127.0.0.1:51234 (LISTEN)
language 4242 w 13u IPv4 0x2 0t0 TCP 127.0.0.1:50111 (LISTEN)
language 4242 w 14u IPv6 0x3 0t0 TCP *:50111 (LISTEN)`
	got := parseLsofPorts(out)
	if len(got) != 2 || got[0] != 50111 || got[1] != 51234 {
		t.Fatalf("ports = %v", got)
	}
}

const antigravityBodyJSON = `{"userStatus":{"userTier":{"name":"Pro"},"cascadeModelConfigData":{"clientModelConfigs":[
 {"label":"Gemini 3 Pro (High)","quotaInfo":{"remainingFraction":0.7,"resetTime":"2026-10-30T15:00:00Z"}},
 {"label":"Gemini 3 Pro (Low)","quotaInfo":{"remainingFraction":0.7,"resetTime":"2026-10-30T15:00:00Z"}},
 {"label":"Claude Sonnet 4.5","quotaInfo":{"remainingFraction":1,"resetTime":"2026-10-30T16:00:00Z"}},
 {"label":"No quota model"}
]}}}`

func TestParseAntigravityGroupsSharedQuota(t *testing.T) {
	snap, err := parseAntigravity([]byte(antigravityBodyJSON))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Plan != "Pro" || len(snap.Windows) != 2 {
		t.Fatalf("snap = %+v", snap)
	}
	g, c := snap.Windows[0], snap.Windows[1]
	if g.Name != "Gemini 3 Pro (High) +1" || g.UsedPct < 29.9 || g.UsedPct > 30.1 {
		t.Errorf("gemini = %+v", g)
	}
	if c.Name != "Claude Sonnet 4.5" || c.UsedPct != 0 {
		t.Errorf("claude = %+v", c)
	}
}

func TestAntigravityFetchSkipsDeadPorts(t *testing.T) {
	var csrf string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		csrf = r.Header.Get("X-Codeium-Csrf-Token")
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/GetUserStatus") {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(antigravityBodyJSON))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	live, _ := strconv.Atoi(u.Port())
	a := &antigravity{client: srv.Client(), discover: func(context.Context) (string, []int, error) {
		return "tok", []int{1, live}, nil // port 1 refuses
	}}
	snap, err := a.Fetch(ctx5(t))
	if err != nil {
		t.Fatal(err)
	}
	if csrf != "tok" || len(snap.Windows) != 2 {
		t.Errorf("csrf = %q, snap = %+v", csrf, snap)
	}
}

func TestAntigravityNotRunning(t *testing.T) {
	a := &antigravity{client: http.DefaultClient, discover: func(context.Context) (string, []int, error) {
		return "", nil, fmt.Errorf("%w: Antigravity is not running", ErrUnavailable)
	}}
	if _, err := a.Fetch(ctx5(t)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

// Secrets must never reach an error text.
func TestFailuresCarryNoToken(t *testing.T) {
	srv := jsonServer(t, 500, `{}`, nil)
	token := "SECRET-TOKEN-VALUE"
	z := &zhipu{client: newHTTPClient(), key: func() string { return token }, site: func() string { return "" }, endpoint: srv.URL}
	_, err := z.Fetch(ctx5(t))
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("err = %v", err)
	}
	_, detail := classify(err)
	if strings.Contains(detail, token) {
		t.Fatalf("detail leaks the token: %q", detail)
	}
}

// ---- Antigravity CLI ----

const agyCLIUsageJSON = `{"conversation_id":"","status":"SUCCESS","response":"...","command":{"name":"usage","data":{"groups":[
 {"name":"Gemini Models","buckets":[
  {"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.84,"reset_time":"2026-12-04T01:38:43Z"},
  {"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.72,"reset_time":"2026-12-01T06:31:38Z"}
 ]},
 {"name":"Claude and GPT models","buckets":[
  {"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
  {"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-01T09:15:00Z"}
 ]}
]}}}`

func TestParseAntigravityCLIParsesGroupsAndIgnoresEpochZero(t *testing.T) {
	snap, err := parseAntigravityCLI([]byte("noise line\n" + agyCLIUsageJSON + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 4 {
		t.Fatalf("windows = %+v, want 4", snap.Windows)
	}
	// Gemini Models: 5-hour first, then Weekly
	g5, gw := snap.Windows[0], snap.Windows[1]
	if g5.Group != "Gemini Models" || g5.Name != "5-hour" || g5.Span != 5*time.Hour || math.Abs(g5.UsedPct-28) > 0.001 || g5.Resets.IsZero() {
		t.Errorf("gemini 5h = %+v", g5)
	}
	if gw.Group != "Gemini Models" || gw.Name != "Weekly" || gw.Span != 7*24*time.Hour || math.Abs(gw.UsedPct-16) > 0.001 || gw.Resets.IsZero() {
		t.Errorf("gemini weekly = %+v", gw)
	}
	// Claude and GPT models: epoch-0 reset_time stays zero
	c5, cw := snap.Windows[2], snap.Windows[3]
	if c5.Group != "Claude and GPT models" || c5.Name != "5-hour" || math.Abs(c5.UsedPct-10) > 0.001 || c5.Resets.IsZero() {
		t.Errorf("3p 5h = %+v", c5)
	}
	if cw.Group != "Claude and GPT models" || cw.Name != "Weekly" || cw.UsedPct != 0 || !cw.Resets.IsZero() {
		t.Errorf("3p weekly = %+v (epoch zero reset_time must stay zero)", cw)
	}
}

func TestAntigravityCLIDoesNotInvokeWhenNotSignedIn(t *testing.T) {
	ran := false
	cli := &antigravityCLI{
		findCLI:       func(string) (string, error) { return "/usr/local/bin/agy", nil },
		files:         []string{filepath.Join(t.TempDir(), "missing")},
		keychainCheck: func(context.Context) bool { return false },
		run: func(context.Context, string) ([]byte, error) {
			ran = true
			return nil, nil
		},
		now: time.Now,
	}
	if _, err := cli.Fetch(ctx5(t)); !errors.Is(err, ErrSetup) {
		t.Fatalf("err = %v, want ErrSetup", err)
	}
	if ran {
		t.Fatal("agy must not be invoked when no saved sign-in exists (would trigger browser auth)")
	}
}

func TestAntigravityCLIFetchesWithSavedTokenFileOrKeychain(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "jetski-standalone-oauth-token")
	if err := os.WriteFile(tokenFile, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotBin string
	cli := &antigravityCLI{
		findCLI:       func(string) (string, error) { return "/opt/homebrew/bin/agy", nil },
		files:         []string{tokenFile},
		keychainCheck: func(context.Context) bool { return false },
		run: func(_ context.Context, binary string) ([]byte, error) {
			gotBin = binary
			return []byte(agyCLIUsageJSON), nil
		},
		now: time.Now,
	}
	snap, err := cli.Fetch(ctx5(t))
	if err != nil {
		t.Fatal(err)
	}
	if gotBin != "/opt/homebrew/bin/agy" || len(snap.Windows) != 4 {
		t.Fatalf("bin=%q snap=%+v", gotBin, snap)
	}
}

func TestAntigravityCLIMapsErrorsAndFallsBackToLocal(t *testing.T) {
	// Error JSON mapping
	if _, err := parseAntigravityCLI([]byte(`{"status":"ERROR","error":{"message":"429 RESOURCE_EXHAUSTED"}}`)); err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("429 err = %v", err)
	}
	if _, err := parseAntigravityCLI([]byte(`{"status":"ERROR","error":{"message":"401 UNAUTHENTICATED"}}`)); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("401 err = %v, want ErrUnauthorized", err)
	}

	// Fallback: CLI unavailable -> local language server succeeds
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(antigravityBodyJSON))
	}))
	defer localSrv.Close()
	u, _ := url.Parse(localSrv.URL)
	livePort, _ := strconv.Atoi(u.Port())
	local := &antigravity{
		client:   localSrv.Client(),
		discover: func(context.Context) (string, []int, error) { return "tok", []int{livePort}, nil },
	}
	noCLI := &antigravityCLI{
		findCLI: func(string) (string, error) { return "", fmt.Errorf("%w: agy not found", ErrSetup) },
	}
	both := &antigravityBoth{cli: noCLI, local: local}
	snap, err := both.Fetch(ctx5(t))
	if err != nil || len(snap.Windows) != 2 {
		t.Fatalf("fallback to local: snap=%+v err=%v", snap, err)
	}

	// Neither CLI sign-in nor running app -> ErrSetup
	downLocal := &antigravity{
		client: http.DefaultClient,
		discover: func(context.Context) (string, []int, error) {
			return "", nil, fmt.Errorf("%w: not running", ErrUnavailable)
		},
	}
	both = &antigravityBoth{cli: noCLI, local: downLocal}
	if _, err := both.Fetch(ctx5(t)); !errors.Is(err, ErrSetup) {
		t.Fatalf("nothing available: err = %v, want ErrSetup", err)
	}

	// RateLimitedError from CLI is propagated without falling back to local
	rateLimitedCLI := &antigravityCLI{
		findCLI:       func(string) (string, error) { return "/bin/agy", nil },
		keychainCheck: func(context.Context) bool { return true },
		run: func(context.Context, string) ([]byte, error) {
			return []byte(`{"status":"ERROR","error":{"message":"429 rate limit"}}`), nil
		},
		now: time.Now,
	}
	both = &antigravityBoth{cli: rateLimitedCLI, local: local}
	if _, err := both.Fetch(ctx5(t)); err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("rate limit must propagate: err = %v", err)
	}
}

func TestRunAgyUsageCLIAbortsImmediatelyOnAuthPrompt(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "agy")
	content := "#!/bin/sh\necho 'Authentication required. Please visit the URL to log in:'\nsleep 30\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := runAgyUsageCLI(ctx5(t), script)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("took %v to abort on auth prompt", time.Since(start))
	}
}
