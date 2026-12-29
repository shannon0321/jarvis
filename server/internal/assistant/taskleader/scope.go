package taskleader

import (
	"errors"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type ScopeInput struct {
	Root, RootParent, PartOf, Group string
	Tree                            Subtree
	Open, Reusable                  func(string) bool
	Tasks                           []ScopeTask
}

type ScopeTask struct {
	ReuseTodo, Role, Supersedes string
	After, RelatedTo            []string
	Attachments                 []int
	AutoSupervisor              bool
}

// ScopeCheck resolves the exact parent and refuses work outside a supervisor's authority.
func ScopeCheck(in ScopeInput) (string, error) {
	parent := strings.TrimSpace(in.PartOf)
	if parent == "" {
		parent = in.Root
	}
	refuse := func(err error) (string, error) {
		return "", proto.RefuseWork(proto.WorkErrorInvalidArguments, err)
	}
	if !strings.HasPrefix(parent, "todo_") || !in.Tree[parent] {
		return refuse(fmt.Errorf("part_of %q must be a todo_ ID in your supervised tree; omit it to use %s", parent, in.Root))
	}
	if !in.Open(parent) {
		return "", proto.RefuseWork(proto.WorkErrorTodoClosed, fmt.Errorf("part_of %s is closed; use an open to-do in your supervised tree", parent))
	}
	if in.Group != "" && (in.RootParent != "" || parent != in.Root) {
		return refuse(errors.New("group requires your supervised root as part_of; omit group to plan directly under an open parent"))
	}
	for i, task := range in.Tasks {
		if id := strings.TrimSpace(task.ReuseTodo); id != "" && (id == in.Root || !in.Tree[id] || !in.Reusable(id)) {
			return refuse(fmt.Errorf("task %d: todo_id %q must be a reusable subtask in your supervised tree", i+1, id))
		}
		for _, id := range task.After {
			if id = strings.TrimSpace(id); !strings.HasPrefix(id, "#") && !in.Tree[id] {
				return refuse(fmt.Errorf("task %d: after %q is outside your supervised tree", i+1, id))
			}
		}
		switch {
		case task.Supersedes != "" && (task.Supersedes == in.Root || !in.Tree[task.Supersedes] || !in.Open(task.Supersedes) || !in.Reusable(task.Supersedes)):
			return refuse(fmt.Errorf("task %d: supersedes must be an open piece in your supervised tree", i+1))
		case task.RelatedTo != nil, task.Attachments != nil:
			return refuse(fmt.Errorf("task %d: related_to and attachments require Main", i+1))
		case task.AutoSupervisor, task.Role == "leader":
			return refuse(fmt.Errorf("task %d: supervisors can dispatch workers only; omit supervisor or role: leader", i+1))

		}
	}
	return parent, nil
}
