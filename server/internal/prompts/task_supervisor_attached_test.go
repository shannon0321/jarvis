package prompts

import (
	"strings"
	"testing"
)

// The note of a supervisor Agent lists what it supervises with its numbered criteria and where each stands, and stays
// short: every such Agent carries it as its first message.
func TestTaskSupervisorAttachedListsWhatItSupervises(t *testing.T) {
	t.Parallel()
	if note := RenderTaskSupervisorAttached(TaskSupervisorAttached{}); len(note) >= 260 {
		t.Fatalf("the note without a to-do is %d bytes", len(note))
	}
	got := RenderTaskSupervisorAttached(TaskSupervisorAttached{Todos: []SupervisedTodo{
		{ID: "todo_a", Title: "Fix login", Machine: "box", Criteria: []string{"PR merged", "tests pass"}, State: StandsDelivered, Since: "12-25 14:12"},
		{ID: "todo_b", Title: "Docs"},
	}})
	for _, want := range []string{`- todo_a "Fix login" on box: delivered 12-25 14:12, not verified yet`, "  1. PR merged", "  2. tests pass", `- todo_b "Docs": at work`} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"Docs" on`) || strings.Contains(got, "hand its parts to workers") {
		t.Errorf("wrong text:\n%s", got)
	}
}

// Whoever takes a to-do over reads in a few words where it stands, and everything that waits for them.
func TestWhereEachToDoStands(t *testing.T) {
	t.Parallel()
	for want, todo := range map[string]SupervisedTodo{
		`t "T": its Agent did not start`:                                                          {State: StandsNotStarted},
		`t "T": no Agent works on it yet`:                                                         {State: StandsPlanned},
		`t "T": delivered 14:12, not verified yet`:                                                {State: StandsDelivered, Since: "14:12"},
		`t "T": its Agent reported 14:12: which branch?`:                                          {State: StandsReported, Since: "14:12", On: "which branch?"},
		`t "T": its Agent stopped: quota used up`:                                                 {State: StandsStopped, On: "quota used up"},
		`t "T": sent back (round 2), not delivered again yet, next check 14:50`:                   {State: StandsRework, Round: 2, Check: "14:50"},
		`t "T": waits until 18:00 for the security scan`:                                          {State: StandsParked, Check: "18:00", On: "the security scan"},
		`t "T": verified 14:12, waits for Main to close it`:                                       {State: StandsVerified, Since: "14:12"},
		`t "T": at work, next check 14:50, 2 unanswered questions of its Agent`:                   {Check: "14:50", Asks: 2},
		`t "T": at work, 1 unanswered question of its Agent, its supervisor asked Main: ship it?`: {Asks: 1, Asked: "ship it?"},
	} {
		todo.ID, todo.Title = "t", "T"
		if got := render("shared/standing", todo); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}
