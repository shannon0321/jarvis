package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// A supervised task's ledger is written whole, read back, and goes with its todo.
func TestTodoSupervision(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "t1", Title: "部署", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
		t.Fatal(err)
	}
	r := TodoSupervisionRow{TodoID: "t1", Supervisor: "main", DoneWhen: []string{"PR 合并", "线上验证"}, ExpectMinutes: 30, UpdatedAt: now}
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.SupervisorSource = "explicit"
	r.State, r.Round, r.Reviews = "rework", 1, json.RawMessage(`[{"verdict":"rework"}]`)
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListTodoSupervision(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	got := list[0]
	if got.SupervisorSource != "explicit" || got.Supervisor != "main" || len(got.DoneWhen) != 2 || got.DoneWhen[1] != "线上验证" || got.ExpectMinutes != 30 ||
		got.State != "rework" || got.Round != 1 || !json.Valid(got.Reviews) || !got.UpdatedAt.Equal(now) {
		t.Fatalf("row = %+v (%s)", got, got.Reviews)
	}
	if got.AutoReview != nil {
		t.Fatalf("no review ran, auto_review = %s", got.AutoReview)
	}
	r.AutoReview = json.RawMessage(`{"id":"rv_1","state":"running","session_id":"s9"}`)
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, err = d.ListTodoSupervision(ctx); err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	var run struct{ ID, State, SessionID string }
	if err := json.Unmarshal(list[0].AutoReview, &run); err != nil || run.ID != "rv_1" || run.State != "running" {
		t.Fatalf("auto_review = %s (%v)", list[0].AutoReview, err)
	}
	r.AutoReview = nil // written without a run: NULL again
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, _ = d.ListTodoSupervision(ctx); len(list) != 1 || list[0].AutoReview != nil {
		t.Fatalf("after a write without a run: %+v", list)
	}
	// When its review began: kept while it waits, NULL again once it is over.
	began := now.Add(-20 * time.Minute)
	r.State, r.PendingSince = "pending_review", &began
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, _ = d.ListTodoSupervision(ctx); len(list) != 1 || list[0].PendingSince == nil || !list[0].PendingSince.Equal(began) {
		t.Fatalf("pending_since = %+v, want %v", list, began)
	}
	r.State, r.PendingSince = "rework", nil
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, _ = d.ListTodoSupervision(ctx); len(list) != 1 || list[0].PendingSince != nil {
		t.Fatalf("after the review: %+v", list)
	}
	if err := d.PutTodoSupervision(ctx, TodoSupervisionRow{TodoID: "nope", Supervisor: "main", UpdatedAt: now}); !errors.Is(err, ErrTodoNotFound) {
		t.Fatalf("missing todo: %v", err)
	}
	row, ok, err := d.CloseTodo(ctx, "t1", Close{By: DoneByReview, Reason: "验收通过"}, now)
	if err != nil || !ok || row.DoneBy != DoneByReview || row.DoneReason != "验收通过" || row.DoneAt == nil {
		t.Fatalf("CloseTodo = %+v, %v, %v", row, ok, err)
	}
	if _, ok, err := d.CloseTodo(ctx, "t1", Close{By: DoneByReview, Reason: "again"}, now); err != nil || ok {
		t.Fatalf("done twice: %v, %v", ok, err)
	}
	if _, _, err := d.CloseTodo(ctx, "nope", Close{By: DoneByReview, Reason: "x"}, now); !errors.Is(err, ErrTodoNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := d.DeleteTodo(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 0 {
		t.Fatalf("after delete: %+v, %v", list, err)
	}
}

func TestAReviewsCloseCancellation(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "cancelled", Title: "Cancelled task", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
		t.Fatal(err)
	}
	row, closed, err := d.CloseTodo(ctx, "cancelled", Close{By: DoneByCancelled, Reason: "No longer needed"}, now)
	if err != nil || !closed || row.DoneBy != DoneByCancelled || row.DoneReason != "No longer needed" || row.DoneAt == nil || !row.DoneAt.Equal(now) {
		t.Fatalf("cancel: row=%+v closed=%v err=%v", row, closed, err)
	}
	// A late accepted review cannot replace a cancellation without an explicit reopen.
	if _, closed, err := d.CloseTodo(ctx, "cancelled", Close{By: DoneByReview, Reason: "Accepted later"}, now.Add(time.Minute)); err != nil || closed {
		t.Fatalf("review after cancellation: closed=%v err=%v", closed, err)
	}
	stored, err := d.GetTodo(ctx, "cancelled")
	if err != nil || stored.DoneBy != DoneByCancelled || stored.DoneReason != "No longer needed" || stored.DoneAt == nil || !stored.DoneAt.Equal(now) {
		t.Fatalf("persisted cancellation: row=%+v err=%v", stored, err)
	}
	done := false
	reopenedAt := now.Add(2 * time.Minute)
	if _, err := d.EditTodo(ctx, "cancelled", TodoEdit{Done: &done}, reopenedAt); err != nil {
		t.Fatal(err)
	}
	stored, err = d.GetTodo(ctx, "cancelled")
	if err != nil || stored.DoneAt != nil || stored.DoneBy != "" || stored.DoneReason != "" || stored.ReopenedAt == nil || !stored.ReopenedAt.Equal(reopenedAt) {
		t.Fatalf("persisted reopen: row=%+v err=%v", stored, err)
	}
	if row, closed, err := d.CloseTodo(ctx, "cancelled", Close{By: DoneByReview, Reason: "Accepted after more work"}, reopenedAt.Add(time.Minute)); err != nil || !closed || row.DoneBy != DoneByReview {
		t.Fatalf("accept reopened task: row=%+v closed=%v err=%v", row, closed, err)
	}
	if _, _, err := d.CloseTodo(ctx, "missing", Close{By: DoneByCancelled, Reason: "No longer needed"}, now); !errors.Is(err, ErrTodoNotFound) {
		t.Fatalf("cancel missing task: %v", err)
	}
}

func TestAReviewsCloseClosesAFailedStart(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, tc := range []struct {
		name     string
		id       string
		accepted bool
		doneBy   string
	}{
		{name: "cancelled", id: "failed_cancelled", accepted: false, doneBy: DoneByCancelled},
		{name: "accepted", id: "failed_accepted", accepted: true, doneBy: DoneByReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := d.CreateTodo(ctx, TodoRow{ID: tc.id, Title: "Supervised task", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
				t.Fatal(err)
			}
			failed, err := d.FailTodo(ctx, tc.id, "synthetic start failure", now)
			if err != nil || failed.StartError == "" || failed.StartFailedAt == nil || failed.DoneAt != nil || failed.DoneBy != "" {
				t.Fatalf("FailTodo = %+v, %v", failed, err)
			}
			// Without a review the genuine failed start stays visible as one.
			stored, err := d.GetTodo(ctx, tc.id)
			if err != nil || stored.StartError != "synthetic start failure" || stored.DoneBy != "" {
				t.Fatalf("unreviewed failed start = %+v, %v", stored, err)
			}
			closedAt := now.Add(time.Minute)
			row, closed, err := d.CloseTodo(ctx, tc.id, Close{By: tc.doneBy, Reason: "reviewed after the start failed"}, closedAt)
			if err != nil || !closed || row == nil {
				t.Fatalf("CloseTodo = %+v, closed=%v, err=%v", row, closed, err)
			}
			if row.StartError != "" || row.DoneBy != tc.doneBy || row.DoneAt == nil || !row.DoneAt.Equal(closedAt) {
				t.Fatalf("closed failed start = %+v", row)
			}
			stored, err = d.GetTodo(ctx, tc.id)
			if err != nil || stored.StartError != row.StartError || stored.DoneBy != row.DoneBy || stored.DoneAt == nil || !stored.DoneAt.Equal(*row.DoneAt) {
				t.Fatalf("stored failed start = %+v, returned = %+v, err=%v", stored, row, err)
			}
		})
	}
}

func TestAReviewsCloseDoesNotReplaceAnOrdinaryClose(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "ordinary_close", Title: "Ordinary task", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
		t.Fatal(err)
	}
	row, closed, err := d.CloseTodo(ctx, "ordinary_close", Close{By: DoneByReview, Reason: "accepted first"}, now)
	if err != nil || !closed || row.StartError != "" {
		t.Fatalf("first close = %+v, closed=%v, err=%v", row, closed, err)
	}
	for _, by := range []string{DoneByCancelled, DoneByReview} {
		if _, closed, err := d.CloseTodo(ctx, "ordinary_close", Close{By: by, Reason: "late review"}, now.Add(time.Minute)); err != nil || closed {
			t.Fatalf("late review %s: closed=%v, err=%v", by, closed, err)
		}
	}
	stored, err := d.GetTodo(ctx, "ordinary_close")
	if err != nil || stored.DoneBy != DoneByReview || stored.DoneReason != "accepted first" || stored.DoneAt == nil || !stored.DoneAt.Equal(now) {
		t.Fatalf("late reviews replaced the first close: %+v, %v", stored, err)
	}
}

// The conversation above a supervisor Agent is kept with the ledger; a ledger written without one reads back empty.
func TestTodoSupervisionKeepsTheConversationAbove(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "t1", Title: "部署", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
		t.Fatal(err)
	}
	r := TodoSupervisionRow{TodoID: "t1", Supervisor: "main", UpdatedAt: now}
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 1 || list[0].Above != "" {
		t.Fatalf("a ledger with no supervisor Agent: %+v, %v", list, err)
	}
	r.Supervisor, r.SupervisorSource, r.Above = "box/s2", "auto", "main"
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 1 || list[0].Above != "main" || list[0].Supervisor != "box/s2" {
		t.Fatalf("round trip: %+v, %v", list, err)
	}
}

// The typed checks of a ledger are kept with it; a ledger written without any reads back with none.
func TestTodoSupervisionKeepsItsTypedChecks(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "t1", Title: "deploy", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
		t.Fatal(err)
	}
	r := TodoSupervisionRow{TodoID: "t1", Supervisor: "main", DoneWhen: []string{"merged"}, UpdatedAt: now}
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 1 || len(list[0].Checks) != 0 {
		t.Fatalf("no checks: %+v, %v", list, err)
	}
	r.Checks = json.RawMessage(`[{"criterion":"merged","kind":"pr_merged"}]`)
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 1 || !jsonEqual(t, string(list[0].Checks), string(r.Checks)) {
		t.Fatalf("round trip: %+v, %v", list, err)
	}
}

// The revision of a ledger's scope and what each reviewer was shown of it are kept with it; a ledger written without
// them reads back with none.
func TestTodoSupervisionKeepsItsSpecWatermark(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "t1", Title: "deploy", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
		t.Fatal(err)
	}
	r := TodoSupervisionRow{TodoID: "t1", Supervisor: "main", DoneWhen: []string{"merged"}, UpdatedAt: now}
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 1 || list[0].Revision != 0 || list[0].SeenSpecRev != 0 {
		t.Fatalf("none: %+v, %v", list, err)
	}
	r.Revision, r.SpecRev, r.SeenSpecRev, r.SpecUpdatedAt = 3, 3, 2, &now
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 1 || list[0].Revision != 3 || list[0].SeenSpecRev != 2 {
		t.Fatalf("round trip: %+v, %v", list, err)
	}
	next := now.Add(time.Minute)
	title, notes := "Revised goal", "Updated constraint"
	for _, edit := range []TodoEdit{{Title: &title, Notes: &notes}, {Title: &title, Notes: &notes}} {
		if _, err := d.EditTodo(ctx, r.TodoID, edit, next); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := d.ListTodoSupervision(ctx); err != nil || len(list) != 1 ||
		list[0].SpecRev != 4 || list[0].SeenSpecRev != 2 || list[0].SpecUpdatedAt == nil || !list[0].SpecUpdatedAt.Equal(next) {
		t.Fatalf("metadata revision: %+v, %v", list, err)
	}
}

func TestTodoSupervisionAutoSupervisorRoundTrip(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := d.CreateTodo(ctx, TodoRow{ID: "t1", Title: "check status", CreatedAt: now, UpdatedAt: now, Origin: "main"}); err != nil {
		t.Fatal(err)
	}
	r := TodoSupervisionRow{TodoID: "t1", Supervisor: "main", DoneWhen: []string{"status reported"}, UpdatedAt: now}
	if err := d.PutTodoSupervision(ctx, r); err != nil {
		t.Fatal(err)
	}
	list, err := d.ListTodoSupervision(ctx)
	if err != nil || len(list) != 1 || list[0].AutoSupervisor {
		t.Fatalf("default auto_supervisor = %+v, %v", list, err)
	}
	for _, want := range []bool{true, false} {
		r.AutoSupervisor = want
		if err := d.PutTodoSupervision(ctx, r); err != nil {
			t.Fatal(err)
		}
		list, err = d.ListTodoSupervision(ctx)
		if err != nil || len(list) != 1 || list[0].AutoSupervisor != want {
			t.Fatalf("want auto_supervisor=%v, got %+v, %v", want, list, err)
		}
	}
	// A row from when a global setting decided has none.
	if _, err := d.Exec(ctx, `UPDATE todo_supervision SET auto_supervisor = NULL WHERE todo_id = $1`, "t1"); err != nil {
		t.Fatal(err)
	}
	if list, err = d.ListTodoSupervision(ctx); err != nil || len(list) != 1 || list[0].AutoSupervisor {
		t.Fatalf("unset auto_supervisor = %+v, %v", list, err)
	}
}
