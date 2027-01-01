// Package claude runs managed Claude Code sessions over the stream-json protocol.
package claude

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type Clock interface{ Now() time.Time }

type wallClock struct{}

// claudeEngine is Claude Code's declaration (harnesspolicy.Engine): what its rows say of a model change and a busy send.
var claudeEngine, _ = harnesspolicy.EngineOf("claude")

func (wallClock) Now() time.Time { return time.Now().UTC() }

type LauncherSpec struct {
	SkillFiles                       map[string]string `json:"skill_files,omitempty"`
	CatalogOnly                      bool
	Catalog                          []proto.ProviderModel
	Name, DisplayName, Binary, Model string
	Args, Env                        []string
	Models                           []proto.AgentModel
}

type UnhandledEvent struct {
	Harness, SessionID, TurnID, EventKind, Reason, RawExcerpt string
	At                                                        time.Time
}

type Config struct {
	Spawner          Spawner
	Clock            Clock
	Logf             func(string, ...any)
	OnUnhandledEvent func(UnhandledEvent)
	TicketIssuer     func(sessionID string) (ticket string, mcpConfigPath string, err error)
	Launchers        func(named, cwd string) []LauncherSpec // those the host lists, with named when it knows it
	Transcript       func(string) string
	Instance         string
	ControlTimeout   time.Duration
	IdleTTL          time.Duration // zero keeps idle workers running
	// State is the file that keeps the sessions across restarts (store.go); "" keeps them in memory only.
	State string
}

type Runtime struct {
	harness.Ownership
	cfg Config
	// live: a runner's driver (Live), whose one connection outlives each host connection; nil in the host.
	live      *connection
	liveMu    sync.Mutex
	mu        sync.Mutex
	sessions  map[string]*session
	publishMu sync.Mutex
	storeMu   sync.Mutex
	kept      map[string]stored // State's records, by session
	draining  bool              // under storeMu: a runner's older generation, which writes no State (generation.go)
}

type connection struct {
	*Runtime
	ctx    context.Context
	peer   *harness.PeerRef
	bridge harness.Bridge
	stale  chan struct{} // the list changed since its last push (publishSoon)
}

type launch struct {
	Binding                                                              *proto.LaunchBinding
	Isolated, TaskWorker                                                 bool
	ID, NativeID, Launcher, Cwd, Model, Mode, Effort, ResumeID, ResumeAt string
	Fork                                                                 bool
}

type session struct {
	recovery         recoveryState
	op               sync.Mutex
	mu               sync.Mutex
	row              proto.Session
	launch           launch
	worker           *worker
	native           bool
	pending          *pendingFork
	overviewControl  bool
	activePermission string
	history          string
	turn             string
	activeTools      []activeTool
	cancelInputRPC   context.CancelFunc
	launching        context.CancelFunc // ends the launch that ready waits for; nil while there is none
	interruption     *interruptFlight
	liveTurn         proto.LiveAnchor
	items            map[string][]proto.Item
	nativeIDs        map[string]string
	watches          map[string]bool
	sent             map[string]*input
	order            []string
	modelResult      chan checkResult
	// stored: listed from State, nothing ran it since: its conversation is its transcript's (store.go).
	stored bool
}

func NewRuntime(cfg Config) *Runtime {
	if cfg.Spawner == nil {
		cfg.Spawner = execSpawner{}
	}
	if cfg.Clock == nil {
		cfg.Clock = wallClock{}
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.ControlTimeout <= 0 {
		cfg.ControlTimeout = 10 * time.Second
	}
	r := &Runtime{cfg: cfg, sessions: make(map[string]*session), kept: make(map[string]stored)}
	if err := r.load(); err != nil {
		cfg.Logf("claude: read %s: %v", cfg.State, err)
	}
	r.reapOrphans()
	return r
}

// Live makes ctx the driver's lifetime: a runner calls it once, then Serve for each connection to the host, and the
// claude processes, their turns and their sessions go on from one connection to the next.
func (r *Runtime) Live(ctx context.Context) {
	c := r.connect(ctx)
	c.peer.SetLive()
	r.liveMu.Lock()
	r.live = c
	r.liveMu.Unlock()
}

func (r *Runtime) connect(ctx context.Context) *connection {
	c := r.newConnection(ctx)
	go c.publishStale()
	go c.idleLoop()
	return c
}

func (r *Runtime) newConnection(ctx context.Context) *connection {
	c := &connection{Runtime: r, ctx: ctx, peer: &harness.PeerRef{}, stale: make(chan struct{}, 1)}
	hooks := harness.BridgeHooks{Lifecycle: claudeEngine.Lifecycle}
	if r.cfg.TicketIssuer != nil {
		hooks.Managed.Ready = c.prepareSupervisorTools
	}
	c.bridge = harness.NewBridge(hooks)
	return c
}

// HostCall calls the host on the connection serving a runner's driver, on the next one while there is none.
func (r *Runtime) HostCall(ctx context.Context, method string, params, out any) error {
	r.liveMu.Lock()
	c := r.live
	r.liveMu.Unlock()
	if c == nil {
		return rpc.ErrClosed
	}
	return c.peer.Call(ctx, method, params, out)
}

func (r *Runtime) Serve(ctx context.Context, conn io.ReadWriteCloser) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	r.liveMu.Lock()
	c := r.live
	r.liveMu.Unlock()
	if c == nil { // in the host: the driver and its processes end with this connection
		c = r.connect(ctx)
	}
	peer := rpc.New("claude", conn)
	peer.OnRequest = c.request
	peer.Cancels = map[string]bool{"interaction.create": true}
	c.peer.Set(peer)
	defer c.peer.Clear(peer)
	closed := make(chan error, 1)
	go func() { closed <- peer.Serve(ctx, conn) }()
	caps := map[string]any{
		"session_catalog": true, "tool_preparation": c.bridge.ManagedCapabilities(assistantwire.DriverCapabilities{ResumeExisting: true}),
	}
	for _, cap := range []string{"start", "send", "interrupt", "interrupt_queue", "rename", "close", "fork", "rewind", "archive", "readonly", "modes", "model", "models", "history", "check"} {
		caps[cap] = true
	}
	var launchers []map[string]any
	for _, l := range r.launchers("", "") {
		launchers = append(launchers, map[string]any{"name": l.Name, "display_name": l.DisplayName,
			"agent": "claude", "model": l.Model, "models": l.Models, "prompt_optional": true})
	}
	_, draining := r.Held()
	if err := r.Hello(ctx, peer, map[string]any{
		"draining": draining, "runtime": "claude", "agent": "claude", "name": "Claude Code",
		"instance": r.cfg.Instance, "caps": caps, "launchers": launchers}); err != nil {
		return err
	}
	c.publish()
	select {
	case err := <-closed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) launchers(named, cwd string) []LauncherSpec {
	if r.cfg.Launchers != nil {
		return r.cfg.Launchers(named, cwd)
	}
	return []LauncherSpec{{Name: "claude", Binary: "claude"}}
}

func (r *Runtime) launcher(name string) (LauncherSpec, error) { return r.launcherFor(name, "") }
func (r *Runtime) launcherFor(name, cwd string) (LauncherSpec, error) {
	for _, l := range r.launchers(name, cwd) {
		if name == "" || l.Name == name {
			l.Binary = cmp.Or(l.Binary, "claude")
			return l, nil
		}
	}
	return LauncherSpec{}, refuse("not_found")
}

func refuse(code string) error { return &rpc.Error{Code: code, Message: code} }

func uuid() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&15|64, b[8]&63|128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func validUUID(id string) bool {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return false
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	return err == nil && len(raw) == 16
}

// list is the sessions' rows, with the transcripts of those State listed that nothing ran since (store.go).
func (c *connection) list() ([]proto.Session, map[string]string) {
	c.mu.Lock()
	sessions := maps.Clone(c.sessions)
	c.mu.Unlock()
	rows := make([]proto.Session, 0, len(sessions))
	var transcripts map[string]string
	for _, id := range slices.Sorted(maps.Keys(sessions)) {
		s := sessions[id]
		s.mu.Lock()
		rows = append(rows, s.snapshot())
		if s.stored {
			if transcripts == nil {
				transcripts = map[string]string{}
			}
			transcripts[id] = s.transcript()
		}
		s.mu.Unlock()
	}
	return rows, transcripts
}

func (s *session) snapshot() proto.Session {
	row := s.row
	row.Status = harness.PublishStatus(row.Status)
	row.SetForkSupport(!row.Archived && !row.Starting && s.turn == "" && len(s.order) == 0 &&
		len(row.Background) == 0 && (s.native || s.launch.Fork))
	row.Background = slices.Clone(row.Background)
	row.Subagents = slices.Clone(row.Subagents)
	row.Queued = slices.Clone(row.Queued)
	return row
}

// publishEvery bounds how often the workers' own events push the session list, which holds every session's row.
const publishEvery = 100 * time.Millisecond

// publishSoon asks for a push without waiting for it: a worker's output is read on, and the events of an interval
// share one push. The push reads the rows when it runs, so it carries the last of them.
func (c *connection) publishSoon() {
	select {
	case c.stale <- struct{}{}:
	default:
	}
}

func (c *connection) publishStale() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.stale:
		}
		c.publish()
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(publishEvery):
		}
	}
}

func (c *connection) publish() {
	c.publishMu.Lock()
	defer c.publishMu.Unlock()
	rows, transcripts := c.list()
	listed := make([]listedRow, len(rows))
	for i, row := range rows {
		listed[i] = listedRow{row: row, transcript: transcripts[row.SessionID]}
	}
	_ = c.peer.NotifyContext(c.ctx, "runtime.sessions", map[string]any{"sessions": listed})
}

type params struct {
	OwnershipEpoch *int64               `json:"ownership_epoch"`
	Skills         []proto.RuntimeSkill `json:"selected_skills"`

	ContextBinding   *proto.LaunchBinding `json:"context_binding"`
	CancelQueued     bool                 `json:"cancel_queued"`
	WaitForIdle      bool                 `json:"wait_for_idle"`
	ID               string               `json:"session_id"`
	TaskID           string               `json:"task_id"`
	ResumeID         string               `json:"resume_session_id"`
	Launcher         string               `json:"launcher"`
	Cwd              string               `json:"cwd"`
	WorkspaceID      string               `json:"workspace_id"`
	Text             string               `json:"text"`
	Context          string               `json:"context"`
	Prompt           string               `json:"prompt"`
	Title            string               `json:"title"`
	Images           []proto.Image        `json:"images"`
	ClientMsgID      string               `json:"client_msg_id"`
	Model            *string              `json:"model"`
	Effort           string               `json:"effort"`
	Mode             string               `json:"permission_mode"`
	Readonly         bool                 `json:"readonly"`
	TaskWorker       bool                 `json:"task_worker"`
	OnlyIdle         bool                 `json:"only_idle"`
	ItemID           string               `json:"item_id"`
	At               string               `json:"at_item_id"`
	Occurrence       int                  `json:"occurrence"`
	PromptsAfter     *int                 `json:"prompts_after"`
	Restore          string               `json:"restore"`
	MessageUUID      string               `json:"message_uuid"`
	SinceSeq         int                  `json:"since_seq"`
	AfterSeq         *int                 `json:"after_seq"`
	BeforeSeq        int                  `json:"before_seq"`
	FromSeq          int                  `json:"from_seq"`
	ThroughSeq       int                  `json:"through_seq"`
	Limit            int                  `json:"limit"`
	Turns            int                  `json:"turns"`
	VisibleExchanges bool                 `json:"visible_exchanges"`
	History          string               `json:"history"`
	Since            time.Time            `json:"since"`
	Until            time.Time            `json:"until"`
	Cursor           string               `json:"cursor"`
	Refresh          bool                 `json:"refresh"`
	LazyImages       bool                 `json:"lazy_images"`
}

func (c *connection) request(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p params
	if len(raw) > proto.MessageBodyLimit {
		return nil, refuse("request_too_large")
	}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	if harness.GenerationMethod(method) {
		out, err := harness.GenerationCall(c, method, raw)
		if err == nil {
			c.publish()
		}
		return out, err
	}
	if id := harness.MutationID(method, p.ID, p.ResumeID); id != "" && harness.NativeMutation(method) {
		done, err := c.Admit(id, p.OwnershipEpoch)
		if err != nil {
			return nil, err
		}
		defer done()
	}
	switch method {
	case assistantwire.DeviceSessionPrepareTools:
		return c.bridge.PrepareManagedTools(ctx, raw)
	case "session.start":
		if _, draining := c.Held(); draining {
			return nil, refuse("draining") // the host starts it on the current generation
		}
		return c.start(ctx, p)
	case "session.resume":
		return c.resume(ctx, p)
	case "launchers.models":
		return c.models(ctx, p)
	case "launchers.check":
		return c.check(ctx, p)
	case "sessions.history":
		return c.history(p)
	}
	id, child, _ := strings.Cut(p.ID, "@")
	c.mu.Lock()
	s := c.sessions[id]
	c.mu.Unlock()
	if s == nil {
		return nil, refuse("not_found")
	}
	switch method {
	case proto.MethodAckTurns:
		var ack proto.TurnAck
		if err := json.Unmarshal(raw, &ack); err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if harness.AckTurns(&s.row, ack) {
			c.keepLogged(s.record())
			c.publishSoon()
		}
		return nil, nil
	case proto.MethodSessionCatalog:
		s.mu.Lock()
		defer s.mu.Unlock()
		var menu proto.RuntimeCatalog
		if s.worker != nil {
			menu.Commands = s.worker.commands
			return menu, s.worker.catalogErr
		}
		return menu, nil
	case proto.MethodRuntimeInputPermission:
		s.mu.Lock()
		defer s.mu.Unlock()
		var mode string
		if s.worker != nil && !s.row.IsSubagent && !s.row.Archived && s.row.ReadOnlyReason == "" && s.row.Status == proto.StatusWorking {
			mode = s.activePermission
		}
		return proto.RuntimeInputPermission{Mode: mode}, nil
	case "session.items", "session.watch", "session.unwatch", "session.item", "session.image":
		return c.read(method, s, child, p)
	}
	if child != "" {
		return nil, refuse("unsupported")
	}
	if method == "session.interrupt" || method == "session.stop" {
		return c.interrupt(ctx, s, p.CancelQueued)
	}
	if method == "session.close" && !p.OnlyIdle {
		s.stopLaunch()
	}
	s.op.Lock()
	defer s.op.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	listed := c.sessions[id] == s
	c.mu.Unlock()
	if !listed { // its start failed, or it went to another runner, while this waited
		if method == "session.close" {
			return nil, nil
		}
		return nil, unsent(refuse("not_found"))
	}
	s.mu.Lock()
	if w := s.worker; w != nil {
		w.used.Touch(c.cfg.Clock.Now())
	}
	s.mu.Unlock()
	switch method {
	case "session.send":
		s.mu.Lock()
		busy := s.turn != "" || len(s.row.Queued) != 0
		s.mu.Unlock()
		if p.WaitForIdle && busy {
			return nil, &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: json.RawMessage(`{"delivered":"none"}`)}
		}
		return c.send(ctx, s, p)
	case proto.MethodBackgroundTaskStop:
		s.mu.Lock()
		w := s.worker
		owned := s.overviewControl && slices.ContainsFunc(s.row.Background, func(task proto.BackgroundTask) bool {
			return task.ID == p.TaskID && task.CanStop
		})
		s.mu.Unlock()
		if w == nil || !owned {
			return nil, refuse(proto.CodeNotFound)
		}
		_, err := w.control(ctx, c.cfg.ControlTimeout, map[string]any{"subtype": "stop_task", "task_id": p.TaskID})
		return map[string]bool{"ok": err == nil}, err
	case "session.cancel_async_message":
		return c.cancelInput(ctx, s, p)
	case "session.modes":
		return c.modes(ctx, s, p)
	case "session.fork", "session.rewind":
		return c.branch(ctx, s, p, method == "session.rewind")
	case "session.close":
		s.mu.Lock()
		if p.OnlyIdle && !s.idle() {
			s.mu.Unlock()
			return nil, refuse("agent_busy")
		}
		w := s.worker
		if p.OnlyIdle && w != nil && s.quiet(c.cfg.Clock.Now()) {
			c.bridge.ProcessEnded(&s.row, false, harness.ProcessExitedQuietly)
		} else if !p.OnlyIdle {
			harness.ClearIdleStop(&s.row)
		}
		s.worker = nil
		c.finishTurn(s, proto.StatusOffline)
		s.discardQueue()
		s.cancelCards(w)
		c.clearDeltas(s)
		rec := s.record()
		s.mu.Unlock()
		if w != nil {
			w.stop()
		}
		c.keepLogged(rec)
	case "session.rename":
		if strings.TrimSpace(p.Title) == "" {
			return nil, refuse("invalid_title")
		}
		s.mu.Lock()
		s.row.Title, s.row.TitleManual, s.row.TitleSource = strings.TrimSpace(p.Title), true, proto.TitleSourceManual
		rec := s.record()
		s.mu.Unlock()
		c.keepLogged(rec)
	case "session.archive", "session.unarchive":
		s.mu.Lock()
		if method == "session.archive" && (s.turn != "" || len(s.row.Queued) != 0) {
			s.mu.Unlock()
			return nil, refuse("conversation_busy")
		}
		s.row.Archived = method == "session.archive"
		rec := s.record()
		s.mu.Unlock()
		c.keepLogged(rec)
	default:
		return nil, refuse("unsupported")
	}
	c.publish()
	return nil, nil
}

func (c *connection) start(ctx context.Context, p params) (any, error) {
	if p.ResumeID == "" && !p.Readonly {
		p.Mode = cmp.Or(p.Mode, harnesspolicy.Claude.DefaultMode())
	}
	if p.Cwd == "" {
		return nil, refuse("invalid_cwd")
	}
	id := p.ID
	if id == "" {
		id = cmp.Or(p.ResumeID, uuid())
	}
	if !validUUID(id) || p.ResumeID != "" && p.ResumeID != id {
		return nil, refuse("invalid_session_id")
	}
	l, err := c.launcher(p.Launcher)
	if err != nil {
		return nil, err
	}
	if p.Readonly {
		if p.Mode != "" && p.Mode != proto.ModePlan {
			return nil, refuse("readonly_unsupported")
		}
		p.Mode = proto.ModePlan
	}
	if !validMode(p.Mode) {
		return nil, refuse("invalid_permission_mode")
	}
	model := l.Model
	if p.Model != nil {
		model = *p.Model
	}
	if model != "" && !proto.ValidModelID(model) {
		return nil, refuse("invalid_model")
	}
	if !validEffort(p.Effort) {
		return nil, refuse("invalid_effort")
	}
	if _, err := l.selection(model, p.Effort); err != nil {
		return nil, err
	}
	start := launch{Binding: p.ContextBinding, Isolated: l.CatalogOnly, TaskWorker: p.TaskWorker, ID: id, ResumeID: p.ResumeID, Cwd: p.Cwd, Launcher: l.Name, Model: model, Mode: p.Mode, Effort: p.Effort}
	s := c.newSession(start)
	s.row.WorkspaceID, s.row.Starting = p.WorkspaceID, true
	s.op.Lock()
	defer s.op.Unlock()
	ctx, release, err := c.beginInputRPC(ctx, s) // a Stop ends the start, and its message with it
	if err != nil {
		return nil, err
	}
	defer release()
	c.mu.Lock()
	if c.sessions[id] != nil {
		c.mu.Unlock()
		return nil, refuse("session_exists")
	}
	c.sessions[id] = s
	c.mu.Unlock()
	p.Text = cmp.Or(p.Text, p.Prompt)
	c.publish() // as starting: the host finds it there for a Stop or a Close
	_, err = c.ready(ctx, s)
	if err == nil {
		err = c.keepSession(s) // before it is listed as started: a restart lists it again under this id
	}
	if err == nil {
		s.mu.Lock()
		s.row.Starting = false
		s.mu.Unlock()
		c.publish()
		if p.Text != "" || len(p.Images) != 0 {
			_, err = c.send(ctx, s, p)
		}
	}
	if err != nil {
		var uncertain *rpc.Error
		if errors.As(err, &uncertain) && uncertain.Code == "assistant_delivery_unknown" {
			return nil, err
		}
		s.mu.Lock()
		w := s.worker
		s.worker = nil
		s.mu.Unlock()
		if w != nil {
			w.stop()
		}
		c.mu.Lock()
		delete(c.sessions, id)
		c.mu.Unlock()
		c.forget(id)
		c.publish()
		return nil, err
	}
	s.mu.Lock()
	row := s.snapshot()
	s.mu.Unlock()
	return map[string]any{"session": row}, nil
}

func (c *connection) resume(ctx context.Context, p params) (any, error) {
	if !validUUID(p.ResumeID) || p.ID != "" && p.ID != p.ResumeID {
		return nil, refuse("invalid_session_id")
	}
	if p.Readonly {
		if p.Mode != "" && p.Mode != proto.ModePlan {
			return nil, refuse("readonly_unsupported")
		}
		p.Mode = proto.ModePlan
	}
	c.mu.Lock()
	s := c.sessions[p.ResumeID]
	c.mu.Unlock()
	if s == nil {
		return c.start(ctx, p)
	}
	s.op.Lock()
	defer s.op.Unlock()
	ctx, release, err := c.beginInputRPC(ctx, s) // as in a start
	if err != nil {
		return nil, err
	}
	defer release()
	s.mu.Lock()
	archived, offline := s.row.Archived, s.worker == nil
	previous := s.launch
	requested := s.row.RequestedModel
	s.mu.Unlock()
	if archived {
		return nil, refuse("conversation_archived")
	}
	if p.ContextBinding != nil && !contextpolicy.Equal(p.ContextBinding, previous.Binding) && !offline {
		return nil, contextpolicy.Refuse(contextpolicy.RequiresRebind)
	}
	if p.Launcher != "" && p.Launcher != previous.Launcher {
		if !offline {
			return nil, refuse("agent_busy")
		}
		launcher, err := c.launcher(p.Launcher)
		if err != nil {
			return nil, err
		}
		if previous.Isolated || launcher.CatalogOnly {
			return nil, refuse("invalid_launcher")
		}
		if p.Model == nil {
			p.Model = &launcher.Model
		}
	}
	if _, err := c.modes(ctx, s, p); err != nil {
		return nil, err
	}
	if offline {
		s.mu.Lock()
		s.launch.Launcher = cmp.Or(p.Launcher, s.launch.Launcher)
		s.launch.Binding = cmp.Or(p.ContextBinding, s.launch.Binding)
		s.row.Launcher = s.launch.Launcher
		s.mu.Unlock()
		if _, err := c.ready(ctx, s); err != nil {
			s.mu.Lock()
			s.launch = previous
			s.row.Launcher, s.row.Model = previous.Launcher, previous.Model
			s.row.Effort, s.row.PermissionMode = previous.Effort, cmp.Or(previous.Mode, proto.ModeDefault)
			s.row.RequestedModel = requested
			rec := s.record()
			s.mu.Unlock()
			c.keepLogged(rec)
			c.publish()
			return nil, err
		}
	}
	p.Text = cmp.Or(p.Text, p.Prompt)
	if p.Text != "" || len(p.Images) > 0 {
		if _, err := c.send(ctx, s, p); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	row, rec := s.snapshot(), s.record()
	s.mu.Unlock()
	c.keepLogged(rec)
	c.publish()
	return map[string]any{"session": row}, nil
}

// untitled is a session's title until its first message titles it (promptTitle) or someone names it.
const untitled = "Claude Code"

func (r *Runtime) newSession(l launch) *session {
	now := r.cfg.Clock.Now()
	row := proto.Session{SessionID: l.ID, SourceKind: proto.SourceRuntime, Cwd: l.Cwd, Title: untitled, Agent: "claude",
		AgentSurface: "cli", Launcher: l.Launcher, Model: l.Model, PermissionMode: cmp.Or(l.Mode, proto.ModeDefault), Effort: l.Effort,
		Status: proto.StatusIdle, StartedByPersona: true, UpdatedAt: now, CanFork: true, Facets: &proto.SessionFacets{InstructionFiles: []string{}},
		Capabilities: &proto.SessionCapabilities{TurnReceipts: &proto.TurnReceipts{}, Read: true, Send: true, Interrupt: true, Approve: true, Fork: true, Rename: proto.Bool(true), Close: proto.Bool(true),
			Rewind: proto.Bool(true), Modes: proto.Bool(true), Model: proto.Bool(true), Harness: &proto.HarnessCapabilities{
				SendWhileBusy: claudeEngine.SendWhileBusy, ModelSwitchPolicy: claudeEngine.ModelSwitch,
				LauncherSwitchPolicy: claudeEngine.LauncherSwitch, EngineHandoffTarget: claudeEngine.HandoffTarget,
				SupportedPermissionModes: []string{proto.ModeDefault, proto.ModePlan, proto.ModeBypass, "acceptEdits", "auto"},
				SupportedEfforts:         slices.Clone(proto.EffortLevels), SupportsFork: true, InlineFirstPrompt: true,
				PersonaMcp: r.cfg.TicketIssuer != nil, // the session's own Persona MCP server (process.go)
			}}}
	harnesspolicy.Claude.Describe(row.Capabilities.Harness)
	row.SetStartedAt(now)
	return &session{row: row, launch: l, native: l.ResumeID != "" && !l.Fork, history: uuid(),
		items: make(map[string][]proto.Item), nativeIDs: make(map[string]string), watches: make(map[string]bool), sent: make(map[string]*input)}
}

func (c *connection) open(s *session) error {
	s.mu.Lock()
	if s.launch.Fork && c.cfg.Transcript != nil && c.transcriptPath(s) != "" {
		s.launch.ResumeID, s.launch.ResumeAt, s.launch.Fork = "", "", false
		s.native, s.pending = true, nil
	}
	if s.stored && c.cfg.Transcript != nil {
		_ = s.restoreTranscript(c.transcriptPath(s))
	}
	l := s.launch
	if s.native && !l.Fork {
		l.ResumeID, l.ResumeAt, l.Fork = cmp.Or(l.NativeID, l.ID), "", false
	}
	s.mu.Unlock()
	w, err := c.launch(c.ctx, l, s.modelResult == nil)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.worker, s.activePermission = w, ""
	s.startReading()
	if w.limits.ID != "" {
		s.launch.Isolated = true
		s.launch.Model = w.limits.ID
		s.row.Model = w.limits.ID
	}
	if s.turn == "" { // the turn of a clean retry goes on, whichever launch it takes
		s.row.Status = harness.ReopenedStatus(&s.row)
	}
	harness.ClearIdleStop(&s.row)
	if s.modelResult == nil && !s.native {
		s.row.SetStartPhase(proto.StartSpawned)
		_ = c.peer.Notify(proto.EventStartPhase, proto.StartPhaseEvent{SessionID: s.row.SessionID, Phase: s.row.StartPhase()})
	}
	s.stored = false // its items are this worker's from now on
	s.mu.Unlock()
	go c.follow(s, w)
	return nil
}

func validMode(mode string) bool {
	switch mode {
	case "", proto.ModeDefault, proto.ModePlan, proto.ModeBypass, "acceptEdits", "auto":
		return true
	default:
		return false
	}
}

func validEffort(effort string) bool {
	return effort == "" || proto.ValidModelID(effort)
}

func (c *connection) modes(ctx context.Context, s *session, p params) (any, error) {
	if !validMode(p.Mode) {
		return nil, refuse("invalid_permission_mode")
	}
	if p.Model != nil && *p.Model != "" && !proto.ValidModelID(*p.Model) {
		return nil, refuse("invalid_model")
	}
	if !validEffort(p.Effort) {
		return nil, refuse("invalid_effort")
	}
	s.mu.Lock()
	w := s.worker
	previous := s.launch
	s.mu.Unlock()
	if w != nil && w.limits.ID != "" {
		if p.Model != nil && *p.Model != previous.Model {
			return nil, c.relaunch(ctx, s, w, p) // a closed catalog pins the model at launch
		}
		if !allowedEffort(w.limits, p.Effort) {
			return nil, refuseEffort(w.limits, p.Effort)
		}
	} else if w == nil && previous.Isolated {
		l, err := c.launcher(previous.Launcher)
		if err != nil {
			return nil, err
		}
		if p.Model != nil && *p.Model != previous.Model {
			return nil, refuse("invalid_model")
		}
		if _, err := l.selection(previous.Model, cmp.Or(p.Effort, previous.Effort)); err != nil {
			return nil, err
		}
	}
	apply := func(request map[string]any, commit func()) error {
		if w != nil {
			if _, err := w.control(ctx, c.cfg.ControlTimeout, request); err != nil {
				var rejection *rpc.Error
				if !errors.As(err, &rejection) {
					w.stop()
				}
				return err
			}
		}
		s.mu.Lock()
		commit()
		rec := s.record()
		s.mu.Unlock()
		c.keepLogged(rec)
		c.publish()
		return nil
	}
	if p.Model != nil {
		var model any
		if *p.Model != "" {
			model = *p.Model
		}
		err := apply(map[string]any{"subtype": "set_model", "model": model}, func() {
			harness.SwitchContextModel(&s.row, c.askContext(s, s.worker))
			s.row.Model, s.row.RequestedModel, s.launch.Model = *p.Model, p.Model, *p.Model
			s.row.ModelFallback = nil
		})
		if rejection := (*rpc.Error)(nil); errors.As(err, &rejection) && *p.Model != "" {
			return nil, c.relaunch(ctx, s, w, p) // the CLI refused a model its own list lacks
		} else if err != nil {
			return nil, err
		}
	}
	if p.Mode != "" {
		s.mu.Lock()
		s.activePermission = ""
		s.mu.Unlock()
		err := apply(map[string]any{"subtype": "set_permission_mode", "mode": p.Mode}, func() {
			s.row.PermissionMode, s.launch.Mode = p.Mode, p.Mode
			if w != nil && s.worker == w {
				s.activePermission = p.Mode
			}
		})
		if err != nil {
			return nil, err
		}
	}
	if p.Effort != "" {
		var level any = p.Effort
		if p.Effort == "auto" {
			level = nil
		}
		return nil, apply(map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": level}}, func() {
			s.row.Effort, s.launch.Effort = p.Effort, p.Effort
		})
	}
	return nil, nil
}

func (c *connection) models(ctx context.Context, p params) (any, error) {
	l, err := c.launcher(p.Launcher)
	if err != nil {
		return nil, err
	}
	if l.CatalogOnly {
		return modelcatalog.Declared(proto.ManagedLauncher{Agent: "claude", Model: l.Model, Name: l.Name, Models: l.Catalog}), nil
	}
	models := l.Models
	if len(models) == 0 || p.Refresh {
		probe, cancel := context.WithTimeout(ctx, modelcatalog.ProbeTimeout)
		defer cancel()
		if live, probeErr := c.queryModels(probe, l, p.Cwd); len(live) != 0 {
			models = live
		} else if len(models) == 0 && l.Model != "" {
			models = []proto.AgentModel{{ID: l.Model, Name: l.Model, Default: true}}
		} else if len(models) == 0 {
			err = probeErr
		}
	}
	if models == nil {
		models = []proto.AgentModel{}
	}
	policy := modelcatalog.ForLauncher(l.Name, "claude").Catalog
	return proto.LauncherModels{Agent: "claude", DisplayName: l.DisplayName, Models: policy.Normalize(models),
		CatalogOrder: true, SupportsStartModel: true, SupportsStartEffort: policy.SupportsEffort()}, err
}

type checkResult struct {
	OK     bool   `json:"ok"`
	Model  string `json:"model"`
	Answer string `json:"answer"`
	Error  string `json:"error,omitempty"`
}

func (c *connection) check(ctx context.Context, p params) (any, error) {
	if p.Cwd == "" || p.Prompt == "" {
		return nil, refuse("invalid_check")
	}
	model := ""
	if p.Model != nil {
		model = *p.Model
		if model != "" && !proto.ValidModelID(model) {
			return nil, refuse("invalid_model")
		}
	}
	s := c.newSession(launch{ID: uuid(), Launcher: p.Launcher, Cwd: p.Cwd, Model: model})
	s.modelResult = make(chan checkResult, 1)
	defer func() {
		s.mu.Lock()
		w := s.worker
		s.mu.Unlock()
		if w != nil {
			w.stop()
		}
	}()
	p.Text = p.Prompt
	if _, err := c.send(ctx, s, p); err != nil {
		return nil, err
	}
	select {
	case result := <-s.modelResult:
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *connection) queryModels(ctx context.Context, l LauncherSpec, cwd string) ([]proto.AgentModel, error) {
	w, err := c.launch(ctx, launch{ID: uuid(), Launcher: l.Name, Cwd: cwd}, false)
	if err != nil {
		return nil, err
	}
	defer w.stop()
	go c.follow(nil, w)
	raw, err := w.control(ctx, modelcatalog.ProbeTimeout, map[string]any{"subtype": "initialize"})
	if errors.Is(err, io.EOF) && w.gone() {
		return nil, harness.LaunchFailed(l.Name, w.ending(c.cfg.Clock.Now()))
	}
	if err != nil {
		return nil, err
	}
	return decodeModelCatalog(raw)
}

// Busy reports a session starting, running a turn or waiting on a card: a runner then never steps aside for a newer build.
func (r *Runtime) Busy() bool {
	r.mu.Lock()
	sessions := make([]*session, 0, len(r.sessions))
	for _, s := range r.sessions {
		sessions = append(sessions, s)
	}
	r.mu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		busy := s.launching != nil || s.turn != "" || s.row.Status == proto.StatusWorking || s.row.Status == proto.StatusBlocked
		s.mu.Unlock()
		if busy {
			return true
		}
	}
	return false
}
