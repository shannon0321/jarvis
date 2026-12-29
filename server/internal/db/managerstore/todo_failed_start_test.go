package managerstore

import (
	"context"
	"testing"
	"time"
)

// A task whose agent never started is open with its start error, and waits on the owner. Ticking it
// done is the owner closing it (#3713): no longer failed, done at that moment by them. Done again on a to-do that was
// simply done leaves it as it was; reopening a failed start still clears the error.
func TestTodoOwnerClosesAFailedStart(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	for _, id := range []string{"todo_failed", "todo_done", "todo_retry"} {
		if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: "Deploy the panel", CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"todo_failed", "todo_retry"} {
		if _, err := d.FailTodo(ctx, id, "machine offline", base.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	done, notDone := true, false
	at := base.Add(time.Hour)
	row, err := d.EditTodo(ctx, "todo_failed", TodoEdit{Done: &done}, at)
	if err != nil || row.StartError != "" || row.DoneAt == nil || !row.DoneAt.Equal(at) || row.DoneBy != "" || row.DoneReason != "" {
		t.Fatalf("owner closing a failed start: %+v %v", row, err)
	}
	if got, err := d.GetTodo(ctx, "todo_failed"); err != nil || got.StartError != "" || !got.DoneAt.Equal(at) {
		t.Fatalf("stored: %+v %v", got, err)
	}

	first := base.Add(2 * time.Minute)
	if _, err := d.EditTodo(ctx, "todo_done", TodoEdit{Done: &done}, first); err != nil {
		t.Fatal(err)
	}
	row, err = d.EditTodo(ctx, "todo_done", TodoEdit{Done: &done}, at)
	if err != nil || row.DoneAt == nil || !row.DoneAt.Equal(first) {
		t.Fatalf("done twice moved done_at: %+v %v", row, err)
	}

	row, err = d.EditTodo(ctx, "todo_retry", TodoEdit{Done: &notDone}, at)
	if err != nil || row.StartError != "" || row.DoneAt != nil || row.ReopenedAt == nil {
		t.Fatalf("reopening a failed start: %+v %v", row, err)
	}
}

// An Agent put on a to-do whose start failed has started it, in the write that links it. One that is only in the to-do's
// workspace, or that did not come up itself, starts nothing, and a to-do that is closed is not reopened by a late link.
func TestAnAgentPutOnAFailedStartEndsItInTheSameWrite(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	base := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		id, source, startError string
		ends                   bool
	}{{id: "manual", source: "manual", ends: true}, {id: "leader", source: "leader", ends: true}, {id: "space", source: "space"}, {id: "broken", source: "manual", startError: "no terminal"}} {
		if err := d.CreateTodo(ctx, TodoRow{ID: tc.id, Title: "Deploy the panel", CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.FailTodo(ctx, tc.id, "machine offline", base.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		at := base.Add(time.Hour)
		if _, err := d.LinkTodoAgentWithSource(ctx, tc.id, "macbook", "agent-"+tc.id, "Agent", "/cwd", "claude", tc.startError, tc.source, "", at); err != nil {
			t.Fatal(err)
		}
		row, err := d.GetTodo(ctx, tc.id)
		if err != nil || (row.StartError == "") != tc.ends || (row.StartFailedAt == nil) != tc.ends || (row.ReopenedAt != nil && row.ReopenedAt.Equal(at)) != tc.ends {
			t.Fatalf("%s: %+v %v", tc.id, row, err)
		}
	}

	// closed with its error, as an older version left it
	if err := d.CreateTodo(ctx, TodoRow{ID: "closed", Title: "Deploy the panel", CreatedAt: base, UpdatedAt: base}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `UPDATE todos SET start_error = 'machine offline', done_at = $2 WHERE id = $1`, "closed", base.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LinkTodoAgentOfDoneTask(ctx, "closed", "macbook", "late", "Agent", "/cwd", "claude", "", "manual", "", base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if row, err := d.GetTodo(ctx, "closed"); err != nil || row.DoneAt == nil || row.ReopenedAt != nil || row.StartError == "" {
		t.Fatalf("a late link changed a closed to-do: %+v %v", row, err)
	}
}
