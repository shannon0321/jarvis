package codex

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assetrecovery"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type Clock interface{ Now() time.Time }

// UnhandledEvent identifies a projection gap without copying native payloads
// that may contain user input, credentials, or tool output.
type UnhandledEvent struct {
	Dialect   string
	SessionID string
	Method    string
	ItemType  string
	Reason    string
}

type Config struct {
	Dialect                        string
	Instance                       string
	Profiles                       []Profile
	ResolveProfile                 func(string) (Profile, bool)
	Instructions                   string
	PersonaExecutable              string
	Clock                          Clock
	Logf                           func(string, ...any)
	Spawner                        Spawner
	TicketIssuer                   TicketIssuer
	OnUnhandledEvent               func(UnhandledEvent)
	ResolveRestrictedAssetRecovery func(string) (launchpolicy.RestrictedAssetRecovery, bool, error)
	OnRestrictedAssetRecovery      func(assetrecovery.Event)
	// State is the file that keeps the sessions across restarts (companion_store.go); "" keeps them in memory only.
	State string
}

type Runtime struct {
	harness.Ownership
	cfg Config
	// engine is the dialect's declaration (harnesspolicy.Engine): its capabilities and what its app-server supports.
	engine harnesspolicy.Engine
	bridge harness.Bridge
	// ctx is the driver's lifetime, which its app-servers end with: the one connection's in the host, a runner's own
	// once Live set it (the driver then outlives each connection, and the host swaps under it).
	ctx      context.Context
	live     bool
	peer     atomic.Pointer[rpc.Peer] // the connection serving now; nil between a runner's connections
	attached chan struct{}            // closed when a connection is attached (callHost), under attachMu
	attachMu sync.Mutex               // not mu: callHost runs under mu (a ticket issued while a session starts)
	mu       sync.Mutex
	starts   map[string]*startFlight
	sessions map[string]*companionSession
	progress *time.Timer
	pending  []func(*rpc.Peer) // notifications from the current update, under mu
	sent     chan struct{}     // closed after that update reaches the writer
	listBuf  []byte            // used only by the sender between consecutive receipts
	notices  []proto.Item
	draining bool // under mu: a runner's older generation, which writes no State (generation.go)
}

type companionSession struct {
	op                                                 sync.Mutex
	row                                                proto.Session
	process                                            *companion
	ready                                              bool
	turn                                               string
	permissionTurn, activePermission, threadPermission string
	lastTurn                                           string
	turnUsage                                          []proto.TokenUsage
	mcpRunning                                         map[string]mcpCall // its running MCP calls, by item id
	usageTotal                                         int64
	contextEvents                                      ContextEvents
	contextConfig                                      ThreadContext
	models                                             map[string]ModelEfforts
	tierRevision                                       uint64
	items                                              []proto.Item
	history                                            string
	revision                                           int
	summary                                            json.RawMessage
	watched                                            bool
	sent                                               int
	deltas                                             map[string]string
	reasoning                                          map[string]*reasoningParts
	live                                               map[string]int
	processIDs                                         map[string]string
	cards                                              map[string]activeCard
	deliveries                                         map[string]delivery
	turns                                              []string
	liveTurn                                           proto.LiveAnchor
	liveInputTurn                                      string
	tools                                              turnTools // what the current turn is at (companion_work.go)
	pendingInput                                       string
	inputRPC                                           *companionInput
	interruption                                       *companionInterrupt
	interrupted                                        map[string]bool
	// Older nodes use this flag to resume a native fork on send after a downgrade.
	resumeOnSend bool
	// stored: listed from State, its items still only in its thread until they are read (companion_store.go).
	stored            bool
	restrictedPolicy  *launchpolicy.RestrictedAssetRecovery
	restrictedMatcher *assetrecovery.Matcher
	restrictedState   assetrecovery.Tracker
	recovery          *activeRecovery
	rebuildingThread  bool
}

type delivery struct {
	accepted bool
	unknown  bool
	until    time.Time // an unknown one keeps its session from being let go until then (deliveryUnknownFor)
}

// deliveryUnknownFor: a turn that an unanswered turn/start did start would have shown by then. A repeat of the message
// is still told its delivery is unknown.
const deliveryUnknownFor = 2 * time.Minute

type companion struct {
	// Serialize native notifications with this process's history projection.
	// Lock before Runtime.mu, never across app-server calls.
	historyMu          sync.Mutex
	r                  *Runtime
	stream             io.ReadWriteCloser
	wire               *Wire
	ctx                context.Context
	cancel             context.CancelFunc
	done               chan struct{}
	used               idlereap.Stamp
	retired, ephemeral bool
	receiving          atomic.Int32
	primary            *companionSession
	threads            map[string]*companionSession
	contextSource      ThreadContextSource
	catalogHome        string
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

func NewRuntime(cfg Config) *Runtime {
	cfg.Dialect = cmp.Or(cfg.Dialect, "codex")
	if cfg.Clock == nil {
		cfg.Clock = wallClock{}
	}
	if cfg.Spawner == nil {
		cfg.Spawner = ExecSpawner{}
	}
	if len(cfg.Profiles) == 0 {
		cfg.Profiles = []Profile{{Name: cfg.Dialect}}
	} else {
		cfg.Profiles = slices.Clone(cfg.Profiles)
	}
	for i, profile := range cfg.Profiles {
		cfg.Profiles[i] = withProfileDefaults(profile, cfg.Dialect)
	}
	r := &Runtime{cfg: cfg, sessions: make(map[string]*companionSession)}
	r.engine, _ = harnesspolicy.EngineOf(cfg.Dialect)
	hooks := harness.BridgeHooks{Lifecycle: r.engine.Lifecycle}
	if cfg.TicketIssuer != nil && cfg.PersonaExecutable != "" {
		hooks.Managed.Ready = r.prepareSupervisorTools
	}
	r.bridge = harness.NewBridge(hooks)
	if err := r.load(); err != nil && cfg.Logf != nil {
		cfg.Logf("%s: read %s: %v", cfg.Dialect, cfg.State, err)
	}
	return r
}

func (r *Runtime) executable() string { return r.engine.AppServer.Executable }

func withProfileDefaults(profile Profile, dialect string) Profile {
	builtin := modelcatalog.ForLauncher(profile.Name, dialect)
	profile.DisplayName = cmp.Or(profile.DisplayName, builtin.DisplayName)
	if !profile.Catalog.Configured() {
		profile.Catalog = builtin.Catalog
	}
	return profile
}

// Live makes ctx the driver's lifetime: a runner calls it once, then Serve for each connection to the host, and the
// app-servers, their turns and their sessions go on from one connection to the next.
func (r *Runtime) Live(ctx context.Context) {
	r.attachMu.Lock()
	r.live = true
	r.setLifetime(ctx)
	r.attachMu.Unlock()
}

// setLifetime runs under attachMu. A runner's lifetime spans host reconnects.
func (r *Runtime) setLifetime(ctx context.Context) {
	r.ctx = ctx
	context.AfterFunc(ctx, func() {
		r.mu.Lock()
		r.stopProgressLocked()
		r.mu.Unlock()
	})
}

// lifetime is the driver's lifetime; nil before Serve or Live.
func (r *Runtime) lifetime() context.Context {
	r.attachMu.Lock()
	defer r.attachMu.Unlock()
	return r.ctx
}

// currentPeer is the connection serving now (nil between connections) and a channel closed once the next is attached.
func (r *Runtime) currentPeer() (*rpc.Peer, <-chan struct{}, bool) {
	r.attachMu.Lock()
	defer r.attachMu.Unlock()
	if r.attached == nil {
		r.attached = make(chan struct{})
	}
	return r.peer.Load(), r.attached, r.live
}

func (r *Runtime) attach(p *rpc.Peer) {
	r.attachMu.Lock()
	r.peer.Store(p)
	if r.attached != nil {
		close(r.attached)
	}
	r.attached = make(chan struct{})
	r.attachMu.Unlock()
}

// callHost calls the host on the connection serving now. A runner's driver whose host went away first calls again on
// the next connection (the host takes a repeat of the same card by its id); in the host, an error ends it as before.
func (r *Runtime) callHost(ctx context.Context, method string, params, out any) error {
	for {
		p, next, live := r.currentPeer()
		if p != nil {
			err := p.Call(ctx, method, params, out)
			var coded *rpc.Error // the host's own answer; anything else is its connection going away
			answered := errors.As(err, &coded) && coded.Code != "node_gone"
			if err == nil || answered || !live || ctx.Err() != nil {
				return err
			}
		}
		select {
		case <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// HostCall calls the host on the connection serving now, waiting for the next one while there is none (a runner's
// own calls: its tickets, its launchers' profiles).
func (r *Runtime) HostCall(ctx context.Context, method string, params, out any) error {
	return r.callHost(ctx, method, params, out)
}

// Busy reports a session running a turn or waiting on a card: a runner then never steps aside for a newer build.
func (r *Runtime) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.starts) > 0 {
		return true
	}
	for _, s := range r.sessions {
		if s.busy(r.cfg.Clock.Now()) {
			return true
		}
	}
	return false
}

func (r *Runtime) Serve(ctx context.Context, conn io.ReadWriteCloser) error {
	if r.engine.Family != harnesspolicy.FamilyAppServer {
		return errors.New("invalid app-server dialect")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	r.attachMu.Lock()
	if !r.live {
		r.setLifetime(ctx)
	}
	r.attachMu.Unlock()
	peer := rpc.New(r.cfg.Dialect, conn)
	peer.OnRequest = r.request
	r.attach(peer)
	defer r.peer.CompareAndSwap(peer, nil)
	done := make(chan error, 1)
	go func() { done <- peer.Serve(ctx, conn) }()
	if r.engine.AppServer.IdleReap {
		go r.idleLoop(ctx)
	}
	launchers := make([]map[string]any, 0, len(r.cfg.Profiles))
	for _, profile := range r.cfg.Profiles {
		entry := map[string]any{"name": profile.Name, "agent": r.cfg.Dialect, "prompt_optional": true}
		if dn := profile.DisplayName; dn != "" {
			entry["display_name"] = dn
		}
		launchers = append(launchers, entry)
	}
	_, draining := r.Held()
	if err := r.Hello(ctx, peer, map[string]any{
		"draining": draining,
		"runtime":  r.cfg.Dialect, "agent": r.cfg.Dialect, "instance": r.cfg.Instance,
		"name": r.executable(), "version": "app-server", "launchers": launchers,
		"caps": map[string]any{
			"start": true, "send": true, "steer": true, "interrupt": true, "fork": true, "rewind": true, "rename": true,
			"archive": true, "close": true, "models": true, "check": true, "readonly": true, "child_session_refs": true,
			"session_catalog": true, "unattended_read_only": true,
			"tool_preparation": r.bridge.ManagedCapabilities(assistantwire.DriverCapabilities{ModelReadback: true, ResumeExisting: true}),
			"modes":            true, "model": true, "send_model_settings": true,
		},
	}); err != nil {
		return err
	}
	r.mu.Lock()
	r.publishLocked() // the sessions State kept, before any of them changes
	r.unlockAndSend()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// open starts an app-server and returns it once it has answered the handshake.
func (r *Runtime) open(ctx context.Context, launch Launch, s *companionSession) (*companion, error) {
	begun := r.cfg.Clock.Now()
	lifetime, cancel := context.WithCancel(r.lifetime())
	stream, err := r.cfg.Spawner.Spawn(lifetime, launch)
	if err != nil {
		cancel()
		return nil, err
	}
	p := &companion{r: r, stream: stream, ctx: lifetime, cancel: cancel, done: make(chan struct{}), primary: s, threads: make(map[string]*companionSession), catalogHome: launch.CatalogHome}
	p.used.Touch(r.cfg.Clock.Now())
	var writeMu sync.Mutex
	p.wire = BindWire(func(frame []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err := stream.Write(append(frame, '\n'))
		return err
	}, p.done, p.event)
	if s != nil {
		r.mu.Lock()
		s.process = p
		r.mu.Unlock()
	}
	stop := context.AfterFunc(lifetime, func() { _ = stream.Close() })
	go func() {
		defer cancel()
		defer stop()
		readErr := scanMessages(stream, 64<<20, p.wire.Receive, func() {
			r.unhandled(s, "", "", "malformed_frame")
		})
		p.wire.Stop()
		close(p.done)
		closeErr := stream.Close()
		if readErr != nil && lifetime.Err() == nil {
			r.unhandled(s, "", "", "stream_read_error")
		}
		p.ended(readErr == nil && closeErr == nil && lifetime.Err() == nil)
	}()
	// Closing the pipes also interrupts initialization if a launcher stops reading.
	stopInit := context.AfterFunc(ctx, func() { _ = p.close() })
	defer stopInit()
	if err := p.wire.Call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "persona", "title": "Persona", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, &p.contextSource); err != nil {
		cancel()
		var refusal *RPCError
		switch {
		case context.Cause(ctx) == harness.ErrOpenTimeout:
			return nil, harness.LaunchTimedOut(launch.Profile)
		case ctx.Err() != nil || errors.As(err, &refusal):
			return nil, err
		}
		detail := "after " + r.cfg.Clock.Now().Sub(begun).Round(100*time.Millisecond).String()
		return nil, &harness.FailedLaunch{Detail: detail, Err: harness.LaunchFailed(launch.Profile, detail)}
	}
	if err := p.wire.Send(map[string]string{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		cancel()
		return nil, err
	}
	return p, nil
}

func (p *companion) close() error {
	p.cancel()
	return p.stream.Close()
}

func (r *Runtime) profile(name string) (Profile, error) {
	if name == "" {
		name = r.cfg.Profiles[0].Name
	}
	if r.cfg.ResolveProfile != nil {
		if profile, ok := r.cfg.ResolveProfile(name); ok {
			return withProfileDefaults(profile, r.cfg.Dialect), nil
		}
	} else {
		for _, profile := range r.cfg.Profiles {
			if profile.Name == name {
				return profile, nil
			}
		}
	}
	return Profile{}, &rpc.Error{Code: proto.CodeNotFound}
}

func (r *Runtime) newSession(profile Profile, cwd string) *companionSession {
	var key [16]byte
	_, _ = rand.Read(key[:])
	id := r.cfg.Dialect + "-" + hex.EncodeToString(key[:])
	at := r.cfg.Clock.Now().UTC()
	row := proto.Session{SessionID: id, Agent: r.cfg.Dialect, Launcher: profile.Name,
		SourceKind: proto.SourceRuntime, SourceInstanceID: r.cfg.Dialect, StartedByPersona: true,
		CanFork: true, Status: proto.StatusIdle, Cwd: cwd, UpdatedAt: at,
		Capabilities: &proto.SessionCapabilities{TurnReceipts: &proto.TurnReceipts{}, Read: true, Send: true, Interrupt: true, Approve: true, Fork: true,
			Harness: &proto.HarnessCapabilities{
				SendWhileBusy: r.engine.SendWhileBusy, ModelSwitchPolicy: r.engine.ModelSwitch,
				SupportedPermissionModes: []string{proto.ModeDefault, proto.ModePlan, proto.ModeBypass, "auto"},
				SupportedEfforts:         slices.Clone(proto.EffortLevels), SupportsFork: true, SupportsNativeArchive: true, InlineFirstPrompt: true,
				PersonaMcp: true, // every thread's app-server mounts the session's Persona MCP server (companion_launch.go)
			}}}
	row.SetStartedAt(at)
	permissions := r.engine.Permissions
	if r.engine.Efforts != nil {
		row.Capabilities.Harness.SupportedEfforts = slices.Clone(r.engine.Efforts)
	}
	row.Capabilities.Harness.LauncherSwitchPolicy = r.engine.LauncherSwitch
	row.Capabilities.Harness.EngineHandoffTarget = r.engine.HandoffTarget

	permissions.Describe(row.Capabilities.Harness)
	return &companionSession{
		row: row, history: id, deltas: make(map[string]string), live: make(map[string]int),
		processIDs: make(map[string]string), cards: make(map[string]activeCard), deliveries: make(map[string]delivery),
	}
}

func (r *Runtime) endTurn(s *companionSession, id string) proto.TerminalTurn {
	input := s.liveTurn
	if s.liveInputTurn != id {
		input = proto.LiveAnchor{}
	}
	s.liveTurn, s.liveInputTurn = proto.LiveAnchor{}, ""
	if s.row.IsSubagent || id == "" {
		return proto.TerminalTurn{}
	}
	return harness.EndTurn(&s.row, proto.LifecycleRef(s.row.SourceThreadID, id), input, r.cfg.Clock.Now(), true)
}

func (r *Runtime) notify(method string, params any) {
	r.mu.Lock()
	r.notifyLocked(method, params)
	r.unlockAndSend()
}

func (r *Runtime) notifyLocked(method string, params any) {
	r.pending = append(r.pending, func(peer *rpc.Peer) { r.notifyPeer(peer, method, params) })
}

func (r *Runtime) unlockAndSend() {
	send := r.unlockForSend()
	send()
}

// unlockForSend reserves the update's place before releasing mu. A caller
// can then deliver it asynchronously without reordering later updates.
func (r *Runtime) unlockForSend() func() {
	batch := r.pending
	r.pending = nil
	peer := r.peer.Load()
	if len(batch) == 0 || peer == nil {
		r.mu.Unlock()
		return func() {}
	}
	prev, sent := r.sent, make(chan struct{})
	r.sent = sent
	r.mu.Unlock()
	return func() {
		if prev != nil {
			<-prev
		}
		for _, send := range batch {
			send(peer)
		}
		close(sent)
	}
}

func (r *Runtime) notifyPeer(p *rpc.Peer, method string, params any) {
	life := r.lifetime()
	if err := p.NotifyContext(life, method, params); err != nil && r.cfg.Logf != nil && life.Err() == nil {
		r.cfg.Logf("%s: publish %s: %v", r.cfg.Dialect, method, err)
	}
}

func (r *Runtime) publishLocked() { r.publishChangedLocked(nil) }

// A native event can update any thread in its process. Keep other
// processes' encoded summaries, including their native thread identity.
// Registry-wide changes and reconnects rebuild the full snapshot.
func (r *Runtime) publishChangedLocked(changed *companion) {
	r.stopProgressLocked()
	ids := make([]string, 0, len(r.sessions))
	for id, s := range r.sessions {
		if !s.ready {
			continue
		}
		if changed == nil || changed == s.process || s.summary == nil {
			raw, err := json.Marshal(s.listed())
			if err != nil {
				return
			}
			s.summary = raw
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	rows := make([]json.RawMessage, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, r.sessions[id].summary)
	}

	// Each summary is fresh json.Marshal output. Later updates replace it,
	// so the ordered writer can join the captured rows without rescanning.
	r.pending = append(r.pending, func(peer *rpc.Peer) {
		r.sendInventory(peer, rows)
	})
}

func (r *Runtime) sendInventory(peer *rpc.Peer, rows []json.RawMessage) {
	buf := append(r.listBuf[:0], `{"sessions":[`...)
	for i, row := range rows {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, row...)
	}
	r.listBuf = append(buf, ']', '}')
	r.notifyPeer(peer, "runtime.sessions", rpc.Marshaled(r.listBuf))
}

func (r *Runtime) upsertLocked(s *companionSession, at int, item proto.Item) {
	if at < 0 {
		at = len(s.items)
	}
	item.Seq = at + 1
	if item.ID == "" {
		item.ID = s.history + "#" + strconv.Itoa(item.Seq)
	}
	if at == len(s.items) {
		s.items = append(s.items, item)
	} else {
		s.items[at] = item
	}
	if s.ready && s.watched {
		from := at
		update := at < len(s.items)-1 || item.Seq <= s.sent
		if update {
			from = s.sent
		}
		r.notifyLocked("session.items", map[string]any{"session_id": s.row.SessionID, "items": []proto.Item{item},
			"history": s.history, "from_seq": from, "to_seq": len(s.items), "update": update})
		s.sent = len(s.items)
	}
}

func (r *Runtime) unhandled(s *companionSession, method, itemType, reason string) {
	r.unhandledWithSeverity(s, method, itemType, reason, proto.NoticeSeverityInfo)
}

func (r *Runtime) unhandledWithSeverity(s *companionSession, method, itemType, reason, severity string) {
	event := UnhandledEvent{Dialect: r.cfg.Dialect, Method: method, ItemType: itemType, Reason: reason}
	r.mu.Lock()
	if s != nil {
		event.SessionID = s.row.SessionID
	}
	kind := cmp.Or(itemType, method, reason)
	item := proto.Item{TS: r.cfg.Clock.Now().UTC(), Role: "system", Kind: proto.KindNotice, Facets: &proto.ItemFacets{
		Native: &proto.NativeRef{Agent: r.cfg.Dialect, Type: kind},
		Notice: &proto.NoticeFacet{Code: proto.NoticeCodeUnknownEvent, Severity: cmp.Or(severity, proto.NoticeSeverityInfo),
			Args: map[string]string{"method": method, "event": kind, "type": kind, "reason": reason}},
	}}
	if s != nil {
		r.upsertLocked(s, -1, item)
	}
	if s == nil || !s.ready {
		item.Seq = len(r.notices) + 1
		item.ID = "notice#" + strconv.Itoa(item.Seq)
		r.notices = append(r.notices, item)
	}
	r.unlockAndSend()
	if fn := r.cfg.OnUnhandledEvent; fn != nil {
		fn(event)
	}
}

// Notices returns diagnostics from unbound processes and startup, when no
// session is available for an item.
func (r *Runtime) Notices() []proto.Item {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.notices)
}

func (p *companion) ended(clean bool) {
	r := p.r
	r.mu.Lock()
	defer r.unlockAndSend()
	if p.retired {
		return
	}
	end := harness.ProcessLost
	if clean && p.primary != nil && r.quietLocked(p.primary) {
		end = harness.ProcessExitedQuietly
	}
	changed := false
	for _, s := range p.threads {
		if s.ready && r.sessions[s.row.SessionID] == s && s.row.Status != proto.StatusOffline {
			r.goOffline(s, end)
			p.cancelCardsLocked(s, "")
			changed = true
		}
		if s.recovery != nil {
			s.recovery.cancel()
			s.recovery = nil
		}
	}
	if life := r.lifetime(); changed && life != nil && life.Err() == nil {
		r.keepLocked()
		r.publishLocked()
	}
}
