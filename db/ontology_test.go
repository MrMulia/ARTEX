package db

import (
	"context"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/ontology"
)

func openOntology(t *testing.T) (*OntologyStore, context.Context) {
	t.Helper()
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	clean := func() {
		for _, table := range []string{"onto_objects", "onto_proposals", "onto_events", "mirror_runs"} {
			if _, err := d.Exec("DELETE FROM " + table); err != nil {
				t.Fatal(err)
			}
		}
	}
	clean()
	t.Cleanup(clean)
	return d.Ontology(), context.Background()
}

func TestOntologyImportIsRepeatable(t *testing.T) {
	s, ctx := openOntology(t)
	b, err := ontology.DemoHospital()
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Apply(ctx, b, "maya")
	if err != nil {
		t.Fatal(err)
	}
	if first.Created != len(b.Objects) || first.Links != len(b.Links) {
		t.Errorf("first import = %+v, want %d objects and %d links", first, len(b.Objects), len(b.Links))
	}
	again, err := s.Apply(ctx, b, "maya")
	if err != nil || again.Created+again.Updated+again.Links != 0 || again.Unchanged != len(b.Objects) {
		t.Errorf("second import = %+v, %v, want nothing changed", again, err)
	}
	g, err := s.Graph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mem, _ := b.Graph()
	stored, inMemory := g.Rank(), mem.Rank()
	for i := range inMemory {
		if stored[i].Key != inMemory[i].Key || stored[i].Score != inMemory[i].Score {
			t.Fatalf("rank %d: stored %s %.1f, in memory %s %.1f", i+1, stored[i].Key, stored[i].Score, inMemory[i].Key, inMemory[i].Score)
		}
	}
}

func TestOntologyRefusesHalfAnImport(t *testing.T) {
	s, ctx := openOntology(t)
	_, err := s.Apply(ctx, ontology.Bundle{Source: "x", Objects: []ontology.Object{{Type: ontology.Asset, Key: "a"}},
		Links: []ontology.BundleLink{{Type: ontology.Reaches, From: "Asset/a", To: "Asset/missing"}}}, "maya")
	if !errors.Is(err, ontology.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	if g, _ := s.Graph(ctx); len(g.Objects) != 0 {
		t.Error("the objects of a refused import were kept")
	}
}

func TestCertificationEndsWhenTheContentChanges(t *testing.T) {
	s, ctx := openOntology(t)
	bundle := func(exposure string) ontology.Bundle {
		return ontology.Bundle{Source: "csv", Objects: []ontology.Object{{Type: ontology.Asset, Key: "a", Attrs: map[string]any{"exposure": exposure}}}}
	}
	get := func() *ontology.Object {
		g, err := s.Graph(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return g.Find(ontology.Asset, "a")
	}
	if _, err := s.Apply(ctx, bundle("internal"), "maya"); err != nil {
		t.Fatal(err)
	}
	if err := s.Certify(ctx, get().ID, true, ""); err == nil {
		t.Error("a certification without a person was accepted")
	}
	if err := s.Certify(ctx, get().ID, true, "maya"); err != nil || get().CertifiedBy != "maya" {
		t.Fatalf("certify: %v, by %q", err, get().CertifiedBy)
	}
	if _, err := s.Apply(ctx, bundle("internal"), "sync"); err != nil || !get().Certified {
		t.Errorf("an import without a change took the certification away (%v)", err)
	}
	if _, err := s.Apply(ctx, bundle("internet"), "sync"); err != nil || get().Certified {
		t.Errorf("a changed object is still certified (%v)", err)
	}
	events, err := s.Events(ctx, get().ID, 10)
	if err != nil || len(events) != 3 || events[0].Action != "updated" || events[0].Actor != "sync" {
		t.Errorf("history = %+v, %v", events, err)
	}
}

func TestAgentsOnlyPropose(t *testing.T) {
	s, ctx := openOntology(t)
	b := ontology.Bundle{Objects: []ontology.Object{{Type: ontology.Asset, Key: "new", Attrs: map[string]any{"exposure": "internal"}}}}
	id, err := s.Propose(ctx, b, "seen in the logs", "hunter")
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Graph(ctx); len(g.Objects) != 0 {
		t.Fatal("a proposal changed the ontology")
	}
	if _, err := s.Propose(ctx, b, " ", "hunter"); !errors.Is(err, ontology.ErrInvalid) {
		t.Errorf("a proposal without a reason: %v", err)
	}
	if err := s.DecideProposal(ctx, id, true, ""); err == nil {
		t.Error("a decision without a person was accepted")
	}
	if err := s.DecideProposal(ctx, id, true, "lena"); err != nil {
		t.Fatal(err)
	}
	g, _ := s.Graph(ctx)
	if o := g.Find(ontology.Asset, "new"); o == nil || o.CertifiedBy != "lena" || o.Source != "agent: hunter" {
		t.Errorf("accepted object = %+v", o)
	}
	if err := s.DecideProposal(ctx, id, false, "lena"); !errors.Is(err, ErrProposalDecided) {
		t.Errorf("a second decision: %v", err)
	}
	id, _ = s.Propose(ctx, ontology.Bundle{Objects: []ontology.Object{{Type: ontology.Asset, Key: "other"}}}, "guess", "hunter")
	if err := s.DecideProposal(ctx, id, false, "lena"); err != nil {
		t.Fatal(err)
	}
	if g, _ = s.Graph(ctx); g.Find(ontology.Asset, "other") != nil {
		t.Error("a rejected proposal became part of the ontology")
	}
}
