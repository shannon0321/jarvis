package peera2a

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
)

// Store is what the peers read and write (satisfied by *managerstore.Store).
type Store interface {
	A2APeers(ctx context.Context) ([]managerstore.A2APeer, error)
	A2APeer(ctx context.Context, id string) (managerstore.A2APeer, bool, error)
	PeerA2ATransaction(ctx context.Context, fn func(*managerstore.PeerA2ATx) error) error
	PeerTask(ctx context.Context, id string) (managerstore.PeerTask, bool, error)
	PeerTasks(ctx context.Context, f managerstore.PeerTaskFilter) ([]managerstore.PeerTask, error)
	PeerTasksDue(ctx context.Context, now time.Time, limit int) ([]managerstore.PeerTask, error)
	PeerTasksUnrouted(ctx context.Context, limit int) ([]managerstore.PeerTask, error)
	PeerTaskEvents(ctx context.Context, taskID string) ([]managerstore.PeerTaskEvent, error)
	// A2A v1.0 (db a2a_v1.go).
	A2ACredentials(ctx context.Context, peerID string) ([]managerstore.A2ACredential, error)
	PeerTaskArtifacts(ctx context.Context, taskID string) ([]managerstore.PeerArtifact, error)
	PeerArtifactCounts(ctx context.Context, ids []string) (map[string]int, error)
	PeerTasksLeaseLapsed(ctx context.Context, now time.Time, limit int) ([]managerstore.PeerTask, error)
	PeerTasksToPoll(ctx context.Context, now time.Time, limit int) ([]managerstore.PeerTask, error)
	ActiveLeases(ctx context.Context, peerID string, now time.Time) (int, error)
	AddA2AAudit(ctx context.Context, a managerstore.A2AAudit) error
	PruneA2AAudit(ctx context.Context, before time.Time) (int64, error)
}

// Router takes a task's news to the to-dos, decisions and conversations (assistant/decisions' delivery). Each send
// carries an once id: the same news is typed into a conversation once.
type Router interface {
	// WakeTodo types text into the live supervisor or worker of to-do id, else into the main conversation; it says
	// which.
	WakeTodo(ctx context.Context, todoID, text, onceID string) (string, error)
	// NoteTodo adds a line to to-do id's notes.
	NoteTodo(ctx context.Context, todoID, line string) error
	// DecisionEvidence adds a line of evidence to decision id and names the to-do it is bound to ("" for none).
	DecisionEvidence(ctx context.Context, decisionID, note string) (string, error)
	// SendConversation types text into a conversation (the main one for an empty session).
	SendConversation(ctx context.Context, machine, session, text, onceID string) error
}

// Inbox records on an Inbox item what became of the task delegated for it (assistant/inboxview).
type Inbox interface {
	// LinkA2A links item id to the task; completed with a summary marks the item handled by handledBy.
	LinkA2A(ctx context.Context, itemID, taskID, state, summary, handledBy string) error
}

// Sealer seals and opens a peer's auth token with the manager's secret key.
type Sealer interface {
	Seal(plain string) (string, error)
	Open(sealed string) (string, error)
}

// Clock is the peers' time.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

// Dependencies are the peers' collaborators. The getters are read when used: the composition root makes some of
// them later than the peers.
type Dependencies struct {
	Control Control
	Store   func() Store
	Router  func() Router
	Inbox   Inbox
	Sealer  func() Sealer
	// HubBase is the hub's public address the peers call back at ("" when it has none: the callback url is then the
	// path alone, for a peer that knows the hub).
	HubBase func(context.Context) string
	// HTTP posts to the peers and reads their cards; nil is a client that follows no redirect.
	HTTP *http.Client
	// Changed is told every committed change of a task.
	Changed func(context.Context, Task)
	// PairingChanged is notified when the pending pairing-request queue changes.
	PairingChanged func()
	Clock          Clock
	// Random returns n random bytes as hex; tests may make ids predictable.
	Random func(n int) string
	Logf   func(string, ...any)
	// Egress adjusts the guarded client's options for a request to a standard agent (tests: the httptest roots, a
	// resolver); nil leaves them as the peer's policy makes them.
	Egress func(egressguard.Options) egressguard.Options
	// Hooks: nil runs no lifecycle hooks.
	Hooks Hooks
}

// Domain is the external A2A collaboration.
type Domain struct {
	deps    Dependencies
	clock   Clock
	random  func(int) string
	logf    func(string, ...any)
	http    *http.Client
	engine  *a2aengine.Engine
	mu      sync.Mutex
	pruned  time.Time            // when the sweep last pruned the audit
	posting map[string]bool      // tasks a post is under way for
	retry   map[string]time.Time // tasks whose route failed, by when to try again
	pairing pairingBook          // agents' requests to be registered, waiting for the owner (pairing_request.go)
}

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

const (
	postTimeout = 15 * time.Second
	maxBodyRead = 256 << 10
)

// New makes the external A2A collaboration.
func New(deps Dependencies) *Domain {
	d := &Domain{deps: deps, clock: deps.Clock, random: deps.Random, logf: deps.Logf, http: deps.HTTP,
		posting: map[string]bool{}, retry: map[string]time.Time{}}
	if d.clock == nil {
		d.clock = wallClock{}
	}
	if d.random == nil {
		d.random = randomHex
	}
	if d.logf == nil {
		d.logf = func(string, ...any) {}
	}
	if d.http == nil {
		d.http = &http.Client{Timeout: postTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	d.engine = a2aengine.New(a2aengine.Dependencies{Bindings: []a2aengine.Binding{pushBinding{d}, standardBinding{d},
		leaseBinding{d}}, Audit: auditor{d}, Clock: d.clock, Logf: d.logf})
	return d
}

func (d *Domain) store() (Store, error) {
	if d.deps.Store == nil {
		return nil, errUnavailable
	}
	if st := d.deps.Store(); st != nil {
		return st, nil
	}
	return nil, errUnavailable
}

func (d *Domain) router() Router {
	if d.deps.Router == nil {
		return nil
	}
	return d.deps.Router()
}

func (d *Domain) sealer() Sealer {
	if d.deps.Sealer == nil {
		return nil
	}
	return d.deps.Sealer()
}

func (d *Domain) now() time.Time { return d.clock.Now().UTC() }

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) })
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func toPeer(p managerstore.A2APeer) Peer {
	out := Peer{Managed: decodeV1(p).Managed, ID: p.ID, Name: p.Name, Description: p.Description, EndpointURL: p.EndpointURL, CardURL: p.CardURL,
		Capabilities: []string{}, HasAuthToken: p.AuthTokenSealed != "", Enabled: p.Enabled, MaxPerHour: p.MaxPerHour,
		CardCheckedAt: p.CardCheckedAt, CardError: p.CardError, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		Binding: bindingOf(p), TrustZone: p.TrustZone, EgressPolicy: p.EgressPolicy}
	_ = json.Unmarshal(p.Capabilities, &out.Capabilities)
	if out.Name == "" {
		out.Name = p.ID
	}
	viewV1(&out, p)
	return out
}

func toTask(r managerstore.PeerTask) Task {
	t := Task{ID: r.ID, IdempotencyKey: r.IdempotencyKey, Epoch: r.Epoch, PeerID: r.PeerID, Intent: r.Intent,
		Instruction: r.Instruction, Input: r.Input, CallbackRef: CallbackRef{Kind: r.CallbackKind, ID: r.CallbackID},
		OriginKind: r.OriginKind, MachineID: r.MachineID, SessionID: r.SessionID, State: r.State,
		ExternalTaskID: r.ExternalTaskID, Summary: r.Summary, Error: r.Error, PolicyRule: r.PolicyRule,
		Attempt: r.Attempt, NextAttemptAt: r.NextAttemptAt, RouteTarget: r.RouteTarget, RoutedAt: r.RoutedAt,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, FinishedAt: r.FinishedAt, Binding: r.Binding, A2AState: r.A2AState,
		ContextID: r.ContextID, SkillHint: r.SkillHint}
	_ = json.Unmarshal(r.Constraints, &t.Constraints)
	if len(r.Output) > 0 && string(r.Output) != "{}" {
		t.Output = r.Output
	}
	if len(t.Input) == 0 {
		t.Input = json.RawMessage("{}")
	}
	return t
}

func (d *Domain) changed(ctx context.Context, r managerstore.PeerTask) {
	if d.deps.Changed != nil {
		d.deps.Changed(ctx, toTask(r))
	}
}
