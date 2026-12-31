package assistantwire

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// SegmentInputResult decodes a physical send reply. A native queue or an
// explicit admission receipt still needs application evidence.
func SegmentInputResult(raw json.RawMessage) (accepted, applied bool) {
	var r struct {
		OK      bool               `json:"ok"`
		Session string             `json:"session_id"`
		Queued  bool               `json:"queued"`
		Held    bool               `json:"held_for_interaction"`
		Input   proto.InputReceipt `json:"input_receipt"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return false, false
	}
	switch r.Input.State {
	case proto.InputVisible:
		return true, true
	case proto.InputAccepted:
		return true, false
	case "":
	default:
		return false, false
	}
	accepted = (r.OK || r.Session != "") && !r.Held
	return accepted, accepted && !r.Queued
}

type SegmentReceipt struct {
	DispatchID   string `json:"dispatch_id,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	Prepared     bool   `json:"prepared,omitempty"`
	Accepted     bool   `json:"accepted,omitempty"`
	Applied      bool   `json:"applied,omitempty"`
	Cancelled    bool   `json:"cancelled,omitempty"`
	Refused      bool   `json:"refused,omitempty"`
	Code         string `json:"code,omitempty"`
	Undispatched bool   `json:"undispatched,omitempty"`
}

// SegmentInputOutcome is emitted by a runtime for a granted input only.
const SegmentInputOutcome = "session.segment_input_outcome"

type InputOutcome struct {
	Session   string `json:"session_id"`
	Client    string `json:"client_msg_id"`
	Dispatch  string `json:"dispatch_id"`
	Cancelled bool   `json:"cancelled,omitempty"`
}
