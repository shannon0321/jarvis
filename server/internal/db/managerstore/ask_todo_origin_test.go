package managerstore

import (
	"github.com/shannon0321/jarvis/server/internal/db"
	"testing"
	"time"
)

func TestTodoOriginsSurviveReopen(t *testing.T) {
	ctx := t.Context()
	path := freshDatabase(t)
	d, err := openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	for _, r := range []TodoRow{
		{ID: "todo_ask_0a1b2c", Title: "Merge the release PR now?", CreatedAt: now, UpdatedAt: now},
		{ID: "todo_0a1b2c3d", Title: "Fix the widget", Origin: "c1", CreatedAt: now, UpdatedAt: now},
		{ID: "todo_asked", Title: "Ask about the rollout", Origin: "c1", CreatedAt: now, UpdatedAt: now},
		{ID: "todo_ask_9f8e7d", Title: "Which branch?", CreatedAt: now, UpdatedAt: now},
	} {
		if err := d.CreateTodo(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	d, err = openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for id, want := range map[string]string{"todo_ask_0a1b2c": "", "todo_0a1b2c3d": "c1", "todo_asked": "c1", "todo_ask_9f8e7d": ""} {
		r, err := d.GetTodo(ctx, id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if r.Origin != want {
			t.Errorf("%s: origin %q, want %q", id, r.Origin, want)
		}
	}
}
