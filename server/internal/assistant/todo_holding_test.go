package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/parentcloseout"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// heldPiece closes piece id as accepted work whose delivery stopped short of live (merged, not live yet).
func heldPiece(t *testing.T, s *Service, id string) {
	t.Helper()
	if _, err := s.editTodo(context.Background(), id, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	todoEdit := s.todos.Edit()
	todoEdit.Item(id).Delivery = &TodoDelivery{State: deliveryMerged, At: time.Now().UTC()}
	todoEdit.Close()
}

// A request whose last piece was accepted with its work merged but not live is not delivered yet: the hub does not
// close it by itself, the view reads it holding, and its conversation is woken with the piece's delivery and asked to
// park the request on it instead of closing it.
func TestHeldPieceKeepsTheRequestOpenAndWakesItsConversation(t *testing.T) {
	s, _ := newTodoReadyService(t, &memStore{})
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	off := closeoutClock(s)

	parent := createRequestAndPiece(t, s, "conv1", "Ship the seat map", "", "", nil)
	piece := createRequestAndPiece(t, s, "conv1", "Seat map change", "", parent.ID, nil)
	heldPiece(t, s, piece.ID)

	*off = 2 * time.Minute
	s.sweepParentCloseout(ctx)
	if got := todoNow(s, parent.ID); got.DoneAt != nil {
		t.Fatalf("a request with a piece short of live was closed by the hub: %+v", got)
	}
	g, ok := pendingParentCloseout(s, parent.ID)
	if !ok {
		t.Fatal("the request's conversation was not woken")
	}
	entry, ok, retry := s.parentCloseoutDigestEntry(ctx, g)
	if !ok || retry {
		t.Fatalf("wake entry: ok=%v retry=%v", ok, retry)
	}
	for _, want := range []string{"delivery: merged but not live", "park the parent with task_review wait"} {
		if !strings.Contains(entry.ParentCloseout, want) {
			t.Errorf("wake lacks %q:\n%s", want, entry.ParentCloseout)
		}
	}
	var list []listedTodo
	for _, td := range s.todosOf(ctx, "*") {
		list = append(list, listedTodo{Todo: td})
	}
	if got := s.closeoutStates(ctx, list); got[parent.ID] != parentcloseout.StateHolding {
		t.Fatalf("closeout states %v", got)
	}
}

// A concern is closed only by its report, yet once its pieces are finished its conversation is woken to report it.
func TestConcernWithFinishedPiecesWakesToReport(t *testing.T) {
	s, _ := newTodoReadyService(t, &memStore{})
	s.superviseTimes = superviseTimings{gather: time.Hour, every: time.Hour, urgent: time.Hour}
	ctx := context.Background()
	off := closeoutClock(s)

	concern := createRequestAndPiece(t, s, "", "Why did the nightly import slow down?", "", "", nil)
	todoEdit := s.todos.Edit()
	todoEdit.Item(concern.ID).Kind = managerstore.KindConcern
	todoEdit.Close()
	piece := createRequestAndPiece(t, s, "conv1", "Profile the import", "", concern.ID, nil)
	if _, err := s.editTodo(ctx, piece.ID, dbTodoDoneEdit(true)); err != nil {
		t.Fatal(err)
	}
	*off = 2 * time.Minute
	s.sweepParentCloseout(ctx)
	if got := todoNow(s, concern.ID); got.DoneAt != nil {
		t.Fatal("the hub closed a concern")
	}
	g, ok := pendingParentCloseout(s, concern.ID)
	if !ok {
		t.Fatal("the concern's conversation was not woken to report")
	}
	entry, ok, _ := s.parentCloseoutDigestEntry(ctx, g)
	if !ok || !strings.Contains(entry.ParentCloseout, "This parent is a concern") {
		t.Fatalf("wake entry (ok=%v):\n%s", ok, entry.ParentCloseout)
	}
}

// Main parks a request's own to-do, which no ledger follows, on what it waits for outside in the Agent's words: a
// park-only ledger starts, Main follows it, and the park keeps the words for the apps; a rework still needs a
// supervised task.
func TestMainParksAToDoNoLedgerFollows(t *testing.T) {
	s, _ := newTodoReadyService(t, &memStore{})
	parent := createRequestAndPiece(t, s, "", "Get the expense refund paid", "", "", nil)
	if todoNow(s, parent.ID).Supervision != nil {
		t.Fatal("the request started with a ledger")
	}
	out, err := reviewErr(s, parent.ID, map[string]any{"wait": map[string]any{"in": "2d", "label": "Refund payout",
		"summary": "Finance pays the refund into the account", "actor": "Finance team", "link": "https://example.com/expenses/123"}})
	if err != nil {
		t.Fatalf("park: %v", err)
	}
	v := todoNow(s, parent.ID).Supervision
	if v == nil || v.State != reviewParked || v.Supervisor != "conv1" || v.Parked == nil {
		t.Fatalf("ledger after the park (%s): %+v", out, v)
	}
	if p := v.Parked; p.Label != "Refund payout" || p.Summary != "Finance pays the refund into the account" ||
		p.Actor != "Finance team" || p.Link != "https://example.com/expenses/123" || p.Reason != p.Summary || p.WaitingOn != parkExternalEvent {
		t.Fatalf("park: %+v", p)
	}
	if _, err := reviewErr(s, parent.ID, map[string]any{"rework": map[string]any{"gaps": []string{"Ask again"}}}); err == nil {
		t.Fatal("a rework of a to-do no Agent works on was taken")
	}
}
