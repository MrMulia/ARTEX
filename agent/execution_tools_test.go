package agent

import (
	"context"
	"testing"
)

func TestFinalizeExecutionToolsAddsWireToolsWithRecorder(t *testing.T) {
	ctx := WithWireRecorder(context.Background(), &fakeWireRecorder{})
	tsx := NewToolSet(nil, "worker")
	tools, _, cleanup := FinalizeExecutionTools(ctx, tsx, tsx.WorkerTools(), ExecutionToolOpts{WorkDir: t.TempDir()})
	defer cleanup()
	names := toolNameSet(tools)
	for _, want := range []string{"Bash", "RawHTTP", "RaceHTTP", "AuthMatrix"} {
		if !names[want] {
			t.Fatalf("missing %s in finalized tools", want)
		}
	}
}

func TestFinalizeExecutionToolsOmitsWireWithoutRecorder(t *testing.T) {
	tsx := NewToolSet(nil, "worker")
	tools, _, cleanup := FinalizeExecutionTools(context.Background(), tsx, tsx.WorkerTools(), ExecutionToolOpts{WorkDir: t.TempDir()})
	defer cleanup()
	names := toolNameSet(tools)
	if names["RawHTTP"] {
		t.Fatal("RawHTTP should not appear without a wire recorder")
	}
}