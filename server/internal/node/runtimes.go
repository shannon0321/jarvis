package node

// Runtimes (AGENTS/integrations/runtimes.md, wire in AGENTS/protocol/protocol.md "Runtime ↔ node"): agent runtimes without a terminal that keep
// their own sessions — DSH's Web plugin first — connect to ~/.persona/runtime.sock and hang their
// sessions, status and interactions into this node. They are not hosts in the internal/host sense (where a terminal
// lives, the machine's engine): a runtime has no panes, it reports its own sessions and content, and it runs beside
// whichever engine the machine uses. Every runtime speaks the same protocol, so a new one needs no code here.
// The wire is the hub ↔ node JSON lines (internal/rpc) on a long-lived connection: the runtime pushes its session list,
// the items of watched sessions and live text; it asks the phone through interaction.create; the node sends it every
// session.* call for a session it lists. The hub and the apps see ordinary sessions and interactions.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// RuntimeProtocol is the runtime wire's version, answered to runtime.hello; it grows only for changes old runtimes misread.
const RuntimeProtocol = 1

// RuntimeSocketPath is where runtimes reach the node.
func RuntimeSocketPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(identity.SocketDir(home), "runtime.sock")
}

const runtimeCallTimeout = 30 * time.Second

// Keep the reply open through native startup and allow time for cleanup and
// the first input receipt. A host timeout loses the driver's startup outcome.
const runtimeStartTimeout = harness.SessionOpenTimeout + runtimeCallTimeout

// runtimeIDRe: runtime ids and the session ids a runtime may use. Wider than validID (DSH names them session-<uuid>), never a path.
var runtimeIDRe = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// runtimeHello is what a runtime says about itself first.
type runtimeHello struct {
	// Runtime is the runtime's id ("dsh"): its sessions' default agent and space kind.
	Runtime string `json:"runtime"`
	// Name is what the apps call it ("DSH"): its sessions' agent_label, the text of errors about them. Default: Runtime.
	Name string `json:"name,omitempty"`
	// Agent is the agent its sessions run, when it is not the runtime itself (a runtime hosting Claude Code).
	Agent   string `json:"agent,omitempty"`
	Version string `json:"version,omitempty"`
	// Instance identifies the process behind the connection (the SDK makes one per runtime it creates): a reconnect
	// says the same, another process configured with the same runtime id does not and is refused (runtime_conflict).
	// Empty from older runtimes.
	Instance string `json:"instance,omitempty"`
	// Verified runners report the role they kept when the host went away.
	Draining       *bool `json:"draining,omitempty"`
	OwnershipEpoch bool  `json:"ownership_epoch,omitempty"`
	// Launcher, when set, is offered in the new-session form; session.start with it goes to this runtime.
	Launcher string `json:"launcher,omitempty"`
	// LauncherModel is what the form shows next to the launcher (e.g. the runtime's default model).
	LauncherModel string `json:"launcher_model,omitempty"`
	// Launchers are more entries for the form, each with the agent it starts and its models: a runtime running
	// several agents (Paseo: one per provider, runtimecontrol.go). runtime.launchers replaces them later.
	Launchers []runtimeLauncher `json:"launchers,omitempty"`
	Caps      struct {
		Start            bool `json:"start"`
		Send             bool `json:"send"`
		Steer            bool `json:"steer"`
		SessionCatalog   bool `json:"session_catalog"`
		PriorityInput    bool `json:"priority_input"`
		SegmentOutcomes  bool `json:"segment_outcomes"`
		ChildSessionRefs bool `json:"child_session_refs"`
		Interrupt        bool `json:"interrupt"`
		InterruptQueue   bool `json:"interrupt_queue"`
		Rename           bool `json:"rename"`
		Close            bool `json:"close"`
		Rewind           bool `json:"rewind"`
		Fork             bool `json:"fork"`
		QueueEdit        bool `json:"queue_edit"`
		QueueSendNow     bool `json:"queue_send_now"`
		// Assistant: its launcher may run the Persona assistant (assistant_runtime.go; AGENTS/integrations/runtimes.md "Assistant").
		Assistant bool `json:"assistant"`
		// Execution reports the actual per-session execution environment via session.execution.
		Execution bool `json:"execution"`
		// Modes: the phone's permission mode and effort for its sessions go to it (session.modes).
		Modes bool `json:"modes"`
		// Model permits session.modes model changes. Models provides live launchers.models discovery.
		Model             bool  `json:"model"`
		Models            bool  `json:"models"`
		SendModelSettings *bool `json:"send_model_settings,omitempty"`
		// Check performs the launcher availability probe in the runtime's authenticated context.
		Check bool `json:"check"`
		// KeepAlways: the runtime keeps no session rule of its own and asks the hub to remember "Always allow for this session" for it
		// (#3974): its permission cards that offer always get the node's key for the tool. A runtime that keeps its own
		// rule (opencode's save rule, Paseo's suggestions) does not say it, so its grant is never widened to the tool.
		KeepAlways bool `json:"keep_always"`
		// Seen: session.seen goes to it when the user saw one of its sessions in Persona (#6299), for a runtime that
		// keeps an unread mark of its own (Paseo's requiresAttention) to clear it there too.
		Seen bool `json:"seen"`
		// Archive: session.archive / session.unarchive go to it, for its own reversible archive (archive.go): a
		// session the user archives in Persona is archived there too, and restored with it.
		Archive bool `json:"archive"`
		// Readonly: a session.start with permission_mode "plan" either starts in a read-only mode before its first
		// prompt runs or is refused with readonly_unsupported; it never falls back to a writable provider (#3238).
		Readonly           bool                             `json:"readonly"`
		UnattendedReadOnly bool                             `json:"unattended_read_only"`
		ToolPreparation    assistantwire.DriverCapabilities `json:"tool_preparation"`
		// History: sessions.history goes to it (its driver's listHistory), for sessions active in a time window,
		// inactive ones too (sessions_history.go).
		History bool `json:"history"`
	} `json:"caps"`
}

// adoptRunner makes h the built-in driver of kind, from its runner rec (nil: not one) registered in dir: it outlives
// this host, and so do its sessions' tool catalog epochs (kept beside its record), with the tickets signed with them.
// installed is the installed build's fingerprint: a runner of another build drains (runnergen).
func (h *runtimeConn) adoptRunner(rec *noderunner.Record, hello runtimeHello, dir, installed string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rec != nil && h.builtin == "" {
		h.builtin, h.runner = hello.Runtime, rec
		h.runnerStale = rec.Exe != installed
		switch {
		case hello.Draining == nil:
			h.drain = runnergen.Unconfirmed
		case *hello.Draining:
			h.drain = runnergen.Draining
		}
		path := noderunner.EpochsPath(dir, *rec)
		h.catalogEpoch.Restore(noderunner.LoadEpochs(path))
		h.catalogEpoch.Persist(func(e map[string]sessiontools.EpochState) { noderunner.SaveEpochs(path, e) })
	}
}

// isRunner: h proved to be a runner (noderunner); isDraining: one told to drain (runnergen).
func (h *runtimeConn) isRunner() bool { return h.runnerRecord() != nil }

func (h *runtimeConn) isDraining() bool { return h.drainState() == runnergen.Draining }

func (h *runtimeConn) drainState() runnergen.DrainState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.drain
}

// runnerKind is the kind of the runner h proved to be, "" for any other runtime.
func (h *runtimeConn) runnerKind() string {
	if rec := h.runnerRecord(); rec != nil {
		return rec.Kind
	}
	return ""
}

// runnerRecord is the runner h proved to be, nil for any other runtime.
func (h *runtimeConn) runnerRecord() *noderunner.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.runner
}

// stampDriverLocked says on s which of the node's processes drives h's sessions (proto.Session.ControllerDriven…):
// this host for a companion in it, a runner (stale: of another build than the host's), neither for a runtime of its
// own. Callers hold h.mu.
func (h *runtimeConn) stampDriverLocked(s *proto.Session) {
	s.ControllerDriven, s.RunnerDriven, s.RunnerStale = h.builtin != "" && h.runner == nil, h.runner != nil, h.runnerStale
}

// runtimeConn is one connected runtime.
type runtimeConn struct {
	runner       *noderunner.Record   // the built-in driver's runner this runtime proved to be (runtimehost registerRuntime)
	runnerStale  bool                 // its runner's build is not the installed one (runnergen); under mu
	drain        runnergen.DrainState // role acknowledged on this connection, under mu
	serial       int
	connectedAt  uint32
	peer         *rpc.Peer
	catalogEpoch sessiontools.Epochs
	coordinator  *runnergen.Coordinator

	// out sends the manager what this runtime says, in order, without holding up its reader (hook_outbox.go).
	out outbox

	mu sync.Mutex
	// A compaction boundary publishes its row and updates its checkpoint before a hook can read the new phase.
	compactionRows sync.Mutex
	// drop ends the connection (RuntimeHost.serve's); nil in tests that make connections by hand.
	drop     func()
	hello    runtimeHello
	ready    bool            // runtime.hello arrived
	listed   bool            // a runtime.sessions arrived on this connection: before that nobody knows what it runs
	sessions []proto.Session // its last runtime.sessions
	rowIndex map[string]int  // first position of each session id, under mu with sessions
	rowVers  map[string]uint64
	rowSeq   uint64
	// watches: the latest session.watch this connection was sent for each session the hub watches. The token counter is
	// per connection and is never reset while it can have an RPC outstanding, so a late error cannot end a newer attempt
	// or a later hub watch.
	watches        map[string]runtimeWatchState
	nextWatchToken uint64
	assistantPIDs  map[string]int
	// onWatchFailed is nil in production and used by concurrency tests to observe completion after locks are released.
	onWatchFailed func()
	// drivenTold: sessions this connection was told the hub started through another runtime (runtime.driven).
	drivenTold map[string]bool
	// What its list said beyond the rows the apps see: the terminal pane a session runs in (pane_id), the Claude
	// session whose transcript holds a session's conversation (transcript: a runtime running Claude Code through its
	// SDK, Paseo; runtimetranscript.go), and the Codex thread a session's conversation is (codex_thread: a runtime
	// running Codex, Paseo; runtimecodex.go).
	panes        map[string]string
	transcripts  map[string]string
	agys         map[string]agy.Ref
	codexThreads map[string]string
	// daemon is its id in daemons.json when the node dialed it (daemons.go), "" for a runtime on the socket.
	daemon string
	// builtinAgy is true only when RuntimeHost.registerRuntime verified this connection matches the built-in
	// Antigravity ACP driver (runtime_companions.go).
	builtinAgy bool
	builtin    string
	// pid is the process at the other end of the runtime socket; 0 when not known (a daemon's link, the Orca bridge,
	// a system that does not tell). A runtime running the assistant vouches for its descendants' MCP servers
	// (mcpAssistantOf).
	pid int
}

// isDaemon: the node dialed it (a daemon in daemons.json), it did not connect to the socket.
func (h *runtimeConn) isDaemon() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.daemon != ""
}

func (h *runtimeConn) toolPreparation() assistantwire.DriverCapabilities {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello.Caps.ToolPreparation
}

// declaration snapshots the negotiated capabilities without holding a lock over a peer call.
func (h *runtimeConn) declaration() runtimeHello {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello
}

// id is the runtime's id ("" before hello).
func (h *runtimeConn) id() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello.Runtime
}

func (h *runtimeConn) compactionHook() bool {
	engine, _ := harnesspolicy.EngineOf(h.id())
	return engine.CompactionHook
}

func (h *runtimeConn) compactionRunning(id string) bool {
	row, ok := h.row(id)
	return ok && row.Compaction != nil && row.Compaction.State == proto.CompactionRunning
}

// agent is the agent its sessions run.
func (h *runtimeConn) agent() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hello.Agent != "" {
		return h.hello.Agent
	}
	return h.hello.Runtime
}

// assistant: the runtime runs the Persona assistant's conversations (caps.assistant).
func (h *runtimeConn) assistant() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello.Caps.Assistant
}

// label is what the apps call the runtime.
func (h *runtimeConn) label() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hello.label()
}

func (r runtimeHello) label() string {
	if r.Name != "" {
		return r.Name
	}
	return r.Runtime
}

// splitRuntimeChild splits the id of a runtime session's subagent, "<parent>@<child>" (the id Claude's subagents have
// too: AGENTS/protocol/protocol.md "Runtime ↔ node"); false for any other id.
func splitRuntimeChild(id string) (parent, child string, ok bool) {
	parent, child, ok = strings.Cut(id, "@")
	return parent, child, ok && runtimeIDRe.MatchString(parent) && runtimeIDRe.MatchString(child)
}

// row is this runtime's row for session id.
func (h *runtimeConn) row(id string) (proto.Session, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rowIndex == nil && len(h.sessions) != 0 {
		h.setSessionsLocked(h.sessions) // A connection constructed with rows already set.
	}
	if i, ok := h.rowIndex[id]; ok {
		return h.sessions[i], true
	}
	return proto.Session{}, false
}

// setSessionsLocked replaces the list and its index together. The caller holds
// h.mu. Once published, a list's rows can be read outside the lock.
func (h *runtimeConn) setSessionsLocked(rows []proto.Session) {
	prevRows, prevIndex := h.sessions, h.rowIndex
	h.sessions = rows
	h.rowIndex = nil
	if len(rows) == 0 {
		clear(h.rowVers)
		return
	}
	h.rowIndex = make(map[string]int, len(rows))
	var offlineCount int
	for i := len(rows) - 1; i >= 0; i-- {
		id := rows[i].SessionID
		h.rowIndex[id] = i
		if rows[i].Status != proto.StatusOffline {
			if len(h.rowVers) != 0 {
				delete(h.rowVers, id)
			}
			continue
		}
		offlineCount++
		if h.rowVers == nil {
			h.rowVers = make(map[string]uint64)
		}
		if oldIdx, ok := prevIndex[id]; ok && oldIdx < len(prevRows) && h.rowVers[id] != 0 &&
			prevRows[oldIdx].Status == proto.StatusOffline && sameRuntimeRow(&prevRows[oldIdx], &rows[i]) {
			continue
		}
		h.rowSeq++
		h.rowVers[id] = h.rowSeq
	}
	if len(h.rowVers) > offlineCount {
		for id := range h.rowVers {
			if idx, ok := h.rowIndex[id]; !ok || rows[idx].Status != proto.StatusOffline {
				delete(h.rowVers, id)
			}
		}
	}
}

func sameRuntimeRow(a, b *proto.Session) bool {
	if a.UpdatedAt.Equal(b.UpdatedAt) {
		return reflect.DeepEqual(a, b)
	}
	return runtimeadapter.SameRow(*a, *b)
}

// listLen is how many rows its last runtime.sessions kept.
func (h *runtimeConn) listLen() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sessions)
}

func (h *runtimeConn) sessionsCopy() []proto.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]proto.Session(nil), h.sessions...)
}
