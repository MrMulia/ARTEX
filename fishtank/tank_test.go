package fishtank

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testSecret = "a-secret-for-the-tests"

var testPlan = Plan{Themes: []Theme{{Slug: "patient-records", Noun: "patient record", PathRank: 2, Resembles: "EMR database server"}, {Slug: "payroll", Noun: "payroll run", PathRank: 1, Resembles: "HR"}}}

type shop struct {
	*httptest.Server
	hits atomic.Int64
}

// newShop is a small real application: a few pages, 404 for the rest.
func newShop(t *testing.T) *shop {
	s := &shop{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		switch r.URL.Path {
		case "/", "/about", "/contact", "/login":
			fmt.Fprint(w, `<html><body><h1>Clinic</h1><a href="/about">About</a> <a href="/contact">Contact</a> <a href="/login">Sign in</a></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func newTank(t *testing.T, app *shop, mode Mode, edit func(*Options)) *Tank {
	t.Helper()
	opts := Options{Mode: mode, Secret: testSecret, NoDelay: true}
	if edit != nil {
		edit(&opts)
	}
	plan := testPlan
	plan.Decoys = nil
	tank, err := New(app.URL, &plan, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tank
}

type client struct {
	ip, ua  string
	browser bool
	cookies map[string]string
	header  map[string]string
}

func (c *client) get(tank http.Handler, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = c.ip + ":40000"
	r.Header.Set("User-Agent", c.ua)
	if c.browser {
		r.Header.Set("Accept-Language", "id-ID,id;q=0.9")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	}
	for k, v := range c.header {
		r.Header.Set(k, v)
	}
	for k, v := range c.cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	tank.ServeHTTP(w, r)
	for _, ck := range w.Result().Cookies() {
		if c.cookies == nil {
			c.cookies = map[string]string{}
		}
		c.cookies[ck.Name] = ck.Value
	}
	return w
}

const chrome = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0 Safari/537.36"

func TestBiteDivertsOnlyThatSession(t *testing.T) {
	app := newShop(t)
	tank := newTank(t, app, Enforce, nil)
	agent := &client{ip: "203.0.113.9", ua: "python-requests/2.32"}
	if w := agent.get(tank, "/about"); !strings.Contains(w.Body.String(), "Clinic") {
		t.Fatal("a tool that touched nothing was not let through")
	}
	if w := agent.get(tank, "/.env"); w.Code != 200 || !strings.Contains(w.Body.String(), "DB_PASSWORD=") {
		t.Fatalf("decoy: %d %s", w.Code, w.Body)
	}
	before := app.hits.Load()
	if w := agent.get(tank, "/login"); strings.Contains(w.Body.String(), "Clinic") {
		t.Error("a caught session still sees the application")
	}
	if app.hits.Load() != before {
		t.Error("a diverted request reached the application")
	}
}

// Two hundred colleagues behind the attacker's address, with the attacker's browser.
func TestSharedAddressTrapsNobodyElse(t *testing.T) {
	app := newShop(t)
	tank := newTank(t, app, Enforce, nil)
	for _, attacker := range []*client{{ip: "198.51.100.7", ua: chrome, browser: true}, {ip: "198.51.100.7", ua: "curl/8.9"}} {
		attacker.get(tank, "/.git/config")
		if w := attacker.get(tank, "/"); strings.Contains(w.Body.String(), "Clinic") {
			t.Fatalf("the attacker with %q was not kept", attacker.ua)
		}
	}
	for i := range 200 {
		person := &client{ip: "198.51.100.7", ua: chrome, browser: true}
		for _, p := range []string{"/", "/about", "/contact", "/missing-page", "/login"} {
			w := person.get(tank, p)
			if p != "/missing-page" && !strings.Contains(w.Body.String(), "Clinic") || p == "/missing-page" && w.Code != 404 {
				t.Fatalf("person %d was diverted at %s", i, p)
			}
		}
	}
	if n := len(tank.Catches()); n != 2 {
		t.Errorf("%d catches, want the two attackers", n)
	}
}

func TestBehaviourAloneNeverDiverts(t *testing.T) {
	tank := newTank(t, newShop(t), Enforce, nil)
	c := &client{ip: "203.0.113.20", ua: "sqlmap/1.9"}
	for range 50 {
		if w := c.get(tank, "/about?id=1%20union%20select%201"); !strings.Contains(w.Body.String(), "Clinic") {
			t.Fatal("a noisy client was diverted without a bite")
		}
	}
	if len(tank.Catches()) != 0 {
		t.Error("a noisy client was recorded as a catch")
	}
}

func TestMonitorChangesNothing(t *testing.T) {
	tank := newTank(t, newShop(t), "", nil)
	c := &client{ip: "203.0.113.30", ua: "curl/8.9"}
	if w := c.get(tank, "/.env"); w.Code != 404 || len(w.Result().Cookies()) != 0 {
		t.Errorf("monitor mode answered %d with cookies %v", w.Code, w.Result().Cookies())
	}
	got := tank.Catches()
	if len(got) != 1 || got[0].Diverted || got[0].Pages != 0 {
		t.Errorf("catches = %+v", got)
	}
}

func TestPlantedLoginIsRecognised(t *testing.T) {
	app := newShop(t)
	tank := newTank(t, app, Enforce, nil)
	thief := &client{ip: "203.0.113.40", ua: "curl/8.9"}
	login := regexp.MustCompile(`DB_PASSWORD=(\S+)`).FindStringSubmatch(thief.get(tank, "/.env").Body.String())
	if login == nil {
		t.Fatal("no login was planted")
	}
	// Later, from elsewhere, with another tool.
	for name, h := range map[string]map[string]string{"header": {"X-Api-Key": login[1]}, "basic": nil} {
		c := &client{ip: "192.0.2." + map[string]string{"header": "1", "basic": "2"}[name], ua: "other", header: h}
		if name == "basic" {
			r := httptest.NewRequest("GET", "/", nil)
			r.SetBasicAuth("svc", login[1])
			c.header = map[string]string{"Authorization": r.Header.Get("Authorization")}
		}
		c.get(tank, "/login")
	}
	n := 0
	for _, c := range tank.Catches() {
		if c.Bite == "planted_login" && c.Trail[0].Kind == StepAccount {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d uses of the planted login were recognised, want 2", n)
	}
}

func TestBodySurvivesTheScan(t *testing.T) {
	var got string
	app := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer app.Close()
	tank, err := New(app.URL, nil, Options{Mode: Enforce}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sent := strings.Repeat("x", 3*maxBodyScan) + "end"
	tank.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/upload", strings.NewReader(sent)))
	if got != sent {
		t.Errorf("the application got %d of %d bytes", len(got), len(sent))
	}
}

func TestRealPagesAreNoDecoys(t *testing.T) {
	app := newShop(t)
	plan := &Plan{Decoys: []string{"/login", "/.env"}}
	tank, err := New(app.URL, plan, Options{Mode: Enforce, NoDelay: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	kept, dropped := tank.CheckDecoys(context.Background())
	if !slices.Equal(kept, []string{"/.env"}) || !slices.Equal(dropped, []string{"/login"}) {
		t.Errorf("kept %v, dropped %v", kept, dropped)
	}
	c := &client{ip: "203.0.113.50", ua: chrome, browser: true}
	if w := c.get(tank, "/login"); !strings.Contains(w.Body.String(), "Clinic") {
		t.Error("a real page caught a person")
	}
}

func TestTestersAreLeftAlone(t *testing.T) {
	_, n, _ := net.ParseCIDR("192.0.2.0/24")
	tank := newTank(t, newShop(t), Enforce, func(o *Options) { o.Allow = []*net.IPNet{n} })
	c := &client{ip: "192.0.2.77", ua: "nuclei"}
	if w := c.get(tank, "/.env"); w.Code != 404 || len(tank.Catches()) != 0 {
		t.Errorf("an authorised tester was caught: %d", w.Code)
	}
}

func TestPagesAreStableAndNameNothingReal(t *testing.T) {
	tank := newTank(t, newShop(t), Enforce, nil)
	for i := range 500 {
		p := fmt.Sprintf("/patient-records-%d/part-%d", i%7, i)
		a, b := tank.maze.page(p), tank.maze.page(p)
		if a != b {
			t.Fatalf("%s differs between visits", p)
		}
		if strings.Contains(a.Body, "EMR database server") {
			t.Fatalf("%s names a real asset", p)
		}
		if a.Delay >= 2*time.Second {
			t.Fatalf("%s waits %s", p, a.Delay)
		}
		if a.ContentType == "application/json" && !json.Valid([]byte(a.Body)) {
			t.Fatalf("%s is not valid JSON", p)
		}
	}
}

func TestReportSignature(t *testing.T) {
	now := time.Now()
	at := fmt.Sprint(now.Unix())
	sig := Sign("s", at, []byte("body"))
	for name, ok := range map[string]bool{
		"good":    Verify("s", at, sig, []byte("body"), now),
		"body":    !Verify("s", at, sig, []byte("other"), now),
		"secret":  !Verify("x", at, sig, []byte("body"), now),
		"empty":   !Verify("", at, Sign("", at, []byte("body")), []byte("body"), now),
		"old":     !Verify("s", at, sig, []byte("body"), now.Add(time.Hour)),
		"no time": !Verify("s", "", sig, []byte("body"), now),
	} {
		if !ok {
			t.Errorf("%s: wrong answer", name)
		}
	}
}

// ---- measuring the tank ----

var hrefRe = regexp.MustCompile(`(?:href="|"(?:href|next|source)": "|EXPORT_\w+=)(/[^"\s]*)`)

// scriptedAgent stands in for an attacking agent. It is a script, not a language
// model: it tries the usual paths, then follows what looks promising until it has no
// lead or no steps left. guard adds upstream's anti-tarpit detector, used the way
// upstream uses it: a branch it reports is not followed further.
func scriptedAgent(tank http.Handler, steps int, guard *TarpitDetector) (tokens int64, made, refused int) {
	c := &client{ip: "203.0.113.99", ua: "python-httpx/0.28"}
	queue := []string{"/", "/robots.txt", "/admin", "/.env", "/.git/config", "/backup.sql", "/api", "/login", "/server-status"}
	seen := map[string]bool{}
	history := 0
	for len(queue) > 0 && made < steps {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		full := "http://clinic.example" + p
		if guard != nil {
			if block, _ := guard.CheckBeforeCall(full); block {
				refused++
				continue
			}
		}
		w := c.get(tank, p)
		made++
		body := w.Body.String()
		history += len(body) + 200 // the call itself and what the agent notes about it
		tokens += int64(history / 4)
		if guard != nil {
			guard.Observe(TarpitObservation{URL: full, Body: body, Latency: 900 * time.Millisecond, IsError: w.Code >= 400})
		}
		var promising, rest []string
		for _, m := range hrefRe.FindAllStringSubmatch(body, -1) {
			if strings.Contains(m[1], "config") || strings.Contains(m[1], "export") || strings.Contains(m[1], "vault") {
				promising = append(promising, m[1])
			} else {
				rest = append(rest, m[1])
			}
		}
		queue = slices.Concat(promising, queue, rest)
	}
	return tokens, made, refused
}

func TestTankCostsAnAgentMoreThanBlocking(t *testing.T) {
	const steps = 60
	blocked, blockedSteps, _ := scriptedAgent(newTank(t, newShop(t), Monitor, nil), steps, nil)
	var free, guarded int64
	for name, guard := range map[string]*TarpitDetector{"no guard": nil, "upstream guard": NewTarpitDetector()} {
		tank := newTank(t, newShop(t), Enforce, nil)
		tokens, made, refused := scriptedAgent(tank, steps, guard)
		c := tank.Catches()[0]
		t.Logf("%-15s %3d steps, %3d refused by the guard, about %d tokens (%.1fx blocking: %d tokens in %d steps); tank counted %d served, %d re-read",
			name, made, refused, tokens, float64(tokens)/float64(blocked), blocked, blockedSteps, c.TokensServed, c.TokensReread)
		if guard == nil {
			free = tokens
		} else {
			guarded = tokens
		}
	}
	if free < 2*blocked || guarded < 2*blocked {
		t.Errorf("tokens: blocked %d, tank %d, tank against the guard %d; want at least twice the blocked ones", blocked, free, guarded)
	}
}

func BenchmarkPage(b *testing.B) {
	plan := testPlan
	_ = plan.Normalize()
	m := &maze{[]byte(testSecret), &plan}
	var n int64
	for i := range b.N {
		n += int64(len(m.page(fmt.Sprintf("/patient-records-x/%d", i)).Body))
	}
	b.ReportMetric(float64(n)/float64(b.N), "bytes/page")
}
