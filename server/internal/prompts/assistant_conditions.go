package prompts

import "github.com/shannon0321/jarvis/server/internal/proto"

// ConditionWake identifies the deterministic edge that resumed a conversation.
type ConditionWake struct {
	ID, State, Hash, Lease string
	Session, Observation   string
	Connection             bool
}

func RenderConditionWake(w ConditionWake) string {
	return PersonaAuthoredText(FormatPersonaEnvelope(proto.PersonaEnvelope{
		V: 1, ID: w.ID, Channel: proto.EnvelopeChannelSystem, Kind: "condition_wake", State: w.State,
	}, render("assistant/condition_wake", w)))
}

func RenderTaskResources(resources []proto.ResourceRequest) string {
	return render("assistant/task_resources", resources)
}

func ConnectionSettings() string { return render("assistant/connection_settings", struct{}{}) }
