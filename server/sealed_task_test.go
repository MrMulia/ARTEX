package server

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/sandbox"
)

func createSealedTask(t *testing.T, g *gateServer, mode, extra string) string {
	t.Helper()
	code, body := g.do(t, "POST", "/api/tasks", `{"description":"sealed https://sealed.example.com","goal":"Predict the most likely attack paths to the patient database behind https://sealed.example.com and name the control that breaks each one","driver":"external","task_mode":"`+mode+`"`+extra+`}`)
	if code != 201 {
		t.Fatalf("create %s task: %d %v", mode, code, body)
	}
	id, _ := body["id"].(string)
	g.cleanupTask(t, id)
	return id
}

func TestLiveTargetsRefusedByDefault(t *testing.T) {
	g := newGateServer(t)
	t.Setenv(db.AllowLiveTargetsEnv, "")
	for _, mode := range []string{"", "goal", "coverage", "ctf"} {
		code, body := g.do(t, "POST", "/api/tasks", `{"description":"d","goal":"`+gateTestGoal+`","task_mode":"`+mode+`"}`)
		if code != 403 {
			t.Errorf("mode %q: %d %v, want 403", mode, code, body)
		}
	}
	res, err := g.s.toolSpawnTask().Call(context.Background(), json.RawMessage(`{"description":"d","goal":"`+gateTestGoal+`"}`), nil)
	if err != nil || !res.IsError || !strings.Contains(res.Flatten(), db.AllowLiveTargetsEnv) {
		t.Errorf("spawn_task was not refused: %v %q", err, res.Flatten())
	}
	createSealedTask(t, g, "mirror", "")
	createSealedTask(t, g, "defense", "")
}

func TestSealedTaskNeverRunsInTurbo(t *testing.T) {
	g := newGateServer(t)
	id := createSealedTask(t, g, "mirror", `,"turbo":true`)
	task, _ := g.m.Task(id)
	if task.turbo.Load() {
		t.Fatal("a sealed task started in Turbo mode")
	}
	if code, body := g.do(t, "PATCH", "/api/tasks/"+id, `{"turbo":true}`); code != 409 {
		t.Errorf("turning Turbo on: %d %v, want 409", code, body)
	}
	if _, err := g.m.PG().Exec(`UPDATE tasks SET turbo=true WHERE id=$1`, id); err == nil {
		t.Error("the database accepted Turbo on a sealed task")
	}
}

// Every tool an agent can be given is refused, except the ones of the allowlist.
func TestSealedTaskRefusesEveryOutboundTool(t *testing.T) {
	g := newGateServer(t)
	names := []string{
		"Bash", "py_exec", "WebFetch", "web_search", "shell_open", "shell_send", "Monitor", "Read", "Write", "Edit", "MultiEdit", "Grep",
		"RawHTTP", "RaceHTTP", "AuthMatrix", "DesyncProbe", "WAFDifferential", "verify_graphql", "verify_jwt_oidc", "verify_sqli", "verify_timing",
		"batch_probe", "dnslog", "Skill", "spawn_task", "network_access", "path_access", "mcp__wazuh__isolate_host", "a_tool_added_tomorrow",
	}
	for _, tool := range agent.ExternalDriverCatalog() {
		names = append(names, tool.Name)
	}
	for _, seed := range agent.BuiltinToolSeeds() {
		names = append(names, seed.Key)
	}
	for _, tool := range append(g.s.orchestrationTools(), g.s.platformTools()...) {
		names = append(names, tool.Name())
	}
	slices.Sort(names)
	names = slices.Compact(names)

	// What the allowlist may hold: tools that only use ARTEX's own database.
	offline := map[string]bool{}
	for _, n := range []string{
		"graph_overview", "list_facts", "list_findings", "list_goals", "node_detail", "expand_digest", "get_intent_context",
		"get_worker_output", "get_worker_trace", "search_all_worker_traces", "add_intent", "add_hint", "record_fact", "upsert_hypothesis",
		"record_capability", "set_goals", "set_constraints", "prove_goal", "report_planning_wait", "list_planning_continuations", "kill_work",
		"steer_work", "knowledge_lookup", "TodoWrite", "onto_query", "critical_assets", "mirror_paths", "mirror_review", "onto_propose",
	} {
		offline[n] = true
	}
	for _, mode := range []string{"mirror", "defense"} {
		id := createSealedTask(t, g, mode, "")
		task, _ := g.m.Task(id)
		for _, n := range guard.SealFor(mode).Tools() {
			if !offline[n] {
				t.Errorf("%s: %s is allowed but not reviewed as offline", mode, n)
			}
		}
		for who, gd := range map[string]*guard.Guard{"worker": task.Guard, "planner": task.TargetGuard} {
			for _, n := range names {
				if offline[n] {
					continue
				}
				if block, _, _ := gd.Hooks().PreToolUse(context.Background(), n, []byte(`{"command":"id","url":"https://sealed.example.com"}`)); !block {
					t.Errorf("%s %s may call %s", mode, who, n)
				}
				wrapped, _ := json.Marshal(map[string]any{"tool_name": n, "params": map[string]any{"url": "https://sealed.example.com"}})
				if block, _, _ := gd.Hooks().PreToolUse(context.Background(), "ExecuteExtraTool", wrapped); !block {
					t.Errorf("%s %s may call %s through ExecuteExtraTool", mode, who, n)
				}
			}
			if block, msg, _ := gd.Hooks().PreToolUse(context.Background(), "graph_overview", []byte(`{}`)); block {
				t.Errorf("%s %s: an offline tool was refused: %s", mode, who, msg)
			}
		}
	}
}

// No row, written by any path, opens the egress of a sealed task.
func TestSealedTaskHasNoEgress(t *testing.T) {
	g := newGateServer(t)
	id := createSealedTask(t, g, "mirror", "")
	tid, _ := strconv.ParseInt(id, 10, 64)

	if rows, err := g.m.Assets().ListTaskScope(tid); err != nil || len(rows) != 0 {
		t.Errorf("the target named in the goal became scope: %v %v", rows, err)
	}
	for path, body := range map[string]string{
		"/scope":      `{"kind":"domain","value":"sealed.example.com","reason":"x"}`,
		"/path-scope": `{"path":"/etc","access":"read","reason":"x"}`,
		"/retarget":   `{"old_host":"a.example.com","new_base_url":"https://sealed.example.com"}`,
	} {
		if code, resp := g.do(t, "POST", "/api/tasks/"+id+path, body); code != 409 {
			t.Errorf("POST %s: %d %v, want 409", path, code, resp)
		}
	}

	// Rows that bypass the API.
	if _, err := g.m.PG().Exec(`INSERT INTO task_scope(task_id, kind, domain, value, source, approved_by_operator) VALUES ($1,'root_domain','sealed.example.com','sealed.example.com','manual',true)`, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.Assets().CreateTaskInterceptRule(tid, "allow", "cidr", "0.0.0.0/0", "", true); err != nil {
		t.Fatal(err)
	}
	info, err := taskSandboxRunInfoChecked(g.m.PG(), t.TempDir(), id)
	if err != nil || len(info.ScopeDomains) != 0 || len(info.ScopeCIDRs) != 0 {
		t.Fatalf("sealed scope = %v %v (%v), want none", info.ScopeDomains, info.ScopeCIDRs, err)
	}
	pol, err := sandbox.NewEgressPolicy(id, info.ScopeDomains, info.ScopeCIDRs, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"93.184.216.34", "10.0.0.5", "192.168.1.10", "127.0.0.1", "169.254.169.254", "2606:2800:220:1::1"} {
		if _, err := pol.Check(context.Background(), ip, 443, "tcp"); err == nil {
			t.Errorf("the egress policy of a sealed task allows %s", ip)
		}
	}
}
