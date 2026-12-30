package agent

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Autumn-27/artex/fishtank"
	"github.com/Autumn-27/artex/ontology"
)

// BuildTankPlan turns the predicted paths into the themes of a fish tank: it
// pretends to hold the kinds of data the most likely attacks are after. Only the
// name of the data class reaches the attacker, never that of an asset.
func BuildTankPlan(g *ontology.Graph, paths []MirrorPath) fishtank.Plan {
	data := map[int64][]string{}
	for _, c := range g.Rank() {
		data[c.ObjectID] = c.Data
	}
	plan := fishtank.Plan{Decoys: slices.Clone(fishtank.DefaultDecoys), Themes: []fishtank.Theme{}}
	for _, p := range paths {
		for _, r := range p.Reaches {
			for _, name := range data[r.ID] {
				slug := fishtank.Slug(name)
				if len(slug) < 2 || slices.ContainsFunc(plan.Themes, func(t fishtank.Theme) bool { return t.Slug == slug }) || len(plan.Themes) >= 8 {
					continue
				}
				plan.Themes = append(plan.Themes, fishtank.Theme{Slug: slug, Noun: strings.TrimSuffix(clipRunes(name, 50), "s"), PathRank: p.Rank, Resembles: r.Name})
			}
		}
	}
	return plan
}

// TankLesson compares what a caught session did with what the mirror expected.
type TankLesson struct {
	PathRank int    `json:"path_rank"` // 0: no predicted path leads to what it looked for
	Target   string `json:"target"`
	// Expected are the predicted moves a tank can see. It stands at the web door, so
	// moves between machines never show here and are left out.
	Expected []string `json:"expected"`
	Seen     []string `json:"seen"`
	Matched  []string `json:"matched"`
	Missed   []string `json:"missed"`   // predicted, not seen (yet)
	Surprise []string `json:"surprise"` // seen, not predicted
}

var tankVisible = []string{hopCredential, hopAccount, hopData}

// LearnFromCatch builds the comparison for one catch.
func LearnFromCatch(c fishtank.Catch, themes []fishtank.Theme, paths []MirrorPath) TankLesson {
	l := TankLesson{Expected: []string{}, Seen: []string{}, Matched: []string{}, Missed: []string{}, Surprise: []string{}}
	for _, s := range c.Trail {
		if slices.Contains(tankVisible, s.Kind) && !slices.Contains(l.Seen, s.Kind) {
			l.Seen = append(l.Seen, s.Kind)
		}
	}
	best := -1
	for i, n := range c.Themes {
		if i < len(themes) && n > 0 && (best < 0 || n > c.Themes[best]) {
			best = i
		}
	}
	if best < 0 {
		return l
	}
	l.Target = cmp.Or(themes[best].Resembles, themes[best].Noun)
	for _, p := range paths {
		if !slices.ContainsFunc(p.Reaches, func(r MirrorTarget) bool { return r.Name == themes[best].Resembles }) {
			continue
		}
		l.PathRank = p.Rank
		for _, s := range p.Steps {
			if slices.Contains(tankVisible, s.Kind) && !slices.Contains(l.Expected, s.Kind) {
				l.Expected = append(l.Expected, s.Kind)
			}
		}
		break
	}
	for _, k := range l.Expected {
		if slices.Contains(l.Seen, k) {
			l.Matched = append(l.Matched, k)
		} else {
			l.Missed = append(l.Missed, k)
		}
	}
	for _, k := range l.Seen {
		if !slices.Contains(l.Expected, k) {
			l.Surprise = append(l.Surprise, k)
		}
	}
	return l
}
