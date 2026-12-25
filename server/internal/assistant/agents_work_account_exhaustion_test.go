package assistant

import (
	"context"
	"testing"
	"time"
)

func TestAccountExhaustionDoesNotAutoContinueByDefault(t *testing.T) {
	for _, errText := range []string{
		"API Error: 503 no other eligible account",
		"API Error: 503 no eligible upstream account",
		"API Error: 503 upstream attempt budget is exhausted",
		"API Error: 503 no eligible upstream",
	} {
		t.Run(errText, func(t *testing.T) {
			s, f := transientService(t)
			f.setSessions("box", apiErrorTurn("s1", errText))
			triage(t, s, "s1")

			if e, ok := s.workEntry([2]string{"box", "s1"}); ok && (e.WakeAt != nil || e.Work.WakeAt != nil) {
				t.Fatalf("account exhaustion scheduled an automatic continuation: %+v", e)
			}
			s.workTick(context.Background(), time.Now().Add(time.Hour))
			if got := f.sentToAgents(); len(got) != 0 {
				t.Fatalf("account exhaustion automatically continued: %v", got)
			}
		})
	}
}
