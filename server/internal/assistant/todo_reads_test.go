package assistant

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/todoread"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// todo_get leaves long notes out unless include_notes=true; once a reader has them, the line that stands for them says
// so, across a manager restart, until the reader's context is compacted.
func TestTodoGetOmitsNotesByDefaultAndRemembersReadsUntilCompaction(t *testing.T) {
	store := todoTestDB(t)
	s, _, todo := newSupervisedServiceOn(t, store)
	ctx := t.Context()
	notes := strings.Repeat("Persisted specification paragraph for the restart check. ", 40) + "NOTES_END"
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Notes: &notes}); err != nil {
		t.Fatal(err)
	}
	read := func(s *Service, args map[string]any) string {
		t.Helper()
		args["id"] = todo.ID
		text, err := s.toolTodoGet(ctx, "server", "conv2", mustJSON(args))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	omitted := "notes: (omitted, 2289 characters, spec_rev="
	if first := read(s, map[string]any{}); !strings.Contains(first, omitted) || strings.Contains(first, "Persisted specification") {
		t.Fatalf("a default first read did not leave the notes out:\n%s", first)
	}
	if full := read(s, map[string]any{"include_notes": true}); !strings.Contains(full, notes) {
		t.Fatalf("include_notes=true did not return the notes whole:\n%s", full)
	}
	if again := read(s, map[string]any{}); !strings.Contains(again, "notes: (unchanged since you read them, 2289 characters") || strings.Contains(again, "NOTES_END") {
		t.Fatalf("a repeated read did not say the reader has the notes:\n%s", again)
	}
	restarted, _ := newQuietServiceOn(t, store) // a manager re-exec remembers nothing in memory
	if after := read(restarted, map[string]any{"include_notes": false}); !strings.Contains(after, "notes: (unchanged since you read them") {
		t.Fatalf("a restart forgot the reader has the notes:\n%s", after)
	}
	marks, _ := restarted.store().(todoread.ReadStore)
	restarted.todoReads.Compacted(ctx, marks, restarted.canonical("server")+"\x00conv2")
	if compacted := read(restarted, map[string]any{}); !strings.Contains(compacted, omitted) || strings.Contains(compacted, "NOTES_END") {
		t.Fatalf("after compaction the notes were not simply left out:\n%s", compacted)
	}
}
