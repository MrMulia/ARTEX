package agent

import (
	"cmp"
	"container/heap"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/Autumn-27/artex/ontology"
)

// The mirror walks the defensive ontology the way an attacker would walk the
// network, and never leaves it: it reads a graph and returns ranked hypotheses. It
// extends the capability engine (capabilityHops) with the steps between machines
// and accounts that the graph can answer. No model takes part.

// Kinds of a mirror step. Control objects name them in their "mitigates" attribute.
const (
	hopPublicExploit = "public_exploit"
	hopPhishing      = "phishing"
	hopRemoteExploit = "remote_exploit"
	hopCredential    = "credential_theft"
	hopAccount       = "valid_account"
	hopData          = "data_access"
	hopWiden         = "widen" // a capabilityHops step on one machine
)

const (
	maxMirrorPaths   = 10
	maxMirrorTargets = 12
	mirrorTargetFrom = 55.0 // criticality from which an asset is worth a path ("high")
	mirrorDecay      = 0.22 // how fast effort lowers the rank of a path
	controlEffort    = 3.0  // effort a control of strength 1 adds to the steps it mitigates
)

// Technique is a MITRE ATT&CK technique.
type Technique struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// MirrorStep is one move of a predicted attack.
type MirrorStep struct {
	Kind      string    `json:"kind"`
	FromID    int64     `json:"from_id"` // 0 = from outside
	ToID      int64     `json:"to_id"`
	To        string    `json:"to"`
	ToKey     string    `json:"to_key"`
	ToType    string    `json:"to_type"`
	Technique Technique `json:"technique"`
	How       string    `json:"how"`
	Evidence  string    `json:"evidence"` // what the step would leave behind
	Breaks    string    `json:"breaks"`   // what would stop it
	SlowedBy  []string  `json:"slowed_by"`
	Effort    float64   `json:"effort"`
}

// MirrorBreak is the step of a path that is best cut.
type MirrorBreak struct {
	Step     int    `json:"step"` // index into Steps
	Control  string `json:"control"`
	PathsCut int    `json:"paths_cut"` // how many of the listed paths take the same step
}

// MirrorPath is one ranked hypothesis. Score orders the paths; it is not a
// probability.
type MirrorPath struct {
	Rank        int          `json:"rank"`
	Entry       string       `json:"entry"`
	TargetID    int64        `json:"target_id"`
	Target      string       `json:"target"`
	TargetKey   string       `json:"target_key"`
	TargetScore float64      `json:"target_score"`
	TargetWhy   string       `json:"target_why"`
	Steps       []MirrorStep `json:"steps"`
	// Reaches are the critical assets the path passes, the target last.
	Reaches []MirrorTarget `json:"reaches"`
	// AlsoFrom are other ways in that lead to the same target with more effort.
	AlsoFrom []string    `json:"also_from"`
	Effort   float64     `json:"effort"`
	Score    float64     `json:"score"`
	Break    MirrorBreak `json:"break"`
}

// MirrorTarget is a critical asset on a path.
type MirrorTarget struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
	Step int    `json:"step"` // index of the step that reaches it
}

// MirrorBait says where a decoy would meet a predicted attacker.
type MirrorBait struct {
	Kind         string `json:"kind"` // credential | service
	PlaceID      int64  `json:"place_id"`
	Place        string `json:"place"`
	ResemblesID  int64  `json:"resembles_id"`
	Resembles    string `json:"resembles"`
	ResemblesKey string `json:"resembles_key"`
	Paths        int    `json:"paths"`
	Why          string `json:"why"`
}

// place is where the attacker stands: on a machine, or holding an account while
// standing on one (at 0: outside), or having opened a data store.
type mirrorPlace struct {
	kind     byte // 'm' machine, 'a' account, 'd' data
	at       int64
	identity int64
}

type mirrorNode struct {
	place  mirrorPlace
	effort float64
	step   *MirrorStep
	prev   *mirrorNode
}

type mirrorQueue []*mirrorNode

func (q mirrorQueue) Len() int { return len(q) }
func (q mirrorQueue) Less(i, j int) bool {
	a, b := q[i], q[j]
	return cmp.Or(cmp.Compare(a.effort, b.effort), cmp.Compare(a.place.at, b.place.at), cmp.Compare(a.place.identity, b.place.identity)) < 0
}
func (q mirrorQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *mirrorQueue) Push(x any)   { *q = append(*q, x.(*mirrorNode)) }
func (q *mirrorQueue) Pop() any {
	old := *q
	n := old[len(old)-1]
	*q = old[:len(old)-1]
	return n
}

type mirror struct {
	g     *ontology.Graph
	reach map[[2]int64]bool
}

// MirrorPaths returns the best attack paths to the critical assets, best first.
func MirrorPaths(g *ontology.Graph) []MirrorPath {
	m := &mirror{g: g, reach: map[[2]int64]bool{}}
	for _, l := range g.Links {
		if l.Type == ontology.Reaches {
			m.reach[[2]int64{l.From, l.To}] = true
		}
	}
	targets := map[int64]ontology.Criticality{}
	for _, c := range g.Rank() {
		if c.Score >= mirrorTargetFrom && len(targets) < maxMirrorTargets {
			targets[c.ObjectID] = c
		}
	}
	var out []MirrorPath
	for _, entry := range m.entries() {
		for target, end := range m.search(entry, targets) {
			c := targets[target]
			p := MirrorPath{TargetID: target, Target: c.Name, TargetKey: c.Key, TargetScore: c.Score, TargetWhy: c.Why, Effort: round1(end.effort)}
			for n := end; n != nil && n.step != nil; n = n.prev {
				p.Steps = append(p.Steps, *n.step)
			}
			slices.Reverse(p.Steps)
			p.Entry = p.Steps[0].To
			p.Reaches = []MirrorTarget{{target, c.Name, c.Key, len(p.Steps) - 1}}
			p.Score = round1(c.Score * math.Exp(-mirrorDecay*end.effort))
			out = append(out, p)
		}
	}
	out = foldPaths(out)
	out = out[:min(len(out), maxMirrorPaths)]
	for i := range out {
		out[i].Rank = i + 1
	}
	chooseBreaks(out)
	return out
}

// foldPaths turns single paths into campaigns, best first. Of several ways to one
// target the easiest stays and names the others. A path that is only the beginning
// of another is the same attack stopped early: it joins the longer one, which then
// ranks as high as the best thing it reaches.
func foldPaths(paths []MirrorPath) []MirrorPath {
	order := func(a, b MirrorPath) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(len(a.Steps), len(b.Steps)), cmp.Compare(a.TargetKey, b.TargetKey), cmp.Compare(a.Entry, b.Entry))
	}
	slices.SortFunc(paths, order)
	var best []MirrorPath
	for _, p := range paths {
		if i := slices.IndexFunc(best, func(q MirrorPath) bool { return q.TargetID == p.TargetID }); i >= 0 {
			if p.Entry != best[i].Entry && !slices.Contains(best[i].AlsoFrom, p.Entry) {
				best[i].AlsoFrom = append(best[i].AlsoFrom, p.Entry)
			}
			continue
		}
		p.AlsoFrom = []string{}
		best = append(best, p)
	}
	// Shortest first, so a beginning of a beginning travels up the whole chain.
	slices.SortStableFunc(best, func(a, b MirrorPath) int { return cmp.Compare(len(a.Steps), len(b.Steps)) })
	var out []MirrorPath
	for i, p := range best {
		longer := -1
		for j := i + 1; j < len(best); j++ {
			if startsWith(best[j], p) && (longer < 0 || order(best[j], best[longer]) < 0) {
				longer = j
			}
		}
		if longer < 0 {
			out = append(out, p)
			continue
		}
		q := &best[longer]
		q.Score = max(q.Score, p.Score)
		q.Reaches = append(slices.Clone(p.Reaches), q.Reaches...)
	}
	slices.SortFunc(out, order)
	return out
}

// startsWith reports whether p begins with every step of q and goes on.
func startsWith(p, q MirrorPath) bool {
	return len(p.Steps) > len(q.Steps) && slices.EqualFunc(p.Steps[:len(q.Steps)], q.Steps, func(a, b MirrorStep) bool {
		return a.Kind == b.Kind && a.FromID == b.FromID && a.ToID == b.ToID
	})
}

// entries are the first moves open to someone outside.
func (m *mirror) entries() []*mirrorNode {
	var out []*mirrorNode
	for _, a := range m.g.OfType(ontology.Asset) {
		if !ontology.Exposed(a) {
			continue
		}
		var best *mirrorNode
		for _, w := range m.g.Out(ontology.AffectedBy, a.ID) {
			if n := m.exploit(nil, 0, a, w, hopPublicExploit); n != nil && (best == nil || n.effort < best.effort) {
				best = n
			}
		}
		if best != nil {
			out = append(out, best)
		}
	}
	for _, id := range m.g.OfType(ontology.Identity) {
		if k := id.Str("kind"); k != "human" && k != "vendor" {
			continue
		}
		out = append(out, m.move(nil, mirrorPlace{kind: 'a', identity: id.ID}, 1.5, []*ontology.Object{id}, MirrorStep{
			Kind: hopPhishing, Technique: Technique{"T1566", "Phishing"},
			How:      "trick " + id.Name + " into giving up a login or session",
			Evidence: "a sign-in of " + id.Name + " from a new device, place or time",
			Breaks:   "phishing-resistant sign-in for " + id.Name,
		}, id))
	}
	return out
}

// search returns, per target, the cheapest way from one entry.
func (m *mirror) search(entry *mirrorNode, targets map[int64]ontology.Criticality) map[int64]*mirrorNode {
	found := map[int64]*mirrorNode{}
	done := map[mirrorPlace]bool{}
	q := &mirrorQueue{entry}
	for q.Len() > 0 {
		cur := heap.Pop(q).(*mirrorNode)
		if done[cur.place] {
			continue
		}
		done[cur.place] = true
		if _, wanted := targets[cur.place.at]; wanted && cur.place.kind != 'a' && found[cur.place.at] == nil {
			found[cur.place.at] = cur
		}
		if cur.place.kind == 'd' {
			continue
		}
		next := m.fromMachine
		if cur.place.kind == 'a' {
			next = m.fromAccount
		}
		for _, n := range next(cur) {
			if n != nil && !done[n.place] {
				heap.Push(q, n)
			}
		}
	}
	return found
}

// fromMachine: with control of a machine, use a flaw of a machine it reaches, or
// take over an account that is used on it.
func (m *mirror) fromMachine(cur *mirrorNode) []*mirrorNode {
	a := m.g.Get(cur.place.at)
	var out []*mirrorNode
	for _, b := range m.g.Out(ontology.Reaches, a.ID) {
		for _, w := range m.g.Out(ontology.AffectedBy, b.ID) {
			out = append(out, m.exploit(cur, a.ID, b, w, hopRemoteExploit))
		}
	}
	accounts := m.g.In(ontology.CanAccess, a.ID)
	stored := ""
	for _, w := range m.g.Out(ontology.AffectedBy, a.ID) {
		if w.Str("grants") == "know_credential" {
			stored = w.Name
		}
	}
	for _, id := range accounts {
		effort, tech := 1.2, Technique{"T1003", "OS Credential Dumping"}
		how, breaks := "take the login of "+id.Name+" from memory or disk", "keep "+id.Name+" from signing in on "+a.Name+", and watch its memory for reads"
		if stored != "" && id.Str("kind") == "service" {
			effort, tech = 0.3, Technique{"T1552", "Unsecured Credentials"}
			how, breaks = "read the login of "+id.Name+": "+strings.ToLower(stored[:1])+stored[1:], "remove the stored login from "+a.Name+" and rotate "+id.Name
		}
		out = append(out, m.move(cur, mirrorPlace{'a', a.ID, id.ID}, effort, []*ontology.Object{a}, MirrorStep{
			Kind: hopCredential, FromID: a.ID, Technique: tech, How: how,
			Evidence: "a process on " + a.Name + " that reads credential stores or scripts it never read before", Breaks: breaks,
		}, id))
	}
	for _, d := range m.g.In(ontology.RunsOn, a.ID) {
		if d.Type != ontology.DataStore || !slices.ContainsFunc(m.g.Out(ontology.Stores, d.ID), func(c *ontology.Object) bool {
			return c.Key == "directory-credentials" || c.Bool("opens_every_account")
		}) {
			continue
		}
		for _, id := range m.g.OfType(ontology.Identity) {
			out = append(out, m.move(cur, mirrorPlace{'a', a.ID, id.ID}, 0.6, []*ontology.Object{a}, MirrorStep{
				Kind: hopCredential, FromID: a.ID, Technique: Technique{"T1003.006", "DCSync"},
				How: "copy the login of " + id.Name + " out of " + d.Name, Evidence: "a directory replication request that does not come from a domain controller",
				Breaks: "limit who may replicate " + d.Name + " and alert on any other request",
			}, id))
		}
	}
	return out
}

// fromAccount: with a working login, open what it may open and the present place
// can contact.
func (m *mirror) fromAccount(cur *mirrorNode) []*mirrorNode {
	id := m.g.Get(cur.place.identity)
	here := cur.place.at
	var out []*mirrorNode
	for _, x := range m.g.Out(ontology.CanAccess, id.ID) {
		host := x
		if x.Type == ontology.DataStore {
			hosts := m.g.Out(ontology.RunsOn, x.ID)
			if len(hosts) == 0 {
				continue
			}
			host = hosts[0]
		}
		if host.ID != here && !m.reach[[2]int64{here, host.ID}] && (here != 0 || !ontology.Exposed(host)) {
			continue
		}
		if x == host && host.ID == here {
			continue // already on it
		}
		from := "outside"
		if here != 0 {
			from = m.g.Get(here).Name
		}
		step := MirrorStep{
			Kind: hopAccount, FromID: here, Technique: Technique{"T1021", "Remote Services"},
			How:      "sign in to " + x.Name + " as " + id.Name,
			Evidence: "a sign-in of " + id.Name + " to " + x.Name + " that comes from " + from,
			Breaks:   "block " + id.Name + " from reaching " + x.Name + " from " + from,
		}
		place, effort := mirrorPlace{kind: 'm', at: host.ID}, 0.8
		if x.Type == ontology.DataStore {
			place.kind, effort = 'd', 0.5
			step.Kind, step.Technique = hopData, Technique{"T1078", "Valid Accounts"}
			step.How, step.Evidence = "open "+x.Name+" as "+id.Name, "a read of "+x.Name+" by "+id.Name+" outside its usual hours or volume"
			step.Breaks = "limit what " + id.Name + " may read in " + x.Name + " and alert on bulk reads"
		}
		out = append(out, m.move(cur, place, effort, []*ontology.Object{id, host}, step, x))
	}
	return out
}

// exploit uses weakness w of machine b. A weakness that gives less than control of
// the machine is widened with the capability engine; nil when that has no way.
func (m *mirror) exploit(cur *mirrorNode, from int64, b, w *ontology.Object, kind string) *mirrorNode {
	grants := capabilityKind(w.Str("grants"))
	if grants == "" || kind == hopRemoteExploit && grants == "know_credential" {
		return nil // a login kept on a machine helps only once on it (fromMachine)
	}
	effort := 2.5
	switch {
	case w.Bool("exploited"):
		effort = 0.5
	case w.Bool("public_exploit"):
		effort = 1.2
	}
	step := MirrorStep{
		Kind: kind, FromID: from, Technique: Technique{"T1190", "Exploit Public-Facing Application"},
		How: "use " + w.Name + " on " + b.Name, Evidence: "errors, restarts or new processes on " + b.Name + " right after unusual requests",
		Breaks: "fix or virtually patch " + w.Name + " on " + b.Name,
	}
	if kind == hopRemoteExploit {
		step.Technique = Technique{"T1210", "Exploitation of Remote Services"}
		step.Breaks += ", or block " + m.g.Get(from).Name + " from reaching it"
	}
	if grants == "know_credential" {
		step.Technique, step.How = Technique{"T1078.001", "Default Accounts"}, "sign in to "+b.Name+": "+strings.ToLower(w.Name[:1])+w.Name[1:]
		step.Breaks = "change the login of " + b.Name + " and close it to the outside"
	}
	if grants != "execute_command" && grants != "know_credential" {
		route := capabilityRoute(grants, "execute_command")
		if route == nil {
			return nil
		}
		var words []string
		for _, h := range route {
			words = append(words, h.how)
			effort++
		}
		step.How += ", then " + strings.Join(words, ", then ")
	}
	return m.move(cur, mirrorPlace{kind: 'm', at: b.ID}, effort, []*ontology.Object{b}, step, b)
}

// capabilityRoute is the shortest way from one capability to another on the same
// host, over capabilityHops.
func capabilityRoute(from, to string) []capabilityHop {
	type item struct {
		at   string
		path []capabilityHop
	}
	seen := map[string]bool{from: true}
	for queue := []item{{at: from}}; len(queue) > 0; queue = queue[1:] {
		for _, h := range capabilityHops {
			if h.from != queue[0].at || h.scoped() || seen[h.to] {
				continue
			}
			path := append(slices.Clone(queue[0].path), h)
			if h.to == to {
				return path
			}
			seen[h.to] = true
			queue = append(queue, item{h.to, path})
		}
	}
	return nil
}

// move adds one step. The controls on the objects it touches add effort when they
// mitigate its kind.
func (m *mirror) move(prev *mirrorNode, to mirrorPlace, effort float64, touched []*ontology.Object, step MirrorStep, o *ontology.Object) *mirrorNode {
	step.SlowedBy = []string{}
	for _, t := range touched {
		for _, c := range m.g.Out(ontology.ProtectedBy, t.ID) {
			if slices.Contains(c.List("mitigates"), step.Kind) && !slices.Contains(step.SlowedBy, c.Name) {
				effort += controlEffort * min(1, max(0, c.Num("strength", 0.5)))
				step.SlowedBy = append(step.SlowedBy, c.Name)
			}
		}
	}
	step.ToID, step.To, step.ToKey, step.ToType, step.Effort = o.ID, o.Name, o.Key, o.Type, round1(effort)
	n := &mirrorNode{place: to, effort: effort, step: &step, prev: prev}
	if prev != nil {
		n.effort += prev.effort
	}
	return n
}

// chooseBreaks picks, per path, the step that the most listed paths share, and the
// earliest of those: one control there removes the most.
func chooseBreaks(paths []MirrorPath) {
	type id struct {
		kind     string
		from, to int64
	}
	of := func(s MirrorStep) id { return id{s.Kind, s.FromID, s.ToID} }
	count := map[id]int{}
	for _, p := range paths {
		for _, s := range p.Steps {
			count[of(s)]++
		}
	}
	for i := range paths {
		best := 0
		for j, s := range paths[i].Steps {
			if count[of(s)] > count[of(paths[i].Steps[best])] {
				best = j
			}
		}
		s := paths[i].Steps[best]
		paths[i].Break = MirrorBreak{Step: best, Control: s.Breaks, PathsCut: count[of(s)]}
	}
}

// PlanBait turns predicted paths into places for decoys: a planted login where the
// attacker would look for one, and a decoy that resembles the target beside the
// machine they enter by.
func PlanBait(paths []MirrorPath) []MirrorBait {
	type id struct {
		kind  string
		place int64
	}
	at := map[id]int{}
	out := []MirrorBait{}
	add := func(b MirrorBait) {
		// One decoy per place: the first path that needs it decides what it resembles.
		k := id{b.Kind, b.PlaceID}
		if i, ok := at[k]; ok {
			out[i].Paths++
			return
		}
		b.Paths = 1
		at[k] = len(out)
		out = append(out, b)
	}
	names := map[int64]string{}
	for _, p := range paths {
		for _, s := range p.Steps {
			names[s.ToID] = s.To
		}
	}
	for _, p := range paths {
		for i, s := range p.Steps {
			b := MirrorBait{ResemblesID: p.TargetID, Resembles: p.Target, ResemblesKey: p.TargetKey}
			switch {
			case i == 0 && s.ToType == ontology.Asset && s.ToID != p.TargetID:
				b.Kind, b.PlaceID, b.Place = "service", s.ToID, s.To
				b.Why = "the predicted entry; a fake " + p.Target + " here is met before the real one"
			case s.Kind == hopCredential:
				b.Kind, b.PlaceID, b.Place = "credential", s.FromID, names[s.FromID]
				b.Why = "logins are predicted to be collected here; nobody else has a reason to use a planted one"
			default:
				continue
			}
			add(b)
		}
	}
	slices.SortStableFunc(out, func(a, b MirrorBait) int { return cmp.Compare(b.Paths, a.Paths) })
	return out
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// describePath is a path in one line, for tests and logs.
func describePath(p MirrorPath) string {
	keys := []string{}
	for _, s := range p.Steps {
		keys = append(keys, s.ToKey)
	}
	return fmt.Sprintf("%2d %5.1f effort %4.1f %s => %s", p.Rank, p.Score, p.Effort, strings.Join(keys, " > "), p.TargetKey)
}
