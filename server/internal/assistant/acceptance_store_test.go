package assistant

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAcceptStoreFailureIsNotAccepted(t *testing.T) {
	ctx := context.Background()
	e := newBriefEnv(t)
	e.verify("todo_v1", "Fix the login crash", 2*time.Hour)
	failPut := func(err error) {
		e.st.mu.Lock()
		e.st.failPut = err
		e.st.mu.Unlock()
	}
	stage := func() string {
		todoEdites := e.s.todos.Edit()
		defer todoEdites.Close()
		return todoEdites.Item("todo_v1").Stage
	}
	asked := askOf(e.s, "todo_v1").AskedAt.Format(timeKeyLayout)
	route := func(s *Service) int {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/todos/todo_v1/accept", strings.NewReader(`{"asked_at":"`+asked+`"}`)))
		return rec.Code
	}
	notAccepted := func(what string) {
		t.Helper()
		if a := askOf(e.s, "todo_v1"); a == nil || !a.AcceptedAt.IsZero() || stage() != "" {
			t.Fatalf("%s: an unsaved acceptance took: %+v, stage %q", what, a, stage())
		}
	}

	failPut(errors.New("database unavailable"))
	if ok, err := e.s.acceptTry(ctx, "todo_v1", ""); ok.taken || !errors.Is(err, errAcceptStore) {
		t.Fatalf("acceptTry with the save failing = %v, %v; want errAcceptStore", ok, err)
	}
	notAccepted("acceptTry")
	if code := route(e.s); code != http.StatusServiceUnavailable {
		t.Fatalf("the web button with the save failing: %d, want 503", code)
	}
	notAccepted("the web button")

	failPut(nil)
	if code := route(e.s); code != http.StatusOK || askOf(e.s, "todo_v1").AcceptedAt.IsZero() || stage() != "verify" {
		t.Fatalf("the web button once the store answers: %d, stage %q", code, stage())
	}

	st := &memStore{}
	at := time.Now().Add(-30 * time.Hour).UTC()
	if err := st.PutSetting(ctx, acceptanceKey, map[string]*acceptAsk{"todo_v1": {NoCard: true, AskedAt: at}}); err != nil {
		t.Fatal(err)
	}
	r := newBoardEnvOn(t, st)
	todoEditrs := r.s.todos.Edit()
	todoEditrs.Put("todo_v1", &Todo{ID: "todo_v1", Title: "Fix the login crash", Origin: "conv1"})
	todoEditrs.Close()
	asked = at.Format(timeKeyLayout)
	st.mu.Lock()
	st.failSetting = errors.New("database unavailable")
	st.mu.Unlock()
	if ok, err := r.s.acceptTryFromBrief(ctx, "todo_v1", asked); ok.taken || !errors.Is(err, errAcceptStore) {
		t.Fatalf("acceptTryFromBrief with the asks unreadable = %v, %v; want errAcceptStore", ok, err)
	}
	if code := route(r.s); code != http.StatusServiceUnavailable {
		t.Fatalf("the web button with the asks unreadable: %d, want 503", code)
	}
	st.mu.Lock()
	st.failSetting = nil
	st.mu.Unlock()
	if code := route(r.s); code != http.StatusOK || askOf(r.s, "todo_v1").AcceptedAt.IsZero() {
		t.Fatalf("the web button once the asks read: %d", code)
	}
}

func (s *Service) acceptTry(ctx context.Context, id, card string) (acceptResult, error) {
	s.taskActions.acquire(id)
	defer s.taskActions.release(id)
	return s.acceptTryAsDismissalLocked(ctx, id, card, time.Time{})
}
