package agents

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/readview"

	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Nodes is the manager's view of running Agent sessions and their RPCs.
type Nodes interface {
	Call(context.Context, string, string, any, any) error
	// Resume starts an ended session again on its computer (session.start with resume_session_id) and waits for it.
	Resume(context.Context, string, map[string]any, any) error
	Session(context.Context, string, string) (proto.Session, bool, error)
	Sessions(context.Context, string) []proto.Session
	Listed(Ref) (proto.Session, bool)
	// Unlisted: the computer is connected and has not said yet what it runs, so a session it does not list may be there.
	Unlisted(machine string) bool
	LegacyCodexSessions(machine, thread string) []string
	ExecutionMachine(context.Context, Ref) string
	Executable(context.Context, string) string
	Delivered(error) string
}

// Machines resolves computer addresses and reports trust and connectivity.
type Machines interface {
	List(context.Context) []assistantwire.Device
	Resolve(context.Context, string) (assistantwire.Device, bool)
	Lookup(context.Context, string) (assistantwire.Device, bool)
	Trusted(context.Context, string) bool
	Offline(string) bool
}

// Visibility supplies the manager's conversation and directory policy.
type Visibility interface {
	Config(context.Context) assistantwire.A2AConfig
	Available(context.Context, Ref) bool
	Main(context.Context, Ref) bool
	OpenTodo(context.Context, Ref) bool
	Private(context.Context, Ref) bool
	PrivateLaunchPath(context.Context, string) bool
	Deleted(context.Context, Ref) bool
	Archived(context.Context, Ref) bool
	InTrack(proto.Session) bool
	HiddenByDirectory(string, proto.Session) bool
}

// Outbound supplies the owner's policy for what a session may start and send.
type Outbound interface {
	AllowLaunch(context.Context, Ref) error
	AllowSend(context.Context, Ref) error
}

// Launches resolves and validates launchers through the manager's model settings.
type Launches interface {
	Tier(context.Context, string) (Run, error)
	// Presets: a computer's launchers and tiers. byMain: the main conversation asks, which may name any launcher; another
	// Agent is listed only those a start admits.
	Presets(ctx context.Context, machine string, byMain bool) PresetList
	Prepare(context.Context, assistantwire.Device, Run, Named, map[string]any) error
	// PersonaMCP: the sessions launcher starts on machine have Persona's MCP tools, as that computer lists the launcher.
	PersonaMCP(ctx context.Context, machine, launcher string) bool
	StartUnknown(error) bool
}

// Admission is the limit and lock for Agent starts through a2a_create.
type Admission interface {
	Lock() (unlock func())
	ParentTask(context.Context, Ref) (string, error)
	Active(context.Context, Ref, time.Duration) bool
	Legacy(context.Context) ([]DispatchTask, error)
}

// Peers are the external collaborating Agents (assistant/peera2a), which the A2A tools address as peer:<id> beside
// the internal sessions, and the tasks delegated to them (xa2a_…).
type Peers interface {
	// PeerSessions are the enabled peers as a2a_sessions lists them.
	PeerSessions(ctx context.Context) ([]any, error)
	// PeerSend delegates what a2a_send asks of a peer for the conversation (machine, session); todoID is the caller's
	// open to-do, assistant says the caller is an assistant conversation.
	PeerSend(ctx context.Context, machine, session, todoID string, assistant bool, args json.RawMessage) (any, error)
	// PeerRead reads, by address, a peer's card, one of its skills, a delegated task or one of its artifacts.
	PeerRead(ctx context.Context, id string) (any, error)
	// PeerSearch finds the peers' skills that best match a query (a2a_sessions query).
	PeerSearch(ctx context.Context, query string) (any, error)
	// Dispatch carries an exchange between the owner's own sessions through the unified A2A engine: b is the
	// internal runtime's delivery.
	Dispatch(ctx context.Context, b a2aengine.Binding, env a2aengine.Envelope) (a2aengine.Outcome, error)
}

// Roles are the owner's derived roles (tool_policy's extends).
type Roles interface {
	// Spawn is the role a new peer of caller on machine is born with, "" for none: role as the call names it, refused
	// when the policy does not define it for a new Agent or it holds what caller does not.
	Spawn(ctx context.Context, caller Ref, machine, role string) (string, error)
}

// Clock supplies both timestamps and the waits driven by them.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
	Ticker(time.Duration) (<-chan time.Time, func())
	WithTimeout(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
func (wallClock) Ticker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}
func (wallClock) WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

// Dependencies are supplied by the assistant's composition root.
type Dependencies struct {
	Store           func() Store
	Nodes           Nodes
	Machines        Machines
	Visibility      Visibility
	Outbound        Outbound
	Launches        Launches
	Admission       Admission
	Clock           Clock
	RunContext      func() context.Context
	NewSessionID    func() string
	NewID           func() string
	LaunchConfirmed func(context.Context, string, proto.Session)
	WatchOpening    func(ctx context.Context, launchID string, caller, peer Ref) error
	PeerReplied     func(ctx context.Context, peer, target Ref)
	StartTimeout    func() time.Duration
	// Peers: nil leaves external peers out of the A2A tools.
	Peers Peers
	// Hooks: nil runs no lifecycle hooks.
	Hooks Hooks
	// Standing: nil hands the owner's rules to no peer.
	Standing Standing
	// Roles: nil gives no peer a derived role.
	Roles Roles
	Logf  func(string, ...any)
}

// Standing is the owner's standing rules as a new peer Agent is told them (assistant/knowledge); later changes reach it
// as its messages are sent.
type Standing interface {
	// Brief is the rules of the work prompt, titled title, gives a new peer in cwd on machine, on repository repo when
	// named; told records that the peer got them.
	Brief(ctx context.Context, machine, cwd, repo, title, prompt string) (rules string, told func(Ref))
}

// Hooks are the owner's lifecycle hooks over the messages between their sessions (A2ASend, A2AReceived).
type Hooks interface {
	// Send puts the words session from is about to send to the A2ASend rules and returns what to send, as written or
	// as a rule rewrote them; the error is why nothing is sent. fits says whether rewritten words can be sent.
	Send(ctx context.Context, from Ref, cause hookwire.CausalContext, p hookwire.A2APayload, fits func(string) bool) (string, error)
	// Received tells the observe rules that a message reached session to. It waits for none of them.
	Received(ctx context.Context, to Ref, cause hookwire.CausalContext, p hookwire.A2APayload)
}

// Domain owns the A2A messages between peer sessions and the delivery worker's wake signal.
type Domain struct {
	views           readview.Book
	getStore        func() Store
	nodes           Nodes
	machines        Machines
	visibility      Visibility
	outbound        Outbound
	launches        Launches
	admission       Admission
	clock           Clock
	runContext      func() context.Context
	newSessionID    func() string
	newID           func() string
	launchConfirmed func(context.Context, string, proto.Session)
	watchOpening    func(context.Context, string, Ref, Ref) error
	peerReplied     func(context.Context, Ref, Ref)
	startTimeout    func() time.Duration
	hooks           Hooks
	logf            func(string, ...any)
	peers           Peers
	standing        Standing
	roles           Roles
	wake            chan struct{}
	replyMu         sync.Mutex
	repliedTo       map[[2]Ref]time.Time
}

func (s *Domain) noteReply(peer, target Ref) {
	now := s.clock.Now()
	s.replyMu.Lock()
	defer s.replyMu.Unlock()
	if s.repliedTo == nil {
		s.repliedTo = map[[2]Ref]time.Time{}
	}
	for k, at := range s.repliedTo {
		if now.Sub(at) > a2aRetryWindow {
			delete(s.repliedTo, k)
		}
	}
	s.repliedTo[[2]Ref{peer, target}] = now
}

func (s *Domain) alreadyReplied(peer, target Ref, since time.Time) bool {
	s.replyMu.Lock()
	defer s.replyMu.Unlock()
	at, ok := s.repliedTo[[2]Ref{peer, target}]
	return ok && !at.Before(since)
}

func New(deps Dependencies) *Domain {
	if deps.Clock == nil {
		deps.Clock = wallClock{}
	}
	return &Domain{
		getStore: deps.Store, nodes: deps.Nodes, machines: deps.Machines, visibility: deps.Visibility,
		outbound: deps.Outbound, launches: deps.Launches, admission: deps.Admission, hooks: deps.Hooks,
		clock: deps.Clock, runContext: deps.RunContext, newSessionID: deps.NewSessionID, newID: deps.NewID, startTimeout: deps.StartTimeout,
		launchConfirmed: deps.LaunchConfirmed, watchOpening: deps.WatchOpening, peerReplied: deps.PeerReplied, logf: deps.Logf, peers: deps.Peers, standing: deps.Standing, roles: deps.Roles,
		wake: make(chan struct{}, 1),
	}
}

func (s *Domain) config(ctx context.Context) assistantwire.A2AConfig {
	return s.visibility.Config(ctx)
}

func (s *Domain) store() (Store, error) {
	st := s.getStore()
	if st == nil {
		return nil, errA2AUnavailable
	}
	return st, nil
}

// HasStore reports whether durable A2A is available, including when a manager swaps databases.
func (s *Domain) HasStore() bool { return s.getStore() != nil }

// Discoverable reports whether to list the A2A tools for a machine or a bound session.
func (s *Domain) Discoverable(ctx context.Context, ref Ref) bool {
	cfg := s.config(ctx)
	return s.HasStore() && (ref.Session == "" && s.a2aMachineAllowed(ctx, cfg, ref.Machine) || s.a2aAllowed(ctx, cfg, ref))
}

type a2aError string

func (e a2aError) Error() string { return string(e) }
