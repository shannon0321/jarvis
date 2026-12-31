package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The bus (AGENTS/protocol/protocol.md "Bus"): a service — the assistant (a manager) for now — dials GET /api/v1/bus with a
// token of its own (bustokens.go) and keeps the connection up; the hub starts nothing anywhere. Over it runs
// internal/rpc, one JSON line per WebSocket text message, calls going both ways. A connection first says
// manager.hello; after that the service calls the methods registered with handleBus and publishes the events
// registered with handleBusEvent, and the hub calls it with callBus. The hub knows no service's semantics: each
// method is a handler registered by name. A new connection of an identity replaces the one before; only the current
// one may call or publish.

// busCall answers one method a service calls on its connection c; params is never empty (`{}` at least). An
// *rpc.Error it returns reaches the service with its code.
type busCall func(h *Hub, ctx context.Context, c *busConn, params json.RawMessage) (any, error)

// busEvent takes one event a service published. It runs in the connection's read loop, so it must not block.
type busEvent func(h *Hub, c *busConn, params json.RawMessage)

// The registered methods and events (handleBus, handleBusEvent), filled in by the init functions of the files that
// have the handlers, and only read after that.
var (
	busMethods = map[string]busCall{}
	busEvents  = map[string]busEvent{}
)

// handleBus registers what answers method once a connection said its handshake. Call it from an init function, next
// to the handler:
//
//	func init() { handleBus("notify.request", (*Hub).busNotifyRequest) }
func handleBus(method string, fn busCall) {
	if _, dup := busMethods[method]; dup || method == busHello {
		panic("bus: method registered twice: " + method)
	}
	busMethods[method] = fn
}

// handleBusEvent registers what takes event (a one-way message) once a connection said its handshake; unregistered
// events are dropped.
func handleBusEvent(event string, fn busEvent) {
	if _, dup := busEvents[event]; dup {
		panic("bus: event registered twice: " + event)
	}
	busEvents[event] = fn
}

func init() {
	handleBus("ping", func(*Hub, context.Context, *busConn, json.RawMessage) (any, error) { return map[string]any{}, nil })
}

// busHello is the handshake: the only call a connection may make before it went through.
const busHello = "manager.hello"

// busAssistant is the manager identity the assistant connects as.
const busAssistant = assistantwire.AssistantID

var errBusOffline = errors.New("not connected to the bus")

// errBusDropped is errBusOffline for a call whose request had gone out when the connection dropped (rpc.ErrDropped):
// the other side may have done it.
var errBusDropped = fmt.Errorf("dropped while the call was out: %w", errBusOffline)

// busState is the live connections and the roster (memory only: a service says its handshake again after a hub
// restart).
type busState struct {
	mu       sync.Mutex
	live     map[*busConn]struct{} // every open connection, handshake or not
	current  map[string]*busConn   // the roster: identity id -> the connection whose handshake went through last
	detached map[string]*busConn   // revoked current connections still draining serveBus; busEnded finishes cleanup unless replaced
	stopping bool
	// admission holds foreground calls until the built-in Manager has
	// answered on its current connection. The deadline belongs to the gap.
	admission  chan struct{}
	admitUntil time.Time
	stopped    chan struct{} // closed by stopBus (busPause)
	// Tests shorten these; zero is the protocol's (internal/bus).
	pingEvery, pingTimeout, helloTimeout time.Duration
	// idents keeps the identities instead of h.store (tests without Postgres).
	idents busStore
	// storeErrLog throttles the line for a token lookup the store did not answer; storeDown is until when (UnixNano)
	// dials are answered 503 without a lookup after one failed.
	storeErrLog everyMinute
	storeDown   atomic.Int64
	tokenEpoch  atomic.Uint64 // changed by rotation and revocation before collecting live connections
	// voidErrLog throttles the line for an install code sent over public plaintext that the store could not void
	// (managers.go, voidPlaintextCode).
	voidErrLog everyMinute
	// saidOld: the managers already said to be from before manager.json (no config.own), once each while the hub runs.
	saidOld map[string]bool
	// rosterGen numbers the roster changes (busRosterChanged): an older list never goes out after a newer one.
	rosterGen atomic.Uint64
	// needsYouPush: a managers push for a changed inbox count is on its way (managers.go, inboxNeedsYouPushDelay);
	// under mu. needsYouDelay is that delay for tests; zero is inboxNeedsYouPushDelay.
	needsYouPush  bool
	needsYouDelay time.Duration
	// seen holds per-identity serialized SeeBusIdentity persistence state (including deferred writes during quiesce).
	seenMu sync.Mutex
	seen   map[string]*busSeenEntry
}

type busSeenEntry struct {
	mu      sync.Mutex // serializes SeeBusIdentity writes for this identity
	pending bool
	where   *hubstore.BusIdentity
	gen     uint64
}

// busConn is one service connection.
type busConn struct {
	ident       hubstore.BusIdentity
	ws          *websocket.Conn
	peer        *rpc.Peer
	helloed     chan struct{} // closed once a handshake went through
	once        sync.Once
	closing     sync.Once
	firstReport sync.Once

	// mutesSettled: its first word after the handshake was heard, and the mutes went once more (fleet_link.go).
	mutesSettled atomic.Bool
	// clientsSettled: likewise, and it was told what the apps can take (fleet.clients, clientsSettle).
	clientsSettled, ready atomic.Bool

	// proofKey is the key of its manager's proofs that a request with one of its extensions' tokens came through it
	// (extwire.ProofKey of the token it connected with, extensions_proof.go): made from the token as it connects, kept
	// here only, never stored.
	proofKey string

	// guarded by busState.mu
	presence busPresence
	replaced bool // a newer connection of the identity took over, or its token was revoked
	ended    bool
	// inboxNeedsYou is the inbox's "Needs you" count it reported on this connection (inbox.needs_you, managers.go);
	// nil: none yet. It goes with the connection, so the roster never shows the count of a manager that is away.
	inboxNeedsYou *int

	// roster is the managers event on its way to it (sendRoster): the newest list, its number and the one sent last.
	roster struct {
		mu         sync.Mutex
		want, sent uint64
		list       []busManagerBrief
		sending    bool // a rosterSender runs
	}
}

// busPresence is a connected identity as the roster has it: who, and where its handshake says it runs.
type busPresence struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Name    string `json:"name"`
	Host    string `json:"host,omitempty"`
	OS      string `json:"os,omitempty"`
	Arch    string `json:"arch,omitempty"`
	Deploy  string `json:"deploy,omitempty"`
	Version string `json:"version,omitempty"`
	// Capabilities are what its manager.hello names (assistantwire.Capability*).
	Capabilities []string  `json:"capabilities,omitempty"`
	Since        time.Time `json:"since"`
}

// close sends the close frame saying why; the read loop then ends the connection.
func (c *busConn) close(code websocket.StatusCode, reason string) {
	c.closing.Do(func() { go func() { _ = c.ws.Close(code, reason) }() })
}

// storeDownFor is how long after a failed token lookup the bus answers 503 without another.
var storeDownFor = 2 * time.Second

// busLookupTimeout bounds a token lookup; one that runs out is the store not answering (storeDown).
var busLookupTimeout = 5 * time.Second

// everyMinute lets one thing through a minute (a log line).
type everyMinute struct {
	mu   sync.Mutex
	next time.Time
}

// Allow: the minute since the last one let through is over.
func (e *everyMinute) Allow(now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if now.Before(e.next) {
		return false
	}
	e.next = now.Add(time.Minute)
	return true
}

// busRoutes mounts the bus beside the apps' API: its token is not a device's (auth), and a member hub does not pass
// it on to its center (memberForward).
func (h *Hub) busRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+bus.Path, h.serveBus)
	h.relayRoutes(mux) // the manager's second channel: the connections relayed to it (devices_relay.go)
}

// busCaller is the identity a bus request's bearer token names (the header only: a token in a URL ends up in logs).
// It answers 403 / 401 / 429 itself, as the gate and auth do for the apps: plaintext from the internet is refused,
// and failures from there count against the source like a device token's.
func (h *Hub) busCaller(w http.ResponseWriter, r *http.Request) (hubstore.BusIdentity, bool) {
	public := h.sourceOf(r) == sourcePublic
	if public && r.TLS == nil && !h.cfg.Security.AllowPublicPlaintext {
		h.securityError(w, r, http.StatusForbidden, "tls_required", 0)
		return hubstore.BusIdentity{}, false
	}
	if public {
		if retry := h.devtok.failures.retry(authSourceKey(r), time.Now(), h.cfg.Security); retry > 0 {
			retryAfter(w, retry)
			h.securityError(w, r, http.StatusTooManyRequests, "rate_limited", 0)
			return hubstore.BusIdentity{}, false
		}
	}
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if h.bus.storeDown.Load() > time.Now().UnixNano() {
		// The store failed a moment ago: answered without asking it again, so the dials of an outage cost no query
		// each (a manager retries at most once a minute; anyone else gets no more than this).
		writeErrCode(w, http.StatusServiceUnavailable, bus.CodeStoreUnavailable, errors.New("the hub cannot check tokens right now"))
		return hubstore.BusIdentity{}, false
	}
	// The lookup is the hub's, not the client's: a client hanging up mid-lookup must not cancel it, or its "context
	// canceled" would pass for a store error and shut the bus for everyone (storeDown). Bounded by its own timeout.
	lookup, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), busLookupTimeout)
	ident, ok, err := h.busIdentity(lookup, tok)
	cancel()
	if err != nil && r.Context().Err() != nil {
		return hubstore.BusIdentity{}, false // the client is gone: nobody to answer, and nothing said about the store
	}
	if err != nil {
		// The store did not answer (Postgres restarting): no verdict on the token, so 503, which a service retries.
		// A 401 here would make a standalone manager take its token for revoked and stop.
		// Logged at most once a minute. Not an authentication failure: managers behind one address reconnecting through
		// an outage would lock that address (the user's phone on it too) out of the apps' API. The next storeDownFor
		// is answered without a lookup instead.
		if h.bus.storeErrLog.Allow(time.Now()) {
			h.logf("bus: looking the token up: %v", err)
		}
		h.bus.storeDown.Store(time.Now().Add(storeDownFor).UnixNano())
		writeErrCode(w, http.StatusServiceUnavailable, bus.CodeStoreUnavailable, errors.New("the hub cannot check tokens right now"))
		return hubstore.BusIdentity{}, false
	}
	if ok && ident.Role == bus.RoleManager { // the only role so far
		return ident, true
	}
	failures := 0
	if public {
		failures = h.devtok.failures.fail(authSourceKey(r), time.Now(), h.cfg.Security)
	}
	code := ""
	if strings.HasPrefix(tok, busTokenPrefix) {
		code = bus.CodeTokenRevoked // a bus token the hub has no identity for: revoked, or replaced by a new one
	}
	h.securityError(w, r, http.StatusUnauthorized, code, failures)
	return hubstore.BusIdentity{}, false
}

func (h *Hub) serveBus(w http.ResponseWriter, r *http.Request) {
	epoch := h.bus.tokenEpoch.Load()
	ident, ok := h.busCaller(w, r)
	if !ok {
		return
	}
	if !h.enterWS() {
		http.Error(w, "hub stopping", http.StatusServiceUnavailable)
		return
	}
	defer h.wsHandlers.Done()
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // services are not browsers: no Origin to check
		CompressionMode:    websocket.CompressionContextTakeover,
	})
	if err != nil {
		return
	}
	// The read loop is bound to the request, not to a hang-up: a connection closed with a reason still sends its
	// close frame.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn := bus.NewConn(ctx, ws)
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ") // the one busCaller took
	c := &busConn{ident: ident, proofKey: extwire.ProofKey(tok), ws: ws, peer: rpc.New("h", conn), helloed: make(chan struct{})}
	// A card the hub's own feature asks (fleet.ask) is withdrawn when that feature stops waiting (a tool call whose
	// caller went away, #2597). So is what the manager does for one of the hub's features (extensions.hub_call): a
	// persona_settings change of one of its own settings is a card it holds and a change it makes, and untold it kept
	// the card up and made the change on a later approval, after the assistant had heard the call failed (#5907). A
	// devices.file_call's long file copy / zip likewise stops when the hub's caller goes away (#6113). Ordinary
	// devices.call methods run on: their node may not support cancellation, so stopping the manager would be ambiguous.
	c.peer.Cancels = map[string]bool{assistantwire.MethodFleetAsk: true, assistantwire.MethodFleetAskPrepared: true, extwire.MethodHubCall: true, devicewire.MethodFileCall: true}
	c.peer.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		return h.busRequest(ctx, c, method, params)
	}
	c.peer.OnEvent = func(event string, params json.RawMessage) { h.busEvent(c, event, params) }
	if !h.busAdd(c) {
		_ = ws.Close(websocket.StatusGoingAway, "hub stopping")
		return
	}
	defer h.busEnded(c)
	// A rotation after registration closes c via busHangUp. Recheck only if
	// one overlapped the upgrade, before the peer can serve requests.
	if epoch != h.bus.tokenEpoch.Load() {
		lookup, done := context.WithTimeout(ctx, busLookupTimeout)
		live, valid, err := h.busIdentity(lookup, tok)
		done()
		if err != nil {
			_ = ws.Close(websocket.StatusInternalError, "identity store unavailable")
			return
		}
		if !valid || live.ID != ident.ID || live.Role != ident.Role {
			_ = ws.Close(bus.CloseRevoked, "token changed")
			return
		}
	}
	go func() {
		err := bus.Keepalive(ctx, ws, durationOr(h.bus.pingEvery, bus.PingEvery), durationOr(h.bus.pingTimeout, bus.PingTimeout))
		if ctx.Err() == nil {
			h.logf("bus: [%s] %v: hanging up", ident.ID, err)
			_ = ws.CloseNow()
		}
	}()
	go func() {
		limit := durationOr(h.bus.helloTimeout, bus.HelloTimeout)
		t := time.NewTimer(limit)
		defer t.Stop()
		select {
		case <-c.helloed:
		case <-ctx.Done():
		case <-t.C:
			h.logf("bus: [%s] no %s within %s: hanging up", ident.ID, busHello, limit)
			c.close(bus.CloseRefused, "no handshake in time")
		}
	}()
	_ = c.peer.Serve(ctx, conn)
}

func durationOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// busRequest is the connection's dispatcher: its handshake, then busMethods on the current connection only.
func (h *Hub) busRequest(ctx context.Context, c *busConn, method string, params json.RawMessage) (any, error) {
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage(`{}`)
	}
	if method == busHello {
		return h.managerHello(ctx, c, params)
	}
	if !h.busCurrent(c) {
		return nil, &rpc.Error{Code: bus.CodeStaleConnection, Message: "say " + busHello + " on the current connection first"}
	}
	h.mutesSettle(c)
	h.clientsSettle(c)
	fn, ok := busMethods[method]
	if !ok {
		return nil, &rpc.Error{Code: bus.CodeUnknownMethod, Message: "unknown method " + clip(method, 80)}
	}
	return fn(h, ctx, c, params)
}

func (h *Hub) busEvent(c *busConn, event string, params json.RawMessage) {
	if !h.busCurrent(c) {
		return // before the handshake, or replaced: not heard
	}
	h.mutesSettle(c)
	h.clientsSettle(c)
	if f := busEvents[event]; f != nil {
		f(h, c, params)
	}
}

// refuse answers a handshake it will not take and hangs up a moment later, once the answer went out.
func (c *busConn) refuse(h *Hub, err error) (any, error) {
	h.logf("bus: [%s] %v: hanging up", c.ident.ID, err)
	time.AfterFunc(200*time.Millisecond, func() { c.close(bus.CloseRefused, "wrong identity") })
	return nil, &rpc.Error{Code: bus.CodeWrongIdentity, Message: err.Error()}
}

// busManagerHello is what manager.hello says that the hub keeps for now; the rest (apps, the machine's summary) is
// the follow-up's.
type busManagerHello struct {
	ID           string   `json:"id"`
	Host         string   `json:"host"`
	OS           string   `json:"os"`
	Arch         string   `json:"arch"`
	Deploy       string   `json:"deploy"`
	Version      string   `json:"version"`
	Capabilities []string `json:"capabilities"`
}

// busHelloReply is manager.hello's answer: who the hub knows the service as, the managers, and the assistant's hello
// (assistantwire.Hello: the user's profile as the hub has it, where the assistant runs; empty when not set).
type busHelloReply struct {
	Name     string            `json:"name"`
	Role     string            `json:"role"`
	Managers []busManagerBrief `json:"managers"`
	assistantwire.Hello
	// Devices: hub.json's machines and what the manager that carries them needs (devices_handover.go); only to it.
	Devices *devicewire.Config `json:"devices,omitempty"`
}

type busManagerBrief struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	Online bool   `json:"online"`
}

func (h *Hub) managerHello(ctx context.Context, c *busConn, params json.RawMessage) (any, error) {
	var p busManagerHello
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpc.Error{Code: bus.CodeInvalidParams, Message: err.Error()}
	}
	if p.ID != c.ident.ID {
		return c.refuse(h, fmt.Errorf("manager.hello says %q but the token is %q's", clip(p.ID, 64), c.ident.ID))
	}
	if err := h.busAccept(ctx, c, busPresence{Host: clip(p.Host, 200), OS: clip(p.OS, 40), Arch: clip(p.Arch, 40),
		Deploy: clip(p.Deploy, 40), Version: clip(p.Version, 80), Capabilities: bus.HelloCapabilities(p.Capabilities)}); err != nil {
		return nil, err
	}
	if c.ident.Role == bus.RoleManager && !slices.Contains(p.Capabilities, assistantwire.CapabilityConfigOwn) {
		h.bus.mu.Lock()
		said := h.bus.saidOld[c.ident.ID]
		if h.bus.saidOld == nil {
			h.bus.saidOld = map[string]bool{}
		}
		h.bus.saidOld[c.ident.ID] = true
		h.bus.mu.Unlock()
		if !said {
			h.logf("bus: [%s] is from before manager.json (no %s): the hello no longer carries the manager's defaults "+
				"(owner, notes, Agents, models), so it runs on its built-in ones; update it", c.ident.ID, assistantwire.CapabilityConfigOwn)
		}
	}
	reply := busHelloReply{Name: c.ident.Name, Role: c.ident.Role, Managers: h.busManagers(ctx), Hello: h.assistantHelloFor(ctx, c.ident.ID),
		Devices: h.devicesHello(c.ident.ID)}
	if c.ident.ID == assistantwire.AssistantID && p.Deploy != "child" { // elsewhere, or a service of its own
		reply.LegacyConfig = h.legacyConfig()
	}
	return reply, nil
}

// busAccept makes c its identity's current connection, and hangs up the one it replaces.
func (h *Hub) busAccept(ctx context.Context, c *busConn, p busPresence) error {
	p.ID, p.Role, p.Name, p.Since = c.ident.ID, c.ident.Role, c.ident.Name, time.Now().UTC()
	h.bus.mu.Lock()
	if c.replaced || c.ended {
		h.bus.mu.Unlock()
		return &rpc.Error{Code: bus.CodeStaleConnection, Message: "a newer connection took over"}
	}
	if h.bus.current == nil {
		h.bus.current = map[string]*busConn{}
	}
	old := h.bus.current[c.ident.ID]
	h.bus.current[c.ident.ID] = c
	delete(h.bus.detached, c.ident.ID)
	c.presence = p
	if c.ident.ID == busAssistant && h.slot != nil && !h.cfg.Assistant.External && !c.ready.Load() {
		h.bus.holdManager(time.Now().Add(devicesGoneGrace))
	}
	if old != nil && old != c {
		h.holdDepartingManager(old)
		old.replaced = true
	}
	h.bus.mu.Unlock()
	c.once.Do(func() { close(c.helloed) })
	if old == c {
		return nil // a second handshake on the same connection
	}
	if old != nil {
		old.close(bus.CloseReplaced, "replaced by a newer connection")
	}
	h.logf("bus: [%s] connected: host %q %s/%s, version %q", p.ID, p.Host, p.OS, p.Arch, p.Version)
	h.rowsManagers()
	h.busSeen(ctx, c.ident.ID, &hubstore.BusIdentity{Host: p.Host, OS: p.OS, Arch: p.Arch, Deploy: p.Deploy, Version: p.Version})
	h.busRosterChanged(ctx, c)
	if c.ident.ID == assistantwire.AssistantID {
		// A local Manager's devices.state is sent only after this hello's
		// answer has been applied. Other peers need not carry devices.
		if !h.managedSlot() {
			h.nodeWorkers.Go(func() { h.assistantConnected(c) })
		}
	} else {
		h.managerReconnected(c.ident.ID) // its tools are asked for again (manager_state.go)
	}
	if c.ident.Role == bus.RoleManager {
		h.devicesConnected(c.ident.ID)    // its first report: the sessions the apps watch, watched again (devices_reports.go)
		if _, ok := h.mutesEvent(); !ok { // not in the hello's answer: handed over once they can be read (fleet_link.go)
			h.nodeWorkers.Go(func() { h.mutesRetry(c.ident.ID) })
		}
	}
	return nil
}

func (h *Hub) busAdd(c *busConn) bool {
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	if h.bus.stopping {
		return false
	}
	if h.bus.live == nil {
		h.bus.live = map[*busConn]struct{}{}
	}
	h.bus.live[c] = struct{}{}
	return true
}

func (h *Hub) busEnded(c *busConn) {
	h.bus.mu.Lock()
	delete(h.bus.live, c)
	c.ended = true
	current := h.bus.current[c.ident.ID] == c
	if current {
		delete(h.bus.current, c.ident.ID)
		h.holdDepartingManager(c)
	} else if h.bus.detached[c.ident.ID] == c {
		delete(h.bus.detached, c.ident.ID)
		current = true
	}
	h.bus.mu.Unlock()
	// Each of its connections, a replaced one too: a token its manager dropped while this one went could not be told.
	h.dropLeftManager(c.ident.ID)
	h.retireRelays(c.ident.ID, c) // its idle relay streams (extensions_relays.go)
	if current {
		h.extLost.lost(c.ident.ID, time.Now()) // its extensions may still call for a while (extensions_proof.go)
		h.logf("bus: [%s] disconnected", c.ident.ID)
		if c.ident.Role == bus.RoleManager {
			h.nodeWorkers.Go(func() { h.devicesGone(c.ident.ID) }) // its machines (devices_reports.go)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h.busSeen(ctx, c.ident.ID, nil)
		h.busRosterChanged(ctx, nil)
		h.rowsManagers()
	}
}

func (h *Hub) busCurrent(c *busConn) bool {
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	return h.bus.current[c.ident.ID] == c
}

// busConnOf is identity id's current connection, nil while it has none.
func (h *Hub) busConnOf(id string) *busConn {
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	return h.bus.current[id]
}

// busRoster is who is connected now, by id.
func (h *Hub) busRoster() []busPresence {
	h.bus.mu.Lock()
	out := make([]busPresence, 0, len(h.bus.current))
	for _, c := range h.bus.current {
		out = append(out, c.presence)
	}
	h.bus.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// busManagers are the managers the hub has tokens for, and which of them are connected.
func (h *Hub) busManagers(ctx context.Context) []busManagerBrief {
	out := []busManagerBrief{}
	s := h.busStore()
	if s == nil {
		return out
	}
	list, err := h.busIdentities(ctx, s)
	if err != nil {
		h.logf("bus: identities: %v", err)
	}
	for _, b := range list {
		out = append(out, busManagerBrief{ID: b.ID, Name: b.Name, Role: b.Role, Online: h.busConnOf(b.ID) != nil})
	}
	return out
}

// busRosterChanged tells the connected managers who is online now (event managers), except the one whose
// handshake answer already says so. It does not wait for the writes: a manager whose connection takes none (a sleeping
// laptop) would hold up the others, the handshake of one that just connected (busAccept) and the teardown of one that
// left (busEnded) until its keepalive hangs up.
func (h *Hub) busRosterChanged(ctx context.Context, except *busConn) {
	gen := h.bus.rosterGen.Add(1) // before the list: the list of a later change sees every change before it
	h.forgetIdentities()          // and it is read afresh
	list := h.busManagers(ctx)
	h.bus.mu.Lock()
	var to []*busConn
	for _, c := range h.bus.current {
		if c != except {
			to = append(to, c)
		}
	}
	h.bus.mu.Unlock()
	for _, c := range to {
		c.sendRoster(gen, list)
	}
}

// sendRoster queues list, roster change gen, for c unless a newer one is queued already, and starts c's sender when
// none runs: one per connection, so one that takes no writes keeps a single goroutine until it hangs up.
func (c *busConn) sendRoster(gen uint64, list []busManagerBrief) {
	r := &c.roster
	r.mu.Lock()
	defer r.mu.Unlock()
	if gen <= r.want {
		return
	}
	r.want, r.list = gen, list
	if !r.sending {
		r.sending = true
		go c.rosterSender()
	}
}

// rosterSender writes c's queued list until the newest one went out (or failed: the connection is ending).
func (c *busConn) rosterSender() {
	r := &c.roster
	r.mu.Lock()
	for r.sent < r.want {
		r.sent = r.want
		list := r.list
		r.mu.Unlock()
		_ = c.peer.Notify("managers", map[string]any{"managers": list})
		r.mu.Lock()
	}
	r.sending = false
	r.mu.Unlock()
}

// holdDepartingManager is called with bus.mu held for the serving connection.
func (h *Hub) holdDepartingManager(c *busConn) {
	if c.ident.ID == busAssistant && c.ready.Load() && !h.bus.stopping && !h.stopping.Load() &&
		(c.presence.Deploy == "service" || c.presence.Deploy == "child") {
		h.bus.holdManager(time.Now().Add(devicesGoneGrace))
	}
}

// holdManager starts one admission window under bus.mu. A failed handshake
// must not renew the wait or strand callers on a superseded channel.
func (b *busState) holdManager(until time.Time) {
	if b.admission == nil {
		b.admission = make(chan struct{})
		b.admitUntil = until
	}
}

func (h *Hub) admittedManager(ctx context.Context) *busConn {
	var deadline time.Time
	for {
		h.bus.mu.Lock()
		wait, until, c := h.bus.admission, h.bus.admitUntil, h.bus.current[busAssistant]
		h.bus.mu.Unlock()
		if wait == nil {
			return c
		}
		if deadline.IsZero() {
			deadline = until
		}
		timer := time.NewTimer(time.Until(deadline))
		select {
		case <-wait:
			timer.Stop()
		case <-timer.C:
			return nil
		case <-ctx.Done():
			timer.Stop()
			return nil
		}
	}
}

// callBus calls method on service id's current connection: errBusOffline while it has none, or when it drops
// meanwhile (errBusDropped, which is errBusOffline too, when the request had gone out). Without a deadline on ctx it
// gives up after two minutes.
func (h *Hub) callBus(ctx context.Context, id, method string, params, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	return h.callBusAsIs(ctx, id, method, params, out)
}

// callBusAsIs is callBus with ctx's own deadline, or none: a call to a machine's node through the manager waits as
// long as its caller would have for the node itself (a plugin's nodes.call, an upload).
func (h *Hub) callBusAsIs(ctx context.Context, id, method string, params, out any) error {
	var c *busConn
	if id == busAssistant {
		c = h.admittedManager(ctx)
	} else {
		c = h.busConnOf(id)
	}
	if c == nil {
		return fmt.Errorf("%s: %w", id, errBusOffline)
	}
	if params == nil {
		params = map[string]any{}
	}
	err := c.peer.Call(ctx, method, params, out)
	if err != nil && id == busAssistant && managerNotAdmitted(method, err) {
		// A service may close admission one RPC before its socket closes.
		// Cross at most one replacement, never an ambiguous write.
		h.bus.mu.Lock()
		if h.bus.current[id] == c && c.presence.Deploy == "service" {
			h.holdDepartingManager(c)
		}
		h.bus.mu.Unlock()
		if next := h.admittedManager(ctx); next != nil && next != c {
			err = next.peer.Call(ctx, method, params, out)
		}
	}
	switch {
	case errors.Is(err, rpc.ErrDropped):
		return fmt.Errorf("%s: %w", id, errBusDropped)
	case errors.Is(err, rpc.ErrClosed):
		return fmt.Errorf("%s: %w", id, errBusOffline)
	}
	return err
}

func managerNotAdmitted(method string, err error) bool {
	if errors.Is(err, rpc.ErrNotSent) && errors.Is(err, rpc.ErrClosed) {
		return true
	}
	var refusal *rpc.Error
	var data struct {
		Reloading bool `json:"manager_reloading"`
	}
	if !errors.As(err, &refusal) || refusal.Code != assistantwire.CodeAssistantOffline {
		return false
	}
	// A routed HTTP error is an HTTPResponse. Only the admission fence
	// itself returns this RPC code on a legacy http.request.
	return method == assistantwire.MethodHTTP || method == assistantwire.MethodHTTPStreamed ||
		json.Unmarshal(refusal.Data, &data) == nil && data.Reloading
}

// notifyBus sends service id a one-way event on its current connection.
func (h *Hub) notifyBus(id, event string, params any) error {
	c := h.busConnOf(id)
	if c == nil {
		return fmt.Errorf("%s: %w", id, errBusOffline)
	}
	return c.peer.Notify(event, params)
}

// busHangUp closes every open connection of identity id, with code and reason, and the relays it took
// (devices_relay.go cutRelays: a revoked or replaced manager keeps no Persona Link or stream).
// Revocation and token replacement (bus.CloseRevoked) detach id's connections synchronously so its proof key,
// RPC routing and extension authorization stop before busHangUp returns.
func (h *Hub) busHangUp(id string, code websocket.StatusCode, reason string) {
	defer h.cutRelays(id, "")
	revoked := code == bus.CloseRevoked
	if revoked {
		h.bus.tokenEpoch.Add(1)
	}
	h.bus.mu.Lock()
	var cut []*busConn
	var detached *busConn
	for c := range h.bus.live {
		if c.ident.ID == id {
			if revoked {
				c.replaced = true
			}
			cut = append(cut, c)
		}
	}
	if revoked {
		if cur := h.bus.current[id]; cur != nil {
			delete(h.bus.current, id)
			cur.replaced = true
			if _, live := h.bus.live[cur]; live {
				if h.bus.detached == nil {
					h.bus.detached = map[string]*busConn{}
				}
				h.bus.detached[id] = cur
			}
			detached = cur
		}
	}
	h.bus.mu.Unlock()
	if revoked && (len(cut) > 0 || detached != nil) {
		h.dropLeftManager(id)
		if detached != nil {
			h.retireRelays(id, detached)
		}
	}
	for _, c := range cut {
		c.close(code, reason)
	}
}

// drainManagerReplies keeps the bus open for admitted calls until each capable
// Manager has written its replies or the shared shutdown step ends.
func (h *Hub) drainManagerReplies(ctx context.Context) error {
	h.bus.mu.Lock()
	var peers []*rpc.Peer
	for _, c := range h.bus.current {
		if slices.Contains(c.presence.Capabilities, assistantwire.MethodDrainReplies) {
			peers = append(peers, c.peer)
		}
	}
	h.bus.mu.Unlock()
	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Go(func() {
			if err := peer.Call(rpc.Cancelable(ctx), assistantwire.MethodDrainReplies, struct{}{}, nil); err != nil {
				h.logf("shutdown manager replies: %v", err)
			}
		})
	}
	wg.Wait()
	return ctx.Err()
}

// stopBus refuses new connections and returns the open ones, for the shutdown to close (stopWebSockets).
func (h *Hub) stopBus() []*busConn {
	stopped := h.busStopped()
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	if !h.bus.stopping {
		h.bus.stopping = true
		if h.bus.admission != nil {
			close(h.bus.admission)
			h.bus.admission = nil
		}
		close(stopped)
	}
	out := make([]*busConn, 0, len(h.bus.live))
	for c := range h.bus.live {
		out = append(out, c)
	}
	return out
}

func (h *Hub) busStopped() chan struct{} {
	h.bus.mu.Lock()
	defer h.bus.mu.Unlock()
	if h.bus.stopped == nil {
		h.bus.stopped = make(chan struct{})
	}
	return h.bus.stopped
}

// busPause waits d; false once the bus stops. What follows a connection's end or a manager's report waits here, as one
// of nodeWorkers: the hub's stop then neither runs past it nor waits it out.
func (h *Hub) busPause(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-h.busStopped():
		return false
	}
}

// busSeen keeps in the roster that identity id is connected now (where: its handshake's place) or just dropped, and
// tells the apps (managers.go).
func (h *Hub) busSeen(ctx context.Context, id string, where *hubstore.BusIdentity) {
	if h.managerStore() != nil {
		var cp *hubstore.BusIdentity
		if where != nil {
			v := *where
			cp = &v
		}
		h.bus.seenMu.Lock()
		if h.bus.seen == nil {
			h.bus.seen = map[string]*busSeenEntry{}
		}
		e := h.bus.seen[id]
		if e == nil {
			e = &busSeenEntry{}
			h.bus.seen[id] = e
		}
		e.where = cp
		e.pending = true
		e.gen++
		wantGen := e.gen
		h.bus.seenMu.Unlock()
		h.flushBusSeen(ctx, id, e, wantGen)
	}
	h.managersChanged()
}

func (h *Hub) flushBusSeen(ctx context.Context, id string, e *busSeenEntry, wantGen uint64) {
	if h.managerStore() == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	first := true
	for {
		h.bus.seenMu.Lock()
		if !e.pending {
			h.bus.seenMu.Unlock()
			return
		}
		where := e.where
		gen := e.gen
		e.pending = false
		h.bus.seenMu.Unlock()
		if !h.quiesce.beginOrDefer(func() {
			h.bus.seenMu.Lock()
			if e.gen == gen {
				e.pending = true
			}
			h.bus.seenMu.Unlock()
		}) {
			return
		}
		useCallerCtx := first && wantGen != 0 && gen == wantGen && ctx != nil && ctx.Err() == nil
		first = false
		s := h.managerStore()
		if s != nil {
			var wctx context.Context
			var cancel context.CancelFunc
			if useCallerCtx {
				wctx = ctx
			} else {
				// Coalesced trailing writes and resumed/overwritten writes get a
				// fresh bounded context instead of inheriting an older caller's
				// expiring or canceled context.
				wctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
			}
			if err := s.SeeBusIdentity(wctx, id, where); err != nil {
				h.logf("bus: [%s] roster: %v", id, err)
			}
			if cancel != nil {
				cancel()
			}
		}
		h.quiesce.end()
	}
}

func (h *Hub) resumeBusSeen() {
	if h.managerStore() == nil {
		return
	}
	type item struct {
		id string
		e  *busSeenEntry
	}
	h.bus.seenMu.Lock()
	var todo []item
	for id, e := range h.bus.seen {
		if e.pending {
			todo = append(todo, item{id: id, e: e})
		}
	}
	h.bus.seenMu.Unlock()
	if len(todo) == 0 {
		return
	}
	h.nodeWorkers.Go(func() {
		for _, it := range todo {
			h.flushBusSeen(nil, it.id, it.e, 0)
		}
	})
}
