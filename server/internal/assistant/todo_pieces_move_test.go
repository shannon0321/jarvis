package assistant

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestTodoPiecesMoveKeepsCrossParentDependencies(t *testing.T) {
	todoStores(t, func(t *testing.T, e *todoEnv, _ *managerstore.Store) {
		s := e.s
		makeTask := func(title string) Todo {
			pieceTool(t, s, "conv1", "todo_create", map[string]any{"title": title})
			return mustTodo(t, s, title)
		}
		a, b := makeTask("Parent A"), makeTask("Parent B")
		x, y, z := makeTask("First"), makeTask("Second"), makeTask("Third")
		edit := func(id string, fields map[string]any) {
			fields["id"] = id
			pieceTool(t, s, "conv1", "todo_update", fields)
		}
		edit(x.ID, map[string]any{"part_of": a.ID, "after": []string{z.ID}})
		edit(y.ID, map[string]any{"part_of": a.ID, "after": []string{x.ID}})
		edit(x.ID, map[string]any{"part_of": b.ID})
		reloadTodos(t, s)
		if got := todoNow(s, x.ID); got.PartOf != b.ID || !slices.Equal(got.After, []string{z.ID}) {
			t.Fatalf("moved task: %+v", got)
		}
		if got := todoNow(s, y.ID); !slices.Equal(got.After, []string{x.ID}) {
			t.Fatalf("dependent task: %+v", got)
		}
		edit(y.ID, map[string]any{"after": []string{}})
		edit(x.ID, map[string]any{"after": []string{a.ID}})
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": z.ID, "part_of": a.ID, "after": []string{b.ID}}, "dependency cycle")
		pieceRefused(t, s, "conv1", "todo_update", map[string]any{"id": x.ID, "part_of": a.ID}, "dependency cycle")
	})
}
