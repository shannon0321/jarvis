// Package node runs on every machine: it drives herdr/claude locally and talks to the hub over stdio RPC.
package node

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/backoff"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extension/mcprun"
	"github.com/shannon0321/jarvis/server/internal/gitworktree"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/keylock"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/node/androidmcp"
	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/clipshare"
	"github.com/shannon0321/jarvis/server/internal/node/computeruse"
	"github.com/shannon0321/jarvis/server/internal/node/conditions"
	"github.com/shannon0321/jarvis/server/internal/node/cuadriver"
	"github.com/shannon0321/jarvis/server/internal/node/dirmemo"
	"github.com/shannon0321/jarvis/server/internal/node/doctor"
	"github.com/shannon0321/jarvis/server/internal/node/eventdiag"
	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/node/folderaccess"
	"github.com/shannon0321/jarvis/server/internal/node/gates"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/peer"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/terminal"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/hookengine"
	"github.com/shannon0321/jarvis/server/internal/node/interactivetty"
	"github.com/shannon0321/jarvis/server/internal/node/inventory"
	lifecyclejournal "github.com/shannon0321/jarvis/server/internal/node/lifecycle"
	"github.com/shannon0321/jarvis/server/internal/node/listpace"
	"github.com/shannon0321/jarvis/server/internal/node/machine"
	"github.com/shannon0321/jarvis/server/internal/node/mcpbroker"
	"github.com/shannon0321/jarvis/server/internal/node/peerreceipt"
	"github.com/shannon0321/jarvis/server/internal/node/ports"
	"github.com/shannon0321/jarvis/server/internal/node/preview"
	"github.com/shannon0321/jarvis/server/internal/node/reload"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/node/supervisioninput"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/nodeupdate"
	"github.com/shannon0321/jarvis/server/internal/prefixobs"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/quota"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/streams"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/update"
)

type Node struct {
	sessionsOnce     sync.Once
	sessions         *sessions.Domain
	projectInventory inventory.Directories
	conditions       *conditions.Domain
	harnessOnce      sync.Once
	harnesses        map[string]*harness.Native
	lifecycle        *lifecyclejournal.Queue
	codexClientOnce  sync.Once
	codexAppServer   *appserver.Client
	projectRootsOnce sync.Once
	projectRoots     *gitworktree.ProjectRoots

	segmentStarts segmentStarts
	runtimeUsage  runtimeUsageReports

	peerReceipts     *peerreceipt.Store
	managerInfoOnce  sync.Once // Only initial node.info negotiates source delivery.
	sourceSend       atomic.Bool
	streamText       atomic.Bool
	turnReceipts     atomic.Bool
	managerHooks     atomic.Bool
	usageFileWindows atomic.Bool
	managerMCPHooks  atomic.Bool          // the manager judges Persona's tool calls (hookwire.ManagerMCPHooksV1)
	hookAnswers      hookengine.RuleCache // the manager's last hook rules, kept while it does not answer

	// The assistant's one memory (memory_merge.go), both under memoryMu: per project key, the other profiles' notes
	// already merged, and when a merge that failed is tried again.
	memoryMerged     map[string]map[string]bool
	memoryMergeRetry map[string]time.Time

	memoryMu sync.Mutex
	Version  string
	catalogs launcherCatalogs

	updater           *nodeupdate.Manager // resident-owned, shared across attach connections
	reload            *ResidentReload     // admission/draining while the attach transport stays available
	managerConnection string              // one Manager peer, including any resumed transport
	managerExcluded   atomic.Bool         // a late nonparticipant has no hold or release grant

	// decided: calls another PermissionRequest hook answered (hookdecided.go).
	decided decisions
	// questions: AskUserQuestion calls shared by the terminal and the phone (questioncalls.go).
	questions questionCalls

	// bootAt: when this node started. A session whose record says it was started in a pane before this ran in the
	// previous herdr server, so the restart is what ended it (interrupted.go).
	bootAt time.Time

	// sock: the node socket file this node listens on (hooks.go), to tell it from one put in its place.
	sockMu sync.Mutex
	sock   os.FileInfo

	// claudeStart, claudeReady: when set, how long a start waits for the shell to run claude, then for claude's
	// input box, in place of claudeStartWait and claudeReadyWait (tests; claudeready.go). readyPoll replaces only
	// the Claude/Codex polling interval for scripted hosts; the normal interval remains 500 ms.
	claudeStart, claudeReady, readyPoll time.Duration
	// shellSettle, shellQuiet, shellAsk: when set, how long a start waits at most for a new tab's shell to settle, how
	// long its screen must stay the same, and how long a startup question may stay on screen, in place of
	// shellSettleWait, shellQuietFor and shellQuestionWait (tests; shellsettle.go).
	shellSettle, shellQuiet, shellAsk time.Duration
	// shellSettled: the fixture's shell is already ready (tests whose herdr call traces have no settle reads).
	// A real node always watches the new tab's shell (shellsettle.go).
	shellSettled bool

	// firstPromptParent owns background delivery checks in an isolated fixture. Nil keeps the normal detached
	// lifetime: a start's request may end before its first message reaches the transcript.
	firstPromptParent context.Context

	// doctorAt replaces the places node.doctor looks at (tests; doctor_rpc.go).
	doctorChecks *doctor.Doctor
	doctorAt     func() DoctorOptions
	machineOnce  sync.Once
	machine      *machine.Service
	fileOnce     sync.Once
	fileBrowser  *files.Service

	home         string
	sessionScope *nodeSessionScope
	dir          string // ~/.persona
	exe          string // this program's file, links followed: what an update replaces ("" in tests: bin)
	bin          string // the spelling of this program handed to the processes it starts (selfprogram.go)
	uid          string // the computer's own id (machineuid.go); empty when it could not be read or made
	// Program is what bin is (nodeproto.ProgramPersonad / ProgramPersonaNode), for node.info; "" says nothing.
	Program string
	// managed: launchers kept by the hub (managed.go)
	managed managedLaunchers
	// external is registered only by this node's trusted local configuration.
	external *externalAdapterRegistry
	// externalStarts contains cancelable initialization only, never the lifetime of an established conversation.
	externalStarts externalStarts

	hosts      *host.Registry // the terminal hosts, by kind (hosts.go): the one of the machine's engine
	owners     ownership      // which host owns a session seen live in two (ownership.go)
	hstart     herdrStarter   // starting herdr's server when it is not running (herdrstart.go)
	hinstall   herdrInstaller // installing herdr when there is none (herdrinstall.go)
	peer       *rpc.Peer
	mcpBroker  *mcpbroker.Domain
	androidMCP *androidmcp.Domain
	logger     *log.Logger
	// hubPersonaContracts is connection-local: Attach makes a fresh Node on each reconnect.
	hubPersonaContracts atomic.Bool
	// hubMCPWait gates the opt-in interim local-socket lines on the authenticated hub's advertised feature.
	hubMCPWait atomic.Bool
	// mcpWaits are only the local calls that asked for progress updates, by their opaque per-call id.
	mcpWaitMu sync.Mutex
	mcpWaits  map[string]*pendingMCPWait
	// lcu drives amontlabs/lcu for the computer-use plugin when that backend is selected (lcu_mcp.go).
	lcuMu   sync.Mutex
	lcuSess *computeruse.Connection

	// claudeStartDir: the CLAUDE_CONFIG_DIR plain `claude` is started with (hub.json machines[].claude_start_dir,
	// managed.go); "" leaves claude to its default.
	claudeStartDir atomic.Pointer[string]

	mu           sync.Mutex
	titleMu      sync.Mutex // orders the custom-title lines renames write (rename.go retitle)
	deltaMu      sync.Mutex // orders the session.delta sends (emitDelta, flushPartial)
	deltaBases   map[string]string
	deltaWindows runtimeadapter.TextWindows
	state        *sessions.State
	files        map[string]*transcript.File // session id -> parsed transcript
	paths        map[string]string           // session id -> transcript path
	pathsAt      map[string]time.Time        // when a path was last reported or chosen (transcriptPath looks again after 30 s)
	// projectGlobs counts globProjects calls, each a read of every projects directory: one per row looked up again
	// was a few hundred a list on a computer with many parked sessions, past the half minute a found path is trusted for.
	projectGlobs atomic.Int64
	pathLooks    *dirmemo.Memo  // what a lookup found in the projects directories, while they stay as they were
	listPush     listpace.Lists // the list's builds: one at a time, paced in New (notifySessionsSoon, pollAgents)
	agyOnce      sync.Once
	agy          agyContent
	agents       map[string]host.Agent // session id -> live agent
	// onAgentsList: the parked sessions whose pane is on Claude's agents list, listed in it read-only (claudebg.go).
	onAgentsList map[string]bool
	// lastPanes: the pane each session was last seen live in (it is no longer live when its agent exits or is
	// suspended), to tell the two apart when a send finds it gone on a host that cannot resume it.
	lastPanes       map[string]string
	launches        map[string]claudeLaunch    // herdr pane -> how Persona started its Claude, for herdr's restore (herdrresume.go)
	resumes         keylock.Map[string]        // one resume report at a time per herdr pane (herdrresume.go reportResume)
	panes           map[string]string          // pane id -> session id (learned from hooks)
	layouts         map[string]layout          // host kind -> space / slot names from its last snapshot
	procs           map[string]*assistantProc  // headless assistant conversations (assistant.go)
	titles          map[string]string          // session id -> title given before its transcript existed (rename.go retitle)
	akeys           map[string]*assistantProc  // the key a Codex conversation's MCP server reports until its thread exists
	metas           map[string]quickMeta       // transcript path -> cached meta; deleted ones leave it (meta_prune.go)
	goneDirs        map[string]time.Time       // cwd -> newest mtime of a deleted transcript pruned from metas (dirsByUse)
	bgScans         map[string]*bgScan         // transcript path -> incremental background-task scan
	panePIDs        map[string]panePID         // pane -> its claude pid (machines without herdr's claude integration)
	paneSeen        map[string]time.Time       // claude pane without a host session id -> first seen (zero: there when node started)
	modes           map[string]sessionModes    // session id -> mode / effort set from the app (modes.go)
	terms           map[string]*termStream     // session id -> its terminal streaming to the hub (terminal.go)
	fulls           map[string]*fullClient     // client id -> a full herdr client running for the web (fullclient.go)
	focus           focusState                 // focus sync for the full views (focus.go)
	suggests        map[string]*suggestState   // session id -> Claude's suggested next message (suggestion.go)
	driving         map[string]bool            // session id -> Persona is working its TUI (a picker it opened is not "blocked")
	blockedAt       map[string]time.Time       // session id -> when host status first became blocked without clearing
	firstWait       sync.WaitGroup             // first messages being checked (terminal_first_input.go)
	restartsRunning atomic.Int32               // queued permission-mode restarts running (mode_restart.go)
	events          *herdrEvents               // herdr's event stream (herdrevents.go)
	hostSig         map[string]*watcherSignals // change signals of the registered watcher hosts, by host kind (herdrevents.go)
	cdirs           *claudeDirs                // Claude Code config directories in use (claudedirs.go)
	cfiles          claudeFiles                // every claude's sessions/<pid>.json as last parsed (claudefiles.go)
	ttft            turnTTFTTracker

	recoveryDelivery keylock.Map[string] // a runtime hook reply or a message can carry the checkpoint

	profileSeeder   assistantrt.ProfileSeeder
	hooks           *hookTurns // per-session turn counters from Persona's hooks (hookturn.go)
	codices         *codexRegistry
	oldCache        map[string]oldCodexLookup // opaque-id hits and misses, bounded by directory stamps and a one-minute TTL
	takeovers       codexTakeovers
	usageWin        usageWindowsState // subscription rate-limit windows (usagewindows.go, #2432)
	machineID       string
	sends           sentLog     // recent client_msg_ids (sendsafe.go)
	echoes          echoLog     // sends tied to their transcript lines (echo.go)
	typing          typingLocks // one send at a time per session (sendsafe_turns.go)
	recovery        typingLocks // guarded resumes and user closures; first-message delivery takes typing independently
	deferredInputs  harness.DeferredInputs
	sendOrder       sendQueue       // sends waiting for a start, in the order they came (sendsafe_turns.go)
	firstAgentSends sendQueue       // first inputs to sessions started without a message
	cx              codexCards      // Codex questions and approvals listed to the hub (codexask.go)
	kept            map[string]bool // sessions always listed (node.configure keep_sessions)
	forked          map[string]bool // sessions "Branch to new chat" made (fork.go): listed however short they are
	// ccPlugins: Persona's Claude Code plugin in the sessions outside Persona's terminals that loaded it (ccplugin.go).
	ccPlugins peer.PluginRegistry
	// freshForks: branches nothing has started yet, which a message may start (stopped.go); a stopped agent may not.
	freshForks map[string]bool
	starts     startLog  // sessions starting in the background (starting.go)
	ups        uploads   // files arriving from the phone (upload.go)
	sysOnce    sync.Once // system: read once (metrics.go)
	sys        proto.System

	// droppedResume: herdr servers (ServerID) found too old to keep a resume command, each warned about once
	// (herdrresume.go warnDroppedResume).
	droppedResume map[string]bool

	// startsBegun: when the latest start of a session that starts does not hold began (transcript_files.go).
	startsBegun startsBegun

	// share: what the node keeps of launcher switches outside the state records, shared by a resident node's Nodes
	// (switch_share.go, attach.go); nil until the first use when attach set none (switches).
	share atomic.Pointer[switchShare]

	// recoveries: a conversation's bounded model-failure recovery, surviving the process replaced by a model switch.
	// recoveryClosed stops the ended connection's Node from starting another attempt while its processes hand over.
	recoveries     map[string]*assistantTurnRecovery
	recoveryClosed bool
	// ended: this Node's connection is over and its conversations are being handed over or stopped (keepAssistant).
	ended bool
	// adoptedFailures: failures a handover carried here, resumed once this connection's session state is loaded.
	adoptedFailures []adoptedFailure
	// fallbacks: each conversation's last model switch that answered, and the hold on it (assistant_fallback_hold.go).
	fallbacks map[string]*assistantFallback
	// unavailable: launcher + "\x00" + model a recovery found the gateway does not serve, and until when it is skipped.
	unavailable map[string]time.Time
	// recoveryPersistMu serializes each recovery marker's snapshot with its session-state update and persist callback.
	recoveryPersistMu sync.Mutex
	// recoveryMarks: the client-visible, node-owned record of each protected conversation's model recovery (#7824).
	// The durable copy lives in session state (state.put); this map is the working one and its hydration source.
	recoveryMarks map[string]*proto.ModelRecovery

	// runtimes: agent runtimes without a terminal, connected on runtime.sock (runtimes.go); runtimeSock overrides the
	// socket path (tests).
	runtimes    *runtimeRegistry
	runtimeSock string
	// runtimeHost: the runtime socket this Node lists runtimes from — the resident node's, shared by its Nodes
	// (attach.go), or its own for the one connection it serves (runtimehost.go).
	runtimeHost      *RuntimeHost
	autoCompanions   bool
	eventDiag        *eventdiag.Recorder
	interactiveTTY   *interactivetty.Domain
	interactivePanes sync.Map

	// keeper: a resident node's conversations between hub connections (assistant_keep.go); nil without one.
	keeper *assistantKeeper
	// Resuming (attach_resume.go): a resident node keeps a connection whose transport ended resumeWindow for the
	// manager to take back; onPeer is told the connection's peer once it is made.
	resumeWindow time.Duration
	onPeer       func(*rpc.Peer)
	// out sends the manager what hooks saw, the state they change and which line a sent message is, liveText the text
	// headless conversations write and the status lines; neither holds up who tells it (hook_outbox.go).
	out, liveText outbox
	// replayed is closed once what standby took while no manager was connected went to this one (spool_replay.go): new
	// hooks wait for it, so the manager hears them after the older ones. nil (tests' Nodes): nothing waits.
	replayed chan struct{}
	// ahead: the sessions and panes of live hooks that went before the replay (spool_replay.go).
	ahead replayAhead
	// spool is the resident node's (Attach), nil elsewhere: a node that serves by itself neither keeps nor replays.
	spool *spool
	// stateReady is closed once the session state came from the manager (loadState, or a later try, reloadState);
	// stateMissed once the first try failed.
	stateReady  chan struct{}
	stateMissed chan struct{}

	// codexStarting: panes a Codex start is opening (external_terminal_command.go): no thread is guessed for them meanwhile.
	codexStarting map[string]bool
	// codexClaims: public thread ids claimed by starting panes until bindPane and the initial state.put.
	codexClaims map[string]string
	// keptStarts: the tabs of failed starts kept open for a while, by pane (shellsettle.go keepStartTab); n.mu.
	keptStarts map[string]keptStart
	// finishedSince: when each finished Agent's terminal was first seen at rest, with its screen (finished_close.go);
	// n.mu.
	finishedSince map[string]finishedClock

	expectedTokensMu sync.Mutex
	expectedTokens   map[string]map[string]string
	expectedSynced   bool

	prefixOnce sync.Once
	prefix     *prefixobs.Recorder

	// ports: the agents' listening ports (ports.go); streams: the forwarded connections to them (streams.Mux).
	portsOnce sync.Once
	ports     *ports.Service
	streams   *streams.Mux
	// preview: the headless browser of dev server previews (preview_browser.go), made on first use.
	preview     *preview.Host
	previewOnce sync.Once

	// hostAgents: each host's agents in its last answer (refreshHosts), kept for a host that does not answer.
	hostAgents map[string][]host.Agent
	// paneClaudes: when the outside-claude list first saw each claude whose environment names an engine pane, by pid
	// (claudeInPane's grace while its engine has not reported it yet).
	paneClaudes map[int]paneClaudeSeen
	paneEnv     func(pid int) map[string]string // a test's, set before the node runs: what paneEnvOfPID reads instead
	// workspaceDirs avoids resolving every listed session directory every second.
	workspaceDirs workspaceDirectoryCache

	// fileUse: when each parsed transcript in files was last asked for (a counter), to drop the least recently used.
	fileUse map[string]uint64
	useTick uint64

	// The Feishu gate for the assistant (larkgate.go): the hub's config, cached, and the writes "Always allow in this session" lets through.
	larkCfg          proto.AssistantLark
	larkCfgAt        time.Time
	larkAllowed      map[string]bool
	gateOnce         sync.Once
	toolPolicy       *gates.Gate
	editedAnswers    sync.Map
	interactionWaits lifecyclejournal.Interactions
	// Lazily created tool-gate credentials proxy.
	gp *gateProxy
	// lark-cli (larkcligate.go): each command's risk level as lark-cli reported it, and where the binary is.
	larkRisks    map[string]string
	larkCLIPaths map[string]string

	// assistantPrepared keeps each assistant directory's last prepare state (clicall.go).
	assistantPrepared map[string]assistantPrepareState
	// Keep both native skill directories and their startup instructions consistent across concurrent prepares and launches.
	assistantSkillsMu sync.Mutex

	// claudeV is claude's version as last asked (agentplugin.go).
	claudeV claudeVersionCache
	// resumeSignIn: launchers' sign-in per profile as last asked for a resume (assistant_resume_signin.go).
	resumeSignIn resumeSignInCache

	// agentFilters: the extensions' filters of sessions kept out of the list (node.configure, agentfilters.go)
	agentFilters []proto.AgentFilter
	// agentDirsBlocked: the patterns of the Agent folder rules that block (node.configure agent_dirs_blocked, agentdirs.go)
	agentDirsBlocked []string

	// assistantLife: a conversation's process is taken, compacted or closed by one of assistantSend,
	// assistantCompact, restoreModel, a queue edit (assistantEditQueue) at a time (model_restore.go, #2528)
	assistantLife  typingLocks
	restores       restoreMarks // "back to the configured model" asked, until newer model evidence (model_restore.go)
	lifecycleHooks *hookengine.Engine
	cuaSessions    *cuadriver.Registry // which agent session owns each Cua Driver session (computer.go)
	hookFlights    hookFlights         // hook calls in progress by session: their process waits on them (model_restore.go)

	// screens: live-screen hardware video channel (#3954). Login binding per `pair` and the busy count (screen.go).
	// screenStart starts the capture/encode helper (Persona Screen.app) for a stream: startScreenHelper on a Mac
	// (screenhelper.go), nil elsewhere, where screen.dial returns video_unavailable and the screen stays RFB only.
	screens     *screenLogins
	screenStart func(ctx context.Context, id, pair string, keepAwake bool, done func()) error

	// folders: asks for a folder's list before it is used, on a Mac, which can hold one back; nil elsewhere.
	folders *folderaccess.Gate
	// discovery limits implicit directory reads on a Mac.
	discovery *folderaccess.Discovery
}

func New(version string) (*Node, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	// ssh sessions get a minimal PATH; herdr and claude usually live in ~/.local/bin. Tools a version manager installs
	// (git-lfs through mise, #10127) come after the rest (toolpath.go).
	// A later hub connection of a resident node starts from the PATH the last New made, without hub.json's directories
	// (withoutExtraPath): those already lead with these, and the configure that follows puts hub.json's back.
	extra := []string{filepath.Join(home, ".local/bin"), filepath.Join(home, "bin"), filepath.Join(home, "go/bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/local/go/bin"}
	path, resident := withoutExtraPath(os.Getenv("PATH"))
	if !resident {
		path = strings.Join(append(extra, path), string(os.PathListSeparator))
	}
	path = withDirsAfter(path, versionManagerShims(home, os.Getenv))
	os.Setenv("PATH", path)
	resetExtraPath(path)
	dir, err := identity.PrepareHome(home)
	if err != nil {
		return nil, err
	}
	exe, bin, err := selfProgram(home, dir) // after PrepareHome: its alias is one of bin's spellings (selfprogram.go)
	if err != nil {
		return nil, err
	}
	scope, err := readNodeSessionScope(home, dir)
	if err != nil {
		return nil, err
	}
	n := &Node{
		conditions:   conditions.New(conditions.Dependencies{}),
		doctorChecks: newDoctor(),

		Version:      version,
		bootAt:       time.Now().UTC(), // sessions started before this were the previous herdr server's (interrupted.go)
		home:         home,
		peerReceipts: peerreceipt.New(dir, time.Now),
		dir:          dir,
		exe:          exe,
		bin:          bin,
		logger:       log.New(os.Stderr, "node: ", log.LstdFlags|log.Lmsgprefix),
		files:        map[string]*transcript.File{},
		paths:        map[string]string{},
		pathLooks:    dirmemo.New(agyClock{}, pathRecheck, time.Second),
		agents:       map[string]host.Agent{},
		panes:        map[string]string{},
		procs:        map[string]*assistantProc{},
		akeys:        map[string]*assistantProc{},
		metas:        map[string]quickMeta{},
		bgScans:      map[string]*bgScan{},
		panePIDs:     map[string]panePID{},
		modes:        map[string]sessionModes{},
		driving:      map[string]bool{},
		events:       newHerdrEvents(),
		cdirs:        newClaudeDirs(),
		claudeV:      claudeVersionCache{file: filepath.Join(dir, "claude-version")},
		hooks:        &hookTurns{},
		codices:      newCodexRegistry(),
		runtimes:     newRuntimeRegistry(),
		screens:      newScreenLogins(),
	}
	n.eventDiag = eventdiag.New(eventdiag.Dependencies{Clock: agyClock{}, RootDir: n.dir, Logf: n.logf})
	n.listPush.Pace(nil, listEvery, slowSnapshot)
	n.cuaSessions = cuadriver.New(cuadriver.Dependencies{Driver: cuaDriver{n}, Logf: n.logf})
	n.lifecycleHooks = n.newLifecycleHooks(dir)
	n.sessionScope = scope
	n.lifecycle, err = lifecyclejournal.New(filepath.Join(dir, "agent-lifecycle.json"), time.Now)
	if err != nil {
		n.logger.Printf("lifecycle journal: %v", err)
	}
	if n.external, err = loadExternalAdapterRegistry(); err != nil {
		n.logger.Printf("external adapter: configuration unavailable")
	}
	if n.uid, err = LoadMachineUID(dir); err != nil {
		n.logger.Printf("machine uid: %v", err) // the hubs then treat this computer as theirs alone
	}
	n.loadBlockedAgentDirs() // before the first hook or replay: the hub tells them again once connected (agentdirs.go)
	if runtime.GOOS == "darwin" {
		n.screenStart = n.startScreenHelper // Persona Screen, the live screen's video helper (#3954)
		n.folders = folderaccess.New(n.listSelectedFolder, folderaccess.Wait)
		n.discovery = folderaccess.NewDiscovery(home)
	}
	n.configureCodex(proto.CodexConfig{})
	n.loadUsageWindows(n.bootAt)
	n.hosts = host.NewRegistry(newHerdr(n.logger.Printf), newTmuxHost())
	if terminal, ok := n.hosts.Get(host.Herdr).(*herdrHost); ok {
		n.interactiveTTY = interactivetty.New(interactivetty.Dependencies{
			TerminalHost: terminal, Executable: n.bin, Logf: n.logf, OnStateChanged: n.interactiveTerminalChanged,
		})
	}
	n.resetSignals()
	n.state = n.sessionDomain().State()
	go sweepTerminalUploads(dir, time.Now()) // pasted files older than a week (upload_sweep.go)
	go files.SweepDownloadZips()             // and the zips of downloads that are over
	return n, nil
}

// ServeStdio runs the node protocol on stdin/stdout until the hub disconnects.
func (n *Node) ServeStdio(ctx context.Context) error {
	n.autoCompanions = true
	return n.Serve(ctx, os.Stdin, os.Stdout)
}

// Serve runs the node protocol for one hub connection on r / w until it ends. One Node serves one connection:
// `personad node --attach` makes a new one per connection (attach.go).
func (n *Node) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if n.keeper != nil {
		defer n.handOverAssistants() // last, once nothing of this connection runs (assistant_keep.go)
	}
	if err := n.writeClaudeConfig(); err != nil {
		n.logger.Printf("write claude config: %v", err)
	}
	n.peer = rpc.New("n", w)
	n.androidMCP = androidmcp.New(androidmcp.Dependencies{Home: n.home})
	var builtins []mcpbroker.Option
	if androidmcp.Supported() {
		builtins = append(builtins, mcpbroker.WithBuiltin(androidmcp.Source, androidmcp.IdleTimeout, n.androidMCP.Start))
	}
	n.mcpBroker = mcpbroker.New(mcprun.Runner{MemoryOnly: true}, builtins...)
	n.peer.ReadLimit = nodeproto.RPCReadLimit
	if n.updater != nil {
		n.peer.OnResultWritten = machine.UpdateResponseWritten(n.updater.ResponseWritten)
	}
	// A manager that knows lanes asks for them after node.info (AGENTS/protocol/protocol.md "Lanes"): pongs and answers
	// then pass file chunks and updates on the way.
	n.peer.EnableLanes(nodeproto.ControlLane, nodeproto.BulkLane)
	if n.resumeWindow > 0 { // a resident node's: the connection outlives a transport that ends (attach_resume.go)
		n.peer.EnableResume(n.resumeWindow)
		n.peer.OnLost = func(err error) {
			n.logger.Printf("connection lost (%v): kept %s for the manager to resume", err, n.resumeWindow)
		}
	}
	if n.onPeer != nil {
		n.onPeer(n.peer)
	}
	if n.external != nil {
		peer := n.peer
		n.external.SetOnChange(func() { _ = peer.Notify("launchers.changed", map[string]any{}) })
		defer n.external.Close()
	}
	n.peer.TrackReplies = n.reload != nil
	n.reload.peer(n.peer, func() {
		cancel()
		if closer, ok := r.(io.Closer); ok {
			_ = closer.Close()
		}
	}, n.mcpBroker.Drain)
	defer n.reload.peer(n.peer, nil, nil)
	// A tool call whose caller went away (the assistant's turn stopped, a hook killed) ends on the hub too: an
	// approval it was waiting on is withdrawn, not left to run the call when allowed later (#2597).
	n.peer.Cancels = map[string]bool{"mcp.call": true, "state.load": true}
	n.peer.OnRequest = n.handle
	n.streams = streams.New(n.peer.Notify)
	defer n.streams.CloseAll()
	defer n.stopUsageWindows()
	defer n.fileService().AbortUploads()
	defer n.ups.abortAll()
	defer n.closeLCU()
	defer n.cuaSessions.Close()
	defer n.closeFulls() // none of the web's full herdr clients outlives this hub connection (fullclient.go)
	n.peer.OnEvent = func(event string, params json.RawMessage) {
		if !n.onMCPWait(event, params) && !n.streams.Event(event, params) && !n.onFullEvent(event, params) {
			n.onTerminalEvent(event, params)
		}
	}
	n.fileService().StartWatch(ctx, func(c files.WatchChange) { _ = n.peer.Notify(files.MethodFSChanged, c) })
	defer n.fileService().CloseWatch()
	n.cdirs.report = func(dirs []string) { _ = n.peer.Notify("claude.dirs", map[string]any{"dirs": dirs}) }
	go n.watchClaudePlugin(ctx) // claudeplugin.go
	n.codices.report = func(cfg proto.CodexConfig) { _ = n.peer.Notify(proto.CodexInventoryEvent, cfg) }
	go n.runCodex(ctx)
	var adopted []*assistantProc
	if n.keeper != nil { // before the state loads: a conversation taken over has lost no background task
		adopted = n.keeper.adopt(n)
	}
	n.startState(ctx, adopted)
	// The runtimes before the hook socket: its MCP requests read n.runtimes, which attach sets (clicall.go mcpAssistantOf).
	if rh := n.runtimeHost; rh != nil { // a resident node's: runtimes stay connected across hub connections
		rh.attach(n)
		defer rh.detach(n)
	} else if rh, err := n.listenRuntimeSocket(ctx); err != nil { // runtimes (runtimes.go): beside the engine, whichever it is
		n.logger.Printf("runtime socket: %v", err)
	} else {
		defer func() {
			rh.setAgyRuntime(false)
			rh.detach(n)
		}()
	}
	hookCtx, stopHooks := context.WithCancel(ctx)
	defer stopHooks()
	if err := n.listenHookSocket(hookCtx); err != nil {
		n.logger.Printf("hook socket: %v", err)
	}
	go n.startPolling(ctx) // polling the hosts and their events (engine.go)
	go n.warmTranscripts(ctx)
	go n.warmLauncherModels(ctx)
	reaped := make(chan struct{})
	go func() { defer close(reaped); n.reapAssistants(ctx) }()
	if n.keeper == nil {
		// The end of this connection is the end of its conversations (stopAtConnectionEnd): returned only once they
		// have exited, since the process exits right after (`node --stdio`) and they would go on without it (#4259).
		defer func() {
			cancel()
			select {
			case <-reaped:
			case <-time.After(reaperStopWait()):
			}
		}()
	}
	go n.meterUsage(ctx, n.stateReady)
	go n.backfillUsage(ctx, n.stateReady) // the days before the hub's history, once (usage_backfill.go)
	go n.sampleMetrics(ctx)
	go n.portService().Watch(ctx)
	go n.closeFinishedLoop(ctx) // finished Agents' terminals after their grace period (finished_close.go)
	n.startTodoTokensReconciler(ctx)
	defer n.starts.close()
	defer n.switches().leave(n) // the records of a switch still running go to the next connection's Node
	// First once the connection ended: no hook comes in any more, and those it never sent are in the spool before the
	// next one replays it.
	defer func() {
		stopHooks()
		n.out.wait(5 * time.Second)
	}()
	err := n.peer.Serve(ctx, r)
	n.mcpBroker.Close()
	return err
}

// startState loads the session state for this connection and, on a resident node's, replays what its standby took
// (spool_replay.go): the replay waits for the state, and new hooks for the replay (serveSock). A first try that
// fails is tried again on this connection (reloadState).
func (n *Node) startState(ctx context.Context, adopted []*assistantProc) {
	n.stateReady, n.stateMissed = make(chan struct{}), make(chan struct{})
	// Before anything lists or takes a hook: nothing is written or cached on a guess about a session not loaded yet.
	n.state.BeginLoad()
	go func() {
		ok := n.loadState(ctx)
		if ok {
			close(n.stateReady)
			n.notifyAgyStateReady()
		} else {
			close(n.stateMissed)
		}
		n.resumeAssistants(adopted)
		n.finishAdoptedFailures()
		if !ok && n.reloadState(ctx) {
			n.ultracodeStateReloaded() // stored observations read in again; what was seen meanwhile of Persona's sessions written
			close(n.stateReady)
			n.notifyAgyStateReady()
		}
	}()
	if n.spool != nil {
		n.replayed = make(chan struct{})
		go func() {
			if n.replaySpool(ctx, n.spool) { // notifications the manager did not take: again on this connection
				n.retryNotifications(ctx, n.spool)
			}
		}()
	}
}

// stateLoadTimeout bounds one try of state.load.
const stateLoadTimeout = 20 * time.Second

// loadState pulls this machine's session state from the hub (Postgres) and uploads a legacy sessions.json once. It
// says whether the state came. Loaded or not, it ends the loading (sessions.State.loading): what is not there by then is not
// Persona's, until a later try on this connection brings it (reloadState).
func (n *Node) loadState(ctx context.Context) bool {
	defer n.ultracodeStateLoaded()
	n.state.SetPersistence(n.persistState)
	legacyPath := filepath.Join(n.dir, "sessions.json")
	if legacy := sessions.ReadLegacyState(legacyPath, n.logf); len(legacy) > 0 {
		allOk := true
		for id, v := range legacy {
			if n.peer == nil {
				allOk = false
				break
			}
			if err := n.peer.Notify("state.put", map[string]any{"session_id": id, "state": v}); err != nil {
				allOk = false
				n.logf("legacy migration: state.put for %s failed: %v", id, err)
			}
		}
		n.state.Merge(legacy)
		if allOk {
			_ = os.Rename(legacyPath, legacyPath+".migrated")
		} else {
			n.logf("legacy migration: kept %s for retry because not all entries could be notified", legacyPath)
		}
	}
	return n.fetchState(ctx)
}

// reloadState tries state.load again after a first try failed, after each wait of replayRetryAfter (the last one
// repeating), until the state comes or the connection ends: a manager whose database failed once must not leave the
// whole connection on an empty state (report-only events of Persona's own sessions taken for others) and the spool
// held until the next one. It says whether the state came.
func (n *Node) reloadState(ctx context.Context) bool {
	for i := 0; ; i++ {
		if !backoff.Sleep(ctx, retryWait(i)) {
			return false
		}
		if n.fetchState(ctx) {
			n.logger.Printf("load state from hub: loaded on try %d", i+2)
			return true
		}
	}
}

// persistState writes session id's record v through the hub (state.put). One a launcher switch writes after this
// connection ended (it runs on to its end) goes to the next connection's Node, which writes it (switch_share.go).
func (n *Node) persistState(id string, v sessions.Record) {
	if n.peer == nil {
		return
	}
	switched := n.switches().writes(id, v) // asked now: the switch may be over when the connection turns out to be
	n.tell(&n.out, "state.put", map[string]any{"session_id": id, "state": v}, func(error) {
		if switched {
			n.switches().keep(n, id, v)
		}
	})
}

// fetchState is one try of state.load: what it brings is merged under what this connection already has.
func (n *Node) fetchState(ctx context.Context) bool {
	if n.peer == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, stateLoadTimeout)
	defer cancel()
	var res struct {
		Sessions map[string]sessions.Record `json:"sessions"`
	}
	if err := n.peer.Call(ctx, "state.load", map[string]any{}, &res); err != nil {
		n.logger.Printf("load state from hub: %v", err)
		return false
	}
	n.state.Merge(res.Sessions)
	// What a launcher switch that outlived the last connection wrote since, over what the hub had (switch_share.go).
	n.switches().receive(n)
	panes := n.state.Panes()
	n.mu.Lock()
	for pane, id := range panes {
		if _, ok := n.panes[pane]; !ok {
			n.panes[pane] = id
		}
	}
	n.mu.Unlock()
	return true
}

// writeClaudeConfig writes the files the sessions Persona starts load (hooks, MCP, skills; generatedFiles).
func (n *Node) writeClaudeConfig() error { return writeGeneratedConfig(n.dir, n.bin) }

// hubSupportsPersonaContracts snapshots the hub capability for one process start.
// Until the authenticated hub's configuration arrives, keep the legacy MCP alias.
func (n *Node) hubSupportsPersonaContracts() bool { return n.hubPersonaContracts.Load() }

func (n *Node) handle(ctx context.Context, method string, params json.RawMessage) (result any, resultErr error) {
	if n.reload != nil {
		if devicewire.IsSessionStart(method) {
			if !n.managerConfigured() || n.excludedFromCut(ctx) {
				return nil, refusal("draining", i18n.T(i18n.From(ctx), "rpc-errors.draining"), nil)
			}
			done, allowed := n.reload.tools.BeginStart(n.managerConnection)
			if !allowed {
				return nil, refusal("draining", i18n.T(i18n.From(ctx), "rpc-errors.draining"), nil)
			}
			if !rpc.AfterReply(ctx, done) {
				defer done()
			}
		}
		if method == "assistant.send" && !ownerInputExact(params) {
			if err := n.reload.enterHeadless(); err != nil {
				return nil, err
			}
		}
		done, err := n.reload.enter()
		if err != nil {
			return nil, err // explicitly not started: the manager can retry on the replacement
		}
		if !rpc.AfterReply(ctx, done) {
			defer done()
		}
	}
	// Resolve delivery aliases before admission so a repeat waits through the
	// entire session mutation, including a handover to another runtime.
	switch method {
	case nodeproto.SourceSend:
		if !n.sourceSend.Load() {
			return nil, refusal("source_permissions_not_negotiated", "The connected manager did not negotiate source permissions", nil)
		}
		method = "session.send"
		ctx = withSourceDelivery(ctx, params)
	case nodeproto.OwnerInterrupt:
		method = "session.interrupt"
		ctx, _ = withOwnerDelivery(ctx)
	case nodeproto.OwnerCardAnswer:
		method = "codex.answer"
		ctx, _ = withOwnerDelivery(ctx)
	}
	if n.runtimeHost != nil {
		release, err := n.runtimeHost.mutations.Admit(ctx, method, params)
		if err != nil {
			return nil, rpc.NotSent(err)
		}
		if release != nil {
			defer release()
		}
	}
	switch method {
	case "assistant.segment.prepare", "assistant.send", "session.send":
		return n.handleSegmentDispatch(ctx, method, params)
	}
	return n.handleMethod(ctx, method, params)
}

func (n *Node) handleMethod(ctx context.Context, method string, params json.RawMessage) (result any, resultErr error) {
	if strings.HasPrefix(method, "assistant.segment.") {
		switch method {
		case "assistant.segment.check", "assistant.segment.prepare", "assistant.segment.receipt", "assistant.segment.input", "assistant.segment.retire", "assistant.segment.restore":
			return n.assistantSegment(ctx, method, params)
		}
	}
	if strings.HasPrefix(method, "node.update.") {
		return n.handleUpdate(ctx, method, params)
	}
	if method, resultErr = harness.SendMethod(method, params); resultErr != nil {
		return nil, resultErr
	}
	if id := lifecyclejournal.InteractionInput(method, params); id != "" && !ownerInputExact(params) && ownerDeliveryOf(ctx) == nil {
		blocked := false
		if method == "session.interrupt" {
			withdraw, allowed := n.interactionWaits.Interrupt(id)
			blocked = !allowed
			if withdraw != nil {
				defer func() {
					if resultErr == nil {
						withdraw()
					}
				}()
			}
		} else {
			blocked = n.interactionWaits.Pending(id)
		}
		if blocked {
			return nil, refusal(proto.CodeInteractionPending, i18n.T(i18n.From(ctx), "devices-held.interaction_wait"), nil)
		}
	}
	if method == "session.send" || method == proto.MethodSessionSteer || method == "codex.answer" {
		ctx = promptLanguageContext(ctx, params)
	}
	if r, err, ok := nodeMethods.answer(n, ctx, methodName(method), params); ok { // registered from its domain's file (node_methods.go)
		return r, err
	}
	switch method {
	case devicewire.MethodCloseTaskTerminal:
		var a devicewire.TaskTerminalCloseRequest
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		status := n.closeTaskTerminal(ctx, a.Terminal, func() bool {
			var out struct {
				Authorized bool `json:"authorized"`
			}
			return n.peer != nil && n.peer.Call(ctx, devicewire.MethodAuthorizeTaskTerminal, a, &out) == nil && out.Authorized
		})
		return map[string]string{"status": status}, nil
	}
	if strings.HasPrefix(method, "plugin.node.") { // plugins' programs on this computer (plugins.go)
		return n.handlePlugins(ctx, method, params)
	}
	if method == codexTakeoverPrepare || method == codexTakeoverCommit {
		return n.codexTakeoverCall(ctx, method, params)
	}
	var p struct {
		CancelQueued            bool          `json:"cancel_queued"`
		Path                    string        `json:"path"`
		SessionID               string        `json:"session_id"`
		CreationID              string        `json:"creation_id"`
		Incarnation             string        `json:"incarnation"`
		TaskTerminalToken       string        `json:"task_terminal_token"`
		Cwd                     string        `json:"cwd"`
		CreateDir               bool          `json:"create_dir"`
		Launcher                string        `json:"launcher"`
		RequireLauncher         bool          `json:"require_launcher"`
		AgentType               string        `json:"agent_type"`
		Model                   string        `json:"model"`
		AgentSendSettings       bool          `json:"agent_send_settings"`
		FirstInputDeferred      bool          `json:"first_input_deferred"`
		ModelFingerprint        string        `json:"model_fingerprint"`
		ConfigDir               string        `json:"config_dir"`
		Prompt                  string        `json:"prompt"`
		ResumeSessionID         string        `json:"resume_session_id"`
		ResumeAutomatic         bool          `json:"resume_automatic"`
		ResumeDelegated         bool          `json:"resume_delegated"`      // with resume_automatic: the main conversation's resume for the owner (stop_provenance.go)
		ResumeOutsideHealth     bool          `json:"resume_outside_health"` // session.start: an extension's resume the hub does not list (resumeOutsideHealth)
		Host                    string        `json:"host"`                  // session.start: the enabled host to open in ("" the default host, #2576)
		TaskID                  string        `json:"task_id"`
		WorkspaceID             string        `json:"workspace_id"`
		WorkspaceLabel          string        `json:"workspace_label"`
		ReopenWorktreeWorkspace bool          `json:"reopen_worktree_workspace"`
		NameHint                string        `json:"name_hint"` // session.start: what a start whose first message goes after it is named after (codexapp_new.go)
		Text                    string        `json:"text"`
		SkillOwner              string        `json:"skill_owner"` // manager-owned identity for explicit skill selections
		Images                  []proto.Image `json:"images"`
		PreKeys                 []string      `json:"pre_keys"`
		Keys                    []string      `json:"keys"`
		Lines                   int           `json:"lines"`
		BeforeSeq               int           `json:"before_seq"`
		AfterSeq                *int          `json:"after_seq"`
		Limit                   int           `json:"limit"`
		SinceSeq                int           `json:"since_seq"`
		Source                  string        `json:"source"`
		Format                  string        `json:"format"`
		Turns                   int           `json:"turns"`
		VisibleExchanges        bool          `json:"visible_exchanges"`
		LazyImages              bool          `json:"lazy_images"`
		UserInputs              bool          `json:"user_inputs"`
		StrictRead              bool          `json:"strict_read"`
		SourceRows              bool          `json:"source_rows"`
		FoldWork                bool          `json:"fold_work"`
		FoldRange               bool          `json:"fold_range"`
		FromSeq                 int           `json:"from_seq"`
		ThroughSeq              int           `json:"through_seq"`
		FromID                  string        `json:"from_id"`
		ThroughID               string        `json:"through_id"`
		Name                    string        `json:"name"`
		Pane                    string        `json:"pane"`      // panes.*: a pane the host lists
		InPane                  string        `json:"in_pane"`   // session.start: a failed start's kept tab to start in (startremedy.go)
		Direction               string        `json:"direction"` // panes.split: right or down
		TabID                   string        `json:"tab_id"`    // tabs.*, guarded session tab rename
		Label                   string        `json:"label"`     // tabs.rename
		Kind                    string        `json:"kind"`      // tabs.*, panes.git: the host kind ("" the engine's)
		Op                      string        `json:"op"`        // panes.git: fetch, pull or push
		TabName                 *string       `json:"tab_name"`
		ExpectedTabName         string        `json:"expected_tab_name"` // guarded session tab rename from automatic naming
		TZ                      string        `json:"tz"`                // the user's time zone
		DesktopProjectID        string        `json:"desktop_project_id"`
		// HTTP is a quota plugin's request to send to a launcher's gateway (launchers.http); nil asks for the gateway.
		HTTP           *quota.Request       `json:"http,omitempty"`
		Async          bool                 `json:"async"`
		Title          *string              `json:"title"`
		ContextPolicy  json.RawMessage      `json:"context_policy"`
		ContextBinding *proto.LaunchBinding `json:"context_binding"`
		PermissionMode string               `json:"permission_mode"`
		PlanThen       string               `json:"plan_then"` // session.start in plan mode: the mode after its plan (planthen.go)
		Effort         string               `json:"effort"`
		Speed          string               `json:"speed"`
		ServiceTier    string               `json:"service_tier"`
		Ultracode      *bool                `json:"ultracode"`
		Goal           string               `json:"goal"` // session.start: a /goal typed after the first message is in (startgoal.go)
		DismissLost    bool                 `json:"dismiss_lost"`
		TaskInput      bool                 `json:"task_input"`
		TaskExecution  bool                 `json:"task_execution"`
		ResumeOnly     bool                 `json:"resume_only"`
		OnlyRunning    bool                 `json:"only_running"` // assistant.compact: refuse not_running rather than start the process
		IsMain         bool                 `json:"is_main"`

		IdleCompaction assistantwire.IdleCompaction `json:"idle_compaction"`

		MainCompact    int                  `json:"main_compact_window"` // assistant.send, session.send: with is_main (model_config.go)
		FollowsSetting bool                 `json:"follows_setting"`
		Interject      bool                 `json:"interject_background"`
		Public         bool                 `json:"public"` // a public mention turn skips owner notices and recovery
		MessageSource  *proto.MessageSource `json:"message_source"`
		MidTurn        bool                 `json:"supervision_mid_turn"` // assistant.send: a supervision message may go into a running turn (supervisioninput)
		ClientMsgID    string               `json:"client_msg_id"`
		OnceID         string               `json:"once_id"`
		AtItemID       string               `json:"at_item_id"`     // session.fork: the reply to branch off at
		Refresh        bool                 `json:"refresh"`        // launchers.models/list: ask again, not the kept list
		CacheOnly      bool                 `json:"cache_only"`     // launchers.list: read the last completed shell discovery without waiting
		Purpose        string               `json:"purpose"`        // launchers.models/check: assistant runs outside the Agent engine
		AssistantTurn  bool                 `json:"assistant_turn"` // launchers.check: shaped as an assistant turn (launchercheck_assistant.go)
		Conversation   string               `json:"conversation"`   // launchers.check with assistant_turn: the conversation whose profile it runs in
		Configured     bool                 `json:"configured"`     // launchers.models, .check, .probe, .http, .model.check: hub.json names this launcher
		Guest          *guestParams         `json:"guest"`          // assistant.send: a new guest conversation (assistant_guest.go)
		ModelSource    modelhttp.Source     `json:"model_source"`
		Origin         string               `json:"origin"`         // assistant.send: the manager-recorded source of this conversation
		OriginKnown    bool                 `json:"origin_known"`   // explicit manager decision; false from an older manager
		NewSessionID   string               `json:"new_session_id"` // assistant.send: start the new conversation under this id
		Raw            json.RawMessage      `json:"-"`

		CatalogRevisionOnly bool `json:"catalog_revision_only"`

		Runtime  string                   `json:"runtime"` // external admission only; never selects a native runtime
		External *proto.ExternalExecution `json:"external"`

		ManagedRole *assistantwire.ManagedRoleStart `json:"managed_role"`
	}
	// Ordinary conversations ignore legacy runtime selections and always use the CLI. External selections keep the
	// raw value only to refuse unsupported requests before normalization or process start.
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
	}
	if devicewire.IsSessionStart(method) && p.ResumeOutsideHealth && p.ResumeSessionID != "" && !n.resumeOutsideHealth(ctx, p.ResumeSessionID) {
		if p.ContextBinding != nil {
			return nil, contextpolicy.Refuse(contextpolicy.RequiresRebind)
		}
		if err := n.checkStartHost(p.Host); err != nil {
			return nil, err
		}
		return nil, resumeUnknown()
	}
	sessionSend := method == "session.send" || method == proto.MethodSessionSendUnseen || method == proto.MethodSessionSteer
	if (method == "assistant.send" || sessionSend) && strings.HasPrefix(p.ClientMsgID, "model-retry:") {
		return nil, rpc.NotSent(errAssistantRecoveryCancelled)
	}
	hasSelectedSkills := false
	if sessionSend && !n.isAssistantSession(p.SessionID) {
		refs, err := assistantskills.References(p.Text)
		if err != nil {
			return nil, skillSelectionError(err)
		}
		hasSelectedSkills = len(refs) > 0
		ctx = withSkillOwner(ctx, p.SkillOwner)
	}
	if sessionSend && method != proto.MethodSessionSteer {
		// An @-quoted session's address (#13831), before any path below takes the message and records its echo: a Codex
		// waiting for its first message, a runtime's session (Paseo's too), a stopped omp, an agy or Cursor pane, and
		// session.send below. Those that read the text from params read it there.
		if noted := n.withSessionMentions(ctx, p.SessionID, p.Text); noted != p.Text {
			p.Text, params = noted, withParam(params, "text", noted)
		}
		if finish, err := n.claimFirstAgentInput(ctx, p.SessionID, p.Text, len(p.Images)); err != nil {
			return nil, rpc.NotSent(err)
		} else if finish != nil {
			defer func() { finish(resultErr == nil) }()
			if text := n.agentStartRules(p.Text); text != p.Text {
				p.Text, params = text, withParam(params, "text", text)
			}
		}
	}
	if n.codexBlocked(p.SessionID) && (strings.HasPrefix(method, "session.") || strings.HasPrefix(method, "terminal.") || method == "assistant.send" || method == assistantwire.DeviceAssistantAnswerAgain || method == "assistant.permissions.reset") {
		return nil, refusal("identity_conflict", "会话 ID 与另一来源重复，不能判断操作目标；未读取或发送", nil)
	}
	if n.codexBlocked(p.ResumeSessionID) && devicewire.IsSessionStart(method) {
		return nil, refusal("identity_conflict", "会话 ID 与另一来源重复，不能恢复", nil)
	}
	if method == "session.interrupt" && p.CancelQueued {
		defer harness.AddWithdrawn(&result, n.deferredInputs.Withdraw(p.SessionID))
	}

	if sessionSend && p.AgentSendSettings && method != proto.MethodSessionSteer {
		if p.Model != "" && !proto.ValidModelID(p.Model) || p.Model == "" && p.Effort == "" {
			return nil, refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.modes_unsupported"), nil)
		}
		if n.isAssistantSession(p.SessionID) || n.runtimeAssistant(p.SessionID) || strings.Contains(p.SessionID, subagentSep) {
			return nil, refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.modes_unsupported"), nil)
		}
	}
	if method == "session.skills" {
		return n.sessionSkillCatalog(ctx, p.SkillOwner, p.SessionID)
	}
	if devicewire.IsSessionStart(method) && n.externalCodex(p.ResumeSessionID) && !n.codexResumable(withStartHost(ctx, p.Host), p.ResumeSessionID) { // codex_resume.go
		return nil, refusal("codex_read_only", "外部 Codex 会话只能接入原 app-server，不能用启动器恢复", nil)
	}
	// session.modes with a launcher (launcher_switch.go): a switch to another launcher is checked and kept here, before
	// a runtime or a Codex app-server could take the call and change the model where the session runs; the session's
	// own launcher only drops a switch that waits, and the rest of the request goes on as without one. from: the
	// launcher the client saw the session on.
	if method == "session.modes" && strings.TrimSpace(p.Launcher) != "" {
		var pick struct {
			From string `json:"from"`
		}
		_ = json.Unmarshal(params, &pick)
		if handled, err := n.runtimeLauncherModes(ctx, p.SessionID, p.Launcher, pick.From, p.Model, p.PermissionMode, p.Effort); handled {
			return ok(err)
		}
		if handled, err := n.launcherModes(ctx, p.SessionID, p.Launcher, pick.From, p.Model, p.PermissionMode, p.Effort); handled {
			return ok(err)
		}
	}
	// A session a connected runtime lists is the runtime's, also when its thread is in this machine's own Codex inventory
	// (a Codex CLI process the runtime hosts): its calls go on to the runtime below.
	if h, _, _ := n.runtimes.belongs(p.SessionID); h == nil && n.externalCodex(p.SessionID) {
		switch method {
		case "session.keys", "session.screen", "session.screen.before", "terminal.watch", "session.close", "session.queue.edit", "session.queue.send_now", "session.rename", "assistant.send":
			return nil, refusal("codex_read_only", "这个会话没有终端或启动器控制能力，请在原 app-server 中操作", nil)
		case "session.modes":
			// Model and effort, on the app-server running it (codex_effort.go), or in the Codex App window that has it
			// (codex_desktop_effort.go); permission modes remain on the computer.
			if c, t, driven := n.codexEffortThread(p.SessionID); driven {
				if p.PermissionMode != "" {
					return nil, fmt.Errorf("Codex 的会话在手机上只能改思考强度和模型，权限模式要在电脑上改")
				}
				return ok(n.setCodexSettings(ctx, p.SessionID, c, t, p.Model, p.Effort))
			}
			if src, found := n.codexSource(p.SessionID); found && codexDesktopChat(src) {
				return ok(n.codexDesktopModes(ctx, p.SessionID, src, p.Model, p.PermissionMode, p.Effort))
			}
			return nil, refusal("codex_read_only", "这个会话没有终端或启动器控制能力，请在原 app-server 中操作", nil)
		case "session.interrupt":
			return ok(n.interruptCodex(ctx, p.SessionID))
		}
	}
	// Before the runtimes: a session another tool owns is refused, not handed on. Neither closes the agent's pane
	// (retire.go, #4754): session.retire is what a hub before #4754 asks, answered as it expects ("closed").
	if method == "session.retire" {
		var a struct {
			CloseTerminal bool            `json:"close_terminal"` // the user's "Archive and close", or close-on-end (#10355)
			AfterExit     bool            `json:"after_exit"`     // also the shell an Agent that quit left (#10355)
			StopCause     proto.StopCause `json:"stop_cause"`
		}
		_ = json.Unmarshal(params, &a)
		done, err := n.retire(ctx, p.SessionID, a.CloseTerminal, a.AfterExit, a.StopCause)
		return map[string]any{"closed": done}, err
	}
	if method == "session.stop" {
		var a struct {
			Retire    bool            `json:"retire"`
			StopCause proto.StopCause `json:"stop_cause"`
		}
		_ = json.Unmarshal(params, &a)
		cause := proto.StopUser
		if a.Retire && a.StopCause.AllowsSupervisorResume() {
			cause = a.StopCause
		}
		stopped, err := n.stopWithCause(ctx, p.SessionID, a.Retire, cause)
		return map[string]any{"stopped": stopped}, err
	}
	if method == "session.restore_model" { // model_restore.go (#2528): closes an idle headless process, sends nothing
		return n.restoreModel(ctx, p.SessionID)
	}
	if method == "session.speed" {
		if h, _, _ := n.runtimes.belongs(p.SessionID); h != nil && h.builtin != "" {
			return runtimePeerCall(ctx, h, method, map[string]any{"session_id": p.SessionID, "service_tier": p.ServiceTier})
		}
		return ok(n.setCodexSpeed(ctx, p.SessionID, p.ServiceTier))
	}
	if method == "session.ultracode" {
		return ok(n.setUltracode(ctx, p.SessionID, p.Ultracode, p.DismissLost))
	}
	if method == "session.send" || method == proto.MethodSessionSteer {
		if prior := n.sends.runtimeAttempt(p.SessionID, cmp.Or(p.ClientMsgID, p.OnceID)); prior != nil {
			return prior.result.runtimeReply(prior.err)
		}
	}
	// The assistant handles its own controls. Other runtime sessions keep their owning runtime, including historical rows.
	if assistantCall[method] && n.runtimeAssistant(p.SessionID) {
		// falls through to the assistant's branches below
	} else if h, err := n.runtimeFor(ctx, method, p.SessionID); err != nil {
		return nil, err
	} else if h != nil {
		if hasSelectedSkills && (!h.supportsCatalog() || n.pendingSwitch(p.SessionID) != nil) {
			return nil, skillSelectionError(assistantskills.ErrReference)
		}
		if method == "session.send" && h.id() == agyRuntimeID && !h.builtinAgy && n.agyPresence(p.SessionID) != 0 {
			return nil, refusal(openElsewhere, i18n.T(i18n.From(ctx), "rpc-errors.agy_external_terminal"), map[string]any{"where": "agy_cli"})
		}
		if res, err, handled := n.runtimeHandle(ctx, h, method, params); handled {
			return res, err
		}
	} else if r, ok := n.terminalOnly(p.SessionID); ok { // an agent Persona has no reader for (otheragent.go)
		if hasSelectedSkills {
			return nil, skillSelectionError(assistantskills.ErrReference)
		}
		if res, err, handled := n.terminalOnlyCalls(ctx, method, p.SessionID, r); handled {
			return res, err
		}
	}
	// A Persona-managed provider whose secrets this computer has not fetched yet: fetched before anything runs it
	// (managed.go; the manager refuses one out of this computer's scope).
	if name := managedUser(method, p.Launcher, p.Name); name != "" {
		if err := n.ensureManaged(ctx, name); err != nil {
			return nil, err
		}
	}
	switch method {
	case "session.attach":
		return ok(n.attachCodex(ctx, p.SessionID))
	case "ping": // the hub checking a tailcat connection is alive (its userspace TCP has no keepalive)
		return map[string]any{}, nil
	case "node.info":
		n.managerInfoOnce.Do(func() {
			var p nodeproto.NodeInfoQuery
			if json.Unmarshal(params, &p) == nil {
				n.sourceSend.Store(slices.Contains(p.ManagerFeatures, nodeproto.SourcePermissions))
				n.streamText.Store(slices.Contains(p.ManagerFeatures, proto.FeatureSessionStream))
				n.turnReceipts.Store(slices.Contains(p.ManagerFeatures, nodeproto.TurnReceipts))
				n.managerHooks.Store(slices.Contains(p.ManagerFeatures, hookwire.NodeRelayV1))
				n.usageFileWindows.Store(slices.Contains(p.ManagerFeatures, nodeproto.UsageFileWindows))
				n.managerMCPHooks.Store(slices.Contains(p.ManagerFeatures, hookwire.ManagerMCPHooksV1))
			}
		})
		return n.info(ctx), nil
	case "herdr.server.start": // the "Start" button beside "herdr is not running" (herdrstart.go)
		return n.startHerdrServer(ctx)
	case "herdr.server.status": // whether it answers now: the hub asks when an app reads the row (herdrstart.go)
		running, known := n.herdrRunning(ctx)
		installing, installErr := n.herdrInstalling() // herdrinstall.go
		return map[string]any{"running": running, "known": known, "installing": installing, "install_error": installErr}, nil
	case "connector.list", "connector.chats", "connector.older": // this Mac's own data (connectors.go)
		return localConnector(ctx, method, params)
	case "credential.gh_token": // the GitHub connector's token from this machine's gh login (credential.go)
		var c struct {
			Host string `json:"host"`
		}
		_ = json.Unmarshal(params, &c)
		return ghToken(ctx, c.Host)
	case "node.configure":
		var c struct {
			ManagerWindow   *update.ManagerWindow `json:"manager_window"`
			ManagerExcluded bool                  `json:"manager_excluded"`
			// HubFeatures comes from the authenticated hub through devices.connected. Partial
			// configuration updates omit it; a full handover without it means an older hub.
			HubFeatures *[]string `json:"hub_features"`
			ClaudeDirs  []string  `json:"claude_dirs"`
			// ClaudeDirsBlocked: patterns of config directories kept out (claudedirs.go); nil leaves them as they are.
			ClaudeDirsBlocked *[]string `json:"claude_dirs_blocked"`
			// CodexHomesBlocked: patterns of Codex homes kept out (setBlockedCodexHomes); nil leaves them as they are.
			CodexHomesBlocked *[]string `json:"codex_homes_blocked"`
			// AgentDirsBlocked: patterns of working folders whose sessions are kept out (agentdirs.go, #10053); nil
			// leaves them as they are.
			AgentDirsBlocked *[]string          `json:"agent_dirs_blocked"`
			Codex            *proto.CodexConfig `json:"codex"`
			MachineID        string             `json:"machine_id"`
			// Keep: sessions always listed, however old or crowded out (the assistant's main conversation).
			Keep *[]string `json:"keep_sessions"`
			// ClaudeStartDir: the CLAUDE_CONFIG_DIR plain `claude` starts with (hub.json machines[].claude_start_dir);
			// nil (an older hub) leaves it as it is, "" clears it.
			ClaudeStartDir *string `json:"claude_start_dir"`
			// HerdrAutostart: start herdr's server when it is not running (hub.json machines[].herdr_autostart,
			// herdrstart.go); nil (an older hub) leaves it on.
			HerdrAutostart *bool `json:"herdr_autostart"`
			// HerdrAutoinstall: the node's own starts install herdr when there is none (hub.json
			// machines[].herdr_autoinstall, herdrinstall.go); nil (an older hub) leaves it as it is (off).
			HerdrAutoinstall *bool `json:"herdr_autoinstall"`
			// ClaudeGlobalHooks: report-only hooks in the default claude config directory's settings.json
			// (hub.json machines[].claude_global_hooks, globalhooks.go); nil (an older hub) leaves them as they are.
			ClaudeGlobalHooks *bool `json:"claude_global_hooks"`
			// UsageWindows: read the agents' subscription rate-limit windows (hub.json machines[].usage_windows,
			// usagewindows.go, #2432); nil (an older hub) leaves it as it is.
			UsageWindows *bool `json:"usage_windows"`
			// AgentFilters: the extensions' filters of sessions left out (agentfilters.go); nil (an older hub, a call
			// that says nothing of them) leaves them as they are.
			AgentFilters *[]proto.AgentFilter `json:"agent_filters"`
			// ExtraPath: directories at the front of the node's PATH (hub.json machines[].extra_path, toolpath.go);
			// nil (an older hub, a call that says nothing of it) leaves PATH as it is, [] takes them out.
			ExtraPath *[]string `json:"extra_path"`
		}
		if err := json.Unmarshal(params, &c); err != nil {
			return nil, err
		}
		if c.ManagerWindow != nil && n.reload != nil {
			host := n.managerHost()
			host.Machine = c.MachineID
			if n.reload.tools.Relay(host, *c.ManagerWindow) == nil {
				return nil, refusal("draining", i18n.T(i18n.From(ctx), "rpc-errors.draining"), nil)
			}
		}
		if c.ExtraPath != nil { // before herdr_autostart: a herdr server the node starts next has them too
			n.setExtraPath(*c.ExtraPath)
		}
		if c.HubFeatures != nil || c.MachineID != "" {
			n.hubPersonaContracts.Store(c.HubFeatures != nil && slices.Contains(*c.HubFeatures, nodeproto.PersonaContracts))
			n.hubMCPWait.Store(c.HubFeatures != nil && slices.Contains(*c.HubFeatures, nodeproto.MCPWait))
		}
		if c.ClaudeDirs != nil || c.Keep == nil { // a call that only changes what is kept leaves the directories
			n.setKnownClaudeDirs(c.ClaudeDirs)
		}
		if c.ClaudeDirsBlocked != nil {
			n.setBlockedClaudeDirs(*c.ClaudeDirsBlocked)
		}
		if c.CodexHomesBlocked != nil { // before codex: the inventory handed with them is merged without their homes
			n.setBlockedCodexHomes(*c.CodexHomesBlocked)
		}
		if c.Codex != nil {
			n.configureCodex(*c.Codex)
			n.codexHanded()
		}
		if c.MachineID != "" {
			n.managerExcluded.Store(c.ManagerExcluded)
			n.mu.Lock()
			n.machineID = c.MachineID
			n.mu.Unlock()
			// A resident can take over after its predecessor acknowledged
			// the publisher. Restore the same hold on the fresh connection.
			if n.reload != nil && c.ManagerWindow == nil {
				n.reload.tools.Observe(n.managerHost())
			}
			transcript.LocalMachine.Store(c.MachineID)
		}
		if c.Keep != nil {
			n.setKept(*c.Keep)
		}
		if c.ClaudeStartDir != nil {
			d := strings.TrimSpace(*c.ClaudeStartDir)
			if n.sessionScope != nil {
				d = n.sessionScope.claude
			}
			n.claudeStartDir.Store(&d)
		}
		if c.HerdrAutostart != nil {
			n.setHerdrAutostart(*c.HerdrAutostart)
		}
		if c.HerdrAutoinstall != nil {
			n.setHerdrAutoinstall(*c.HerdrAutoinstall)
		}
		if c.ClaudeGlobalHooks != nil {
			n.applyGlobalHooks(*c.ClaudeGlobalHooks)
		}
		if c.UsageWindows != nil {
			n.setUsageWindows(*c.UsageWindows)
		}
		if c.AgentFilters != nil {
			n.setAgentFilters(*c.AgentFilters)
		}
		if c.AgentDirsBlocked != nil {
			n.setBlockedAgentDirs(*c.AgentDirsBlocked)
		}
		return map[string]any{"claude_dirs": n.claudeConfigDirs()}, nil
	case "usage.windows": // subscription rate-limit windows collected on this computer (usagewindows.go, #2432)
		n.refreshAgyUsage(ctx, "", agyUsagePollCooldown)
		return n.usageSnapshot(), nil
	case "launchers.list":
		if p.CatalogRevisionOnly {
			if !shellcmd.NameRe.MatchString(p.Name) {
				return nil, fmt.Errorf("invalid launcher %q", p.Name)
			}
			spec, _, revision := n.catalogSpec(p.Name, p.AgentType)
			return map[string]any{"catalog_revisions": map[string]string{p.Name: revision}, "allow_typed_model": spec.TypedModel()}, nil
		}
		if p.Source == proto.ExternalLauncherSource {
			return n.externalLauncherList(ctx, p.Refresh)
		}
		forced := p.Refresh
		cacheOnly := p.CacheOnly && !forced && p.Host == "" && p.Source == ""
		var ls []proto.Launcher
		var err error
		if cacheOnly {
			ls = n.cachedLaunchers()
		} else {
			ls, err = n.launchers(ctx, forced)
		}
		bl := n.runtimes.launchers()
		if len(bl) > 0 {
			// Keep native headless launchers when a companion only handles Agent sessions.
			// Ordinary pickers keep independently usable overlays when shell discovery fails. Forced recovery reads
			// retain the error: a partial catalog is not fresh evidence that an alias disappeared.
			ls = n.runtimes.withShell(bl, ls)
			if !forced {
				err = nil
			}
		}
		if !cacheOnly { // Desktop executable discovery can run through the login shell.
			if withApp, added := n.withCodexAppLauncher(ls); added { // the Codex App (codexapp_new.go)
				ls = withApp
				if !forced {
					err = nil
				}
			}
		}
		for i := range ls {
			if n.structuredLauncher(ls[i].Name, ls[i].Agent) != "" {
				ls[i].RunHere, ls[i].PromptOptional = false, true
			}
		}
		shell, rcFile := launcherShell()
		revisions := make(map[string]string, len(ls))
		for _, launcher := range ls {
			_, _, revisions[launcher.Name] = n.catalogSpec(launcher.Name, launcher.Agent)
		}
		out := map[string]any{"launchers": typedLaunchers(ls, n.launcherPersonaMCP), "shell": shell, "rc_file": rcFile, "catalog_revisions": revisions}
		if p.Host != "" {
			out["host"] = p.Host // answered for that host: a terminal's (or an engine away), whose launchers these are
		}
		return out, err
	case "launchers.managed", "launchers.catalog": // the providers added in Persona (managed.go): all with their secrets, or this computer's scope
		var c struct {
			Launchers []proto.ManagedLauncher `json:"launchers"`
		}
		if err := json.Unmarshal(params, &c); err != nil {
			return nil, err
		}
		if method == "launchers.catalog" {
			n.setCatalog(c.Launchers)
		} else {
			n.setManaged(c.Launchers)
		}
		return map[string]any{"ok": true}, nil
	case "launchers.own_service": // whether a harness has a usable service of its own here (ownservice.go)
		var a struct {
			Agent string `json:"agent"`
		}
		_ = json.Unmarshal(params, &a)
		return n.ownService(ctx, a.Agent), nil
	case "launchers.model.check":
		if err := n.runnableLauncher(ctx, p.Name, p.Configured); err != nil {
			return nil, err
		}
		agent, err := n.launcherModelCheck(withLauncherPurpose(withStartHost(ctx, p.Host), p.Purpose), p.Name, p.Model)
		return map[string]any{"agent": agent}, err
	case "launchers.zshrc": // the hub importing this machine's claude aliases as providers (zshrc.go)
		return n.zshrcLaunchers()
	case "launchers.show":
		def, err := n.launcherDefinition(ctx, p.Name)
		return map[string]any{"definition": def}, err
	case "launchers.check":
		return n.launcherCheckWith(ctx, p.Name, launcherCheckOpts{model: p.Model, assistantTurn: p.AssistantTurn, effort: p.Effort,
			conversation: p.Conversation, configDir: p.ConfigDir, configured: p.Configured, agentType: p.AgentType})
	case "claude.auth_status": // whether Claude Code is signed in as the launcher runs it, no model request (claudeauth.go)
		return n.claudeAuthStatus(ctx, p.Name)
	case "launchers.probe":
		if err := n.runnableLauncher(ctx, p.Name, p.Configured); err != nil {
			return nil, err
		}
		return map[string]any{"detail": n.launcherProbeCached(ctx, p.Name)}, nil
	case "launchers.models":
		ctx, cancel := context.WithTimeout(ctx, modelcatalog.NodeReadTimeout)
		defer cancel()
		if proto.IsExternalLauncher(p.Name) {
			return n.externalLauncherModels(ctx, p.Name, p.Refresh)
		}
		if !p.Configured && p.AgentType == "" && !n.knownLauncher(ctx, p.Name) { // either: the hub vouches, from hub.json
			return nil, fmt.Errorf("unknown launcher %q", p.Name)
		}
		return n.launcherModelChannel(withLauncherPurpose(withStartHost(ctx, p.Host), p.Purpose), p.Name, p.AgentType, p.Refresh)
	case "launchers.http":
		if err := n.runnableLauncher(ctx, p.Name, p.Configured); err != nil {
			return nil, err
		}
		return n.launcherHTTP(ctx, p.Name, p.HTTP)
	case "dirs.list":
		return n.dirs(ctx, p.Path)
	case "workspaces.list":
		return n.listWorkspaces(ctx)
	case "workspace.resolve":
		var a struct {
			Terminal bool `json:"terminal"` // cwd as a terminal here opens it (workspaces.go)
		}
		_ = json.Unmarshal(params, &a)
		if err := n.folderReadable(ctx, p.Path); err != nil {
			return nil, err
		}
		return n.resolveWorkspace(p.Path, a.Terminal)
	case "sessions.list":
		var handoff struct {
			UpdateHandoff *bool `json:"update_handoff"`
		}
		_ = json.Unmarshal(params, &handoff)
		if handoff.UpdateHandoff != nil {
			n.reload.SetHeadlessPaused(*handoff.UpdateHandoff)
		}
		n.sessionDomain().AnsweringList(ctx) // the manager may take this list as its own: the next push goes whatever it is
		list := n.sessionList(ctx, true)
		return map[string]any{"sessions": list, "update_busy": reload.HostWork(AssistantsBusy() || n.runtimeHost.CompanionsBusy() || n.switches().underway(), n.starts.listed(nil))}, nil
	case "session.start":
		if err := contextpolicy.VerifyRequest(p.ContextPolicy, p.ContextBinding); err != nil {
			return nil, err
		}
		if err := n.checkContextBinding(ctx, p.Launcher, p.AgentType, p.Model, p.Effort, p.ContextBinding); err != nil {
			return nil, err
		}
		if err := n.guardAgentDirectory(ctx, p.Cwd); err != nil {
			return nil, err
		}
		speed, err := n.prepareSessionStartSpeed(p.Speed, p.Launcher, p.ResumeSessionID)
		if err != nil {
			return nil, err
		}
		p.Speed = speed
		rawPrompt := p.Prompt
		if p.ResumeSessionID == "" {
			if p.FirstInputDeferred || strings.TrimSpace(p.Prompt) == "" && len(p.Images) == 0 {
				defer func() {
					out, _ := result.(map[string]any)
					if session, _ := out["session"].(*proto.Session); resultErr == nil && session != nil {
						n.awaitAgentInput(session)
						n.placeAnswer(session) // now a start of Persona's: in its folder's space, as the list has it
					}
				}()
			} else {
				p.Prompt = n.agentStartRules(p.Prompt)
			}
		}
		echoImages := 0
		var runtimeImages []proto.Image
		if len(p.Images) > 0 {
			echoImages = len(p.Images)
			runtime, _ := n.startRuntime(p.Launcher)
			desktopCodex := isCodexAppLauncher(p.Launcher)
			if p.ResumeSessionID == "" && desktopCodex || runtime != nil && runtime.id() == agyAgent {
				runtimeImages = p.Images
			} else {
				paths, err := n.saveImages(p.Images)
				if err != nil {
					return nil, err
				}
				p.Prompt = withAttachedImages(p.Prompt, paths)
			}
		}
		ctx, taskSpace := withTaskSpace(ctx, p.TaskID, p.WorkspaceID, p.WorkspaceLabel)
		if p.ReopenWorktreeWorkspace && taskSpace == nil {
			ctx = context.WithValue(ctx, reopenWorktreeWorkspaceKey{}, true)
		}
		// Optional tool waits correlate the first input through the existing echo ledger.
		// Capture the resume boundary before launching, so an identical historical input cannot match.
		var echoOpts sendOpts
		_ = json.Unmarshal(params, &echoOpts)
		if echoOpts.ClientMsgID != "" {
			sentAt := time.Now()
			after := echoAfter{in: echoInTranscript}
			if p.ResumeSessionID != "" {
				after = n.echoBase(p.ResumeSessionID)
			}
			defer func() {
				out, _ := result.(map[string]any)
				session, _ := out["session"].(*proto.Session)
				if resultErr == nil && session != nil {
					r := echoRecord{SessionID: session.SessionID, ClientMsgID: echoOpts.ClientMsgID,
						Text: rawPrompt, Source: p.MessageSource, Images: echoImages, SentAt: sentAt, AfterSeq: after.seq, In: after.in}
					if n.echoes.expect(r) {
						n.notifyEcho(r)
					}
				}
			}()
		}
		if p.ResumeSessionID != "" {
			unlock := n.recovery.lock(p.ResumeSessionID)
			defer unlock()
			defer n.resumeTurn(ctx, p.ResumeSessionID)()
		}
		delegated := p.ResumeAutomatic && p.ResumeDelegated
		if p.ResumeAutomatic {
			if err := n.supervisorResumeAllowed(p.ResumeSessionID, p.PermissionMode, p.Launcher, delegated); err != nil {
				return nil, err
			}
		}
		if p.AgentSendSettings && (p.ResumeSessionID == "" || p.Model != "" && !proto.ValidModelID(p.Model) || p.Model == "" && p.Effort == "") {
			return nil, refusal(proto.CodeModesUnsupported, i18n.T(i18n.From(ctx), "rpc-errors.modes_unsupported"), nil)
		}
		if n.stopCause(p.ResumeSessionID).AllowsSupervisorResume() {
			// Consume the old stop before starting: a failed/interrupted resume is not another confirmed idle stop.
			if err := n.saveStopCause(ctx, p.ResumeSessionID, proto.StopUnknown); err != nil {
				return nil, err
			}
			if p.ResumeAutomatic {
				// The assistant's own resume that does not bring the Agent up leaves it stopped by that step, not by the
				// user: resume_failed, which the assistant may try again, never unknown (#11441).
				id := p.ResumeSessionID
				defer func() { n.noteResumeFailed(id, resultErr) }()
			}
		} else if delegated {
			// The main conversation's resume of an Agent that ended without an owner's Stop (exit, unknown) marks its
			// attempt as unknown now: another delegated resume waits out delegatedResumeSettle, so a start that may
			// still come up is never started twice (#8214). A failed one stays unknown, as the owner's own does.
			if err := n.saveStopCause(ctx, p.ResumeSessionID, proto.StopUnknown); err != nil {
				return nil, err
			}
		}
		if p.CreationID != "" && p.ResumeSessionID == "" && p.SessionID != "" {
			if _, exists := n.state.Get(p.SessionID); exists {
				return nil, errors.New("creation identifier requires a new session")
			}
			if n.transcriptPath(p.SessionID) != "" {
				return nil, errors.New("creation identifier cannot adopt existing history")
			}
		}
		if !wantsUltracode(p.Ultracode) {
			p.Ultracode = nil // off is what a new process is anyway: as if left out (no checks, no command)
		}
		if p.Ultracode != nil {
			kind := n.agentKindOf(p.Launcher, p.AgentType)
			if h, _ := n.startRuntime(p.Launcher); h != nil { // what runtimeStart below would start it in
				kind = "runtime"
			}
			if err := n.checkUltracodeStart(ctx, p.Ultracode, kind); err != nil {
				return nil, err
			}
		}
		// A goal is set after the first message is in, so a start without a first message cannot take one: a new
		// Claude Code or Codex in a terminal is the only start that does (startgoal.go, codex_start_goal.go).
		goal := cleanStartGoal(p.Goal)
		if goal != "" {
			kind := n.agentKindOf(p.Launcher, p.AgentType)
			if h, _ := n.startRuntime(p.Launcher); h != nil {
				kind = "runtime"
			}
			if isCodexAppLauncher(p.Launcher) {
				kind = "app"
			}
			if err := n.checkStartGoal(goal, kind, cmp.Or(p.Host, host.Herdr), p.ResumeSessionID, p.Prompt); err != nil {
				return nil, err
			}
		}
		tab := ""
		if p.TabName != nil {
			tab = *p.TabName
		}
		rp := runtimeStartParams{ContextBinding: p.ContextBinding, Async: p.Async, CreateDir: p.CreateDir && p.ResumeSessionID == "", Cwd: p.Cwd, Prompt: p.Prompt, Launcher: p.Launcher, Model: p.Model, PermissionMode: p.PermissionMode, ManagedRole: p.ManagedRole, TaskWorker: p.ModelSource.TaskWorker(),
			Effort: p.Effort, Speed: p.Speed, WorkspaceID: p.WorkspaceID, DesktopProjectID: p.DesktopProjectID, Resume: p.ResumeSessionID, AgentType: p.AgentType, ClientMsgID: p.ClientMsgID, Images: runtimeImages, RequireLauncher: p.RequireLauncher, FirstInputDeferred: p.FirstInputDeferred}
		if p.ResumeSessionID == "" && runtimeIDRe.MatchString(p.SessionID) {
			// The id the hub named for a new session goes to a runtime too (#8130), so a start whose answer never comes
			// back is found by it there as in a terminal (the start below).
			rp.SessionID = p.SessionID
		}
		if resumed, err, handled := n.runtimeResume(ctx, rp); handled {
			return n.creationResult(resumed, err, p.ResumeSessionID, p.CreationID, p.Incarnation, taskSpace)
		}
		if p.ResumeSessionID == "" {
			if s, err, ok := n.startInCodexApp(ctx, rp, p.NameHint); ok { // a new chat in the Codex App (codexapp_new.go)
				return n.creationResult(s, err, p.ResumeSessionID, p.CreationID, p.Incarnation, taskSpace)
			}
			// A runtime's launcher.
			if s, err, ok := n.runtimeStart(withStartHost(ctx, p.Host), rp); ok {
				return n.creationResult(s, err, p.ResumeSessionID, p.CreationID, p.Incarnation, taskSpace)
			}
		}
		if p.ContextBinding != nil {
			return nil, contextpolicy.Refuse(contextpolicy.Unsupported)
		}
		if err := n.checkStartHost(p.Host); err != nil {
			return nil, err
		}
		ctx = withStartHost(ctx, p.Host)
		// Only Claude Code has a session id before it starts; another agent picks its own (start_agent.go).
		asyncAgent := n.agentKindOf(p.Launcher, p.AgentType)
		if p.Async && p.ResumeSessionID == "" && (p.AgentType == "" || p.AgentType == "claude") &&
			asyncAgent != agyAgent {
			s, err := n.startAsyncIn(p.Host, p.SessionID, p.Cwd, p.Launcher, p.Prompt, p.WorkspaceID, p.PermissionMode, p.Effort, tab, modelExecution{Source: p.ModelSource, CreateDir: p.CreateDir, InPane: p.InPane, PlanThen: p.PlanThen, Model: p.Model, Effort: p.Effort, UseEffort: p.ModelFingerprint != "", Fingerprint: p.ModelFingerprint, Ultracode: p.Ultracode, Goal: goal, Speed: p.Speed, taskSpace: taskSpace})
			return n.creationResult(s, err, p.ResumeSessionID, p.CreationID, p.Incarnation, taskSpace)
		}
		r := resumed{cwd: p.Cwd, launcher: p.Launcher, mode: p.PermissionMode, effort: p.Effort, tab: tab,
			taskID: p.TaskID, workspaceID: p.WorkspaceID, workspaceLabel: p.WorkspaceLabel,
			execution: modelExecution{Source: p.ModelSource, CreateDir: p.CreateDir && p.ResumeSessionID == "", InPane: p.InPane, PlanThen: p.PlanThen, Model: p.Model, Effort: p.Effort, UseEffort: p.ModelFingerprint != "", Fingerprint: p.ModelFingerprint, Ultracode: p.Ultracode, Goal: goal, Speed: p.Speed, taskSpace: taskSpace}}
		r.execution.FirstInputDeferred = p.FirstInputDeferred
		if p.AgentSendSettings {
			r.execution.ResumeChoice = true
			r.execution.UseEffort = p.Effort != ""
		}
		if p.ResumeSessionID != "" {
			// A message carrying out a launcher switch quits the agent and starts it again in its terminal
			// (launcher_switch.go): the Resume waits for it, then finds the agent running, or resumes it as it is.
			r = n.fillResume(p.ResumeSessionID, r) // what it ran with, for what the start leaves out (retire.go)
			ctx, taskSpace = withTaskSpace(ctx, r.taskID, r.workspaceID, r.workspaceLabel)
			// The user's Resume (the only way a stopped agent runs again, #4754): in the shell it left when that is
			// still there (stopped.go).
			ctx = n.inKeptTerminal(ctx, p.ResumeSessionID, r.cwd)
		}
		// A hub that named the session id gets exactly that session (the async branch above already does): the hub
		// uses it to reconcile a start whose answer never comes back by exact id. Only Claude starts run under a
		// caller's id; the other agents pick their own inside n.start, which leaves an empty id to that path. An old
		// hub sends nothing, so the behavior there is unchanged.
		newID := ""
		if validID(p.SessionID) {
			newID = p.SessionID
		}
		mark := taskTerminalStart{token: p.TaskTerminalToken}
		if p.ResumeSessionID == "" && p.InPane == "" && validID(mark.token) {
			ctx = context.WithValue(ctx, taskTerminalStartKey{}, &mark)
		}
		s, err := n.start(ctx, r.cwd, r.launcher, p.Prompt, p.ResumeSessionID, r.workspaceID, r.mode, r.effort, r.tab, newID, p.AgentType, r.execution)
		if err == nil && s != nil && p.ResumeSessionID == "" && p.Title != nil && strings.TrimSpace(*p.Title) != "" {
			s.Title = cmp.Or(s.HerdrTabName(), strings.TrimSpace(*p.Title))
		}
		if err == nil && p.ResumeSessionID != "" {
			n.forkStarted(p.ResumeSessionID)
		}
		result, err := n.creationResult(s, err, p.ResumeSessionID, p.CreationID, p.Incarnation, taskSpace)
		if err == nil && s != nil && mark.pane != "" {
			if target := n.taskTerminalReceipt(ctx, s, mark); target != nil {
				result.(map[string]any)["task_terminal"] = target
			}
		}
		return result, err
	case "session.fork": // "Branch to new chat" (fork.go)
		id, err := n.fork(ctx, p.SessionID, p.AtItemID)
		return map[string]any{"session_id": id}, err
	case "assistant.content":
		execution := modelExecution{Source: p.ModelSource, Strict: p.TaskExecution, Runtime: p.Runtime, ConfigDir: p.ConfigDir,
			Origin: p.Origin, OriginKnown: p.OriginKnown, Public: p.Public}
		sctx := withSkillOwner(context.WithValue(ctx, taskInputKey{}, true), p.SkillOwner)
		return map[string]any{"valid": true}, n.validatePromptContent(sctx, p.SessionID, p.Cwd, p.Launcher, p.Text, execution)
	case "assistant.directory":
		directory, err := n.taskDirectory(p.Path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, &rpc.Error{Code: assistantwire.CodeTaskDirectoryMissing, Message: err.Error()}
		}
		return directory, err
	case "assistant.execution":
		return n.assistantExecution(ctx, p.SessionID), nil
	case assistantwire.DeviceAssistantAnswerAgain:
		return nil, refusal(assistantwire.CodeAnswerAgainChanged, "", nil)
	case "assistant.send":
		if err := contextpolicy.VerifyRequest(p.ContextPolicy, p.ContextBinding); err != nil {
			return nil, err
		}
		if err := n.checkContextBinding(withLauncherPurpose(ctx, "assistant"), p.Launcher, p.AgentType, p.Model, p.Effort, p.ContextBinding); err != nil {
			return nil, err
		}
		if p.ResumeOnly && !n.assistantResumable(p.SessionID) {
			return nil, fmt.Errorf("conversation %s is gone", p.SessionID)
		}
		sctx := withSkillOwner(ctx, p.SkillOwner)
		if p.TaskInput {
			sctx = context.WithValue(promptLanguageContext(sctx, params), taskInputKey{}, true)
		}
		if p.NewSessionID != "" {
			// A start under a given id (a meeting's room, its follow-up: made once, also across a restart). One the
			// node has already is that conversation: nothing is sent again.
			if p.SessionID != "" || !validID(p.NewSessionID) {
				return nil, errors.New("bad new_session_id")
			}
			if n.knowsConversation(p.NewSessionID) {
				return map[string]any{"session_id": p.NewSessionID, "existed": true}, nil
			}
			sctx = withNewID(sctx, p.NewSessionID)
		}
		if p.Guest != nil {
			if p.SessionID != "" {
				return nil, errors.New("only a new conversation can be started as a guest")
			}
			if err := checkGuestTools(p.Guest.Tools); err != nil {
				return nil, err
			}
			switch p.Guest.Kind {
			case "", guestMeeting:
			default:
				return nil, fmt.Errorf("unknown guest kind %q", p.Guest.Kind)
			}
			sctx = withGuestKind(sctx, p.Guest.Tools, p.Guest.Kind)
		}
		var opts sendOpts
		_ = json.Unmarshal(params, &opts)
		if p.ModelSource.Role != "" && !n.isAssistantSession(p.SessionID) {
			n.state.Update(p.SessionID, func(st *sessions.Record) bool {
				st.ModelSource = p.ModelSource.Safe()
				return true
			})
		}
		sctx = withClientMsgID(sctx, opts.ClientMsgID) // a runtime's message goes under it (assistant_runtime.go)
		sctx = supervisioninput.With(sctx, p.MessageSource, p.MidTurn)
		send := func() (string, error) {
			return n.assistantSend(sctx, p.SessionID, p.Cwd, p.Launcher, p.Text, p.Images, p.PermissionMode, p.Effort, modelExecution{ContextBinding: p.ContextBinding, Source: p.ModelSource, Strict: p.TaskExecution, PlanThen: p.PlanThen, Model: p.Model, Effort: p.Effort, ServiceTier: p.ServiceTier, Speed: p.Speed, UseEffort: p.ModelFingerprint != "", Fingerprint: p.ModelFingerprint, Runtime: n.externalRuntime(p.SessionID, p.Launcher, p.Runtime), External: p.External, IsMain: p.IsMain, idleReleaseMinutes: p.IdleCompaction.ReleaseMinutes, MainCompactWindow: p.MainCompact, FollowsSetting: p.FollowsSetting, ConfigDir: p.ConfigDir, Origin: p.Origin, OriginKnown: p.OriginKnown, OriginDecisionRequired: true, Public: p.Public, Interject: p.Interject})
		}
		if p.NewSessionID == "" && p.SessionID == "" && opts.ClientMsgID != "" {
			// A new conversation's first message with its client_msg_id (one a person's own app opened, the manager's
			// start.go humanStart): the conversation's id is known once it starts, so
			// its first line is expected from then on, as sent when it was typed (echo.go).
			at := time.Now()
			id, err := send()
			if err == nil && id != "" {
				n.expectFirstLine(id, opts.ClientMsgID, p.Text, len(p.Images), at)
			}
			return map[string]any{"session_id": id}, err
		}
		if p.NewSessionID == "" && p.SessionID != "" && p.OnceID != "" {
			// A message its sender may try again under the same once_id (the manager's relays between conversations,
			// relay_once.go): sent once. The sender waits a bounded time and asks again when no answer came in it; the
			// first send may have written the line already, and a second one made the conversation read it twice. The
			// id is no client_msg_id: a line that carries one reads as the owner's own message.
			var id string
			err := n.sends.once(p.OnceID, func() (err error) {
				id, err = send()
				return err
			})
			if err == nil && id == "" {
				id = p.SessionID // the same message asked again while it went: the conversation it went to
			}
			return map[string]any{"session_id": id}, err
		}
		if p.NewSessionID == "" || opts.ClientMsgID == "" {
			id, err := send()
			return map[string]any{"session_id": id}, err
		}
		// A start under a given id with its first message's client_msg_id (a meeting's room, its follow-up, Just me's
		// new main chat): sent once, and its transcript item carries the id, as a session.send's (echo.go).
		var id string
		err := n.sends.once(opts.ClientMsgID, func() error {
			return n.sendEchoed(p.NewSessionID, opts.ClientMsgID, p.Text, len(p.Images), echoAfter{}, func() (err error) {
				id, err = send()
				return err
			})
		})
		if err == nil && id == "" {
			id = p.NewSessionID // the same start asked again while it went: that conversation
		}
		return map[string]any{"session_id": id}, err
	case "assistant.guest_prepare": // a guest conversation's directory (assistant_guest.go)
		return n.assistantGuestPrepare(params)
	case "assistant.guest_delete": // a meeting's room, at its transcript's cut (assistant_guest.go)
		return n.assistantGuestDelete(params)
	case "session.modes":
		var options struct {
			QueueEffort bool `json:"queue_effort"`
		}
		_ = json.Unmarshal(params, &options)
		pending, err := n.setModelAndModes(ctx, p.SessionID, p.Model, p.PermissionMode, p.Effort, options.QueueEffort)
		if err != nil {
			return nil, err
		}
		answer := n.modesAnswer(p.SessionID, p.PermissionMode)
		if pick := n.pendingSwitch(p.SessionID); pick != nil && pick.Agent == "" {
			answer["pending_switch"] = pick
		}
		if pending {
			answer["pending_effort"] = p.Effort
		}
		return answer, nil
	case "assistant.compact": // the user compacting an assistant conversation, or the hub a meeting's room (assistant_compact.go)
		return ok(n.assistantCompact(ctx, p.SessionID, p.OnlyRunning))
	case "assistant.handoff": // what a new main conversation is told about the old one
		return n.assistantHandoff(ctx, p.SessionID)
	case "assistant.warm":
		return ok(nil) // legacy managers can safely request a warm without launching an agent

	case "assistant.memory":
		var a memoryOp
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return n.assistantMemory(a)
	case assistantwire.DeviceDriverCapabilities:
		return n.taskDriverCapabilities(params)
	case assistantwire.DeviceSessionPrepareTools:
		if n.peer != nil {
			if driver, _, _ := n.runtimes.belongs(p.SessionID); driver != nil {
				return sessiontools.Prepare(ctx, driver, n.peer, params, n.guestOf(p.SessionID) != nil, driver.toolPreparation(), &driver.catalogEpoch)
			}
			if agent, live := n.agent(p.SessionID); live && agent.PaneID != "" {
				return sessiontools.PrepareTerminal(ctx, n.peer, n.sessionFor(p.SessionID, agent), n.guestOf(p.SessionID) != nil)
			}
		}
		return nil, errors.New("session driver cannot confirm tool readiness")
	case proto.MethodSessionEchoStatus:
		return n.sessionEchoStatus(ctx, p.SessionID, p.ClientMsgID), nil
	case "session.send", proto.MethodSessionSendUnseen:
		var opts sendOpts
		_ = json.Unmarshal(params, &opts)
		if opts.ContextBindingFingerprint != "" {
			return nil, rpc.NotSent(contextpolicy.Refuse(contextpolicy.StaleBinding))
		}
		if p.AgentSendSettings {
			a, live := n.agent(p.SessionID)
			engine, _ := harnesspolicy.EngineOf(a.Agent)
			if _, _, driven := n.codexEffortThread(p.SessionID); driven || live && engine.AppServer.TurnModel && host.ParsePane(a.PaneID).Kind == host.Herdr {
				opts.modelPick = &agentSendModelPick{model: p.Model, effort: p.Effort}
			} else {
				if !live && n.stopCause(p.SessionID) != proto.StopUnknown {
					return nil, n.stoppedRefusal(p.SessionID)
				}
				// Terminal sends without a turn-level pick use their native mode handler.
				pick, err := json.Marshal(map[string]string{"session_id": p.SessionID, "model": p.Model, "effort": p.Effort})
				if err != nil {
					return nil, err
				}
				if _, err := n.handleMethod(ctx, "session.modes", pick); err != nil {
					return nil, rpc.NotSent(err)
				}
			}
		}
		if opts.modelPick == nil && opts.ApplySwitch {
			opts.modelPick = n.terminalCodexPick(ctx, p.SessionID, p.Text, p.Images)
		}
		if p.ModelSource.Role != "" && !n.isAssistantSession(p.SessionID) {
			n.state.Update(p.SessionID, func(st *sessions.Record) bool {
				st.ModelSource = p.ModelSource.Safe()
				return true
			})
		}
		ctx, sendSpace := withTaskSpace(ctx, opts.TaskID, opts.WorkspaceID, opts.WorkspaceLabel)
		var retry *echoRecord
		var previous *sendRecord
		if method == proto.MethodSessionSendUnseen {
			check := n.checkEcho(ctx, p.SessionID, opts.ClientMsgID)
			switch check.state {
			case proto.EchoSeen:
				return ok(nil)
			case proto.EchoKnownUnseen:
				retry, previous = &check.record, check.previous
			default:
				return nil, echoUnconfirmed()
			}
		}
		ctx = context.WithValue(ctx, sendTraceKey{}, opts.ClientMsgID)
		ctx = supervisioninput.With(ctx, p.MessageSource, false)
		ctx, waits := withComputerWait(ctx)    // claudebg.go: an outside Claude took it behind a dialog
		ctx, compacted := withCompactNote(ctx) // compact_before_send.go: compacted first, or held for it (#11137)
		var owner *ownerDelivery
		if opts.OwnerInput && ownerInputExact(params) {
			ctx, owner = withOwnerDelivery(ctx) // ccplugin.go: which way the owner's message went in
		}
		outcome, err := n.sends.onceReplacing(cmp.Or(opts.ClientMsgID, opts.OnceID), "", previous, func(result *sendResult) error {
			ctx := withSendQueued(ctx, &result.queued)
			if retry != nil {
				return n.sendUnseen(ctx, p.SessionID, p.Text, p.Images, opts, *retry)
			}
			var after echoAfter
			if opts.ClientMsgID != "" {
				after = n.echoBase(p.SessionID)
				if op, ok := segmentOperation(ctx); ok {
					after.nativeOnly = op.NativeRequired(n.dir)
				}
			}
			return n.sendWithEcho(p.SessionID, opts.ClientMsgID, p.Text, len(p.Images), after, p.MessageSource, nil, func() error { // echo.go
				if n.isAssistantSession(p.SessionID) {
					_, err := n.assistantSend(withSkillOwner(withClientMsgID(ctx, opts.ClientMsgID), p.SkillOwner), p.SessionID, "", p.Launcher, p.Text, p.Images, "", "", modelExecution{Source: p.ModelSource, PlanThen: p.PlanThen, Model: p.Model, Effort: p.Effort, UseEffort: p.ModelFingerprint != "", Fingerprint: p.ModelFingerprint, Runtime: n.externalRuntime(p.SessionID, p.Launcher, p.Runtime), External: p.External, IsMain: p.IsMain, idleReleaseMinutes: p.IdleCompaction.ReleaseMinutes, MainCompactWindow: p.MainCompact, FollowsSetting: p.FollowsSetting, ConfigDir: p.ConfigDir, Origin: p.Origin, OriginKnown: p.OriginKnown, OriginDecisionRequired: true, Public: p.Public, Interject: p.Interject})
					return err
				}
				if opts.CompactIfFull && opts.modelPick == nil { // Model sends compact inside their own turn queue.
					return n.sendCompacting(ctx, p.SessionID, p.Text, p.Images, opts)
				}
				return n.send(ctx, p.SessionID, p.Text, p.Images, opts)
			})
		})
		if err != nil {
			return ok(withOwnerRoute(err, owner)) // ccplugin.go: an unconfirmed relay still says why it was relayed
		}
		res := map[string]any{"ok": true}
		if receipt := n.peerInputReceipt(p.SessionID, opts.ClientMsgID); receipt.State != "" {
			res["input_receipt"] = receipt
		}
		if *waits {
			res["waits_on_computer"] = true
		}
		if outcome.queued {
			res["queued"] = true
		}
		if compacted.held {
			res["compact_after_turn"] = true
		}
		if compacted.done {
			res["compacted"] = true
		}
		if owner != nil && owner.as != "" {
			res["delivered_as"] = owner.as
			if owner.reason != "" {
				res["relay_reason"] = owner.reason
			}
		}
		withTaskSpaceReply(res, sendSpace)
		return res, nil
	case "session.echoes": // what the hub kept of earlier sends (echo.go), after this node started
		var a struct {
			Echoes []echoRecord `json:"echoes"`
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		n.restoreEchoes(a.Echoes)
		return ok(nil)
	case "start.keys": // into a failed start's kept tab (startremedy.go, #2570)
		if err := n.startKeys(ctx, p.Pane, p.Text, p.Keys); err != nil {
			return nil, err
		}
		return ok(nil)
	case proto.MethodStartContinue: // the owner's answer to a start's startup question, then the start again (startcontinue.go)
		var a proto.StartContinueParams
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		s, err := n.startContinue(ctx, a.SessionID, a.Choice)
		if err != nil {
			return nil, err
		}
		return map[string]any{"session": s}, nil
	case proto.MethodStartAnswer: // the same answer into a failed task start's kept tab, which the hub starts again in (startcontinue.go)
		var a proto.StartAnswerParams
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		typed, err := n.startAnswer(ctx, a.Pane, a.Line, a.Choice)
		if err != nil {
			return nil, err
		}
		return proto.StartAnswerResult{OK: true, Typed: &typed}, nil
	case "session.keys":
		var dl struct {
			Rev, Option, Action string
			Multi               bool
			TerminalID          string `json:"interactive_terminal_id"`
		}
		_ = json.Unmarshal(params, &dl)
		if dl.TerminalID != "" {
			return ok(n.interactiveScreenInput(ctx, p.SessionID, dl.TerminalID, dl.Action, p.Text))
		}
		if dl.Multi {
			return nil, &rpc.Error{Code: "unsupported"}
		}
		if dl.Rev != "" { // an answer to a dialog card: only into that same dialog (sendsafe.go)
			keys, pre, err := n.dialogKeys(ctx, p.SessionID, dl.Rev, dl.Option)
			if err != nil {
				return nil, err
			}
			if keys != nil {
				p.Keys, p.PreKeys = keys, pre
			}
		}
		if err := n.typingRefusal(p.SessionID, p.Text, p.Keys, p.PreKeys); err != nil {
			return nil, err
		}
		if len(p.PreKeys) > 0 {
			if err := n.keys(ctx, p.SessionID, p.PreKeys, ""); err != nil {
				return nil, err
			}
			time.Sleep(150 * time.Millisecond) // the TUI opens the field the keys picked before the text arrives
		}
		return ok(n.keys(ctx, p.SessionID, p.Keys, p.Text))
	case "session.rewind": // Claude Code's /rewind, driven on the screen (rewind.go)
		var o rewindOpts
		if err := json.Unmarshal(params, &o); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		return n.rewind(ctx, p.SessionID, o)
	case "codex.answer": // the phone's answer to a Codex question or approval card (codexask.go)
		var a struct {
			ID         string           `json:"id"`
			Resolution proto.Resolution `json:"resolution"`
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return ok(n.codexAnswer(ctx, p.SessionID, a.ID, a.Resolution))
	case "assistant.permissions.reset":
		restart, err := n.resetAssistantPermissions(ctx, p.SessionID)
		return map[string]any{"ok": err == nil, "restart_required": restart}, err
	case "session.interrupt":
		if n.isAssistantSession(p.SessionID) {
			if h, _, _ := n.runtimes.belongs(p.SessionID); h != nil && h.builtin != "" {
				n.cancelAssistantInput(p.SessionID)
				out, err := runtimePeerCall(ctx, h, method, map[string]any{"session_id": p.SessionID})
				return withFlag(okResult(err), out, "settled"), err
			}
			return ok(n.assistantInterrupt(p.SessionID))
		}
		if _, live := n.agent(p.SessionID); !live {
			// A Claude outside Persona's panes may expose native abort through its plugin.
			if handled, err := n.interruptOutside(ctx, p.SessionID); handled {
				return ok(err)
			}
		}
		over := n.turnOver(p.SessionID) // before the key: the Escape itself may end a turn
		err := n.keys(ctx, p.SessionID, []string{"esc"}, "")
		if err == nil && over && n.backgroundRuns(p.SessionID) {
			// The Escape went to an idle prompt and the background work goes on: said, not claimed as an interruption
			// (#10828). The key is pressed whatever this finds, so a turn that does run is never left running.
			err = refusal(proto.CodeTurnOverBackground, i18n.T(i18n.From(ctx), "rpc-errors."+proto.CodeTurnOverBackground), nil)
		}
		return ok(err)
	case "session.screen.before":
		var a struct {
			SessionID string   `json:"session_id"`
			Anchor    []string `json:"anchor"`
			Lines     int      `json:"lines"`
			Loaded    int      `json:"loaded"`
			Format    string   `json:"format"`
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return n.screenBefore(ctx, a.SessionID, a.Anchor, a.Lines, a.Loaded, a.Format == "ansi")
	case "session.screen":
		text, status, err := n.screen(ctx, p.SessionID, p.Lines, p.Source, p.Format == "ansi")
		res := map[string]any{"text": text, "status": status}
		if rev := screen.VisibleDialogRevision(text, p.Lines, p.Source, p.Format); rev != "" {
			res["dialog_rev"] = rev
		}
		return res, err
	case "terminal.watch":
		var a struct {
			Control *termControl `json:"control"`
		}
		_ = json.Unmarshal(params, &a)
		return n.terminalWatch(ctx, p.SessionID, a.Control)
	case "panes.list": // the terminal browser: every workspace, tab and pane, agent or shell (panes.go)
		res, err := n.listPanes(ctx)
		if err == nil {
			n.paneForegrounds(ctx, &res)
		}
		return res, err
	case "panes.new": // an explicit "New terminal" from the browser: a shell tab in a workspace (panes.go)
		var a struct {
			Kind        string `json:"kind"`
			WorkspaceID string `json:"workspace_id"`
			Cwd         string `json:"cwd"` // the file page's Open Terminal Here (#5832)
		}
		_ = json.Unmarshal(params, &a)
		return n.newShell(ctx, a.Kind, a.WorkspaceID, a.Cwd)
	case "panes.close_finished": // the user's "Close finished terminals" (stopped.go, #4754)
		var a struct {
			Panes   string `json:"panes"`
			Preview bool   `json:"preview"`
		}
		_ = json.Unmarshal(params, &a)
		return n.closeFinished(ctx, a.Panes, a.Preview)
	case "panes.close":
		return ok(n.closePane(ctx, p.Pane))
	case "panes.split":
		return n.splitPane(ctx, p.Pane, p.Direction)
	case "panes.agent": // "Run agent here…": a launcher's agent in a plain shell pane (panes_actions.go)
		s, err := n.runAgentInPane(ctx, p.Pane, p.Launcher)
		if err != nil {
			return nil, err
		}
		return map[string]any{"session_id": s.SessionID}, nil
	case "panes.git":
		dir, err := n.gitDirOf(ctx, p.Pane, p.WorkspaceID, p.Kind)
		if err != nil {
			return nil, err
		}
		return n.gitOp(ctx, dir, p.Op)
	case methodWorktreePrepare: // "New worktree…": what the dialog starts from (worktree.go)
		var in worktreePrepareParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		if in.Cwd != "" {
			if err := n.guardAgentDirectory(ctx, in.Cwd); err != nil {
				return nil, err
			}
		}
		return n.machineService().PrepareWorktree(worktreeLocale(ctx, params), in.Kind, in.WorkspaceID, in.Cwd)
	case methodWorktreeCreate: // a Git worktree of a workspace's repository, opened as a workspace (worktree.go)
		var in worktreeCreateParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		if in.AutoName {
			if strings.TrimSpace(in.Branch) != "" || strings.TrimSpace(in.Path) != "" {
				return nil, errors.New("Choose automatic naming or an explicit branch and path")
			}
			return n.machineService().CreateAutomaticWorktree(worktreeLocale(ctx, params), in.Kind, in.WorkspaceID, in.Cwd)
		}
		return n.machineService().CreateWorktree(worktreeLocale(ctx, params), in.Kind, in.WorkspaceID, in.Cwd, in.Branch, in.Path, in.OpenWorkspace)
	case methodWorktreeAdd, methodWorktreeStatus, methodWorktreeRemove: // a new agent's own worktree (agentworktree.go, #6115)
		ctx = worktreeLocale(ctx, params) // its refusals in the request's language (the hub sends it)
		switch method {
		case methodWorktreeAdd:
			var in worktreeAddParams
			_ = json.Unmarshal(params, &in)
			return n.machineService().AddAgentWorktree(ctx, in.Kind, in.Cwd, in.Branch, in.NameHint)
		case methodWorktreeStatus:
			var in worktreeStatusParams
			_ = json.Unmarshal(params, &in)
			if err := n.folderReadable(ctx, in.Cwd); err != nil {
				return nil, err
			}
			return n.machineService().WorktreeStatus(ctx, in.Kind, in.Cwd)
		}
		var in worktreeRemoveParams
		_ = json.Unmarshal(params, &in)
		return n.machineService().RemoveWorktree(ctx, in.Kind, in.Path, in.DeleteBranch, in.Force)
	case "tabs.close":
		return ok(n.closeTab(ctx, p.Kind, p.TabID))
	case "tabs.rename":
		return ok(n.renameTab(ctx, p.Kind, p.TabID, p.Label))
	case "terminal.unwatch":
		n.terminalUnwatch(p.SessionID)
		return ok(nil)
	case "herdr.client.open": // the web's full herdr view: herdr's own client in a PTY (fullclient.go)
		return n.fullOpen(ctx, params)
	case "session.image":
		var a struct {
			ItemID string `json:"item_id"`
		}
		_ = json.Unmarshal(params, &a)
		f, err := n.file(p.SessionID)
		if err != nil {
			return nil, n.readErr(p.SessionID, err)
		}
		n.refresh(p.SessionID, f)
		it, err := f.Full(a.ItemID)
		if err != nil {
			return nil, fmt.Errorf("session %s: %w", p.SessionID, err)
		}
		if it.Image == nil {
			return nil, fmt.Errorf("no image %s in session %s", a.ItemID, p.SessionID)
		}
		return it.Image, nil
	case "session.visualization":
		var a struct {
			ItemID string `json:"item_id"`
		}
		_ = json.Unmarshal(params, &a)
		html, err := n.visualizationHTML(p.SessionID, a.ItemID)
		if err != nil {
			return nil, err
		}
		return html, nil
	case "session.item": // one item whole: the text a page cut (full_size)
		var a struct {
			ItemID string `json:"item_id"`
		}
		_ = json.Unmarshal(params, &a)
		read := n.file
		if p.StrictRead {
			read = n.exportFile
		}
		f, err := read(p.SessionID)
		if err != nil {
			return nil, n.readErr(p.SessionID, err)
		}
		if p.StrictRead {
			if err := n.refreshExport(p.SessionID, f); err != nil {
				return nil, err
			}
		} else if err := n.refresh(p.SessionID, f); err != nil && proto.PositionalItemID(a.ItemID) {
			if errors.Is(err, os.ErrNotExist) {
				return nil, n.readErr(p.SessionID, noTranscript{p.SessionID})
			}
			return nil, err
		}
		it, err := f.Full(a.ItemID)
		if errors.Is(err, transcript.ErrSourceChanged) {
			return nil, &rpc.Error{Code: codeNotFound, Message: err.Error()}
		}
		if err != nil {
			return nil, fmt.Errorf("session %s: %w", p.SessionID, err)
		}
		it.Image = nil // images come from session.image
		one := []proto.Item{it}
		n.ttft.annotate(p.SessionID, one, false)
		it = n.echoed(p.SessionID, f, one)[0]
		if p.StrictRead {
			return struct {
				proto.Item
				StrictRead      bool `json:"strict_read"`
				SourceTextBytes int  `json:"source_text_bytes"`
			}{it, true, len(it.Text)}, nil
		}
		return it, nil
	case "session.items":
		read := n.file
		if p.StrictRead {
			read = n.exportFile
			if p.SourceRows {
				read = n.sourceItemsFile
			}
		}
		f, err := read(p.SessionID)
		if err != nil {
			if !p.StrictRead && n.startingSession(p.SessionID) { // nothing written yet: an empty chat; else not_found with its reason
				if p.UserInputs {
					return proto.UserInputIndex{Inputs: []proto.UserInputPosition{}}, nil
				}
				return map[string]any{"items": []proto.Item{}, "has_more": false}, nil
			}
			if session, _, _ := strings.Cut(p.SessionID, subagentSep); p.BeforeSeq > 0 && !p.UserInputs && !p.StrictRead && n.knownSession(session) {
				// An older page of a session the node knows (or of its subagent): the end of its history, as before
				// #11388. Only the latest page says why there is none; released apps ask an older page again on an
				// error (#11450).
				return map[string]any{"items": []proto.Item{}, "has_more": false}, nil
			}
			return nil, n.readErr(p.SessionID, err)
		}
		if p.StrictRead {
			if err := n.refreshExport(p.SessionID, f); err != nil {
				return nil, err
			}
		} else if err := n.refresh(p.SessionID, f); err != nil && p.UserInputs {
			return nil, err
		}
		if p.UserInputs {
			return f.UserInputs(ctx)
		}
		items := func(items []proto.Item) []proto.Item {
			if !p.LazyImages {
				items = f.WithImages(items)
			}
			agentUsage(f, items)
			return nonNil(n.echoed(p.SessionID, f, items))
		}
		limit := p.Limit
		if limit <= 0 || limit > 500 {
			limit = 80
		}
		if p.ThroughSeq > 0 {
			if p.FoldRange && p.FoldWork && p.FromSeq >= 0 && p.FromSeq <= p.ThroughSeq {
				page, more, span := f.RangeSpan(p.FromSeq, p.ThroughSeq, 2000)
				n.ttft.annotate(p.SessionID, page, false)
				folded, found := transcript.FoldWorkRange(page, p.FromSeq, p.ThroughSeq, more, p.FromID, p.ThroughID)
				if !found {
					return map[string]any{"items": []proto.Item{}}, nil
				}
				return map[string]any{
					"items": items(folded), "more": more, "folded_range": true,
					"history": span.History, "from_seq": p.FromSeq, "to_seq": span.To,
				}, nil
			}
			page, more := f.Range(p.FromSeq, p.ThroughSeq, 1000)
			n.ttft.annotate(p.SessionID, page, false)
			return map[string]any{"items": items(page), "more": more}, nil
		}
		fold := func(page []proto.Item) []proto.Item {
			n.ttft.annotate(p.SessionID, page, p.BeforeSeq == 0)
			if p.FoldWork {
				return transcript.FoldWork(page)
			}
			return page
		}
		if p.AfterSeq != nil {
			page, more, span := f.After(*p.AfterSeq, 500)
			n.ttft.annotate(p.SessionID, page, true)
			return withSpan(map[string]any{"items": items(page), "has_more": false, "more_after": more}, span, true), nil
		}
		if p.Turns > 0 && p.VisibleExchanges {
			page, more, span := f.PageVisibleExchanges(p.BeforeSeq, p.Turns)
			return withSpan(map[string]any{"items": items(fold(page)), "has_more": more}, span, false), nil
		}
		if p.Turns > 0 { // the phone pages by exchanges (user prompt + answer), not by rows
			page, more, span := f.PageTurns(p.BeforeSeq, min(p.Turns, 10), 2000)
			return withSpan(map[string]any{"items": items(fold(page)), "has_more": more}, span, false), nil
		}
		page, more, span := f.Page(p.BeforeSeq, limit)
		result := withSpan(map[string]any{"items": items(fold(page)), "has_more": more}, span, p.StrictRead)
		if p.StrictRead {
			result["strict_read"] = true
		}
		return result, nil
	case "session.watch":
		// The stream outlives this request: it follows the connection (rpc.ConnContext), not the reply.
		return ok(n.watchFor(rpc.ConnContext(ctx), p.SessionID, p.SinceSeq))
	case "session.unwatch":
		n.unwatch(p.SessionID)
		return ok(nil)
	case "session.seen": // the user saw it in Persona: only a runtime keeping its own unread mark is told (runtimes_calls.go)
		return ok(nil)
	case devicewire.MethodClaudeSettings, devicewire.MethodClaudeSettingsSet, devicewire.MethodCodexSettings, devicewire.MethodCodexSettingsSet,
		devicewire.MethodAgySettings, devicewire.MethodAgySettingsSet:
		return n.agentSettings(method, params)
	case "claude.dirs.list": // every config directory the node knows, blocked ones too (claudedirs.go)
		return map[string]any{"dirs": n.listClaudeDirs()}, nil
	case methodFileUploadBegin, methodFileUploadChunk, methodFileUploadEnd, methodFileUploadAbort:
		return n.uploadCall(method, params)
	case files.MethodRename, files.MethodMove, files.MethodTrash, files.MethodRestore:
		return n.fileService().Edit(method, params)
	case files.MethodMkdir, files.MethodWrite, files.MethodZip, files.MethodCopy, files.MethodChmod, files.MethodOperation: // new folders, text files, zips, copies, permissions and their progress (filemake.go, filecopy.go)
		return n.fileService().Make(ctx, method, params)
	case methodFileChunk:
		var chunk proto.FileChunkRequest
		if err := json.Unmarshal(params, &chunk); err != nil {
			return nil, err
		}
		return files.ReadResult(n.fileService().ReadChunk(chunk))
	case proto.MethodMachineFilesRoots, proto.MethodMachineFilesList, proto.MethodMachineFilesPreview,
		proto.MethodMachineFilesTail, proto.MethodMachineFilesChunk,
		proto.MethodMachineFilesWrite, proto.MethodMachineFilesCreate,
		proto.MethodMachineFilesRename, proto.MethodMachineFilesDelete,
		proto.MethodMachineFilesUploadBegin, proto.MethodMachineFilesUploadChunk,
		proto.MethodMachineFilesUploadEnd, proto.MethodMachineFilesUploadAbort:
		return n.fileService().HandleMachineFiles(ctx, method, params)
	case methodGitBlob:
		var b proto.GitBlobRequest
		if err := json.Unmarshal(params, &b); err != nil {
			return nil, err
		}
		return n.gitBlob(ctx, b)
	case methodFileConvert:
		var c proto.FileConvertRequest
		if err := json.Unmarshal(params, &c); err != nil {
			return nil, err
		}
		return n.convertFile(ctx, c)
	case methodFileThumb:
		var t proto.FileThumbRequest
		if err := json.Unmarshal(params, &t); err != nil {
			return nil, err
		}
		return files.ReadResult(n.fileThumb(ctx, t))
	case methodFileRead:
		var in fileReadParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		return n.fileService().Preview(in.Path, in.Cwd, in.Offset, in.Stream)
	case "port.dial":
		return n.portDial(ctx, params)
	case "screen.dial": // live-screen video channel (#3954): start the capture helper for a signed-in pair (screen.go)
		return n.screenDial(ctx, params)
	case "port.probe":
		return n.portService().ProbeRPC(ctx, params)
	case methodPreviewServers: // a session folder's dev servers, from its .claude/launch.json (preview_launch.go)
		return n.previewServersRPC(ctx, params)
	case methodPreviewStart: // run one of them in a new terminal tab, after the user confirmed its command
		return n.previewStartRPC(ctx, params)
	case methodPreviewOpen: // a headless browser tab on a port of this computer, on a stream (preview.go)
		return n.previewHost().Open(ctx, params)
	// The built-in programs cua and ego by their old names, for a hub from before builtin_programs (builtin.go).
	case "computer.status", "computer.call", "computer.install", "computer.grant", "computer.cancel", "computer.clipboard",
		"computer.cursor", "computer.nolock", "computer.lock",
		"browser.status", "browser.install", "browser.open", "browser.cancel", "browser.call",
		"browser.cookies.list", "browser.cookies.import", "browser.cookies.clear":
		return n.legacyBuiltinCall(ctx, method, params)
	case methodFsStat: // detail: the Info sheet (files_info.go)
		var in fsStatParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		return map[string]any{"stats": n.fileService().Stat(in.Paths, in.Cwd, in.Detail)}, nil
	case "space.rename":
		name, err := n.renameSpace(ctx, p.WorkspaceID, p.Name)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "name": name}, nil
	case "session.rename":
		return ok(n.renameSession(ctx, p.SessionID, p.TabName, p.Title))
	case assistantwire.DeviceSessionRenameTabIfCurrent:
		if p.TabName == nil || strings.TrimSpace(*p.TabName) == "" || p.ExpectedTabName == "" {
			return nil, fmt.Errorf("current and new tab names are required")
		}
		return ok(n.renameObservedTab(ctx, p.SessionID, p.TabID, p.ExpectedTabName, *p.TabName))
	case "todo.sync_session_tokens":
		var in struct {
			Tokens map[string]map[string]string `json:"tokens"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		return ok(n.syncTodoTokens(ctx, in.Tokens))
	case methodFsList, methodFsTaskList:
		var in fsListParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		if method == methodFsTaskList {
			return files.ReadResult(n.fileService().ListTask(in.Path, in.Cwd))
		}
		return files.ReadResult(n.fileService().List(in.Path, in.Cwd))
	case methodFsFind: // every file under cwd, for the web palette's file search (files_find.go)
		var in fsFindParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		return files.ReadResult(n.fileService().Find(ctx, in.Cwd, in.Limit))
	case files.MethodFSWatch: // the folders and Git directories the web panels have open (fswatch.go)
		return n.fileService().WatchRPC(params)
	case methodGitStatus:
		var in gitStatusParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		if in.IdentityOnly {
			return files.ReadResult(n.gitIdentity(ctx, in.Cwd))
		}
		return files.ReadResult(n.gitStatus(ctx, in.Cwd))
	case methodGitPull:
		var in gitCwdParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		return n.gitPull(ctx, in.Cwd)
	case methodGitDiff:
		var in gitDiffParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		return n.gitDiff(ctx, in.Cwd, in.Path, in.Staged)
	case methodGitShow:
		var in gitShowParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		return n.gitShow(ctx, in.Cwd, in.Hash)
	case methodGitReview: // every file a scope changed, with its hunks, for the web's Review panel (gitreview.go)
		var rv proto.GitReviewRequest
		if err := json.Unmarshal(params, &rv); err != nil {
			return nil, err
		}
		return n.gitReview(ctx, rv)
	case methodGitLog:
		var in gitLogParams
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, fmt.Errorf("bad params: %w", err)
		}
		list, err := n.gitLog(ctx, in.Cwd, in.Skip, in.Limit)
		return map[string]any{"commits": list}, err
	case methodGitStage, methodGitCommit, methodGitPush, methodGitBranches, methodGitSwitch, methodGitStash, methodGitPR, methodGitPRCreate:
		return n.gitWrite(ctx, method, params) // the Git panel's writes and pull request (gitwrite.go, gitpr.go)
	case "skills.list": // the skills the assistant gets on this machine
		var catalog struct {
			skillCatalogRequest
			Catalog bool `json:"catalog"`
		}
		if err := json.Unmarshal(params, &catalog); err != nil {
			return nil, err
		}
		if catalog.Catalog {
			return n.skillCatalog(ctx, catalog.skillCatalogRequest)
		}
		cwd := p.Cwd
		if cwd == "" {
			cwd = n.assistantDirOf(".persona/assistant")
			key := assistantPrepareDir(cwd)
			n.mu.Lock()
			// Older callers omit cwd; keep discovery for a sole non-default assistant.
			if _, prepared := n.assistantPrepared[key]; !prepared && len(n.assistantPrepared) == 1 {
				for dir := range n.assistantPrepared {
					cwd = dir
				}
			}
			n.mu.Unlock()
		}
		return map[string]any{"skills": assistantskills.List(assistantskills.UserDir(), n.skillSelection(cwd))}, nil
	case "assistant.prepare":
		var a struct {
			Dir string `json:"dir"`
			rulesParams
			// Connectors are the hub's signed in: the built-in skills that need one go in the directory (Requires).
			Connectors []string `json:"connectors"`
			// CLIs are their command lines (name → connector id), on the assistant's PATH (node/clicall.go).
			CLIs map[string]string `json:"clis"`
			// PluginSkills are the hub's plugins' skills (nil from a hub without plugins: those kept stay).
			PluginSkills []assistantskills.PluginSkill `json:"plugin_skills"`
			// DenyDirs are the directories (relative to HOME, as Dir) of the tracks the assistant's other
			// conversations' Read and Edit are denied, each with its track's slug (nodeproto.DenyDirs, healthdeny.go);
			// nil from a manager that does not send them: the list kept stays.
			DenyDirs []denyDir `json:"deny_dirs"`
			// Space names a track's own directory (nodeproto.TrackSpaces, assistant_space.go); nil for the
			// assistant's and the health space's.
			Space *spacePrepare `json:"space"`
			// TrackKind is the kind of the directory's track (orchestration for the assistant's own), which its
			// processes get as PERSONA_TRACK_KIND (track_kind_env.go); "" from a manager that does not say it.
			TrackKind       string                         `json:"track_kind"`
			InstructionSync *assistantwire.InstructionSync `json:"instruction_sync,omitempty"`
		}
		if err := json.Unmarshal(params, &a); err != nil || a.Dir == "" || strings.Contains(a.Dir, "..") {
			return nil, fmt.Errorf("bad assistant dir")
		}
		if a.DenyDirs != nil {
			n.setDenyDirs(a.Dir, a.DenyDirs)
		}
		dir, err := n.preparedDir(a.Dir)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		n.assistantSkillsMu.Lock()
		defer n.assistantSkillsMu.Unlock()
		// Before every message: a connector signed out since the last one takes its skill (and tg) away.
		key := assistantPrepareDir(dir)
		n.mu.Lock()
		if n.assistantPrepared == nil {
			n.assistantPrepared = map[string]assistantPrepareState{}
		}
		n.assistantPrepared[key] = assistantPrepareState{connectors: a.Connectors, clis: a.CLIs,
			trackKind: trackKindValue(a.TrackKind)}
		n.mu.Unlock()
		var need []string
		if a.PluginSkills != nil {
			var err error
			if need, err = assistantskills.ApplyPlugins(assistantskills.PluginDir(), a.PluginSkills); err != nil {
				n.logger.Printf("assistant: plugin skills: %v", err)
			}
		}
		md := a.rules()
		var system string
		if a.InstructionSync != nil {
			system = a.InstructionSync.SystemMD
		}
		if err := n.syncAssistantSkills(dir); err != nil {
			n.logger.Printf("assistant: skills: %v", err)
		}
		res := map[string]any{"cwd": dir, "plugin_skills_need": need}
		if a.Space != nil {
			spaceMD, err := prepareSpaceDir(dir, *a.Space)
			if err != nil {
				return nil, err
			}
			md = spaceInstructions(md, spaceMD)
			system = spaceInstructions(system, spaceMD)
			res["space_md_digest"] = digestOf(spaceMD)
		}
		result, err := n.prepareInstructionFiles(a.Dir, dir, md, system, a.InstructionSync)
		if err != nil {
			return nil, err
		}
		if result != nil {
			res["instruction_sync"] = result
		}
		return res, nil
	case "session.info":
		return n.sessionInfo(ctx, p.SessionID)
	case "session.queue.edit":
		var a struct {
			Keep []int `json:"keep"`
		}
		_ = json.Unmarshal(params, &a)
		if n.isAssistantSession(p.SessionID) { // a Persona conversation's queue is claude's, over stream-json (#4342)
			return n.assistantEditQueue(ctx, p.SessionID, a.Keep)
		}
		queue, err := n.editQueue(ctx, p.SessionID, a.Keep)
		return map[string]any{"queue": queue}, err
	case "session.queue.send_now": // #6088
		send := n.sendQueuedNow
		if n.isAssistantSession(p.SessionID) {
			send = n.assistantSendNow // #4342
		}
		if err := send(ctx, p.SessionID); err != nil {
			return nil, err
		}
		return map[string]any{"sent": true}, nil
	case "workspace.close":
		return n.closeTaskSpace(ctx, p.TaskID, p.WorkspaceID)
	case "assistant.cache_clear":
		return ok(nil)
	case "session.close":
		var closeParams struct {
			Force bool `json:"force"`
		}
		_ = json.Unmarshal(params, &closeParams)
		if closeParams.Force {
			a, live := n.agent(p.SessionID)
			if !live || n.isAssistantSession(p.SessionID) || n.runtimeAssistant(p.SessionID) ||
				a.AgentStatus != proto.StatusBlocked && !n.interactionWaits.Pending(p.SessionID) {
				return nil, refusal("agent_busy", "the Agent is no longer waiting for confirmation", nil)
			}
		}
		if n.runtimeAssistant(p.SessionID) { // the runtime keeps the conversation; a running turn stops, as a process would
			if id, agy := strings.CutPrefix(p.SessionID, "agy-"); agy && uuidRe.MatchString(id) {
				if st, _ := n.state.Get(p.SessionID); st.SegmentRetired {
					return ok(n.closeRetiredRuntimeSegment(ctx, p.SessionID))
				}
			}
			if s, _, listed := n.runtimes.rowOf(p.SessionID); listed && s.Status == proto.StatusWorking {
				_ = n.assistantInterruptRuntime(ctx, p.SessionID)
			}
			return ok(nil)
		}
		if n.isAssistantSession(p.SessionID) {
			defer n.typing.lock(p.SessionID)()
			n.stopAssistant(p.SessionID)
			return ok(nil)
		}
		release := n.recovery.lock(p.SessionID)
		defer release()
		unlock := n.typing.lock(p.SessionID)
		defer unlock()
		return ok(n.close(ctx, p.SessionID))
	case "session.archive", "session.unarchive": // the tool's own archive (archive.go); a runtime's answers above
		if method == "session.archive" {
		}
		return n.nativeArchive(ctx, p.SessionID, method == "session.archive")
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

func ok(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// withSpan says where a batch of items sits in the transcript (transcript.Span): history, to_seq, and from_seq for
// batches that continue from a seq (catch-up, live pushes, after_seq) rather than pages counted back from the end.
// sessionInfo is session.info for a session with a transcript here: what the transcript says (counts, model, version,
// branch), its launcher, and the modes it runs with now.
func (n *Node) sessionInfo(ctx context.Context, id string) (map[string]any, error) {
	f, err := n.file(id)
	if err != nil {
		if src, ok := n.codexSource(id); ok {
			model, effort := "", ""
			if c, t, driven := n.codexEffortThread(id); driven {
				model = n.codexModelNow(id, c, t, "")
				effort = n.codexEffortNow(id, c, t, "")
			} else if codexDesktopChat(src) {
				var row proto.Session
				row.SessionID = id
				n.codexDesktopEffortRow(&row, src, quickMeta{})
				model, effort = row.Model, row.Effort
			}
			return map[string]any{"session_id": id, "source_kind": "codex_app_server", "source_thread_id": src.thread, "transcript_path": "", "cwd": "", "model": model, "launcher": "", "git_branch": "", "version": "", "permission_mode": "", "effort": effort, "context_tokens": 0, "output_tokens": 0, "compactions": 0, "turns": 0, "history_unavailable": true, "stop_cause": n.stopCause(id)}, nil
		}
		return nil, err
	}
	n.refresh(id, f)
	m := f.Meta()
	st, _ := n.state.Get(id)
	if st.Launcher == "" {
		st.Launcher = n.inferLauncher(id)
	}
	model := n.shownModel(id, m.Model)
	mode, effort := n.modesOf(id)
	if c, t, driven := n.codexEffortThread(id); driven {
		model = n.codexModelNow(id, c, t, m.Model)
		effort = n.codexEffortNow(id, c, t, m.Effort) // what the app-server runs it with (codex_effort.go)
	} else if src, ok := n.codexSource(id); ok && codexDesktopChat(src) {
		var row proto.Session
		row.SessionID, row.Model = id, m.Model
		n.codexDesktopEffortRow(&row, src, n.metaOf(id))
		model, effort = row.Model, row.Effort
	}
	if pane, err := n.paneFor(ctx, id); err == nil && !n.isAssistantSession(id) {
		if screen, err := n.readPane(ctx, pane, "visible", 60); err == nil && terminal.Mode(screen) != "" {
			mode = terminal.Mode(screen) // shift+tab in the terminal shows up in the transcript only with the next prompt
		}
	}
	cwd := m.Cwd // an agent's latest directory
	if n.isAssistantSession(id) {
		cwd = n.assistantCwd(id, f.Path, cwd) // a conversation's own, where it started (#2368)
	}
	return map[string]any{
		"session_id": id, "transcript_path": f.Path, "cwd": cwd, "model": model, "launcher": st.Launcher,
		"git_branch": m.GitBranch, "version": m.Version, "permission_mode": mode, "effort": effort,
		"context_tokens": m.ContextTokens, "output_tokens": m.OutputTokens, "compactions": m.Compactions,
		"turns": m.Turns, "started_at": m.StartedAt, "last_activity": m.LastActivity,
		"stop_cause": st.StopCause,
		"task_id":    st.TaskID, "task_workspace_id": st.WorkspaceID, "workspace_label": st.WorkspaceLabel,
	}, nil
}

// assistantCwd is the directory assistant conversation id runs in: its running process's, else where it started as
// its record or its transcript at path says it (assistantHome over the quick meta), else latest, its transcript's
// latest directory. Not where the model's last `cd` left the shell (#2368).
func (n *Node) assistantCwd(id, path, latest string) string {
	n.mu.Lock()
	p := n.procs[id]
	n.mu.Unlock()
	if p != nil && p.cwd != "" {
		return p.cwd
	}
	cwd := latest
	if fi, err := os.Stat(path); err == nil {
		cwd = firstNonEmpty(n.meta(path, fi).cwd, latest)
	}
	return n.assistantHome(id, cwd)
}

func withSpan(m map[string]any, sp transcript.Span, continues bool) map[string]any {
	if sp.History != "" {
		m["history"] = sp.History
	}
	m["to_seq"] = sp.To
	if continues {
		m["from_seq"] = sp.From
	}
	return m
}

func nonNil(items []proto.Item) []proto.Item {
	if items == nil {
		return []proto.Item{}
	}
	return items
}

// managedUser is the launcher a method runs (or asks a CLI about) that may need a managed provider's secrets.
func managedUser(method, launcher, name string) string {
	switch method {
	case "session.start", "assistant.send", "session.send", proto.MethodSessionSendUnseen:
		return launcher
	case "launchers.check", "claude.auth_status", "launchers.http", "launchers.probe", "launchers.model.check":
		return name
	}
	return ""
}

func (n *Node) info(ctx context.Context) proto.NodeInfo {
	host, _ := os.Hostname()
	hv := n.herdrVersion(ctx)
	canUpdate, updateReason := n.updater.Capability()
	running, runningKnown := n.herdrRunning(ctx)
	version := n.claudeV.peek()
	return proto.NodeInfo{
		Protocol:           nodeproto.Version,
		Program:            n.Program,
		Executable:         cmp.Or(n.exe, n.bin), // the update target: the file, never a link to it
		ProtocolMin:        nodeproto.MinManagerVersion,
		Capabilities:       n.capabilities(),
		NodeUpdate:         canUpdate,
		NodeUpdateReason:   updateReason,
		ModelConfiguration: true,
		Hostname:           host,
		OS:                 runtime.GOOS,
		Arch:               runtime.GOARCH,
		Home:               n.home,
		HomeReal:           realHome(n.home),
		DataDir:            n.dir,
		HerdrVersion:       hv,
		HerdrRunning:       running,
		HerdrRunningKnown:  runningKnown,
		ClaudeVersion:      version,
		UltracodeStart:     n.ultracodeStart(version),
		Version:            n.Version,
		System:             n.system(ctx),
		Engines:            engines(hv),
		MachineUID:         n.uid,
		BuiltinPrograms:    builtinProgramIDs,
		Clipboard:          clipshare.Support(),
		ClaudePlugin:       n.claudePluginStatus(),
		Runners:            n.runtimeHost.runnerBuilds(),
	}
}

// herdrRunning says whether classic herdr's server answers on this machine, and whether the node can tell at all: a
// machine driving Herdr App's herdr-core has no classic socket, so nothing is claimed about it (herdrstart.go).
func (n *Node) herdrRunning(ctx context.Context) (running, known bool) {
	h, ok := n.hosts.Get(host.Herdr).(*herdrHost)
	if !ok || h.c == nil {
		return false, false
	}
	return herdrAlive(ctx, h.c.Socket), true
}

func claudeVersion(ctx context.Context) string {
	v, _ := claudeProbe(ctx)
	return v
}

// claudeProbe asks claude's version in the login shell, and says whether the shell found no claude at all (missing).
// Only a shell that could not find the command is missing: a run that took longer than claudeProbeTimeout on a busy
// machine, an rc file that failed, or output with no version leaves the version unknown this time, not Claude Code absent.
func claudeProbe(ctx context.Context) (string, bool) { return (&Node{}).probeClaudeVersion(ctx) }

// claudeProbeTimeout is long enough for a claude that is a launcher which first checks its connection (up to ~25 s
// measured); cold starts cap their own wait below a runner's 30 s HostCall limit (claudeVersionWait).
const claudeProbeTimeout = 45 * time.Second

func (n *Node) probeClaudeVersion(ctx context.Context) (version string, missing bool) {
	ctx, cancel := context.WithTimeout(ctx, claudeProbeTimeout)
	defer cancel()
	cmd, err := n.launcherCmd(ctx, "claude", "", "--version")
	if err != nil {
		return "", false
	}
	out, err := cmd.Output()
	version, missing = claudeProbeResult(out, err, ctx.Err() != nil)
	if version != "" {
		n.claudeV.set(version)
	} else if missing {
		n.claudeV.clear()
	}
	return version, missing
}

// claudeProbeResult reads claudeProbe's run: its stdout, its error, and whether its time ran out.
func claudeProbeResult(out []byte, err error, timedOut bool) (version string, missing bool) {
	if err == nil {
		return parseClaudeVersion(string(out)), false
	}
	var ee *exec.ExitError
	if timedOut || !errors.As(err, &ee) {
		return "", false // killed, or the shell did not start: nothing said about claude
	}
	lines := strings.Split(string(out)+"\n"+string(ee.Stderr), "\n")
	return "", missingFrom("claude", lines, ee.ExitCode() == 127) == proto.CodeClaudeMissing
}

// parseClaudeVersion takes the version out of `claude --version` run in an interactive shell, whose ~/.zshrc may
// print first (oh-my-zsh warnings, a machine's welcome banner, a terminal's shell-integration escapes on the same
// line): the last line that is one once escape sequences are removed.
func parseClaudeVersion(out string) string {
	lines := strings.Split(strings.TrimSpace(terminalEscapes.ReplaceAllString(out, "")), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if m := claudeVersionLine.FindStringSubmatch(lines[i]); m != nil {
			return m[1]
		}
	}
	return ""
}

// terminalEscapes are OSC (ESC ] … BEL or ESC \\, e.g. iTerm2's shell integration) and CSI (colors) sequences.
var terminalEscapes = lazyre.New(`\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b\[[0-9;?]*[A-Za-z]`)

var claudeVersionLine = lazyre.New(`^\s*v?(\d+\.\d+\.\d+\S*)\s*(\(Claude Code\))?\s*$`)

// interactiveShell is the shell a launcher runs in interactively, so its rc file defines the launcher function:
// loginShellProgram. On Windows that is Git Bash, never a bare bash, which is WSL there (a claude handed to WSL found
// no Claude Code and exited, and the assistant stayed silent, #1994); without Git Bash it says so.
func interactiveShell() (string, error) {
	if sh := loginShellProgram(); sh != "" {
		return sh, nil
	}
	return "", errors.New("这台电脑上没有 Git Bash（Git for Windows）：Claude Code 在 Windows 上也要它，装上后再试")
}

// loginShell runs a command in an interactive zsh so ~/.zshrc functions and PATH are available (loginShellProgram:
// bash without zsh, Git Bash on Windows).
func loginShell(ctx context.Context, script string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, loginShellProgram(), "-ic", script)
	cmd.Stdin = nil
	return cmd
}

func marshalJSON(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }

// writeFileAtomic replaces path whole with b (writeAtomic).
func writeFileAtomic(path string, b []byte) error { return writeAtomic(path, bytes.NewReader(b)) }

// writeAtomic replaces path whole with what r reads: a reader sees the old file or the new one. The new one is written
// to a temp file of its own in the same folder (0600), so two writers of one path do not share it and the rename never
// crosses file systems.
func writeAtomic(path string, r io.Reader) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func shellQuote(s string) string { return shellcmd.Quote(s) }

// herdrVersion is the herdr host's version ("" without one): node.info's herdr_version.
func (n *Node) herdrVersion(ctx context.Context) string {
	if h := n.hosts.Get(host.Herdr); h != nil {
		return h.Version(ctx)
	}
	return ""
}

// capabilities is what this node announces: the shared list, the external launcher inventory when it has one, and
// resume only from a resident node (attach_resume.go).
func (n *Node) capabilities() []string {
	capabilities := slices.Clone(nodeproto.Announced)
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		capabilities = append(capabilities, mcpbroker.Capability)
	}
	if androidmcp.Supported() {
		capabilities = append(capabilities, androidmcp.Capability)
	}
	if n.external != nil {
		capabilities = append(capabilities, nodeproto.ExternalLauncherInventory)
	}
	if n.resumeWindow > 0 { // a resident node's only (attach_resume.go)
		capabilities = append(capabilities, nodeproto.NodeResume)
	}
	if n.updater != nil && ResidentHandoverSupported {
		capabilities = append(capabilities, nodeproto.NodeUpdateStage)
		if n.reload != nil {
			capabilities = append(capabilities, nodeproto.ManagerDrain)
		}
	}
	if n.conditions != nil && n.conditions.Configured(nodeproto.DeliveryLinkCommand) {
		capabilities = append(capabilities, nodeproto.ConditionDeliveryLink)
	}
	return capabilities
}
