package feedback

/**
 * [INPUT]: 数据目录里的 web.json（口令与外网地址，0600，每次现读）、Broker（同进程的路由表）、web/index.html（frontend `bun run build:web` 的单文件产物）
 * [OUTPUT]: 对外提供 WebConfig、LoadWebConfig、WebLink、WebOpenURL、WebPort、webServer（owner.go 在 broker 所有者进程里起停）
 * [POS]: Feedback 的外部 HTTP 入口（2026-11-15 决策，修订 2026-11-09「旧 Web UI 丢弃」）：broker 所有者额外监听 127.0.0.1:3636（沿用旧 mcp-feedback 的端口与 FEEDBACK_PORT，
 *        cloudflared 隧道把外网地址指到这里），只在 web.json 有口令时才开。页面是桌面/手机共用的同一份 FeedbackPage（基于 fetch 的 mygo 垫片）；
 *        认证是单一口令（X-Access-Token 或 Bearer，常量时间比较）+ 按客户端 IP 的失败限速；API 只转发 broker 收件箱路由的白名单，
 *        读线程走脱敏快照（无 Mac 绝对路径，同手机 Host），不开 Agent 侧 /v1/asks、recall、abandon、SSE，不开「打开项目」。无 CORS 头、不读 cookie
 * [PROTOCOL]: 口令只在内存与 web.json，不进日志、不进仓库；变更白名单或脱敏规则时更新此头部，然后检查 CLAUDE.md
 */

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	webConfigName  = "web.json"
	defaultWebPort = 3636
	// 8 refused passwords from one client in 10 minutes lock that client out for 10 minutes.
	webMaxFails       = 8
	webGlobalMaxFails = 64
	webFailSpan       = 10 * time.Minute
	webLockSpan       = 10 * time.Minute
	webMaxTracks      = 4096
	webSessionCookie  = "solco_fb_session"
	webSessionTTL     = 12 * time.Hour
	webMaxSessions    = 256
)

// webPageGz is the page, gzipped by `bun run build:web` (5.6 MB single file, 1.7 MB gzipped): every browser takes it
// as is, a client without gzip gets it inflated once.
//
//go:embed web/index.html.gz
var webPageGz []byte

var (
	webPageOnce  sync.Once
	webPagePlain []byte
)

func webPageInflated() []byte {
	webPageOnce.Do(func() {
		if zr, err := gzip.NewReader(bytes.NewReader(webPageGz)); err == nil {
			webPagePlain, _ = io.ReadAll(zr)
		}
	})
	return webPagePlain
}

var webPageETag = sync.OnceValue(func() string {
	sum := sha256.Sum256(webPageGz)
	// Weak on purpose: Cloudflare drops a strong ETag from a response it may re-encode, and the page is the same
	// document whichever encoding it travels in.
	return `W/"` + hex.EncodeToString(sum[:8]) + `"`
})

// webPageModTime is when this build was made (the executable's mtime): the page changes only with the binary. It is the
// second validator because Cloudflare drops the ETag of a response it sits in front of, but passes Last-Modified.
var webPageModTime = sync.OnceValue(func() time.Time {
	exe, err := os.Executable()
	if err != nil {
		return time.Time{}
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime().UTC().Truncate(time.Second)
})

// webPageFresh reports whether the client's copy is the current page: its If-None-Match names our tag, or (with no tag
// sent) its If-Modified-Since is not older than this build.
func webPageFresh(r *http.Request, etag string, mod time.Time) bool {
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		return inm == etag
	}
	if mod.IsZero() {
		return false
	}
	ims, err := http.ParseTime(r.Header.Get("If-Modified-Since"))
	return err == nil && !mod.After(ims)
}

// WebConfig is web.json: the access password and the public address of the entry (shown in links, never in the page).
type WebConfig struct {
	URL            string `json:"url"`
	Password       string `json:"password"`
	TrustCFHeaders bool   `json:"trust_cf_headers,omitempty"`
}

// LoadWebConfig reads dir/web.json. It reports false without a password (the entry stays closed) or on a file that
// does not parse; a URL that is not https (http only toward the machine itself) is dropped rather than rejected, so
// a typo costs the links, not the entry.
func LoadWebConfig(dir string) (WebConfig, bool) {
	b, err := os.ReadFile(filepath.Join(dir, webConfigName))
	if err != nil {
		return WebConfig{}, false
	}
	var c WebConfig
	if json.Unmarshal(b, &c) != nil {
		return WebConfig{}, false
	}
	c.Password = strings.TrimSpace(c.Password)
	c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
	if c.Password == "" {
		return WebConfig{}, false
	}
	if u, err := url.Parse(c.URL); err != nil || u.Host == "" || u.User != nil || !(u.Scheme == "https" || (u.Scheme == "http" && isLoopbackHost(u.Hostname()))) {
		c.URL = ""
	}
	return c, true
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// WebBaseURL is the entry's public address from dir/web.json, "" when there is none (links then are not offered).
func WebBaseURL(dir string) string {
	c, _ := LoadWebConfig(dir)
	return c.URL
}

// WebLink is the address of a thread (and an Ask) in the web entry: the ids ride in the fragment, which a server never
// sees. "" when no base address is configured.
func WebLink(base, thread, ask string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return ""
	}
	if thread == "" {
		return base + "/"
	}
	q := url.Values{}
	q.Set("thread", thread)
	if ask != "" {
		q.Set("ask", ask)
	}
	return base + "/#" + q.Encode()
}

// WebOpenURL is WebLink for the user's own browser on this machine: it carries the password in the fragment too, so
// the page signs in by itself (the page stores it and removes it from the address). Never put this in a message.
func WebOpenURL(cfg WebConfig, thread, ask string) string {
	link := WebLink(cfg.URL, thread, ask)
	if link == "" || cfg.Password == "" {
		return link
	}
	sep := "#"
	if strings.Contains(link, "#") {
		sep = "&"
	}
	return link + sep + "token=" + url.QueryEscape(cfg.Password)
}

// WebPort is the entry's TCP port: FEEDBACK_PORT, else the old mcp-feedback port.
func WebPort() int {
	if n, err := strconv.Atoi(os.Getenv("FEEDBACK_PORT")); err == nil && n > 0 && n < 65536 {
		return n
	}
	return defaultWebPort
}

// webAllowed maps the entry's /api routes to the broker routes they forward to ({id} is carried over). Everything
// else answers 404: the entry is a smaller door than the loopback listener.
var webAllowed = []struct{ method, from, to string }{
	{"POST", "/api/asks/{id}/answer", "/v1/inbox/asks/{id}/answer"},
	{"POST", "/api/asks/{id}/end", "/v1/inbox/asks/{id}/end"},
	{"GET", "/api/asks/{id}/thumbnails", "/v1/inbox/asks/{id}/thumbnails"},
	{"GET", "/api/pick", "/v1/inbox/pick"},
	{"POST", "/api/threads/delete", "/v1/inbox/threads/delete"},
	{"POST", "/api/threads/purge", "/v1/inbox/threads/purge"},
	{"PUT", "/api/retention", "/v1/inbox/retention"},
}

type webGuard struct {
	mu     sync.Mutex
	now    func() time.Time
	track  map[string]*webTrack
	global webTrack
}

type webTrack struct {
	fails int
	first time.Time
	until time.Time
}

// locked reports how long this client must wait, 0 = free to try.
func (g *webGuard) locked(ip string) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	var wait time.Duration
	if now.Before(g.global.until) {
		wait = g.global.until.Sub(now)
	}
	if t := g.track[ip]; t != nil && now.Before(t.until) {
		if d := t.until.Sub(now); d > wait {
			wait = d
		}
	}
	return wait
}

func (g *webGuard) fail(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if g.global.first.IsZero() || now.Sub(g.global.first) > webFailSpan {
		g.global.first = now
		g.global.fails = 0
	}
	if g.global.fails++; g.global.fails >= webGlobalMaxFails {
		g.global.until = now.Add(webLockSpan)
		g.global.fails = 0
		g.global.first = now
	}
	if g.track == nil {
		g.track = map[string]*webTrack{}
	}
	t := g.track[ip]
	if t == nil {
		if len(g.track) >= webMaxTracks {
			for k, v := range g.track {
				if !now.Before(v.until) && now.Sub(v.first) > webFailSpan {
					delete(g.track, k)
				}
			}
		}
		if len(g.track) >= webMaxTracks {
			return
		}
		t = &webTrack{first: now}
		g.track[ip] = t
	} else if now.Sub(t.first) > webFailSpan {
		t.first = now
		t.fails = 0
	}
	if t.fails++; t.fails >= webMaxFails {
		t.until = now.Add(webLockSpan)
		t.fails = 0
		t.first = now
	}
}

func (g *webGuard) ok(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.track, ip)
}

// clientIP is the caller's address: behind an explicitly trusted Cloudflare
// tunnel (trustCF && loopback peer) a valid CF-Connecting-IP header names the
// real client; otherwise the direct peer address is used so loopback callers
// cannot spoof headers to evade rate limits.
func clientIP(r *http.Request, trustCF bool) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if trustCF && isLoopbackHost(host) {
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			if parsed := net.ParseIP(v); parsed != nil {
				return parsed.String()
			}
		}
	}
	return host
}

func accessToken(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-Access-Token")); v != "" {
		return v
	}
	if a := r.Header.Get("Authorization"); len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
		return strings.TrimSpace(a[7:])
	}
	return ""
}

type webSession struct {
	expires time.Time
	pwHash  [32]byte
}

type webSessions struct {
	mu    sync.Mutex
	now   func() time.Time
	items map[string]webSession
}

func (s *webSessions) issue(pwHash [32]byte) string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	tok := hex.EncodeToString(raw[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.items == nil {
		s.items = map[string]webSession{}
	}
	if len(s.items) >= webMaxSessions {
		for k, v := range s.items {
			if !now.Before(v.expires) {
				delete(s.items, k)
			}
		}
		if len(s.items) >= webMaxSessions {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range s.items {
				if oldestKey == "" || v.expires.Before(oldestExp) {
					oldestKey, oldestExp = k, v.expires
				}
			}
			if oldestKey != "" {
				delete(s.items, oldestKey)
			}
		}
	}
	s.items[tok] = webSession{expires: now.Add(webSessionTTL), pwHash: pwHash}
	return tok
}

func (s *webSessions) valid(tok string, wantHash [32]byte) bool {
	if tok == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[tok]
	if !ok {
		return false
	}
	if !s.now().Before(item.expires) {
		delete(s.items, tok)
		return false
	}
	if subtle.ConstantTimeCompare(item.pwHash[:], wantHash[:]) != 1 {
		delete(s.items, tok)
		return false
	}
	return true
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     webSessionCookie,
		Value:    tok,
		Path:     "/api/",
		MaxAge:   int(webSessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     webSessionCookie,
		Value:    "",
		Path:     "/api/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

// newWebHandler builds the entry's handler. cfg is read per request (a changed password needs no restart); src is
// where the page's Snapshot is read (the broker's own Client in production).
func newWebHandler(b *Broker, cfg func() (WebConfig, bool), src Source) http.Handler {
	inner := b.routes()
	guard := &webGuard{now: time.Now}
	sessions := &webSessions{now: time.Now}
	mux := http.NewServeMux()

	page := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		// The page is a public static asset (no secrets): revalidate with an ETag so a slow tunnel only pays the 1.7 MB once.
		etag := webPageETag()
		h.Set("Cache-Control", "no-cache")
		h.Set("ETag", etag)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Robots-Tag", "noindex")
		h.Add("Vary", "Accept-Encoding")
		mod := webPageModTime()
		if !mod.IsZero() {
			h.Set("Last-Modified", mod.Format(http.TimeFormat))
		}
		if webPageFresh(r, etag, mod) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			_, _ = w.Write(webPageGz)
			return
		}
		_, _ = w.Write(webPageInflated())
	}
	mux.HandleFunc("GET /{$}", page)
	mux.HandleFunc("GET /index.html", page)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	api := http.NewServeMux()
	api.HandleFunc("POST /api/auth/verify", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	api.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	api.HandleFunc("GET /api/feedback", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		q := r.URL.Query()
		snap, err := ReadSnapshotQuery(ctx, src, q.Get("thread"), q.Get("q"))
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": "feedback read failed"})
			return
		}
		writeJSON(w, 200, snap.Redacted())
	})
	for _, route := range webAllowed {
		api.HandleFunc(route.method+" "+route.from, func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if strings.Contains(id, "/") {
				writeJSON(w, 400, map[string]string{"error": "bad id"})
				return
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.Replace(route.to, "{id}", id, 1)
			r2.URL.RawPath = ""
			r2.RequestURI = r2.URL.Path
			inner.ServeHTTP(w, r2)
		})
	}

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		c, ok := cfg()
		ip := clientIP(r, ok && c.TrustCFHeaders)
		if wait := guard.locked(ip); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			writeJSON(w, 429, map[string]string{"error": "too many attempts"})
			return
		}
		want := sha256.Sum256([]byte(c.Password))
		tok := accessToken(r)
		got := sha256.Sum256([]byte(tok))
		authedByToken := ok && tok != "" && subtle.ConstantTimeCompare(got[:], want[:]) == 1
		var cookieVal string
		if ck, err := r.Cookie(webSessionCookie); err == nil {
			cookieVal = ck.Value
		}
		authedByCookie := ok && !authedByToken && sessions.valid(cookieVal, want)
		if !authedByToken && !authedByCookie {
			if cookieVal != "" {
				clearSessionCookie(w, r)
			}
			// A silent startup session probe without credentials shouldn't burn password guesses.
			if r.URL.Path != "/api/auth/session" || tok != "" {
				guard.fail(ip)
			}
			writeJSON(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		guard.ok(ip)
		if r.Method == http.MethodPost && r.URL.Path == "/api/auth/verify" {
			if sessionTok := sessions.issue(want); sessionTok != "" {
				setSessionCookie(w, r, sessionTok)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		api.ServeHTTP(w, r)
	})
	return mux
}

// webServer is the entry's listener, started by whichever process owns the broker. ensure is cheap and idempotent:
// the owner calls it on its tick, so a password added to web.json later (or a port that frees up) opens the entry
// without a restart.
type webServer struct {
	b    *Broker
	dir  string
	port int
	log  *slog.Logger

	srv      *http.Server
	warnedAt string
}

func newWebServer(b *Broker, dir string, log *slog.Logger) *webServer {
	return &webServer{b: b, dir: dir, port: WebPort(), log: log}
}

func (w *webServer) ensure() {
	if w.srv != nil {
		return
	}
	if _, ok := LoadWebConfig(w.dir); !ok {
		return
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(w.port)))
	if err != nil {
		// Said once per reason: the old mcp-feedback daemon may still hold the port.
		if w.warnedAt != err.Error() {
			w.warnedAt = err.Error()
			w.log.Warn("feedback web entry not started", "port", w.port, "error", err)
		}
		return
	}
	h := newWebHandler(w.b, func() (WebConfig, bool) { return LoadWebConfig(w.dir) }, NewClient(w.dir))
	w.srv = &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func(s *http.Server) {
		if err := s.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			w.log.Warn("feedback web entry stopped", "error", err)
		}
	}(w.srv)
	w.log.Info("feedback web entry serving", "port", w.port)
}

func (w *webServer) close() {
	if w.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = w.srv.Shutdown(ctx)
	_ = w.srv.Close()
	w.srv = nil
}
