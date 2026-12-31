// Package rollover decides when the main conversation goes on in a fresh native segment: at a context watermark, or
// when the model asks. The conversation writes a brief of its own, the switch waits for the end of its turn, and a
// switch that fails leaves it where it was. What the next segment is told is the host's (Host.Checkpoint).
package rollover

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// ToolName is the MCP wire name for main-conversation session rollover.
	ToolName = "session_rollover"

	// BriefBytes is the most a rollover brief holds. A longer one is cut (SessionRolloverBrief.Within), not refused: a
	// refusal nobody answers switches with no brief at all, and answering it costs a round over a full context. The limit
	// stands above what briefs take (24 KB seen) and only stops a runaway.
	BriefBytes = 32 * 1024

	// cooldown is the least time between two rollovers.
	cooldown = 15 * time.Minute
	// fullTurns stand for a full context when token telemetry is absent.
	fullTurns = 30
	// fallbackWindow is the token window of a session that reports none.
	fallbackWindow = 200_000
)

// HandoffBrief is the structured brief authored by the main conversation.
type HandoffBrief = prompts.SessionRolloverBrief

// Request is the decoded tool argument payload for session_rollover.
type Request struct {
	HandoffBrief
	Reason string `json:"reason,omitempty"`
	Force  bool   `json:"force,omitempty"`
}

// PendingRollover is a deferred cutover armed mid-turn and executed after turn end.
type PendingRollover struct {
	RequestedAt       time.Time
	RetryAt           time.Time // request time for immediate eligibility, later for the one failure retry
	saving            bool
	sending           bool
	NativeIdentity    contextpolicy.NativeIdentity
	ContextPercent    int
	Epoch             int64
	Expired           bool
	ID                string
	MachineID         string
	PreviousSessionID string
	Reason            string
	Auto              bool
	Brief             HandoffBrief
	Watermark         Watermark `json:"-"`
	CuttingOver       bool      `json:"-"`
}

// CheckpointRequest asks for what the segment after SessionID's starts with. Brief is empty when the conversation
// wrote none.
type CheckpointRequest struct {
	ID, MachineID, SessionID, Reason string
	ContextPercent                   int
	Brief                            HandoffBrief
}

// Checkpoint is what the next segment starts with, and what the app shows of it.
type Checkpoint struct {
	Rules               map[string]prompts.StandingRule
	Seed, TranscriptRef string
	Snapshot            *proto.SessionHandoff
}

// RolloverState is a thread-safe snapshot of the rollover domain's runtime state.
type RolloverState struct {
	Pending           *PendingRollover
	LastRolloverAt    time.Time
	LastHardTriggerAt time.Time
	LastCutoverError  string
	LastCutoverFrom   string
	LastCutoverTo     string
	RolloverCount     int
	ObservedTurns     int
}

// SessionTarget describes the current main conversation session and its context telemetry.
type SessionTarget struct {
	NativeIdentity    contextpolicy.NativeIdentity
	NativeContext     bool
	ConfirmedLimit    bool
	Epoch             int64
	Busy              bool
	MachineID         string
	SessionID         string
	Agent             string
	Launcher          string
	Model             string
	Effort            string
	PermissionMode    string
	Status            string
	ContextTokens     int
	PeakContextTokens int
	ContextWindow     int
	MainCompactWindow int
	TurnCount         int
}

// ContextUsage is how full the main conversation is: 100 percent is where it goes on in a fresh segment. Metric says it
// in the tokens or turns it was measured in.
type ContextUsage struct {
	Percent int
	Metric  string
}

// Full reports whether the conversation should go on in a fresh segment.
func (u ContextUsage) Full() bool { return u.Percent == 100 }

// PendingMessage is an asynchronous message arriving in the cutover window after Watermark.
type PendingMessage struct {
	ID        string
	Seq       int
	Kind      string // "owner" | "supervision" | "decision" | "relay" | "system"
	Source    string
	Text      string
	ArrivedAt time.Time
}

// RolloverAck answers a session_rollover call: Auto when it brought the brief an automatic rollover asked for.
type RolloverAck struct {
	Auto              bool
	RolloverID        string
	PreviousSessionID string
}

// CutoverRequest carries everything the host needs to atomically create and activate the successor session.
type CutoverRequest struct {
	NativeIdentity contextpolicy.NativeIdentity
	Checkpoint
	Epoch             int64
	RolloverID        string
	MachineID         string
	PreviousSessionID string
	Auto              bool
}

// CutoverResult describes the newly activated successor session.
type CutoverResult struct {
	SegmentPending     bool
	MachineID          string
	NewSessionID       string
	RehomedRelays      int
	RehomedUndelivered int
}

// CutoverOutcome reports the result of an OnTurnEnded check or cutover execution.
type CutoverOutcome struct {
	Executed       bool
	Auto           bool
	SegmentPending bool
	Failed         bool
	OldSessionID   string
	NewSessionID   string
	ReplayedCount  int
	RehomedCount   int
	Err            error
}

// RolloverEvent preserves the public conversation address across logical switches.
type RolloverEvent = proto.SessionRolloverWire

// Clock provides the current time so domain tests drive deterministic fake clocks.
type Clock interface {
	Now() time.Time
}

// Host bridges the rollover domain to the assistant service without importing it.
type Host interface {
	MainSession(ctx context.Context) (SessionTarget, bool)
	// Checkpoint renders what the next segment starts with from the records as they are now.
	Checkpoint(ctx context.Context, req CheckpointRequest) (Checkpoint, error)
	CreateAndSwitchMain(ctx context.Context, req CutoverRequest) (CutoverResult, error)
	ReadTailItems(ctx context.Context, machine, sessionID string) ([]proto.Item, error)
	DeliverMessage(ctx context.Context, machine, newSessionID string, msg PendingMessage) error
	// RequestBrief asks the conversation to write the brief of rollover id.
	RequestBrief(ctx context.Context, target SessionTarget, id string) error
	EmitEvent(ctx context.Context, ev RolloverEvent)
}

// Dependencies configures a rollover Domain.
type Dependencies struct {
	Store AttemptStore
	Host  Host
	Clock Clock
	Logf  func(string, ...any)
}

// UnmarshalStrict decodes JSON while refusing unknown fields and trailing data.
func unmarshalStrict(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(newBytesReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return errTrailingJSON
	}
	return nil
}
