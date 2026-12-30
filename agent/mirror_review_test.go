package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/ontology"
	actool "github.com/Autumn-27/norma/tool"
)

// A hosted model must not learn which machines and accounts exist.
func TestMirrorBriefHidesTheTopology(t *testing.T) {
	g := hospitalGraph(t, nil)
	brief := NewMirrorBrief(g, MirrorPaths(g))
	for _, o := range g.Objects {
		if o.Type != ontology.Asset && o.Type != ontology.Identity && o.Type != ontology.DataStore {
			continue
		}
		// A key like "directory" is an ordinary word; one with a dash is a host name.
		if strings.Contains(strings.ToLower(brief.Prompt), strings.ToLower(o.Name)) || strings.Contains(o.Key, "-") && strings.Contains(brief.Prompt, o.Key) {
			t.Errorf("the prompt names %s %q", o.Type, o.Name)
		}
	}
	if !strings.Contains(brief.Prompt, "MACHINE_1") || !strings.Contains(brief.Prompt, "patient records") {
		t.Errorf("the prompt lost what the judgement rests on: %s", brief.Prompt)
	}
	if n := len(brief.Prompt); n > 12000 {
		t.Errorf("the prompt has %d characters", n)
	}

	r, err := brief.Parse("Sure:\n```json\n" + `{"summary":"MACHINE_1 is the way in","verdicts":[{"rank":1,"plausible":true,"likely_next":"copy from MACHINE_2","evidence":["ACCOUNT_1 at night"],"breaking_control":"fix MACHINE_1"},{"rank":99,"plausible":true},{"rank":1,"plausible":false}]}` + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Verdicts) != 1 || !r.Verdicts[0].Plausible {
		t.Errorf("verdicts = %+v, want the first one of rank 1 only", r.Verdicts)
	}
	if strings.Contains(r.Summary+r.Verdicts[0].LikelyNext+r.Verdicts[0].Evidence[0], "_1") {
		t.Errorf("placeholders are left: %+v", r)
	}
	for _, bad := range []string{"", "no", "{", `{"verdicts":[]}`, `{"verdicts":[{"rank":77}]}`} {
		if _, err := brief.Parse(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// A sealed run is not given what it would be refused, and opens no MCP server.
func TestSealedRunIsAssembledOffline(t *testing.T) {
	was := ToolAugment()
	t.Cleanup(func() { SetToolAugment(was) })
	connected := false
	SetToolAugment(func(context.Context, string) ([]actool.CoreTool, DeferredInfo, func()) {
		connected = true
		return nil, DeferredInfo{}, nil
	})
	allowed := []string{"onto_query", "mirror_paths", "graph_overview"}
	ctx := WithSealedTools(context.Background(), allowed)
	for name, base := range map[string][]actool.CoreTool{
		"planner": NewToolSet(nil, "").PlannerTools(), "worker": NewToolSet(nil, "").WorkerTools(), "mainagent": NewToolSet(nil, "").MainAgentTools(),
	} {
		tools, _, cleanup := AugmentTools(ctx, name, base)
		cleanup()
		tools = withWebFetch(ctx, tools, "", "")
		for _, tool := range tools {
			if !slices.Contains(allowed, tool.Name()) {
				t.Errorf("%s is given %s", name, tool.Name())
			}
		}
		if len(tools) < 2 {
			t.Errorf("%s got %d tools", name, len(tools))
		}
	}
	if connected {
		t.Error("the MCP servers and skills were assembled")
	}
}
