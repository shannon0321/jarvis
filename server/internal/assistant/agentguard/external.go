package agentguard

import "github.com/shannon0321/jarvis/server/internal/proto"

// ViewOnly: Persona can only read c: it came from a source outside Persona's own terminals (SourceKind, whichever
// program that is), its row grants no send, and it is no stopped session that agent_send resumes (StoppedSession).
func ViewOnly(c proto.Session) bool {
	return c.SourceKind != "" && (c.Capabilities == nil || !c.Capabilities.Send) && !StoppedSession(c)
}

// ExternalHistory: c is a view-only session Persona only found: ViewOnly, not started by Persona, and no assistant
// conversation. Its node lists every such history it finds, often with a whole opening prompt as the title.
func ExternalHistory(c proto.Session) bool {
	return ViewOnly(c) && !c.StartedByPersona && !c.Assistant
}

// HideExternal says whether agents_list leaves c out when the caller neither searched nor asked for outside histories:
// an ExternalHistory that is on no open to-do (onOpenTodo), has no card waiting for the owner (waiting), and neither
// works (a turn or a background task) nor needs or asks the owner. c.State is the row's folded state.
func HideExternal(c proto.Session, onOpenTodo, waiting bool) bool {
	if !ExternalHistory(c) || onOpenTodo || waiting || c.AwaitsReply || c.BackgroundWorking || TurnActive(c) {
		return false
	}
	state := ListState(c)
	return state != proto.StateNeedsYou && state != proto.StateWorking
}
