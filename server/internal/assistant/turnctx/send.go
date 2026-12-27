package turnctx

import (
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// OfSend is the input a message of Persona's into a conversation is: id its intent id, source its message source (nil:
// none), text what it says. A supervision round's is Supervision; a routine's, a scheduled task's and a follow-up's
// Schedule, but a follow-up that only continues earlier work (a usage limit that reset, a wake-up) Wake; another
// conversation's Relay; anything else (a task's notice, a meeting's batch) System.
func OfSend(id string, source *proto.MessageSource, text string) Input {
	in := Input{ID: id, Origin: System}
	if source != nil {
		in.Kind, in.Title = source.Kind, source.Title
		if source.IsRollover() {
			in.Origin, in.Kind = Rollover, proto.SourceRollover
			return in
		}
		switch source.Kind {
		case proto.SourceSupervision:
			in.Origin = Supervision
		case proto.SourcePatrol, proto.SourceScheduledTask:
			in.Origin = Schedule
		case proto.SourceFollowup:
			in.Origin = Schedule
			if continues(text) {
				in.Origin = Wake
			}
		case proto.SourceConversation:
			in.Origin = Relay
		}
		if in.Origin == Schedule {
			in.ScheduleRunID = source.ScheduleRunID
		}
		return in
	}
	if injected := prompts.ParseInjected(text); injected != nil {
		in.Kind, in.Title = string(injected.Kind), injected.Title
		if continues(text) {
			in.Origin = Wake
		}
	}
	return in
}

// continues: text is Persona continuing earlier work (a usage limit that reset, a wake-up), not new work.
func continues(text string) bool {
	in := prompts.ParseInjected(text)
	return in != nil && (in.State == "limit_continue" || in.State == "wake")
}

// OfOwner is the owner's own message id (the app's client_msg_id) saying text.
func OfOwner(id, text string) Input {
	return Input{ID: id, Origin: Owner, Owner: &OwnerInput{MessageID: id, Text: text}}
}

// CausalInput classifies an individual input. A relayed quote of the owner or
// the book's aggregate ByOwner status cannot elevate a turn's trust.
func (in Input) CausalInput() hookwire.CausalContext {
	switch {
	case in.Kind == proto.SourceInbox:
		return hookwire.CausalContext{RootID: in.ID, Trust: hookwire.TrustExternalUntrusted}
	case in.Origin == Owner && in.Owner != nil && in.Owner.Conversation == "":
		return hookwire.CausalContext{RootID: "own:" + in.ID, Trust: hookwire.TrustOwner}
	default:
		return hookwire.CausalContext{RootID: "sys:" + in.ID, Trust: hookwire.TrustInternal}
	}
}

// LocalOwnerInputs excludes relayed owner inputs, whose uploads belong to a different conversation.
func LocalOwnerInputs(t TurnContext, self string) []OwnerInput {
	if t.Conversation != self {
		return nil
	}
	var local []OwnerInput
	for _, in := range t.Owner {
		if in.Conversation == "" {
			local = append(local, in)
		}
	}
	return local
}

// NativeAgyOwnerText reads the latest native input boundary. Local CLI inputs use USER_EXPLICIT
// but go directly to the agy server, so there is no hub message for the turn book. A
// checkpoint belongs to the same input. An injected prompt, task wake or newer turn does not.
func NativeAgyOwnerText(items []proto.Item) string {
	turn := ""
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Wake {
			return ""
		}
		if f := it.Facets; f != nil && f.Native != nil && f.Native.Agent == "agy" && f.TurnID != "" {
			if turn == "" {
				turn = f.TurnID
			}
			if f.TurnID != turn {
				return ""
			}
			if f.Native.Type == "USER_INPUT" && it.Role == "user" && it.Kind == proto.KindText {
				if f.Input != nil && f.Input.Via == proto.InputViaTyped && prompts.ItemSource(it) == nil {
					return it.Text
				}
				return ""
			}
		}
	}
	return ""
}
