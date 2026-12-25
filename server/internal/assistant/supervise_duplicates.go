package assistant

import (
	"context"
	"maps"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistant/signalrule"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- duplicates ----

// planDuplicates is what the task_plan tool adds to its answer about the plan's tasks that look like work already
// going on (signalrule.DuplicateHints); "" when none does. A hint, not a refusal: the plan goes on as ever.
func (s *Service) planDuplicates(ctx context.Context, tasks []PlanTask, parentFirst ...string) string {
	var open []signalrule.OpenTodo
	if s.ensureTodosLoaded(ctx) == nil {
		links := make([]signalrule.PlanLinks, len(tasks))
		for i, t := range tasks {
			links[i] = signalrule.PlanLinks{Reuse: t.ReuseTodo, Reserved: t.ReservedTodoID, PartOf: t.PartOf, After: t.After, Related: t.RelatedTo}
		}
		own := signalrule.LinkedTodos(links) // what a task runs on, belongs to, waits for or relates to, nor its Agents, is no copy
		for _, id := range parentFirst {
			if id != "" {
				own[id] = true
			}
		}
		todoRead := s.todos.Read()
		for _, t := range todoRead.Entries() {
			if t.DoneAt == nil || own[t.ID] {
				o := signalrule.OpenTodo{ID: t.ID, Title: t.Title, Notes: t.Notes, PRURL: t.PRURL, Linked: own[t.ID]}
				for _, a := range t.Agents {
					if a.ReleasedAt == nil && a.DismissedAt == nil {
						o.Dirs = append(o.Dirs, signalrule.AgentDir{Machine: a.MachineID, Session: a.SessionID, Cwd: a.Cwd})
					}
				}
				open = append(open, o)
			}
		}
		todoRead.Close()
	}
	var sessions []proto.Session
	for _, d := range s.devices(ctx) {
		if !d.Reachable {
			continue
		}
		list, err := s.sessions(ctx, d.ID)
		if err != nil {
			continue
		}
		for _, c := range list {
			if c.HiddenByDirectory() {
				continue
			}
			if c.MachineID == "" {
				c.MachineID = d.ID
			}
			sessions = append(sessions, c)
		}
	}
	var found []prompts.PlanDuplicate
	for _, t := range tasks {
		if hints := signalrule.DuplicateHints(signalrule.PlannedTask{Title: t.Title, Prompt: t.Prompt, Machine: t.Machine, Cwd: t.Cwd}, open, sessions); len(hints) > 0 {
			found = append(found, prompts.PlanDuplicate{Title: t.Title, Hints: hints})
		}
	}
	if len(found) == 0 {
		return ""
	}
	return "\n\n" + prompts.RenderPlanDuplicates(found)
}

// ---- possible parents ----

// planParents is what the task_plan tool adds to its answer about the plan's new to-dos that stand alone while an open
// parent of the same conversation has an open subtask planned in their repository; "" when there is none. A hint, as
// planDuplicates is: only the planner knows whether the work serves that parent's goal. A folder outside a repository is
// no sign of it: all kinds of work start in one workspace root.
func (s *Service) planParents(ctx context.Context, self string, tasks []PlanTask) string {
	alone := slices.DeleteFunc(slices.Clone(tasks), func(t PlanTask) bool {
		todo, ok := s.todoNow(t.TodoID)
		return !ok || todo.PartOf != "" || t.ReuseTodo != "" || t.Repo == ""
	})
	if len(alone) == 0 {
		return ""
	}
	parents, parentOf, plans := map[string]prompts.PlanParent{}, map[string]string{}, map[string]bool{}
	todoRead := s.todos.Read()
	for id, t := range todoRead.Entries() {
		if parent := todoRead.Item(t.PartOf); t.DoneAt == nil && parent != nil && parent.DoneAt == nil && parent.Origin == self {
			parents[parent.ID] = prompts.PlanParent{ID: parent.ID, Title: parent.Title, Open: parents[parent.ID].Open + 1}
			parentOf[id], plans[t.PlanID] = parent.ID, true
		}
	}
	todoRead.Close()
	type place struct{ parent, machine, repo string }
	planned := map[place]bool{}
	for id := range plans {
		if p, err := s.loadPlan(ctx, id); err == nil {
			for _, t := range p.Tasks {
				planned[place{parentOf[t.TodoID], t.Machine, t.Repo}] = true
			}
		}
	}
	var found []prompts.PlanParent
	for _, t := range alone {
		for _, id := range slices.Sorted(maps.Keys(parents)) {
			if planned[place{id, t.Machine, t.Repo}] {
				p := parents[id]
				p.Task = t.TodoID
				found = append(found, p)
			}
		}
	}
	if len(found) == 0 {
		return ""
	}
	return "\n\n" + prompts.RenderPlanParents(found)
}
