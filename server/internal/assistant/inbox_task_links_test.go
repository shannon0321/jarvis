package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
)

// Exercise the production pass: matching must not depend on triage or a model response.
func TestInboxTaskURLRouting(t *testing.T) {
	const pr = "https://github.com/example/project/pull/123"
	now := time.Now()
	for _, c := range []struct {
		name, field, link                              string
		noMatch, done, ambiguous, existing, signalsOff bool
	}{
		{name: "PR URL", field: "pr_url", link: pr + "#issuecomment-456"},
		{name: "title", field: "title", link: pr + "?notification_referrer_id=1#discussion_r456"},
		{name: "notes", field: "notes", link: pr + "/"},
		{name: "issue", field: "issue", link: "https://github.com/example/project/issues/456#issuecomment-789"},
		{name: "context", field: "context", link: pr},
		{name: "preview", field: "preview", link: pr},
		{name: "item title", field: "item title", link: pr},
		{name: "markdown punctuation", field: "notes", link: pr + "#discussion_r456)."},

		{name: "completed", field: "pr_url", link: pr, done: true, noMatch: true},
		{name: "different repository", field: "pr_url", link: "https://github.com/other/project/pull/123", noMatch: true},
		{name: "different host", field: "pr_url", link: "https://git.example.com/example/project/pull/123", noMatch: true},
		{name: "issue and PR share GitHub's numbers", field: "pr_url", link: "https://github.com/example/project/issues/123"},
		{name: "number boundary", field: "pr_url", link: pr + "4", noMatch: true},
		{name: "bare number", field: "pr_url", link: "#123", noMatch: true},
		{name: "ambiguous tasks", field: "pr_url", link: pr, ambiguous: true, noMatch: true},
		{name: "forwarding off still links", field: "pr_url", link: pr, signalsOff: true},
		{name: "existing link receives new content", field: "pr_url", link: pr, existing: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			s, f := newQuietService(t)
			s.superviseTimes.gather = time.Hour
			in := newFakeInbox()
			f.inbox, in.svc = in, s
			if err := s.inbox.Ready(ctx); err != nil {
				t.Fatal(err)
			}
			if !c.signalsOff {
				turnInboxSignalsOn(t, s)
			}
			todo := supervisedTodo(t, s, "Review the change")
			todoEdit := s.todos.Edit()
			task := todoEdit.Item(todo.ID)
			switch c.field {
			case "title":
				task.Title = "Review " + pr
			case "notes":
				task.Notes = "See [change](" + pr + ")."
			case "issue":
				task.Notes = "https://github.com/example/project/issues/456"
			default:
				task.PRURL = pr
			}
			if c.done {
				task.DoneAt = &now
			}
			todoEdit.Close()
			if c.ambiguous {
				other := supervisedTodo(t, s, "Another task")
				todoEdit := s.todos.Edit()
				todoEdit.Item(other.ID).PRURL = pr
				todoEdit.Close()
			}
			model, calls := captureModel(t, `{"task_id":"wrong-task"}`)
			in.setModel(model)
			it := &inbox.InboxItem{ID: "github:comment", Source: "github", Kind: inbox.KindMention, Title: "New review comment", Last: "comment-456", UpdatedAt: now,
				Context: "A review comment arrived", Connector: &inbox.InboxConnector{URL: c.link}}
			switch c.field {
			case "context":
				it.Connector = nil
				it.Context = "Review [comment](" + c.link + ")"
			case "preview":
				it.Connector = nil
				it.Preview = c.link
			case "item title":
				it.Connector = nil
				it.Title = c.link
			}

			if c.existing {
				it.TodoID = todo.ID
			}
			putItems(t, s, it)
			s.linkInboxTaskURLs(ctx)
			it = inboxRow(s, it.ID)
			linked := it.TodoID == todo.ID
			if linked == c.noMatch {
				t.Fatalf("linked=%v, want %v; agent=%+v", linked, !c.noMatch, it.TodoID)
			}
			if got := calls(); len(got) != 0 {
				t.Fatalf("deterministic pass called the judge %d times", len(got))
			}

		})
	}
}

// The event entry point schedules the task-routing pass.
func TestInboxTaskURLRoutingSchedulesPass(t *testing.T) {
	ctx := t.Context()
	s, f := newQuietService(t)
	turnInboxSignalsOn(t, s)
	in := newFakeInbox()
	f.inbox, in.svc = in, s
	if err := s.inbox.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	todo := agentTask(t, s, f)
	todoEdit := s.todos.Edit()
	todoEdit.Item(todo.ID).PRURL = "https://github.com/example/project/pull/123"
	todoEdit.Close()
	it := &inbox.InboxItem{ID: "github:real-comment", Source: "github", Kind: inbox.KindMention, Title: "Review comment", Preview: "Check the retry boundary.", Sender: "Reviewer", Last: "1", UpdatedAt: time.Now(),
		Connector: &inbox.InboxConnector{URL: "https://github.com/example/project/pull/123#issuecomment-456"}}
	putItems(t, s, it)
	before := len(sentToAgent(f))
	s.inbox.RouteTasks(ctx)
	waitFor(t, "the worker receives the comment", func() bool { return len(sentToAgent(f)) == before+1 })
	if got := sentToAgent(f)[before]; !strings.Contains(got, it.Preview) || !strings.Contains(got, it.Connector.URL) {
		t.Fatalf("worker delivery lost the linked message: %q", got)
	}
	s.inbox.RouteTasks(ctx)
	s.inbox.WaitForTaskRouting()
	if got := len(sentToAgent(f)); got != before+1 {
		t.Fatalf("repeat pass delivered the comment %d times", got-before)
	}
}

func TestInboxTaskURLRoutingRestoresPersistedLinkWithoutReplay(t *testing.T) {
	ctx := t.Context()
	h := readyInboxHub(t)
	turnInboxSignalsOn(t, h.Service)
	todo := agentTask(t, h.Service, h.f)
	const url = "https://github.com/example/project/pull/123"
	h.setTaskStage(ctx, todo.ID, "review", url)
	it := &inbox.InboxItem{ID: "github:review", Source: "github", Kind: inbox.KindMention, Last: "1", Count: 1, UpdatedAt: time.Now(),
		Preview: "Add coverage for the first case.", Connector: &inbox.InboxConnector{URL: url}}
	putItems(t, h.Service, it)
	before := len(sentToAgent(h.f))
	h.linkInboxTaskURLs(ctx)
	waitFor(t, "first direct delivery", func() bool { return len(sentToAgent(h.f)) == before+1 })

	again := New(Options{Hub: h.f, Store: func() Store { return h.st }, Logf: testLogf(t)})
	h.in.svc = again
	if err := again.inbox.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	if err := again.ensureTodosLoaded(ctx); err != nil {
		t.Fatal(err)
	}
	// The fixture persists Inbox rows but keeps the to-do in memory.
	todoReadh := h.todos.Read()
	task := copyTodoLocked(todoReadh.Item(todo.ID))
	todoReadh.Close()
	todoEditagain := again.todos.Edit()
	todoEditagain.Put(task.ID, &task)
	todoEditagain.Close()

	again.linkInboxTaskURLs(ctx)
	if loaded := inboxRow(again, it.ID); loaded == nil || loaded.TodoID != todo.ID {
		t.Fatalf("persisted Inbox link missing: %+v", loaded)
	}
	if err := again.InboxCollected(ctx, assistantwire.InboxRound{Sources: []assistantwire.InboxSource{{
		ID: "github", Things: []connector.InboxThing{{ID: "review", Kind: inbox.KindMention, Last: "2", At: time.Now(),
			Preview: "Cover the second case.", URL: url}},
	}}}); err != nil {
		t.Fatal(err)
	}
	again.linkInboxTaskURLs(ctx)
	waitFor(t, "new comment after reload", func() bool { return len(sentToAgent(h.f)) == before+2 })
	if got := sentToAgent(h.f)[before+1]; !strings.Contains(got, "Cover the second case.") {
		t.Fatalf("the persisted comment replayed instead of the new one: %q", got)
	}
}
