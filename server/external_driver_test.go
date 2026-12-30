package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestReadyForExternalDriverWithoutLLM(t *testing.T) {
	e := NewEngine(nil)
	if e.ReadyFor(&Task{ID: "1"}) {
		t.Fatal("llm task reported ready without a planner/worker pair")
	}
	if !e.ReadyFor(&Task{ID: "2", Driver: db.TaskDriverExternal}) {
		t.Fatal("external driver task should be ready without an LLM")
	}
}

func TestCreateExternalDriverTask(t *testing.T) {
	g := newGateServer(t)
	code, body := g.do(t, "POST", "/api/tasks", `{"description":"external driver target","goal":"`+gateTestGoal+`","driver":"external"}`)
	if code != 201 {
		t.Fatalf("create external task: %d %v", code, body)
	}
	if body["driver"] != "external" {
		t.Fatalf("created driver = %v, want external", body["driver"])
	}
	id, _ := body["id"].(string)
	if id == "" {
		t.Fatal("missing task id")
	}
	g.cleanupTask(t, id)

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver", "")
	if code != 200 || body["driver"] != "external" {
		t.Fatalf("driver status: %d %v", code, body)
	}
	code, body = g.do(t, "GET", "/api/driver", "")
	if code != 200 {
		t.Fatalf("driver overview: %d %v", code, body)
	}
	listed, _ := body["tasks"].([]any)
	found := false
	for _, raw := range listed {
		item, _ := raw.(map[string]any)
		if item["id"] == id {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("driver overview missing task %s: %v", id, body)
	}

	code, body = g.do(t, "POST", "/api/tasks", `{"description":"bad driver","goal":"`+gateTestGoal+`","driver":"cursor"}`)
	if code != 400 {
		t.Fatalf("unknown driver: %d %v, want 400", code, body)
	}

	code, body = g.do(t, "POST", "/api/tasks", `{"description":"llm task","goal":"`+gateTestGoal+`"}`)
	if code != 201 {
		t.Fatalf("create llm task: %d %v", code, body)
	}
	llmID, _ := body["id"].(string)
	g.cleanupTask(t, llmID)
	if body["driver"] != "llm" && body["driver"] != nil && body["driver"] != "" {
		t.Fatalf("default driver = %v, want llm", body["driver"])
	}
	code, body = g.do(t, "GET", "/api/tasks/"+llmID+"/driver", "")
	if code != 400 {
		t.Fatalf("llm task driver status: %d %v, want 400", code, body)
	}
}

func newLiveGateServer(t *testing.T) *gateServer {
	t.Helper()
	skipWithoutDSN(t)
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	return &gateServer{s: s, m: m, token: token}
}

func TestExternalDriverClaimCallFinish(t *testing.T) {
	g := newLiveGateServer(t)
	code, body := g.do(t, "POST", "/api/tasks", `{"description":"external driver live","goal":"`+gateTestGoal+`","driver":"external"}`)
	if code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	id, _ := body["id"].(string)
	g.cleanupTask(t, id)

	deadline := time.Now().Add(8 * time.Second)
	var frontier []any
	for time.Now().Before(deadline) {
		code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver", "")
		if code == 200 {
			if started, _ := body["started"].(bool); started {
				if raw, ok := body["frontier"].([]any); ok && len(raw) > 0 {
					frontier = raw
					break
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if len(frontier) == 0 {
		t.Fatalf("external task never exposed a claimable intent: %d %v", code, body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/call", `{"tool":"Bash","input":{"command":"echo hi"}}`)
	if code != 409 {
		t.Fatalf("Bash before claim: %d %v, want 409", code, body)
	}

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver/tools", "")
	if code != 200 {
		t.Fatalf("driver tools: %d %v", code, body)
	}
	listed, _ := body["tools"].([]any)
	have := map[string]bool{}
	for _, raw := range listed {
		item, _ := raw.(map[string]any)
		name, _ := item["name"].(string)
		have[name] = true
	}
	for _, name := range []string{"Bash", "add_intent", "set_goals", "add_hint", "prove_goal", "recon_pipeline"} {
		if !have[name] {
			t.Fatalf("driver tools missing %s: %v", name, body)
		}
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/claim", `{}`)
	if code != 200 {
		t.Fatalf("claim: %d %v", code, body)
	}
	if prompt, _ := body["worker_prompt"].(string); !strings.Contains(prompt, "intent") {
		t.Fatalf("claim missing worker_prompt: %v", body["worker_prompt"])
	}
	if _, ok := body["task_brief"]; !ok {
		t.Fatalf("claim missing task_brief: %v", body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/call", `{"tool":"list_goals","input":{}}`)
	if code != 200 || body["is_error"] == true {
		t.Fatalf("list_goals: %d %v", code, body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/call", `{"tool":"Bash","input":{"command":"echo driver-ok"}}`)
	if code != 200 || body["is_error"] == true {
		t.Fatalf("Bash: %d %v", code, body)
	}
	if out, _ := body["output"].(string); !strings.Contains(out, "driver-ok") {
		t.Fatalf("Bash output = %v", body["output"])
	}

	if body["writeback_required"] != true {
		t.Fatalf("Bash should require write-back: %v", body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/finish", `{"state":"done"}`)
	if code != 200 {
		t.Fatalf("finish: %d %v", code, body)
	}
	if body["checkpoint_fact_id"] == nil {
		t.Fatalf("finish without record_fact should write a checkpoint: %v", body)
	}
}

func TestExternalDriverMultiClaim(t *testing.T) {
	g := newLiveGateServer(t)
	oldWorkers := g.m.Workers()
	if err := g.m.SetWorkers(defaultWorkers); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.m.SetWorkers(oldWorkers) })
	code, body := g.do(t, "POST", "/api/tasks", `{"description":"external driver lanes","goal":"`+gateTestGoal+`","driver":"external"}`)
	if code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	id, _ := body["id"].(string)
	g.cleanupTask(t, id)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver", "")
		if code == 200 {
			if started, _ := body["started"].(bool); started {
				if raw, ok := body["frontier"].([]any); ok && len(raw) > 0 {
					break
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/claim", `{}`)
	if code != 200 {
		t.Fatalf("first claim: %d %v", code, body)
	}
	if body["worker"] != "work#1" {
		t.Fatalf("first worker = %v, want work#1", body["worker"])
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/call", `{"tool":"add_intent","input":{"summary":"second lane probe"}}`)
	if code != 200 || body["is_error"] == true {
		t.Fatalf("add_intent: %d %v", code, body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/claim", `{"worker":"work#2"}`)
	if code != 200 {
		t.Fatalf("second claim: %d %v", code, body)
	}
	if body["worker"] != "work#2" {
		t.Fatalf("second worker = %v, want work#2", body["worker"])
	}

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver", "")
	if code != 200 {
		t.Fatalf("status: %d %v", code, body)
	}
	lanes, _ := body["claimed_lanes"].([]any)
	if len(lanes) < 2 {
		t.Fatalf("claimed_lanes = %v, want 2", body["claimed_lanes"])
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/call", `{"tool":"Bash","input":{"command":"echo hi"}}`)
	if code != 409 {
		t.Fatalf("Bash without worker while two lanes claimed: %d %v, want 409", code, body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/call", `{"tool":"list_goals","input":{}}`)
	if code != 200 || body["is_error"] == true {
		t.Fatalf("list_goals while two lanes claimed: %d %v", code, body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/finish", `{"state":"done","worker":"work#2"}`)
	if code != 200 {
		t.Fatalf("finish work#2: %d %v", code, body)
	}
	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/finish", `{"state":"done","worker":"work#1"}`)
	if code != 200 {
		t.Fatalf("finish work#1: %d %v", code, body)
	}
}

func TestExternalDriverPlannerRound(t *testing.T) {
	g := newLiveGateServer(t)
	code, body := g.do(t, "POST", "/api/tasks", `{"description":"external planner","goal":"`+gateTestGoal+`","driver":"external"}`)
	if code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	id, _ := body["id"].(string)
	g.cleanupTask(t, id)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver", "")
		if code == 200 {
			if started, _ := body["started"].(bool); started {
				if raw, ok := body["frontier"].([]any); ok && len(raw) > 0 {
					break
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/claim", `{}`)
	if code != 200 {
		t.Fatalf("claim: %d %v", code, body)
	}
	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/finish", `{"state":"done"}`)
	if code != 200 {
		t.Fatalf("finish: %d %v", code, body)
	}

	deadline = time.Now().Add(8 * time.Second)
	pending := false
	for time.Now().Before(deadline) {
		code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver/chat", "")
		if code == 200 && body["planner_pending"] == true {
			pending = true
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !pending {
		t.Fatalf("planner round never waited for the outside driver: %d %v", code, body)
	}
	if msg, _ := body["planner_message"].(string); !strings.Contains(msg, "inner planner") || !strings.Contains(msg, "add_intent") {
		t.Fatalf("planner_message = %v", body["planner_message"])
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/call", `{"tool":"prove_goal","input":{"goal_id":1}}`)
	if code == 409 {
		t.Fatalf("prove_goal should be callable as planner without a claim: %d %v", code, body)
	}

	code, body = g.do(t, "POST", "/api/tasks/"+id+"/driver/planner", `{"reason":"planner round complete"}`)
	if code != 200 || body["ok"] != true {
		t.Fatalf("planner done: %d %v", code, body)
	}

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/driver/chat", "")
	if code != 200 || body["planner_pending"] == true {
		t.Fatalf("planner still pending after done: %d %v", code, body)
	}

	code, body = g.do(t, "GET", "/api/tasks/"+id+"/llm/resolution", "")
	if code != 200 {
		t.Fatalf("resolution: %d %v", code, body)
	}
	planner, _ := body["planner"].(map[string]any)
	if planner["name"] != externalDriverModelLabel {
		t.Fatalf("planner name = %v, want %q", planner["name"], externalDriverModelLabel)
	}
}
