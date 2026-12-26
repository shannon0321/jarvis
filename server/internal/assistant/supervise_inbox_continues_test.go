package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
)

// An Inbox item linked to a task that was closed and carried on by another (continues) follows it there (#6423,
// supervise_inbox.go followContinuations).

// closeTodo marks task id done, as an accepted review leaves it.
func closeTodo(t *testing.T, s *Service, id string) {
	t.Helper()
	now := time.Now()
	todoEdit := s.todos.Edit()
	defer todoEdit.Close()
	todoEdit.Item(id).DoneAt = &now
}

// continuesTask records that to-do next carries on to-do prev (task_brief_todos.continues).
func continuesTask(s *Service, next, prev string) {
	b := &s.tbriefs
	b.mu.Lock()
	defer b.mu.Unlock()
	b.init()
	b.links[next] = taskBriefLink{Brief: "brief_x", Continues: prev, At: time.Now()}
}

// continuesService is a quiet service whose inbox saves to st, with the inbox signals on and the supervisor's message
// held back, so what waits can be read.
func continuesService(t *testing.T) (*Service, *inboxMemStore) {
	t.Helper()
	st := newInboxMemStore()
	s, _ := newQuietServiceOn(t, st)
	if err := s.inbox.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.superviseTimes.gather = time.Hour
	turnInboxSignalsOn(t, s)
	return s, st
}

// heldItem is linkedItem kept in the inbox, as a pass finds it.
func heldItem(t *testing.T, s *Service, todo string) *inbox.InboxItem {
	it := linkedItem(s, "lark:f1:12", todo, "12", "改好了，你再试试", 1)
	putItems(t, s, it)
	return it
}

func linkOf(s *Service, it *inbox.InboxItem) string {
	return inboxRow(s, it.ID).TodoID
}

func storedLink(t *testing.T, st *inboxMemStore, id string) string {
	t.Helper()
	st.imu.Lock()
	raw := st.rows[id]
	st.imu.Unlock()
	var it inbox.InboxItem
	if raw == nil || json.Unmarshal(raw, &it) != nil {
		return ""
	}
	return it.TodoID
}

// A new message on an item linked to a closed task reaches the task that carries it on: the link moves there and is saved.
func TestInboxLinkFollowsContinuation(t *testing.T) {
	s, st := continuesService(t)
	a := supervisedTodo(t, s, "核查会话关联")
	b := supervisedTodo(t, s, "发版后核对补绑")
	closeTodo(t, s, a.ID)
	continuesTask(s, b.ID, a.ID)
	it := heldItem(t, s, a.ID)
	s.linkInboxTaskURLs(context.Background())
	if got := linkOf(s, it); got != b.ID {
		t.Fatalf("linked to %q, want the continuing task %q", got, b.ID)
	}
	if got := storedLink(t, st, it.ID); got != b.ID {
		t.Fatalf("stored link %q, want %q", got, b.ID)
	}
}

// The link follows the continuation with both sends switched off, as always.
func TestInboxLinkFollowsContinuationWithSendingOff(t *testing.T) {
	st := newInboxMemStore()
	s, _ := newQuietServiceOn(t, st)
	if err := s.inbox.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.superviseTimes.gather = time.Hour
	if s.inboxTodoForwardOn(context.Background()) || s.inboxWorkerDeliveryOn(context.Background()) {
		t.Fatal("both sends are off until turned on")
	}
	a, b := supervisedTodo(t, s, "核查会话关联"), supervisedTodo(t, s, "发版后核对补绑")
	closeTodo(t, s, a.ID)
	continuesTask(s, b.ID, a.ID)
	it := heldItem(t, s, a.ID)
	s.linkInboxTaskURLs(context.Background())
	if got := linkOf(s, it); got != b.ID || storedLink(t, st, it.ID) != b.ID {
		t.Fatalf("linked to %q (stored %q), want %q", got, storedLink(t, st, it.ID), b.ID)
	}
}

// An item linked before the continuation, with nothing new since it was loaded, is moved without a signal: the move
// itself is no news.
func TestInboxLinkFollowsContinuationQuietly(t *testing.T) {
	s, st := continuesService(t)
	a := supervisedTodo(t, s, "核查会话关联")
	b := supervisedTodo(t, s, "发版后核对补绑")
	closeTodo(t, s, a.ID)
	continuesTask(s, b.ID, a.ID)
	it := heldItem(t, s, a.ID)
	s.linkInboxTaskURLs(t.Context()) // settle the prior pass before testing coalesced delivery
	s.linkInboxTaskURLs(context.Background())
	if got := linkOf(s, it); got != b.ID || storedLink(t, st, it.ID) != b.ID {
		t.Fatalf("linked to %q (stored %q), want %q", got, storedLink(t, st, it.ID), b.ID)
	}
	if g, ok := pendingInbox(s, b.ID); ok {
		t.Fatalf("the move raised a signal: %+v", g)
	}
}

// Which task a closed one stands for now: the one open task down its line of continuations; none when two carry it on;
// a cycle ends.
func TestCurrentTaskOf(t *testing.T) {
	s, _ := continuesService(t)
	todo := func(title string) string { return supervisedTodo(t, s, title).ID }
	open := todo("开着的")
	if got, ok := s.currentTaskOf(open); !ok || got != open {
		t.Fatalf("open task: %q %v", got, ok)
	}
	if got, ok := s.currentTaskOf("todo_missing"); ok || got != "" {
		t.Fatalf("missing task: %q %v", got, ok)
	}

	a, b, c := todo("A"), todo("B"), todo("C")
	closeTodo(t, s, a)
	closeTodo(t, s, b)
	continuesTask(s, b, a)
	continuesTask(s, c, b)
	if got, ok := s.currentTaskOf(a); !ok || got != c {
		t.Fatalf("A→B→C: %q %v, want %q", got, ok, c)
	}

	x, y, z := todo("X"), todo("Y"), todo("Z")
	closeTodo(t, s, x)
	continuesTask(s, y, x)
	continuesTask(s, z, x)
	if got, ok := s.currentTaskOf(x); ok || got != "" {
		t.Fatalf("two continuing tasks: %q %v", got, ok)
	}
	it := heldItem(t, s, x)
	s.linkInboxTaskURLs(context.Background())
	if got := linkOf(s, it); got != x {
		t.Fatalf("ambiguous continuation moved the link to %q", got)
	}

	p, q := todo("P"), todo("Q")
	closeTodo(t, s, p)
	closeTodo(t, s, q)
	continuesTask(s, q, p)
	continuesTask(s, p, q)
	done := make(chan struct{})
	go func() { s.currentTaskOf(p); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a cycle of continuations does not end")
	}
	if got, ok := s.currentTaskOf(p); ok || got != "" {
		t.Fatalf("cycle: %q %v", got, ok)
	}
}

// A handled item linked to a closed task follows the task that carries it on too, so its detail names the work going on;
// it raises no signal, being handled.
func TestHandledInboxItemFollowsContinuation(t *testing.T) {
	s, st := continuesService(t)
	a := supervisedTodo(t, s, "核查会话关联")
	b := supervisedTodo(t, s, "发版后核对补绑")
	closeTodo(t, s, a.ID)
	continuesTask(s, b.ID, a.ID)
	it := heldItem(t, s, a.ID)
	now := time.Now()
	it.DoneAt = &now
	putItems(t, s, it)
	s.linkInboxTaskURLs(context.Background())
	if got := linkOf(s, it); got != b.ID || storedLink(t, st, it.ID) != b.ID {
		t.Fatalf("handled item linked to %q (stored %q), want %q", got, storedLink(t, st, it.ID), b.ID)
	}
	if g, ok := pendingInbox(s, b.ID); ok {
		t.Fatalf("a handled item raised a signal: %+v", g)
	}
}
