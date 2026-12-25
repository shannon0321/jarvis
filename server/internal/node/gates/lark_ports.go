package gates

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LarkProxy is the resident transport's view of space membership and one-use grants. Grant records every grant or
// none, false when the proxy already holds as many as it keeps.
type LarkProxy interface {
	Attach()
	InSpace(session string) bool
	Grant(session string, grants []GateGrant) bool
}

// LarkRemembered stores approvals attached to the lifetime of a local agent session.
type LarkRemembered interface {
	Has(session, pattern string) bool
	Remember(session, pattern string)
}

// LarkDependencies supplies the node facts and transports the approval policy needs.
type LarkDependencies struct {
	Config           func(context.Context) proto.AssistantLark
	Risk             func(proto.AssistantLark) Risk
	ReadCLI          func(context.Context, *proto.LarkCLI, string) ([]byte, error)
	RetiredInbox     func(string) bool
	IsAssistant      func(string) bool
	MayBypass        func(string) bool
	CanDetach        func(string) bool
	NewInteractionID func() string
	Ask              func(context.Context, proto.Interaction) (proto.Resolution, bool, error)
	Always           LarkRemembered
	Proxy            LarkProxy
}
