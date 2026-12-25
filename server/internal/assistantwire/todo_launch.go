package assistantwire

// TodoLaunchProjection is the read-only start state of a to-do with prerequisites.
type TodoLaunchProjection struct {
	PrerequisiteBlockers []string        `json:"prerequisite_blockers,omitzero"`
	LaunchState          TodoLaunchState `json:"launch_state,omitempty"`
}

type TodoLaunchState string

const (
	TodoLaunchWaiting     TodoLaunchState = "waiting_prerequisites"
	TodoLaunchQueued      TodoLaunchState = "queued"
	TodoLaunchStarting    TodoLaunchState = "starting"
	TodoLaunchUnconfirmed TodoLaunchState = "unconfirmed"
)
