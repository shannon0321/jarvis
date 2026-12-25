package todo

import (
	"time"

	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

type TodoAgent struct {
	MachineID   string     `json:"machine_id"`
	SessionID   string     `json:"session_id"`
	LinkedAt    time.Time  `json:"linked_at"`
	ReleasedAt  *time.Time `json:"released_at,omitempty"`
	Title       string     `json:"title"`
	Cwd         string     `json:"cwd"`
	Agent       string     `json:"agent"`
	StartError  string     `json:"start_error,omitempty"`
	Source      string     `json:"source"`
	Via         string     `json:"via,omitempty"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
	// Assignment: what this Agent answers for when several work on the to-do; nil: the whole (membership).
	Assignment *todorecord.Assignment `json:"assignment,omitempty"`
}

// Active reports whether the membership is still in effect.
func (a TodoAgent) Active() bool { return a.ReleasedAt == nil && a.DismissedAt == nil }

// Starts reports whether linking the Agent starts the to-do: it came up, and somebody put it on the to-do. One that is only
// in the to-do's workspace starts nothing.
func (a TodoAgent) Starts() bool { return a.StartError == "" && a.Source != "space" }
