package toolreg

import (
	"encoding/json"
	"encoding/json/jsontext"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ModelSession is the resolved tool policy and call identity for one session.
type ModelSession struct {
	Session Session
	Call    CallContext
	Custom  bool
}

// NodeCall owns the fields needed to route an MCP call. The remaining node
// parameters stay opaque until the call reaches its handler.
type NodeCall struct {
	SessionID        string                 `json:"session_id"`
	Name             string                 `json:"name,omitempty"`
	Assistant        bool                   `json:"assistant,omitempty"`
	Args             json.RawMessage        `json:"args,omitempty"`
	SourcePermission proto.SourcePermission `json:"source_permission,omitzero"`
	Other            jsontext.Value         `json:",embed"`
}

// ResolveCaller returns the attested public identity before the manager checks
// the logical conversation epoch and the tool role.
func (c NodeCall) ResolveCaller(resolve func() (string, bool)) string {
	if !c.Assistant && (assistantwire.IsA2ATool(c.Name) || c.Name == "report_to_supervisor") {
		if caller, ok := resolve(); ok {
			return caller
		}
	}
	return c.SessionID
}

// Rebind checks the original session and arguments once, even when both the
// attested caller and its logical conversation differ from the node session.
func (c *NodeCall) Rebind(session string) {
	if c.SourcePermission.Matches(c.SessionID, c.Name, c.Args) {
		c.SourcePermission.Session = session
	} else {
		c.SourcePermission = proto.SourcePermission{}
	}
	c.SessionID = session
}
