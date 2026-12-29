package roomagent

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The words the assistant held for the owner: a chat has at most one card waiting per slot, and the press on it
// releases that line and no other.

// card is the owner's card for line of chat room, in the owner's language.
func (d *Domain) card(ctx context.Context, room rooms.Room, line, text, slot string) Held {
	lang := d.deps.Lang(ctx)
	title := i18n.T(lang, "assistant-roomagent.release_title", i18n.Args{"name": i18n.Verbatim(other(room).Name)})
	if room.Group() {
		title = i18n.T(lang, "assistant-roomagent.release_title_group",
			i18n.Args{"name": i18n.Verbatim(room.Name), "count": len(room.Others)})
	}
	if d.deps.Guard(text) != "" {
		return Held{Room: room.ID, Line: line, Text: text, Slot: slot, Title: i18n.T(lang, "assistant-roomagent.private_reply"), Keep: i18n.T(lang, "assistant-roomagent.release_keep")}
	}
	return Held{Room: room.ID, Line: line, Text: text, Slot: slot, Readers: readers(room), Title: title,
		Send: i18n.T(lang, "assistant-roomagent.release_send"),
		Keep: i18n.T(lang, "assistant-roomagent.release_keep")}
}

// Card is h's card as it reads now; false when its chat is gone.
func (d *Domain) Card(ctx context.Context, h Held) (Held, bool, error) {
	page, err := d.deps.Rooms().Read(ctx, h.Room, 0)
	switch {
	case rooms.CodeOf(err) == assistantwire.CodeRoomUnknown:
		return Held{}, false, nil
	case err != nil:
		return Held{}, false, err
	}
	return d.card(ctx, page.Room, h.Line, h.Text, h.Slot), true, nil
}

// ask raises the owner's card for line of chat room.
func (d *Domain) ask(ctx context.Context, room rooms.Room, line, text, slot string) error {
	err := d.deps.Decisions.Ask(ctx, d.card(ctx, room, line, text, slot))
	d.mu.Lock()
	d.asked++
	d.quiet = false
	d.mu.Unlock()
	return err
}

// takeBack withdraws the chat's card of slot that still waits, with its words: a new draft replaces it.
func (d *Domain) takeBack(ctx context.Context, room, slot string) (replaced bool) {
	held, err := d.deps.Decisions.Held(ctx)
	if err != nil {
		d.deps.Logf("rooms: cards: %v", err)
		return false
	}
	for _, h := range held {
		if h.Room != room || h.Slot != slot {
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

// Changed is told that the chats read differently: a card whose words have left, were taken back, whose chat ended or
// whose question is over goes.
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
		waits, err := d.deps.Rooms().Pending(ctx, h.Line)
		switch {
		case err != nil:
			d.deps.Logf("rooms: %s: %v", h.Room, err)
		case !waits:
			d.withdraw(ctx, h)
		}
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
