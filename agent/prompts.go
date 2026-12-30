package agent

import "github.com/Autumn-27/artex/db"

// PlannerPrompt is the inner planner system prompt, including the live goal
// and the same platform rules the LLM planner receives.
func PlannerPrompt(goal, dataDir, workDir string) string {
	return plannerSystem(goal, dataDir, workDir)
}

// WorkerPrompt is the inner worker system prompt for one claimed intent run.
func WorkerPrompt(proxyAddr, caCert, dataDir, runDir string) string {
	return workerSystem(proxyAddr, caCert, dataDir, runDir)
}

// ConstraintPrompt renders this task's operation constraints for injection
// into an outside planner or worker prompt. Empty when none are stored.
func ConstraintPrompt(ts *db.ExplorationStore) string {
	return constraintBlock(ts)
}

// IntentTaskPrompt is the claimed-intent mandate appended to a worker prompt.
func IntentTaskPrompt(intent *db.Node) string {
	if intent == nil {
		return ""
	}
	return renderIntentTask(intent)
}
