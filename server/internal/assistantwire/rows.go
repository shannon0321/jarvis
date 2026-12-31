package assistantwire

import "github.com/shannon0321/jarvis/server/internal/proto"

// CapabilityRows: the manager sends the rows of its lists as they change (MethodRowsPut), so the hub can push them to
// the apps (proto.FeatureRows). Without it the apps read that manager's lists the old way.
const CapabilityRows = "rows_v1"

// MethodRowsPut is the manager's report of one set of its rows (RowsPut → RowsPutResult). It is never queued for
// redelivery: after a reconnect or NeedFull the manager sends the whole set, so an old row cannot overwrite a newer one.
const MethodRowsPut = "rows.put"

// RowsKinds are the kinds a manager sends; the hub refuses any other.
var RowsKinds = []string{proto.RowsTodo, proto.RowsDecision, proto.RowsPairing, proto.RowsRoom, proto.RowsReaction}

// RowsPut is a change of a set, or with Full the whole of it. A whole set too large for one message goes in parts:
// More says another follows, Part counts them from 0, and the set changes only once the last is in.
type RowsPut struct {
	Kind string `json:"kind"`
	// Base is the digest the change is made on, from the last result.
	Base string      `json:"base,omitempty"`
	Full bool        `json:"full,omitempty"`
	Part int         `json:"part,omitempty"`
	More bool        `json:"more,omitempty"`
	Rows []proto.Row `json:"rows,omitempty"`
	Gone []string    `json:"gone,omitempty"`
}

// RowsPutResult is the set's digest now. NeedFull: the hub does not hold the set the change was made on, and took
// nothing. Refused: the set is over what the hub keeps; the apps read it the old way until a smaller one comes.
type RowsPutResult struct {
	Digest   string `json:"digest,omitempty"`
	NeedFull bool   `json:"need_full,omitempty"`
	Refused  bool   `json:"refused,omitempty"`
}

// RowsPartBytes is about how many bytes of rows one RowsPut carries.
const RowsPartBytes = 256 << 10
