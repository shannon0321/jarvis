package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// #10527: an external-event park stored with the worker's existing pending owner prompt (its interaction id) is shown
// as that one owner ask. No wait can name one now; the view still reads what was stored.
const parkOwnerInteractionID = "ix_read_only_permission"

// parkLinkedToInteraction stores the park of an outside event that names the worker's pending owner prompt: the
// evidence an older hub verified and recorded, which the to-do's view still reads.
func parkLinkedToInteraction(t *testing.T, s *Service, id, interactionID string) {
	t.Helper()
	p := storedPark(t, map[string]any{"kind": "external_event", "next_actor": "external", "target": "reviewer-a",
		"url": "https://example.org/checks/42", "wake": "The owner answers the pending prompt", "interaction_id": interactionID})
	p.WaitingOn = parkExternalEvent
	parkStored(t, s, id, p)
}

func parkOwnerPrompt() proto.Interaction {
	now := time.Now().UTC()
	deadline := now.Add(6 * time.Hour)
	return proto.Interaction{
		ID: parkOwnerInteractionID, MachineID: "box", SessionID: "s1", Kind: proto.IxQuestion,
		ToolName: "AskUserQuestion", CreatedAt: now.Add(-5 * time.Minute), ExpiresAt: now.Add(2 * time.Hour),
		Questions: []proto.Question{{
			Question: "Allow read-only access to the connector?",
			Options:  []proto.QuestionOption{{Label: "Allow read-only"}, {Label: "Later", Action: proto.QuestionOptionDefer}},
		}},
		Delegate: &proto.Delegate{What: "Read-only connector preflight", Deadline: &deadline},
	}
}

func releaseParkWorker(t *testing.T, s *Service, id string) {
	t.Helper()
	if err := s.releaseStoppedAgents(context.Background(), id, []TodoAgent{{MachineID: "box", SessionID: "s1"}}); err != nil {
		t.Fatal(err)
	}
}

func listedParkEvidence(t *testing.T, s *Service, id string) (map[string]any, map[string]any) {
	t.Helper()
	listed := listedTodos(t, s)[id]
	sup, _ := listed["supervision"].(map[string]any)
	parked, _ := sup["parked"].(map[string]any)
	evidence, _ := parked["evidence"].(map[string]any)
	view, _ := listed["view"].(map[string]any)
	return evidence, view
}

func requireOneOwnerInteraction(t *testing.T, view map[string]any, interactionID string) {
	t.Helper()
	if view["section"] != "needs_you" || view["reason"] != "agent_asks" {
		t.Fatalf("the linked park is not in the owner-decision flow: %v", view)
	}
	asks, _ := view["asks"].([]any)
	if len(asks) != 1 {
		t.Fatalf("owner asks = %v, want exactly the existing prompt", asks)
	}
	ask, _ := asks[0].(map[string]any)
	if ask["interaction"] != interactionID || ask["home"] != "run" {
		t.Fatalf("owner ask = %v, want the existing interaction %q", ask, interactionID)
	}
}

func TestParkedLinkedInteractionIsOneOwnerAskAndResolvesThroughTheExistingPath(t *testing.T) {
	store := todoTestDB(t)
	s, f, todo := newSupervisedServiceOn(t, store)
	ix := parkOwnerPrompt()
	putPending(s, &pending{ix: ix, done: make(chan proto.Resolution, 1), told: true})
	s.record(ix)
	releaseParkWorker(t, s, todo.ID)
	parkLinkedToInteraction(t, s, todo.ID, ix.ID)
	_, view := listedParkEvidence(t, s, todo.ID)
	requireOneOwnerInteraction(t, view, ix.ID)
	if got := s.pendingInteractions(); len(got) != 1 || got[0].ID != ix.ID {
		t.Fatalf("the existing prompt was duplicated or replaced: %+v", got)
	}
	pending, ok := s.pendingIx(ix.ID)
	if !ok || len(pending.Questions) != 1 || len(pending.Questions[0].Options) != 2 ||
		pending.Questions[0].Options[1].Action != proto.QuestionOptionDefer || pending.Delegate == nil ||
		pending.Delegate.Deadline == nil || !pending.Delegate.Deadline.Equal(*ix.Delegate.Deadline) {
		t.Fatalf("the explicit defer choice or its schedule changed: %+v", pending)
	}

	sends := len(sentToAgent(f))
	body, _ := json.Marshal(map[string]any{"answers": map[string]string{ix.Questions[0].Question: "Later"}})
	rec := httptest.NewRecorder()
	s.fleetHandler(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/interactions/"+ix.ID+"/resolve", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("answering the linked prompt through its existing route: %d %s", rec.Code, rec.Body.String())
	}
	status, resolution, err := store.InteractionOutcome(context.Background(), ix.ID)
	if err != nil || status != "resolved" || resolution == nil || resolution.Answers[ix.Questions[0].Question] != "Later" {
		t.Fatalf("the exact interaction was not resolved once: status=%q resolution=%+v err=%v", status, resolution, err)
	}
	if len(sentToAgent(f)) != sends {
		t.Fatal("resolving the existing prompt generated a duplicate Agent send")
	}
	_, view = listedParkEvidence(t, s, todo.ID)
	asks, _ := view["asks"].([]any)
	if view["section"] != "waiting" || view["reason"] != "parked" || len(asks) != 0 {
		t.Fatalf("the resolved prompt stayed actionable or discarded the park fallback: %v", view)
	}
}

// storedPark is a park of the given evidence as an older hub stored it, waiting on someone else for 3 days.
func storedPark(t *testing.T, evidence map[string]any) Parked {
	t.Helper()
	raw, _ := json.Marshal(evidence)
	var e ParkEvidence
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	return Parked{Reason: "Waiting for the named reviewer to reply", Until: time.Now().UTC().Add(72 * time.Hour), WaitingOn: parkSomeoneElse, Evidence: &e}
}

// parkStored records park p on to-do id as a review of the main conversation does: the way a state an older hub stored
// is built, since no wait can say what p says any more.
func parkStored(t *testing.T, s *Service, id string, p Parked) {
	t.Helper()
	if _, _, err := s.updateSupervision(t.Context(), id, func(v *Supervision) bool {
		v.State = reviewParked
		v.Reviews = append(v.Reviews, TaskReview{At: time.Now(), Verdict: reviewParked, Reason: p.Reason, Until: p.Until,
			WaitingOn: p.WaitingOn, Evidence: p.Evidence, Parks: 1})
		return true
	}); err != nil {
		t.Fatalf("park %s: %v", id, err)
	}
}
