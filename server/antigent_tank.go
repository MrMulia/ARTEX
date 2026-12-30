package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/fishtank"
)

// tankSecretEnv is shared by the panel and its fish tank. Without it the panel
// takes no reports.
const tankSecretEnv = "ARTEX_TANK_SECRET"

const maxTankReport = 8 << 20

func tankSecret() string { return strings.TrimSpace(os.Getenv(tankSecretEnv)) }

// tankReport takes the report of a tank. A tank has no user account: the signature
// over the body and the time stands in for one.
func (s *Server) tankReport(w http.ResponseWriter, r *http.Request) {
	secret := tankSecret()
	if len(secret) < 16 {
		writeErr(w, http.StatusNotFound, "no fish tank is configured")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxTankReport))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "the report is too large")
		return
	}
	if !fishtank.Verify(secret, r.Header.Get(fishtank.TimeHeader), r.Header.Get(fishtank.SignatureHeader), body, time.Now()) {
		writeErr(w, http.StatusUnauthorized, "bad signature")
		return
	}
	var rep fishtank.Report
	if err := json.Unmarshal(body, &rep); err != nil {
		writeErr(w, 400, "bad report")
		return
	}
	if err := s.m.PG().SaveTankReport(r.Context(), rep); err != nil {
		log.Printf("[tank] save report: %v", err)
		writeErr(w, 500, "the report could not be stored")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) tankPlan(w http.ResponseWriter, r *http.Request) {
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="tank-plan.json"`)
	writeJSON(w, 200, agent.BuildTankPlan(g, agent.MirrorPaths(g)))
}

func (s *Server) tankOverview(w http.ResponseWriter, r *http.Request) {
	state, err := s.m.PG().TankState(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	stored, err := s.m.PG().TankCatches(r.Context(), queryLimit(r, 100, 500))
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	g, err := s.onto().Graph(r.Context())
	if err != nil {
		writeOntologyErr(w, err)
		return
	}
	paths := agent.MirrorPaths(g)
	type item struct {
		fishtank.Catch
		Lesson agent.TankLesson `json:"lesson"`
	}
	items := []item{}
	var held, served, reread int64
	diverted := 0
	for _, c := range stored {
		items = append(items, item{c.Catch, agent.LearnFromCatch(c.Catch, c.PlanThemes, paths)})
		held, served, reread = held+c.HeldMS, served+c.TokensServed, reread+c.TokensReread
		if c.Diverted {
			diverted++
		}
	}
	writeJSON(w, 200, map[string]any{
		"configured": len(tankSecret()) >= 16, "state": state, "catches": items, "bait": agent.PlanBait(paths),
		"totals": map[string]any{"catches": len(items), "diverted": diverted, "held_ms": held, "tokens_served": served, "tokens_reread": reread},
	})
}

// homeOverview answers three questions: what needs a person, what changed, and what
// it cost.
func (s *Server) homeOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(err error) bool {
		if err != nil {
			writeOntologyErr(w, err)
		}
		return err != nil
	}
	g, err := s.onto().Graph(ctx)
	if fail(err) {
		return
	}
	proposals, err := s.onto().Proposals(ctx, "pending", 100)
	if fail(err) {
		return
	}
	changes, err := s.onto().RecentChanges(ctx, 6)
	if fail(err) {
		return
	}
	cost, err := s.onto().CostOfDecisions(ctx, 7)
	if fail(err) {
		return
	}
	catches, err := s.m.PG().TankCatches(ctx, 5)
	if fail(err) {
		return
	}
	recent := 0
	for _, c := range catches {
		if time.Since(c.LastSeen) < 24*time.Hour {
			recent++
		}
	}
	rank := g.Rank()
	uncertified, unknown := 0, 0
	for _, c := range rank {
		if (c.Level == "critical" || c.Level == "high") && !c.Certified {
			uncertified++
		}
		for _, u := range c.Unknown {
			if u == "exposure" {
				unknown++
			}
		}
	}
	paths := agent.MirrorPaths(g)
	var top *agent.MirrorPath
	if len(paths) > 0 {
		top = &paths[0]
		for i := range paths { // the fix that cuts the most paths comes first
			if paths[i].Break.PathsCut > top.Break.PathsCut {
				top = &paths[i]
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"empty": len(g.Objects) == 0, "proposals": len(proposals), "uncertified": uncertified, "unknown_exposure": unknown,
		"catches_today": recent, "critical": rank[:min(3, len(rank))], "best_fix": top, "paths": len(paths), "changes": changes, "cost": cost,
	})
}
