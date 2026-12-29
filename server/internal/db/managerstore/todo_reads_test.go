package managerstore

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/db"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestTodoReadsSurviveReopenAndCompactionAndExpire(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := dbtest.Path(t)
	store, err := openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	if err := store.PutTodoRead(ctx, "box/conv1", "todo_a", TodoRead{SpecRev: 3, NotesHash: "h1", ReadAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutTodoRead(ctx, "box/conv2", "todo_a", TodoRead{SpecRev: 1, NotesHash: "h0", ReadAt: at.Add(-31 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	store.Close()

	store, err = openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	got, ok, err := store.TodoRead(ctx, "box/conv1", "todo_a")
	if err != nil || !ok || got.SpecRev != 3 || got.NotesHash != "h1" || got.Compacted || !got.ReadAt.Equal(at) {
		t.Fatalf("read mark after reopen = %+v %v %v", got, ok, err)
	}
	if err := store.CompactTodoReads(ctx, "box/conv1"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := store.TodoRead(ctx, "box/conv1", "todo_a"); !got.Compacted || got.NotesHash != "h1" {
		t.Fatalf("compaction dropped the mark or did not flag it: %+v", got)
	}
	if err := store.PutTodoRead(ctx, "box/conv1", "todo_a", TodoRead{SpecRev: 4, NotesHash: "h2", ReadAt: at.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := store.TodoRead(ctx, "box/conv1", "todo_a"); got.Compacted || got.SpecRev != 4 {
		t.Fatalf("a new read did not replace the mark: %+v", got)
	}
	if _, ok, err := store.TodoRead(ctx, "box/conv2", "todo_a"); ok || err != nil {
		t.Fatalf("a mark older than its keep window stayed: %v %v", ok, err)
	}
}
