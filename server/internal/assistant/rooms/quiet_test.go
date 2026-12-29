package rooms_test

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
)

// plans reads the timers that are set until one of least to most, and fails when none comes.
func plans(t *testing.T, armed <-chan time.Duration, least, most time.Duration) {
	t.Helper()
	for guard := time.After(5 * time.Second); ; {
		select {
		case d := <-armed:
			if d >= least && d <= most {
				return
			}
		case <-guard:
			t.Fatalf("the loop planned nothing from %s to %s", least, most)
		}
	}
}

// A question is over at its time while nothing else happens in its chat: asked by the host's own assistant, or arriving
// from a member's, it has the host's loop plan its end.
func TestAQuestionRunsOutInAQuietChat(t *testing.T) {
	t.Parallel()
	for name, asker := range map[string]func(*party) *roomstest.Side{
		"the host's assistant asks": func(p *party) *roomstest.Side { return p.alice },
		"a member's assistant asks": func(p *party) *roomstest.Side { return p.bob },
	} {
		t.Run(name, func(t *testing.T) {
			p := five(t)
			p.alice.Invite() // an open invitation, so that the loop waits for its end, a day from now
			armed := p.n.Clock.Armed()
			runs(t, p.alice)
			plans(t, armed, 23*time.Hour, 24*time.Hour)
			asked := p.ask(asker(p), rooms.Asking{Question: "Who takes the call?", Hours: 1})
			plans(t, armed, 50*time.Minute, time.Hour)
			p.n.Advance(2 * time.Hour)
			plans(t, armed, 20*time.Hour, 24*time.Hour) // the loop has looked again and waits for the invitation's end
			if state := p.asked(p.alice, asked.Question.Line); !state.Over || state.Agreed || len(state.Missing) != 4-len(state.Answers) {
				t.Fatalf("after its time: %+v", state)
			}
		})
	}
}
