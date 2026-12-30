package agent

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/Autumn-27/artex/ontology"
)

func hospitalGraph(t *testing.T, edit func(*ontology.Bundle)) *ontology.Graph {
	t.Helper()
	b, err := ontology.DemoHospital()
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(&b)
	}
	g, err := b.Graph()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// holdsInOrder reports whether the path passes keys in this order.
func holdsInOrder(p MirrorPath, keys []string) bool {
	i := 0
	for _, s := range p.Steps {
		if i < len(keys) && s.ToKey == keys[i] {
			i++
		}
	}
	return i == len(keys)
}

func TestMirrorFindsThePlantedPath(t *testing.T) {
	raw, err := os.ReadFile("../ontology/demo/answer_key.json")
	if err != nil {
		t.Fatal(err)
	}
	var key struct {
		Path []string `json:"planted_path"`
		Rank int      `json:"planted_path_rank_at_most"`
	}
	if err := json.Unmarshal(raw, &key); err != nil {
		t.Fatal(err)
	}
	rank := 0
	for _, p := range MirrorPaths(hospitalGraph(t, nil)) {
		t.Log(describePath(p))
		t.Logf("      cut: %s (%d paths)", p.Break.Control, p.Break.PathsCut)
		if rank == 0 && holdsInOrder(p, key.Path) {
			rank = p.Rank
		}
	}
	if rank == 0 || rank > key.Rank {
		t.Errorf("the planted path %v has rank %d, want 1 to %d", key.Path, rank, key.Rank)
	}
}

func TestMirrorStepsAreComplete(t *testing.T) {
	g := hospitalGraph(t, nil)
	for _, p := range MirrorPaths(g) {
		if len(p.Steps) == 0 || p.Break.Control == "" || p.Break.PathsCut < 1 {
			t.Errorf("path %d is incomplete: %+v", p.Rank, p)
		}
		for i, s := range p.Steps {
			if s.How == "" || s.Evidence == "" || s.Breaks == "" || s.Technique.ID == "" || g.Get(s.ToID) == nil {
				t.Errorf("path %d step %d is incomplete: %+v", p.Rank, i, s)
			}
			if (s.FromID == 0) != (i == 0 || p.Steps[0].Kind == hopPhishing && i == 1) {
				t.Errorf("path %d step %d starts at %d", p.Rank, i, s.FromID)
			}
		}
	}
}

// A control the mirror recommends has to work in its own model.
func TestFixingTheEntryRemovesItsPaths(t *testing.T) {
	g := hospitalGraph(t, func(b *ontology.Bundle) {
		var links []ontology.BundleLink
		for _, l := range b.Links {
			if l.Type != ontology.AffectedBy || l.From != "Asset/vpn-gw" {
				links = append(links, l)
			}
		}
		b.Links = links
	})
	for _, p := range MirrorPaths(g) {
		if p.Steps[0].ToKey == "vpn-gw" {
			t.Errorf("the VPN is still an entry after its flaw is gone: %s", describePath(p))
		}
	}
}

func TestControlsAddEffort(t *testing.T) {
	effort := func(g *ontology.Graph) float64 {
		for _, p := range MirrorPaths(g) {
			if holdsInOrder(p, []string{"vpn-gw", "srv-backup"}) {
				return p.Effort
			}
		}
		return 0
	}
	plain := effort(hospitalGraph(t, nil))
	guarded := effort(hospitalGraph(t, func(b *ontology.Bundle) {
		b.Objects = append(b.Objects, ontology.Object{Type: ontology.Control, Key: "vpatch", Name: "Virtual patch", Attrs: map[string]any{"mitigates": []any{"public_exploit"}, "strength": 1.0}})
		b.Links = append(b.Links, ontology.BundleLink{Type: ontology.ProtectedBy, From: "Asset/vpn-gw", To: "Control/vpatch"})
	}))
	if plain == 0 || guarded <= plain {
		t.Errorf("effort without control %.1f, with control %.1f", plain, guarded)
	}
}

func TestPathsAreDistinctCampaigns(t *testing.T) {
	paths := MirrorPaths(hospitalGraph(t, nil))
	for i, p := range paths {
		if last := p.Reaches[len(p.Reaches)-1]; last.ID != p.TargetID || last.Step != len(p.Steps)-1 {
			t.Errorf("path %d: reaches %+v, target %s", p.Rank, p.Reaches, p.TargetKey)
		}
		for _, q := range paths[i+1:] {
			if q.TargetID == p.TargetID || startsWith(q, p) || startsWith(p, q) {
				t.Errorf("paths %d and %d are one campaign", p.Rank, q.Rank)
			}
		}
	}
}

func TestMirrorOnAnEmptyGraph(t *testing.T) {
	if p := MirrorPaths(ontology.NewGraph(nil, nil)); len(p) != 0 {
		t.Errorf("paths = %v", p)
	}
}

func TestBaitStandsOnPredictedPaths(t *testing.T) {
	paths := MirrorPaths(hospitalGraph(t, nil))
	bait := PlanBait(paths)
	if len(bait) == 0 {
		t.Fatal("no bait")
	}
	for _, b := range bait {
		t.Logf("%-10s at %s, resembles %s (%d paths)", b.Kind, b.Place, b.Resembles, b.Paths)
		if b.Place == "" || b.Resembles == "" || b.Paths < 1 {
			t.Errorf("incomplete bait: %+v", b)
		}
	}
}
