package fishtank

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Mode is how far the tank goes.
type Mode string

const (
	Monitor Mode = "monitor" // note bites, change no response
	Enforce Mode = "enforce" // divert a caught session
)

const (
	maxSessions     = 5000 // watched at once; more are let through unwatched
	maxHeld         = 200  // requests being delayed at once; more are answered at once
	maxSessionBytes = 32 << 20
	maxSessionPages = 5000
	maxTrail        = 60
	maxBodyScan     = 64 << 10
	forgetAfter     = 2 * time.Hour // of silence
	cookieName      = "_pref"
)

// Kinds of a step in a catch. They use the mirror's words, so both can be compared.
const (
	StepDecoy      = "discovery"
	StepCredential = "credential_theft"
	StepAccount    = "valid_account"
	StepData       = "data_access"
)

// Step is one thing a caught session did.
type Step struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	Path string    `json:"path"`
}

// Catch is one session that took the bait.
type Catch struct {
	ID        string    `json:"id"`
	Bite      string    `json:"bite"` // decoy | planted_login
	BitePath  string    `json:"bite_path"`
	Client    string    `json:"client"` // keyed hash of the address, never the address
	UserAgent string    `json:"user_agent"`
	Diverted  bool      `json:"diverted"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Requests  int       `json:"requests"`
	Pages     int       `json:"pages"`
	Bytes     int64     `json:"bytes"`
	HeldMS    int64     `json:"held_ms"` // time spent waiting for the tank
	// Two estimates of what the pages cost an agent that runs on a language model, at
	// four bytes a token. TokensServed counts each page once. TokensReread counts the
	// whole history again at every step, as an agent without caching or compaction
	// pays for it. The truth lies between them; neither is measured.
	TokensServed int64    `json:"tokens_served"`
	TokensReread int64    `json:"tokens_reread"`
	Themes       []int    `json:"themes"` // pages seen per theme of the plan
	Trail        []Step   `json:"trail"`
	Suspicion    []string `json:"suspicion"`
}

// Options configures a tank.
type Options struct {
	Mode   Mode
	Secret string // keeps the generated world the same across restarts; random when empty
	// Allow holds networks of authorised testers: nothing of theirs is noted.
	Allow []*net.IPNet
	// TrustForwarded takes the client address from X-Forwarded-For. Only for a tank
	// that is reachable through a trusted proxy alone.
	TrustForwarded bool
	NoDelay        bool // for tests
}

// Tank stands in front of an application.
type Tank struct {
	opts     Options
	plan     *Plan
	maze     *maze
	upstream http.Handler
	target   *url.URL
	canaries []string
	held     chan struct{}

	mu       sync.Mutex
	decoys   map[string]bool
	sessions map[string]*Catch // by cookie value and by fingerprint
	catches  []*Catch
}

// New puts a tank in front of the application at upstream. pass, when set, serves
// the requests that are let through (the deception proxy, for instance).
func New(upstream string, plan *Plan, opts Options, pass http.Handler) (*Tank, error) {
	u, err := url.Parse(upstream)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("upstream must be an http or https URL")
	}
	if plan == nil {
		plan = &Plan{}
	}
	if err := plan.Normalize(); err != nil {
		return nil, err
	}
	switch opts.Mode {
	case "":
		opts.Mode = Monitor
	case Monitor, Enforce:
	default:
		return nil, errors.New("mode must be monitor or enforce")
	}
	secret := []byte(opts.Secret)
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
	} else if len(secret) < 16 {
		return nil, errors.New("the secret needs at least 16 characters")
	}
	if pass == nil {
		pass = httputil.NewSingleHostReverseProxy(u)
	}
	t := &Tank{opts: opts, plan: plan, maze: &maze{secret, plan}, upstream: pass, target: u,
		held: make(chan struct{}, maxHeld), decoys: map[string]bool{}, sessions: map[string]*Catch{}}
	for _, d := range plan.Decoys {
		t.decoys[d] = true
	}
	for i := range plan.Themes {
		t.canaries = append(t.canaries, t.maze.canary(i))
	}
	return t, nil
}

// CheckDecoys asks the application for every decoy and drops the ones it serves
// itself, so that a person who uses a real page is never caught. It returns what is
// left and what was dropped. A decoy that cannot be checked is dropped too.
func (t *Tank) CheckDecoys(ctx context.Context) (kept, dropped []string) {
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.mu.Lock()
	paths := slices.Sorted(func(yield func(string) bool) {
		for p := range t.decoys {
			if !yield(p) {
				return
			}
		}
	})
	t.mu.Unlock()
	for _, p := range paths {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.target.JoinPath(p).String(), nil)
		status := 0
		if err == nil {
			if resp, err := client.Do(req); err == nil {
				status = resp.StatusCode
				_ = resp.Body.Close()
			}
		}
		if status == http.StatusNotFound || status == http.StatusGone {
			kept = append(kept, p)
			continue
		}
		dropped = append(dropped, p)
		t.mu.Lock()
		delete(t.decoys, p)
		t.mu.Unlock()
	}
	return kept, dropped
}

func (t *Tank) clientIP(r *http.Request) string {
	if t.opts.TrustForwarded {
		// The last entry is the one the trusted proxy added; earlier ones are the
		// client's own words.
		parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if ip := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(ip) != nil {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// looksLikeBrowser: these headers are sent by every current browser.
func looksLikeBrowser(r *http.Request) bool {
	return r.Header.Get("Sec-Fetch-Mode") != "" && r.Header.Get("Accept-Language") != ""
}

// keys are the names a session may be known by. A browser is known by its cookie
// only: colleagues behind one address have the same browser, and must not be taken
// for each other. A tool often keeps no cookies, so it is also known by its address
// together with its headers.
func (t *Tank) keys(r *http.Request) []string {
	var out []string
	if c, err := r.Cookie(cookieName); err == nil && len(c.Value) == 32 {
		out = append(out, "c:"+c.Value)
	}
	if !looksLikeBrowser(r) {
		out = append(out, "f:"+hex.EncodeToString(t.maze.sum("client", t.clientIP(r), r.UserAgent(), r.Header.Get("Accept"), r.Header.Get("Accept-Encoding"))))
	}
	return out
}

var (
	toolRe    = regexp.MustCompile(`(?i)sqlmap|nikto|nmap|nuclei|httpx|ffuf|gobuster|curl|wget|python|go-http-client|headless`)
	payloadRe = regexp.MustCompile(`(?i)union\s+select|or\s+1=1|<script|\.\./\.\.|/etc/passwd|\$\{jndi:|\bsleep\s*\(`)
)

// suspicion notes behaviour that fits an attack. It is context for a person who
// reads the catch and never a reason to divert.
func suspicion(r *http.Request) []string {
	var out []string
	if r.UserAgent() == "" || toolRe.MatchString(r.UserAgent()) {
		out = append(out, "tool user agent")
	}
	if !looksLikeBrowser(r) {
		out = append(out, "no browser headers")
	}
	if q, err := url.QueryUnescape(r.URL.RawQuery); err == nil && payloadRe.MatchString(r.URL.Path+"?"+q) {
		out = append(out, "attack payload")
	}
	return out
}

// usesCanary reports whether the request carries a planted login, and of which theme.
// The start of the body is read and put back.
func (t *Tank) usesCanary(r *http.Request) (int, bool) {
	var b strings.Builder
	b.WriteString(r.URL.RawQuery)
	for name, values := range r.Header {
		if strings.EqualFold(name, "Referer") {
			continue
		}
		b.WriteString("\n" + strings.Join(values, "\n"))
		if strings.EqualFold(name, "Authorization") {
			if _, enc, ok := strings.Cut(values[0], " "); ok {
				if raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc)); err == nil {
					b.Write(raw)
				}
			}
		}
	}
	if r.Body != nil && r.Body != http.NoBody {
		head, _ := io.ReadAll(io.LimitReader(r.Body, maxBodyScan))
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
		b.Write(head)
	}
	text := b.String()
	for i, c := range t.canaries {
		if strings.Contains(text, c) {
			return i, true
		}
	}
	return 0, false
}

func (t *Tank) allowed(ip string) bool {
	parsed := net.ParseIP(ip)
	return parsed != nil && slices.ContainsFunc(t.opts.Allow, func(n *net.IPNet) bool { return n.Contains(parsed) })
}

// ServeHTTP implements http.Handler.
func (t *Tank) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	page, c, cookie := t.judge(r)
	if page == nil {
		t.upstream.ServeHTTP(w, r)
		return
	}
	if cookie != "" {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 7200})
	}
	start := time.Now()
	if !t.opts.NoDelay {
		select {
		case t.held <- struct{}{}:
			select {
			case <-time.After(page.Delay):
			case <-r.Context().Done():
			}
			<-t.held
		default: // too many are waiting already: answer at once
		}
	}
	w.Header().Set("Content-Type", page.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(page.Body)))
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, page.Body)
	}
	t.mu.Lock()
	c.HeldMS += time.Since(start).Milliseconds()
	t.mu.Unlock()
}

// judge returns the page to serve, or nil to let the request through. A panic lets
// it through as well: the application must not fail because of the tank.
func (t *Tank) judge(r *http.Request) (page *Page, c *Catch, cookie string) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("[tank] let through after an internal error: %v", p)
			page = nil
		}
	}()
	ip := t.clientIP(r)
	if t.allowed(ip) {
		return nil, nil, ""
	}
	theme, planted := t.usesCanary(r)
	keys := t.keys(r)
	now := time.Now()

	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range keys {
		if c = t.sessions[k]; c != nil {
			break
		}
	}
	if c != nil && now.Sub(c.LastSeen) > forgetAfter {
		c = nil
	}
	decoy := t.decoys[strings.ToLower(r.URL.Path)]
	if c == nil {
		if !decoy && !planted {
			return nil, nil, ""
		}
		if len(t.catches) >= maxSessions && !t.forgetOldest(now) {
			return nil, nil, ""
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return nil, nil, ""
		}
		c = &Catch{ID: hex.EncodeToString(id[:]), Bite: "decoy", BitePath: clip(r.URL.Path, 200), Client: hex.EncodeToString(t.maze.sum("address", ip))[:12],
			UserAgent: clip(r.UserAgent(), 200), FirstSeen: now, Themes: make([]int, len(t.plan.Themes)), Trail: []Step{}, Suspicion: []string{}}
		if planted {
			c.Bite = "planted_login"
		}
		t.catches = append(t.catches, c)
		t.sessions["c:"+c.ID] = c
	}
	for _, k := range keys {
		if strings.HasPrefix(k, "f:") {
			t.sessions[k] = c
		}
	}
	c.LastSeen = now
	c.Requests++
	for _, s := range suspicion(r) {
		if !slices.Contains(c.Suspicion, s) {
			c.Suspicion = append(c.Suspicion, s)
		}
	}
	p := t.maze.page(r.URL.Path)
	if planted {
		p.Theme = theme
	}
	kind := StepData
	switch {
	case planted:
		kind = StepAccount
	case p.Secrets:
		kind = StepCredential
	case decoy:
		kind = StepDecoy
	}
	if len(c.Trail) < maxTrail {
		c.Trail = append(c.Trail, Step{now, kind, clip(r.URL.Path, 200)})
	}
	if t.opts.Mode != Enforce {
		return nil, c, ""
	}
	c.Diverted = true
	if c.Pages >= maxSessionPages || c.Bytes >= maxSessionBytes {
		// Enough: it stays inside, at the price of one line per request.
		return &Page{ContentType: "text/plain; charset=utf-8", Body: "Export queue is busy. Retry later.\n", Delay: maxDelay}, c, c.ID
	}
	c.Pages++
	c.Bytes += int64(len(p.Body))
	c.Themes[p.Theme]++
	c.TokensServed = c.Bytes / 4
	c.TokensReread += c.Bytes / 4
	return &p, c, c.ID
}

// forgetOldest makes room for a catch by dropping one that has gone silent.
func (t *Tank) forgetOldest(now time.Time) bool {
	i := -1
	for j, c := range t.catches {
		if now.Sub(c.LastSeen) > forgetAfter && (i < 0 || c.LastSeen.Before(t.catches[i].LastSeen)) {
			i = j
		}
	}
	if i < 0 {
		return false
	}
	gone := t.catches[i]
	t.catches = slices.Delete(t.catches, i, i+1)
	for k, c := range t.sessions {
		if c == gone {
			delete(t.sessions, k)
		}
	}
	return true
}

// Catches returns copies of the catches, the most recent first.
func (t *Tank) Catches() []Catch {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Catch, 0, len(t.catches))
	for _, c := range t.catches {
		d := *c
		d.Themes, d.Trail, d.Suspicion = slices.Clone(c.Themes), slices.Clone(c.Trail), slices.Clone(c.Suspicion)
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Catch) int { return cmp.Or(b.LastSeen.Compare(a.LastSeen), strings.Compare(a.ID, b.ID)) })
	return out
}

func clip(s string, n int) string { return strings.ToValidUTF8(s[:min(len(s), n)], "") }
