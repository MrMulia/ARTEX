package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/db"
)

var driverProposalSeq atomic.Uint64

// driverProposal is one dreamer or tournament lead waiting for the outside planner.
type driverProposal struct {
	ID      string         `json:"id"`
	Kind    string         `json:"kind"`
	Summary string         `json:"summary"`
	Payload map[string]any `json:"payload,omitempty"`
	At      string         `json:"at"`
}

type driverProposalQueue struct {
	mu    sync.Mutex
	items []driverProposal
}

func (s *Server) proposalQueue(taskID string) *driverProposalQueue {
	if v, ok := s.driverProposals.Load(taskID); ok {
		return v.(*driverProposalQueue)
	}
	q := &driverProposalQueue{}
	actual, _ := s.driverProposals.LoadOrStore(taskID, q)
	return actual.(*driverProposalQueue)
}

func (s *Server) enqueueDriverProposal(t *Task, kind, summary string, payload map[string]any) driverProposal {
	p := driverProposal{
		ID:      fmt.Sprintf("p%d", driverProposalSeq.Add(1)),
		Kind:    kind,
		Summary: strings.TrimSpace(summary),
		Payload: payload,
		At:      time.Now().UTC().Format(time.RFC3339),
	}
	q := s.proposalQueue(t.ID)
	q.mu.Lock()
	q.items = append(q.items, p)
	q.mu.Unlock()
	if s.engine != nil {
		s.pushDriverEvent(t, driverEvent{
			Kind:    "proposal_pending",
			Summary: fmt.Sprintf("Proposal %s (%s): %s", p.ID, p.Kind, p.Summary),
		})
	}
	if t.Store != nil {
		t.Notify()
	}
	return p
}

func (s *Server) pendingDriverProposals(taskID string) []driverProposal {
	if s == nil || taskID == "" {
		return nil
	}
	v, ok := s.driverProposals.Load(taskID)
	if !ok {
		return nil
	}
	q := v.(*driverProposalQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	out := make([]driverProposal, len(q.items))
	copy(out, q.items)
	return out
}

func (s *Server) takeDriverProposal(taskID, id string) (driverProposal, bool) {
	v, ok := s.driverProposals.Load(taskID)
	if !ok {
		return driverProposal{}, false
	}
	q := v.(*driverProposalQueue)
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, item := range q.items {
		if item.ID == id {
			q.items = append(q.items[:i], q.items[i+1:]...)
			return item, true
		}
	}
	return driverProposal{}, false
}

func (s *Server) queueDreamerWritebacks(t *Task, writebacks []db.DreamerWriteback) {
	if t == nil {
		return
	}
	for _, wb := range writebacks {
		summary, _ := wb.Payload["summary"].(string)
		kind := "dreamer_fact"
		if wb.Kind == db.KindIntent {
			kind = "dreamer_intent"
		}
		payload := map[string]any{"writeback_kind": wb.Kind, "payload": wb.Payload}
		s.enqueueDriverProposal(t, kind, summary, payload)
	}
}

func (s *Server) queueTournamentProposal(ctx context.Context, t *Task) {
	if s == nil || s.engine == nil || t == nil || t.Store == nil || !t.ExternalPlanner() {
		return
	}
	n := s.engine.tournamentBranches(ctx, t)
	if n == 0 {
		return
	}
	if n = min(n, s.engine.m.Workers()); n < db.MinBranches || !s.engine.dispatching(t) || s.engine.budgetBlocksClaim(t.ID) {
		return
	}
	objective, summary, reason, err := s.engine.tournamentObjective(ctx, t)
	if err != nil || objective == nil {
		return
	}
	assets, _ := s.engine.intentFrontierTargets(objective)
	if err := s.engine.tournamentRefused(ctx, t, objective, summary, assets); err != nil {
		return
	}
	for _, pending := range s.pendingDriverProposals(t.ID) {
		if pending.Kind == "tournament" {
			if id, _ := pending.Payload["objective_id"].(float64); int64(id) == objective.ID {
				return
			}
			if id, ok := pending.Payload["objective_id"].(int64); ok && id == objective.ID {
				return
			}
		}
	}
	s.enqueueDriverProposal(t, "tournament", fmt.Sprintf("Open a %d-branch tournament on #%d: %s (%s)", n, objective.ID, summary, reason), map[string]any{
		"objective_id": objective.ID,
		"summary":      summary,
		"reason":       reason,
		"assets":       assets,
		"branches":     n,
	})
}

func (s *Server) driverProposalDecide(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalPlanner(w, r)
	if !ok {
		return
	}
	var req struct {
		ID     string `json:"id"`
		Accept bool   `json:"accept"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		writeErr(w, 400, "id is required")
		return
	}
	proposal, found := s.takeDriverProposal(t.ID, id)
	if !found {
		writeErr(w, 404, "proposal not found")
		return
	}
	if !req.Accept {
		writeJSON(w, 200, map[string]any{"ok": true, "id": id, "accepted": false})
		return
	}
	if err := s.applyDriverProposal(r.Context(), t, proposal); err != nil {
		s.enqueueDriverProposal(t, proposal.Kind, proposal.Summary, proposal.Payload)
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "accepted": true})
}

func (s *Server) applyDriverProposal(ctx context.Context, t *Task, proposal driverProposal) error {
	switch proposal.Kind {
	case "dreamer_intent":
		payload, _ := proposal.Payload["payload"].(map[string]any)
		if payload == nil {
			payload = map[string]any{"summary": proposal.Summary}
		}
		_, err := t.Store.AddNodeContext(ctx, db.KindIntent, payload, 5, "open", "dreamer", nil)
		if err == nil {
			t.Notify()
		}
		return err
	case "dreamer_fact":
		payload, _ := proposal.Payload["payload"].(map[string]any)
		if payload == nil {
			payload = map[string]any{"summary": proposal.Summary}
		}
		_, err := t.Store.AddNodeContext(ctx, db.KindFact, payload, 5, "confirmed", "dreamer", nil)
		return err
	case "tournament":
		objectiveID := proposalInt64(proposal.Payload["objective_id"])
		if objectiveID <= 0 {
			return fmt.Errorf("tournament proposal is missing objective_id")
		}
		objective, err := t.Store.GetNode(objectiveID)
		if err != nil || objective == nil {
			return fmt.Errorf("tournament objective #%d is gone", objectiveID)
		}
		summary, _ := proposal.Payload["summary"].(string)
		n := int(proposalInt64(proposal.Payload["branches"]))
		if n < db.MinBranches {
			n = db.MinBranches
		}
		assets := proposalInt64s(proposal.Payload["assets"])
		ids, err := t.Store.OpenTournament(ctx, objective, summary, assets, n)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return fmt.Errorf("tournament did not open")
		}
		t.Store.WakeWorkers()
		t.Notify()
		return nil
	default:
		return fmt.Errorf("unknown proposal kind %q", proposal.Kind)
	}
}

func proposalInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		return 0
	}
}

func proposalInt64s(v any) []int64 {
	switch xs := v.(type) {
	case []int64:
		return xs
	case []any:
		out := make([]int64, 0, len(xs))
		for _, item := range xs {
			if id := proposalInt64(item); id > 0 {
				out = append(out, id)
			}
		}
		return out
	default:
		return nil
	}
}
