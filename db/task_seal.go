package db

import (
	"errors"
	"os"
	"strings"
)

// Sealed task modes work on the defensive ontology. They get no egress, no
// Turbo and only the tools guard.SealFor lists.
const (
	TaskModeMirror  = "mirror"  // the offensive brain, reasoning on a model of the environment
	TaskModeDefense = "defense" // defenders' work on the ontology
)

// AllowLiveTargetsEnv opens the task modes that reach real targets. Unset, only
// sealed tasks can be created.
const AllowLiveTargetsEnv = "ARTEX_ALLOW_LIVE_TARGETS"

var (
	ErrLiveTargetsDisabled = errors.New("live-target tasks are disabled: this deployment only runs sealed mirror and defense tasks. An administrator can set " + AllowLiveTargetsEnv + "=1 for an authorized assessment")
	ErrTaskSealed          = errors.New("the task is sealed: its scope, egress and approvals cannot be opened")
)

// SealedTaskMode reports whether a task mode never touches a real target.
func SealedTaskMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case TaskModeMirror, TaskModeDefense:
		return true
	}
	return false
}

// LiveTargetsAllowed reports whether tasks against real targets may be created.
func LiveTargetsAllowed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AllowLiveTargetsEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// CheckLiveTargets returns ErrLiveTargetsDisabled for a mode that reaches real
// targets while they are not allowed.
func CheckLiveTargets(mode string) error {
	if SealedTaskMode(mode) || LiveTargetsAllowed() {
		return nil
	}
	return ErrLiveTargetsDisabled
}
