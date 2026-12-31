package agyruntime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/launcherdiag"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Server is a running Agent Client Protocol server of one session.
type Server interface {
	Input() io.WriteCloser
	Output() io.ReadCloser
	Done() <-chan struct{}
	Stop() error
}

// ServerProfile is what a server is started with. The CLI reads it once.
type ServerProfile struct {
	// ReadOnly runs the session's plan mode: the CLI asks before every action
	// and the controller refuses each one that changes anything.
	ReadOnly      bool
	NativeHistory bool
	// Window is the checkpoint window in tokens; 0 keeps the owner's preset.
	Window          uint32
	ContextPreset   string
	CompactOverride string
	// Assistant: the session is one of the assistant's conversations, whose skills the node may confine (skillscope).
	Assistant bool
	// Bypass lets the CLI run Persona's own tools without an approval round
	// trip (agyhost.Profile.Bypass).
	Bypass bool
}

// grantsBeyond reports whether a server started with p allows an action
// without asking that a server started with want would ask about.
func (p ServerProfile) grantsBeyond(want ServerProfile) bool { return p.Bypass && !want.Bypass }

// The CLI can return a held prompt during a wake or before the next input
// is applied. Only a distinct applied input takes over the work.
type heldPrompt struct {
	cursor   *turnCursor
	children []string // completion deferred only until the next input is decided
}

// native is the protocol connection a session's turns run on.
type native struct {
	commands          []proto.SlashCommand // guarded by Runtime.mu
	id                string
	server            Server
	conn              *acp.Conn
	profile           ServerProfile
	conversation      string
	contextGeneration string
	initialContext    agy.ContextSnapshot
	contextExport     int // newest exported sequence applied, under Runtime.mu
	contextCycles     int // checkpoint count in that export
	correctedStep     int // last echo addressed by an accepted prompt, serialized by the session input lease
	a2a               bool
	// Exact variants offered on this connection. The launcher-wide picker
	// can already reflect the handshake of a different conversation.
	models map[string]Model
	// tools is the Persona catalog the CLI listed when the server started.
	tools string
	// signIns are the sign-ins tried when the CLI asks for one.
	signIns []string
	// used is when Persona or the CLI last used the server (idle.go).
	used idlereap.Stamp
	// reaped: the reaper stopped it for idleness (idle.go). Under Runtime.mu.
	reaped bool
	held   heldPrompt // under Runtime.mu

	inputMu sync.Mutex // concurrent prompts update the same input annotations file
	mu      sync.Mutex
	model   string
	mode    string
	// forks are the conversations this connection forked: the CLI may still
	// report on them here after they were handed to servers of their own.
	forking int
	forks   map[string]bool
}

func (n *native) forkedHere(conversation string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.forking > 0 || n.forks[conversation]
}

// fork copies the conversation into a new one and releases it on this
// connection, which keeps ignoring what the CLI says about it.
func (n *native) fork(ctx context.Context, cwd string) (string, error) {
	n.mu.Lock()
	n.forking++
	n.mu.Unlock()
	var forked acp.SessionState
	err := n.conn.Call(ctx, acp.MethodSessionFork, acp.SessionRequest{SessionID: n.conversation, Cwd: cwd, McpServers: []acp.McpServer{}}, &forked)
	n.mu.Lock()
	n.forking--
	if err == nil && forked.SessionID != "" {
		if n.forks == nil {
			n.forks = make(map[string]bool)
		}
		n.forks[forked.SessionID] = true
	}
	n.mu.Unlock()
	return forked.SessionID, err
}

func (n *native) appliedModel() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.model
}

func (n *native) alive() bool {
	select {
	case <-n.conn.Done():
		return false
	default:
		return true
	}
}

type stopper struct{ server Server }

func (s stopper) Close() error { return s.server.Stop() }

// attachPolicy says when a session's running server can be reused.
type attachPolicy uint8

const (
	// anyServer reuses a running server whatever it started with, as a busy
	// session must.
	anyServer attachPolicy = iota
	// matchProfile replaces a server started with another profile: another
	// read-only policy or checkpoint window, which the CLI reads only once.
	matchProfile
	// freshServer replaces a running server so it lists the current tools.
	freshServer
)

// attach returns the session's connection, starting a server that opens or
// resumes its conversation when policy does not reuse the running one.
func (r *Runtime) attach(ctx context.Context, s row, profile ServerProfile, policy attachPolicy) (*native, error) {
	release, err := r.reserveSetup(ctx, s.SessionID, nil)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.attachReserved(ctx, s, profile, policy)
}

// attachReserved runs under a setup reservation, so the ticket installed by a
// new server is ordered after any refresh of the server it replaces.
func (r *Runtime) attachReserved(ctx context.Context, s row, profile ServerProfile, policy attachPolicy) (*native, error) {
	defer r.lockAttach(s.SessionID)()
	r.mu.Lock()
	n := r.natives[s.SessionID]
	// Background tasks, subagents and timers are the server's own processes:
	// a new profile waits until they finish rather than ending them, unless
	// the running server would allow without asking what the session's mode
	// now asks about.
	working := hasRuntimeWork(r.sessions[s.SessionID]) && (n == nil || !n.profile.grantsBeyond(profile))
	r.mu.Unlock()
	if n != nil && n.alive() && (policy == anyServer || working || policy == matchProfile && n.profile == profile) {
		n.used.Touch(time.Now())
		return n, nil
	}
	if n != nil {
		r.detach(n)
	}
	n, err := r.startListed(ctx, s, profile)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.natives[s.SessionID] = n
	delete(r.elders, s.SessionID)
	r.mu.Unlock()
	go r.watchNative(n)
	return n, nil
}

// modelWaits are the pauses before a server that listed no model is replaced. modelPatience ends the replacing: the
// caller of a send waits half a minute for it.
var modelWaits = []time.Duration{time.Second, 4 * time.Second}

const modelPatience = 20 * time.Second

// startListed starts the session's server, one that has read its account's models if the session asks for a model.
// A server whose upstream failed while it started lists none, refuses every session/set_model as unknown and reads
// the table again only on a timer of its own, minutes later. Another server reads it at once and resumes the
// conversation the first one opened. One that still lists none is used as it is.
func (r *Runtime) startListed(ctx context.Context, s row, profile ServerProfile) (*native, error) {
	begun := time.Now()
	asked := s.Model != "" || s.Effort != ""
	for attempt := 0; ; attempt++ {
		var n *native
		err := harness.Launch(ctx, r.cfg.Logf, "agy", s.SessionID, cmp.Or(s.Launcher, "agy"), func(ctx context.Context) (err error) {
			n, err = r.startServer(ctx, s, profile)
			return err
		})
		if err != nil || len(n.models) != 0 || !asked || attempt == len(modelWaits) || time.Since(begun)+modelWaits[attempt] > modelPatience {
			return n, err
		}
		r.cfg.Logf("agy: %s: the server listed no model; starting another", s.SessionID)
		_ = n.conn.Close()
		s.Conversation = n.conversation
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(modelWaits[attempt]):
		}
	}
}

// startServer makes one launch (harness.Launch), whose bound ends a stuck
// server so that it releases its session's locks.
func (r *Runtime) startServer(ctx context.Context, s row, profile ServerProfile) (*native, error) {
	if err := harness.CheckWorkdir(s.Cwd); err != nil {
		return nil, harness.MissingDirectoryError(i18n.From(ctx), s.Cwd, s.Conversation != "")
	}
	ticket, err := r.sessionTicket(ctx, s.SessionID)
	if err != nil {
		return nil, err
	}
	startProfile := profile
	startProfile.NativeHistory = r.cfg.ManagedData != "" && r.dataFor(s.Conversation) == r.cfg.Data
	server, err := r.cfg.Start(ctx, s.SessionID, s.Cwd, cmp.Or(s.Launcher, "agy"), ticket, startProfile)
	if err != nil {
		return nil, err
	}
	n := &native{id: s.SessionID, server: server, profile: profile, contextGeneration: identity.NewUUID()}
	n.used.Touch(time.Now())
	n.conn = acp.Start(server.Output(), server.Input(), stopper{server}, &handler{r: r, n: n})
	if err := r.open(ctx, n, s); err != nil {
		_ = n.conn.Close()
		if context.Cause(ctx) == harness.ErrOpenTimeout {
			return nil, errStartTimeout()
		}
		if errors.Is(err, acp.ErrClosed) && harness.CheckWorkdir(s.Cwd) != nil {
			return nil, harness.MissingDirectoryError(i18n.From(ctx), s.Cwd, s.Conversation != "")
		}
		var failed *harness.FailedLaunch
		if errors.As(err, &failed) {
			failed.Err = r.diagnoseStart(ctx, cmp.Or(s.Launcher, "agy"), server, failed.Err)
			return nil, failed
		}
		return nil, r.diagnoseStart(ctx, cmp.Or(s.Launcher, "agy"), server, err)
	}
	return n, nil
}

func (r *Runtime) lockAttach(id string) func() {
	return r.attaching.Lock(id)
}

// open initializes the protocol and opens the session's conversation: a new
// one, or the existing one without replaying its history.
func (r *Runtime) open(ctx context.Context, n *native, s row) error {
	var init acp.InitializeResponse
	if err := n.conn.Call(ctx, acp.MethodInitialize, acp.InitializeRequest{
		ProtocolVersion:    acp.ProtocolVersion,
		ClientCapabilities: acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Form: &struct{}{}}},
		ClientInfo:         acp.Implementation{Name: "persona", Version: r.cfg.Instance},
	}, &init); errors.Is(err, acp.ErrClosed) {
		return &harness.FailedLaunch{Detail: err.Error(), Err: err}
	} else if err != nil {
		return nativeStartFailure(err)
	}
	n.signIns = credentialSignIns(init.AuthMethods)
	tools, _ := r.personaTools(ctx, s)
	n.tools = toolsKey(tools)
	n.a2a = slices.ContainsFunc(tools, func(tool proto.Tool) bool { return assistantwire.IsA2ATool(tool.Name) })
	var rules []string
	if n.a2a {
		rules = append(rules, prompts.RenderInteractiveA2A())
	}
	// The CLI still offers its writing tools, so the model learns from the
	// prompt, not from a refusal that ends its turn, that it can only plan.
	if n.profile.ReadOnly {
		rules = append(rules, prompts.RenderPlanMode())
	}
	var meta json.RawMessage
	if len(rules) != 0 {
		meta, _ = json.Marshal(map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]string{"append": strings.Join(rules, "\n\n")}}})
	}
	var state acp.SessionState
	resume := s.Conversation != "" && hasNativeStore(r.dataFor(s.Conversation), s.Conversation)
	opened := func(raw json.RawMessage, err error) error {
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			return err
		}
		n.conversation = state.SessionID
		if resume && n.conversation == "" {
			n.conversation = s.Conversation
		}
		return nil
	}
	var err error
	if resume {
		err = r.authed(ctx, n, acp.MethodSessionResume, acp.SessionRequest{SessionID: s.Conversation, Cwd: s.Cwd, McpServers: []acp.McpServer{}, Meta: meta}, opened)
	} else {
		err = r.authed(ctx, n, acp.MethodSessionNew, acp.NewSessionRequest{Cwd: s.Cwd, McpServers: []acp.McpServer{}, Meta: meta}, opened)
	}
	if err != nil {
		return nativeStartFailure(err)
	}
	if !isUUID(n.conversation) {
		return errors.New("Antigravity returned an invalid conversation ID")
	}
	if r.cfg.ContextHistory != nil && s.Conversation == n.conversation {
		baseline := r.cfg.ContextHistory(n.conversation)
		n.initialContext = baseline
		n.contextExport, n.contextCycles = baseline.Sequence, baseline.Cycles
	}
	catalog := catalogOf(state.Models)
	n.models = catalog.Models
	if state.Models != nil {
		n.model = state.Models.CurrentModelID
		r.storeCatalog(cmp.Or(s.Launcher, "agy"), catalog)
	}
	if state.Modes != nil {
		n.mode = state.Modes.CurrentModeID
	}
	// Persona owns approvals: the default mode asks before edits and commands.
	if n.mode != "default" && state.Modes != nil && slices.ContainsFunc(state.Modes.AvailableModes, func(m acp.Mode) bool { return m.ID == "default" }) {
		if err := n.conn.Call(ctx, acp.MethodSessionSetMode, acp.SetModeRequest{SessionID: n.conversation, ModeID: "default"}, nil); err != nil {
			return nativeStartFailure(err)
		}
		n.mode = "default"
	}
	return nil
}

// authed calls method and, when the CLI has no usable login, signs in once
// with a method that needs no browser: an API key or cloud credentials from
// the launcher's environment.
func (r *Runtime) authed(ctx context.Context, n *native, method string, params any, observed func(json.RawMessage, error) error) error {
	err := n.conn.CallObserved(ctx, method, params, nil, observed)
	if !acp.IsCode(err, acp.CodeAuthRequired) {
		return err
	}
	for _, id := range n.signIns {
		if n.conn.Call(ctx, acp.MethodAuthenticate, acp.AuthenticateRequest{MethodID: id}, nil) == nil {
			return n.conn.CallObserved(ctx, method, params, nil, observed)
		}
	}
	return err
}

// credentialSignIns are the advertised sign-ins that use credentials the
// environment already holds: an API key, or Agent Platform's application
// default credentials. Interactive logins stay with the owner.
func credentialSignIns(methods []acp.AuthMethod) []string {
	var ids []string
	for _, m := range methods {
		if strings.HasSuffix(m.ID, "-api-key") || m.ID == "agent-platform" {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// diagnoseStart keeps the original refusal and delivery evidence. Only a
// successful check in the same launcher's normal home proves a profile split.
func (r *Runtime) diagnoseStart(ctx context.Context, name string, server Server, err error) error {
	if errors.Is(err, acp.ErrClosed) {
		var detail string
		if host, ok := server.(interface{ StderrTail() string }); ok {
			detail = sanitizeNativeErrorLine(host.StderrTail())
		}
		return &rpc.Error{Code: "unavailable", Message: cmp.Or(detail, i18n.T(i18n.From(ctx), "rpc-errors.agy_start_closed")),
			Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	var re *rpc.Error
	if errors.As(err, &re) && re.Code == proto.TurnErrorNotLoggedIn && r.cfg.HostSignedIn != nil && r.cfg.HostSignedIn(ctx, name) {
		return &rpc.Error{Code: re.Code, Message: launcherdiag.Profile + ": sign-in is unavailable in the isolated profile", Data: []byte(`{"delivered":"none","reason":"launcher_profile_auth"}`)}
	}
	return err
}

func nativeStartFailure(err error) error {
	switch {
	case acp.IsCode(err, acp.CodeAuthRequired):
		return &rpc.Error{Code: proto.TurnErrorNotLoggedIn, Message: "Antigravity is not signed in on this computer", Data: []byte(`{"delivered":"none","reason":"not_logged_in"}`)}
	case acp.IsCode(err, acp.CodeNotFound):
		return &rpc.Error{Code: "not_found", Message: "Antigravity cannot find this conversation", Data: []byte(`{"delivered":"none"}`)}
	}
	return err
}

// personaTools is the Persona catalog the session's binding grants now. A
// session with the collaboration tools gets their routing rule.
func (r *Runtime) personaTools(ctx context.Context, s row) ([]proto.Tool, bool) {
	var listed struct {
		Tools []proto.Tool `json:"tools"`
	}
	query := map[string]any{"session_id": s.SessionID, "assistant": s.Assistant}
	if err := r.peer.Call(ctx, "mcp.tools", query, &listed); err != nil {
		return nil, false
	}
	return listed.Tools, true
}

// toolsKey identifies a tool catalog regardless of its order.
func toolsKey(tools []proto.Tool) string {
	sorted := slices.SortedFunc(slices.Values(tools), func(a, b proto.Tool) int { return cmp.Compare(a.Name, b.Name) })
	raw, _ := json.Marshal(sorted)
	return string(raw)
}

// detach stops a session's server. Its running prompt, if any, ends with the
// connection.
func (r *Runtime) detach(n *native) {
	r.mu.Lock()
	if r.natives[n.id] == n {
		delete(r.natives, n.id)
	}
	if wake := r.wakes[n.id]; wake != nil && wake.n == n {
		r.dropWakeLocked(n.id) // the message that replaces the server takes over; at a shutdown the next start settles it
	}
	r.mu.Unlock()
	_ = n.conn.Close()
}

// watchNative settles what a server leaves when it exits: its background
// tasks and subagents ran in its process group and ended with it, and so do
// the questions the session has open. A server the reaper stopped had none,
// and one another server has replaced leaves the session to that one: the
// session's work and cards may be the new server's by now, so neither touches
// them. (A card the old server raised ends with its own connection.)
func (r *Runtime) watchNative(n *native) {
	<-n.conn.Done()
	r.mu.Lock()
	current := r.natives[n.id]
	if current == n {
		delete(r.natives, n.id)
	}
	var settled bool
	var cancels []context.CancelFunc
	after := func() {}
	if !n.reaped && (current == nil || current == n) {
		if wake := r.wakes[n.id]; wake != nil && wake.n == n { // cut off in the work the CLI began on its own
			after = r.endWakeLocked(n.id, true, unobservedTurn())
		}
		settled = r.settleServerWorkLocked(n.id, true, nil)
		cancels = r.cardCancelsLocked(n.id, func(proto.Interaction) bool { return true })
	}
	r.mu.Unlock()
	_ = n.server.Stop()
	for _, cancel := range cancels {
		cancel()
	}
	after()
	if settled {
		r.publish()
	}
}

func (r *Runtime) settleServerWorkLocked(id string, cancelled bool, failure *turnFailure) bool {
	current, ok := r.sessions[id]
	work := r.live[id]
	if !ok || work == nil {
		return false
	}
	now := time.Now().UTC()
	changed := false
	if cancelled {
		changed = work.settle(now, true)
	} else {
		changed = work.endChildren(now, work.childIDs(), false)
	}
	if changed {
		r.applyWorkLocked(&current, work)
	} else if failure == nil {
		return false
	}
	if failure != nil {
		current.TurnErrorCode, current.TurnErrorKind, current.TurnError = failure.Code, failure.Kind, failure.Message
	}
	current.UpdatedAt = now
	if err := r.persistLocked(current); err != nil {
		r.cfg.Logf("agy: save settled server work: %v", err)
		r.sessions[id] = current
	}
	return true
}

func (r *Runtime) storeCatalog(launcher string, c Catalog) {
	if len(c.Models) == 0 {
		return
	}
	c.Policy = r.cfg.Profile.Catalog
	c.picker = c.pickerRows()
	r.catalogs.Store(launcher, catalogSample{catalog: c})
}

// handler receives what a session's server sends on its own initiative.
type handler struct {
	r *Runtime
	n *native
}

func (h *handler) Notification(method string, params json.RawMessage) {
	h.n.used.Touch(time.Now())
	switch method {
	case acp.MethodSessionUpdate:
		var note acp.SessionNotification
		if err := json.Unmarshal(params, &note); err != nil {
			h.r.reportUnhandled(h.n.id, []UnhandledEvent{{Event: method, Reason: "malformed_update"}})
			return
		}
		h.r.observe(h.n, note)
	case acp.MethodElicitationDone:
		// Form elicitations close with their reply.
	default:
		h.r.reportUnhandled(h.n.id, []UnhandledEvent{{Event: method, Reason: "unknown_notification"}})
	}
}

func (h *handler) Request(ctx context.Context, method string, params json.RawMessage) (any, error) {
	h.n.used.Touch(time.Now())
	switch method {
	case acp.MethodRequestPermission:
		return h.r.permission(ctx, h.n, params)
	case acp.MethodElicitationCreate:
		return h.r.elicit(ctx, h.n, params)
	}
	h.r.reportUnhandled(h.n.id, []UnhandledEvent{{Event: method, Reason: "unknown_request"}})
	return nil, &acp.Error{Code: acp.CodeMethodNotFound, Message: "Persona does not serve " + method}
}

func (h *handler) Malformed(line []byte) {
	if len(line) > 0 && (line[0] == '{' || line[0] == 0) {
		h.r.reportUnhandled(h.n.id, []UnhandledEvent{{Event: "acp", Reason: "malformed_frame"}})
		return
	}
	// A login shell may print a banner before the CLI starts. Its text can
	// carry secrets, so only its size is logged.
	h.r.cfg.Logf("agy: ignored %d bytes of shell output before the protocol", len(bytes.TrimSpace(line)))
}
