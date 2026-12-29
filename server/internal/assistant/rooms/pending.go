package rooms

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Pending reports that the words of line still wait for the owner and would count when sent: its chat is open, and an
// answer's question is still open.
func (d *Domain) Pending(ctx context.Context, line string) (bool, error) {
	st := d.store()
	if st == nil {
		return false, errNoStore
	}
	l, found, err := st.Line(ctx, line)
	if err != nil || !found || l.Held != assistantwire.RoomHeldOwner {
		return false, err
	}
	r, found, err := st.Room(ctx, l.Room)
	if err != nil || !found || r.Removed != nil || state(r) != assistantwire.RoomStateOpen {
		return false, err
	}
	if l.Kind != assistantwire.RoomKindAnswer {
		return true, nil
	}
	lines, err := st.Questions(ctx, l.Room)
	if err != nil {
		return false, err
	}
	q := find(questions(lines, r.People), answerBody(l).Ask)
	return q != nil && q.closed == nil, nil
}
