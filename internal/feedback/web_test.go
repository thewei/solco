package feedback

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeWeb(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, webConfigName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadWebConfig(t *testing.T) {
	dir := t.TempDir()
	if _, ok := LoadWebConfig(dir); ok {
		t.Fatal("no file: the entry stays closed")
	}
	writeWeb(t, dir, `{"url":"https://fb.example.com"}`)
	if _, ok := LoadWebConfig(dir); ok {
		t.Fatal("no password: the entry stays closed")
	}
	writeWeb(t, dir, `{broken`)
	if _, ok := LoadWebConfig(dir); ok {
		t.Fatal("a file that does not parse keeps it closed")
	}
	writeWeb(t, dir, `{"url":"https://fb.example.com/ ","password":" pw "}`)
	c, ok := LoadWebConfig(dir)
	if !ok || c.Password != "pw" || c.URL != "https://fb.example.com" {
		t.Fatalf("trimmed config: %+v %v", c, ok)
	}
	for _, bad := range []string{"http://fb.example.com", "ftp://x", "https://u:p@x.example", "not a url", ""} {
		writeWeb(t, dir, `{"url":`+jsonString(bad)+`,"password":"pw"}`)
		c, ok := LoadWebConfig(dir)
		if !ok || c.URL != "" {
			t.Fatalf("url %q: the entry opens, the links are dropped: %+v %v", bad, c, ok)
		}
	}
	writeWeb(t, dir, `{"url":"http://127.0.0.1:3636","password":"pw"}`)
	if c, _ := LoadWebConfig(dir); c.URL != "http://127.0.0.1:3636" {
		t.Fatalf("plain http is fine toward this machine: %q", c.URL)
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestWebLinks(t *testing.T) {
	if got := WebLink("", "t1", ""); got != "" {
		t.Fatalf("no base, no link: %q", got)
	}
	if got := WebLink("https://fb.example.com/", "", ""); got != "https://fb.example.com/" {
		t.Fatalf("list link: %q", got)
	}
	if got := WebLink("https://fb.example.com", "t1", "a1"); got != "https://fb.example.com/#ask=a1&thread=t1" {
		t.Fatalf("thread link: %q", got)
	}
	cfg := WebConfig{URL: "https://fb.example.com", Password: "p w&1"}
	if got := WebOpenURL(cfg, "t1", ""); got != "https://fb.example.com/#thread=t1&token=p+w%261" {
		t.Fatalf("open url keeps the password in the fragment only: %q", got)
	}
	if got := WebOpenURL(cfg, "", ""); got != "https://fb.example.com/#token=p+w%261" {
		t.Fatalf("open url without a thread: %q", got)
	}
	if strings.Contains(WebLink(cfg.URL, "t1", "a1"), "token") {
		t.Fatal("a shared link never carries the password")
	}
}

func TestWebPort(t *testing.T) {
	t.Setenv("FEEDBACK_PORT", "")
	if WebPort() != 3636 {
		t.Fatal("the old mcp-feedback port is the default")
	}
	t.Setenv("FEEDBACK_PORT", "4001")
	if WebPort() != 4001 {
		t.Fatal("FEEDBACK_PORT overrides")
	}
	t.Setenv("FEEDBACK_PORT", "99999")
	if WebPort() != 3636 {
		t.Fatal("an impossible port falls back")
	}
}

// webRig is a broker (memory store, loopback client) with the web handler in front of it.
type webRig struct {
	t      *testing.T
	b      *Broker
	web    *httptest.Server
	client *Client
}

func newWebRig(t *testing.T) *webRig {
	t.Helper()
	dir := t.TempDir()
	token, _ := EnsureToken(dir)
	b := &Broker{Store: NewMemory(), Token: token}
	loop := httptest.NewServer(NewHandler(b))
	t.Cleanup(loop.Close)
	writeEndpoint(t, dir, loop.Listener.Addr().String())
	writeWeb(t, dir, `{"url":"https://fb.example.com","password":"open-sesame"}`)
	client := NewClient(dir)
	web := httptest.NewServer(newWebHandler(b, func() (WebConfig, bool) { return LoadWebConfig(dir) }, client))
	t.Cleanup(web.Close)
	return &webRig{t: t, b: b, web: web, client: client}
}

func (r *webRig) do(method, path, token string, body any, mut ...func(*http.Request)) (int, []byte, http.Header) {
	r.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, r.web.URL+path, rd)
	if token != "" {
		req.Header.Set("X-Access-Token", token)
	}
	for _, m := range mut {
		m(req)
	}
	resp, err := http.DefaultTransport.RoundTrip(req) // no transparent gzip: the test reads the bytes as sent
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out, resp.Header
}

func TestWebServesThePageWithoutAToken(t *testing.T) {
	r := newWebRig(t)
	code, body, h := r.do("GET", "/", "", nil, func(q *http.Request) { q.Header.Set("Accept-Encoding", "gzip") })
	if code != 200 || h.Get("Content-Encoding") != "gzip" || h.Get("Cache-Control") != "no-cache" || h.Get("ETag") == "" {
		t.Fatalf("page: %d %v", code, h)
	}
	// A slow tunnel pays the 1.7 MB once: a revalidation with the same tag is a bodyless 304.
	tag := h.Get("ETag")
	code304, body304, _ := r.do("GET", "/", "", nil, func(q *http.Request) { q.Header.Set("If-None-Match", tag) })
	if code304 != 304 || len(body304) != 0 {
		t.Fatalf("revalidate: %d, %d bytes", code304, len(body304))
	}
	// Cloudflare drops the ETag on its way out; Last-Modified survives, so the same revalidation works by date.
	if lm := h.Get("Last-Modified"); lm != "" {
		if c, b, _ := r.do("GET", "/", "", nil, func(q *http.Request) { q.Header.Set("If-Modified-Since", lm) }); c != 304 || len(b) != 0 {
			t.Fatalf("revalidate by date: %d, %d bytes", c, len(b))
		}
		if c, _, _ := r.do("GET", "/", "", nil, func(q *http.Request) { q.Header.Set("If-Modified-Since", "Mon, 02 Jan 2006 15:04:05 GMT") }); c != 200 {
			t.Fatalf("an older copy gets the page: %d", c)
		}
	} else {
		t.Fatal("no Last-Modified: the executable's mtime should be readable in tests")
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	html, _ := io.ReadAll(zr)
	if !strings.Contains(string(html), "<title>Solco Feedback</title>") || !strings.Contains(string(html), "/api/feedback") {
		t.Fatal("the embedded page is not the web build (run `bun run build:web` in frontend)")
	}
	code, plain, h := r.do("GET", "/", "", nil)
	if code != 200 || h.Get("Content-Encoding") != "" || !bytes.Equal(plain, html) {
		t.Fatalf("a client without gzip gets the inflated page: %d %q", code, h.Get("Content-Encoding"))
	}
	if code, _, _ := r.do("GET", "/healthz", "", nil); code != 200 {
		t.Fatalf("healthz: %d", code)
	}
	if code, _, _ := r.do("GET", "/other", "", nil); code != 404 {
		t.Fatalf("unknown path: %d", code)
	}
	if _, _, h := r.do("GET", "/", "", nil); h.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("no CORS headers, ever")
	}
}

func TestWebAPIRequiresThePassword(t *testing.T) {
	r := newWebRig(t)
	if code, _, _ := r.do("GET", "/api/feedback", "", nil); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _, _ := r.do("GET", "/api/feedback", "nope", nil); code != 401 {
		t.Fatalf("wrong token: %d", code)
	}
	if code, _, _ := r.do("POST", "/api/auth/verify", "open-sesame", nil); code != 200 {
		t.Fatalf("verify: %d", code)
	}
	if code, _, _ := r.do("GET", "/api/feedback", "", nil, func(q *http.Request) { q.Header.Set("Authorization", "Bearer open-sesame") }); code != 200 {
		t.Fatalf("bearer works like the header: %d", code)
	}
}

func TestWebClosedWithoutAPasswordRefusesEverything(t *testing.T) {
	dir := t.TempDir()
	b := &Broker{Store: NewMemory(), Token: "tok"}
	h := newWebHandler(b, func() (WebConfig, bool) { return LoadWebConfig(dir) }, NewClient(dir))
	req := httptest.NewRequest("GET", "/api/feedback", nil)
	req.Header.Set("X-Access-Token", "")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("an empty token must not match an empty password: %d", rec.Code)
	}
}

func TestWebLocksOutAClientThatGuesses(t *testing.T) {
	dir := t.TempDir()
	token, _ := EnsureToken(dir)
	b := &Broker{Store: NewMemory(), Token: token}
	loop := httptest.NewServer(NewHandler(b))
	t.Cleanup(loop.Close)
	writeEndpoint(t, dir, loop.Listener.Addr().String())
	writeWeb(t, dir, `{"url":"https://fb.example.com","password":"open-sesame","trust_cf_headers":true}`)
	client := NewClient(dir)
	web := httptest.NewServer(newWebHandler(b, func() (WebConfig, bool) { return LoadWebConfig(dir) }, client))
	t.Cleanup(web.Close)
	r := &webRig{t: t, b: b, web: web, client: client}
	guess := func(ip string) int {
		code, _, _ := r.do("GET", "/api/feedback", "wrong", nil, func(q *http.Request) { q.Header.Set("CF-Connecting-IP", ip) })
		return code
	}
	for i := 0; i < webMaxFails; i++ {
		if c := guess("203.0.113.9"); c != 401 {
			t.Fatalf("guess %d: %d", i, c)
		}
	}
	if c := guess("203.0.113.9"); c != 429 {
		t.Fatalf("locked out: %d", c)
	}
	code, _, h := r.do("GET", "/api/feedback", "open-sesame", nil, func(q *http.Request) { q.Header.Set("CF-Connecting-IP", "203.0.113.9") })
	if code != 429 || h.Get("Retry-After") == "" {
		t.Fatalf("even the right password waits out the lock: %d %q", code, h.Get("Retry-After"))
	}
	if code, _, _ := r.do("GET", "/api/feedback", "open-sesame", nil, func(q *http.Request) { q.Header.Set("CF-Connecting-IP", "198.51.100.7") }); code != 200 {
		t.Fatalf("another client is unaffected: %d", code)
	}
}

func TestWebIgnoresSpoofedCFHeaderByDefault(t *testing.T) {
	r := newWebRig(t)
	for i := 0; i < webMaxFails; i++ {
		spoofed := "203.0.113." + strconv.Itoa(i+1)
		code, _, _ := r.do("GET", "/api/feedback", "wrong", nil, func(q *http.Request) { q.Header.Set("CF-Connecting-IP", spoofed) })
		if code != 401 {
			t.Fatalf("guess %d: %d", i, code)
		}
	}
	// Spoofing yet another CF-Connecting-IP must still be locked out on the loopback peer.
	code, _, _ := r.do("GET", "/api/feedback", "open-sesame", nil, func(q *http.Request) { q.Header.Set("CF-Connecting-IP", "198.51.100.99") })
	if code != 429 {
		t.Fatalf("expected 429 when CF-Connecting-IP is not trusted, got %d", code)
	}
}

func TestWebGuardTableFullPreservesLocksAndTripsGlobalLimit(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	g := &webGuard{now: func() time.Time { return now }}
	for i := 0; i < webMaxFails; i++ {
		g.fail("attacker")
	}
	if g.locked("attacker") == 0 {
		t.Fatal("attacker should be locked")
	}
	// Flood past webMaxTracks with distinct IPs.
	for i := 0; i < webMaxTracks+100; i++ {
		g.fail("flood-" + strconv.Itoa(i))
	}
	if g.locked("attacker") == 0 {
		t.Fatal("existing lock was wiped when track map filled")
	}
	if g.locked("brand-new-ip") == 0 {
		t.Fatal("global failure limit did not trigger under distributed flood")
	}
}

func TestWebGuardLockExpires(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	g := &webGuard{now: func() time.Time { return now }}
	for i := 0; i < webMaxFails; i++ {
		g.fail("a")
	}
	if g.locked("a") == 0 {
		t.Fatal("locked")
	}
	now = now.Add(webLockSpan + time.Second)
	if g.locked("a") != 0 {
		t.Fatal("the lock ends")
	}
	// Failures spread over more than the window never add up.
	for i := 0; i < webMaxFails*2; i++ {
		g.fail("b")
		now = now.Add(webFailSpan/2 + time.Second)
	}
	if g.locked("b") != 0 {
		t.Fatal("slow failures do not lock")
	}
	g.fail("c")
	g.ok("c")
	if _, held := g.track["c"]; held {
		t.Fatal("a success clears the record")
	}
}

func TestWebSnapshotIsRedactedAndAnswersFlowThrough(t *testing.T) {
	r := newWebRig(t)
	repo := mkRepo(t)
	ctx := context.Background()
	askID, threadID, err := r.client.Create(ctx, CreateInput{CallerInfo: "Cursor Agent - ship", Client: "cursor", ProjectRoot: repo, Questions: q1("Deploy?")})
	if err != nil {
		t.Fatal(err)
	}

	code, body, _ := r.do("GET", "/api/feedback?thread="+threadID, "open-sesame", nil)
	if code != 200 {
		t.Fatalf("snapshot: %d %s", code, body)
	}
	var snap Snapshot
	if err := json.Unmarshal(body, &snap); err != nil || !snap.Online || snap.Waiting != 1 || snap.Detail == nil {
		t.Fatalf("snapshot: %v %+v", err, snap)
	}
	if snap.Detail.ProjectRoot != "" || snap.Detail.ProjectKey != "" || snap.Detail.CallerInfo != "" || strings.Contains(string(body), repo) {
		t.Fatalf("the web never sees a Mac path: %s", body)
	}

	// The same thread is whole on the desktop's side.
	if full, err := r.client.Thread(ctx, threadID); err != nil || full.ProjectRoot == "" {
		t.Fatalf("redaction copies, never edits the stored thread: %v %+v", err, full)
	}

	code, body, _ = r.do("POST", "/api/asks/"+askID+"/answer", "open-sesame", map[string]any{"answers": map[string]Answer{"a": {Selected: []string{"x"}}}})
	if code != 200 {
		t.Fatalf("answer: %d %s", code, body)
	}
	res := r.b.Store.Result(askID)
	if res.Status != "answered" {
		t.Fatalf("the Agent's ask is answered: %+v", res)
	}
	if code, _, _ := r.do("POST", "/api/asks/"+askID+"/end", "open-sesame", map[string]any{}); code != 409 {
		t.Fatalf("an answered ask is final: %d", code)
	}
	code, body, _ = r.do("GET", "/api/asks/"+askID+"/thumbnails", "open-sesame", nil)
	if code != 200 || !strings.Contains(string(body), `"thumbnails"`) {
		t.Fatalf("thumbnails: %d %s", code, body)
	}
	if code, _, _ := r.do("PUT", "/api/retention", "open-sesame", map[string]int{"days": 30}); code != 200 {
		t.Fatalf("retention: %d", code)
	}
	if code, body, _ := r.do("POST", "/api/threads/purge", "open-sesame", map[string]any{"olderThanDays": 30, "dryRun": true}); code != 200 || !strings.Contains(string(body), "matched") {
		t.Fatalf("purge dry run: %d %s", code, body)
	}
	if code, body, _ := r.do("POST", "/api/threads/delete", "open-sesame", map[string]any{"ids": []string{threadID}}); code != 200 || !strings.Contains(string(body), "deleted") {
		t.Fatalf("delete: %d %s", code, body)
	}
}

// The web door is smaller than the loopback one: the Agent's own routes, recall, abandon, the raw thread (with its Mac
// path) and the event stream are not reachable through it, with or without the password.
func TestWebDoesNotExposeTheAgentSide(t *testing.T) {
	r := newWebRig(t)
	repo := mkRepo(t)
	askID, threadID, err := r.client.Create(context.Background(), CreateInput{CallerInfo: "x", Client: "cursor", ProjectRoot: repo, Questions: q1("?")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/asks"},
		{"GET", "/api/asks/" + askID},
		{"POST", "/api/asks/" + askID + "/abandon"},
		{"GET", "/api/recall"},
		{"GET", "/api/threads/" + threadID},
		{"GET", "/api/stream"},
		{"GET", "/api/inbox/threads/" + threadID},
		{"GET", "/v1/inbox/threads/" + threadID},
		{"POST", "/v1/asks"},
		{"GET", "/v1/health"},
		{"GET", "/v1/inbox/stream"},
	} {
		code, body, _ := r.do(c.method, c.path, "open-sesame", map[string]any{})
		if code != 404 && code != 405 {
			t.Fatalf("%s %s must not be served: %d %s", c.method, c.path, code, body)
		}
		if strings.Contains(string(body), repo) {
			t.Fatalf("%s %s leaked a path", c.method, c.path)
		}
	}
	if code, _, _ := r.do("POST", "/api/asks/a%2Fb/answer", "open-sesame", map[string]any{"answers": map[string]any{}}); code == 200 {
		t.Fatal("an id with a slash must not be forwarded")
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// The owner (Run) opens the entry on FEEDBACK_PORT once web.json holds a password, and an Agent's ask made through the
// loopback broker is answered through the web door: the whole path, over real sockets.
func TestRunOpensTheWebEntryAndAnAskIsAnsweredThroughIt(t *testing.T) {
	port := freePort(t)
	t.Setenv("FEEDBACK_PORT", strconv.Itoa(port))
	dir := filepath.Join(t.TempDir(), "Feedback")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeWeb(t, dir, `{"url":"https://fb.example.com","password":"open-sesame"}`)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = Run(ctx, Options{Dir: dir, Retry: 20 * time.Millisecond}); close(done) }()
	defer func() { cancel(); <-done }()

	base := "http://127.0.0.1:" + strconv.Itoa(port)
	waitFor(t, func() bool {
		resp, err := http.Get(base + "/healthz")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200
	})
	repo := mkRepo(t)
	askID, threadID, err := NewClient(dir).Create(context.Background(), CreateInput{CallerInfo: "Cursor Agent", Client: "cursor", ProjectRoot: repo, Questions: q1("Ship?")})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path, token string) (int, string) {
		req, _ := http.NewRequest("GET", base+path, nil)
		req.Header.Set("X-Access-Token", token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := get("/api/feedback", ""); code != 401 {
		t.Fatalf("no password: %d", code)
	}
	code, body := get("/api/feedback?thread="+threadID, "open-sesame")
	if code != 200 || !strings.Contains(body, "Ship?") || strings.Contains(body, repo) {
		t.Fatalf("snapshot: %d %s", code, body)
	}
	raw, _ := json.Marshal(map[string]any{"answers": map[string]Answer{"a": {Selected: []string{"x"}}}})
	req, _ := http.NewRequest("POST", base+"/api/asks/"+askID+"/answer", bytes.NewReader(raw))
	req.Header.Set("X-Access-Token", "open-sesame")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("answer: %v %v", err, resp)
	}
	resp.Body.Close()
	res, err := NewClient(dir).Result(context.Background(), askID)
	if err != nil || res.Status != "answered" || res.Answers["a"].Selected[0] != "x" {
		t.Fatalf("the Agent sees the browser's answer: %v %+v", err, res)
	}
}

func TestRunKeepsTheWebEntryClosedWithoutAPassword(t *testing.T) {
	port := freePort(t)
	t.Setenv("FEEDBACK_PORT", strconv.Itoa(port))
	dir := filepath.Join(t.TempDir(), "Feedback")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = Run(ctx, Options{Dir: dir, Retry: 20 * time.Millisecond}); close(done) }()
	defer func() { cancel(); <-done }()
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(dir, endpointName)); return err == nil })
	if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 300*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("the entry opened without a password")
	}
}

func TestWebSessionCookieAuthAndPasswordRotation(t *testing.T) {
	dir := t.TempDir()
	token, _ := EnsureToken(dir)
	b := &Broker{Store: NewMemory(), Token: token}
	loop := httptest.NewServer(NewHandler(b))
	t.Cleanup(loop.Close)
	writeEndpoint(t, dir, loop.Listener.Addr().String())
	writeWeb(t, dir, `{"url":"https://fb.example.com","password":"open-sesame"}`)
	client := NewClient(dir)
	web := httptest.NewServer(newWebHandler(b, func() (WebConfig, bool) { return LoadWebConfig(dir) }, client))
	t.Cleanup(web.Close)
	r := &webRig{t: t, b: b, web: web, client: client}

	code, _, h := r.do("POST", "/api/auth/verify", "open-sesame", nil)
	if code != 200 {
		t.Fatalf("verify: %d", code)
	}
	setCookie := h.Get("Set-Cookie")
	if !strings.Contains(setCookie, webSessionCookie+"=") || !strings.Contains(setCookie, "HttpOnly") || !strings.Contains(setCookie, "SameSite=Strict") {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie, got %q", setCookie)
	}
	cookiePair := strings.SplitN(setCookie, ";", 2)[0]

	// Cookie authenticates subsequent API calls without X-Access-Token.
	if code, _, _ := r.do("GET", "/api/auth/session", "", nil, func(q *http.Request) { q.Header.Set("Cookie", cookiePair) }); code != 200 {
		t.Fatalf("session check with cookie: %d", code)
	}
	if code, _, _ := r.do("GET", "/api/feedback", "", nil, func(q *http.Request) { q.Header.Set("Cookie", cookiePair) }); code != 200 {
		t.Fatalf("feedback with cookie: %d", code)
	}

	// Rotating the password immediately invalidates existing session cookies.
	writeWeb(t, dir, `{"url":"https://fb.example.com","password":"new-password"}`)
	if code, _, _ := r.do("GET", "/api/feedback", "", nil, func(q *http.Request) { q.Header.Set("Cookie", cookiePair) }); code != 401 {
		t.Fatalf("rotated password must invalidate session cookie, got %d", code)
	}
}
