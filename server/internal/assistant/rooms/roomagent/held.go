package roomagent

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The words the assistant held for the owner: a chat has at most one card waiting, and the press on it releases that
// line and no other.

// card is the owner's card for line of chat room, in the owner's language.
func (d *Domain) card(ctx context.Context, room rooms.Room, line, text string) Held {
	lang := d.deps.Lang(ctx)
	name := i18n.Args{"name": i18n.Verbatim(other(room).Name)}
	return Held{Room: room.ID, Line: line, Text: text, Readers: readers(room),
		Title: i18n.T(lang, "assistant-roomagent.release_title", name),
		Send:  i18n.T(lang, "assistant-roomagent.release_send"),
		Keep:  i18n.T(lang, "assistant-roomagent.release_keep")}
}

// Card is the card of held words as it reads now; false when their chat is gone.
func (d *Domain) Card(ctx context.Context, room, line, text string) (Held, bool, error) {
	page, err := d.deps.Rooms().Read(ctx, room, 0)
	switch {
	case rooms.CodeOf(err) == assistantwire.CodeRoomUnknown:
		return Held{}, false, nil
	case err != nil:
		return Held{}, false, err
	}
	return d.card(ctx, page.Room, line, text), true, nil
}

// ask raises the owner's card for line of chat room.
func (d *Domain) ask(ctx context.Context, room rooms.Room, line, text string) error {
	err := d.deps.Decisions.Ask(ctx, d.card(ctx, room, line, text))
	d.mu.Lock()
	d.asked++
	d.quiet = false
	d.mu.Unlock()
	return err
}

// takeBack withdraws the chat's card that still waits, with its words: a new draft replaces it.
func (d *Domain) takeBack(ctx context.Context, room string) (replaced bool) {
	held, err := d.deps.Decisions.Held(ctx)
	if err != nil {
		d.deps.Logf("rooms: cards: %v", err)
		return false
	}
	for _, h := range held {
		if h.Room != room {
			continue
		}
		d.withdraw(ctx, h)
		if err := d.deps.Rooms().Drop(ctx, h.Line); err != nil {
			d.deps.Logf("rooms: drop %s: %v", h.Line, err)
		}
		replaced = true
	}
	return replaced
}

func (d *Domain) withdraw(ctx context.Context, h Held) {
	if err := d.deps.Decisions.Withdraw(ctx, h); err != nil {
		d.deps.Logf("rooms: withdraw the card of %s: %v", h.Line, err)
	}
}

// Changed is told that the chats read differently: a card whose words have left, were taken back, or whose chat ended
// goes.
func (d *Domain) Changed() {
	d.mu.Lock()
	d.changes++
	clear(d.told) // what the chats read may differ: they are told anew at the next list
	quiet := d.quiet
	d.mu.Unlock()
	if !quiet {
		d.run(&d.held, d.reconcile)
	}
}

func (d *Domain) reconcile(ctx context.Context) {
	d.mu.Lock()
	asked := d.asked
	d.mu.Unlock()
	held, err := d.deps.Decisions.Held(ctx)
	if err != nil {
		d.deps.Logf("rooms: cards: %v", err)
		return
	}
	if len(held) == 0 {
		d.mu.Lock()
		d.quiet = d.asked == asked
		d.mu.Unlock()
		return
	}
	for _, h := range held {
		page, err := d.deps.Rooms().Read(ctx, h.Room, 0)
		switch {
		case rooms.CodeOf(err) == assistantwire.CodeRoomUnknown:
		case err != nil:
			d.deps.Logf("rooms: %s: %v", h.Room, err)
			continue
		case page.Room.State == assistantwire.RoomStateOpen && slices.ContainsFunc(page.Lines, func(l rooms.LineOf) bool {
			return l.ID == h.Line && l.Held == assistantwire.RoomHeldOwner
		}):
			continue
		}
		d.withdraw(ctx, h)
	}
}

// Release sends the words a card's press released. A line that left already, or is not there to leave, is settled.
func (d *Domain) Release(ctx context.Context, line string) error {
	return settled(d.deps.Rooms().Release(ctx, line))
}

// Drop takes back the words a card's press kept.
func (d *Domain) Drop(ctx context.Context, line string) error {
	return settled(d.deps.Rooms().Drop(ctx, line))
}

func settled(err error) error {
	switch rooms.CodeOf(err) {
	case assistantwire.CodeRoomUnknown, assistantwire.CodeRoomClosed, assistantwire.CodeRoomLineSent:
		return nil
	}
	return err
}
