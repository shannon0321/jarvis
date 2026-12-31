package agyruntime

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/imagefit"
	"github.com/shannon0321/jarvis/server/internal/keylock"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// UnhandledEvent is a native event the controller could not project.
type UnhandledEvent = agy.UnhandledEvent

// RuntimeConfig wires the node's managed-session inventory and server
// launcher to the Antigravity controller.
type RuntimeConfig struct {
	Profile        modelcatalog.Profile
	Instance       string
	State          string
	Home           string
	Data           string
	ManagedData    string
	CheckLauncher  func(context.Context, string) proto.LauncherCheck
	HostSignedIn   func(context.Context, string) bool
	Window         func(string, string, string) int
	Known          func() []KnownSession
	OwnsSession    func(string) (bool, error)
	CheckPresence  func(string, string) error
	QuerySQLite    func(context.Context, string, string, any) error
	History        func(string) (*agy.Projection, error)
	ContextHistory func(string) agy.ContextSnapshot
	Start          func(ctx context.Context, id, cwd, launcher, ticket string, profile ServerProfile) (Server, error)
	RefreshBinding func(ctx context.Context, id, ticket string) error
	// DisownSession removes the launch record that OwnsSession reports. Every server start leaves one on disk, for the
	// runners after this one too, and a start that brings up no session takes its own back.
	DisownSession func(string) error
	// WorkspaceDirectory verifies a recorded cwd without probing unselected private folders.
	WorkspaceDirectory func(string) string
	// IdleTTL is how long a session's server may sit idle before it is stopped (idle.go); 0 keeps it as long as the
	// controller runs.
	IdleTTL time.Duration
	// MediaBudget is the inline media one request may carry upstream (MediaBudget); 0 gives no media notices.
	MediaBudget int64
	// Elder reports whether an older generation's runner still runs beside this one (generation.go); nil: there is none.
	Elder func() bool
	// Generation names this runner's build on the rows it writes to State, which it shares with the runners before and
	// after it: a runner that starts again tells its own sessions from an older one's by it.
	Generation string

	Logf             func(string, ...any)
	OnUnhandledEvent func(UnhandledEvent)
	OnTurnCompleted  func(ctx context.Context, launcher string)
}

type Runtime struct {
	harness.Ownership
	bridge         harness.Bridge
	cfg            RuntimeConfig
	ctx            context.Context
	peer           *harness.PeerRef // the host's connection: swapped under a runner's driver (Live)
	liveCtx        context.Context  // a runner's lifetime (Live); nil in the host
	served         bool             // a runner's driver loaded its state once
	mu             sync.Mutex
	sessions       map[string]row
	natives        map[string]*native
	turns          map[string][]*turn
	wakes          map[string]*turn // the turn the CLI is at on its own (wake.go)
	stopped        map[string]bool  // under mu: stopped since its last message: what the CLI still says starts no turn
	watermarks     map[string]int64
	pending        map[string]*turnRPC
	publishMu      sync.Mutex
	inventoryMu    sync.Mutex
	inventoryReady bool
	state          stateWriter
	cards          map[string]*pendingInteraction
	elicitations   int
	live           map[string]*liveWork
	attaching      keylock.Map[string]  // by session ID
	catalogs       sync.Map             // launcher name -> catalogSample
	inventoryEpoch uint64               // invalidates reads spanning a change of generation ownership
	draining       bool                 // under mu: a runner's older generation, which writes no State (generation.go)
	elders         map[string]row       // under mu: sessions an older generation still serves, as State had them (leaveToElder)
	left           map[string]time.Time // under mu: of a session left to an older generation, how new State's row was (Adopt)

	setup map[string]chan struct{} // creation or tool binding in progress, under mu
}

type parameters struct {
	OwnershipEpoch *int64               `json:"ownership_epoch"`
	DispatchID     string               `json:"dispatch_id"`
	Skills         []proto.RuntimeSkill `json:"selected_skills"`

	ContextBinding *proto.LaunchBinding `json:"context_binding"`
	ID             string               `json:"session_id"`
	Name           string               `json:"name"`
	Launcher       string               `json:"launcher"`
	ResumeID       string               `json:"resume_session_id"`
	Cwd            string               `json:"cwd"`
	Prompt         string               `json:"prompt"`
	Text           string               `json:"text"`
	WaitForIdle    bool                 `json:"wait_for_idle"`
	Priority       bool                 `json:"interject_background"`
	Automatic      bool                 `json:"supervision_delivery"`
	Context        string               `json:"context"`
	Images         []proto.Image        `json:"images"`
	Model          string               `json:"model"`
	Effort         string               `json:"effort"`
	Mode           string               `json:"mode"`
	Perm           string               `json:"permission_mode"`
	Title          string               `json:"title"`
	Window         *uint32              `json:"main_compact_window"`
	Main           bool                 `json:"is_main"`
	Readonly       bool                 `json:"readonly"`
	CancelQueued   bool                 `json:"cancel_queued"`
	Retire         bool                 `json:"retire"`
	Refresh        bool                 `json:"refresh"`
	Deferred       bool                 `json:"first_input_deferred"`
	Assistant      bool                 `json:"assistant"`
	At             string               `json:"at_item_id"`
	MessageID      string               `json:"client_msg_id"`
	Occurrence     int                  `json:"occurrence"`
	PromptsAfter   *int                 `json:"prompts_after"`
	Restore        string               `json:"restore"`

	Idle *assistantwire.IdleCompaction `json:"idle_compaction"`
}

func NewRuntime(cfg RuntimeConfig) *Runtime {
	if cfg.Profile.DisplayName == "" {
		cfg.Profile = modelcatalog.Builtin("agy")
	}
	r := &Runtime{
		cfg: cfg, inventoryReady: cfg.Data == "", sessions: make(map[string]row), natives: make(map[string]*native),
		turns: make(map[string][]*turn), wakes: make(map[string]*turn), stopped: make(map[string]bool), pending: make(map[string]*turnRPC),
		cards: make(map[string]*pendingInteraction), live: make(map[string]*liveWork), watermarks: make(map[string]int64),
		elders: make(map[string]row), left: make(map[string]time.Time), setup: make(map[string]chan struct{}),
	}
	r.bridge = harness.NewBridge(harness.BridgeHooks{
		PriorityInput: true, Lifecycle: agyEngine.Lifecycle,
		Managed: harness.ManagedRoleHooks{IDPrefix: "agy-", Ready: r.prepareSupervisorTools},
	})
	r.peer = &harness.PeerRef{}
	return r
}

// Live makes ctx the driver's lifetime: a runner calls it once, then Serve for each connection to the host, and the
// language servers, their turns and the sessions go on from one connection to the next.
func (r *Runtime) Live(ctx context.Context) {
	r.mu.Lock()
	r.liveCtx, r.ctx = ctx, ctx
	r.mu.Unlock()
	r.peer.SetLive()
}

// HostCall calls the host on the connection serving a runner's driver, on the next one while there is none.
func (r *Runtime) HostCall(ctx context.Context, method string, params, out any) error {
	return r.peer.Call(ctx, method, params, out)
}

func (r *Runtime) Serve(ctx context.Context, conn io.ReadWriteCloser) error {
	defer func() { // after the servers stopped: what they changed is in State when the controller ends
		if err := r.syncState(); err != nil && r.cfg.Logf != nil {
			r.cfg.Logf("agy: write %s: %v", r.cfg.State, err)
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	r.mu.Lock()
	live, first := r.liveCtx != nil, !r.served
	r.served = true
	r.mu.Unlock()
	if !live { // in the host the servers end with the connection, as before
		defer r.stopServers()
		r.ctx = ctx
	}
	peer := rpc.New("agy", conn)
	peer.Cancels = map[string]bool{"interaction.create": true}
	peer.OnRequest = r.request
	peer.OnEvent = func(event string, _ json.RawMessage) {
		if event == "runtime.hub" {
			go r.refreshBindingsAndPublish(ctx)
		}
	}
	r.peer.Set(peer)
	defer r.peer.Clear(peer)
	if first { // a runner's next connection finds its turns running, not orphaned
		if err := r.load(); err != nil {
			return err
		}
		if r.cfg.Elder != nil && r.cfg.Elder() {
			r.leaveToElder()
		}
		r.settleOrphanedTurns()
	}
	closed := make(chan error, 1)
	go func() { closed <- peer.Serve(ctx, conn) }()
	caps := map[string]any{
		"start": true, "send": true, "segment_outcomes": true, "interrupt": true, "interrupt_queue": true, "assistant": true, "rename": true, "close": true, "priority_input": r.bridge.AcceptsPriorityInput(),
		"fork": true, "archive": true, "readonly": true, "modes": true, "model": true, "models": true, "send_model_settings": true,
		"history": true, "check": true, "session_catalog": true, "tool_preparation": r.bridge.ManagedCapabilities(assistantwire.DriverCapabilities{
			SeparateFirstInput: true, NativeCatalog: true, PrivateCache: true, ModelReadback: true, ResumeExisting: true,
		}),
	}
	_, draining := r.Held()
	if err := r.Hello(ctx, peer, map[string]any{
		"draining": draining,
		"runtime":  "agy", "name": r.cfg.Profile.DisplayName, "agent": "agy", "version": "acp",
		"instance": r.cfg.Instance, "launcher": "agy", "caps": caps, "launchers": []any{r.launcher(Catalog{})},
	}); err != nil {
		return err
	}
	// Not in Serve itself: what it asks a host that goes away only the next host answers, and a runner dials that one
	// once Serve has returned.
	go func() {
		r.refreshBindingsAndPublish(ctx)
		r.loadForkHistory(ctx)
	}()
	go r.watchInventory(ctx)
	select {
	case err := <-closed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// stopServers ends every server: they live as long as the controller.
func (r *Runtime) stopServers() {
	r.mu.Lock()
	natives := make([]*native, 0, len(r.natives))
	for _, n := range r.natives {
		natives = append(natives, n)
	}
	for id := range r.wakes {
		r.dropWakeLocked(id)
	}
	r.mu.Unlock()
	var wg sync.WaitGroup
	for _, n := range natives {
		wg.Go(func() { r.detach(n) })
	}
	wg.Wait()
}

func nativeID(id string) (string, bool) {
	raw, prefixed := strings.CutPrefix(id, "agy-")
	return raw, prefixed && isUUID(raw)
}

func newCascadeID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	id[6], id[8] = id[6]&15|64, id[8]&63|128
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), nil
}

func (r *Runtime) load() error {
	sessions, err := r.readInventory()
	for id, s := range sessions {
		r.restoreLocked(id, s)
	}
	return err
}

// readInventory is the sessions State keeps.
func (r *Runtime) readInventory() (map[string]row, error) { return readInventory(r.cfg.State) }

func readInventory(path string) (map[string]row, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sessions map[string]row
	return sessions, json.Unmarshal(raw, &sessions)
}

// StoredConversationLaunchers indexes the runner's saved launchers by native conversation.
func StoredConversationLaunchers(path string) map[string]string {
	rows, err := readInventory(path)
	if err != nil {
		return nil
	}
	claims := make(map[string]row, len(rows))
	for _, s := range rows {
		if s.Conversation == "" || s.IsSubagent || s.Launcher == "" {
			continue
		}
		p, exists := claims[s.Conversation]
		if !exists || (s.ownsConversation() && !p.ownsConversation()) ||
			s.ownsConversation() == p.ownsConversation() &&
				(s.UpdatedAt.After(p.UpdatedAt) || s.UpdatedAt.Equal(p.UpdatedAt) && s.SessionID < p.SessionID) {
			claims[s.Conversation] = s
		}
	}
	out := make(map[string]string, len(claims))
	for id, s := range claims {
		out[id] = s.Launcher
	}
	return out
}

// restoreLocked lists s, as State kept it. r.mu is held (or r is not serving yet).
func (r *Runtime) restoreLocked(id string, s row) {
	if s.TitleSource == proto.TitleSourceUnknown {
		s.TitleSource = proto.TitleSourceRuntime
	}
	// The managed host's own launch record proves ownership for old inventory rows.
	if !s.StartedByPersona && !s.discovered && !s.Main && !s.Assistant && !s.IsSubagent && s.Conversation != "" && r.cfg.OwnsSession != nil {
		s.StartedByPersona, _ = r.cfg.OwnsSession(s.SessionID)
	}
	if s.Watermark != nil {
		r.watermarks[id] = *s.Watermark
	}
	// Old builds saved the opening phase on prepared conversations that
	// had already opened and were waiting for their first message.
	if s.Status == proto.StatusIdle && !s.Starting && !s.hasInput() && s.StartPhase() != "" {
		s.clearForeground()
	}
	// A timer runs in the server that set it, and this row's has ended. Left standing it was no server's to end: the chat
	// showed its loop for good, and the session never counted as quiet, so no later build's runner could take it over.
	if s.Loop = nil; s.Facets != nil && len(s.Facets.Timers) != 0 {
		facets := *s.Facets
		facets.Timers, s.Facets = nil, &facets
	}
	s.setConversation(s.Conversation)
	r.sessions[id] = s
	r.evictShadowLocked(s)
}

// publishedLocked: the host is told of s: before the first look at the disk, only of what Persona started.
func (r *Runtime) publishedLocked(s row) bool { return r.inventoryReady || s.StartedByPersona }

func (r *Runtime) publish() {
	if r.peer == nil {
		return
	}
	r.publishMu.Lock()
	defer r.publishMu.Unlock()
	r.mu.Lock()
	rows := make([]row, 0, len(r.sessions))
	for id, s := range r.sessions {
		if r.publishedLocked(s) {
			s = r.listRow(s)
			if old, ok := r.elders[id]; ok && unfinished(old) {
				s.Status = proto.StatusOffline // not for being idle: what became of its work is the older runner's to say
			} else if ok {
				harness.MarkOffline((*proto.Session)(&s.sessionRow))
			}
			rows = append(rows, s)
		}
	}
	r.mu.Unlock()
	sort.Slice(rows, func(i, j int) bool { return rows[i].SessionID < rows[j].SessionID })
	_ = r.peer.Notify("runtime.sessions", map[string]any{"sessions": rows})
}

func (r *Runtime) persistLocked(s row) error {
	before, found := r.sessions[s.SessionID]
	s.discovered = false
	s.setConversation(s.Conversation)
	r.sessions[s.SessionID] = s
	evicted, hadEvicted := r.evictShadowLocked(s)
	err := r.saveInventoryLocked()
	if err != nil {
		if found {
			r.sessions[s.SessionID] = before
		} else {
			delete(r.sessions, s.SessionID)
		}
		if hadEvicted {
			r.sessions[evicted.SessionID] = evicted
		}
	}
	return err
}

func (r *Runtime) saveInventoryLocked() error {
	if r.draining {
		return nil // the current generation's runner writes State (generation.go)
	}
	durable := make(map[string]row, len(r.sessions))
	for id, session := range r.sessions {
		if old, ok := r.elders[id]; ok {
			durable[id] = old // work under way stays so in State, for the next start to settle should the older runner end with us
		} else if !session.discovered {
			if seen, ok := r.watermarks[id]; ok {
				w := seen
				session.Watermark = &w
			} else {
				session.Watermark = nil
			}
			session.Generation = r.cfg.Generation
			durable[id] = session
		}
	}
	raw, err := json.Marshal(durable)
	if err != nil {
		return err
	}
	r.queueStateLocked(raw)
	return nil
}

func (r *Runtime) update(s row) error {
	r.mu.Lock()
	err := r.persistLocked(s)
	r.mu.Unlock()
	if err == nil {
		r.publish()
	}
	return err
}

func (r *Runtime) lookup(ctx context.Context, id string) (row, error) {
	r.mu.Lock()
	s, ok := r.findSessionLocked(id)
	epoch := r.inventoryEpoch
	valid := ok && (r.inventoryReady || s.StartedByPersona)
	r.mu.Unlock()
	if valid {
		return s, nil
	}
	rows, err := r.refreshInventory(ctx)
	unlaunched := err == nil && r.unlaunched(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.findSessionLocked(id); ok && (r.inventoryReady || s.StartedByPersona) {
		return s, nil
	}
	missing := &rpc.Error{Code: proto.CodeNotFound, Message: "Antigravity conversation is not managed by this node"}
	if err == nil && !r.draining && epoch == r.inventoryEpoch {
		for _, candidate := range rows {
			if candidate.SessionID == id {
				r.sessions[id] = candidate
				return candidate, nil
			}
		}
		if unlaunched && r.setup[id] == nil {
			missing.Data = json.RawMessage(`{"reason":"` + proto.NotFoundUnknownSession + `"}`)
		}
	}
	return row{}, missing
}

// unlaunched reports that no start of session id can have brought up anything, as far as the disk says: no runner of
// another generation is alive, which could be at that start, and none left a launch record. The runner comes first: one
// that ends has written its record by then. Not under mu.
func (r *Runtime) unlaunched(id string) bool {
	if r.cfg.Data == "" || r.cfg.OwnsSession == nil || r.cfg.Elder != nil && r.cfg.Elder() {
		return false
	}
	owned, err := r.cfg.OwnsSession(id)
	return err == nil && !owned
}

var errInventoryChanged = errors.New("inventory ownership changed")

func (r *Runtime) refreshAndPublish(ctx context.Context) {
	if _, err := r.refreshInventory(ctx); err != nil && err != errInventoryChanged && ctx.Err() == nil {
		r.cfg.Logf("agy: refresh conversation inventory: %v", err)
	}
	r.publish()
}

func (r *Runtime) watchInventory(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			r.elderGone()
			r.settleQuietInputs()
			if _, draining := r.Held(); !draining {
				r.refreshAndPublish(ctx)
			}
			r.expireTimers(time.Now())
			r.reapIdle(time.Now())
		}
	}
}

func (r *Runtime) sessionTicket(ctx context.Context, id string) (string, error) {
	var signed struct{ Token string }
	err := r.peer.Call(ctx, "runtime.session_mcp", map[string]string{"session_id": id}, &signed)
	if err == nil && signed.Token == "" {
		err = errors.New("Antigravity session tool authorization was not issued")
	}
	return signed.Token, err
}

// reserveSetup orders ticket issuance with the binding write and keeps the
// session in this generation until setup finishes. I/O runs outside mu.
func (r *Runtime) reserveSetup(ctx context.Context, id string, n *native) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r.mu.Lock()
		if n != nil && r.natives[id] != n {
			r.mu.Unlock()
			return nil, harness.ErrBusy
		}
		prior := r.setup[id]
		if prior == nil {
			done := make(chan struct{})
			r.setup[id] = done
			r.mu.Unlock()
			return func() {
				r.mu.Lock()
				delete(r.setup, id)
				close(done)
				r.mu.Unlock()
			}, nil
		}
		r.mu.Unlock()
		select {
		case <-prior:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// profileFor resolves the session settings the CLI will read at server start.
func (r *Runtime) profileFor(s row) ServerProfile {
	p := ServerProfile{ReadOnly: s.PermissionMode == proto.ModePlan, Bypass: s.PermissionMode == proto.ModeBypass, Assistant: s.Assistant}
	if binding := contextpolicy.Binding(proto.Session(s.sessionRow)); binding != nil && !contextpolicy.Empty(&binding.Policy) {
		launch, _ := harness.ACPContext().Bind(binding) // verified before the binding becomes part of the row
		p.ContextPreset = launch.Preset
		if len(launch.Env) > 0 {
			_, p.CompactOverride, _ = strings.Cut(launch.Env[0], "=")
		}
		return p
	}

	window, configured := s.Window, s.Main && s.Window > 0
	if window == 0 && r.cfg.Window != nil {
		window = uint32(max(r.cfg.Window(s.SessionID, s.Launcher, s.Model), 0))
	}
	if size := uint32(max(int64(cmp.Or(s.ContextWindow, r.knownContextWindow(s))), 0)); size >= 1_000_000 && window != 0 {
		if !configured {
			window = min(window, 960_000)
		}
		window = min(window, size-65_536)
	}
	p.Window = window
	return p
}

// knownContextWindow is the context size the CLI reported for the model a
// session will run before the session reports one itself: a server reads its
// checkpoint window only when it starts.
func (r *Runtime) knownContextWindow(s row) int32 {
	model := s.Model
	if model == "" {
		if sample, found := r.catalogFor(s.Launcher); found {
			model = sample.catalog.Default
		}
	}
	if model == "" {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var size int32
	var at time.Time
	for _, other := range r.sessions {
		if other.Model == model && other.ContextWindow > 0 && !other.UpdatedAt.Before(at) {
			size, at = other.ContextWindow, other.UpdatedAt
		}
	}
	return size
}

func (r *Runtime) start(ctx context.Context, p parameters) (row, error) {
	if _, err := harness.ACPContext().Bind(p.ContextBinding); err != nil {
		return row{}, err
	}
	if p.ResumeID != "" {
		s, err := r.lookup(ctx, p.ResumeID)
		if err != nil {
			return s, err
		}
		done, err := r.Admit(s.SessionID, p.OwnershipEpoch)
		if err != nil {
			return s, err
		}
		defer done()
		if p.ContextBinding != nil && !contextpolicy.Equal(p.ContextBinding, contextpolicy.Binding(proto.Session(s.sessionRow))) {
			release, err := r.reserveSetup(ctx, s.SessionID, nil)
			if err != nil {
				return s, err
			}
			defer release()
			s, err = r.lookup(ctx, s.SessionID)
			if err != nil {
				return s, err
			}
			if running(s) || hasRuntimeWork(s) || s.Archived || s.PendingInteractions > 0 || len(s.Queued) > 0 ||
				p.Prompt != "" || len(p.Images) != 0 {
				return s, contextpolicy.Refuse(contextpolicy.RequiresRebind)
			}
			setContextBinding(&s, p.ContextBinding)
			s.Model, s.Effort = p.ContextBinding.Model, p.ContextBinding.Effort
			n, err := r.attachReserved(ctx, s, r.profileFor(s), matchProfile)
			if err != nil {
				return s, err
			}
			s.setConversation(n.conversation)
			setNativeContext(&s, n)
			return s, r.update(s)
		}
		if p.Prompt == "" && len(p.Images) == 0 {
			return s, nil
		}
		p.ID, p.Text = s.SessionID, p.Prompt
		if err := r.send(ctx, s.SessionID, p); err != nil {
			return s, err
		}
		return r.lookup(ctx, s.SessionID)
	}
	if p.ID != "" {
		done, err := r.Admit(p.ID, p.OwnershipEpoch)
		if err != nil {
			return row{}, err
		}
		defer done()
	}
	if !filepath.IsAbs(p.Cwd) {
		return row{}, errors.New("Antigravity requires an absolute workspace")
	}
	if p.ID == "" {
		id, err := newCascadeID()
		if err != nil {
			return row{}, err
		}
		p.ID = "agy-" + id
	}
	if p.Readonly {
		p.Perm = proto.ModePlan
	} else {
		p.Perm = cmp.Or(p.Perm, harnesspolicy.Agy.DefaultMode())
	}
	if _, valid := nativeID(p.ID); !valid {
		return row{}, errors.New("Antigravity requires an agy UUID session ID")
	}
	release, err := r.reserveSetup(ctx, p.ID, nil)
	if err != nil {
		return row{}, err
	}
	finishSetup := sync.OnceFunc(release)
	defer finishSetup()
	if s, err := r.lookup(ctx, p.ID); err == nil {
		if filepath.Clean(s.Cwd) != filepath.Clean(p.Cwd) || s.Archived {
			return row{}, errors.New("Antigravity session already exists in another workspace or is archived")
		}
		if p.ContextBinding != nil && !contextpolicy.Equal(p.ContextBinding, contextpolicy.Binding(proto.Session(s.sessionRow))) {
			return row{}, contextpolicy.Refuse(contextpolicy.StaleBinding)
		}
		return s, nil
	}
	now := time.Now().UTC()
	s := row{nativeRow: nativeRow{ForkHistory: forkEmpty}, sessionRow: sessionRow{
		SessionID: p.ID, Cwd: p.Cwd, Agent: "agy", Launcher: cmp.Or(p.Launcher, "agy"), TitleSource: proto.TitleSourceRuntime,
		Status: proto.StatusIdle, UpdatedAt: now, StartedByPersona: true, Assistant: p.Assistant,
		Model: p.Model, Effort: p.Effort, PermissionMode: p.Perm,
	}}
	setContextBinding(&s, p.ContextBinding)
	s.applyMainPolicy(p)
	s.SetStartedAt(now)
	s.SetStartPhase(proto.StartSigningIn)
	r.startPhase(s.SessionID, s.StartPhase())
	listed := false
	defer func() {
		if !listed {
			r.abandonStart(s.SessionID)
		}
	}()
	n, err := r.attachReserved(ctx, s, r.profileFor(s), matchProfile)
	if err != nil {
		return row{}, err
	}
	s.setConversation(n.conversation)
	if p.Model != "" || p.Effort != "" {
		sample, found := r.catalogFor(s.Launcher)
		if !found { // no server has listed a model yet, this one neither
			return row{}, errModelsUnread()
		}
		selection, _, err := sample.catalog.selection(p.Model, p.Effort, p.Effort != "")
		if err != nil {
			return row{}, err
		}
		s.Model, s.Effort = selection.ModelID, selection.Effort
	}
	setNativeContext(&s, n)
	r.startPhase(s.SessionID, proto.StartSpawned)
	inline := !p.Deferred && (p.Prompt != "" || len(p.Images) > 0)
	if !inline {
		s.clearForeground()
	}
	if err := r.update(s); err != nil {
		return row{}, err
	}
	listed = true
	if inline {
		finishSetup()
		p.Text = p.Prompt
		if err := r.send(ctx, s.SessionID, p); err != nil {
			return s, err
		}
		return r.lookup(ctx, s.SessionID)
	}
	return s, nil
}

// abandonStart leaves nothing of a start that ends without a session: its server stops, and the launch record goes that
// would keep lookup from saying so. It runs under the start's setup reservation.
func (r *Runtime) abandonStart(id string) {
	r.mu.Lock()
	n := r.natives[id]
	r.mu.Unlock()
	if n != nil {
		r.detach(n)
	}
	if r.cfg.DisownSession == nil {
		return
	}
	if err := r.cfg.DisownSession(id); err != nil && r.cfg.Logf != nil {
		r.cfg.Logf("agy: %s: remove the launch record of its failed start: %v", id, err)
	}
}

func (s *row) applyMainPolicy(p parameters) {
	if p.Window != nil {
		s.Window = *p.Window
	}
	if p.Main {
		s.Main = true
		if p.Idle != nil {
			s.ReleaseMinutes = p.Idle.EffectiveReleaseMinutes()
		}
	}
}

func (r *Runtime) sendTurn(ctx context.Context, s row, flight *turnRPC, p parameters) error {
	before := s
	if r.cfg.CheckPresence != nil {
		if err := r.cfg.CheckPresence(s.SessionID, s.Conversation); err != nil {
			return err
		}
	}
	applyTurnOptions(&s, p)
	s.applyMainPolicy(p)
	policy := matchProfile
	if running(s) {
		// A mode change applies to the next turn the session starts idle.
		policy = anyServer
	} else if s.TurnErrorCode == modelCatalogUnavailable && hasNativeStore(r.dataFor(s.Conversation), s.Conversation) {
		policy = freshServer
	}
	n, err := r.attach(ctx, s, r.profileFor(s), policy)
	if err != nil {
		return err
	}
	if policy == freshServer && n.conversation != s.Conversation {
		return errModelsUnread()
	}
	r.mu.Lock()
	if !p.Assistant && len(p.Images) == 0 && harness.TerminalOnlyCommand(agyEngine.ID, p.Text, n.commands) {
		r.mu.Unlock()
		return rpc.NotSent(i18n.Err("node-agy.terminal_only_command"))
	}
	if r.pending[s.SessionID] == flight {
		flight.native = n
	}
	r.mu.Unlock()
	s.setConversation(n.conversation)
	if s.StartPhase() != "" {
		r.startPhase(s.SessionID, proto.StartToolsReady)
	}
	if policy == freshServer && s.Model != "" && s.Model == before.Model && (p.Effort == "" || p.Effort == before.Effort) {
		// Recovery resumes the selected native variant. A partial list must
		// never negotiate a different effort through the picker.
		if _, ok := n.models[s.Model]; !ok {
			return errModelsUnread()
		}
		s.Effort = before.Effort
	} else if sample, found := r.catalogFor(s.Launcher); found {
		selection, _, err := sample.catalog.selection(s.Model, s.Effort, p.Effort != "")
		if err != nil {
			return err
		}
		s.Model, s.Effort = selection.ModelID, selection.Effort
	} else if p.Effort != "" {
		s.Effort = "" // a level is a variant of the model, and the CLI has named none to switch to
	}
	if s.Model != "" && s.Model != n.appliedModel() {
		if err := n.conn.Call(ctx, acp.MethodSessionSetModel, acp.SetModelRequest{SessionID: n.conversation, ModelID: s.Model}, nil); err != nil {
			if errors.Is(err, acp.ErrClosed) {
				return acp.ErrUnwritten // model selection cannot submit a prompt
			}
			if len(n.models) != 0 || !acp.IsCode(err, acp.CodeInvalidParams) {
				return nativeSendFailure(err)
			}
			if !running(s) && !hasRuntimeWork(s) {
				r.detach(n) // the next send starts a server that may read the list
			}
			return errModelsUnread()
		}
		n.mu.Lock()
		n.model = s.Model
		n.mu.Unlock()
	}
	text := p.Text
	if p.Context != "" {
		text = p.Context + "\n\n" + text
	}
	echo, mediaLevel := 0, s.MediaNotice
	if !harness.CommandOnly(text, len(p.Images)) {
		var notice string
		notice, mediaLevel, echo = r.inputNotices(s, n.correctedStep)
		if notice != "" {
			text = notice + "\n\n" + text
		}
	}
	var blocks []acp.ContentBlock
	if text != "" {
		blocks = append(blocks, acp.Text(text))
	}
	for _, img := range p.Images {
		img = imagefit.Fit(img) // every later request carries it again
		blocks = append(blocks, acp.Image(img.Mime, img.Data))
	}
	beforeStep := lastExportedStep(r.dataFor(n.conversation), n.conversation)
	r.mu.Lock()
	if seen, ok := r.watermarks[s.SessionID]; ok {
		beforeStep = max(beforeStep, seen)
	}
	sentAt := time.Now().UTC()
	cursor := &turnCursor{DispatchID: p.DispatchID, PermissionMode: s.PermissionMode, SentAt: sentAt, Before: beforeStep, ClientMessage: p.MessageID, Priority: p.Priority,
		AfterInterrupt: !s.InterruptedAt.IsZero() && s.UpdatedAt == s.InterruptedAt || s.ActiveTurn != nil && s.ActiveTurn.AfterInterrupt}
	if r.pending[s.SessionID] != flight || ctx.Err() != nil {
		r.mu.Unlock()
		return context.Canceled
	}
	flight.native, flight.cursor, flight.media = n, cursor, mediaLevel
	r.mu.Unlock()
	r.cancelQuestions(s.SessionID)
	if s.StartPhase() != "" {
		s.SetStartPhase(proto.StartFirstInput)
	}
	if !r.reserveInput(before, s, flight, sentAt) {
		return nativeSendFailure(context.Canceled)
	}
	if err := r.prompt(ctx, before, n, cursor, blocks); err != nil {
		return err
	}
	n.correctedStep = max(n.correctedStep, echo)
	return nil
}

// turnRefused withdraws an input the CLI did not take.
func (r *Runtime) turnRefused(before row, t *turn) bool {
	id, cursor := before.SessionID, t.cursor
	r.mu.Lock()
	if t.accepted() {
		r.mu.Unlock()
		return false
	}
	r.turns[id] = slices.DeleteFunc(r.turns[id], func(t *turn) bool { return t.cursor == cursor })
	s := r.sessions[id]
	// A refused continuation didn't supersede the failure it tried to fix.
	if s.ActiveTurn == cursor && before.TurnErrorCode == modelCatalogUnavailable {
		s.TurnErrorCode, s.TurnErrorKind, s.TurnError = before.TurnErrorCode, before.TurnErrorKind, before.TurnError
	}
	r.retireInputLocked(&s, cursor)
	if n := r.natives[id]; n != nil && len(n.held.children) != 0 && !s.hasInput() {
		if work := r.liveLocked(id); work.endChildren(time.Now().UTC(), n.held.children, false) {
			r.applyWorkLocked(&s, work)
		}
		n.held = heldPrompt{}
	}
	if err := r.persistLocked(s); err != nil {
		r.cfg.Logf("agy: save refused turn: %v", err)
		r.sessions[id] = s
	}
	r.startPendingLocked(id)
	r.mu.Unlock()
	r.publish()
	return true
}

func (r *Runtime) launcher(c Catalog) map[string]any {
	return map[string]any{"name": "agy", "display_name": r.cfg.Profile.DisplayName, "agent": "agy", "model": c.Default, "models": c.pickerRows(), "catalog_order": true, "supports_start_effort": true}
}

type catalogSample struct {
	catalog Catalog
}

func (r *Runtime) catalogFor(launcher string) (catalogSample, bool) {
	value, found := r.catalogs.Load(cmp.Or(launcher, "agy"))
	if !found {
		return catalogSample{}, false
	}
	return value.(catalogSample), true
}

// models is the catalog the CLI offered when a session last opened.
func (r *Runtime) models(launcher string) (Catalog, error) {
	if sample, found := r.catalogFor(launcher); found {
		return sample.catalog, nil
	}
	return Catalog{}, fs.ErrNotExist
}

func (r *Runtime) request(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if harness.GenerationMethod(method) {
		return harness.GenerationCall(r, method, raw)
	}
	if _, draining := r.Held(); draining && (method == "session.start" || method == "session.resume") {
		return nil, &rpc.Error{Code: "draining"} // the host starts it on the current generation
	}
	var p parameters
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	switch method {
	case proto.MethodRuntimeInputPermission:
		return proto.RuntimeInputPermission{Mode: r.inputPermission(p.ID)}, nil
	case assistantwire.DeviceSessionPrepareTools:
		return r.bridge.PrepareManagedTools(ctx, raw)
	case "launchers.models", "launchers.check":
		name := cmp.Or(p.Launcher, p.Name)
		if method == "launchers.check" && r.cfg.CheckLauncher != nil {
			return r.cfg.CheckLauncher(ctx, name), nil
		}
		catalog, err := r.models(name)
		if err != nil {
			return nil, err
		}
		if method == "launchers.check" {
			return map[string]any{"ok": true, "model": catalog.Default}, nil
		}
		return proto.LauncherModels{Agent: "agy", Models: catalog.pickerRows(), SupportsStartModel: true, SupportsStartEffort: true, CatalogOrder: true}, nil
	case "sessions.history":
		return r.history(ctx, raw)
	case "session.start", "session.resume":
		s, err := r.start(ctx, p)
		return map[string]any{"session": r.listRow(s)}, err
	}
	s, err := r.lookup(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if harness.NativeMutation(method) {
		done, err := r.Admit(s.SessionID, p.OwnershipEpoch)
		if err != nil {
			return nil, err
		}
		defer done()
	}
	switch method {
	case proto.MethodAckTurns:
		var ack proto.TurnAck
		if err := json.Unmarshal(raw, &ack); err != nil {
			return nil, err
		}
		return nil, r.change(s.SessionID, func(current *row) error {
			harness.AckTurns((*proto.Session)(&current.sessionRow), ack)
			return nil
		})
	case proto.MethodSessionCatalog:
		r.mu.Lock()
		defer r.mu.Unlock()
		var menu proto.RuntimeCatalog
		if n := r.natives[s.SessionID]; n != nil {
			menu.Commands = n.commands
		}
		return menu, nil
	case "session.watch", "session.items":
		items := r.LiveItems(s.SessionID)
		history, end := "agy-node", len(items)
		if end > 0 && items[end-1].Seq != end {
			end = items[end-1].Seq
			history = fmt.Sprintf("agy-node:%d", end/liveTail)
		}
		return map[string]any{"items": items, "history": history, "to_seq": end, "agy_conversation": s.Conversation}, nil
	case "session.unwatch":
		return nil, nil
	case "session.send":
		if len(p.Skills) > 0 {
			p.Context = strings.TrimSpace(p.Context + "\n\n" + harness.SkillContext(p.Skills))
		}
		if err := r.send(ctx, s.SessionID, p); err != nil {
			return nil, err
		}
		r.mu.Lock()
		current := r.sessions[s.SessionID]
		queued := p.MessageID != "" && (current.ActiveTurn != nil && current.ActiveTurn.ClientMessage == p.MessageID && !current.ActiveApplied || slices.ContainsFunc(current.PendingInputs, func(c *turnCursor) bool { return c.ClientMessage == p.MessageID }))
		r.mu.Unlock()
		if queued {
			return map[string]any{"accepted": true, "queued": true}, nil
		}
		return map[string]any{"accepted": true, "delivered": "sent"}, nil
	case "session.interrupt", "session.stop":
		if !p.Retire {
			cancelled := r.interrupt(s.SessionID)
			if p.CancelQueued {
				return map[string]any{"settled": true, "cancelled_queued": cancelled}, nil
			}
			return map[string]bool{"settled": true}, nil
		}
		return nil, r.closeTurn(ctx, s.SessionID)
	case "session.rename":
		return nil, r.change(s.SessionID, func(current *row) error {
			current.Title = strings.TrimSpace(p.Title)
			current.TitleSource = proto.TitleSourceManual
			return nil
		})
	case "session.close":
		return nil, r.closeTurn(ctx, s.SessionID)
	case "session.archive", "session.unarchive":
		return nil, r.change(s.SessionID, func(current *row) error {
			if running(*current) || r.pending[s.SessionID] != nil {
				return &rpc.Error{Code: assistantwire.CodeConversationBusy, Message: "Wait for Antigravity to finish"}
			}
			current.Archived, current.ArchiveOverride = method == "session.archive", true
			return nil
		})
	case "session.modes":
		return nil, r.changeModes(s.SessionID, p)
	case "session.fork", "session.rewind":
		return r.branch(ctx, s, method, p)
	default:
		return nil, fmt.Errorf("unknown Antigravity runtime method %q", method)
	}
}

// Busy reports a turn running, a card waiting, live work or a start: a runner then never steps aside for a newer build.
func (r *Runtime) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, turns := range r.turns {
		if len(turns) > 0 {
			return true
		}
	}
	return len(r.cards) > 0 || len(r.live) > 0 || len(r.wakes) > 0 || len(r.setup) > 0
}
