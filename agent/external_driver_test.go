package agent

import "testing"

func TestExternalDriverReadOnly(t *testing.T) {
	if !ExternalDriverReadOnly("list_goals") || !ExternalDriverReadOnly("graph_overview") {
		t.Fatal("expected planner read tools to be callable before a claim")
	}
	for _, name := range []string{"Bash", "WebFetch", "record_fact", "report_finding", "prove_goal", "set_goals", "add_hint"} {
		if ExternalDriverReadOnly(name) {
			t.Fatalf("%s should require a claimed intent", name)
		}
	}
}

func TestExternalDriverPlannerToolUnclaimed(t *testing.T) {
	for _, name := range []string{"add_intent", "prove_goal", "kill_work", "steer_work", "set_goals"} {
		if !ExternalDriverUnclaimed(name) {
			t.Fatalf("%s should be callable while acting as planner", name)
		}
	}
	for _, name := range []string{"Bash", "WebFetch", "record_fact"} {
		if ExternalDriverUnclaimed(name) {
			t.Fatalf("%s should still require a claimed intent", name)
		}
	}
}

func TestExternalDriverCatalogIncludesAgentTools(t *testing.T) {
	need := map[string]bool{
		"Bash": false, "WebFetch": false, "record_fact": false, "report_finding": false,
		"add_intent": false, "prove_goal": false, "set_goals": false, "set_constraints": false,
		"add_hint": false, "list_facts": false, "kill_work": false,
	}
	for _, tool := range ExternalDriverCatalog() {
		if _, ok := need[tool.Name]; ok {
			need[tool.Name] = true
		}
		if tool.Name == "" || tool.InputSchema == nil {
			t.Fatalf("catalog tool missing name or schema: %+v", tool)
		}
	}
	for name, found := range need {
		if !found {
			t.Errorf("catalog missing %s", name)
		}
	}
}
