package db

import "testing"

func TestNormalizeTaskDriver(t *testing.T) {
	got, err := NormalizeTaskDriver("")
	if err != nil || got != TaskDriverLLM {
		t.Fatalf("empty driver = %q, %v; want llm", got, err)
	}
	got, err = NormalizeTaskDriver(TaskDriverExternal)
	if err != nil || got != TaskDriverExternal || !IsExternalDriver(got) {
		t.Fatalf("external driver = %q, %v", got, err)
	}
	if _, err := NormalizeTaskDriver("cursor"); err == nil {
		t.Fatal("unknown driver succeeded")
	}
}
