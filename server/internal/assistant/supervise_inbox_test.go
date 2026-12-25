package assistant

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// New Inbox messages about a supervised task reach its supervisor (#4293, supervise_inbox.go).

// turnInboxSignalsOn turns assistant.inbox_signals on.
func turnInboxSignalsOn(t *testing.T, s *Service) {
	t.Helper()
	setSettings(t, s, func(v *Settings) { on := true; v.InboxSignals = &on })
}

// supervisedTodo is a task of the main conversation conv1 under its supervision.
func supervisedTodo(t *testing.T, s *Service, title string) Todo {
	t.Helper()
	ctx := context.Background()
	todo, err := s.createTodo(ctx, title, "做"+title, "conv1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.superviseTodo(ctx, todo.ID, "conv1", []string{"PR 合并"}, 0)
	return todoNow(s, todo.ID)
}

// linkedItem is an Inbox item the judge linked to task todo, its newest batch of count messages just received (Last
// last) and taken by task routing.
func linkedItem(s *Service, id, todo, last, preview string, count int) *inbox.InboxItem {
	it := &inbox.InboxItem{ID: id, Source: "lark", Kind: inbox.KindDM, Title: "客户端发版群", Sender: "陈晓", UpdatedAt: time.Now(),
		TodoID: todo}
	it.Last, it.Preview, it.Count, it.TriagedAt = last, preview, count, last
	it.Chain = []inbox.InboxChainEntry{{ID: "c1", Kind: inbox.ChainReceived, Count: count}}
	return it
}

// pendingInbox is the inbox signal waiting for task todo, if any.
func pendingInbox(s *Service, todo string) (superviseSignal, bool) {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.Pending[todo+"|inbox"]
	return g, ok
}

// The setting is off until changed, and the apps read and change it with the other assistant settings.
func TestInboxWorkerDeliverySetting(t *testing.T) {
	s, _ := newQuietService(t)
	if code, out := inboxCall(t, s, "GET", "/api/v1/assistant", ""); code != http.StatusOK || out["inbox_signals"] != false {
		t.Fatalf("GET: %d %v", code, out["inbox_signals"])
	}
	if code, out := inboxCall(t, s, "PUT", "/api/v1/assistant", `{"inbox_signals":true}`); code != http.StatusOK || out["inbox_signals"] != true {
		t.Fatalf("PUT on: %d %v", code, out["inbox_signals"])
	}
	if !s.inboxWorkerDeliveryOn(context.Background()) {
		t.Fatal("not on after the PUT")
	}
	if code, out := inboxCall(t, s, "PUT", "/api/v1/assistant", `{"agent_tasks":true}`); code != http.StatusOK || out["inbox_signals"] != true {
		t.Fatalf("another field's PUT changed it: %d %v", code, out["inbox_signals"])
	}
	if code, out := inboxCall(t, s, "PUT", "/api/v1/assistant", `{"inbox_signals":false}`); code != http.StatusOK || out["inbox_signals"] != false {
		t.Fatalf("PUT off: %d %v", code, out["inbox_signals"])
	}
}

// The note a task's agent gets for a new comment on its GitHub thread (#7346).
func TestGoldenInboxToAgent(t *testing.T) {
	golden(t, "inbox_to_agent", prompts.RenderInboxToAgent(prompts.InboxToAgent{Sender: "maintainer",
		Preview: "Please merge current main into this branch", URL: "https://github.com/example/repo/pull/12", Count: 2}))
}
