package assistant

import (
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
)

// #10400: the relay rate queues instead of refusing, the owner's verified words don't count, and loops are cut by
// round trips rather than by a small per-pair count.

// fillRate counts n messages from → to now, as n sends that went.
func fillRate(t *testing.T, s *Service, from, to string, n int) {
	t.Helper()
	for i := range n {
		if _, err := s.relayAdmit(conversation.RelayRoute{}, from, to, time.Now()); err != nil {
			t.Fatalf("message %d of the fill: %v", i+1, err)
		}
	}
}

// One-way messages go up to the loose cap without a refusal; past it a queue route waits, any other is refused.
func TestRelayOneWayWithinTheLooseCap(t *testing.T) {
	const pairLimit, queueLimit = 20, 5
	s := newTestService(t, newFakeHub())
	fillRate(t, s, "a", "b", pairLimit)
	if _, err := s.relayAdmit(conversation.RelayRoute{}, "a", "b", time.Now()); err == nil || !strings.Contains(err.Error(), "messages to that conversation") {
		t.Fatalf("past the cap on a route that does not queue: %v", err)
	}
	now := time.Now()
	a, err := s.relayAdmit(conversation.RelayRoute{Queue: true}, "a", "b", now)
	if err != nil || !a.Due.After(now) || a.Due.After(now.Add(conversation.RelayWindow+time.Second)) {
		t.Fatalf("past the cap on a queue route: %+v, %v (want a due time within the window)", a, err)
	}
	for i := 1; i < queueLimit; i++ {
		s.queueRelay("b", relayMsg{From: "a", Tool: "conversation_send", Text: "waits", At: now.UTC(), Due: a.Due.Add(time.Duration(i) * time.Second)})
	}
	s.queueRelay("b", relayMsg{From: "a", Tool: "conversation_send", Text: "waits", At: now.UTC(), Due: a.Due})
	if _, err := s.relayAdmit(conversation.RelayRoute{Queue: true}, "a", "b", now); err == nil || !strings.Contains(err.Error(), "already wait for the rate") {
		t.Fatalf("past the queue's limit: %v", err)
	}
}
