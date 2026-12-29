package rooms_test

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
)

// A turn that ends while Tell is still answering that the conversation is busy is not lost: what waited goes in at once.
func TestATurnThatEndsWhileTellAnswersIsNotLost(t *testing.T) {
	n, alice, bob, room := pair(t)
	var told []rooms.Turn
	bob.Tell = func(turn rooms.Turn) (string, error) {
		told = append(told, turn)
		if len(told) == 1 {
			bob.Domain.Free(turn.Session) // the turn it was busy with ends before the answer is read
			return "", rooms.ErrBusy
		}
		return turn.Session, nil
	}
	say(t, n, alice, bob, room, "@Kira Are you there?")
	if len(told) != 2 || told[1].Call.ID == "" {
		t.Fatalf("told %d time(s): %+v", len(told), told)
	}
}
