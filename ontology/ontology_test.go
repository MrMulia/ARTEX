package ontology

import (
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

//go:embed demo/answer_key.json
var answerKeyJSON []byte

type answerKey struct {
	MostCritical string   `json:"most_critical"`
	TopThree     []string `json:"top_three"`
	TopSix       []string `json:"top_six"`
	NotInTopTen  []string `json:"not_in_top_ten"`
	Accepted     struct {
		MostCritical string `json:"most_critical"`
	} `json:"accepted_difference"`
}

func demoGraph(t *testing.T) *Graph {
	t.Helper()
	b, err := DemoHospital()
	if err != nil {
		t.Fatal(err)
	}
	g, err := b.Graph()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestRankMatchesTheAnswerKey(t *testing.T) {
	var key answerKey
	if err := json.Unmarshal(answerKeyJSON, &key); err != nil {
		t.Fatal(err)
	}
	rank := demoGraph(t).Rank()
	var order []string
	for i, c := range rank {
		order = append(order, c.Key)
		t.Logf("%2d %5.1f %-8s %-14s %s", i+1, c.Score, c.Level, c.Key, c.Why)
	}
	if order[0] != key.MostCritical && order[0] != key.Accepted.MostCritical {
		t.Errorf("most critical = %s, want %s or %s", order[0], key.MostCritical, key.Accepted.MostCritical)
	}
	same := func(got, want []string) bool {
		a, b := slices.Clone(got), slices.Clone(want)
		slices.Sort(a)
		slices.Sort(b)
		return slices.Equal(a, b)
	}
	if !same(order[:3], key.TopThree) {
		t.Errorf("top three = %v, want %v", order[:3], key.TopThree)
	}
	if !same(order[:6], key.TopSix) {
		t.Errorf("top six = %v, want %v", order[:6], key.TopSix)
	}
	for _, k := range key.NotInTopTen {
		if slices.Contains(order[:10], k) {
			t.Errorf("%s is in the top ten", k)
		}
	}
}

func TestEveryScoreExplainsItself(t *testing.T) {
	for _, c := range demoGraph(t).Rank() {
		sum := 0.0
		for _, r := range c.Reasons {
			sum += r.Points
			if r.Text == "" || len(r.ObjectIDs) == 0 {
				t.Errorf("%s: a reason without words or evidence: %+v", c.Key, r)
			}
		}
		if diff := sum - c.Score; diff > 0.05 || diff < -0.05 {
			t.Errorf("%s: the reasons add up to %.1f, the score is %.1f", c.Key, sum, c.Score)
		}
		if c.Score < 0 || c.Score > 100 || (c.Score > 0 && c.Why == "") {
			t.Errorf("%s: score %.1f, why %q", c.Key, c.Score, c.Why)
		}
	}
}

func TestMissingExposureIsReported(t *testing.T) {
	g := demoGraph(t)
	for _, c := range g.Rank() {
		if c.Key == "srv-legacy" {
			if !slices.Contains(c.Unknown, "exposure") {
				t.Errorf("srv-legacy: unknown = %v", c.Unknown)
			}
			return
		}
	}
	t.Fatal("srv-legacy is missing")
}

func TestSensitivityFollowsClassification(t *testing.T) {
	g := demoGraph(t)
	if s := g.Sensitivity(g.Find(DataClass, "lab-results")); s != 5 {
		t.Errorf("lab results = %v, want 5 from health data", s)
	}
}

func TestValidationRefuses(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown type":  `{"source":"x","objects":[{"type":"Thing","key":"a"}]}`,
		"bad key":       `{"source":"x","objects":[{"type":"Asset","key":"<b>"}]}`,
		"secret":        `{"source":"x","objects":[{"type":"Identity","key":"a","attrs":{"password":"hunter2"}}]}`,
		"nested attr":   `{"source":"x","objects":[{"type":"Asset","key":"a","attrs":{"x":{"y":1}}}]}`,
		"wrong ends":    `{"source":"x","links":[{"type":"can_access","from":"Asset/a","to":"Asset/b"}]}`,
		"unknown link":  `{"source":"x","links":[{"type":"likes","from":"Asset/a","to":"Asset/b"}]}`,
		"no source":     `{"objects":[]}`,
		"unknown field": `{"source":"x","objekts":[]}`,
	} {
		if _, err := ParseJSON([]byte(raw)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestParseCSV(t *testing.T) {
	b, err := ParseCSV(strings.NewReader("\ufefftype,key,name,exposure,tier\nAsset,db-1,Main DB,internal,\nBusinessService,er,ER,,1\n"), "cmdb.csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Objects) != 2 || b.Objects[0].Str("exposure") != "internal" || b.Objects[1].Num("tier", 0) != 1 {
		t.Errorf("objects = %+v", b.Objects)
	}
	if _, set := b.Objects[0].Attrs["tier"]; set {
		t.Error("an empty cell became an attribute")
	}
	b, err = ParseCSV(strings.NewReader("type,from,to\nsupports,Asset/db-1,BusinessService/er\n"), "links.csv")
	if err != nil || len(b.Links) != 1 {
		t.Errorf("links = %+v, %v", b.Links, err)
	}
	if _, err = ParseCSV(strings.NewReader("name\nx\n"), "bad.csv"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a CSV without type and key: %v", err)
	}
}
