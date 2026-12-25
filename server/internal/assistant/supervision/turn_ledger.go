package supervision

import (
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// TurnLook is the row of a task's last agent as the turn sweep last looked at it: it looks again when the row moved. A
// row moved when its status changed or its transcript was written to. Rev says the latter (the transcript's size, or
// the runtime's own revision: proto.Session.Rev changes whenever the transcript does), so the row's time is left out
// where there is one: a node's lists can carry a later UpdatedAt for a transcript that did not change (its metadata
// is read up to a few seconds late, and a list that only says sizes moved leaves the time as it was). A row with no
// Rev has only its time to go by.
type TurnLook struct {
	Machine, Session, Status string
	Rev                      int64
	UpdatedAt                time.Time
}

// LookOf is row c as the turn sweep looks at it (TurnLook).
func LookOf(c proto.Session) TurnLook {
	look := TurnLook{Machine: c.MachineID, Session: c.SessionID, Status: c.Status, Rev: c.Rev}
	if c.Rev == 0 {
		look.UpdatedAt = c.UpdatedAt
	}
	return look
}

// RetryIn is how long after its n-th look that could not finish a row is looked at again: the next tick, then base
// doubled each time, most at most.
func RetryIn(n int, base, most time.Duration) time.Duration {
	if n <= 1 {
		return 0
	}
	d := base
	for i := 2; i < n && d < most; i++ {
		d *= 2
	}
	return min(d, most)
}

// TurnOpen is the id of the item that opens the turn in items (a session's last turn as its node pages it, from the
// user's prompt on); "" when the page does not begin with one.
func TurnOpen(items []proto.Item) string {
	if len(items) == 0 || items[0].Role != "user" {
		return ""
	}
	return items[0].ID
}

// TurnReceiptID is the feed id of the done receipt of todo's turn key in machine's session: one id for one turn of
// one session, so that the receipt is written once whichever path writes it, before or after a restart. "" for a
// turn with no name.
func TurnReceiptID(todo, machine, session, key string) string {
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(todo + "\x00" + machine + "\x00" + session + "\x00" + key))
	return "feed_turn_" + hex.EncodeToString(sum[:10])
}
