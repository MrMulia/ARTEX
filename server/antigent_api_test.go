package server

import (
	"bytes"
	"context"
	"encoding/json"
	"iter"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/fishtank"
	"github.com/Autumn-27/norma/llm"
)

type scriptedModel struct {
	llm.Provider
	answer string
	asked  llm.CompletionRequest
}

func (m *scriptedModel) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	m.asked = req
	return func(yield func(llm.StreamEvent, error) bool) {
		_ = yield(llm.StreamEvent{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 900}}, nil) &&
			yield(llm.StreamEvent{Type: llm.SETextDelta, Text: m.answer}, nil) &&
			yield(llm.StreamEvent{Type: llm.SEMessageDelta, Usage: llm.Usage{OutputTokens: 100}}, nil)
	}
}

func cleanOntology(t *testing.T, g *gateServer) {
	t.Helper()
	clean := func() {
		for _, table := range []string{"onto_objects", "onto_proposals", "onto_events", "mirror_runs", "tank_catches", "tank_state"} {
			_, _ = g.m.PG().Exec("DELETE FROM " + table)
		}
	}
	clean()
	t.Cleanup(clean)
}

func TestOntologyAPI(t *testing.T) {
	g := newGateServer(t)
	cleanOntology(t, g)
	if code, body := g.do(t, "GET", "/api/mirror", ""); code != 200 || len(body["paths"].([]any)) != 0 {
		t.Fatalf("mirror on an empty ontology: %d %v", code, body)
	}
	if code, body := g.do(t, "POST", "/api/mirror/review", "{}"); code != 409 {
		t.Errorf("review without paths: %d %v, want 409", code, body)
	}
	if code, body := g.do(t, "POST", "/api/ontology/import?demo=1", ""); code != 200 || body["created"].(float64) < 50 {
		t.Fatalf("demo import: %d %v", code, body)
	}
	code, body := g.do(t, "GET", "/api/ontology/critical?limit=3", "")
	assets, _ := body["assets"].([]any)
	if code != 200 || len(assets) != 3 {
		t.Fatalf("critical: %d %v", code, body)
	}
	top := assets[0].(map[string]any)
	if top["why"] == "" || top["score"].(float64) < 75 {
		t.Errorf("top asset = %v", top)
	}
	if code, body = g.do(t, "GET", "/api/mirror", ""); code != 200 || len(body["paths"].([]any)) == 0 || len(body["bait"].([]any)) == 0 {
		t.Errorf("mirror: %d %v", code, body)
	}
	if code, body = g.do(t, "POST", "/api/ontology/import", `{"source":"x","objects":[{"type":"Thing","key":"a"}]}`); code != 400 {
		t.Errorf("bad import: %d %v, want 400", code, body)
	}
	if code, body = g.do(t, "POST", "/api/ontology/import?format=csv&source=cmdb", "type,key,exposure\nAsset,new-1,internal\n"); code != 200 || body["created"].(float64) != 1 {
		t.Errorf("csv import: %d %v", code, body)
	}
	if code, body = g.do(t, "POST", "/api/ontology/propose", `{"objects":[{"type":"Asset","key":"p-1"}],"reason":"seen"}`); code != 201 {
		t.Fatalf("propose: %d %v", code, body)
	}
	if code, body = g.do(t, "GET", "/api/ontology/objects?q=p-1", ""); body["total"].(float64) != 0 {
		t.Errorf("a proposal is part of the ontology: %d %v", code, body)
	}
}

func TestReviewMirrorSendsNoToolsAndNoNames(t *testing.T) {
	g := newGateServer(t)
	cleanOntology(t, g)
	if code, body := g.do(t, "POST", "/api/ontology/import?demo=1", ""); code != 200 {
		t.Fatalf("demo import: %d %v", code, body)
	}
	graph, err := g.m.PG().Ontology().Graph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := &scriptedModel{answer: `{"summary":"MACHINE_1","verdicts":[{"rank":1,"plausible":true}]}`}
	review, tokens, err := reviewMirror(context.Background(), m, agent.NewMirrorBrief(graph, agent.MirrorPaths(graph)))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.asked.Tools) != 0 {
		t.Errorf("the review was given %d tools", len(m.asked.Tools))
	}
	if sent := m.asked.Messages[0].Text(); strings.Contains(sent, "vpn-gw") || strings.Contains(sent, "Backup server") {
		t.Errorf("the request names machines: %s", sent)
	}
	if tokens != 1000 || strings.Contains(review.Summary, "MACHINE") {
		t.Errorf("tokens = %d, review = %+v", tokens, review)
	}
}

func TestTankReportsNeedTheSignature(t *testing.T) {
	g := newGateServer(t)
	cleanOntology(t, g)
	const secret = "0123456789abcdef0123"
	send := func(key string, rep fishtank.Report) int {
		body, _ := json.Marshal(rep)
		at := strconv.FormatInt(time.Now().Unix(), 10)
		r := httptest.NewRequest(http.MethodPost, "/api/tank/report", bytes.NewReader(body))
		r.Header.Set(fishtank.TimeHeader, at)
		r.Header.Set(fishtank.SignatureHeader, fishtank.Sign(key, at, body))
		w := httptest.NewRecorder()
		g.s.Handler().ServeHTTP(w, r)
		return w.Code
	}
	now := time.Now()
	rep := fishtank.Report{Mode: fishtank.Enforce, Decoys: 9, Themes: []fishtank.Theme{{Slug: "patient-records", Noun: "patient record", Resembles: "EMR database server"}},
		Catches: []fishtank.Catch{{ID: "c1", Diverted: true, LastSeen: now, Pages: 4, Themes: []int{4}, Trail: []fishtank.Step{{Kind: fishtank.StepCredential}}}}}
	if code := send(secret, rep); code != 404 {
		t.Errorf("without a configured secret: %d, want 404", code)
	}
	t.Setenv(tankSecretEnv, secret)
	if code := send("another-secret-entirely", rep); code != 401 {
		t.Errorf("a wrong signature: %d, want 401", code)
	}
	if code := send(secret, rep); code != 200 {
		t.Fatalf("a signed report: %d", code)
	}
	old := rep
	old.Catches = []fishtank.Catch{{ID: "c1", LastSeen: now.Add(-time.Minute), Pages: 1}}
	send(secret, old)
	if code, body := g.do(t, "POST", "/api/ontology/import?demo=1", ""); code != 200 {
		t.Fatalf("demo import: %d %v", code, body)
	}
	code, body := g.do(t, "GET", "/api/tank", "")
	list, _ := body["catches"].([]any)
	if code != 200 || len(list) != 1 {
		t.Fatalf("tank: %d %v", code, body)
	}
	c := list[0].(map[string]any)
	if c["pages"].(float64) != 4 {
		t.Error("an older report replaced a newer one")
	}
	if l := c["lesson"].(map[string]any); l["path_rank"].(float64) == 0 || len(l["matched"].([]any)) != 1 {
		t.Errorf("lesson = %v", l)
	}
	if code, body = g.do(t, "GET", "/api/home", ""); code != 200 || body["catches_today"].(float64) != 1 || body["best_fix"] == nil || len(body["changes"].([]any)) != 1 {
		t.Errorf("home: %d %v", code, body)
	}
	if code, body = g.do(t, "GET", "/api/tank/plan", ""); code != 200 || len(body["themes"].([]any)) == 0 {
		t.Errorf("plan: %d %v", code, body)
	}
}
