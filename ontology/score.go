package ontology

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
)

// The criticality score of an asset is a sum of three parts, 100 at most. It is
// plain arithmetic over the graph: the same graph always gives the same score, no
// model takes part, and every point comes with the reason it was given for.
const (
	maxDataPoints    = 45.0
	maxServicePoints = 35.0
	// Exposure is one part, not two: how open an asset is and how close it is to an
	// open one say the same thing, and counting both put a public page above a
	// laboratory system.
	maxExposurePoints = 20.0

	dataBreadth    = 6.0 // of the data points, for further sensitive classes
	serviceBreadth = 4.0 // of the service points, for further important services

	// indirectData is the share of the data points an asset gets for data it does
	// not hold but that the accounts used on it can open.
	indirectData = 0.6
	// SensitiveFrom is the sensitivity (0 to 5) from which a data class counts as
	// sensitive.
	SensitiveFrom = 4.0
)

// Reason is one part of a score, in words a person can check.
type Reason struct {
	Factor string  `json:"factor"` // data | service | exposure
	Points float64 `json:"points"`
	Text   string  `json:"text"`
	// ObjectIDs are the objects the reason rests on.
	ObjectIDs []int64 `json:"object_ids"`
}

// Criticality is the score of one asset.
type Criticality struct {
	ObjectID  int64    `json:"object_id"`
	Key       string   `json:"key"`
	Name      string   `json:"name"`
	Score     float64  `json:"score"`
	Level     string   `json:"level"` // critical | high | medium | low
	Why       string   `json:"why"`
	Reasons   []Reason `json:"reasons"`
	Data      []string `json:"data"`
	Services  []string `json:"services"`
	Certified bool     `json:"certified"`
	// Unknown lists what the graph does not say and the score had to assume.
	Unknown []string `json:"unknown"`
}

var exposurePoints = map[string]float64{"internet": maxExposurePoints, "partner": 16, "vpn": 14, "internal": 4, "isolated": 0}

// stepPoints is what an internal asset gets for being this many network steps away
// from an exposed one.
var stepPoints = map[int]float64{1: 12, 2: 9, 3: 6}

var exposureText = map[string]string{
	"internet": "Is open to the internet", "partner": "Is open to a partner network", "vpn": "Is reachable by anyone on the VPN",
}

// Exposed reports whether an asset can be contacted from outside the organisation.
func Exposed(o *Object) bool { return exposureText[o.Str("exposure")] != "" }

// Rank scores every asset and returns them with the highest score first.
func (g *Graph) Rank() []Criticality {
	dist, via := g.reachFromOutside()
	var out []Criticality
	for _, a := range g.OfType(Asset) {
		out = append(out, g.score(a, dist, via))
	}
	slices.SortFunc(out, func(a, b Criticality) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Key, b.Key))
	})
	return out
}

func (g *Graph) score(a *Object, dist map[int64]int, via map[int64]int64) Criticality {
	c := Criticality{ObjectID: a.ID, Key: a.Key, Name: a.Name, Certified: a.Certified, Data: []string{}, Services: []string{}, Unknown: []string{}}
	add := func(r Reason) {
		if r.Points = math.Round(r.Points*10) / 10; r.Points > 0 {
			c.Reasons = append(c.Reasons, r)
			c.Score += r.Points
		}
	}
	stores := g.In(RunsOn, a.ID)
	held := g.dataOf(a)
	for _, s := range stores {
		if s.Type == DataStore {
			held = append(held, g.dataOf(s)...)
		}
	}
	direct := dataReason(held, "Holds")
	indirect := dataReason(g.openableFrom(a), "Accounts used here can open")
	indirect.Points *= indirectData
	if direct.Points >= indirect.Points {
		add(direct)
		c.Data = classNames(held)
	} else {
		add(indirect)
	}

	services := g.Out(Supports, a.ID)
	for _, s := range stores {
		if s.Type == DataStore {
			services = append(services, g.Out(Supports, s.ID)...)
		} else if s.Type == BusinessService {
			services = append(services, s)
		}
	}
	services = unique(services)
	if len(services) > 0 {
		slices.SortStableFunc(services, func(x, y *Object) int { return cmp.Compare(tier(x), tier(y)) })
		r := Reason{Factor: "service"}
		var names []string
		important := 0
		for _, s := range services {
			if tier(s) <= 2 {
				important++
			}
			c.Services = append(c.Services, s.Name)
			r.ObjectIDs = append(r.ObjectIDs, s.ID)
			names = append(names, s.Name)
		}
		r.Points = servicePoints(tier(services[0])) + min(serviceBreadth, float64(2*max(0, important-1)))
		r.Text = "Supports " + join(names, 3)
		add(r)
	}

	add(g.exposure(a, dist, via))
	if _, known := exposurePoints[a.Str("exposure")]; !known {
		c.Unknown = append(c.Unknown, "exposure")
	}
	c.Score = math.Round(c.Score*10) / 10
	c.Level = Level(c.Score)
	c.Why = why(c.Reasons)
	if len(held) == 0 && len(services) == 0 {
		c.Unknown = append(c.Unknown, "data and business use")
	}
	return c
}

func (g *Graph) exposure(a *Object, dist map[int64]int, via map[int64]int64) Reason {
	r := Reason{Factor: "exposure", ObjectIDs: []int64{a.ID}}
	exp := a.Str("exposure")
	if text := exposureText[exp]; text != "" {
		r.Points, r.Text = exposurePoints[exp], text
		return r
	}
	if d, ok := dist[a.ID]; ok && stepPoints[d] > 0 {
		near := g.byID[via[a.ID]]
		r.Points, r.ObjectIDs = stepPoints[d], append(r.ObjectIDs, near.ID)
		r.Text = fmt.Sprintf("Is %d network steps from %s", d, near.Name)
		if d == 1 {
			r.Text = "Is one network step from " + near.Name
		}
		return r
	}
	if pts, known := exposurePoints[exp]; known {
		r.Points, r.Text = pts, "Sits on the internal network"
		return r
	}
	r.Points, r.Text = 8, "Exposure is not recorded, so it is assumed to be moderate"
	return r
}

// Level names the band of a score.
func Level(score float64) string {
	switch {
	case score >= 75:
		return "critical"
	case score >= 55:
		return "high"
	case score >= 35:
		return "medium"
	}
	return "low"
}

// Sensitivity of a data class: its own, or the highest of the classes it falls under.
func (g *Graph) Sensitivity(c *Object) float64 {
	best := 0.0
	seen := map[int64]bool{}
	for queue := []*Object{c}; len(queue) > 0; queue = queue[1:] {
		o := queue[0]
		if seen[o.ID] {
			continue
		}
		seen[o.ID] = true
		best = max(best, min(5, o.Num("sensitivity", 0)))
		queue = append(queue, g.Out(ClassifiedAs, o.ID)...)
	}
	return best
}

type dataHeld struct {
	class       *Object
	sensitivity float64
}

func (g *Graph) dataOf(o *Object) []dataHeld {
	var out []dataHeld
	for _, c := range append(g.Out(Stores, o.ID), g.Out(ClassifiedAs, o.ID)...) {
		out = append(out, dataHeld{c, g.Sensitivity(c)})
	}
	return out
}

// openableFrom is the data that accounts used on a can open elsewhere.
func (g *Graph) openableFrom(a *Object) []dataHeld {
	var out []dataHeld
	for _, id := range g.In(CanAccess, a.ID) {
		for _, x := range g.Out(CanAccess, id.ID) {
			if x.Type == DataStore {
				out = append(out, g.dataOf(x)...)
			}
		}
	}
	return out
}

func dataReason(held []dataHeld, verb string) Reason {
	slices.SortStableFunc(held, func(a, b dataHeld) int { return cmp.Compare(b.sensitivity, a.sensitivity) })
	r := Reason{Factor: "data"}
	seen := map[int64]bool{}
	var names []string
	sensitive := 0
	for _, d := range held {
		if seen[d.class.ID] || d.sensitivity <= 0 {
			continue
		}
		seen[d.class.ID] = true
		if d.sensitivity >= SensitiveFrom {
			sensitive++
		}
		names = append(names, d.class.Name)
		r.ObjectIDs = append(r.ObjectIDs, d.class.ID)
	}
	if len(names) == 0 {
		return r
	}
	// The most sensitive class decides; further sensitive ones add a little.
	r.Points = (maxDataPoints-dataBreadth)*held[0].sensitivity/5 + min(dataBreadth, float64(2*max(0, sensitive-1)))
	r.Text = verb + " " + join(names, 3)
	return r
}

func classNames(held []dataHeld) []string {
	out := []string{}
	for _, d := range held {
		if !slices.Contains(out, d.class.Name) {
			out = append(out, d.class.Name)
		}
	}
	return out
}

// tier is how much the organisation depends on a service: 1 most, 4 least.
func tier(s *Object) float64 { return min(4, max(1, s.Num("tier", 3))) }

func servicePoints(t float64) float64 {
	switch {
	case t <= 1:
		return maxServicePoints - serviceBreadth
	case t <= 2:
		return 21
	case t <= 3:
		return 10
	}
	return 3
}

// reachFromOutside returns, per asset, how many network steps separate it from the
// nearest exposed asset, and which one that is.
func (g *Graph) reachFromOutside() (map[int64]int, map[int64]int64) {
	dist, via := map[int64]int{}, map[int64]int64{}
	var queue []int64
	for _, a := range g.OfType(Asset) {
		if Exposed(a) {
			dist[a.ID], via[a.ID] = 0, a.ID
			queue = append(queue, a.ID)
		}
	}
	for ; len(queue) > 0; queue = queue[1:] {
		for _, n := range g.out[Reaches][queue[0]] {
			if _, seen := dist[n]; !seen {
				dist[n], via[n] = dist[queue[0]]+1, via[queue[0]]
				queue = append(queue, n)
			}
		}
	}
	return dist, via
}

// why joins the reasons into one sentence, the heaviest first.
func why(reasons []Reason) string {
	if len(reasons) == 0 {
		return "Nothing recorded makes this important"
	}
	rs := slices.Clone(reasons)
	slices.SortStableFunc(rs, func(a, b Reason) int { return cmp.Compare(b.Points, a.Points) })
	var parts []string
	for _, r := range rs[:min(3, len(rs))] {
		t := r.Text
		if len(parts) > 0 {
			t = strings.ToLower(t[:1]) + t[1:]
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, ", ")
}

func join(names []string, limit int) string {
	if len(names) > limit {
		return strings.Join(names[:limit], ", ") + fmt.Sprintf(" and %d more", len(names)-limit)
	}
	if len(names) > 1 {
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	return strings.Join(names, "")
}

func unique(in []*Object) []*Object {
	seen := map[int64]bool{}
	var out []*Object
	for _, o := range in {
		if !seen[o.ID] {
			seen[o.ID] = true
			out = append(out, o)
		}
	}
	return out
}
