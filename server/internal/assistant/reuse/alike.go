package reuse

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// OpenTodo is an open to-do as a planned task is compared with it: its text and the Agents on it. Linked: a planned task
// names it (LinkedTodos), so neither it nor its Agents are a copy of that task.
type OpenTodo struct {
	ID, Title, Text string
	Agents          [][2]string // computer and session
	Linked          bool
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

// Alike are the open to-dos and the Agents at work that look like the same work as task t: they name the same issue or pull
// request, or their titles are nearly the same. A linked to-do and the Agents on it are left out, and so is an Agent whose
// own to-do is listed.
func Alike(t Task, todos []OpenTodo, sessions []proto.Session) []prompts.PlanDuplicateHint {
	refs := IssueRefs(t.words())
	var out []prompts.PlanDuplicateHint
	told := map[[2]string]bool{}
	for _, o := range todos {
		h := prompts.PlanDuplicateHint{Todo: o.ID, Title: o.Title, Shared: SharedRef(refs, IssueRefs(o.Title+" "+o.Text))}
		found := !o.Linked && (h.Shared != "" || TitleSimilarity(t.Title, o.Title) >= alikeTitle)
		if found {
			out = append(out, h)
		}
		for _, agent := range o.Agents {
			told[agent] = told[agent] || o.Linked || found
		}
	}
	for _, c := range sessions {
		if c.Assistant || c.State != proto.StateWorking && c.State != proto.StateNeedsYou || told[[2]string{c.MachineID, c.SessionID}] {
			continue
		}
		h := prompts.PlanDuplicateHint{Machine: c.MachineID, Session: c.SessionID, Title: textfmt.Clip(textfmt.OneLine(cmp.Or(c.Title, c.LastText)), 40),
			Shared: SharedRef(refs, IssueRefs(c.Title+" "+c.LastText))}
		if h.Shared != "" || TitleSimilarity(t.Title, c.Title) >= alikeTitle {
			out = append(out, h)
		}
	}
	return out
}
