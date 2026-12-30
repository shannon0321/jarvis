// Package conditions owns persisted watches and FIFO resource grants.
package conditions

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Ref struct {
	Machine string
	Session string
	Todo    string
	Round   string
}

type Probe struct {
	proto.ConditionProbe
	Machine string `json:"machine,omitempty"`
	URL     string `json:"url,omitempty"`
	Method  string `json:"method,omitempty"`
	Status  int    `json:"status_code,omitempty"`
	Subject string `json:"subject,omitempty"`
	ID      string `json:"subject_id,omitempty"`
	Target  string `json:"target,omitempty"`
}

type Watch struct {
	assistantwire.WatchSummary
	Owner    Ref
	Probe    Probe
	Change   bool
	Next     time.Time
	Attempts uint
	Callback string `json:",omitempty"`
	Pending  bool
	// A handover changes the send-once binding, never the watch ID.
	WakeID       string    `json:",omitempty"`
	Busy         bool      `json:",omitempty"`
	WakeDeadline time.Time `json:",omitzero"`
	// Opening marks a first-turn completion watch registered automatically by a2a_create; it is cancelled silently
	// if the peer messages its starter first so the starter is not woken twice.
	Opening bool `json:",omitempty"`
	// Stream marks a system-owned watch whose lifetime is its subject's, never a session's or a to-do's: each new
	// observation (Sample) is handed to Host.Observed, and the watch ends when the host reports the subject terminal
	// or at its deadline. Label is the registrant's name for the subject.
	Stream bool                   `json:",omitempty"`
	Label  string                 `json:",omitempty"`
	Sample *proto.ConditionSample `json:",omitempty"`
}

type Lease struct {
	assistantwire.LeaseSummary
	Owner Ref
	TTL   time.Duration
	Wait  string
}

type State struct {
	Watches map[string]Watch
	Leases  []Lease
	Fence   uint64
}

type Store interface {
	LoadConditions(context.Context) (json.RawMessage, error)
	SaveConditions(context.Context, json.RawMessage) error
}

type Host interface {
	Probe(context.Context, Ref, Probe) (proto.ConditionSample, error)
	Alive(context.Context, Ref) bool
	// WakeReady completes session lookups before the engine admits a wake for dispatch.
	WakeReady(ctx context.Context, owner Ref, early bool) (bool, error)
	Wake(context.Context, Watch) error
	Refresh(context.Context)
	// GaveUp says that a watch exhausted its wake attempts or busy deadline.
	GaveUp(context.Context, Watch)
	// Failed reports when the owner's latest turn ended in an error that no automatic retry takes up.
	Failed(context.Context, Ref) (time.Time, bool)
	// Observed hands a stream watch's new observation to its registrant; terminal ends the watch.
	Observed(context.Context, Watch, proto.ConditionSample) (terminal bool, err error)
}

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type Dependencies struct {
	Local func(context.Context) error
	Store func() Store
	Host  Host
	Clock Clock
	Logf  func(string, ...any)
}

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
