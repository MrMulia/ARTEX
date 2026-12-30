package agent

import (
	"context"

	actool "github.com/Autumn-27/norma/tool"
)

// A sealed run (guard.Seal) is refused every tool outside its allowlist. The same
// list shapes what the run is given in the first place, for two reasons. A tool
// that is only refused when called still costs tokens in every request. And some
// ways out are opened while the tools are put together, before any call the guard
// could see: an MCP server is connected, or the model provider is told to search
// the web by itself.

type sealedRunKey struct{}

// WithSealedTools marks the runs of ctx as sealed: they get the named tools only,
// no MCP servers, no skills and no web access of the provider.
func WithSealedTools(ctx context.Context, names []string) context.Context {
	allowed := make(map[string]bool, len(names))
	for _, n := range names {
		allowed[n] = true
	}
	return context.WithValue(ctx, sealedRunKey{}, allowed)
}

func sealedTools(ctx context.Context) (map[string]bool, bool) {
	allowed, ok := ctx.Value(sealedRunKey{}).(map[string]bool)
	return allowed, ok
}

func sealedRun(ctx context.Context) bool {
	_, ok := sealedTools(ctx)
	return ok
}

func keepSealedTools(ctx context.Context, tools []actool.CoreTool) []actool.CoreTool {
	allowed, ok := sealedTools(ctx)
	if !ok {
		return tools
	}
	out := make([]actool.CoreTool, 0, len(allowed))
	for _, t := range tools {
		if allowed[t.Name()] {
			out = append(out, t)
		}
	}
	return out
}
