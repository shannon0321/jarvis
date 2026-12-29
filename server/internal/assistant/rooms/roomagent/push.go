package roomagent

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	// pushAfter is how long a colleague's line waits to be read before it is pushed: an app that shows the chat reads
	// it at once.
	pushAfter = 5 * time.Second
	pushRunes = 200
)

// Notify is rooms.Dependencies.Notify: the push of a line a colleague wrote themselves, unless the owner reads it
// meanwhile.
func (d *Domain) Notify(ctx context.Context, room rooms.Room, line assistantwire.RoomLine) {
	var body assistantwire.RoomSaidBody
	if err := json.Unmarshal(line.Body, &body); err != nil {
		return
	}
	d.deps.Spawn(func() {
		select {
		case <-ctx.Done():
			return
		case <-d.deps.Clock.After(pushAfter):
		}
		if page, err := d.deps.Rooms().Read(ctx, room.ID, 0); err == nil && page.Room.Unread == 0 {
			return // the owner has the chat open and has read it
		}
		name := other(room).Name
		if i := slices.IndexFunc(room.Others, func(p assistantwire.RoomPerson) bool { return p.Side == line.Side }); i >= 0 {
			name = room.Others[i].Name
		}
		title, subtitle := name, i18n.T(d.deps.Lang(ctx), "assistant-roomagent.push_subtitle")
		if room.Group() {
			title, subtitle = room.Name, name
		}
		n := assistantwire.Notification{Title: title, Subtitle: subtitle, Body: textfmt.Clip(textfmt.OneLine(body.Text), pushRunes),
			Attention: assistantwire.AttentionFYI}
		if room.Session != "" {
			n.SessionID, n.DeviceID = room.Session, d.deps.Machine(ctx, room.Session)
		}
		d.deps.Push(ctx, n)
	})
}
