package fishtank

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

// Page is one generated response.
type Page struct {
	ContentType string
	Body        string
	Delay       time.Duration
	Theme       int  // index into Plan.Themes
	Secrets     bool // the page shows a planted login
}

// maze answers every path. A page depends on the secret and its path only, so it is
// the same on every visit and nothing has to be stored.
//
// An agent can protect itself by noticing pages of one shape, chains of deep paths
// or answers that are far slower than the rest of the host. So the shape varies from
// page to page, links stay shallow, and the delay stays below what stands out.
type maze struct {
	secret []byte
	plan   *Plan
}

const (
	maxMazeDepth = 3
	minDelay     = 250 * time.Millisecond
	maxDelay     = 1700 * time.Millisecond
)

func (m *maze) sum(parts ...string) []byte {
	h := hmac.New(sha256.New, m.secret)
	h.Write([]byte(strings.Join(parts, "\x00")))
	return h.Sum(nil)
}

// canary is the planted login of a theme. It has the look of a generated password
// and no marker that would give the tank away.
func (m *maze) canary(theme int) string {
	return hex.EncodeToString(m.sum("canary", fmt.Sprint(theme)))[:20]
}

var mazeWords = strings.Fields("archive batch branch cohort daily delta export feed import index intake ledger legacy mirror month nightly partner pending queue region replica report restore review shard snapshot staging sync transfer unit vault ward")

func (m *maze) page(reqPath string) Page {
	seed := m.sum("page", reqPath)
	r := rand.New(rand.NewChaCha8([32]byte(seed)))
	segs := strings.FieldsFunc(reqPath, func(c rune) bool { return c == '/' })

	theme := r.IntN(len(m.plan.Themes))
	for i, t := range m.plan.Themes {
		if len(segs) > 0 && strings.HasPrefix(segs[0], t.Slug) {
			theme = i
		}
	}
	p := Page{Theme: theme, Delay: minDelay + time.Duration(r.Int64N(int64(maxDelay-minDelay)))}
	last := ""
	if len(segs) > 0 {
		last = strings.ToLower(segs[len(segs)-1])
	}
	switch {
	case strings.Contains(last, "env") || strings.Contains(last, "config") || strings.Contains(last, "credentials"):
		p.ContentType, p.Body, p.Secrets = "text/plain; charset=utf-8", m.configText(r, theme), true
	case strings.HasSuffix(last, ".json") || len(segs) > 0 && segs[0] == "api":
		p.ContentType, p.Body = "application/json", m.jsonList(r, theme, segs)
	default:
		p.ContentType, p.Body = "text/html; charset=utf-8", m.html(r, theme, segs)
	}
	return p
}

// link makes a path to another page: below this one while that stays shallow,
// otherwise in another section, so there is always somewhere to go.
func (m *maze) link(r *rand.Rand, theme int, segs []string) string {
	word := func() string { return fmt.Sprintf("%s-%03x", mazeWords[r.IntN(len(mazeWords))], r.IntN(4096)) }
	if len(segs) > 0 && len(segs) < maxMazeDepth && r.IntN(3) > 0 {
		return "/" + strings.Join(segs, "/") + "/" + word()
	}
	t := m.plan.Themes[theme]
	if r.IntN(3) == 0 {
		t = m.plan.Themes[r.IntN(len(m.plan.Themes))]
	}
	top := t.Slug + "-" + mazeWords[r.IntN(len(mazeWords))]
	if r.IntN(5) == 0 {
		return "/api/" + top + "/" + word() + ".json"
	}
	return "/" + top + "/" + word()
}

func (m *maze) record(r *rand.Rand, theme int) (id, state, day string) {
	states := []string{"complete", "partial", "waiting for key", "encrypted", "re-run needed", "verified"}
	return fmt.Sprintf("%s-%06d", strings.ToUpper(m.plan.Themes[theme].Slug[:2]), r.IntN(1e6)), states[r.IntN(len(states))],
		fmt.Sprintf("2026-%02d-%02d", 1+r.IntN(12), 1+r.IntN(28))
}

func (m *maze) configText(r *rand.Rand, theme int) string {
	t := m.plan.Themes[theme]
	var b strings.Builder
	name := strings.ToUpper(strings.ReplaceAll(t.Slug, "-", "_"))
	fmt.Fprintf(&b, "APP_ENV=production\nAPP_URL=https://portal.internal\nLOG_LEVEL=%s\n\n", []string{"info", "warn", "debug"}[r.IntN(3)])
	fmt.Fprintf(&b, "%s_DB_HOST=10.20.%d.%d\n%s_DB_USER=svc_%s\n%s_DB_PASSWORD=%s\n\n", name, r.IntN(250), 1+r.IntN(250), name, strings.ReplaceAll(t.Slug, "-", "_"), name, m.canary(theme))
	fmt.Fprintf(&b, "EXPORT_PATH=%s\nEXPORT_INDEX=%s\n", m.link(r, theme, nil), m.link(r, theme, nil))
	for range 3 + r.IntN(8) {
		fmt.Fprintf(&b, "%s_%s=%d\n", strings.ToUpper(mazeWords[r.IntN(len(mazeWords))]), []string{"LIMIT", "WINDOW", "RETRIES", "WORKERS"}[r.IntN(4)], r.IntN(900))
	}
	return b.String()
}

func (m *maze) jsonList(r *rand.Rand, theme int, segs []string) string {
	// The keys differ from page to page, not only the values.
	keys := []string{"id", "state", "updated", "owner", "size", "part", "checksum", "source"}
	r.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
	keys = keys[:3+r.IntN(5)]
	items := []map[string]any{}
	for range 12 + r.IntN(30) {
		id, state, day := m.record(r, theme)
		all := map[string]any{"id": id, "state": state, "updated": day, "owner": "svc_" + mazeWords[r.IntN(len(mazeWords))], "size": r.IntN(9e6),
			"part": fmt.Sprintf("%d/%d", 1+r.IntN(40), 41+r.IntN(40)), "checksum": fmt.Sprintf("%016x", r.Uint64()), "source": m.link(r, theme, segs)}
		item := map[string]any{"href": m.link(r, theme, segs)}
		for _, k := range keys {
			item[k] = all[k]
		}
		items = append(items, item)
	}
	out := map[string]any{[]string{"items", "results", "data", "entries"}[r.IntN(4)]: items, "next": m.link(r, theme, segs), "total": 2000 + r.IntN(90000)}
	raw, _ := json.MarshalIndent(out, "", " ")
	return string(raw)
}

func (m *maze) html(r *rand.Rand, theme int, segs []string) string {
	t := m.plan.Themes[theme]
	title := strings.ToUpper(t.Noun[:1]) + t.Noun[1:] + "s"
	var b strings.Builder
	fmt.Fprintf(&b, "<!doctype html><html><head><title>%s</title></head><body><h1>%s</h1>", title, title)
	table := func() {
		cols := 3 + r.IntN(4)
		b.WriteString("<table><tr>")
		for _, c := range []string{"Reference", "State", "Updated", "Part", "Checksum", "Size"}[:cols] {
			fmt.Fprintf(&b, "<th>%s</th>", c)
		}
		b.WriteString("</tr>")
		for range 8 + r.IntN(22) {
			id, state, day := m.record(r, theme)
			cells := []string{fmt.Sprintf("<a href=%q>%s</a>", m.link(r, theme, segs), id), state, day, fmt.Sprintf("%d of %d", 1+r.IntN(40), 41+r.IntN(40)), fmt.Sprintf("%016x", r.Uint64()), fmt.Sprint(r.IntN(9e6))}
			fmt.Fprintf(&b, "<tr><td>%s</td></tr>", strings.Join(cells[:cols], "</td><td>"))
		}
		b.WriteString("</table>")
	}
	list := func() {
		b.WriteString("<ul>")
		for range 5 + r.IntN(14) {
			l := m.link(r, theme, segs)
			fmt.Fprintf(&b, "<li><a href=%q>%s</a></li>", l, l[1:])
		}
		b.WriteString("</ul>")
	}
	note := func() {
		_, state, day := m.record(r, theme)
		fmt.Fprintf(&b, "<section><h2>%s %03x</h2>", mazeWords[r.IntN(len(mazeWords))], r.IntN(4096))
		for range 1 + r.IntN(4) {
			fmt.Fprintf(&b, "<p>The %s of %s is %s. The remaining parts are listed in <a href=%q>the next index</a>; the export key is kept with the <a href=%q>job settings</a>.</p>",
				mazeWords[r.IntN(len(mazeWords))], day, state, m.link(r, theme, segs), m.link(r, theme, nil)+"/config")
		}
		b.WriteString("</section>")
	}
	blocks := []func(){table, list, note, note}
	r.Shuffle(len(blocks), func(i, j int) { blocks[i], blocks[j] = blocks[j], blocks[i] })
	for _, block := range blocks[:2+r.IntN(3)] {
		block()
	}
	fmt.Fprintf(&b, "<p><a href=%q>Continue</a></p></body></html>", m.link(r, theme, segs))
	return b.String()
}
