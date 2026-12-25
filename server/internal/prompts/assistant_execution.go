package prompts

import "github.com/shannon0321/jarvis/server/internal/proto"

func RenderExecutionNotice(id string, resumed bool) string {
	return PersonaAuthoredText(FormatPersonaEnvelope(proto.PersonaEnvelope{
		V: 1, ID: id, Channel: proto.EnvelopeChannelSystem, Kind: "execution_notice",
	}, render("assistant/execution_notice", resumed)))
}
