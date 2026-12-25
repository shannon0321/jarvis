package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

func taskNotification(sender string) *inbox.InboxConnector {
	return &inbox.InboxConnector{Thread: "larkcli:chat:example", Tags: []connector.Tag{{Key: "sender", Value: sender}}}
}

func TestInboxTaskBulkNotificationsSkipURLRouting(t *testing.T) {
	for _, title := range []string{"Build result", "Daily menu"} {
		t.Run(title, func(t *testing.T) {
			h, todo, it := taskLinkPolicyHub(t)
			const pr = "https://github.com/example/project/pull/123"
			todoEdith := h.todos.Edit()
			todoEdith.Item(todo.ID).PRURL = pr
			todoEdith.Close()
			it.Kind, it.Title, it.Context, it.Connector = inbox.KindBot, title, pr, taskNotification("cli_example")
			putItems(t, h.Service, it)
			h.linkInboxTaskURLs(context.Background())
			it = inboxRow(h.Service, it.ID)
			if it.TodoID != "" {
				t.Fatalf("a broadcast was linked: %+v", it)
			}
		})
	}
}

func TestInboxTaskLegacyHumanCanStillLink(t *testing.T) {
	_, _, it := taskLinkPolicyHub(t)
	it.Kind, it.Connector = inbox.KindBot, taskNotification("ou_example")
	if !inbox.TaskLinkEligible(it) {
		t.Fatal("human conversation excluded")
	}
	// An explicit user identity in another connector's opaque ID is not a Lark identity.
	it.Connector.Thread = "example:chat:other"
	if inbox.TaskLinkEligible(it) {
		t.Fatal("a different connector's sender ID overrode its bot kind")
	}
}

func TestInboxTaskHandledBroadcastDoesNotFollowContinuation(t *testing.T) {
	s, _ := continuesService(t)
	previous := supervisedTodo(t, s, "Old work")
	next := supervisedTodo(t, s, "Continuing work")
	closeTodo(t, s, previous.ID)
	continuesTask(s, next.ID, previous.ID)
	it := heldItem(t, s, previous.ID)
	now := time.Now()
	it.Kind, it.Connector, it.DoneAt = inbox.KindBot, taskNotification("cli_example"), &now
	putItems(t, s, it)

	s.linkInboxTaskURLs(context.Background())
	if got := linkOf(s, it); got != previous.ID {
		t.Fatalf("a handled broadcast moved onto active work: %q, want legacy link %q", got, previous.ID)
	}
	if signal, ok := pendingInbox(s, next.ID); ok {
		t.Fatalf("a handled broadcast raised a signal for the continuing task: %+v", signal)
	}
}

func taskLinkPolicyHub(t *testing.T) (*inboxHub, Todo, *inbox.InboxItem) {
	t.Helper()
	s, f := newQuietService(t)
	t.Cleanup(s.inbox.LockTaskRouting()) // isolate the policy from background routing
	in := newFakeInbox()
	f.inbox, in.svc = in, s
	h := &inboxHub{Service: s, f: f, in: in}
	if err := s.inbox.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	todo := startedTask(t, s, f)
	it := actionItem("example:old", time.Now().Add(-72*time.Hour))
	it.Context = "The original human message reports a login crash when rotating the screen."
	putItems(t, h.Service, it)
	return h, todo, it
}
