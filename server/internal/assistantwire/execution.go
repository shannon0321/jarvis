package assistantwire

import "time"

const ExecutionResume = "/api/v1/todos/{id}/execution/resume"

func init() {
	Routes = append(Routes, "POST "+ExecutionResume)
}

// ExecutionPause identifies a session and the exact generation awaiting an owner decision.
type ExecutionPause struct {
	Machine string    `json:"machine_id"`
	Session string    `json:"session_id"`
	At      time.Time `json:"at"`
	Count   int       `json:"count"`
	Limit   int       `json:"limit"`
}

type ResumeExecution struct {
	Machine string    `json:"machine_id"`
	Session string    `json:"session_id"`
	At      time.Time `json:"at"`
	Raise   bool      `json:"raise,omitempty"`
}
