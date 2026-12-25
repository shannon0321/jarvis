package prompts

import (
	"strings"
	"testing"
)

// The note of a supervisor Agent the hub attached lists what it supervises with its numbered criteria, and stays short:
// every such Agent carries it as its first message.
func TestTaskSupervisorAttachedListsWhatItSupervises(t *testing.T) {
	t.Parallel()
	if note := RenderTaskSupervisorAttached(TaskSupervisorAttached{}); len(note) >= 100 {
		t.Fatalf("the note without a to-do is %d bytes", len(note))
	}
	got := RenderTaskSupervisorAttached(TaskSupervisorAttached{Todos: []SupervisedTodo{
		{ID: "todo_a", Title: "Fix login", Machine: "box", Criteria: []string{"PR merged", "tests pass"}},
		{ID: "todo_b", Title: "Docs"},
	}})
	for _, want := range []string{`- todo_a "Fix login" on box`, "  1. PR merged", "  2. tests pass", `- todo_b "Docs"`} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"Docs" on`) || strings.Contains(got, "hand its parts to workers") {
		t.Errorf("wrong text:\n%s", got)
	}
}
