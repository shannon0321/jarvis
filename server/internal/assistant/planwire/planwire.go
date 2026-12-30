// Package planwire defines task_plan's arguments and validation errors.
package planwire

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Room is a batch destination, independent of the local task hierarchy.
type Room struct{ ID, TaskID string }

// Parent identifies a plan's parent. A legacy per-task ID names the parent
// itself, while a top-level reference can group follow-up work.
type Parent struct {
	Group  string
	Ref    string
	Legacy bool
}

// Task is one task of a task_plan call. A field it does not have is refused by name, never read.
type Task struct {
	ContextPolicy *proto.ContextPolicy            `json:"context_policy"`
	Resources     []assistantwire.ResourceRequest `json:"resources"`
	Title         string                          `json:"title"`
	PublicTitle   string                          `json:"public_title"` // what the others in a shared chat read of it
	Prompt        string                          `json:"prompt"`       // the whole assignment
	Machine       string                          `json:"machine"`
	MachinePolicy string                          `json:"machine_policy"`
	Cwd           string                          `json:"cwd"`
	CreateDir     bool                            `json:"create_dir"`
	Repo          string                          `json:"repo"`       // the repository it works on, for the owner's rules
	Supervisor    bool                            `json:"supervisor"` // true: a Supervisor Agent reviews it; else the planning conversation does
	DoneWhen      []string                        `json:"done_when"`  // checkable results
	Role          string                          `json:"role"`       // "worker" (the default) or a derived role of tool_policy
	Tier          string                          `json:"tier"`
	Model         string                          `json:"model"`
	Effort        string                          `json:"effort"`
	TodoID        string                          `json:"todo_id"` // the existing to-do this task is for
	Agent         string                          `json:"agent"`   // an optional session or single-worker to-do ID
	PartOf        string                          `json:"part_of"`
	Supersedes    string                          `json:"supersedes"` // the open to-do this task replaces
	After         []string                        `json:"after"`
	LegacyPhase   json.RawMessage                 `json:"phase"`   // Accepted from running sessions and ignored.
	LegacyEffects json.RawMessage                 `json:"effects"` // Accepted from running sessions and ignored.
	RelatedTo     []string                        `json:"related_to"`
	OnDone        string                          `json:"on_done"`
	Attachments   []int                           `json:"attachments"` // the owner's attachments of the turn, by number
	// Workers: the Agents that share this task's one to-do, each with its part; #1 runs as the task itself.
	Workers []Worker `json:"workers"`
}

// Worker is one Agent of a task that several Agents work on together: a role, the part of the work it does and the
// criteria of the task it answers for (by number or text). Machine, Cwd and Tier default to the task's.
type Worker struct {
	ContextPolicy *proto.ContextPolicy `json:"context_policy,omitempty"`
	Title         string               `json:"title"`
	Prompt        string               `json:"prompt"`
	Machine       string               `json:"machine,omitempty"`
	Cwd           string               `json:"cwd,omitempty"`
	CreateDir     bool                 `json:"create_dir,omitempty"`
	Tier          string               `json:"tier,omitempty"`
	DoneWhen      []string             `json:"done_when,omitempty"`
}

// Rejected formats validation problems from a rejected task_plan call.
func Rejected(problems []error) error {
	if len(problems) == 0 {
		return nil
	}
	return rejection{problems: problems}
}

type rejection struct{ problems []error }

func (r rejection) Error() string {
	var b strings.Builder
	b.WriteString("Task plan rejected (written=false). Nothing was written.")
	for _, problem := range r.problems {
		fmt.Fprintf(&b, "\n- %s", problem)
	}
	return b.String()
}

func (r rejection) Unwrap() []error { return r.problems }
