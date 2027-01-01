package node

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/acceptloop"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	sessionlifecycle "github.com/shannon0321/jarvis/server/internal/node/lifecycle"
	"github.com/shannon0321/jarvis/server/internal/node/mcpledger"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// RuntimeHost is the runtime socket (runtime.sock, runtimes.go) and the runtimes connected to it. A resident node
// (`personad node --attach`, attach.go) makes one when it starts and shares it with the Node it makes for each hub
// connection, so runtimes connect before the hub does and stay connected while it reconnects: their sessions are in
// the first list the next connection sends, and nothing on the runtime's side notices the gap. A node serving its one
// connection itself (`--stdio` with no resident node) has one of its own, for that connection (listenRuntimeSocket).
//
// Between hub connections runtimes are still answered: hello (with hub: false), their lists are kept, what they push
// for the phone is dropped (the hub re-watches from where the phone is when it is back), and an ask answers node_gone
// so the runtime asks again, with the same id, once a hub is connected (a runner's waits here instead: ask). Runtimes
// are told when the hub comes and goes (runtime.hub), so they do not wait on a phone that cannot answer.
type RuntimeHost struct {
	catalogs  launcherCatalogs
	reg       *runtimeRegistry
	mutations sessionlifecycle.Mutations
	path      string
	version   string
	logger    *log.Logger
	gens      *runnergen.Coordinator // the runners' generations (coordinator)
	gensOnce  sync.Once
	builds    *runnergen.Builds // node.info's runners, sent again on a change (nodeproto.EventRunnerBuilds)
	leaving   atomic.Bool       // ResidentReload.Leaving

	mu   sync.Mutex
	node *Node         // the Node serving a hub connection now; nil between connections
	next chan struct{} // closed when another one attaches; made by the question that waits for it (ask)

	// The daemons it dials (daemons.go), by id: their ids are reserved against runtimes on the socket.
	dmu        sync.Mutex
	daemons    map[string]*daemonRun
	daemonsSum [32]byte      // daemons.json as last applied
	dtimes     daemonTimings // zero: defaultDaemonTimings (tests make them quick)

	// ctx is Listen's: what runs for the socket's sake (the companions' bridges) ends with it.
	ctx     context.Context
	serving sync.WaitGroup // the socket's connections, until each has left the list
	// agy runs the built-in ACP driver when the Antigravity CLI is available.
	agy            agyruntime.Companion
	autoCompanions bool
}

// NewRuntimeHost is a runtime socket at path (RuntimeSocketPath when empty) for a resident node; Attach starts it.
func NewRuntimeHost(version, path string) *RuntimeHost {
	if path == "" {
		path = RuntimeSocketPath()
	}
	rh := &RuntimeHost{reg: newRuntimeRegistry(), path: path, version: version, builds: runnergen.NewBuilds(noderunner.Installed(), version),
		logger: log.New(os.Stderr, "node: ", log.LstdFlags|log.Lmsgprefix)}
	rh.reg.logf = rh.logger.Printf
	return rh
}

// current is the Node serving the hub now, nil between connections.
func (rh *RuntimeHost) current() *Node {
	rh.mu.Lock()
	defer rh.mu.Unlock()
	return rh.node
}

// attach makes n the Node serving the hub: it lists and drives the runtimes' sessions from now on. What the last hub
// connection watched is forgotten (the new one watches afresh); runtimes hear that a hub is there.
func (rh *RuntimeHost) attach(n *Node) {
	n.runtimes = rh.reg
	n.runtimeHost = rh
	rh.mu.Lock()
	if rh.node != n {
		rh.reg.clearAssistantPIDs()
	}
	rh.node = n
	if rh.next != nil {
		close(rh.next)
		rh.next = nil
	}
	rh.mu.Unlock()
	rh.reg.resetWatches()
	rh.notifyHub(true)
}

// detach: n no longer serves the hub (its connection ended). A newer Node may have attached already: then nothing.
func (rh *RuntimeHost) detach(n *Node) {
	rh.mu.Lock()
	if rh.node != n {
		rh.mu.Unlock()
		return
	}
	rh.node = nil
	rh.reg.clearAssistantPIDs()
	rh.mu.Unlock()
	rh.reg.resetWatches()
	rh.notifyHub(false)
}

// notifyHub tells every connected runtime whether a hub is connected.
func (rh *RuntimeHost) notifyHub(connected bool) {
	for _, h := range rh.reg.ready() {
		_ = h.peer.Notify("runtime.hub", map[string]any{"connected": connected})
	}
}

// Listen serves runtimes on the socket until ctx ends, re-creating the socket file if something removes it (an older
// node shutting down), as the hook socket does. It dials the daemons in daemons.json beside the socket too.
func (rh *RuntimeHost) Listen(ctx context.Context) error {
	if _, err := rh.listenOnce(ctx); err != nil {
		return err
	}
	rh.ctx = ctx
	rh.startDaemons(ctx)
	if rh.autoCompanions {
		rh.setAgyRuntime(true)
		rh.startStructuredCompanions(ctx)
	}
	go runnergen.Run(ctx, time.Second, rh.generationPass) // a build no longer installed drains to the installed one's
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if _, err := os.Stat(rh.path); os.IsNotExist(err) {
				rh.logger.Printf("runtime socket vanished, re-creating")
				if _, err := rh.listenOnce(ctx); err != nil {
					rh.logger.Printf("runtime socket: %v", err)
				}
			}
		}
	}()
	return nil
}

func (rh *RuntimeHost) listenOnce(ctx context.Context) (net.Listener, error) {
	_ = os.Remove(rh.path)
	ln, err := osproc.Listen("unix", rh.path)
	if err != nil {
		return nil, err
	}
	ln.(*osproc.UnixListener).SetUnlinkOnClose(false) // by then the path may belong to a newer node
	_ = os.Chmod(rh.path, 0o600)
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	go acceptloop.Run(ctx, ln, rh.logger.Printf, func(c net.Conn) { rh.serving.Go(func() { rh.serve(ctx, c) }) })
	return ln, nil
}

// serve runs one runtime's connection until it ends; its sessions leave the list with it.
func (rh *RuntimeHost) serve(ctx context.Context, c net.Conn) {
	rh.serveConn(ctx, c, "")
}

// serveConn is serve for any stream: a socket connection, or a daemon's link (daemon: its id in daemons.json).
func (rh *RuntimeHost) serveConn(ctx context.Context, c io.ReadWriteCloser, daemon string) {
	rh.serveRuntime(ctx, c, daemon, "")
}

func (rh *RuntimeHost) serveRuntime(ctx context.Context, c io.ReadWriteCloser, daemon, builtin string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	defer c.Close()
	peer := rpc.New("r", c)
	peer.TrackReplies = true
	pid := 0
	if nc, ok := c.(net.Conn); ok {
		pid, _ = peerPID(nc) // 0 for a pipe, or where the system does not tell
	}
	// This node or an ancestor of it is a relay, not the runtime's own process: the manager's egress proxy leads an
	// extension's sandbox here (extmgr/extension_sandbox.go), and the manager may run this node, so everything the node
	// runs would descend from it.
	if pid > 0 && slices.Contains(nodeLineage(), pid) {
		pid = 0
	}
	h := rh.reg.add(peer)
	h.mu.Lock()
	h.drop = cancel
	h.daemon = daemon
	h.builtin = builtin
	h.pid = pid
	h.mu.Unlock()
	peer.OnRequest = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		return rh.request(ctx, h, method, params)
	}
	peer.OnEvent = func(event string, params json.RawMessage) { rh.event(h, event, params) }
	err := peer.Serve(ctx, c)
	peer.Close(err)
	cancel()
	if id := rh.reg.remove(h); id != "" {
		if id == agyRuntimeID {
			rh.wakeAgyRuntime()
		}
		rh.logger.Printf("runtime %s #%d left: %v", id, h.serial, err)
		if n := rh.current(); n != nil {
			n.notifySessions()
			if rh.autoCompanions && n.peer != nil {
				n.tell(&h.out, "launchers.changed", map[string]any{}, nil)
			}
		}
	}
}

func (rh *RuntimeHost) registerRuntime(ctx context.Context, h *runtimeConn, hello runtimeHello) error {
	h.adoptRunner(noderunner.Verify(filepath.Dir(rh.path), hello.Runtime, hello.Instance, h.pid), hello,
		noderunner.Dir(filepath.Dir(rh.path)), noderunner.Installed())
	if h.runnerRecord() != nil {
		h.coordinator = rh.coordinator()
	}
	if h.builtin != "" && h.builtin != hello.Runtime {
		return &rpc.Error{Code: "runtime_conflict", Message: "companion returned an unexpected runtime ID"}
	}
	if rh.autoCompanions && builtinStructuredKind(hello.Runtime) && h.builtin != hello.Runtime {
		return &rpc.Error{Code: "runtime_conflict", Message: "runtime ID reserved for the node companion"}
	}
	isBuiltinAgy := false
	if hello.Runtime == agyRuntimeID {
		instance := rh.builtinAgyInstance()
		isBuiltinAgy = !h.isDaemon() && (instance != "" && hello.Instance == instance || h.runnerRecord() != nil)
		if rh.autoCompanions && !isBuiltinAgy {
			return &rpc.Error{Code: "runtime_conflict", Message: "Antigravity is reserved for the node's native runtime"}
		}
	}
	stale, err := rh.reg.hello(h, hello, rh.reservedID)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.builtinAgy = isBuiltinAgy
	h.mu.Unlock()
	for _, old := range stale {
		old.mu.Lock()
		drop := old.drop
		old.mu.Unlock()
		old.peer.Close(errors.New("the runtime reconnected"))
		if drop != nil {
			drop()
		}
	}
	if hello.Runtime == agyRuntimeID {
		rh.wakeAgyRuntime()
	}
	return nil
}

// runnerRequest answers a runner's driver what the host gives its own companion (noderunner): its session tool tickets,
// launchers and their profiles, transcripts, and Antigravity's hooks. A runner proves itself by its record, or before
// its hello by its instance and its process.
func (rh *RuntimeHost) runnerRequest(ctx context.Context, h *runtimeConn, method string, params json.RawMessage) (any, error) {
	var p struct {
		Kind, Instance, Op, Launcher, Model, DB, Query, Cwd string
		SessionID                                           string `json:"session_id"`
		Name                                                string `json:"name"`
	}
	rec := h.runnerRecord()
	if json.Unmarshal(params, &p) == nil && rec == nil {
		rec = noderunner.Verify(filepath.Dir(rh.path), p.Kind, p.Instance, h.pid)
	}
	switch {
	case rec == nil:
		return nil, errors.New(method + " is a runner's call")
	case method == "runner.profile":
		profile, ok := rh.appServerProfile(rec.Kind, p.Name)
		return map[string]any{"profile": profile, "ok": ok}, nil
	case method == "runner.launchers":
		return rh.launchersOf(rec.Kind, p.Launcher, p.Cwd), nil
	case method == "runner.transcript" && rh.current() != nil:
		return rh.current().claudeTranscript(p.SessionID, true), nil
	case method == "runner.agy":
		return noderunner.AnswerAgy(ctx, rh.agyHooks(), p.Op, p.SessionID, p.Launcher, p.Model, p.DB, p.Query)
	case method == "runner.ticket" && runtimeIDRe.MatchString(p.SessionID):
		ticket, err := signRuntimeTools(h, p.SessionID)
		return map[string]string{"ticket": ticket}, err
	}
	return "", nil
}

// request answers a runtime's call.
func (rh *RuntimeHost) request(ctx context.Context, h *runtimeConn, method string, params json.RawMessage) (any, error) {
	switch method {
	case "runner.ticket", "runner.profile", "runner.launchers", "runner.transcript", "runner.agy":
		return rh.runnerRequest(ctx, h, method, params)
	case "runtime.hello":
		var hello runtimeHello
		if err := json.Unmarshal(params, &hello); err != nil {
			return nil, fmt.Errorf("bad runtime.hello: %w", err)
		}
		hello.Runtime = strings.TrimSpace(hello.Runtime)
		if hello.Runtime == "" || !runtimeIDRe.MatchString(hello.Runtime) {
			return nil, errors.New("runtime.hello needs a runtime id ([A-Za-z0-9][A-Za-z0-9_.-]*)")
		}
		hello.Name = strings.TrimSpace(hello.Name)
		if hello.Agent = strings.TrimSpace(hello.Agent); hello.Agent != "" && !runtimeIDRe.MatchString(hello.Agent) {
			return nil, fmt.Errorf("runtime.hello: bad agent %q", hello.Agent)
		}
		hello.Instance = strings.TrimSpace(hello.Instance)
		hello.Launchers = cleanLaunchers(hello.Launchers)
		if err := rh.registerRuntime(ctx, h, hello); err != nil {
			rh.logger.Printf("runtime %s #%d refused: %v", hello.Runtime, h.serial, err)
			return nil, err
		}
		rh.logger.Printf("runtime %s %s #%d connected", hello.Runtime, hello.Version, h.serial)
		if rh.autoCompanions && (hello.Launcher != "" || len(hello.Launchers) > 0) {
			if n := rh.current(); n != nil && n.peer != nil {
				n.tell(&h.out, "launchers.changed", map[string]any{}, nil)
			}
		}
		// features: what this node does beyond the first protocol. prefer_running: when two runtimes list a session, the
		// one running it answers for it (runtimes_registry.go recomputeOwners), so a runtime may list sessions it only
		// has on disk.
		// handover: a send refused with the handover code goes to the runtime that takes the session over (handOver).
		// transcript: a session listed with a Claude transcript has its content read from it here (runtimetranscript.go).
		// codex_thread: a session listed with the Codex thread it is has that thread listed once (runtimecodex.go).
		// unlisted_transcripts: the transcripts a list names as the runtime's own sessions it no longer lists stay among
		// the sessions not running (runtimeunlisted.go).
		// launchers: hello's launchers and runtime.launchers are offered; start_params: session.start carries the
		// launcher picked and the form's model, permission mode, effort and space; modes: session.modes reaches a
		// runtime with caps.modes.
		features := []string{"prefer_running", "handover", "transcript", "launchers", "start_params", "modes", "codex_thread", "unlisted_transcripts", "usage"}
		if hello.OwnershipEpoch && h.isRunner() {
			features = append(features, "ownership_epoch")
		}
		if !h.isDaemon() {
			features = append(features, "usage_windows", "leader_tools", "session_mcp")
			if hello.Caps.Assistant {
				features = append(features, "assistant_pids")
			}
			if hello.Runtime == agyRuntimeID {
				features = append(features, "agy_conversation")
			}
		}
		res := map[string]any{"protocol": RuntimeProtocol, "node_version": rh.version, "hub": rh.current() != nil,
			"features": features}
		return res, nil
	case "runtime.session_mcp":
		return rh.runtimeMCPToken(h, params)
	case "interaction.create":
		return rh.ask(ctx, h, params)
	case "mcp.tools":
		n := rh.current()
		if n == nil || n.peer == nil {
			return map[string]any{"tools": []proto.Tool{}}, nil
		}
		// The assistant's tools (such as schedule_followup) only for a runtime that runs the assistant, with the
		// command gates' tools among them (assistant_runtime.go).
		var p struct {
			Assistant  bool   `json:"assistant"`
			LeaderOnly bool   `json:"leader_only"`
			SessionID  string `json:"session_id"`
		}
		_ = json.Unmarshal(params, &p)
		if p.SessionID != "" && !rh.reg.owns(h, p.SessionID) || h.isDaemon() && p.SessionID == "" {
			return map[string]any{"tools": []proto.Tool{}}, nil
		}
		assistant := p.Assistant && h.assistant()
		var res struct {
			Tools []proto.Tool `json:"tools"`
		}
		query := map[string]any{"assistant": assistant}
		if p.SessionID != "" {
			query["session_id"] = p.SessionID
			query["guest"] = n.guestOf(p.SessionID) != nil
		}
		if p.LeaderOnly {
			query["leader_only"] = true
		}
		if err := n.peer.Call(ctx, "mcp.tools", query, &res); err != nil {
			return nil, err
		}
		if assistant && !p.LeaderOnly {
			res.Tools = append(res.Tools, n.gateTools()...)
		}
		if h.isDaemon() {
			res.Tools = slices.DeleteFunc(res.Tools, func(tool proto.Tool) bool { return !assistantwire.IsA2ATool(tool.Name) })
		}
		if res.Tools == nil {
			res.Tools = []proto.Tool{}
		}
		return res, nil
	case "mcp.call":
		n := rh.current()
		if n == nil || n.peer == nil {
			return proto.TextResult("Persona hub is not connected", true), nil
		}
		var p struct {
			Name      string          `json:"name"`
			Args      json.RawMessage `json:"args"`
			SessionID string          `json:"session_id"`
			Assistant bool            `json:"assistant"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, fmt.Errorf("bad mcp.call: %w", err)
		}
		if h.isDaemon() && !assistantwire.IsA2ATool(p.Name) {
			return nil, errUnsupportedForDaemons("non-A2A tools")
		}
		// As the assistant only for one of the assistant's conversations that this runtime runs.
		assistant := p.Assistant && h.assistant() && rh.reg.owns(h, p.SessionID) && n.isAssistantSession(p.SessionID)
		if !assistant && slices.Contains(assistantwire.CallerTools, p.Name) && !rh.reg.owns(h, p.SessionID) {
			return proto.TextResult("Persona Agent tool requires a session owned by this runtime", true), nil
		}
		_, done, err := n.enterManagerTool(ctx, mcpledger.Intent{Name: p.Name, Session: p.SessionID, Args: p.Args})
		if err != nil {
			return nil, err
		}
		if !rpc.AfterReply(ctx, done) {
			defer done()
		}
		if assistant {
			if g := n.gateTool(p.Name); g != nil {
				return n.assistantGateTool(ctx, g, p.SessionID, p.Args), nil
			}
		}
		var res json.RawMessage
		guest := n.guestOf(p.SessionID) != nil
		params := map[string]any{"name": p.Name, "args": p.Args, "session_id": p.SessionID, "assistant": assistant, "guest": guest}
		if !guest && (assistant && p.Name == "persona_settings" || !p.Assistant && p.Name == "a2a_send" && rh.reg.owns(h, p.SessionID)) {
			putRuntimeSourcePermission(ctx, h, params, p.SessionID, p.Name, p.Args)
		}
		err = n.peer.Call(ctx, "mcp.call", params, &res)
		return res, err
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

// ask puts a runtime's question in front of the phone. With no hub to do that a runtime is told node_gone: it hears of
// the next one (runtime.hub) and asks again, with the same id. A runner's driver reads node_gone as its host going away
// (harness.PeerRef) and asks again only on its next connection, as the first thing there, before its hello. So the host
// keeps the question of a runner and puts it to each hub that comes, until one answers or the driver lets it go.
func (rh *RuntimeHost) ask(ctx context.Context, h *runtimeConn, params json.RawMessage) (any, error) {
	for {
		rh.mu.Lock()
		if rh.next == nil {
			rh.next = make(chan struct{})
		}
		n, next := rh.node, rh.next
		rh.mu.Unlock()
		var answer any
		var err error = &rpc.Error{Message: "no hub connected", Code: "node_gone"}
		if n != nil {
			answer, err = n.runtimeAsk(ctx, h, params)
		}
		h.mu.Lock()
		runner := h.runner != nil || !h.ready
		h.mu.Unlock()
		var gone *rpc.Error
		if !runner || !errors.As(err, &gone) || gone.Code != "node_gone" {
			return answer, err
		}
		select {
		case <-next:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// The registry retains the list, including unacknowledged native endings,
// across Manager connections. Live text is scoped to a connection.
func (rh *RuntimeHost) event(h *runtimeConn, event string, params json.RawMessage) {
	h.mu.Lock()
	ready := h.ready
	h.mu.Unlock()
	if !ready {
		return // hello first
	}
	if event == "runtime.assistant_pids" {
		var p struct {
			PIDs map[string]int `json:"pids"`
		}
		if json.Unmarshal(params, &p) == nil {
			rh.mu.Lock()
			defer rh.mu.Unlock()
			n := rh.node
			if n == nil {
				p.PIDs = nil
			}
			rh.reg.setAssistantPIDs(h, p.PIDs, func(id string) bool { return n != nil && n.runtimeAssistantChat(h, id) })
		}
		return
	}
	n := rh.current()
	if event == "runtime.launchers" { // its launchers changed (runtimecontrol.go)
		var p struct {
			Launchers []runtimeLauncher `json:"launchers"`
		}
		if json.Unmarshal(params, &p) == nil {
			h.setLaunchers(cleanLaunchers(p.Launchers))
			if rh.autoCompanions && n != nil && n.peer != nil {
				n.tell(&h.out, "launchers.changed", map[string]any{}, nil)
			}
		}
		return
	}
	if event == "runtime.sessions" {
		sessions := make([]proto.Session, 0, h.listLen()+4)
		var refs rowExtras
		var agyMoved []string
		if h.isDaemon() {
			// A daemon cannot name local transcripts or threads.
			p := struct {
				Sessions []proto.Session `json:"sessions"`
			}{sessions}
			if json.Unmarshal(params, &p) != nil {
				return
			}
			sessions = p.Sessions
		} else {
			rt := h.id()
			var err error
			sessions, refs, err = decodeRuntimeSessions(params, sessions, rt == agyRuntimeID)
			if err != nil {
				return
			}
			if n != nil {
				refs.transcripts = n.foundTranscripts(refs.transcripts)
			}
			if rt == agyRuntimeID {
				var home string
				if n == nil {
					home, _ = os.UserHomeDir()
				} else {
					home = n.home
				}
				agyMoved = h.setAgyRefs(refs.agys, home)
			}
			if refs.unlistedSaid && rh.reg.setUnlisted(h, refs.unlisted) {
				forgetOfflineScan() // …nor its past sessions' transcripts (runtimeunlisted.go): the next list reads them again
			}
		}
		list := normalizeRuntimeRows(h, sessions, refs.threads)
		if cap(list) > 2*len(list)+8 { // the list shrank: keep no array of the old size
			list = append(make([]proto.Session, 0, len(list)), list...)
		}
		var compacted []int
		if n != nil {
			compacted = slices.DeleteFunc(rh.reg.compactionsFinished(h, list), func(i int) bool {
				row := &list[i]
				st, ok := n.state.Get(row.SessionID)
				tr := refs.transcripts[row.SessionID]
				return !ok || st.Guest != nil || st.GuestKind != "" || n.assistantRow(row, tr, n.claudeFile(tr), nil)
			})
		}
		h.compactionRows.Lock()
		rewatch, driven, moved := rh.reg.publishSessions(h, list, refs)
		for _, i := range compacted {
			n.recordCompactionCheckpoint(list[i].SessionID)
		}
		h.compactionRows.Unlock()
		for _, i := range compacted {
			n.clearCompactionModelState(list[i].SessionID)
		}
		rh.sessionsWork(h, list)
		for _, id := range driven { // started for the hub by another runtime: its cards go to the phone first here too
			if h.peer != nil {
				_ = h.peer.Notify("runtime.driven", map[string]any{"session_id": id})
			}
		}
		if n == nil {
			return
		}
		n.deltaMu.Lock()
		if len(n.deltaWindows) > 0 {
			for i := range list {
				if list[i].Status != proto.StatusWorking {
					n.deltaWindows.Flush(list[i].SessionID)
				}
			}
		}
		n.deltaMu.Unlock()
		if n.lifecycleHooks != nil {
			for _, row := range list {
				if rh.reg.owns(h, row.SessionID) {
					n.observeHookTurn(context.Background(), row)
				}
			}
		}
		for _, id := range append(moved, agyMoved...) {
			n.transcriptMoved(h, id)
		}
		for id, attempt := range rewatch {
			go func() {
				if err := n.runtimeWatch(h, id, attempt.since); err != nil {
					n.runtimes.watchFailed(h, id, attempt, err)
				}
			}()
		}
		n.publishSessionsSoon()
		return
	}
	if n != nil {
		n.runtimeEvent(h, event, params)
	}
}

// rowExtras is what a runtime.sessions push says beyond the rows the apps see.
type rowExtras struct {
	transcripts map[string]string // session → the Claude transcript its conversation is
	agys        map[string]runtimeAgyFields
	threads     map[string]string // session → the Codex thread its conversation is
	// Claude transcripts of sessions of its own it does not list, when the push says: one
	// without the field leaves what the runtime named before.
	unlisted     map[string]bool
	unlistedSaid bool
}

// runtimeField isolates a malformed optional reference from the session and
// the other reference types. A type error invalidates that field across the list.
type runtimeField[T any] struct {
	value   T
	invalid bool
}

func (f *runtimeField[T]) UnmarshalJSON(raw []byte) error {
	if json.Unmarshal(raw, &f.value) != nil {
		f.invalid = true
	}
	return nil
}

type runtimeReferences struct {
	Transcript  runtimeField[string] `json:"transcript"`
	CodexThread runtimeField[string] `json:"codex_thread"`
	runtimeAgyFields
}

// runtimeRows keeps native references aligned with the public rows as the
// decoder fills the session slice. A repeated array merges existing elements
// by position under encoding/json rules. A null or empty array discards both.
type runtimeRows struct {
	sessions                 []proto.Session
	refs                     []runtimeReferences
	badTranscript, badThread bool
}

func (r *runtimeRows) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var row struct {
		proto.SessionInput
		*runtimeReferences
	}
	i := 0
	read := jsonv2.UnmarshalFromFunc(func(dec *jsontext.Decoder, s *proto.Session) error {
		if i == len(r.refs) {
			r.refs = append(r.refs, runtimeReferences{})
		}
		row.SessionInput, row.runtimeReferences = s.InputFields(), &r.refs[i]
		i++
		if err := jsonv2.UnmarshalDecode(dec, &row, json.DefaultOptionsV1()); err != nil {
			return err
		}
		r.badTranscript = r.badTranscript || row.Transcript.invalid
		r.badThread = r.badThread || row.CodexThread.invalid
		return row.Apply()
	})
	if err := jsonv2.UnmarshalDecode(dec, &r.sessions, jsonv2.WithUnmarshalers(read)); err != nil {
		return err
	}
	if len(r.sessions) == 0 {
		r.refs = nil
	}
	return nil
}

// decodeRuntimeSessions decodes each session and its local references together.
// The caller supplies fresh storage for Normalize to take over after decoding.
func decodeRuntimeSessions(params []byte, sessions []proto.Session, readAgy bool) ([]proto.Session, rowExtras, error) {
	var p struct {
		Sessions runtimeRows            `json:"sessions"`
		Unlisted runtimeField[[]string] `json:"unlisted_transcripts"`
	}
	p.Sessions = runtimeRows{sessions: sessions, refs: make([]runtimeReferences, 0, cap(sessions))}
	// The snapshot is private until every row succeeds. Fail on the first
	// error so the envelope and the array need no separate validation pass.
	if err := jsonv2.Unmarshal(params, &p, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false)); err != nil {
		return nil, rowExtras{}, err
	}
	rows := p.Sessions
	x := rowExtras{transcripts: map[string]string{}}
	if !p.Unlisted.invalid && p.Unlisted.value != nil {
		x.unlisted, x.unlistedSaid = unlistedSet(p.Unlisted.value), true
	}
	if readAgy {
		x.agys = make(map[string]runtimeAgyFields, len(rows.sessions))
	}
	// Normalize keeps the first occurrence, even when it has no reference.
	for i := len(rows.sessions) - 1; i >= 0; i-- {
		id, r := rows.sessions[i].SessionID, &rows.refs[i]
		if readAgy && runtimeIDRe.MatchString(id) {
			x.agys[id] = r.runtimeAgyFields
		}
		if namesTranscript(id, r.Transcript.value) {
			x.transcripts[id] = r.Transcript.value
		} else {
			delete(x.transcripts, id)
		}
		if codex.IsUUID(r.CodexThread.value) && runtimeIDRe.MatchString(id) {
			if x.threads == nil {
				x.threads = map[string]string{}
			}
			x.threads[id] = r.CodexThread.value
		} else {
			delete(x.threads, id)
		}
	}
	if rows.badTranscript {
		x.transcripts = nil
	}
	if rows.badThread {
		x.threads = nil
	}
	return rows.sessions, x, nil
}

// generationPass drains the runners of a build no longer installed to the installed build's, one session at a time
// at its turn's end (runnergen), and tells the manager what its runners run when that changed. A host about to be
// replaced (ResidentReload.Leaving) leaves the sessions to the next one.
func (rh *RuntimeHost) generationPass(ctx context.Context) {
	dir, installed := noderunner.Dir(filepath.Dir(rh.path)), noderunner.Installed()
	var runners []runnergen.Runner
	for _, h := range rh.reg.runners() {
		h.mu.Lock()
		h.runnerStale = h.runner.Exe != installed
		runners = append(runners, genRunner{h, rh.reg})
		h.mu.Unlock()
	}
	rh.coordinator().Pass(ctx, runners)
	if report, changed := rh.builds.Observe(dir, installed, time.Now()); changed {
		if n := rh.current(); n != nil && n.peer != nil {
			_ = n.peer.Notify(nodeproto.EventRunnerBuilds, report)
		}
	}
}

// runnerBuilds is node.info's runners: nil without a runtime socket, or before its first generation pass.
func (rh *RuntimeHost) runnerBuilds() *proto.RunnerBuilds {
	if rh == nil {
		return nil
	}
	return rh.builds.Last()
}

func (rh *RuntimeHost) coordinator() *runnergen.Coordinator {
	rh.gensOnce.Do(func() {
		dir := noderunner.Dir(filepath.Dir(rh.path))
		moves := runnergen.OpenRegistry(dir)
		rh.gens = &runnergen.Coordinator{Logf: rh.logger.Printf, Moves: moves,
			Leaving: rh.leaving.Load,
			SourceGone: func(kind string, born int64) bool {
				return noderunner.Gone(dir, kind, born)
			},
			ListedOwner: func(id string) int64 {
				if owner := rh.reg.ownerOf(id); owner != nil {
					if rec := owner.runnerRecord(); rec != nil {
						return rec.At.UnixNano()
					}
				}
				return 0
			},
			OnMoved: func(id string, from, to runnergen.Runner) { rh.reg.moved(id, from.(genRunner).h, to.(genRunner).h) },
			OnBatchMoved: func(ids []string, from, to runnergen.Runner) {
				rh.reg.movedOffline(ids, from.(genRunner).h, to.(genRunner).h)
			},
			OnAbsent: func(id string, from runnergen.Runner) { rh.reg.dropSession(id, from.(genRunner).h) },
			RetireEmpty: func(r runnergen.Runner) {
				h := r.(genRunner).h
				rec := h.runnerRecord()
				if rec == nil || !h.isDraining() || !rh.reg.allOffline(h) {
					return
				}
				if (osproc.ProcIdentity{Start: rec.Start}).StillIs(rec.PID) {
					rh.logger.Printf("runner %s %s (pid %d): draining with zero live sessions and wedged; sending SIGTERM", rec.Kind, rec.Gen, rec.PID)
					_ = osproc.StopGroup(rec.PID, false)
				}
			}}
		rh.reg.mu.Lock()
		rh.reg.moving = moves.Moving
		rh.reg.committed = moves.Owner
		rh.reg.mu.Unlock()
	})
	return rh.gens
}

// moveNow moves session id off h, a draining runner, before a message starts its next turn there (runnergen); false
// when it stays (h is no draining runner, the session works, no runner of h's kind is current).
func (rh *RuntimeHost) moveNow(ctx context.Context, h *runtimeConn, id string) bool {
	var from, to genRunner
	var conns []runnergen.Conn
	for _, c := range rh.reg.runners() {
		g := genRunner{c, rh.reg}
		if g.Conn().Kind != h.runnerKind() {
			continue
		}
		if conns = append(conns, g.Conn()); c == h {
			from = g
		}
	}
	cur, ok := runnergen.Current(conns)
	if from.h == nil || !ok || cur.Serial == h.serial || cur.Drain != runnergen.Serving || from.Conn().Drain != runnergen.Draining || !slices.Contains(rh.reg.quiet(h), id) {
		return false
	}
	for _, c := range rh.reg.runners() {
		if c.serial == cur.Serial {
			to = genRunner{c, rh.reg}
		}
	}
	return to.h != nil && rh.coordinator().Move(ctx, from, to, id) == nil
}

// sessionsWork notes each session runner h lists at work: a receipt of its move off h is no longer true.
func (rh *RuntimeHost) sessionsWork(h *runtimeConn, list []proto.Session) {
	rec := h.runnerRecord()
	if rec == nil {
		return
	}
	for i := range list {
		s := &list[i]
		if runtimeSessionAtWork(s) {
			rh.coordinator().Active(rec.At, s.SessionID)
		}
	}
}

type genRunner struct {
	h *runtimeConn
	b *runtimeRegistry
}

func (g genRunner) Conn() runnergen.Conn {
	g.h.mu.Lock()
	defer g.h.mu.Unlock()
	return g.h.generationLocked()
}

func (h *runtimeConn) generationLocked() runnergen.Conn {
	return runnergen.Conn{Serial: h.serial, Born: h.runner.At, Kind: h.runner.Kind, Outdated: h.runnerStale, Drain: h.drain}
}

func (g genRunner) SetDrain(role runnergen.DrainState) {
	g.b.mu.Lock()
	defer g.b.mu.Unlock()
	g.h.mu.Lock()
	g.h.drain = role
	g.h.mu.Unlock()
	g.b.recomputeOwners() // who answers for its sessions depends on it, and their lists may not change for a while
}

func (g genRunner) SupportsOwnershipEpoch() bool {
	return g.h.declaration().OwnershipEpoch
}

func (g genRunner) Call(ctx context.Context, method string, params, out any) error {
	switch method {
	case "runtime.prepare_release", "runtime.seal", "runtime.prepare_adopt", "runtime.ownership", "runtime.writer":
		if !g.h.declaration().OwnershipEpoch {
			return &rpc.Error{Code: "unsupported", Message: method + ": runner does not support ownership_epoch"}
		}
	}
	return g.h.peer.Call(ctx, method, params, out)
}

func (g genRunner) Owns(id string) bool             { return g.b.ownerOf(id) == g.h }
func (g genRunner) Quiet() (live, offline []string) { return g.b.quietByLiveness(g.h) }
func (g genRunner) AllOffline() bool                { return g.b.allOffline(g.h) }

func (g genRunner) OfflineSessions(ctx context.Context) []string {
	var ids []string
	if err := g.Call(ctx, "runtime.offline_sessions", struct{}{}, &ids); err != nil {
		return nil
	}
	return ids
}

func (g genRunner) CheckOfflineBatch(ctx context.Context) (bool, error) {
	var caps struct {
		OfflineBatch bool `json:"offline_batch"`
	}
	err := g.Call(ctx, "runtime.generation_capabilities", struct{}{}, &caps)
	if err != nil {
		var coded *rpc.Error
		if errors.As(err, &coded) && coded.Code == "unsupported" {
			return false, nil
		}
		if strings.Contains(err.Error(), "not a handover call:") {
			return false, nil
		}
		return false, err
	}
	return caps.OfflineBatch, nil
}

func (g genRunner) SupportsOfflineBatch(ctx context.Context) bool {
	ok, err := g.CheckOfflineBatch(ctx)
	return err == nil && ok
}

func (g genRunner) ReleaseOffline(ctx context.Context, batch []runnergen.OfflineMove, commit bool) ([]runnergen.OfflineMove, error) {
	return g.offlineBatch(ctx, "runtime.release_batch", batch, commit)
}

func (g genRunner) AdoptOffline(ctx context.Context, batch []runnergen.OfflineMove) ([]runnergen.OfflineMove, error) {
	return g.offlineBatch(ctx, "runtime.adopt_batch", batch, false)
}

func (g genRunner) SnapshotOffline(ctx context.Context, batch []runnergen.OfflineMove) ([]runnergen.OfflineMove, error) {
	return g.offlineBatch(ctx, "runtime.offline_records", batch, false)
}

func (g genRunner) offlineBatch(ctx context.Context, method string, batch []runnergen.OfflineMove, commit bool) ([]runnergen.OfflineMove, error) {
	in := make([]harness.OfflineTransfer, len(batch))
	for i, e := range batch {
		in[i] = harness.OfflineTransfer{SessionID: e.ID, Epoch: e.Epoch, Record: e.Record, Before: e.Before}
	}
	var out []harness.OfflineTransfer
	if err := g.Call(ctx, method, harness.OfflineBatch{Entries: in, Commit: commit}, &out); err != nil {
		return nil, err
	}
	reply := make([]runnergen.OfflineMove, len(out))
	for i, e := range out {
		reply[i] = runnergen.OfflineMove{ID: e.SessionID, Epoch: e.Epoch, Record: e.Record, Err: e.Error, Before: e.Before, Preserved: e.Preserved}
	}
	return reply, nil
}
