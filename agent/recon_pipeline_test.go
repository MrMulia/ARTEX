package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/sandbox"
	actool "github.com/Autumn-27/norma/tool"
)

func TestNormalizeReconURL(t *testing.T) {
	if _, err := normalizeReconURL("https://app.example/login"); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeReconURL("app.example"); err == nil {
		t.Fatal("bare host succeeded")
	}
}

func TestReconPipelineRunsSandboxStages(t *testing.T) {
	dir := t.TempDir()
	runner := &fakeShellRunner{fn: func(_ string, req sandbox.ExecRequest) (sandbox.ExecResponse, error) {
		if len(req.Argv) == 0 {
			t.Fatal("empty argv")
		}
		switch req.Argv[0] {
		case "httpx":
			_ = os.WriteFile(filepath.Join(dir, "httpx.jsonl"), []byte(`{"url":"https://app.example","status_code":200}`+"\n"), 0o644)
		case "katana":
			_ = os.WriteFile(filepath.Join(dir, "katana.jsonl"), []byte(`{"request":{"endpoint":"https://app.example/login"}}`+"\n"), 0o644)
		case "nuclei":
			_ = os.WriteFile(filepath.Join(dir, "nuclei.jsonl"), []byte(""), 0o644)
		}
		return sandbox.ExecResponse{ExitCode: 0}, nil
	}}
	SetSandboxExecutor(&SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	t.Cleanup(func() { SetSandboxExecutor(nil) })

	ts := NewToolSet(nil, "work#1")
	ctx := WithSandboxRunInfo(context.Background(), SandboxRunInfo{TaskID: "recon-pipeline"})
	res, err := ts.runReconPipeline(ctx, []byte(`{"url":"https://app.example","skip_nuclei":true}`), &actool.ToolContext{WorkingDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("pipeline error: %s", res.Flatten())
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Flatten()), &out); err != nil {
		t.Fatal(err)
	}
	stages, _ := out["stages"].(map[string]any)
	httpx, _ := stages["httpx"].(map[string]any)
	if httpx["ok"] != true {
		t.Fatalf("httpx stage = %#v", stages["httpx"])
	}
	calls := runner.recorded()
	if len(calls) != 2 {
		t.Fatalf("sandbox calls = %d, want httpx and katana", len(calls))
	}
	if calls[0].Argv[0] != "httpx" || calls[1].Argv[0] != "katana" {
		t.Fatalf("argv = %v then %v", calls[0].Argv, calls[1].Argv)
	}
	if !strings.Contains(calls[0].Argv[2], "https://app.example") {
		t.Fatalf("httpx target = %v", calls[0].Argv)
	}
}

func TestPlannerAndWorkerPromptsExport(t *testing.T) {
	planner := PlannerPrompt("prove auth bypass", "/data", "/data")
	if !strings.Contains(planner, "prove auth bypass") {
		t.Fatalf("planner prompt missing goal: %s", planner[:min(200, len(planner))])
	}
	worker := WorkerPrompt("", "", "/data", "/data/tasks/1/i2")
	if strings.TrimSpace(worker) == "" {
		t.Fatal("empty worker prompt")
	}
}
