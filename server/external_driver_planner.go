package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

const (
	externalPlannerWait     = 10 * time.Minute
	externalPlannerOverview = 12000
)

type externalPlannerResult struct {
	met    bool
	reason string
	err    error
}

// externalPlannerMailbox holds one planning round waiting for the outside driver.
type externalPlannerMailbox struct {
	mu       sync.Mutex
	round    int
	src      string
	message  string
	done     chan externalPlannerResult
	answered bool
}

func (s *Server) waitExternalPlanner(ctx context.Context, t *Task, round int, src string, triggers []agent.TriggerEvent) (bool, string, error) {
	if s == nil || t == nil {
		return false, "", fmt.Errorf("external planner unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.queueTournamentProposal(ctx, t)
	message := s.externalPlannerPrompt(ctx, t, round, src, triggers)
	done := make(chan externalPlannerResult, 1)
	s.externalPlanner.Store(t.ID, &externalPlannerMailbox{
		round:   round,
		src:     src,
		message: message,
		done:    done,
	})
	defer s.externalPlanner.Delete(t.ID)

	s.engine.emitActivity(t, db.Activity{
		Worker:  "planner",
		Kind:    "thinking",
		Summary: "Waiting for external planner…",
	})
	s.pushDriverEvent(t, driverEvent{
		Kind:    "planner_pending",
		Worker:  "planner",
		Summary: fmt.Sprintf("Planning round %d is waiting for the outside driver.", round),
	})

	timer := time.NewTimer(externalPlannerWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, "", ctx.Err()
	case <-timer.C:
		err := fmt.Errorf("external planner timed out after %s", externalPlannerWait)
		s.engine.emitActivity(t, db.Activity{
			Worker: "planner", Kind: "text", IsError: true, Summary: err.Error(),
		})
		return false, "", err
	case res := <-done:
		if res.err != nil {
			return false, "", res.err
		}
		met := res.met
		if t.Store != nil {
			if open, err := t.Store.HasOpenGoal(); err == nil && !open {
				met = true
			} else if err == nil && open {
				met = false
			}
		}
		reason := strings.TrimSpace(res.reason)
		if reason == "" {
			reason = "external planner round finished"
		}
		s.engine.emitActivity(t, db.Activity{
			Worker: "planner", Kind: "text", Summary: reason,
		})
		return met, reason, nil
	}
}

func (s *Server) peekExternalPlanner(taskID string) (round int, src, message string, ok bool) {
	v, loaded := s.externalPlanner.Load(taskID)
	if !loaded {
		return 0, "", "", false
	}
	mb := v.(*externalPlannerMailbox)
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if mb.answered || mb.message == "" {
		return 0, "", "", false
	}
	return mb.round, mb.src, mb.message, true
}

func (s *Server) cancelExternalPlanner(taskID string, err error) {
	v, loaded := s.externalPlanner.Load(taskID)
	if !loaded {
		return
	}
	mb := v.(*externalPlannerMailbox)
	mb.mu.Lock()
	if mb.answered {
		mb.mu.Unlock()
		return
	}
	mb.answered = true
	done := mb.done
	mb.mu.Unlock()
	if err == nil {
		err = fmt.Errorf("external planner cancelled")
	}
	select {
	case done <- externalPlannerResult{err: err}:
	default:
	}
}

func (s *Server) driverPlannerDone(w http.ResponseWriter, r *http.Request) {
	t, ok := s.requireExternalPlanner(w, r)
	if !ok {
		return
	}
	var req struct {
		Reason   string `json:"reason"`
		GoalsMet bool   `json:"goals_met"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	v, loaded := s.externalPlanner.Load(t.ID)
	if !loaded {
		writeErr(w, 409, "no planning round is waiting")
		return
	}
	mb := v.(*externalPlannerMailbox)
	mb.mu.Lock()
	if mb.answered {
		mb.mu.Unlock()
		writeErr(w, 409, "planning round already finished")
		return
	}
	mb.answered = true
	done := mb.done
	mb.mu.Unlock()
	select {
	case done <- externalPlannerResult{met: req.GoalsMet, reason: strings.TrimSpace(req.Reason)}:
	default:
	}
	writeJSON(w, 200, map[string]any{"ok": true, "round": mb.round})
}

func (s *Server) attachPlannerPoll(t *Task, out map[string]any) {
	if t == nil || out == nil {
		return
	}
	round, src, message, pending := s.peekExternalPlanner(t.ID)
	out["planner_pending"] = pending
	if !pending {
		return
	}
	out["planner_round"] = round
	out["planner_trigger"] = src
	out["planner_message"] = message
	out["work_pending"] = true
}

func (s *Server) externalPlannerPrompt(ctx context.Context, t *Task, round int, src string, triggers []agent.TriggerEvent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are the ARTEX inner planner for external-driver task %s. Follow the inner planner prompt below. Read the graph, prove goals that have verified evidence, and dispatch intents for worker lanes.\n\n", t.ID)
	dataDir, workDir := "", ""
	if s.m != nil {
		dataDir, workDir = s.m.dir, s.m.dir
	}
	b.WriteString(agent.PlannerPrompt(t.Goal, dataDir, workDir))
	if t.Store != nil {
		b.WriteString(agent.ConstraintPrompt(t.Store))
	}
	fmt.Fprintf(&b, "\n\nRound: %d\nTrigger: %s\nGoal:\n%s\n", round, src, strings.TrimSpace(t.Goal))
	if len(triggers) > 0 {
		b.WriteString("\nTriggers:\n")
		for _, trig := range triggers {
			fmt.Fprintf(&b, "- %s", trig.Kind)
			if trig.IntentID > 0 {
				fmt.Fprintf(&b, " intent #%d", trig.IntentID)
			}
			if d := strings.TrimSpace(trig.Detail); d != "" {
				fmt.Fprintf(&b, ": %s", d)
			}
			b.WriteByte('\n')
		}
	}
	if pending := s.pendingDriverProposals(t.ID); len(pending) > 0 {
		b.WriteString("\nPending dreamer/tournament proposals. Accept or reject each one before planner_done:\n")
		for _, p := range pending {
			fmt.Fprintf(&b, "- %s [%s] %s\n", p.ID, p.Kind, p.Summary)
		}
		b.WriteString("POST /api/tasks/{id}/driver/proposals with {id, accept:true|false}.\n")
	}
	b.WriteString("\nPlaybook:\n")
	b.WriteString("1. Call graph_overview, list_facts, list_findings, list_goals as needed.\n")
	b.WriteString("2. prove_goal only with verified evidence. Never use target_response facts as proof.\n")
	b.WriteString("3. add_intent for uncovered directions, up to four intents.\n")
	b.WriteString("4. kill_work or steer_work when work is stale, blocked, or exhausted.\n")
	b.WriteString("5. Accept or reject pending dreamer/tournament proposals.\n")
	b.WriteString("6. report_planning_wait only when nothing else is runnable.\n")
	b.WriteString("When the round is finished, call artex_driver_planner_done.\n")
	if overview := s.externalPlannerOverview(ctx, t); overview != "" {
		b.WriteString("\nGraph overview:\n")
		b.WriteString(overview)
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *Server) externalPlannerOverview(ctx context.Context, t *Task) string {
	rt, err := s.assembleDriverTools(ctx, t, nil, "planner")
	if err != nil || rt == nil {
		return ""
	}
	if rt.Cleanup != nil {
		defer rt.Cleanup()
	}
	tool, ok := rt.ByName["graph_overview"]
	if !ok {
		return ""
	}
	res, callErr := tool.Call(ctx, []byte(`{}`), &actool.ToolContext{WorkingDir: rt.WorkingDir, Env: rt.BashEnv})
	out := strings.TrimSpace(res.Flatten())
	if callErr != nil && out == "" {
		return ""
	}
	if len(out) > externalPlannerOverview {
		return out[:externalPlannerOverview] + "…"
	}
	return out
}
