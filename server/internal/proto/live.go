package proto

import (
	"iter"
	"strings"
	"time"
	"unicode/utf8"
)

// SessionTextDelta is the Node's session.delta frame. Phase is absent on legacy answer streams.
type SessionTextDelta struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
	Phase     string `json:"phase,omitempty"`
	LiveAnchor
}

// LiveAnchor identifies an exchange by its native input sequence and orders its observations.
type LiveAnchor struct {
	Turn            uint32 `json:"turn,omitempty"`
	Rev             uint32 `json:"rev,omitempty"`
	NativeInputID   string `json:"native_input_id,omitempty"`
	ClientMessageID string `json:"client_msg_id,omitempty"`
	InputSeq        uint32 `json:"input_seq,omitempty"`
}

const (
	EventTurnStarted = "turn.started"
	EventTurnEnded   = "turn.ended"
)

// TurnBoundary is emitted once its runtime has identified the admitted input.
type TurnBoundary struct {
	SessionID       string `json:"session_id"`
	Turn            uint32 `json:"turn"`
	InputSeq        uint32 `json:"input_seq,omitempty"`
	ClientMessageID string `json:"client_msg_id,omitempty"`
}

// TerminalTurn names an observed native end. Turn and InputSeq can be absent
// when a prompt finished before its native transcript was exported.
type TerminalTurn struct {
	TurnBoundary
	NativeID string    `json:"native_turn_id"`
	Cursor   int64     `json:"turn_cursor"`
	At       time.Time `json:"ended_at"`
}

// TurnPublication is the Manager-to-Hub envelope. A retry after reconnect
// keeps its native identity, logical epoch and position. The Hub relays
// just the public boundary to clients.
type TurnPublication struct {
	TerminalTurn
	Epoch int64 `json:"logical_epoch,omitempty"`
}

// TurnReceipts is immutable once published. Keep the cursor after acknowledging
// a prefix so the next end has a distinct position even after a rewind.
type TurnReceipts struct {
	// Foreground is the event that closed the current foreground. A new
	// turn clears it even while older receipts await acknowledgement.
	Foreground int64          `json:"foreground,omitempty"`
	Cursor     int64          `json:"cursor"`
	Pending    []TerminalTurn `json:"pending,omitempty"`
}

func (s Session) TurnReceipts() *TurnReceipts {
	if s.Capabilities == nil {
		return nil
	}
	return s.Capabilities.TurnReceipts
}

func (s *Session) SetTurnReceipts(receipts *TurnReceipts) {
	var caps SessionCapabilities
	if s.Capabilities != nil {
		caps = *s.Capabilities
	}
	caps.TurnReceipts = receipts
	s.Capabilities = &caps
}

const MethodAckTurns = "runtime.ack_turns"

type TurnAck struct {
	SessionID string `json:"session_id"`
	Cursor    int64  `json:"turn_cursor"`
	NativeID  string `json:"native_turn_id"`
}

// SessionLive is what a working Claude's status line says right now ("✻ Frosting… (16m 15s · ↓ 22.8k tokens ·
// thinking with xhigh effort)"): the node reads it off the pane about once a second while a client watches the
// session and sends it as the notification "session.live" {session_id, live}; the hub passes it to the session's
// subscribers that asked for the feature "session_live" as {type: "live", machine_id, session_id, live}. A nil
// live means the turn is over or the line is gone (AGENTS/protocol/protocol.md "Live status").
type SessionLive struct {
	// Verb is the spinner's word without the ellipsis ("Frosting").
	Verb string `json:"verb,omitempty"`
	// ElapsedS is how long this turn has run, in seconds, as the line counts it.
	ElapsedS int `json:"elapsed_s,omitempty"`
	// TokensDown is the output tokens so far this turn ("↓ 22.8k tokens" is 22800).
	TokensDown int `json:"tokens_down,omitempty"`
	// Thinking: it is thinking now ("thinking with … effort").
	Thinking bool `json:"thinking,omitempty"`
	// ThoughtS: it just thought for this many seconds ("thought for 3s").
	ThoughtS int `json:"thought_s,omitempty"`
	// RetryError is the model request error Claude says it is retrying, without its countdown or attempt suffix.
	RetryError string `json:"retry_error,omitempty"`
	// RetryAttempt is the current model request attempt, as shown on screen.
	RetryAttempt int `json:"retry_attempt,omitempty"`
	// RetryMax is the maximum number of attempts, as shown on screen.
	RetryMax int `json:"retry_max,omitempty"`
	// At is when the node read it (RFC 3339).
	At string `json:"at,omitempty"`
}

// FeatureSessionLive is the client feature (the WebSocket's features=…) that asks for live pushes.
const FeatureSessionLive = "session_live"

// FeatureSessionStream is advertised separately on the Node connection and the app socket.
const FeatureSessionStream = "session_stream_v1"

// FeatureSessionThinkingStream opts Web clients into thinking observations.
const FeatureSessionThinkingStream = "session_thinking_stream_v1"

// TextPatch starts a new snapshot at offset zero or appends to the exact byte offset.
// More joins fragments of one observation before making the new text visible.
type TextPatch struct {
	Offset int    `json:"offset"`
	Text   string `json:"text"`
	More   bool   `json:"more,omitempty"`
}

// SessionTextPatch is a node patch or, with Type and MachineID, an app socket frame.
type SessionTextPatch struct {
	Type      string `json:"type,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	SessionID string `json:"session_id"`
	Phase     string `json:"phase,omitempty"`
	TextPatch
	LiveAnchor
}

const TextPartBytes = 8 << 10 // even six-byte JSON escapes fit in a 64 KiB frame

func TextPatches(previous, next string) iter.Seq[TextPatch] {
	return func(yield func(TextPatch) bool) {
		offset := 0
		if len(previous) < len(next) && strings.HasPrefix(next, previous) {
			offset = len(previous)
		}
		for {
			end := min(offset+TextPartBytes, len(next))
			for end < len(next) && !utf8.RuneStart(next[end]) {
				end--
			}
			more := end < len(next)
			if !yield(TextPatch{Offset: offset, Text: next[offset:end], More: more}) || !more {
				return
			}
			offset = end
		}
	}
}

// FeatureSessionItemUpserts negotiates bounded transcript pages and resumable item upserts.
const FeatureSessionItemUpserts = "session_item_upserts_v1"

// FeatureFoldedWorkRange opts a history request into a folded projection of a source range.
const FeatureFoldedWorkRange = "folded_work_range_v1"

const (
	EventStartPhase = "session.start_phase"
	StartSpawned    = "spawned"
	StartSigningIn  = "signing_in"
	StartToolsReady = "tools_ready"
	StartFirstInput = "first_turn_sent"
)

type StartPhaseEvent struct {
	SessionID string `json:"session_id"`
	Phase     string `json:"phase"`
}

func (p StartPhaseEvent) Valid() bool {
	switch p.Phase {
	case StartSpawned, StartSigningIn, StartToolsReady, StartFirstInput:
		return p.SessionID != ""
	}
	return false
}

func (s *Session) StartPhase() string {
	if s.Facets == nil {
		return ""
	}
	return s.Facets.StartPhase
}

func (s *Session) SetStartPhase(phase string) {
	var facets SessionFacets
	if s.Facets != nil {
		facets = *s.Facets
	} else if phase == "" {
		return
	}
	facets.StartPhase = phase
	if phase != "" && (facets.TurnPhase == "" || facets.TurnPhase == TurnPhaseStarting) {
		facets.TurnPhase = TurnPhaseStarting
		if phase == StartFirstInput {
			facets.TurnPhase = TurnPhaseSubmitting
		}
	}
	s.Facets = &facets
}

// SetTurnPhase records foreground activity without changing the background inventory.
func (s *Session) SetTurnPhase(phase, thinking string) bool {
	if s.Facets != nil && s.Facets.TurnPhase == phase && s.Facets.TurnThinkingPreview == thinking ||
		s.Facets == nil && phase == "" && thinking == "" {
		return false
	}
	var facets SessionFacets
	if s.Facets != nil {
		facets = *s.Facets
	}
	facets.TurnPhase, facets.TurnThinkingPreview = phase, thinking
	s.Facets = &facets
	return true
}
