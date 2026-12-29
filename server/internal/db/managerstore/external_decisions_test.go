package managerstore

import (
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestExternalDecisionsAreKeptPerSourceKeyAndListedByWhatIsDue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := openSets(ctx, dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	at := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	row := ExternalDecision{ID: "odc_1", Source: "radar", DedupeKey: "k/1", StateHash: "h1", State: "pending", Epoch: 1,
		Card: json.RawMessage(`{"title":"t","actions":[]}`), TodoID: "todo_1", ExternalRef: "https://example.com/pr/1",
		ResumePolicy: "auto", CreatedAt: at, UpdatedAt: at}
	if err := store.DecisionTransaction(ctx, func(tx *DecisionTx) error { return tx.InsertDecision(row) }); err != nil {
		t.Fatal(err)
	}
	dup := row
	dup.ID = "odc_2"
	if err := store.DecisionTransaction(ctx, func(tx *DecisionTx) error { return tx.InsertDecision(dup) }); err == nil {
		t.Fatal("a second row for one (source, dedupe_key) was stored")
	}
	got, ok, err := store.ExternalDecisionByKey(ctx, "radar", "k/1")
	if err != nil || !ok || got.ID != "odc_1" || got.Payload != nil || string(got.Evidence) != "[]" || !got.UpdatedAt.Equal(at) {
		t.Fatalf("by key: %+v %v %v", got, ok, err)
	}
	closed := at.Add(time.Hour)
	got.State, got.ActionID, got.CustomText, got.Note, got.ClosedAt, got.ResumeStatus, got.ResumeDeliveryID, got.UpdatedAt =
		"completed", "__custom__", "ship staging first", "notify qa", &closed, "pending", "dcr_odc_1_1", closed
	got.Payload = json.RawMessage(`{"ticket":"1"}`)
	if err := store.DecisionTransaction(ctx, func(tx *DecisionTx) error { return tx.UpdateDecision(got) }); err != nil {
		t.Fatal(err)
	}
	due, err := store.DueExternalDecisions(ctx, 10)
	if err != nil || len(due) != 1 || due[0].ResumeDeliveryID != "dcr_odc_1_1" || string(due[0].Payload) != `{"ticket":"1"}` ||
		due[0].CustomText != "ship staging first" || due[0].Note != "notify qa" {
		t.Fatalf("due: %+v %v", due, err)
	}
	if open, _ := store.ExternalDecisions(ctx, []string{"pending"}, closed.Add(time.Minute), 10); len(open) != 0 {
		t.Fatalf("a decision closed before the window was listed: %+v", open)
	}
	if recent, _ := store.ExternalDecisions(ctx, []string{"pending"}, at, 10); len(recent) != 1 {
		t.Fatalf("a decision closed in the window was not listed: %+v", recent)
	}
	todos, err := store.ExternalDecisionTodos(ctx, "https://example.com/pr/1")
	if err != nil || len(todos) != 1 || todos[0] != "todo_1" {
		t.Fatalf("todos by ref: %v %v", todos, err)
	}
	missing := got
	missing.ID = "odc_none"
	if err := store.DecisionTransaction(ctx, func(tx *DecisionTx) error { return tx.UpdateDecision(missing) }); err == nil {
		t.Fatal("an update of a missing row succeeded")
	}
}
