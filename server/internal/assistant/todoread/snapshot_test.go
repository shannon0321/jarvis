package todoread

import (
	"strings"
	"testing"
	"time"
)

func TestSnapshotRendersCompactOpenSubtasksOnlyWhenNotBrief(t *testing.T) {
	t.Parallel()
	snap := Snapshot{
		Overview: Overview{Line: `todo_parent "Swarm parent" [open]`},
		Zone:     "UTC",
		Layout:   "2006-01-02 15:04",
		Subtasks: []SubtaskReading{
			{ID: "todo_child1", Title: "Fix pagination bug", State: "parked", Sessions: []string{"box/sess-1"}},
			{ID: "todo_child2", Title: "Add roster view", State: "pending", Sessions: []string{"mac/sess-2"}},
			{ID: "todo_child3", Title: "Queued followup", State: "queued"},
		},
	}

	full := snap.Render(time.UTC)
	for _, want := range []string{
		"open_subtasks (3):",
		`- todo_child1 [parked] "Fix pagination bug" (box/sess-1)`,
		`- todo_child2 [pending] "Add roster view" (mac/sess-2)`,
		`- todo_child3 [queued] "Queued followup"`,
	} {
		if !strings.Contains(full, want) {
			t.Errorf("non-brief render missing %q:\n%s", want, full)
		}
	}

	snap.Brief = true
	if brief := snap.Render(time.UTC); strings.Contains(brief, "open_subtasks") || strings.Contains(brief, "todo_child1") {
		t.Fatalf("brief render unexpectedly included open_subtasks:\n%s", brief)
	}
}
