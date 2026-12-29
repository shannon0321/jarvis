package assistant

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const cardlessWeb = "https://hub.example.com"

func cardlessService(t *testing.T) (*Service, *fakeHub, string) {
	t.Helper()
	s, f := acceptService(t)
	f.mu.Lock()
	f.hello.PublicURL = cardlessWeb
	f.mu.Unlock()
	todo := startedTask(t, s, f)
	agentTurn(s, f, proto.StatusWorking, "", 0)
	return s, f, todo.ID
}

func closeAndReopen(t *testing.T, s *Service, id string) {
	t.Helper()
	ctx := context.Background()
	if ok, err := s.autoDoneTodo(ctx, id, "做完了", time.Now().Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("auto done: %v %v", ok, err)
	}
	if err := s.reopenTodo(ctx, id); err != nil {
		t.Fatal(err)
	}
	if onlyTodo(s).ReopenedAt == nil {
		t.Fatal("not reopened")
	}
}

func deployedCardless(t *testing.T, s *Service, f *fakeHub, id string) *acceptAsk {
	t.Helper()
	deployedTurn(t, s, f)
	waitFor(t, "the ask", func() bool { a := askOf(s, id); return a != nil && !a.AskedAt.IsZero() })
	return askOf(s, id)
}

func TestAcceptanceWithoutABotIsInTheBriefing(t *testing.T) {
	ctx := context.Background()
	s, f, id := cardlessService(t)
	a := deployedCardless(t, s, f, id)
	if !a.NoCard || a.MessageID != "" {
		t.Fatalf("expected cardless ask: %+v", a)
	}
	facts := s.briefFactsAt(ctx, time.Now(), "")
	if len(facts.Accept) != 1 || facts.Accept[0].id != id || facts.Changed[id] != a.Changed {
		t.Fatalf("facts: %+v changed=%v", facts.Accept, facts.Changed)
	}
	body := facts.body(s, "Morning")
	if len(body.Accept) != 1 || body.Accept[0].ID != id || !body.Accept[0].AskedAt.Equal(a.AskedAt) || body.Accept[0].Title != "修登录崩溃" {
		t.Fatalf("brief item: %+v", body.Accept)
	}
	if !strings.Contains(facts.modelText(), a.Changed) {
		t.Fatalf("the model is not told what changed:\n%s", facts.modelText())
	}
}

func TestAcceptButtonVerifiesACardlessAsk(t *testing.T) {
	s, f, id := cardlessService(t)
	a := deployedCardless(t, s, f, id)
	post := func(askedAt time.Time) int {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/todos/"+id+"/accept", strings.NewReader(`{"asked_at":"`+askedAt.UTC().Format(timeKeyLayout)+`"}`)))
		return rec.Code
	}
	if code := post(a.AskedAt.Add(-time.Hour)); code != http.StatusConflict || onlyTodo(s).Stage == "verify" || !askOf(s, id).AcceptedAt.IsZero() {
		t.Fatalf("a button of another round: %d", code)
	}
	closeAndReopen(t, s, id)
	if code := post(a.AskedAt); code != http.StatusConflict || onlyTodo(s).Stage == "verify" {
		t.Fatalf("a button from before the reopen: %d", code)
	}
	agentTurn(s, f, proto.StatusWorking, "", 0)
	deployedTurn(t, s, f)
	waitFor(t, "the next round's ask", func() bool { b := askOf(s, id); return b != nil && b.AskedAt.After(a.AskedAt) })
	b := askOf(s, id)
	if code := post(b.AskedAt); code != http.StatusOK {
		t.Fatalf("the round that waits: %d", code)
	}
	if got := askOf(s, id); got.AcceptedAt.IsZero() || onlyTodo(s).Stage != "verify" {
		t.Fatalf("not verified: %+v stage=%q", got, onlyTodo(s).Stage)
	}
	if code := post(b.AskedAt); code != http.StatusConflict {
		t.Fatalf("pressed again: %d", code)
	}
	if rows := s.awaitingAcceptance(context.Background()); len(rows) != 0 {
		t.Fatalf("still awaiting: %+v", rows)
	}
}

func TestCardlessAskIsNotReminded(t *testing.T) {
	ctx := context.Background()
	s, f, id := cardlessService(t)
	deployedCardless(t, s, f, id)
	s.accept.mu.Lock()
	s.accept.asks[id].AskedAt = time.Now().Add(-30 * time.Hour)
	s.accept.mu.Unlock()
	loc := s.location(ctx)
	now := time.Now().In(loc)
	s.remindAcceptance(time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, loc))
	if a := askOf(s, id); a == nil || !a.RemindedAt.IsZero() || !a.NoCard {
		t.Fatalf("ask after the sweep: %+v", a)
	}
	if rows := s.awaitingAcceptance(ctx); len(rows) != 1 {
		t.Fatalf("awaiting: %+v", rows)
	}
}

func TestCardlessAskEndsLikeACardedOne(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		end  func(s *Service, id string)
	}{
		{"closed by the owner", func(s *Service, id string) {
			done := time.Now()
			todoEdit := s.todos.Edit()
			todoEdit.Item(id).DoneAt, todoEdit.Item(id).DoneBy, todoEdit.Item(id).DoneReason = &done, "", ""
			todoEdit.Close()
		}},
		{"closed by a review", func(s *Service, id string) {
			if ok, err := s.closeTodo(ctx, id, reviewClose(true, "验收通过"), nil); err != nil || !ok {
				t.Fatalf("review done: %v %v", ok, err)
			}
		}},
		{"reopened", func(s *Service, id string) {
			closeAndReopen(t, s, id)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, f, id := cardlessService(t)
			deployedCardless(t, s, f, id)
			c.end(s, id)
			if rows := s.awaitingAcceptance(ctx); len(rows) != 0 {
				t.Fatalf("still awaiting: %+v", rows)
			}
			s.retryAcceptance(time.Now())
			if askOf(s, id) != nil {
				t.Fatal("ended ask was kept")
			}
		})
	}
	t.Run("closed by the hub's judge stays", func(t *testing.T) {
		s, f, id := cardlessService(t)
		deployedCardless(t, s, f, id)
		if ok, err := s.autoDoneTodo(ctx, id, "做完了", time.Now().Add(-time.Minute)); err != nil || !ok {
			t.Fatalf("auto done: %v %v", ok, err)
		}
		if td := onlyTodo(s); td.DoneAt == nil || td.DoneBy != managerstore.DoneByAuto {
			t.Fatalf("todo: %+v", td)
		}
		if rows := s.awaitingAcceptance(ctx); len(rows) != 1 {
			t.Fatalf("the judge's close is the normal state, the owner still verifies: %+v", rows)
		}
	})
}

func TestAcceptanceClaimInFlightIsNotAnAsk(t *testing.T) {
	ctx := context.Background()
	s, _, id := cardlessService(t)
	s.accept.mu.Lock()
	s.loadAcceptLocked(ctx)
	s.accept.asks[id] = &acceptAsk{}
	s.accept.mu.Unlock()
	if rows := s.awaitingAcceptance(ctx); len(rows) != 0 {
		t.Fatalf("awaiting: %+v", rows)
	}
	if s.accepted(ctx, id, "") || onlyTodo(s).Stage == "verify" {
		t.Fatal("a claim in flight was verified")
	}
}
