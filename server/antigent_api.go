package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/artex/ontology"
	"github.com/Autumn-27/artex/server/perm"
	"github.com/Autumn-27/norma/llm"
)

// The HTTP side of the defensive ontology and the mirror.

const (
	maxOntologyImport   = 32 << 20
	mirrorReviewTimeout = 3 * time.Minute
	mirrorWorkerLane    = "mirror"
)

func (s *Server) registerAntigentRoutes(mux *apiMux) {
	s.handle(mux, "GET /api/ontology/summary", perm.Authenticated, s.ontologySummary)
	s.handle(mux, "GET /api/ontology/objects", perm.Authenticated, s.ontologyObjects)
	s.handle(mux, "GET /api/ontology/objects/{id}", perm.Authenticated, s.ontologyObject)
	s.handle(mux, "DELETE /api/ontology/objects/{id}", perm.Authenticated, s.ontologyDelete)
	s.handle(mux, "POST /api/ontology/objects/{id}/certify", perm.Authenticated, s.ontologyCertify)
	s.handle(mux, "GET /api/ontology/critical", perm.Authenticated, s.ontologyCritical)
	s.handle(mux, "POST /api/ontology/import", perm.Authenticated, s.ontologyImport)
	s.handle(mux, "POST /api/ontology/sync", perm.Authenticated, s.ontologySync)
	s.handle(mux, "POST /api/ontology/propose", perm.Authenticated, s.ontologyPropose)
	s.handle(mux, "GET /api/ontology/proposals", perm.Authenticated, s.ontologyProposals)
	s.handle(mux, "POST /api/ontology/proposals/{id}", perm.Authenticated, s.ontologyDecide)
	s.handle(mux, "GET /api/home", perm.Authenticated, s.homeOverview)
	s.handle(mux, "GET /api/tank", perm.Authenticated, s.tankOverview)
	s.handle(mux, "GET /api/tank/plan", perm.Authenticated, s.tankPlan)
	s.handle(mux, "POST /api/tank/report", perm.Public, s.tankReport) // signed, see tankReport
	s.handle(mux, "GET /api/mirror", perm.Authenticated, s.mirrorOverview)
	s.handle(mux, "POST /api/mirror/review", perm.Authenticated, s.mirrorReview)
}

func (s *Server) onto() *db.OntologyStore { return s.m.PG().Ontology() }

func writeOntologyErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ontology.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, db.ErrOntologyNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, db.ErrProposalDecided):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		log.Printf("[ontology] %v", err)
		writeErr(w, http.StatusInternalServerError, "the ontology could not be read or written; see the server log")
	}
}

func (s *Server) ontologySummary(w http.ResponseWriter, r *http.Request) {
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	proposals, err := s.onto().Proposals(r.Context(), "pending", 100)
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	types := map[string]int{}
	uncertified := 0
	for _, o := range g.Objects {
		types[o.Type]++
		if !o.Certified {
			uncertified++
		}
	}
	levels := map[string]int{}
	unknown := 0
	for _, c := range g.Rank() {
		levels[c.Level]++
		if slices.Contains(c.Unknown, "exposure") {
			unknown++
		}
	}
	writeJSON(w, 200, map[string]any{
		"objects": len(g.Objects), "links": len(g.Links), "types": types, "levels": levels,
		"uncertified": uncertified, "unknown_exposure": unknown, "pending_proposals": len(proposals),
	})
}

func queryLimit(r *http.Request, def, most int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	return min(n, most)
}

func (s *Server) ontologyObjects(w http.ResponseWriter, r *http.Request) {
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	hits, total := agent.SearchOntology(g, r.URL.Query().Get("type"), r.URL.Query().Get("q"), queryLimit(r, 100, 1000))
	writeJSON(w, 200, map[string]any{"total": total, "objects": hits})
}

func (s *Server) ontologyObject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad object id")
		return
	}
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	o := g.Get(id)
	if o == nil {
		writeOntologyErr(w, db.ErrOntologyNotFound)
		return
	}
	events, err := s.onto().Events(r.Context(), id, 20)
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	out := map[string]any{"object": agent.ViewObject(g, o), "events": events, "criticality": nil}
	for _, c := range g.Rank() {
		if c.ObjectID == id {
			out["criticality"] = c
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) ontologyDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad object id")
		return
	}
	if err := s.onto().Delete(r.Context(), id, s.approver(r)); err != nil {
		writeOntologyErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": id})
}

func (s *Server) ontologyCertify(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad object id")
		return
	}
	var req struct {
		Certified bool `json:"certified"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.onto().Certify(r.Context(), id, req.Certified, s.approver(r)); err != nil {
		writeOntologyErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) ontologyCritical(w http.ResponseWriter, r *http.Request) {
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	rank := g.Rank()
	assets := rank[:min(len(rank), queryLimit(r, 50, 1000))]
	// The map draws the network between the listed assets.
	shown := map[int64]bool{}
	for _, c := range assets {
		shown[c.ObjectID] = true
	}
	edges := [][2]int64{}
	for _, l := range g.Links {
		if l.Type == ontology.Reaches && shown[l.From] && shown[l.To] {
			edges = append(edges, [2]int64{l.From, l.To})
		}
	}
	exposure := map[int64]string{}
	for _, c := range assets {
		exposure[c.ObjectID] = g.Get(c.ObjectID).Str("exposure")
	}
	writeJSON(w, 200, map[string]any{"total": len(rank), "assets": assets, "reaches": edges, "exposure": exposure})
}

// ontologyImport takes a JSON bundle, a CSV file (?format=csv&source=name), or the
// fictional hospital (?demo=1).
func (s *Server) ontologyImport(w http.ResponseWriter, r *http.Request) {
	var b ontology.Bundle
	var err error
	q := r.URL.Query()
	r.Body = http.MaxBytesReader(w, r.Body, maxOntologyImport)
	switch {
	case q.Get("demo") == "1":
		b, err = ontology.DemoHospital()
	case q.Get("format") == "csv":
		b, err = ontology.ParseCSV(r.Body, cmp.Or(strings.TrimSpace(q.Get("source")), "csv import"))
	default:
		var raw []byte
		if raw, err = io.ReadAll(r.Body); err == nil {
			b, err = ontology.ParseJSON(raw)
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeErr(w, http.StatusRequestEntityTooLarge, "the import is larger than 32 MiB")
		return
	}
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	res, err := s.onto().Apply(r.Context(), b, s.approver(r))
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// ontologySync reads every connector. A new connector joins the list here.
func (s *Server) ontologySync(w http.ResponseWriter, r *http.Request) {
	out := map[string]db.ApplyResult{}
	for _, c := range []ontology.Connector{s.m.PG().AssetConnector()} {
		b, err := c.Fetch(r.Context())
		if err != nil {
			writeOntologyErr(w, err)
			return
		}
		res, err := s.onto().Apply(r.Context(), b, s.approver(r))
		if err != nil {
			writeOntologyErr(w, err)
			return
		}
		out[c.Name()] = res
	}
	writeJSON(w, 200, map[string]any{"sources": out})
}

// ontologyPropose is the way in for an outside agent (MCP). Its content waits for a
// person like that of an inner agent.
func (s *Server) ontologyPropose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Objects []ontology.Object     `json:"objects"`
		Links   []ontology.BundleLink `json:"links"`
		Reason  string                `json:"reason"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	id, err := s.onto().Propose(r.Context(), ontology.Bundle{Objects: req.Objects, Links: req.Links, Confidence: 0.5}, req.Reason, "external ("+s.approver(r)+")")
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "status": "pending"})
}

func (s *Server) ontologyProposals(w http.ResponseWriter, r *http.Request) {
	list, err := s.onto().Proposals(r.Context(), "pending", queryLimit(r, 50, 500))
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"proposals": list})
}

func (s *Server) ontologyDecide(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad proposal id")
		return
	}
	var req struct {
		Accept *bool `json:"accept"`
	}
	if err := decode(w, r, &req); err != nil || req.Accept == nil {
		writeErr(w, 400, "accept must be true or false")
		return
	}
	if err := s.onto().DecideProposal(r.Context(), id, *req.Accept, s.approver(r)); err != nil {
		writeOntologyErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// mirrorOverview computes the paths on the present graph and adds the newest
// review, marked stale when the graph has moved since.
func (s *Server) mirrorOverview(w http.ResponseWriter, r *http.Request) {
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	paths := agent.MirrorPaths(g)
	if paths == nil {
		paths = []agent.MirrorPath{}
	}
	run, err := s.onto().MirrorRun(r.Context(), 0)
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	stale := false
	if run != nil {
		// PostgreSQL stores JSONB in its own form, so both sides are compared parsed.
		var then []agent.MirrorPath
		a, _ := json.Marshal(paths)
		if json.Unmarshal(run.Paths, &then) == nil {
			b, _ := json.Marshal(then)
			stale = string(a) != string(b)
		}
	}
	writeJSON(w, 200, map[string]any{"paths": paths, "bait": agent.PlanBait(paths), "run": run, "stale": stale})
}

// mirrorReview asks one model to read the best paths as an attacker: one request,
// no tools, with the names of machines, accounts and data stores replaced.
func (s *Server) mirrorReview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LLMProfileID int64 `json:"llm_profile_id"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	paths := agent.MirrorPaths(g)
	if len(paths) == 0 {
		writeErr(w, http.StatusConflict, "there is no path to review: the ontology has no exposed weakness or account that leads to a critical asset")
		return
	}
	prov, profileID, err := s.judgeProvider(req.LLMProfileID)
	if err != nil {
		writeErr(w, http.StatusConflict, "no usable model is configured for the review: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(llmrec.WithWorker(r.Context(), mirrorWorkerLane), mirrorReviewTimeout)
	defer cancel()
	review, tokens, err := reviewMirror(ctx, prov, agent.NewMirrorBrief(g, paths))
	if err != nil {
		log.Printf("[mirror] review: %v", err)
		writeErr(w, http.StatusBadGateway, "the model gave no usable review: "+err.Error())
		return
	}
	name := "model"
	if p, err := s.m.PG().ProfileByID(profileID); err == nil && p != nil {
		name = p.Name
	}
	id, err := s.onto().AddMirrorRun(r.Context(), paths, agent.PlanBait(paths), s.approver(r))
	if err == nil {
		err = s.onto().SetMirrorReview(r.Context(), id, review, name, tokens)
	}
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"run_id": id, "review": review, "tokens": tokens})
}

func reviewMirror(ctx context.Context, prov llm.Provider, brief agent.MirrorBrief) (agent.MirrorReview, int64, error) {
	temp := 0.0
	var text strings.Builder
	var usage llm.Usage
	for ev, err := range prov.Stream(ctx, llm.CompletionRequest{
		System: []string{agent.MirrorReviewSystem}, Messages: []llm.Message{llm.UserText(brief.Prompt)},
		MaxTokens: agent.MirrorReviewMaxTokens, Temperature: &temp, Thinking: "disabled",
	}) {
		if err != nil {
			return agent.MirrorReview{}, 0, err
		}
		if ev.Type == llm.SETextDelta {
			text.WriteString(ev.Text)
		}
		usage.MergeEcho(ev.Usage)
	}
	review, err := brief.Parse(text.String())
	return review, int64(usage.InputTokens + usage.OutputTokens + usage.CacheReadTokens + usage.CacheWriteTokens), err
}
