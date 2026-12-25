package signalrule

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// PlannedTask is a task about to be planned, as duplicate hints compare it.
type PlannedTask struct {
	Title, Prompt, Machine, Cwd string
}

// OpenTodo is a to-do as duplicate hints compare it: its text and its active Agents. Linked: a planned task names it
// (LinkedTodos), so neither it nor its Agents are a copy of that task.
type OpenTodo struct {
	ID, Title, Notes, PRURL string
	Dirs                    []AgentDir
	Linked                  bool
}

// AgentDir is an active Agent of a to-do: its machine and session, and the folder it works in.
type AgentDir struct {
	Machine, Session, Cwd string
}

// PlanLinks are the to-do references of one planned task: the one it runs on, the request it is part of, what it
// comes after and what it relates to. Slot references (#n) name the batch's own tasks.
type PlanLinks struct {
	Reuse, Reserved, PartOf string
	After, Related          []string
}

// LinkedTodos are the to-dos a plan's tasks name as their own, their request, their prerequisites or their relations:
// none of them is a copy of the task that names it. A slot reference (#n) counts as the to-do that slot runs on.
func LinkedTodos(tasks []PlanLinks) map[string]bool {
	own := map[string]bool{}
	slot := func(ref string) string {
		if n, err := strconv.Atoi(strings.TrimPrefix(ref, "#")); strings.HasPrefix(ref, "#") && err == nil && n >= 1 && n <= len(tasks) {
			return cmp.Or(tasks[n-1].Reuse, tasks[n-1].Reserved)
		}
		return ref
	}
	for _, t := range tasks {
		for _, ref := range append(append([]string{t.Reuse, t.Reserved, t.PartOf}, t.After...), t.Related...) {
			if id := slot(strings.TrimSpace(ref)); id != "" {
				own[id] = true
			}
		}
	}
	return own
}

// DuplicateHints are the tasks going on and the agents at work that look like the same work as task t: a shared
// issue / PR number, or the same machine and directory with a similar title, or a very similar title anywhere. A
// linked to-do and the Agents at work on it are left out. The task_plan answer words them (prompts.RenderPlanDuplicates).
func DuplicateHints(t PlannedTask, todos []OpenTodo, sessions []proto.Session) []prompts.PlanDuplicateHint {
	refs := IssueRefs(t.Title + " " + t.Prompt)
	var out []prompts.PlanDuplicateHint
	seen := map[string]bool{}
	for _, o := range todos {
		for _, d := range o.Dirs {
			if o.Linked && d.Session != "" {
				seen["agent:"+d.Machine+"/"+d.Session] = true // its prerequisite's own Agent: no hint
			}
		}
	}
	add := func(key string, h prompts.PlanDuplicateHint) {
		if !seen[key] && len(out) < 4 {
			seen[key] = true
			out = append(out, h)
		}
	}
	for _, o := range todos {
		if o.Linked {
			continue
		}
		sameDir := false
		for _, d := range o.Dirs {
			if d.Machine == t.Machine && DirsOverlap(d.Cwd, t.Cwd) {
				sameDir = true
			}
		}
		if shared := SharedRef(refs, IssueRefs(o.Title+" "+o.Notes+" "+o.PRURL)); shared != "" {
			add("todo:"+o.ID, prompts.PlanDuplicateHint{Todo: o.ID, Title: o.Title, Shared: shared})
		} else if sim := TitleSimilarity(t.Title, o.Title); sim >= 0.7 || sameDir && sim >= 0.4 {
			add("todo:"+o.ID, prompts.PlanDuplicateHint{Todo: o.ID, Title: o.Title, SameDir: sameDir})
		}
	}
	for _, c := range sessions {
		if c.Assistant || c.State != proto.StateWorking && c.State != proto.StateNeedsYou {
			continue
		}
		agent := prompts.PlanDuplicateHint{Machine: c.MachineID, Session: c.SessionID,
			Title: textfmt.Clip(textfmt.OneLine(cmp.Or(c.Title, c.LastText)), 40)}
		sameDir := c.MachineID == t.Machine && DirsOverlap(c.Cwd, t.Cwd)
		if shared := SharedRef(refs, IssueRefs(c.Title+" "+c.LastText)); shared != "" {
			agent.Shared = shared
			add("agent:"+c.MachineID+"/"+c.SessionID, agent)
		} else if sim := TitleSimilarity(t.Title, c.Title); sim >= 0.7 || sameDir && sim >= 0.4 {
			add("agent:"+c.MachineID+"/"+c.SessionID, agent)
		}
	}
	return out
}
