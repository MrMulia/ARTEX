package agent

import (
	"context"

	actool "github.com/Autumn-27/norma/tool"
)

// ExecutionToolOpts configures FinalizeExecutionTools — the shared assembly path
// used by inner workers and the external driver so both see wire tools, confined
// file tools, Bash/WebFetch, and skill/MCP augmentations the same way.
type ExecutionToolOpts struct {
	WorkDir       string
	AgentKey      string // AugmentTools binding key, e.g. worker or planner
	IntentSummary string // optional tool-RAG query seed (worker intents)
}

// FinalizeExecutionTools appends wire tools (when a recorder is on ctx), confined
// SDK file tools + Bash, then runs AugmentTools (skills/MCP + DB bindings).
// The caller must defer the returned cleanup after a tool call round.
func FinalizeExecutionTools(ctx context.Context, tsx *ToolSet, domain []actool.CoreTool, opts ExecutionToolOpts) ([]actool.CoreTool, DeferredInfo, func()) {
	agentKey := opts.AgentKey
	if agentKey == "" {
		agentKey = "worker"
	}
	base := append([]actool.CoreTool{}, domain...)
	base = withWireTools(ctx, tsx, base)
	base = withProtocolVerifiers(ctx, tsx, base)
	base = append(base, workerDefaultTools(opts.WorkDir)...)
	base = dropUnavailablePyExec(ctx, base)
	if opts.IntentSummary != "" {
		ctx = WithToolQuery(ctx, opts.IntentSummary)
	}
	tools, def, cleanup := AugmentTools(ctx, agentKey, base)
	if cleanup == nil {
		cleanup = func() {}
	}
	return tools, def, cleanup
}
