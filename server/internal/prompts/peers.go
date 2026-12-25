package prompts

import "strings"

// PeerTaskMarker heads the short message assistant/peera2a types into a conversation when a task Persona delegated
// to an external collaborating Agent changed state; recognised in injected.go.
const PeerTaskMarker = "<persona-peer-task />"

// PeerTaskUpdate is that message: the task, its peer, its new state and clipped the peer's summary and error. It is
// a pointer: the conversation reads the whole result with a2a_read.
type PeerTaskUpdate struct {
	ID, Peer, State, Intent, Summary, Error string
}

const (
	peerSummaryBytes = 280
	peerErrorBytes   = 120
)

func RenderPeerTaskUpdate(u PeerTaskUpdate) string {
	u.Peer, u.Intent = clipLineBytes(u.Peer, 64), clipLineBytes(u.Intent, 32)
	u.Summary, u.Error = clipLineBytes(u.Summary, peerSummaryBytes), clipLineBytes(u.Error, peerErrorBytes)
	return render("peers/task_update", u)
}

// UntrustedPeer wraps what an external Agent said about itself or produced (its card, a skill, a task's status or
// artifact) for a model: marked untrusted, and unable to close its own wrapper.
type UntrustedPeer struct {
	Peer, Body string
}

// RenderUntrustedPeer is that wrapper. The caller cleans Body of control, bidi and zero-width characters first.
func RenderUntrustedPeer(u UntrustedPeer) string {
	u.Peer = clipLineBytes(u.Peer, 64)
	u.Body = strings.ReplaceAll(u.Body, "</external-agent-card", "&lt;/external-agent-card")
	return render("peers/untrusted", u)
}
