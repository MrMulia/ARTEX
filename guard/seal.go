package guard

import (
	"maps"
	"slices"

	"github.com/Autumn-27/artex/intercept"
)

// A sealed task reasons about a model of an environment and never touches the
// environment. Its guard is default-deny: a tool runs only when it is listed
// here, so a tool added later (a new built-in, a custom tool, an MCP server) is
// refused until someone decides it may run. That is the opposite of the intercept
// rules, which leave every tool outside their list alone.
//
// Every tool below only reads or writes ARTEX's own database. A tool that opens a
// connection, starts a process, reads files, or hands work to another agent must
// not be added: the sealed tests fail on the ones known today.

// sealedCommon is what both sealed modes may call: the exploration graph of the
// task itself, and the read side of the ontology.
var sealedCommon = []string{
	"graph_overview", "list_facts", "list_findings", "list_goals", "node_detail", "expand_digest",
	"get_intent_context", "get_worker_output", "get_worker_trace", "search_all_worker_traces",
	"add_intent", "add_hint", "record_fact", "upsert_hypothesis", "record_capability",
	"set_goals", "set_constraints", "prove_goal",
	"report_planning_wait", "list_planning_continuations", "kill_work", "steer_work",
	"knowledge_lookup", "TodoWrite",
	"onto_query", "critical_assets", "mirror_paths",
}

// Seal is the allowlist of one sealed task mode.
type Seal struct {
	name  string
	tools map[string]bool
}

func newSeal(name string, extra ...string) *Seal {
	s := &Seal{name: name, tools: map[string]bool{}}
	for _, t := range slices.Concat(sealedCommon, extra) {
		s.tools[t] = true
	}
	return s
}

var (
	mirrorSeal  = newSeal("mirror", "mirror_review")
	defenseSeal = newSeal("defense", "onto_propose")
)

// SealFor returns the seal of a task mode, or nil when the mode is not sealed.
func SealFor(mode string) *Seal {
	switch mode {
	case mirrorSeal.name:
		return mirrorSeal
	case defenseSeal.name:
		return defenseSeal
	}
	return nil
}

// Tools returns the allowed tool names, sorted.
func (s *Seal) Tools() []string {
	if s == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(s.tools))
}

// Allows reports whether the call may run. A call dispatched through
// ExecuteExtraTool is judged on the tool it really runs.
func (s *Seal) Allows(tool string, input []byte) bool {
	if s == nil {
		return true
	}
	if inner, _, wrapped := intercept.UnwrapExtraTool(tool, input); wrapped {
		return s.tools[inner]
	}
	return s.tools[tool]
}

// Seal makes g default-deny with the allowlist of s. A nil s leaves g as it is.
// It must be called before the guard is shared between goroutines.
func (g *Guard) Seal(s *Seal) *Guard {
	if s != nil {
		g.seal = s
	}
	return g
}

func (s *Seal) refusal(tool string) string {
	return "[ARTEX platform control, not target defense] This task is sealed (" + s.name + " mode) and may not call " + tool +
		": it works on a model of the environment, never on the environment. No approval can open it. " +
		"Work with onto_query, critical_assets and mirror_paths instead."
}
