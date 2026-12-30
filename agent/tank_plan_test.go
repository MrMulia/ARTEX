package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/fishtank"
	"github.com/Autumn-27/artex/ontology"
)

func TestTankPlanShowsDataAndNoAsset(t *testing.T) {
	g := hospitalGraph(t, nil)
	plan := BuildTankPlan(g, MirrorPaths(g))
	if err := plan.Normalize(); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan.Themes, func(th fishtank.Theme) bool { return th.Slug == "patient-records" }) {
		t.Errorf("themes = %+v", plan.Themes)
	}
	for _, th := range plan.Themes {
		for _, o := range g.OfType(ontology.Asset) {
			if strings.Contains(th.Slug+" "+th.Noun, o.Key) || strings.Contains(th.Noun, o.Name) {
				t.Errorf("the theme %q would show the asset %s", th.Noun, o.Name)
			}
		}
	}
	raw, _ := json.Marshal(plan)
	if _, err := fishtank.ParsePlan(raw); err != nil {
		t.Error(err)
	}
}

func TestLearnFromCatch(t *testing.T) {
	g := hospitalGraph(t, nil)
	paths := MirrorPaths(g)
	plan := BuildTankPlan(g, paths)
	i := slices.IndexFunc(plan.Themes, func(th fishtank.Theme) bool { return th.Slug == "patient-records" })
	c := fishtank.Catch{Themes: make([]int, len(plan.Themes)), Trail: []fishtank.Step{{Kind: fishtank.StepDecoy}, {Kind: fishtank.StepCredential}, {Kind: fishtank.StepData}}}
	c.Themes[i] = 9
	l := LearnFromCatch(c, plan.Themes, paths)
	if l.PathRank == 0 || !slices.Contains(l.Matched, hopCredential) || slices.Contains(l.Seen, fishtank.StepDecoy) {
		t.Errorf("lesson = %+v", l)
	}
	if l = LearnFromCatch(fishtank.Catch{}, plan.Themes, paths); l.PathRank != 0 || l.Target != "" {
		t.Errorf("a catch that saw nothing: %+v", l)
	}
}
