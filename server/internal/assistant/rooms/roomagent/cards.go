package roomagent

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// TodosChanged writes the cards of the chats' to-dos that read differently now. A card that reads as before writes
// nothing.
func (d *Domain) TodosChanged() { d.run(&d.cards, d.writeCards) }

// CardGone takes the card of to-do todo out of chat room: the to-do was deleted, or moved to another chat.
func (d *Domain) CardGone(room, todo string) {
	d.mu.Lock()
	d.gone = append(d.gone, rooms.Card{Room: room, Todo: todo, State: assistantwire.RoomCardGone})
	d.mu.Unlock()
	d.TodosChanged()
}

func (d *Domain) writeCards(ctx context.Context) {
	cards, _ := d.deps.Todos.Cards(ctx) // none while the to-dos are not read
	for _, c := range cards {
		if d.written[c.Todo] != c && d.write(ctx, c) {
			d.written[c.Todo] = c
		}
	}
	// After the cards read above, which may still hold one of these.
	d.mu.Lock()
	gone := d.gone
	d.gone = nil
	d.mu.Unlock()
	for _, c := range gone {
		if !d.write(ctx, c) {
			d.mu.Lock()
			d.gone = append(d.gone, c) // with the next change
			d.mu.Unlock()
		} else if d.written[c.Todo].Room == c.Room {
			delete(d.written, c.Todo)
		}
	}
}

// write puts c into its chat; false when it has to be tried again.
func (d *Domain) write(ctx context.Context, c rooms.Card) bool {
	err := d.deps.Rooms().Task(ctx, c)
	if err != nil && rooms.CodeOf(err) != assistantwire.CodeRoomUnknown {
		d.deps.Logf("rooms: card of %s: %v", c.Todo, err)
		return false
	}
	return true
}
