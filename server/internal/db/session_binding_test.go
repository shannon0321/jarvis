package db

import (
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestPreparedTaskBindingRetainsOneIntentAndRejectsAnOldEpoch(t *testing.T) {
	db, ctx := open(t), t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	id := "prepare-root"
	if err := db.CreateTodo(ctx, TodoRow{ID: id, Title: "Inspect", Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	ledger := TodoSupervisionRow{TodoID: id, Supervisor: "main", Revision: 4, UpdatedAt: now}
	if err := db.PutTodoSupervision(ctx, ledger); err != nil {
		t.Fatal(err)
	}
	binding := assistantwire.SessionBinding{LaunchID: "launch", LogicalID: "logical", TodoID: id,
		Role: "supervisor", Machine: "local", PreparedAt: now, State: assistantwire.SessionPrepared, Epoch: 3,
		Intent: assistantwire.FirstIntent{ID: "first", Text: "Inspect the result"},
		Spec:   assistantwire.ModelSpec{Driver: "agy", ModelID: "gemini-4-neon-xhigh", Effort: "xhigh", Revision: 1}}
	if err := db.PrepareTaskSession(ctx, binding); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("stale preparation error = %v", err)
	}
	binding.Epoch = ledger.Revision
	for i := 0; i < 2; i++ {
		if err := db.PrepareTaskSession(ctx, binding); err != nil {
			t.Fatalf("idempotent preparation: %v", err)
		}
	}
	conflicting := binding
	conflicting.Intent.Text = "A different first instruction"
	if err := db.PrepareTaskSession(ctx, conflicting); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("the same launch reused a different intent: %v", err)
	}
	pending, err := db.PendingTaskSessions(ctx, 10)
	if err != nil || len(pending) != 1 || pending[0].Intent.Text != binding.Intent.Text || pending[0].Spec.Effort != "xhigh" {
		t.Fatalf("prepared binding readback: %+v, %v", pending, err)
	}
	binding.NativeID, binding.State, binding.Reachable = "native", assistantwire.SessionReady, "mcp"
	if err := db.UpdateTaskSession(ctx, binding, assistantwire.SessionPrepared); err != nil {
		t.Fatal(err)
	}
	ledger.Revision++
	if err := db.PutTodoSupervision(ctx, ledger); err != nil {
		t.Fatal(err)
	}
	binding.State = assistantwire.SessionAccepted
	if err := db.UpdateTaskSession(ctx, binding, assistantwire.SessionReady); !errors.Is(err, ErrBindingChanged) {
		t.Fatalf("a superseded Ready could commit a delivery: %v", err)
	}
	binding.State = assistantwire.SessionClosed
	if err := db.UpdateTaskSession(ctx, binding, assistantwire.SessionReady); err != nil {
		t.Fatal(err)
	}
}

func TestPendingTaskBindingRetainsLegacyAttachmentText(t *testing.T) {
	d, ctx := open(t), t.Context()
	now := time.Now().UTC()
	const id, launch = "old-task", "old-launch"
	if err := d.CreateTodo(ctx, TodoRow{ID: id, Title: "Inspect", Origin: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// The removed instruction channel must not drop the user's stored attachments.
	_, err := d.pool.Exec(ctx, `INSERT INTO supervision_session_bindings (launch_id, todo_id, binding)
		VALUES ($1, $2, $3)`, launch, id, string(`{"launch_id":"old-launch","todo_id":"old-task","state":"prepared","intent":{"id":"first-input-old-launch","text":"Inspect the build","policy":"Old report form","attachments":"Attached: build log"}}`))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.PendingTaskSessions(ctx, 10)
	if err != nil || len(rows) != 1 || rows[0].LaunchID != launch ||
		rows[0].Intent.ID != "first-input-"+launch || rows[0].Intent.Text != "Inspect the build\n\nAttached: build log" {
		t.Fatalf("legacy first intent: %+v, %v", rows, err)
	}
}
