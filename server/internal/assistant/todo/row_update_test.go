package todo

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestAClosingRowReleasesItsWorkerAndEndsItsLedger(t *testing.T) {
	var book Book
	at := time.Unix(100, 0)
	key := [2]string{"box", "worker"}
	w := book.Edit()
	defer w.Close()
	w.Put("todo", &Todo{
		ID: "todo", Title: "open", Agents: []TodoAgent{{MachineID: key[0], SessionID: key[1]}},
		Supervision: &Supervision{State: ReviewPending, Round: 1, NextCheckAt: &at, PendingSince: &at},
	})
	w.ActivateAgent(key, "todo")
	change, ok := w.ApplyRow("todo", managerstore.TodoRow{ID: "todo", Title: "done", DoneAt: &at, UpdatedAt: at, DoneBy: managerstore.DoneByReview})
	if !ok || change.Before.DoneAt != nil || change.Before.Supervision.State != ReviewPending || change.Current.DoneAt == nil ||
		len(change.Released) != 1 || change.Released[0] != key || w.ActiveOwner(key) != "" {
		t.Fatalf("the closing row did not retire the worker: %+v", change)
	}
	if v := change.Current.Supervision; v.State != ReviewAccepted || v.NextCheckAt != nil || v.PendingSince != nil {
		t.Fatalf("the closed ledger keeps a position: %+v", v)
	}
	change, _ = w.ApplyRow("todo", managerstore.TodoRow{ID: "todo", Title: "open", UpdatedAt: at.Add(time.Minute)})
	if change.Reopened == nil || change.Current.Supervision.State != ReviewRework || w.ActiveOwner(key) != "todo" {
		t.Fatalf("the reopened to-do is not at work: %+v", change.Current.Supervision)
	}
	if _, ok := w.ApplyRow("gone", managerstore.TodoRow{ID: "gone"}); ok {
		t.Fatal("a row brought a deleted to-do back")
	}
}
