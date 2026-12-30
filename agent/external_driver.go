package agent

import (
	"context"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	actool "github.com/Autumn-27/norma/tool"
)

// ExternalDriverAgentKey is the ToolResolve / AugmentTools agent key for the
// outside driver. Bindings match if the tool is enabled for planner, worker, or
// mainagent (union), so planner tools like add_intent stay on the driver surface.
const ExternalDriverAgentKey = "external"

// ExternalDriverOpts is the in-process worker/planner/main-agent tool surface an
// outside agent uses. The tools are the same implementations the inner LLM
// agents call, including sandbox-wrapped Bash and proxy-routed WebFetch.
type ExternalDriverOpts struct {
	WorkDir       string
	TaskID        int64
	Intent        *db.Node
	Assets        *db.AssetStore
	Store         *db.ExplorationStore
	ProxyAddr     string
	ProxyCACert   string
	Finding       FindingRecorder
	Enrich        EnrichTrigger
	NotifyFinding func(int64, string)
	Notify        func()
	WorkerName    string
}

// ExternalDriverRuntime is one assembled tool set plus the Bash environment
// and working directory those tools expect.
type ExternalDriverRuntime struct {
	Tools      []actool.CoreTool
	ByName     map[string]actool.CoreTool
	BashEnv    []string
	WorkingDir string
	ToolSet    *ToolSet
	Cleanup    func()
}

// ExternalDriverCatalogTool is one inner capability published to MCP.
type ExternalDriverCatalogTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
	ReadOnly    bool           `json:"read_only"`
}

// AssembleExternalDriverTools builds the guarded union of worker, planner and
// main-agent tools an outside driver needs. ctx must already carry the task
// sandbox, target scope and run info.
func AssembleExternalDriverTools(ctx context.Context, opts ExternalDriverOpts) *ExternalDriverRuntime {
	name := opts.WorkerName
	if name == "" {
		name = "external"
	}
	tsx := NewToolSet(opts.Store, name)
	tsx.SetFindingRecorder(opts.Finding)
	if c, ok := opts.Finding.(TrafficCaptureChecker); ok {
		tsx.SetTrafficProofChecker(c.TrafficExists)
	}
	if c, ok := opts.Finding.(TaskTrafficCaptureChecker); ok {
		tsx.SetTaskTrafficChecker(c.TrafficExistsForTask)
	}
	tsx.SetTaskID(opts.TaskID)
	tsx.SetProxy(opts.ProxyAddr, opts.ProxyCACert)
	tsx.SetStatefulGuard(intercept.StatefulGuardFromContext(ctx))
	tsx.SetCoverageEnabled(coverageOn(opts.Assets, opts.TaskID))
	if opts.Assets != nil {
		tsx.SetAssetStore(opts.Assets, opts.Assets.Companies())
	}
	tsx.SetWorkBase(opts.WorkDir)
	if opts.Intent != nil {
		tsx.SetOwnerNode(opts.Intent.ID)
	}
	tsx.SetEnrich(opts.Enrich)
	tsx.SetNotifyFinding(opts.NotifyFinding)
	tsx.SetNotify(opts.Notify)

	domain := assembleExternalDriverToolList(ctx, tsx, opts)
	intentSummary := ""
	if opts.Intent != nil {
		intentSummary = nodeSummary(opts.Intent)
	}
	tools, _, cleanup := FinalizeExecutionTools(ctx, tsx, domain, ExecutionToolOpts{
		WorkDir:       opts.WorkDir,
		AgentKey:      ExternalDriverAgentKey,
		IntentSummary: intentSummary,
	})

	intentID := int64(0)
	if opts.Intent != nil {
		intentID = opts.Intent.ID
	}
	runDir := EnsureRunDir(opts.WorkDir, opts.TaskID, intentID)
	byName := make(map[string]actool.CoreTool, len(tools))
	for _, tool := range tools {
		byName[tool.Name()] = tool
	}
	env := append(proxyEnvForTask(opts.ProxyAddr, opts.ProxyCACert, opts.TaskID), taskEnv(opts.TaskID))
	return &ExternalDriverRuntime{
		Tools:      tools,
		ByName:     byName,
		BashEnv:    env,
		WorkingDir: runDir,
		ToolSet:    tsx,
		Cleanup:    cleanup,
	}
}

func assembleExternalDriverToolList(ctx context.Context, tsx *ToolSet, opts ExternalDriverOpts) []actool.CoreTool {
	base := append([]actool.CoreTool{}, tsx.WorkerTools()...)
	base = append(base, tsx.PlannerTools()...)
	base = append(base, tsx.MainAgentTools()...)
	base = tsx.DropUnconfiguredGhidraTools(tsx.DropCoverageTools(base))
	return withWebFetch(ctx, dedupeTools(base), opts.ProxyAddr, opts.ProxyCACert)
}

// ExternalDriverCatalog lists every inner tool an outside driver can execute.
func ExternalDriverCatalog() []ExternalDriverCatalogTool {
	opts := ExternalDriverOpts{WorkDir: ".", WorkerName: "external"}
	tsx := NewToolSet(nil, opts.WorkerName)
	tsx.SetCoverageEnabled(true)
	tools := assembleExternalDriverToolList(context.Background(), tsx, opts)
	tools = append(tools, workerDefaultTools(opts.WorkDir)...)
	tools = dedupeTools(tools)
	out := make([]ExternalDriverCatalogTool, 0, len(tools))
	for _, tool := range tools {
		out = append(out, ExternalDriverCatalogTool{
			Name:        tool.Name(),
			Description: tool.Description(),
			InputSchema: tool.InputSchema(),
			ReadOnly:    ExternalDriverReadOnly(tool.Name()) || tool.IsReadOnly(nil),
		})
	}
	return out
}

func dedupeTools(tools []actool.CoreTool) []actool.CoreTool {
	seen := map[string]bool{}
	out := make([]actool.CoreTool, 0, len(tools))
	for _, tool := range tools {
		if tool == nil || seen[tool.Name()] {
			continue
		}
		seen[tool.Name()] = true
		out = append(out, tool)
	}
	return out
}

// ExternalDriverReadOnly reports tools an outside driver may call before
// claiming an intent. Mutating and execution tools still require a claim.
func ExternalDriverReadOnly(name string) bool {
	switch name {
	case "graph_overview", "list_facts", "list_findings", "list_goals", "list_assets",
		"node_detail", "list_companies", "knowledge_lookup", "cve_lookup",
		"get_intent_context", "task_brief", "lease_status",
		"search_all_worker_traces", "get_worker_trace", "get_worker_output",
		"expand_digest", "list_untested_assets", "list_planning_continuations",
		"onto_query", "critical_assets", "mirror_paths",
		"add_intent":
		return true
	default:
		return false
	}
}

// ExternalDriverPlannerTool reports planner mutations the outside driver may
// call while acting as the inner planner, without claiming a worker lane.
func ExternalDriverPlannerTool(name string) bool {
	switch name {
	case "add_intent", "prove_goal", "goal_met", "kill_work", "steer_work",
		"upsert_hypothesis", "record_capability", "report_planning_wait",
		"add_task_scope", "add_company_scope", "report_finding",
		"mirror_review", "onto_propose",
		"add_hint", "set_goals", "set_constraints":
		return true
	default:
		return false
	}
}

// ExternalDriverUnclaimed reports tools callable with no claimed worker lane.
func ExternalDriverUnclaimed(name string) bool {
	return ExternalDriverReadOnly(name) || ExternalDriverPlannerTool(name)
}
