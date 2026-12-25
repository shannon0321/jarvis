// Package effectgate keeps verification and irreversible effects in separate hands. It admits a planned task only in
// the split shape (a verify task, then an effect task after it once review accepted it) from the effects the task
// declares, says which actions a task's declaration allows,
// and decides at the command boundary whether a session may run an effect command. It reads only facts its caller
// supplies, keeps no state, and imports neither the assistant root nor a sibling domain.
package effectgate

import "slices"

// The actions an owner's standing authorization names and a task can perform.
const (
	Merge            = "merge"
	Push             = "push"
	DeployTest       = "deploy-test"
	DeployProduction = "deploy-production"
	Send             = "send"
	Delete           = "delete"
	Spend            = "spend"
	Read             = "read"
	Verify           = "verify"
	Edit             = "edit"
)

// IsEffect: action is one a task declares to take it (task_plan's and todo_update's effects): an action that reaches
// past the task's own checkout. Reading, verifying and editing are every task's own work.
func IsEffect(action string) bool {
	switch action {
	case Merge, Push, DeployTest, DeployProduction, Send, Delete, Spend:
		return true
	}
	return false
}

// TaskAllows: a task whose declared effects are effects may take action: one of them, or its own reading, verifying
// and editing. A read-only task takes none, and an effect it did not declare stays the owner's: a task planned before
// tasks declared effects, or never planned, declared none.
func TaskAllows(effects []string, readonly bool, action string) bool {
	if readonly {
		return false
	}
	if action == Read || action == Verify || action == Edit {
		return true
	}
	return IsEffect(action) && slices.Contains(effects, action)
}
