package assistant

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
)

func TestInboxTaskOwnerBotHandoffPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, source, kind string
		want               bool
	}{
		{"owner request", "larkcli", "bot_handoff", false},
		{"ordinary human chat", "larkcli", inbox.KindDM, true},
		{"legacy human chat", "larkcli", inbox.KindBot, true},
		{"another connector's kind", "example", "bot_handoff", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			it := &inbox.InboxItem{Source: tc.source, Kind: tc.kind, Connector: taskNotification("ou_example")}
			if got := inbox.TaskLinkEligible(it); got != tc.want {
				t.Fatalf("eligibility = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInboxTaskOwnerBotHandoffSkipsURLRouting(t *testing.T) {
	h, todo, it := taskLinkPolicyHub(t)
	const pr = "https://github.com/example/project/pull/123"
	todoEdith := h.todos.Edit()
	todoEdith.Item(todo.ID).PRURL = pr
	todoEdith.Close()
	it.Source, it.Kind, it.Connector = "larkcli", "bot_handoff", taskNotification("ou_example")
	it.Context = pr
	putItems(t, h.Service, it)
	h.linkInboxTaskURLs(context.Background())
	it = inboxRow(h.Service, it.ID)
	if it.TodoID != "" {
		t.Fatalf("the URL router linked an owner request to %q", it.TodoID)
	}

}

func TestInboxTaskOwnerBotHandoffStaleLinkDoesNotSignal(t *testing.T) {
	s, f := newQuietService(t)
	turnInboxSignalsOn(t, s)
	todo := supervisedTodo(t, s, "Restore the terminal entry")
	it := linkedItem(s, "larkcli:owner-request", todo.ID, "message", "Check account limits", 1)
	it.Source, it.Kind, it.Connector = "larkcli", "bot_handoff", taskNotification("ou_example")
	putItems(t, s, it)

	s.linkInboxTaskURLs(context.Background())
	if signal, ok := pendingInbox(s, todo.ID); ok {
		t.Fatalf("the owner's request raised a third-party task signal: %+v", signal)
	}
	if len(f.notices()) != 0 {
		t.Fatal("the owner request was counted or announced as task activity")
	}
}

func TestInboxTaskOwnerBotHandoffDoesNotFollowContinuation(t *testing.T) {
	s, _ := continuesService(t)
	previous := supervisedTodo(t, s, "Old work")
	next := supervisedTodo(t, s, "Continuing work")
	closeTodo(t, s, previous.ID)
	continuesTask(s, next.ID, previous.ID)
	it := heldItem(t, s, previous.ID)
	it.Source, it.Kind, it.Connector = "larkcli", "bot_handoff", taskNotification("ou_example")
	putItems(t, s, it)

	s.linkInboxTaskURLs(context.Background())
	if got := linkOf(s, it); got != previous.ID {
		t.Fatalf("an excluded owner request followed the task to %q", got)
	}
	if signal, ok := pendingInbox(s, next.ID); ok {
		t.Fatalf("the continuing task received an owner request: %+v", signal)
	}
}
