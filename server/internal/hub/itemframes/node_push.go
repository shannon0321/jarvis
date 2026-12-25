package itemframes

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type NodePush struct {
	SessionID string       `json:"session_id"`
	Items     []proto.Item `json:"items"`
	MoreAfter bool         `json:"more_after"`
	Span
	Latest int `json:"-"`
}

func DecodeNodePush(raw json.RawMessage) (NodePush, bool) {
	var p NodePush
	if json.Unmarshal(raw, &p) != nil || len(p.Items) == 0 && p.ToSeq == nil {
		return NodePush{}, false
	}
	if len(p.Items) > 0 {
		p.Latest = p.Items[len(p.Items)-1].Seq
	}
	if p.ToSeq != nil {
		p.Latest = max(p.Latest, *p.ToSeq)
	}
	return p, true
}
