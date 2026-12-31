package proto

import "encoding/json"

// FeatureRows: an app that lists it in the WebSocket URL's ?features= is sent the changed rows of the shared lists
// themselves (RowsFrame) in place of hints to read a list again, and may read whole sets (GET /api/v1/rows).
// AGENTS/protocol/protocol.md "Changed rows" is the contract.
const FeatureRows = "rows_v1"

// FeatureRoomPermissionMode lets the owner set the local assistant's mode on an open room row.
const FeatureRoomPermissionMode = "room_permission_mode_v1"

// FeatureRoomCalls includes visible @ addresses and direct answers on room lines.
const FeatureRoomCalls = "room_calls_v1"

func init() { Features = append(Features, FeatureRows, FeatureRoomPermissionMode, FeatureRoomCalls) }

// Row kinds. A kind names what a row is, a set's scope whose rows they are: the manager's id, or for sessions the
// computer's.
const (
	RowsSession  = "session"
	RowsTodo     = "todo"
	RowsDecision = "decision"
	RowsPairing  = "pairing"
	// RowsRoom is a chat shared with a colleague (assistantwire.RoomRow).
	RowsRoom = "room"
	// RowsReaction is the active set on one message (assistantwire.ReactionRow).
	RowsReaction = "reaction"
)

// Row is one row of a set, opaque to the hub.
type Row struct {
	ID  string          `json:"id"`
	Row json.RawMessage `json:"row"`
}

// RowSet is one complete set: every row of Kind that Scope has. Digest names its content: two parts holding the same
// digest hold the same rows.
type RowSet struct {
	Kind   string `json:"kind"`
	Scope  string `json:"scope"`
	Digest string `json:"digest"`
	// Replay (hello only): what changed since the app's event_seq follows as one replay frame.
	Replay bool `json:"replay,omitempty"`
	// Rows only in RowsPage.
	Rows []Row `json:"rows,omitempty"`
}

// HelloRows is the hello's "rows", present only for an app that asked for FeatureRows and may have it. A set missing
// from Sets is not known to be empty: its owner has not reported since the hub started.
type HelloRows struct {
	Sets []RowSet `json:"sets"`
	// Legacy are the kinds some owner cannot send as rows: the app reads those lists the old way.
	Legacy []string `json:"legacy"`
}

// RowsFrame is one {"type":"rows"} message. Exactly one of these holds:
//
//   - a change: Base is the set's digest before it, Digest after;
//   - Replay: what the app missed, right after its hello; no Base, no EventSeq;
//   - Ready: the set is complete on this hub from now on, with Digest;
//   - Off: the set's owner is gone, and its rows with it;
//   - Legacy: the kinds to read the old way from now on, replacing the last list.
type RowsFrame struct {
	Type     string    `json:"type"`
	EventSeq int64     `json:"event_seq,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	Scope    string    `json:"scope,omitempty"`
	Base     string    `json:"base,omitempty"`
	Digest   string    `json:"digest,omitempty"`
	Replay   bool      `json:"replay,omitempty"`
	Ready    bool      `json:"ready,omitempty"`
	Off      bool      `json:"off,omitempty"`
	Legacy   *[]string `json:"legacy,omitempty"`
	Rows     []Row     `json:"rows,omitempty"`
	Gone     []string  `json:"gone,omitempty"`
}

// RowsPage is GET /api/v1/rows's answer: the complete sets asked for (every one without ?set=), as of EventSeq.
type RowsPage struct {
	EventStream string   `json:"event_stream"`
	EventSeq    int64    `json:"event_seq"`
	Sets        []RowSet `json:"sets"`
}

// SessionRow is a session's row: its list summary, and the facts the list's filters, counts and folds read
// (sessionlist.Facts), so an app selects rows exactly as GET /api/v1/sessions does.
type SessionRow struct {
	Summary json.RawMessage `json:"s"`
	Facts   json.RawMessage `json:"f"`
}

// FeatureSessionWatching: the hub sends an app that lists it {"type":"watching"} each time the live stream of a
// conversation it follows has (re)started on the conversation's computer. Rows written before that may not have been
// pushed: the app reads the newest page once and merges it.
const FeatureSessionWatching = "session_watching_v1"

func init() { Features = append(Features, FeatureSessionWatching) }

// SessionWatching is that message.
type SessionWatching struct {
	Type      string `json:"type"` // "watching"
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
}
