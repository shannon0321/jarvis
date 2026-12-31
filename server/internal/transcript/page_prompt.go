package transcript

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const VisibleExchangePageLimit = 512

// IsVisibleExchange identifies a top-level input in the conversation view.
// Persona's supervision rounds remain exchanges even if their input was queued.
func IsVisibleExchange(it proto.Item) bool {
	return prompts.IsExchangeInput(it, func(text string) bool {
		text = dropTagged(ViewErrorsRe, "<persona-view-errors", StripHiddenContext(text))
		return strings.TrimSpace(text) != ""
	})
}

// VisibleExchangeStart returns the start of a bounded suffix and the number of
// exchanges it contains. Multiple blocks from the same sequence stay together.
func VisibleExchangeStart(items []proto.Item, turns int) (start, seen int) {
	return proto.ExchangeStart(items, min(turns, 10), VisibleExchangePageLimit, IsVisibleExchange)
}

// IsPagePrompt shares PageTurns' user-question boundary with durable history readers.
func IsPagePrompt(it proto.Item) bool { return pagePrompt(it) }

// pagePrompt counts a user question, not a model turn awakened by Persona. The
// hub adds injected metadata after paging, so older transcripts need the same
// template recognition here. Explicit user/session provenance protects quoted
// notification text from being mistaken for an injected prompt.
func pagePrompt(it proto.Item) bool {
	return it.Role == "user" && it.Kind == proto.KindText && !it.Queued && !it.Wake && prompts.TranscriptInjection(it) == nil
}

// IsRoomInput identifies a shared chat by its delivery source.
func IsRoomInput(it proto.Item) bool {
	source := prompts.ItemSource(it)
	return source != nil && source.Kind == proto.SourceRoom
}

// ReplyText preserves a room's terminal receipt when a model generates
// only an input frame. An empty item would leave that delivery pending.
func ReplyText(text string, room bool) (string, bool) {
	visible, echoed := textfmt.CutPromptEcho(text)
	if room && echoed && visible == "" {
		return prompts.RoomSilent, true
	}
	return visible, echoed
}
