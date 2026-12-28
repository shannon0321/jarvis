package roomagent

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

const (
	// lookFor is how long the look may take; the line's own five seconds are the longest it waits.
	lookFor = 4 * time.Second
	// lookTokens leaves room for a model that thinks before its one word.
	lookTokens = 64
)

// Judge is rooms.Dependencies.Judge: a small model's look at the owner's line before it leaves. Anything but a clear
// "meant for the assistant" or "private" lets it go.
func (d *Domain) Judge(ctx context.Context, draft rooms.Draft) rooms.Slip {
	ctx, cancel := context.WithTimeout(ctx, lookFor)
	defer cancel()
	before := make([]prompts.RoomLine, 0, len(draft.Before))
	for _, l := range draft.Before {
		before = append(before, d.line(ctx, draft.Room, l))
	}
	who := people(draft.Room)
	answer, err := d.deps.Model().Complete(ctx, prompts.RenderRoomLook(who), prompts.RenderRoomDraft(who.Owner, before, draft.Text), lookTokens)
	if err != nil {
		d.deps.Logf("rooms: the look at a line: %v", err)
		return rooms.Fine
	}
	words := strings.FieldsFunc(strings.ToLower(answer), func(r rune) bool { return !unicode.IsLetter(r) })
	if len(words) == 0 {
		return rooms.Fine
	}
	switch words[0] {
	case "assistant":
		return rooms.ForAssistant
	case "private":
		return rooms.Private
	}
	return rooms.Fine
}
