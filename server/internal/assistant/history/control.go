package history

import (
	"encoding/json"
	"encoding/json/jsontext"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Native controls may return a session directly or as a field of an acknowledgement.
// Model only the address. Other fields, including newer numeric values, belong to the peer.
type controlReply struct {
	Machine *string        `json:"machine_id,omitempty"`
	ID      *string        `json:"session_id,omitempty"`
	Session *controlReply  `json:"session,omitempty"`
	Extra   jsontext.Value `json:",embed"`
}

// ControlResult decodes a physical response at the Manager boundary. A fork
// creates a new identity and never enters this projection.
func ControlResult(raw json.RawMessage, public assistantwire.SessionRef) (any, error) {
	if jsontext.Value(raw).Kind() != '{' {
		return raw, nil
	}
	var reply controlReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, err
	}
	for row := &reply; row != nil; row = row.Session {
		if row.Machine != nil {
			row.Machine = &public.MachineID
		}
		if row.ID != nil {
			row.ID = &public.SessionID
		}
	}
	return reply, nil
}
