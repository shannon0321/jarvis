package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type workQuestionFlowStore struct {
	*fleetMem
	work        *failingDeferredWorkStore
	askOutcomes chan string
}

func (s *workQuestionFlowStore) PutSessionWork(ctx context.Context, w managerstore.SessionWork) error {
	return s.work.PutSessionWork(ctx, w)
}
func (s *workQuestionFlowStore) SessionWorks(ctx context.Context, since time.Time) ([]managerstore.SessionWork, error) {
	return s.work.SessionWorks(ctx, since)
}
func (s *workQuestionFlowStore) PruneSessionWork(ctx context.Context, before time.Time) error {
	return s.work.PruneSessionWork(ctx, before)
}
func (s *workQuestionFlowStore) AddWorkEvent(ctx context.Context, e managerstore.WorkEvent) error {
	if err := s.work.AddWorkEvent(ctx, e); err != nil {
		return err
	}
	if e.Kind == askOutcomeEvent {
		id, _ := e.Detail["interaction"].(string)
		select {
		case s.askOutcomes <- id:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func (s *workQuestionFlowStore) WorkEvents(ctx context.Context, since time.Time) ([]managerstore.WorkEvent, error) {
	return s.work.WorkEvents(ctx, since)
}

func waitWorkQuestionDelivered(t *testing.T, s *Service, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.fleet.askMu.Lock()
		q := s.fleet.asked[id]
		done := q != nil && !q.ended.IsZero()
		s.fleet.askMu.Unlock()
		if done {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("owned question was not delivered to its owner")
}

// Delivery and the asynchronous InteractionResolved callback are independent.
// Wait for this answer's persisted event before restarting or finishing the test.
func waitWorkQuestionOutcome(t *testing.T, store *workQuestionFlowStore, id string) {
	t.Helper()
	select {
	case got := <-store.askOutcomes:
		if got != id {
			t.Fatalf("persisted outcome for %q, want %q", got, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the outcome for %q was not recorded", id)
	}
}

func TestWorkQuestionCancelAndPauseThroughPhoneLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name       string
		resolution proto.Resolution
	}{
		{"cancel", proto.Resolution{Cancel: true}},
		{"defer", proto.Resolution{Answers: map[string]string{"Continue now?": "Later"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &workQuestionFlowStore{
				fleetMem:    newFleetMem(),
				work:        &failingDeferredWorkStore{},
				askOutcomes: make(chan string, 1),
			}
			s, f, ix := deferredCardFixture(t, store)
			s.waitWorkEvents()
			ft := &fleetTest{t: t, s: s, f: f}
			s.askOnPhone([]proto.Interaction{ix})
			if pending := ft.waitPending(1); pending[0].ID != ix.ID || !pending[0].CanCancel {
				t.Fatalf("wrong pending card: %+v", pending)
			}
			resolveWorkQuestionHTTP(t, s, ix.ID, tc.resolution)
			waitWorkQuestionDelivered(t, s, ix.ID)
			waitWorkQuestionOutcome(t, store, ix.ID)
			ft.waitPending(0)
			status, outcome, err := store.InteractionOutcome(context.Background(), ix.ID)
			if err != nil || outcome == nil || outcome.Cancel != tc.resolution.Cancel {
				t.Fatalf("history outcome: %s %+v %v", status, outcome, err)
			}
			if tc.resolution.Cancel && (status != "cancelled" || len(outcome.Answers) != 0) {
				t.Fatalf("cancellation wrote an answer: %s %+v", status, outcome)
			}
			if !tc.resolution.Cancel && (status != "resolved" || outcome.Answers["Continue now?"] != "Later") {
				t.Fatalf("pause answer not recorded: %s %+v", status, outcome)
			}
			if !entryOf(t, s, "s1").Work.Deferred || len(f.sentToAgents()) != 0 {
				t.Fatal("phone response did not finalize without replying")
			}
			s.askOnPhone(nil)
			// A stale snapshot must replay the stored outcome to Action, not recreate pending UI.
			s.askOnPhone([]proto.Interaction{ix})
			waitWorkQuestionDelivered(t, s, ix.ID)
			ft.waitPending(0)
			s.askOnPhone(nil)
			s = newServiceOn(t, f, store)
			s.workTick(context.Background(), time.Now())
			if len(s.workCards()) != 0 {
				t.Fatal("restart restored finalized work card")
			}
			s.askOnPhone([]proto.Interaction{ix})
			waitWorkQuestionDelivered(t, s, ix.ID)
			if len(s.pendingInteractions()) != 0 {
				t.Fatal("restart replay reopened old question")
			}
			s.askOnPhone(nil)
			c := stopped("s1", "Continue now?")
			c.UpdatedAt = time.Now().UTC()
			f.setSessions("box", c)
			seedWorkCard(t, s, c, "Continue", []proto.Question{{
				Question: "Continue now?",
				Options:  []proto.QuestionOption{{Label: "Continue"}, {Label: "Later"}},
			}})
			cards := s.workCards()
			if len(cards) != 1 || cards[0].ID == ix.ID {
				t.Fatal("new turn's question was swallowed")
			}
			s.askOnPhone(cards)
			ft.s = s
			ft.waitPending(1)
			resolveWorkQuestionHTTP(t, s, cards[0].ID, proto.Resolution{Answers: map[string]string{"Continue now?": "Continue"}})
			waitWorkQuestionDelivered(t, s, cards[0].ID)
			waitWorkQuestionOutcome(t, store, cards[0].ID)
			if len(f.sentToAgents()) != 1 {
				t.Fatal("normal answer did not reach the agent exactly once")
			}
			s.askOnPhone(nil)
		})
	}
}

func resolveWorkQuestionHTTP(t *testing.T, s *Service, id string, resolution proto.Resolution) {
	t.Helper()
	body, err := json.Marshal(resolution)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/interactions/"+id+"/resolve", bytes.NewReader(body))
	response := httptest.NewRecorder()
	s.fleetHandler(http.NotFoundHandler()).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("resolve HTTP %d: %s", response.Code, response.Body.String())
	}
}

func TestClaudeDesktopTriageUsesSendAndWithdrawsReadOnlyCards(t *testing.T) {
	ctx := context.Background()
	s, f := workService(t)
	c := stopped("desktop", "Run the second experiment or resume the earlier run?")
	c.SourceKind, c.UpdatedAt = "claude_desktop", time.Now().UTC()
	c.Capabilities = &proto.SessionCapabilities{Read: true, Send: true}
	f.setSessions("box", c)
	qs := []proto.Question{{
		Question: "Run the second experiment or resume the earlier run?",
		Options:  []proto.QuestionOption{{Label: "Run the second experiment"}, {Label: "Resume the earlier run"}},
	}}
	seedWorkCard(t, s, c, "Next step", qs)
	cards := s.workCards()
	if len(cards) != 1 {
		t.Fatalf("writable Desktop got %d cards", len(cards))
	}
	q := cards[0].Questions[0]
	if mine, err := s.workAnswer(ctx, cards[0].ID, proto.Resolution{Answers: map[string]string{q.Question: q.Options[0].Label}}); !mine || err != nil {
		t.Fatalf("answer went astray: handled=%v, err=%v", mine, err)
	}
	if got := f.sentToAgents(); len(got) != 1 {
		t.Fatalf("session.send called %d times", len(got))
	}
	c.UpdatedAt = c.UpdatedAt.Add(3 * time.Second)
	f.setSessions("box", c)
	seedWorkCard(t, s, c, "Next step", qs)
	if len(s.workCards()) != 1 {
		t.Fatal("new turn did not open a card")
	}
	c.Capabilities = &proto.SessionCapabilities{Read: true}
	f.setSessions("box", c)
	s.cardTick(ctx, s.newWorkView(ctx), [2]string{"box", c.SessionID}, c.UpdatedAt)
	entry, _ := s.workEntry([2]string{"box", c.SessionID})
	if len(s.workCards()) != 0 || entry.InteractionID != "" || entry.Work.InteractionID != "" {
		t.Fatalf("read-only Desktop retained its card: %+v", entry)
	}
	c.UpdatedAt = c.UpdatedAt.Add(3 * time.Second)
	f.setSessions("box", c)
	triage(t, s, c.SessionID)
	if len(s.workCards()) != 0 {
		t.Fatal("read-only Desktop generated a new card")
	}
}
