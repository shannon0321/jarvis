package assistant

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// A finished to-do files its open linked items.
func TestInboxTaskDoneFilesLinkedItem(t *testing.T) {
	for _, c := range []struct {
		name            string
		done, cancelled bool
		wantFiled       bool
	}{
		{name: "done", done: true, wantFiled: true},
		{name: "cancelled", done: true, cancelled: true},
		{name: "open"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			s, f := newQuietService(t)
			in := newFakeInbox()
			f.inbox, in.svc = in, s
			if err := s.inbox.Ready(ctx); err != nil {
				t.Fatal(err)
			}
			todo := supervisedTodo(t, s, "Review the change")
			now := time.Now()
			todoEdit := s.todos.Edit()
			task := todoEdit.Item(todo.ID)
			if c.done {
				task.DoneAt = &now
			}
			if c.cancelled {
				task.CancelledAt = &now
			}
			todoEdit.Close()
			it := &inbox.InboxItem{ID: "github:done-task", Source: "github", Kind: inbox.KindMention, Title: "Review comment", Last: "1", UpdatedAt: now,
				TodoID: todo.ID}

			putItems(t, s, it)
			s.linkInboxTaskURLs(ctx)
			it = inboxRow(s, it.ID)
			if filed := !inboxItemOpen(it); filed != c.wantFiled {
				t.Fatalf("filed=%v, want %v (done_by %q)", filed, c.wantFiled, it.DoneBy)
			}
			if !c.wantFiled {
				return
			}
			if it.DoneBy != "manager" {
				t.Fatalf("done_by %q, want %q", it.DoneBy, "manager")
			}
			want := i18n.T(s.lang(ctx), "assistant-inbox_chain.done_task")
			var found bool
			for _, e := range it.Chain {
				if e.Kind == inbox.ChainDone && e.Text == want && e.Detail == "Review the change" && e.Link != nil && e.Link.ID == todo.ID {
					found = true
				}
			}
			if !found {
				t.Fatalf("no done_task chain entry: %+v", it.Chain)
			}
			// Reopened by hand, the same finished to-do doesn't file it again.
			if _, err := s.inbox.SetDone(ctx, it.ID, false, false); err != nil {
				t.Fatal(err)
			}
			s.linkInboxTaskURLs(ctx)
			it = inboxRow(s, it.ID)
			if !inboxItemOpen(it) {
				t.Fatalf("filed again after a reopen: %+v", it)
			}
		})
	}
}
