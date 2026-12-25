package assistant

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type inboxRetryFailStore struct {
	Store
	fail         atomic.Bool
	failFeed     atomic.Bool
	feedFailures atomic.Int32
}

func inboxRetryEvent(todo, key string) taskInboxEvent {
	return taskInboxEvent{Todo: todo, Key: key, Inbox: taskInboxSource{
		Item: "github:pr12", Sender: "reviewer", Preview: "Please fix the interleaved batch.",
		Count: 1, URL: linkedPRURL + "#discussion_r123",
	}}
}

func inboxRetryService(t *testing.T, st Store) (*Service, *fakeHub, Todo) {
	t.Helper()
	s, f := newQuietServiceOn(t, st)
	turnInboxSignalsOn(t, s)
	s.superviseTimes.gather = time.Hour
	todo := startedTask(t, s, f)
	f.setSessions("box", turnRow(proto.StatusIdle, 1, ""))
	return s, f, todo
}

func inboxRetryTurn(s *Service, f *fakeHub, turn, prompt, answer string, rev int64, extra ...proto.Item) {
	ctx := context.Background()
	page := turnPage(turn, answer, true)
	page[0].Text = prompt
	end := page[len(page)-1]
	page = append(page[:len(page)-1], extra...)
	page = append(page, end)
	f.setItems(page...)
	f.setSessions("box", turnRow(proto.StatusWorking, rev, ""))
	s.taskWorking(ctx, "box", "s1")
	f.setSessions("box", turnRow(proto.StatusDone, rev+1, answer))
	s.taskTurnSettled(ctx, "box", "s1")
}

func failedInboxEvents(s *Service) []taskInboxEvent {
	b := &s.tasks.turns
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.turnsLocked(context.Background()) {
		return nil
	}
	var out []taskInboxEvent
	for _, event := range b.doc.InboxEvents {
		if event.Failure != "" {
			out = append(out, event)
		}
	}
	return out
}

func TestInboxNoOutputRecordsFailureWithoutResending(t *testing.T) {
	s, f, todo := inboxRetryService(t, nil)
	s.inboxToAgent(context.Background(), inboxRetryEvent(todo.ID, "review-1"))
	sent := sentToAgent(f)
	prompt := sent[len(sent)-1]
	before := len(sent)

	inboxRetryTurn(s, f, "empty-1", prompt, "", 10)
	inboxRetryTurn(s, f, "empty-1", prompt, "", 10)
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("empty external turn sent another message: sends = %d, want %d", got, before)
	}

	signals := failedInboxEvents(s)
	if len(signals) != 1 {
		t.Fatalf("want one retained delivery failure, got %+v", signals)
	}
	g := signals[0]
	if g.Inbox.URL != linkedPRURL+"#discussion_r123" ||
		g.Inbox.Sender != "reviewer" {
		t.Fatalf("lost the delivery failure source: %+v", g)
	}
	if len(f.notices()) != 0 {
		t.Fatal("retry failure woke the supervisor")
	}
	if todoNow(s, todo.ID).DoneAt != nil {
		t.Fatal("an empty external turn completed the task")
	}
}

func TestInboxNoOutputDoesNotRetryUnrelatedOwnerInput(t *testing.T) {
	s, f, todo := inboxRetryService(t, nil)
	s.inboxToAgent(context.Background(), inboxRetryEvent(todo.ID, "review-1"))
	sent := sentToAgent(f)
	prompt, before := sent[len(sent)-1], len(sent)
	inboxRetryTurn(s, f, "owner-stop", "Stop now; do not reply.", "", 10)
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("owner's silent stop was retried: sends=%d, want %d", got, before)
	}
	inboxRetryTurn(s, f, "owner-quotes-event", prompt+"\nStop now; do not reply.", "", 20)
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("owner's quoted event was mistaken for an external delivery: sends=%d", got)
	}
	// The unrelated turn must not acknowledge the event that is still pending.
	inboxRetryTurn(s, f, "external-empty", prompt, "", 30)
	if failures := failedInboxEvents(s); len(failures) != 1 || failures[0].Key != "review-1" {
		t.Fatalf("failures: %+v", failures)
	}
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("unrelated input consumed the event: sends=%d, want %d", got, before)
	}
}

func TestInboxNoOutputSuccessfulTurnAcknowledgesOnlyItsEvent(t *testing.T) {
	s, f, todo := inboxRetryService(t, nil)
	s.inboxToAgent(context.Background(), inboxRetryEvent(todo.ID, "review-1"))
	first := sentToAgent(f)
	prompt1 := first[len(first)-1]
	s.inboxToAgent(context.Background(), inboxRetryEvent(todo.ID, "review-2"))
	sent := sentToAgent(f)
	prompt2, before := sent[len(sent)-1], len(sent)
	if prompt1 == prompt2 {
		t.Fatal("distinct source events have indistinguishable dispatch prompts")
	}
	inboxRetryTurn(s, f, "answered", prompt1, "I read the review and am fixing it.", 10)
	inboxRetryTurn(s, f, "second-empty", prompt2, "", 20)
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("one answer acknowledged another event: sends=%d, want %d", got, before)
	}
	// Replaying the successful event keeps the recorded failure attached to the other event.
	inboxRetryTurn(s, f, "answered-again", prompt1, "", 30)
	if failures := failedInboxEvents(s); len(failures) != 1 || failures[0].Key != "review-2" {
		t.Fatalf("failures: %+v", failures)
	}
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("an acknowledged event was retried: sends=%d", got)
	}
}

func TestInboxNoOutputExplicitStopDoesNotAcknowledgeEvent(t *testing.T) {
	s, f, todo := inboxRetryService(t, nil)
	s.inboxToAgent(context.Background(), inboxRetryEvent(todo.ID, "review-1"))
	sent := sentToAgent(f)
	prompt, before := sent[len(sent)-1], len(sent)
	inboxRetryTurn(s, f, "stopped", prompt, "", 10,
		proto.Item{Kind: proto.KindNotice, Role: "system", Text: userStoppedNotice})
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("explicit stop was retried: sends=%d", got)
	}
	if failures := failedInboxEvents(s); len(failures) != 0 {
		t.Fatalf("explicit stop recorded a failure: %+v", failures)
	}
	inboxRetryTurn(s, f, "resumed-empty", prompt, "", 20)
	if failures := failedInboxEvents(s); len(failures) != 1 || failures[0].Key != "review-1" {
		t.Fatalf("failures: %+v", failures)
	}
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("explicit stop acknowledged an unhandled event: sends=%d", got)
	}
}

func TestInboxNoOutputFailuresRemainDistinctAndRecoverable(t *testing.T) {
	s, f, todo := inboxRetryService(t, todoTestDB(t))
	for i, key := range []string{"review-1", "review-2"} {
		s.inboxToAgent(context.Background(), inboxRetryEvent(todo.ID, key))
		sent := sentToAgent(f)
		prompt := sent[len(sent)-1]
		inboxRetryTurn(s, f, key+"-empty-1", prompt, "", int64(i*20+10))
		inboxRetryTurn(s, f, key+"-empty-2", prompt, "", int64(i*20+20))
	}
	if got := failedInboxEvents(s); len(got) != 2 {
		t.Fatalf("one unhandled source absorbed another: %+v", got)
	}
	s.supervise.mu.Lock()
	clear(s.supervise.Pending)
	s.supervise.mu.Unlock()
	s.tasks.turns.mu.Lock()
	s.tasks.turns.loaded = false
	s.tasks.turns.mu.Unlock()
	s.superviseWatch(context.Background(), time.Now())
	if got := failedInboxEvents(s); len(got) != 2 {
		t.Fatalf("reload lost the source-bearing failures: %+v", got)
	}
}

func TestInboxNoOutputDuplicateDispatchDoesNotResend(t *testing.T) {
	s, f, todo := inboxRetryService(t, nil)
	g := inboxRetryEvent(todo.ID, "review-1")
	s.inboxToAgent(context.Background(), g)
	before := len(sentToAgent(f))
	s.inboxToAgent(context.Background(), g)
	if got := len(sentToAgent(f)); got != before {
		t.Fatalf("duplicate source was delivered again: sends=%d, want %d", got, before)
	}
}
