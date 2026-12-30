package server

import (
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestDriverProposalQueueAcceptReject(t *testing.T) {
	s := &Server{}
	task := &Task{ID: "9"}
	first := s.enqueueDriverProposal(task, "dreamer_intent", "Check the reset flow", map[string]any{
		"payload": map[string]any{"summary": "Check the reset flow"},
	})
	second := s.enqueueDriverProposal(task, "tournament", "Open branches", map[string]any{"objective_id": int64(4)})
	pending := s.pendingDriverProposals(task.ID)
	if len(pending) != 2 {
		t.Fatalf("pending = %d, want 2", len(pending))
	}
	got, ok := s.takeDriverProposal(task.ID, first.ID)
	if !ok || got.Kind != "dreamer_intent" {
		t.Fatalf("take first = %+v, %v", got, ok)
	}
	if _, ok := s.takeDriverProposal(task.ID, first.ID); ok {
		t.Fatal("proposal taken twice")
	}
	left := s.pendingDriverProposals(task.ID)
	if len(left) != 1 || left[0].ID != second.ID {
		t.Fatalf("remaining = %+v", left)
	}
}

func TestHybridDriverPredicates(t *testing.T) {
	if !(&Task{Driver: db.TaskDriverHybrid}).ExternalWorkers() || (&Task{Driver: db.TaskDriverHybrid}).ExternalPlanner() {
		t.Fatal("hybrid should use outside workers and the inner planner")
	}
	if !(&Task{Driver: db.TaskDriverHybridPlanner}).ExternalPlanner() || (&Task{Driver: db.TaskDriverHybridPlanner}).ExternalWorkers() {
		t.Fatal("hybrid_planner should use an outside planner and inner workers")
	}
	e := NewEngine(nil)
	if e.ReadyFor(&Task{ID: "3", Driver: db.TaskDriverHybrid}) {
		t.Fatal("hybrid task reported ready without a planner")
	}
}
