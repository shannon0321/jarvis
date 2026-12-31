package assistant

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/assistant/a2aproject"
	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentsdisplay"
	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/bricks"
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/conditions"
	"github.com/shannon0321/jarvis/server/internal/assistant/continuity"
	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistant/decisions"
	"github.com/shannon0321/jarvis/server/internal/assistant/dispatchguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/execution"
	"github.com/shannon0321/jarvis/server/internal/assistant/follow"
	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxconsumers"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/lifecycle"
	"github.com/shannon0321/jarvis/server/internal/assistant/machineexec"
	"github.com/shannon0321/jarvis/server/internal/assistant/mcpsources"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/owner"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/peera2a"
	"github.com/shannon0321/jarvis/server/internal/assistant/preempt"
	"github.com/shannon0321/jarvis/server/internal/assistant/quietturn"
	"github.com/shannon0321/jarvis/server/internal/assistant/reactions"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistant/references"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/roomlink"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/rowsync"
	"github.com/shannon0321/jarvis/server/internal/assistant/rulefiles"
	"github.com/shannon0321/jarvis/server/internal/assistant/saved"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/briefing"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessionoverview"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessionread"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings/modelconfig"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/tasks"
	"github.com/shannon0321/jarvis/server/internal/assistant/terminalwait"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/events"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/reminders"
	"github.com/shannon0321/jarvis/server/internal/assistant/todo/repolinks"
	"github.com/shannon0321/jarvis/server/internal/assistant/todoread"
	"github.com/shannon0321/jarvis/server/internal/assistant/tooldocs"
	"github.com/shannon0321/jarvis/server/internal/assistant/tooluse"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistant/uiprefs"
	"github.com/shannon0321/jarvis/server/internal/assistant/viewmemo"
	"github.com/shannon0321/jarvis/server/internal/assistant/waitreport"
	"github.com/shannon0321/jarvis/server/internal/assistant/wiring"
	"github.com/shannon0321/jarvis/server/internal/assistant/workspaces"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/keylock"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prefixobs"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/remoteimage"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

// Options are what a Service runs with.
type Options struct {
	Hub Hub
	// KnowledgeStore supplies the Manager checkout. Defaults to the local runtime store.
	KnowledgeStore *engine.Engine
	// Store is read on every use: nil, or a func returning nil, means no database (unit tests); the state then lives
	// in memory only.
	Store func() Store
	Logf  func(format string, args ...any)
	// Devices is the manager's own connections to the computers: with them, what comes from the nodes is its own
	// (fleet.go); nil (unit tests): no fleet.
	Devices Devices
	// Trust says which computers wait to be confirmed (machine_trust.go): the devices, from the hub's handover; nil
	// (unit tests): none.
	Trust MachineTrust
	// AgentDirs keeps each computer's hidden Agent folders (hidden_agent_dirs.go): the devices; nil: nothing hidden.
	AgentDirs AgentDirs
	// SecretKey is the path of the key the model providers' keys are sealed with (the manager's own secret.key,
	// models_launchers.go); "" makes one for this run only (tests).
	SecretKey string
	// Build is this manager's version, kept with what the north star records (north_star.go); "" in tests.
	Build string
	// ID is the manager this assistant is ("" and assistantwire.AssistantID: the built-in one). Its directories on a
	// computer are named after it (identity.AssistantDirName).
	ID string
	// RepositoryConfig is this manager's operator configuration file. Only its
	// explicit repository_trusted_targets can opt private destinations in.
	RepositoryConfig string
	// RemoteImageCache is where the remote image route keeps the pictures it fetched (remote_image.go; a cache the
	// directory of which may be deleted at any time); "" keeps them in no file (tests).
	RemoteImageCache string
	LauncherModels   *modelcatalog.Cache
	Secrets          SecretPort
	MachineControls  MachineControlPort
	Wiring           WiringSourcePort
	AuthRelay        AuthRelayPort
	// RoomClock is the shared chats' time, and RoomEgress adjusts the guard of their calls to colleagues' hubs; nil:
	// the wall clock, and the guard as it is. Tests drive a clock of their own and reach their own servers.
	RoomClock  rooms.Clock
	RoomEgress func(egressguard.Options) egressguard.Options
}

// Service is the assistant. It implements Handler.
type Service struct {
	conditions        *conditions.Domain
	conversation      *conversation.Domain
	decisions         *decisions.Domain
	rollover          *rollover.Domain
	peerA2A           *peera2a.Domain
	reactions         *reactions.Domain
	rooms             *rooms.Domain     // the chats shared with colleagues
	roomAgent         *roomagent.Domain // the assistant in them
	roomRuns          sync.WaitGroup    // what the chats run in the background
	roomTime          roomagent.Clock   // the assistant's time in the chats; nil: the wall clock, tests replace it
	ownerInputs       ownerfence.Book
	lifecycle         *lifecycle.Domain
	lifecycleHooks    *hookengine.Engine
	continuity        *continuity.Domain
	told              *continuity.Memory
	logical           logicalDeviceState
	agents            *agents.Domain
	knowledge         *knowledge.Domain
	agentsDisplay     *agentsdisplay.Domain
	history           conversationHistoryBook
	transcriptHistory *history.Domain
	// agentDirs keeps each computer's hidden Agent folders (hidden_agent_dirs.go); nil: none.
	agentDirs AgentDirs
	// remoteImages fetches the pictures replies name by address for the apps (remote_image.go).
	remoteImages *remoteimage.Fetcher
	// channelPicture fetches an answer's pictures for a channel that sends them (channels_images.go): remoteImages.Get,
	// a fake in tests.
	channelPicture func(ctx context.Context, caller, rawURL string, size int) (*remoteimage.Image, error)
	// extTr are the extensions' transcription jobs running now (extension_transcribe.go).
	extTr extTranscriptions
	// id is Options.ID: the manager this assistant is.
	id               string
	repositoriesMu   sync.Mutex
	repositoryConfig string
	repositoryCheck  func(context.Context, repository.Identity) error // tests only; production uses the guarded checker

	// repoExt is the extensions' repository providers (SetExtensions; repository_providers.go); nil: none.
	repoExt repository.Extensions
	// repoStarted is closed once repoExt lists its providers (its manager has started); nil: it always does.
	repoStarted      <-chan struct{}
	todoRepositories *repolinks.Domain
	todoReminders    *reminders.Domain
	// build is Options.Build.
	build string
	// northStarOn: the north star's recording start is saved (north_star.go).
	northStarOn atomic.Bool
	// nodeAnswering: the computers' requests being answered now, but the ones that wait on a person (idle.go).
	nodeAnswering atomic.Int64
	// taskStarting counts queued and running task starts through linking or failure bookkeeping (idle.go).
	taskStarting atomic.Int64
	// mcpChanges wakes tool discovery when task membership or leader rights change.
	mcpChanges mcpToolChanges
	// ext is the extensions' tools in this process (extensions.go SetExtensions); nil: none (tests).
	ext           ExtensionPort
	controls      MachineControlPort
	wiringSources WiringSourcePort
	authRelay     AuthRelayPort
	// extOwners keeps the extensions the user marked as their own for the profile (extension_trust.go).
	extOwners extensionOwnerCache
	// startDefaultsFor answers a task start's defaults from the extension layer (start_defaults.go); nil: no defaults.
	startDefaultsFor func(ctx context.Context, facts StartFacts) (StartDefaults, bool, error)
	// startCandidates lists the presets a start-defaults rule can pick on a machine (start_candidates.go); nil: the
	// built-in model-profile source. A dynamic candidates source is injected here without touching matching or retries.
	startCandidates startCandidateSource
	// refs is the provider extensions' values for launcher keys that are references (launcher_secrets.go); nil: none.
	refs SecretPort
	// trans reaches the transcription contributions (meeting_transcribe_ext.go): the extensions' when they offer it
	// (SetExtensions); nil: none (tests).
	trans              transcribers
	transcriptionReady transcriptionReadiness
	// heard is told when the owner speaks in a conversation (extensions.go ownerHeard): the extensions' when they
	// listen; nil: none.
	heard ownerHeard
	// humanSent: the messages a person's own app sent, as the hub vouched (secret_handoff.go).
	humanSent      humanSends
	storeApprovals storeApprovals

	hub         Hub
	store       func() Store
	entriesDial func(context.Context, any) ([]byte, error)
	// trustSrc is Options.Trust.
	trustSrc MachineTrust
	logf     func(format string, args ...any)
	// runRetry is how long after a failed run the retry goes (0: schedule.RunRetryDelay; tests shorten it).
	runRetry time.Duration
	// turnPoll is how often a run's watcher reads its turn (0: turnPollInterval; tests shorten it).
	turnPoll time.Duration
	// taskRetry is how long a task waits before its one retry after a dropped link (0: taskStartRetryDelay; tests
	// shorten it).
	taskRetry time.Duration
	// continuePolled, when set (tests), is told each time a sent "Continue"'s guard begins its next read of the agent
	// (n from 1), after it handled the read before: a test waits on the guard with it (continueTask).
	continuePolled func(n int)
	// superviseTimes are how supervision messages gather and space out (zero fields: the package's; tests shorten
	// them, supervise_signals.go superviseTimings).
	superviseTimes superviseTimings
	agentReach     agentReachPolicy

	mux    *http.ServeMux
	routes []string

	// prepared is what this hub last gave a machine's node for a directory (key: machine id NUL directory), the
	// standing rules and plugin skills, by prepareSpaceIf; refreshInstructions gives again what differs.
	prepareLocks cardLocks
	// ruleFiles keeps what each directory's node was given and, for a directory with a live conversation, the About me
	// and reply language its files say (rulefiles).
	ruleFiles *rulefiles.Book
	prefix    *prefixobs.Recorder
	// digests keeps what each conversation was told by supervision messages.

	epoch string
	// born is when this manager started.
	born  time.Time
	pubMu sync.Mutex
	seq   uint64

	startingAssistants assistantStarts // machine_privacy.go

	// running is Run's context: it ends when the service stops (runCtx).
	running atomic.Pointer[context.Context]

	// interrupts: the interrupted receipts re-sent when their tasks change (interruptions.go).
	interrupts interruptBook

	titles       titleBook       // titles.go
	agentNames   agentNamingBook // agent_naming.go
	runFloors    runFloorBook    // models_run.go: how fast a launcher's runs can be
	settingsTool *settings.Domain[Settings]
	modelConfig  *modelconfig.Domain
	// toolPolicy is persona_settings' tool_policy and policies the compiled policy in force (tool_loading.go).
	toolPolicy *bricks.Domain
	mcpSources *mcpsources.Domain
	// hookRules is persona_settings' hooks and the stored rules the lifecycle hooks run (extensions.go).
	hookRules *bricks.Hooks
	// legoBundle is persona_settings' lego_bundle; roles are the derived roles sessions were born with (fleet_tools.go).
	legoBundle     *bricks.Bundle
	roles          *sessioncap.Assignments
	toolDocs       *tooldocs.Store
	policies       sessioncap.Compiled
	wiringTrace    *wiring.Trace         // what this manager saw since it started, for Settings › Wiring
	pauses         pauseBook             // the owner's hook pauses as last read (extensions.go)
	guard          *dispatchguard.Domain // assistant/dispatchguard
	main           mainBook              // start.go
	archived       archiveBook           // conversations.go
	origins        originBook            // origins.go
	guests         guestBook             // guest.go
	relays         relayBook             // conversations.go
	chatReplies    chatReplyBook         // chat_reply.go: what conversations that wrote as the user were told of the chats
	undelivered    undeliveredBook       // undelivered.go: the owner's messages that could not go in
	avail          availBook             // availability.go
	quiet          quietBook             // quiet.go
	taskWorkflow   *tasks.Domain
	supervise      superviseBook     // supervise_signals.go
	deliveryProbes deliveryProbeBook // supervise_review_delivery.go
	turns          *quietturn.Book   // supervision batches and push holds (supervise_finish.go)
	preempt        preempt.Book      // owner_preempt.go
	turnCtx        turnctx.Book      // what started each conversation's turn (assistant/turnctx)
	causal         *causality.Domain
	tbriefs        taskBriefBook // task_brief.go

	supervisionFlow *supervision.Domain

	execResults machineexec.Results
	readViews   readview.Book
	todoReads   todoread.ReadTracker // todo_tools.go

	deletedConversations conversationDeleteBook // conversation_delete.go
	convSpaces           convSpaceBook          // conversation_space.go
	trackReg             trackRegistry          // track_registry.go
	spaceFill            spaceBackfill          // conversation_space_backfill.go
	conversationWrites   sync.RWMutex
	agentInputs          keylock.Map[[2]string] // serializes Agent input against cancellation and archiving

	modelPicks modelPickBook // model_pick.go
	// briefsOptional: task_plan takes a task without done_when. Only the tests of
	// what a plan does once it exists set it; the hub never does.
	briefsOptional bool
	reports        reportBook // reports.go
	upReports      reportRate // agent_control.go: report_to_supervisor
	execution      *execution.Domain
	follows        *follow.Domain
	dispatch       dispatchBook  // admission limit for a2a_create
	admission      admissionBook // admission.go: execution-agent resource and direction gate
	taskParentMu   sync.Mutex    // parent creation for competing task tool calls
	adoptMu        sync.Mutex    // tasks_agent.go: one named Agent takes a seat at a time
	queueWake      chan struct{} // task_queue.go: a pass over the queued starts is wanted
	accept         acceptBook    // acceptance.go
	pushQuiet      quietSwitch   // push_quiet.go: the hub's low-distraction switch as last read

	acceptanceFetcher acceptance.Channels
	issueForge        issueStateForge

	taskActions cardLocks // one answer, review or withdrawal of a task at a time: taken before accept.mu and todos.mu
	// ownerVerifiesAll: every deployed task asks the owner to verify, not only the big ones (ownerVerifies; tests).
	ownerVerifiesAll         bool
	brief                    *briefing.Book[*briefFacts]
	reporters                reporterBook       // reporters.go
	sched                    *schedule.Domain   // schedule.go
	schedAgent               *schedagent.Domain // schedagent_domain.go: direct coding-Agent scheduled execution
	delayedMu                sync.Mutex         // delayed_waits.go: one local writer to the durable wait backlog
	delayedRecoveryMu        sync.Mutex         // one restore pass; tracks entries already armed by this incarnation
	delayedReceiptsRecovered bool               // initial receipt-claim requeue has completed for this incarnation
	tasks                    tasksState         // tasks.go
	// deadlineSweeping: a sweep of the decisions past their deadline is running (decision_deadline.go).
	deadlineSweeping atomic.Bool
	askTodos         askTodoBook       // ask_todo.go: the questions nobody answered, now to-dos
	askLaters        askLaterBook      // ask_later.go: the questions asked without waiting, still out
	approvals        approvalBook      // approval_clarify.go: clarified prepared approvals and their result delivery
	detached         detachedGrantBook // approval_detached.go: one-time continuation grants for command gates
	todos            todoRuntime       // todos.go
	work             workBook          // agents_work.go: the Agents business
	reply            replyBook         // agents_reply.go: the reminders of questions left unanswered
	chans            channelsBook      // channels.go
	tevents          *events.Domain    // todo_events.go: what the extensions are told of the todos
	rows             *rowsync.Domain   // the lists' changed rows on their way to the hub (todos.go)
	tpush            todosPush         // todos.go: the {"type":"todos"} waiting for the rest of its write
	tview            todoViewBook      // todo_view_push.go: what the apps were told each to-do is filed under
	fleetUp          atomic.Bool       // briefing.go: FleetUp has read the pending cards
	inbox            *inbox.Domain
	consumers        *inboxconsumers.Domain // what handles the Inbox's new items (inbox_api.go)
	workspaces       *workspaces.Domain     // assistant/workspaces: workspace discovery
	viewMemo         *viewmemo.Domain       // assistant/viewmemo: encoded cards for the feed snapshot

	devs          Devices            // the computers (devices.go); nil: no fleet
	mcpWaits      *waitreport.Domain // assistant/waitreport: live opted-in mcp.call wait reporters
	agentArchives agentArchiveBook
	orphans       orphanBook      // tasks_orphan.go: the open to-dos nobody works on
	agentNative   agentNativeBook // the tools' own archives (agent_archive_native.go)
	fleet         fleetBook       // what comes from the nodes (fleet.go)
	sessionReads  *sessionread.Book
	askUp         askroute.Book // cards that reached the user through an escalation (ask_route.go), kept over a restart
	// fleetEnded, when set, sees every card's end the channels are told (tests).
	fleetEnded func(ix proto.Interaction, r *proto.Resolution)
	// ixResolved, when set, sees every answered card the assistant is told of (tests).
	ixResolved func(InteractionResolved)
	models     modelsState // models.go: the model configuration
	catalog    *models.Domain
	trust      trustBook     // machine_trust.go: the computers waiting to be confirmed
	ready      readinessBook // readiness.go: the main conversation's readiness
	recovery   *recovery.Domain

	// pieceWriteHook, when set, runs as a write of part_of/after (editTodo, insertTodo) has passed its caller's check
	// and is about to take the Todo write order (tests: two writes held there both passed against the same graph).
	pieceWriteHook func(id string)
	// editWriteHook, when set, runs as any edit (editTodo) is about to take todos.writing, after pieceWriteHook: tests
	// use it to change the to-do in between (a DELETE racing the edit).
	editWriteHook func(id string)
	// acceptSweepHook, when set, runs in the acceptance sweeps' unlocked window, after a todo is read (tests).
	acceptSweepHook func(id string)
	// sendsSettleHook, when set, runs in sendsSettle once the task is opened again, before the turn held for it is
	// taken up (tests).
	sendsSettleHook func()
	// askRetryHook, when set, runs as the asks route's Retry has found the failed start its ask names, before the start
	// reads the to-do again (tests: the to-do reopens or fails anew in between).
	askRetryHook func(id string)
	// sessionsSeen, when set, sees every machine's list SessionsChanged is handed (tests).
	sessionsSeen func(DeviceSessions)

	uiPrefs *uiprefs.Domain // Overview's arrangement and the browser preferences every app follows
	owner   *owner.Domain   // the owner's name, photo and colour
	// rulesDue wakes instructionsLoop before its next tick: a name the standing rules say changed.
	rulesDue chan struct{}
	// savedPrompts: the saved prompts persona_settings reads and changes (saved/prompts_api.go)
	savedPrompts *saved.Prompts
	terminals    *terminalwait.Domain // the personad tty-exec terminals that wait for the owner, on every computer
	// toolUse records the assistant's conversations' tool calls: usage per runtime (tool_use.go).
	toolUse *tooluse.Book
	// runtimeOfCalls caches callerRuntime.
	runtimeOfCalls runtimeCache
}

var _ Handler = (*Service)(nil)

// storeOf reads the store as the narrow interface T a caller declares; nil when it is not one (no database).
func storeOf[T any](s *Service) func() T { return func() T { st, _ := s.store().(T); return st } }

// New makes the assistant; nothing runs until the hub calls it.
func New(o Options) *Service {
	s := &Service{agentReach: agentReachPolicy{attempts: 3, backoff: 300 * time.Millisecond, max: 2 * time.Second},
		acceptanceFetcher: acceptance.HTTP{}, hub: o.Hub, store: o.Store, logf: o.Logf, mux: http.NewServeMux(), epoch: randomHex(8), tasks: newTasksState(), born: time.Now(), rulesDue: make(chan struct{}, 1),
		devs: o.Devices, trustSrc: o.Trust, agentDirs: o.AgentDirs, id: o.ID, build: o.Build, repositoryConfig: o.RepositoryConfig,
		wiringTrace: wiring.NewTrace(scheduleClock{}), refs: o.Secrets, controls: o.MachineControls, wiringSources: o.Wiring, authRelay: o.AuthRelay}
	s.models.picker = o.LauncherModels
	s.remoteImages = remoteimage.New(remoteimage.Options{CacheDir: o.RemoteImageCache, Logf: o.Logf, DoH: s.remoteImageDoH})
	if s.store == nil {
		s.store = func() Store { return nil }
	}
	if _, ok := s.store().(logicalConversationStore); ok && s.devs != nil {
		s.devs = &logicalDevices{Devices: s.devs, s: s}
	}
	if s.logf == nil {
		s.logf = func(string, ...any) {}
	}
	s.causal = causality.New(causality.Dependencies{Store: storeOf[causality.Store](s), Clock: time.Now})
	s.guard = dispatchguard.New(dispatchguard.Dependencies{Store: storeOf[dispatchguard.Store](s), Clock: time.Now, Logf: s.logf})
	s.viewMemo = viewmemo.New(viewmemo.Dependencies{Store: storeOf[viewmemo.Store](s)})
	s.mcpWaits = waitreport.New(waitreport.Dependencies{Notifier: func() waitreport.Notifier {
		n, _ := s.physicalDevices().(waitreport.Notifier)
		return n
	}})
	s.workspaces = workspaces.New(workspaces.Dependencies{
		Store: storeOf[workspaces.SnapshotStore](s),
		Machines: func() []workspaces.Machine {
			if s.devs == nil {
				return nil
			}
			list := s.devs.List()
			out := make([]workspaces.Machine, 0, len(list))
			for _, d := range list {
				out = append(out, workspaces.Machine{ID: d.ID, Online: d.Online})
			}
			return out
		},
		HasMachine:    func(id string) bool { return s.devs != nil && s.devs.Has(id) },
		Canonical:     s.canonical,
		NodeCall:      s.nodeCall,
		SessionsWhere: s.nodeSessionsWhere,
		RequestLang:   s.requestLang,
		Clock:         time.Now,
	})
	s.consumers = s.newInboxConsumers() // the Inbox takes them
	s.inbox = s.newInboxDomain(inboxClock{})
	s.chans.domain = s.newChannelDomain()
	credentials, _ := o.Hub.(peera2a.Credentials)
	s.peerA2A = peera2a.New(peera2a.Dependencies{Control: peera2a.Control{Credentials: credentials, Current: s.connectionCaller, Present: s.presentConnection, Signal: func() { s.conditions.Signal() }}, Store: storeOf[peera2a.Store](s), Router: func() peera2a.Router { return s.decisions },
		Inbox: s.inboxView(), HubBase: s.webBase, Sealer: func() peera2a.Sealer { return s.models.secret }, PairingChanged: s.todosPushSoon, Logf: s.logf,
		Hooks: peerHooks{s}})
	s.peerA2A.RegisterRoutes(s.handle) // external A2A peers: news back through the decisions' delivery and the Inbox view
	s.reactions = reactions.New(storeOf[reactions.Store](s), s.reactionsChanged)
	s.reactions.Register(s.handle, ownerOnly)
	s.rooms = s.newRooms(o)
	a2aproject.New(a2aproject.Dependencies{Store: storeOf[a2aproject.Store](s), Logf: s.logf}).RegisterRoutes(s.handle)
	references.New(references.Dependencies{Store: storeOf[references.Store](s), Source: refSource{s}, Logf: s.logf}).RegisterRoutes(s.handle)
	s.agents = s.newAgentsDomain()
	s.taskWorkflow = s.newTaskDomain()
	s.conditions = conditions.New(conditions.Dependencies{Local: s.peerA2A.ObserveConnections, Store: storeOf[conditions.Store](s), Host: conditionHost{s}, Logf: s.logf})
	s.conditions.RegisterRoutes(s.handle)
	s.decisions = s.newDecisionsDomain()
	s.rows = s.newRowSync()
	s.supervisionFlow = s.newSupervisionDomain()
	s.rollover = s.newRolloverDomain()
	s.logical.wake = s.wakeLogical
	s.logical.send = s.sendReservedInput
	s.relays.rollover = s.rollover
	s.conversation = s.newConversationDomain()
	s.continuity, s.told = s.newContinuity()
	s.execution = execution.New(time.Now)
	s.queueWake = make(chan struct{}, 1)
	s.follows = follow.New(func(ctx context.Context, machine, session string, on bool) error {
		return s.devs.Follow(ctx, machine, session, on)
	})
	execution.RegisterRoutes(s.handle, fullRole, s.resumeExecution)
	s.sessionReads = s.newSessionReadBook()
	s.transcriptHistory = s.newHistoryDomain(o.Hub, o.Devices)
	s.prefix = prefixobs.New(time.Now, s.logf)
	s.ruleFiles = rulefiles.New(rulefiles.Dependencies{Store: func() rulefiles.Store { return s.store() }, Logf: s.logf, Alive: func(ctx context.Context, machine, session string) (exists, cached bool) {
		if s.isArchived(session) {
			return false, false
		}
		c, ok, err := s.sessionNow(ctx, machine, session) // a node that cannot answer leaves it alive
		return err != nil || ok && !c.Archived, (err != nil || rulefiles.Cached(c, time.Now())) && s.switchPhase(machine, session) != "preparing"
	}, Fresh: func(machine, session string) bool { return s.switchPhase(machine, session) == "active" }})
	s.turns = s.newQuietTurns()
	s.askUp.Attach(func() askroute.Store { return s.store() }, s.logf)
	s.ownerInputs.Redactor(ownerWords)
	s.ownerInputs.SetOpenTask(func(r ownerfence.Ref) bool { return s.activeTodoOf(r.Machine, r.Session) != "" })
	s.schedAgent = s.newSchedAgentDomain()
	s.sched = schedule.New(s.scheduleDependencies())
	s.brief = briefing.New[*briefFacts](scheduleClock{})
	s.knowledge = knowledge.New(knowledge.Dependencies{Store: o.KnowledgeStore, HTTP: identity.Getenv("PERSONA_KNOWLEDGE_MCP") == "1",
		Records: ownerRecords{s}, Lines: ruleLines{s}, Memory: knowledgeMemory{s}, Lang: s.lang, Logf: s.logf})
	s.knowledge.Register(s.handle, userOnly)
	s.hookRules = s.newHookRules()
	s.wireLifecycleHooks(nil)
	s.lifecycle = s.newLifecycleDomain()
	s.lifecycle.Register(s.handle)
	// The kept old keys too while a rotation keeps them (keyrotate).
	s.models.secret = secretkey.NewWithFallback(o.SecretKey)
	s.catalog = s.newModelsDomain()
	s.modelConfig = s.newModelConfig()
	s.recovery = s.newRecovery() // settings_tool.go: the main conversation's last known good setup and probation
	s.logicalSwitchRoutes()
	s.modelPickRoutes()
	s.agentArchiveRoutes()
	s.alwaysRoutes()
	s.undeliveredRoutes()
	s.profileRoutes()
	s.readinessRoutes()
	s.startRoutes()
	s.skillRoutes()
	s.scheduleRoutes()
	savedHost := saved.Host{Store: func() any { return s.store() }, Event: s.event, Handle: s.handle, Full: fullRole, BodyErr: writeBodyErr}
	s.savedPrompts = saved.NewPrompts(savedHost)
	s.toolPolicy = s.newToolPolicy()
	s.mcpSources = s.newMCPSources()
	s.legoBundle = s.newLegoBundle()
	s.roles = sessioncap.NewAssignments(storeOf[sessioncap.RoleStore](s))
	s.toolDocs = tooldocs.New(tooldocs.Options{LocalDir: filepath.Join(identity.HomeDir(), "tool_docs")})
	s.settingsTool = s.newSettingsTool()
	s.toolUse = s.newToolUse()
	saved.Register(savedHost)
	todoOf := func(ctx context.Context, m, id string) (string, string) {
		t, _ := s.todoOfSession(ctx, m, id)
		return t.ID, t.Title
	}
	s.terminals = terminalwait.New(terminalwait.Dependencies{MachineName: s.machineName, TodoOf: todoOf, Event: s.event, Handle: s.handle, Full: fullRole})
	s.resourceRoutes()
	s.todoRepositories = s.newTodoRepositories()
	s.tevents = s.newTodoEvents()
	s.todoReminders = s.newTodoReminders()
	s.repositoryRoutes()
	s.taskRoutes()
	s.viewActionRoutes()
	s.briefRoutes()
	s.todoRoutes()
	s.agentRoutes()
	s.handle("GET /api/v1/sessions/{mid}/{sid}/overview/background", sessionoverview.New(sessionoverview.Dependencies{Session: s.session, Read: s.call, Available: s.conversationAvailable, Now: time.Now}))
	s.workspaces.RegisterRoutes(s.handle)
	s.uiPrefs = uiprefs.New(uiprefs.Dependencies{Store: storeOf[uiprefs.Store](s), Event: s.event, Handle: s.handle, Full: fullRole})
	s.owner = s.newOwnerDomain()
	s.channelRoutes()
	s.inboxRoutes()
	s.newWiring().RegisterRoutes(s.handle)
	s.modelConfigRoutes()
	s.launcherRoutes()
	s.machineLauncherRoutes()
	s.launcherQuotaRoutes()
	s.providerProbeRoutes()
	s.providerCatalogRoutes()
	s.launcherImportRoutes()
	s.launcherHealthRoutes()
	s.remoteImageRoutes()
	return s
}

func (s *Service) reactionsChanged() { s.rows.Changed(proto.RowsReaction) }

// newRooms are the chats shared with colleagues (assistant/rooms) and the assistant in them (rooms/roomagent). The
// connection between hubs gives Me, Call and Revoke.
func (s *Service) newRooms(o Options) *rooms.Domain {
	s.roomAgent = s.newRoomAgent()
	link := roomlink.New(roomlink.Dependencies{Egress: o.RoomEgress})
	d := rooms.New(rooms.Dependencies{
		Store: func() rooms.Store {
			if st, ok := roomstore.Of(s.store()); ok {
				return st
			}
			return nil
		},
		// The connection between hubs.
		Me: s.roomProfile,
		Call: func(ctx context.Context, to rooms.Link, in assistantwire.RoomSync) (assistantwire.RoomSync, error) {
			out, err := link.Call(ctx, roomlink.To(to), in)
			var refusal *roomlink.Refusal
			if errors.As(err, &refusal) {
				err = &rooms.Failure{Code: refusal.Code, Err: refusal.Err, After: refusal.After}
			}
			return out, err
		},
		Revoke: s.endRoomCredential,
		// The assistant's side of a room.
		CheckResult: func(id string) string {
			t, _ := s.todoNow(id)
			return clip(oneLine(t.DoneReason), 1000)
		},
		IsMain:    s.isMain,
		CheckWait: func(ctx context.Context, session string) error { return s.roomAgent.CheckWait(ctx, session) },
		Unresolved: func(ctx context.Context, session string) {
			s.push(ctx, assistantwire.Notification{Title: i18n.T(s.lang(ctx), "assistant-roomagent.push_subtitle"),
				Body: i18n.T(s.lang(ctx), "assistant-roomagent.unresolved"), SessionID: session,
				DeviceID: s.conversationMachine(ctx, session, ""), Attention: assistantwire.AttentionFYI})
		},
		Finish: func(ctx context.Context, session, room, line, answers string, owner, posted bool) error {
			id := rooms.DeliveryID(room, line, answers)
			cause := roomagent.ExternalCause(id)
			if owner {
				cause = hookwire.CausalContext{RootID: line, Trust: hookwire.TrustOwner}
			}
			return s.roomAgent.Finish(causality.WithContext(ctx, cause), session, room, line, answers, posted)
		},
		Tell:  func(ctx context.Context, t rooms.Turn) (string, error) { return s.roomAgent.Tell(ctx, t) },
		Judge: func(ctx context.Context, l rooms.Draft) rooms.Slip { return s.roomAgent.Judge(ctx, l) },
		Notify: func(ctx context.Context, r rooms.Room, l assistantwire.RoomLine) {
			s.roomAgent.Notify(ctx, r, l)
		},
		Guard: roomGuard,
		ApplyPermissionMode: func(ctx context.Context, session string) error {
			return s.call(ctx, s.conversationMachine(ctx, session, ""), "session.modes", map[string]any{"session_id": session}, nil)
		},
		Where: func(ctx context.Context, session string) string {
			return s.conversationMachine(ctx, session, "")
		},
		Changed: func() {
			s.rows.Changed(proto.RowsRoom)
			s.roomAgent.Changed()
		},
		ReactionsChanged: s.reactionsChanged,
		Spawn:            s.spawnRoom,
		Manager:          cmp.Or(s.id, assistantwire.AssistantID),
		Sealer:           roomSealer{s},
		Clock:            o.RoomClock,
		Logf:             s.logf,
	})
	d.Register(s.handle, ownerOnly)
	return d
}

func (s *Service) newRoomAgent() *roomagent.Domain {
	return roomagent.New(roomagent.Dependencies{
		Rooms:         func() roomagent.Rooms { return s.rooms },
		Conversations: roomConversations{s}, Todos: roomTodos{s},
		Observe: func(ctx context.Context, session, room string, seq int64, line string) {
			if s.isMain(ctx, session) {
				s.rooms.Observe(session, room, seq, line)
			}
		},
		PublicTurn: s.publicRoomTurn,
		Page: func(ctx context.Context, session string, before int) ([]proto.Item, bool, error) {
			var res struct {
				Items []proto.Item `json:"items"`
				More  bool         `json:"has_more"`
			}
			// A cached page can cover the final step but omit its silent
			// reply. Reconcile the delivery against the native transcript.
			params := map[string]any{"session_id": session, "turns": 1, "lazy_images": true, "strict_read": true}
			if before != 0 {
				params["before_seq"] = before
			}
			err := s.call(ctx, s.conversationMachine(ctx, session, ""), DeviceSessionItems, params, &res)
			return res.Items, res.More, err
		},
		Rebind: func(session, id string) {
			if t, ok := s.turnCtx.Current(session); ok && t.Running && t.TurnID == "" {
				s.turnCtx.Delivered(session, turnctx.Input{ID: id, Kind: proto.SourceRoom, Origin: turnctx.System})
			}
		},
		Outgoing: s.roomOutgoing, Guard: roomGuard, Decided: s.decidedTurn,
		Card:   func(session string) bool { return s.blockingInteraction("", session) },
		Asked:  func(ctx context.Context) (map[string]bool, error) { return s.decisions.RoomsWaiting(ctx) },
		Checks: s.chatCheckOf, Grants: s.grantsAnswer,
		Model:    func() roomagent.Model { return lookModel{s} },
		Push:     s.push,
		Machine:  func(ctx context.Context, session string) string { return s.conversationMachine(ctx, session, "") },
		Lang:     s.lang,
		Location: s.location,
		Clock:    s.roomTime,
		Spawn:    s.spawnRoom,
		Logf:     s.logf,
	})
}

// chatCheckOf identifies a worker whose active assignment follows this room’s permission policy.
func (s *Service) chatCheckOf(agent string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	on := func(t *Todo) bool {
		return t.RoomID != "" && (t.ID == agent || slices.ContainsFunc(t.Agents, func(a TodoAgent) bool {
			return a.SessionID == agent && a.ReleasedAt == nil && a.DismissedAt == nil
		}))
	}
	for _, t := range s.openTodos(ctx, on) {
		for _, a := range t.Agents {
			if !a.Active() || agent != t.ID && a.SessionID != agent {
				continue
			}
			c, known := s.session(ctx, a.MachineID, a.SessionID)
			if !known || !s.roomAllowsWorker(ctx, t.RoomID, c) {
				return ""
			}
		}
		return t.RoomID
	}
	return ""
}

// grantsAnswer says that an interaction_answer call lets something run: it allows an approval. A denial and the answer
// to a question do not.
func (s *Service) grantsAnswer(args json.RawMessage) bool {
	var a interactionAnswer
	if json.Unmarshal(args, &a) != nil {
		return false // the tool refuses it
	}
	ix, ok := s.pendingIx(strings.TrimSpace(a.InteractionID))
	if !ok {
		return true // not a card this manager holds: take it for an approval
	}
	if ix.Kind == proto.IxQuestion {
		return false
	}
	decision, err := ownerfence.ApprovalDecision(ix, a.Answers)
	return err != nil || decision != assistantwire.ApprovalDeny
}

// cardWaits tells a shared chat that a card of its conversation opened or closed.
func (s *Service) cardWaits(ix proto.Interaction) {
	if s.chatConversation(context.Background(), ix.SessionID) {
		s.roomAgent.WaitsChanged()
	}
}

// spawnRoom runs what the chats do in the background.
func (s *Service) spawnRoom(fn func()) {
	s.roomRuns.Add(1)
	go func() {
		defer s.roomRuns.Done()
		fn()
	}()
}

// roomGuard is the red line over every text that leaves for a colleague: a password, a key or a private path.
func roomGuard(text string) string { return a2aengine.ScanParts([]a2awire.Part{{Text: &text}}) }

// roomOutgoing puts the words a conversation is about to send into a shared chat to the owner's rules for messages to
// other people's Agents (A2ASend), and answers what to send.
func (s *Service) roomOutgoing(ctx context.Context, session, room, text string) (string, error) {
	machine := s.conversationMachine(ctx, session, "")
	return s.sendA2A(ctx, machine, session, causality.FromContext(ctx),
		hookwire.A2APayload{PeerKind: hookwire.PeerExternal, PeerID: room, Text: text},
		func(rewritten string) bool {
			return strings.TrimSpace(rewritten) != "" && utf8.RuneCountInString(rewritten) <= assistantwire.RoomTextMax
		})
}

// lookModel is the model of the look at the owner's line: the one that judges Inbox messages (manager.json's
// inbox.judge_ai over its ai), else the knowledge base's.
type lookModel struct{ s *Service }

func (m lookModel) Complete(ctx context.Context, system, user string, maxTokens int) (string, error) {
	client := m.s.purposeModelFor("kb", "rooms.look")
	if c := m.s.legacyModelConfig(ctx, "legacy.judge"); c.BaseURL != "" {
		client = m.s.countedClient("kb", "rooms.look", "legacy.judge", c)
	}
	return client.Complete(ctx, system, user, maxTokens)
}

// roomProfile is this side as a colleague in a shared chat sees it: the owner and the assistant by name, the owner's
// team, their shared colour, both photos and the assistant's chosen look.
func (s *Service) roomProfile(ctx context.Context) (assistantwire.RoomProfile, error) {
	o, err := s.owner.Now(ctx)
	h := s.hello(ctx)
	return assistantwire.RoomProfile{Calls: true, Name: o.Name, Assistant: h.AssistantName, Hue: o.Hue, Look: h.AssistantLook, Photo: o.Photo,
		Team: o.Team, AssistantPhoto: o.AssistantPhoto}, err
}

// endRoomCredential has the hub end the credential of the link of a room this side hosts.
func (s *Service) endRoomCredential(ctx context.Context, room string) error {
	h, ok := s.hub.(interface {
		EndScopedCredential(context.Context, string) error
	})
	if !ok {
		return errors.New("this hub connection cannot end a credential")
	}
	return h.EndScopedCredential(ctx, extwire.A2ARoomPrefix+room)
}

// roomSealer seals the rooms' links with the manager's secret key, which is set after the rooms are made.
type roomSealer struct{ s *Service }

func (r roomSealer) Seal(plain string) (string, error)  { return r.s.sealKey(plain) }
func (r roomSealer) Open(sealed string) (string, error) { return r.s.openKey(sealed) }

// ownerOnly lets only the owner's own devices call fn.
func ownerOnly(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if userOnly(w, r) {
			fn(w, r)
		}
	}
}

// handle adds one of the routes the hub relays.
func (s *Service) handle(pattern string, fn http.HandlerFunc) {
	s.routes = append(s.routes, pattern)
	if _, path, _ := strings.Cut(pattern, " "); strings.HasPrefix(path, "/api/v1/todos/{id}") {
		fn = s.todoScoped(fn) // what an extension is not shown of a to-do, at every route of one (todo_scope.go)
	}
	s.mux.HandleFunc(pattern, fn)
}

func (s *Service) Routes() []string { return append([]string(nil), s.routes...) }

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, s.extensionReaderRequest(r))
}

// fullRole: the request came from a device that may do everything (RoleHeader; none: a test's own request).
func fullRole(r *http.Request) bool {
	return assistantwire.FullRole(r)
}

// todoWriter says whether r may change todos: a full device, or an extension token. The hub relays an extension's
// request only to the routes its granted scopes open (extwire.RouteScopes: todos.write), so reaching a todo write
// here already means the extension holds todos.write.
func todoWriter(r *http.Request) bool {
	return fullRole(r) || r.Header.Get(RoleHeader) == roleExtension
}

// runCtx ends when the service stops: Run's context; background before Run (tests).
func (s *Service) runCtx() context.Context {
	if p := s.running.Load(); p != nil {
		return *p
	}
	return context.Background()
}

// hello is the hub's answer to manager.hello (Hub.Hello); an error leaves it empty.
func (s *Service) hello(ctx context.Context) Hello {
	h, err := s.hub.Hello(ctx)
	if err != nil {
		s.logf("assistant: hello: %v", err)
	}
	return h
}

// lang is the user's language (the hub's hello, AGENTS/protocol/i18n.md "Protocol"): what the assistant's own texts for people are
// written in when no request is in front of them (task notices, cards, records in a conversation).
func (s *Service) lang(ctx context.Context) i18n.Lang {
	return i18n.Lang(s.hello(ctx).Locale).Or(i18n.Default)
}

// call is a DeviceCall whose answer is read into out (nil: not read).
func (s *Service) call(ctx context.Context, device, method string, params, out any) error {
	if p, ok := params.(map[string]any); ok {
		if _, err := s.applyChatMode(ctx, method, p); err != nil {
			return beforeNodeWrite(method, err)
		}
	}
	sessionSend := method == DeviceSessionSend || method == DeviceSessionSendOnce
	if p, ok := params.(map[string]any); ok && execution.AdmitsInput(method) {
		if s.executionPaused(device, execution.Target(p)) {
			return beforeNodeWrite(method, &rpc.Error{Code: "execution_paused", Message: i18n.T(s.lang(ctx), "assistant-tasks.execution_paused")})
		}
	}
	if conversationWrite(method) {
		s.conversationWrites.RLock()
		defer s.conversationWrites.RUnlock()
	}
	if method != DeviceSessionGet && method != "session.unwatch" {
		if err := s.conversationParamsAvailable(ctx, device, params); err != nil {
			return beforeNodeWrite(method, err)
		}
	}
	if history.IsReadMethod(method) {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		if result, handled, err := s.logicalCall(ctx, device, method, raw); handled {
			if err != nil || out == nil {
				return err
			}
			return json.Unmarshal(result, out)
		}
		if handled, err := s.publicHistory(ctx, device, method, raw, out); handled {
			return err
		}
		return s.historySource(ctx, device, method, params, out)
	}
	if p, ok := params.(map[string]any); ok && (method == DeviceAssistantSend || sessionSend ||
		method == assistantwire.DeviceAssistantAnswerAgain) {
		id, _ := p["session_id"].(string)
		if id != "" {
			if _, trusted := p["model_source"].(modelhttp.Source); !trusted {
				p["model_source"] = s.conversationModelSource(ctx, device, id)
			}
		}
		if method == DeviceAssistantSend || sessionSend {
			// Initial assistant.send starts and internal session sends do not pass through SendParams.
			newConversation := method == DeviceAssistantSend && id == ""
			startOrigin := ""
			if newConversation {
				startOrigin, _ = p["origin"].(string)
			} else {
				delete(p, "origin") // an existing conversation trusts only the manager's origin book
			}
			origin, originKnown := s.managerOriginDecision(ctx, device, id, startOrigin, newConversation)
			if origin == OriginInbox {
				return beforeNodeWrite(method, &rpc.Error{Code: proto.CodeReadOnly, Message: i18n.T(s.lang(ctx), "rpc-errors.retired_inbox")})
			}
			delete(p, "origin_known")
			if originKnown {
				p["origin_known"] = true
			}
			if origin != "" {
				p["origin"] = origin
			}
			if !originKnown || (origin != "" && origin != OriginTask) || p["is_main"] == true {
				delete(p, devicewire.LegacyTaskExecution)
			}
			if sessionSend {
				cfg := s.settings(ctx)
				if s.nodeTakesAgentSendSettings(device) {
					t, _ := s.openTodoOfAgent(s.canonical(device), id)
					leader, _ := todoSupervisorAgent(t)
					p["tool_role"] = "worker"
					if id != "" && leader.SessionID == id && leader.MachineID == s.canonical(device) {
						p["tool_role"] = "supervisor"
					}
				}
				if id != "" && id == cfg.Main && device == cfg.mainRouteMachine() {
					p["is_main"] = true // internal sends must not restart main on ordinary-chat compaction settings
				}
			}
		}
	}
	roundKind := ""           // the round the message starts, when it is one the owner did not start (owner_preempt.go)
	var turnIn *turnctx.Input // what this send is to the turn it starts or joins (assistant/turnctx)
	if p, ok := params.(map[string]any); ok && (method == DeviceAssistantSend || method == DeviceSessionSend || method == DeviceSessionSendOnce) {
		if text, ok := p["text"].(string); ok {
			source, _ := p["message_source"].(*proto.MessageSource)
			if id, _ := p["session_id"].(string); source != nil && method == DeviceAssistantSend {
				// What the round it starts is spent on (availability.go). Only a source the sender named: a relay
				// without one is noted by deliverRelay, and one read off the text below is not what started it.
				s.availInput(device, id, source.Kind, time.Now())
			}
			if source == nil {
				source = prompts.ItemSource(proto.Item{Role: "user", Kind: proto.KindText, Text: text})
			}
			if source != nil && source.TurnID == "" {
				named := *source // the caller's own stays as it was
				named.TurnID = newTurnID()
				source = &named
			}
			roundKind = preempt.Kind(text, source)
			if source != nil {
				p["message_source"] = source
				p["text"] = prompts.MessageSourceText(text, source)
			}
			in, given := ctx.Value(turnInputKey{}).(turnctx.Input) // a sender that knows better (an owner's start, a quoted relay)
			if !given {
				id := ""
				if source != nil {
					id = source.TurnID
				}
				in = turnctx.OfSend(id, source, text)
			}
			if in.ID == "" {
				in.ID = newTurnID()
			}
			turnIn = &in
		}
	}
	if p, ok := params.(map[string]any); ok && sessionSend {
		if id, _ := p["session_id"].(string); id != "" {
			s.workTold(device, id) // the turn it starts is this manager's doing, not the owner's hand (setup_suggest.go)
		}
	}
	if p, ok := params.(map[string]any); ok && method == DeviceAssistantSend {
		// The node reads a missing is_main as false, and is_main is part of what a process runs: a relay into the main
		// conversation (deliverRelay) without it started that conversation, or restarted it when idle, on the ordinary
		// compaction limits (#3028). Only this manager knows which conversation is main; what a sender set stands.
		if _, set := p["is_main"]; !set {
			id, _ := p["session_id"].(string)
			cfg := s.settings(ctx)
			p["is_main"] = id != "" && cfg.Main == id && cfg.mainRouteMachine() == device
		}
		s.leaveOutRefusedEffort(ctx, device, p)
		if _, set := p["interject_background"]; !set && s.interjectBackground(ctx) {
			p["interject_background"] = true // what the node does with a message that comes while it answers
		}
	}
	if p, ok := params.(map[string]any); ok && (method == DeviceAssistantSend || sessionSend) && p["is_main"] == true {
		p["idle_compaction"] = s.idleCompactionPolicy(ctx)
	}
	if p, ok := params.(map[string]any); ok && (method == DeviceAssistantSend || sessionSend) {
		// The window the main conversation is held to (main_compact_window.go), as sendModel puts it: a start, a relay,
		// and an internal message carry it with is_main.
		if _, set := p["main_compact_window"]; !set && p["is_main"] == true {
			putMainCompactWindow(s.settings(ctx), p)
		}
		// Interactive Claude Code (#10058) is part of what a process runs: each send carries it, or the node
		// restarts a conversation between the two kinds as messages without it come.
		if _, set := p["claude_interactive"]; !set && s.claudeInteractive(ctx) {
			p["claude_interactive"] = true
		}
	}
	if p, ok := params.(map[string]any); ok && startScopeMethods[method] {
		// A Persona-managed provider out of this computer's scope does not run there (models_launchers_scope.go).
		if name, _ := p["launcher"].(string); name != "" {
			scopeMachine := device
			if id, _ := p["session_id"].(string); id != "" {
				scopeMachine = s.logicalExecutionMachine(ctx, device, id)
			}
			if err := s.launcherScopeErr(ctx, scopeMachine, name); err != nil {
				if method == DeviceAssistantSend {
					s.recordManagerSend(device, p, nil, err) // a failed start or resume all the same (north_star.go)
				}
				return beforeNodeWrite(method, err)
			}
		}
	}
	if p, ok := params.(map[string]any); ok && method == DeviceAssistantSend && p[holdPushesParam] != true && p[assistantwire.SupervisionMidTurnParam] != true {
		// A meeting's batch is no one speaking there either: its turn is a side exchange (meeting_turns.go).
		if id, _ := p["session_id"].(string); id != "" && s.supervising(id) {
			s.releasePushes(ctx, id) // something else speaks there: its turns are pushed again (a supervision message holds them anew)
		}
	}
	var round *preempt.Start
	if p, ok := params.(map[string]any); ok && method == DeviceAssistantSend {
		id, _ := p["session_id"].(string)
		round = preempt.Starting(id, roundKind, id != "" && s.seenWorking(device, id))
	}
	taskRoot, taskSpaceHeld := taskSpaceRootFromContext(ctx)
	if taskRoot == "" && (method == DeviceSessionSend || method == deviceTaskStart) {
		if p, ok := params.(map[string]any); ok && (method == DeviceSessionSend || p["resume_session_id"] != nil) {
			taskRoot = s.attachTaskSpaceResume(ctx, device, method, p)
		}
	}
	if taskRoot != "" && !taskSpaceHeld && (method == DeviceSessionSend || method == deviceTaskStart) {
		unlock := s.lockTaskSpace(taskRoot)
		defer unlock()
	}
	params, rulesTold := s.tellRules(ctx, device, method, params)
	raw, err := json.Marshal(params)
	if err != nil {
		return beforeNodeWrite(method, err)
	}
	p := DeviceCall{Device: device, Method: method, Params: raw}
	cctx, cancel, bounded := toolNodeContext(ctx, method) // a model's tool waits for a silent node only so long (tool_node_wait.go)
	if err := s.admitSupervisedWrite(ctx, device, method, params); err != nil {
		cancel()
		return rpc.NotSent(err)
	}
	session, input, cause, err := s.causalSend(ctx, device, method, params, turnIn)
	if err != nil {
		cancel()
		return rpc.NotSent(err)
	}
	admitted := session != "" && cause.Trust != ""
	if admitted {
		if err := s.causal.Admit(ctx, s.canonical(device), session, input, cause); err != nil {
			cancel()
			return rpc.NotSent(err)
		}
	}
	var runDelivered func(bool) supervision.RunUpdate
	if targets := supervision.RunTargets(ctx); len(targets) > 0 && (sessionSend || method == DeviceAssistantSend) {
		fields, _ := params.(map[string]any)
		sid, _ := fields["session_id"].(string)
		runDelivered = s.supervise.runs.OfferTurn(s.sessionKey(device, sid), targets, supervision.DeliveryReceipts(ctx), supervision.MidTurn(ctx), time.Now())
	}
	// The turn book hears of the input before the node does: the node may report the turn it starts before it answers.
	noted := false
	if turnIn != nil && session != "" {
		s.turnMoved(session, func() { noted = s.turnCtx.Delivered(session, *turnIn) })
	}
	action, hasAction := ownerfence.ActionOf(ctx)
	answer, sending := ctx.Value(agentSendTextKey{}).(string)
	fields, _ := params.(map[string]any)
	client, _ := fields["client_msg_id"].(string)
	workerReply := hasAction && sending && method == DeviceSessionSend && client != ""
	if workerReply {
		s.ownerInputs.OfferAnswer(action, client, answer)
	}
	res, err := s.callDevice(cctx, p)
	delivered := err == nil
	if sessionSend || method == DeviceAssistantSend {
		var reply agentSendReply
		_ = json.Unmarshal(res, &reply)
		delivered = delivered && !reply.Queued && reply.delivered()
		preempt.TraceSend(s.logf, params, delivered)
	}
	mayHaveDelivered := err == nil || sendUnknown(err)
	if admitted && cause.Trust == hookwire.TrustOwner && mayHaveDelivered {
		admitted = delivered
	}
	if admitted {
		s.settleCausalInput(context.WithoutCancel(ctx), device, session, input, mayHaveDelivered)
	}
	if noted && !mayHaveDelivered {
		s.turnMoved(session, func() { s.turnCtx.Refused(session, turnIn.ID) })
	}
	if runDelivered != nil {
		if u := runDelivered(delivered); len(u.Targets) > 0 {
			s.recordSupervisionRuns(context.WithoutCancel(ctx), u)
		}
	}
	if bounded && err != nil && ctx.Err() == nil && errors.Is(context.Cause(cctx), errNodeSilent) {
		err = s.nodeSilent(device, method, err)
	}
	cancel()
	if taskRoot != "" && (method == DeviceSessionSend || method == deviceTaskStart) {
		s.noteTaskSpaceResult(ctx, taskRoot, device, res)
	}
	if err == nil && method != DeviceSessionGet && method != "session.unwatch" {
		err = afterNodeWrite(method, s.conversationParamsAvailable(ctx, device, params))
	}
	applyWrite := delivered
	if workerReply && (delivered || !mayHaveDelivered) {
		_, applyWrite = s.ownerInputs.TakeAnswer(action.Target, client)
	}
	if err == nil && delivered {
		if applyWrite {
			s.supervisedWriteDelivered(ctx, device, method, params)
		}
		round.Sent(&s.preempt, res, time.Now())
		if session == "" {
			s.turnDelivered(params, res, turnIn)
		}
		if session == "" && turnIn != nil && inputDelivered(res) {
			var out struct {
				SessionID string `json:"session_id"`
			}
			if json.Unmarshal(res, &out) == nil {
				// cause is what stands behind the input, inherited from what brought it: a new conversation that a
				// colleague's words open is as outside as one they reach later.
				s.noteCause(ctx, device, out.SessionID, turnIn.ID, cause)
			}
		}
		if turnIn != nil {
			s.sentIntoWake(ctx, device, params)
		}
		if rulesTold != nil && inputDelivered(res) {
			rulesTold()
		}
	}
	if sent, ok := params.(map[string]any); ok && method == DeviceAssistantSend {
		s.recordManagerSend(device, sent, res, err) // the north star's availability (north_star.go)
	}
	if err != nil || out == nil || len(res) == 0 {
		return err
	}
	return afterNodeWrite(method, json.Unmarshal(res, out))
}

// appCall is an AppCall whose answer is read into out (nil: not read).
func (s *Service) appCall(ctx context.Context, app, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	p := AppCall{AppID: app, Method: method, Params: raw}
	res, ok, err := s.localFleetAppCall(ctx, p) // the interaction queue (fleet_routes.go)
	if !ok {
		res, err = s.hub.AppCall(ctx, p)
	}
	if err != nil || out == nil || len(res) == 0 {
		return err
	}
	return json.Unmarshal(res, out)
}

// sessions are a machine's sessions as the apps get them; ErrNoDevice when the hub has no such machine.
func (s *Service) sessions(ctx context.Context, machine string) ([]proto.Session, error) {
	list, _, err := s.sessionsMuted(ctx, machine)
	return list, err
}

// sessionsMuted is sessions, and which of them are muted (the agent or its space: pushes off), by session id, as
// sessions.list says.
func (s *Service) sessionsMuted(ctx context.Context, machine string) ([]proto.Session, map[string]bool, error) {
	if list, muted, ok, err := s.localSessions(machine); ok {
		return s.deletionRows(ctx, machine, list, false), muted, err
	}
	var res struct {
		Sessions []proto.Session `json:"sessions"`
		Muted    []string        `json:"muted"`
	}
	err := s.call(ctx, machine, DeviceSessionsList, map[string]any{}, &res)
	muted := make(map[string]bool, len(res.Muted))
	for _, id := range res.Muted {
		muted[id] = true
	}
	return s.deletionRows(ctx, machine, res.Sessions, false), muted, err
}

func (s *Service) session(ctx context.Context, machine, id string) (proto.Session, bool) {
	row, ok, _ := s.sessionNow(ctx, machine, id)
	return row, ok
}

// devices are the user's machines.
func (s *Service) devices(ctx context.Context) []Device {
	var res struct {
		Devices []Device `json:"devices"`
	}
	if err := s.call(ctx, DeviceAll, DeviceDevicesList, map[string]any{}, &res); err != nil {
		s.logf("assistant: devices: %v", err)
	}
	return res.Devices
}

// device is the machine by id; false when the hub has none.
func (s *Service) device(ctx context.Context, id string) (Device, bool) {
	for _, d := range s.devices(ctx) {
		if d.ID == id {
			return d, true
		}
	}
	return Device{}, false
}

// startParams are what a new conversation starts with.
type startParams struct {
	modelSource         modelhttp.Source
	TaskModel           *ModelBinding
	MachineID           string
	Cwd                 string
	TaskExecution       bool
	LegacyTaskExecution bool
	PromptSelections    bool
	Text                string               `json:"text"`
	PermissionMode      string               `json:"permission_mode,omitempty"`
	Purpose             string               `json:"purpose,omitempty"` // the model configuration's purpose; "" is the assistant's
	Space               string               `json:"space,omitempty"`   // "health" starts it in the health space
	Origin              string               `json:"origin,omitempty"`  // where it comes from (origins.go); "" is the user's
	OriginRef           string               `json:"origin_ref,omitempty"`
	Source              *proto.MessageSource `json:"source,omitempty"`
	// NewSessionID starts the conversation under this id (a Claude Code one; another agent picks its own).
	NewSessionID string `json:"new_session_id,omitempty"`
}

// push asks the hub to push n to the user (notify.request).
func (s *Service) push(ctx context.Context, n Notification) {
	_, _ = s.pushResult(ctx, n)
}

// pushResult reports whether the hub held a notice for the briefing.
func (s *Service) pushResult(ctx context.Context, n Notification) (NotifyResult, error) {
	n.ID, n.Kind = "ntf_"+randomHex(8), NotifyPush
	// A track's push_cap holds the level (track_attention.go).
	s.capTrackPush(ctx, &n)
	res, err := s.notifyOwner(ctx, n)
	if err != nil {
		s.logf("assistant: push: %v", err)
	}
	return res, err
}

// event tells the apps what changed (ws.broadcast: the hub sends ev to them as it is).
func (s *Service) event(ctx context.Context, ev map[string]any) {
	if kind, _ := ev["type"].(string); conversationContentEvent(kind) {
		id, _ := ev["conversation"].(string)
		if err := s.conversationIDAvailable(ctx, id); err != nil {
			return
		}
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.hub.Broadcast(ctx, Broadcast{Message: raw})
}

// ---- the snapshot ----

// publish reports the whole snapshot (manager.snapshot) after a change; the hub shows it.
func (s *Service) publish(ctx context.Context) {
	s.pubMu.Lock()
	snap := s.snapshot(ctx)
	s.seq++
	snap.Epoch, snap.Seq, snap.At = s.epoch, s.seq, time.Now().UTC()
	s.pubMu.Unlock()
	if s.fleetOn() {
		s.fleetTakeSnapshot(snap) // the lists' decoration, its own cards on the phone (fleet_snapshot.go)
		snap.Interactions = nil
	}
	if _, err := s.hub.Snapshot(ctx, snap); err != nil && !errors.Is(err, ErrStaleSnapshot) {
		s.logf("assistant: snapshot: %v", err)
	}
}

func (s *Service) Resync(ctx context.Context) { s.publish(ctx) }

// snapshot is what the assistant shows now; parts that could not be read are left out and the snapshot is partial.
func (s *Service) snapshot(ctx context.Context) Snapshot {
	views := map[string]*SessionView{}
	view := func(id, machine string) *SessionView {
		v := views[id]
		if v == nil {
			v = &SessionView{MachineID: machine, SessionID: id}
			views[id] = v
		}
		return v
	}
	var snap Snapshot
	titles, ok := s.conversationTitles()
	snap.Partial = snap.Partial || !ok
	for id, t := range titles {
		view(id, t.machine).Title = t.title
	}
	archived, ok := s.archivedSet()
	snap.Partial = snap.Partial || !ok
	origins, ok := s.conversationOrigins()
	snap.Partial = snap.Partial || !ok
	cfg := s.settings(ctx)
	for id, o := range origins {
		v := view(id, o.machine)
		v.Origin, v.OriginRef, v.OpenedBy = o.origin, o.ref, o.ext
		// Keep historical Inbox transcripts in archived history.
		v.Archived = o.origin == OriginInbox && id != cfg.Main
	}
	for id, machine := range archived {
		view(id, machine).Archived = true
	}
	picks, ok := s.modelPicksSet()
	snap.Partial = snap.Partial || !ok
	for id, p := range picks {
		view(id, p.MachineID).ModelPick = p.wire()
	}
	snap.Tasks = s.taskViews(ctx)
	snap.Partial = snap.Partial || snap.Tasks == nil
	snap.Todos = s.todoReport(ctx)
	snap.Partial = snap.Partial || snap.Todos == nil
	snap.Profile = s.profile(ctx, snap.Tasks, snap.Todos)
	snap.Partial = snap.Partial || snap.Profile == nil
	snap.Channels = s.channelsReport()
	snap.Partial = snap.Partial || snap.Channels == nil
	here := cfg.MachineID
	queued, ok := s.queuedRelays()
	snap.Partial = snap.Partial || !ok
	for id, q := range queued {
		view(id, here).Queued = q // a conversation sent to is on the assistant's machine
	}
	kept, ok := s.undeliveredViews(ctx)
	snap.Partial = snap.Partial || !ok
	for id, q := range kept {
		for _, k := range q {
			v := view(id, k.Machine)
			v.Undelivered = append(v.Undelivered, k.wire()) // the owner's messages that could not go in (undelivered.go)
		}
	}
	for _, id := range s.heldConversations() {
		view(id, here).Supervising = true // a supervision message started its turn: not pushed (supervise_digest.go)
	}
	for _, id := range s.turns.StampedIDs() {
		view(id, here).TurnStamps = s.turns.Stamps(id) // what each finished turn was shown as (quietturn)
	}
	if cfg.Main != "" { // not snap.Profile: that is left out while a settings read fails
		view(cfg.Main, cfg.MachineID).Title = mainTitle // never its first message, a model's name or a rename (#1313)
	}
	snap.Work = s.workReport(ctx) // before the cards: they are read back with it
	snap.Partial = snap.Partial || snap.Work == nil
	snap.Interactions = append(s.pendingQuestions(), s.workCards()...)
	snap.Sessions = make([]SessionView, 0, len(views))
	for _, v := range views {
		snap.Sessions = append(snap.Sessions, *v)
	}
	sort.Slice(snap.Sessions, func(i, j int) bool { return snap.Sessions[i].SessionID < snap.Sessions[j].SessionID })
	return snap
}

// ---- what the hub saw ----

// UserSpoke: the user is talking in the conversation again: back in the list, and it works for them, not for a chain
// of conversations.
func (s *Service) UserSpoke(ctx context.Context, r SessionRef) {
	s.userSpokeText(ctx, r, "")
}

func (s *Service) userSpokeText(ctx context.Context, r SessionRef, text string) {
	s.availOwnerSpoke(r, time.Now()) // before anything else: what the conversation is doing as the message comes (availability.go)
	if exitText(text) {
		s.retireTodoWork([2]string{r.MachineID, r.SessionID}) // /exit or /quit starts no turn that could cancel the wake
	}
	s.ownerHeard(r.SessionID)
	s.releasePushes(ctx, r.SessionID) // the user speaks: its turns are pushed as ever (supervise_digest.go)
	s.withdrawAskUser(r)              // the turn can end and take the owner's message
	s.askLaterSpoke(ctx, r.SessionID) // one asked without waiting stays up; that they wrote is kept (ask_later.go)
	s.unarchiveOnSend(r.MachineID, r.SessionID)
	s.userSpoke(r.SessionID)
	s.wakeIsWork(ctx, r.MachineID, r.SessionID) // the owner writes to an Agent working on its own (tasks_follow.go)
	if s.reporterStopped(ctx, r.SessionID) {    // talked to again: its tasks are told to it again (#3308)
		s.setReporterStopped(ctx, r.SessionID, "")
	}
}

func (s *Service) TurnStarted(ctx context.Context, r SessionRef) {
	if !s.sessionDeleted(ctx, r.MachineID, r.SessionID) {
		s.turnStartedObserved(ctx, r, true, time.Now())
	}
}

// causalSend identifies the target before handing an input to the node. A2A
// launch dispatch is asynchronous and recovers its snapshot by reservation ID.
func (s *Service) causalSend(ctx context.Context, machine, method string, params any, in *turnctx.Input) (session, input string, cause hookwire.CausalContext, err error) {
	p, _ := params.(map[string]any)
	session, _ = p["session_id"].(string)
	input, _ = p["client_msg_id"].(string)
	inherited := causality.FromContext(ctx)
	switch method {
	case DeviceSessionStart:
		if resume, _ := p["resume_session_id"].(string); resume != "" {
			session = resume
		} else if id, ok := strings.CutPrefix(input, proto.A2ADeliveryPrefix); ok {
			inherited, err = s.causal.ForA2AOpening(ctx, id, s.canonical(machine), session)
		}
	case DeviceSessionSend, DeviceSessionSendOnce, DeviceAssistantSend, proto.MethodSessionSendUnseen:
	default:
		return "", "", hookwire.CausalContext{}, nil
	}
	if err != nil {
		return session, input, cause, err
	}
	if input == "" {
		input, _ = p["once_id"].(string)
	}
	// The external peer callback router generates these IDs for its notices
	// to Main or an Agent. The callback's text is supplied by the peer.
	if strings.HasPrefix(input, "xa2a-"+assistantwire.PeerTaskPrefix) {
		inherited = causality.Join(inherited, hookwire.CausalContext{RootID: input, Trust: hookwire.TrustExternalUntrusted})
	}
	if input == "" && in != nil {
		input = in.ID
	}
	if input == "" {
		input = session // the reserved session identifies an opening input without a client message ID
	}
	if in != nil {
		cause = in.CausalInput()
		if cause.Trust == hookwire.TrustOwner {
			return session, input, cause, nil
		}
	}
	if inherited.Trust != "" {
		if inherited.RootID == "" {
			inherited.RootID = "sys:" + input
		}
		return session, input, causality.InternalChild(inherited), nil
	}
	return session, input, cause, nil
}

func (s *Service) noteCausalInput(ctx context.Context, machine, session string, in turnctx.Input) {
	s.noteCause(ctx, machine, session, in.ID, in.CausalInput())
}

func (s *Service) noteCause(ctx context.Context, machine, session, input string, cause hookwire.CausalContext) {
	if err := s.causal.Admit(ctx, s.canonical(machine), session, input, cause); err != nil {
		s.logf("causality: record input: %v", err)
	}
}

func (s *Service) settleCausalInput(ctx context.Context, machine, session, input string, mayHaveDelivered bool) {
	if err := s.causal.SettleInput(ctx, s.canonical(machine), session, input, mayHaveDelivered); err != nil {
		s.logf("causality: settle input: %v", err)
	}
}

func (s *Service) turnStartedObserved(ctx context.Context, r SessionRef, newTurn bool, at time.Time) {
	if err := s.causal.Start(ctx, s.canonical(r.MachineID), r.SessionID, ""); err != nil {
		s.logf("causality: start turn: %v", err)
	}
	s.turnMoved(r.SessionID, func() {
		if t, started := s.turnCtx.ObserveStart(r.SessionID, newTurn); started {
			s.turns.Begin(r.SessionID, t.TurnID, string(t.Origin))
		}
	})
	s.recordSupervisionRuns(ctx, s.supervise.runs.Started(s.sessionKey(r.MachineID, r.SessionID), at)...)
	s.quietTurnOver(r.MachineID, r.SessionID) // a turn with no output before this one is over (silent_turns.go)
	s.taskWorkingObserved(ctx, r.MachineID, r.SessionID, at, newTurn)
	s.workStartedObserved(ctx, r.MachineID, r.SessionID, time.Now(), newTurn)
	s.availTurnStarted(r.MachineID, r.SessionID, newTurn, time.Now())
	s.recovery.TurnStarted(ctx, newTurn && s.isMain(ctx, r.SessionID))
}

// Close both books in event order. Async completion must never end the next turn.
func (s *Service) endTurnContext(ctx context.Context, r SessionRef) bool {
	if err := s.causal.End(ctx, s.canonical(r.MachineID), r.SessionID, ""); err != nil {
		s.logf("causality: end turn: %v", err)
	}
	s.turnMoved(r.SessionID, func() { s.turnCtx.Ended(r.SessionID) })
	s.supervise.stalls.SupervisorTurnEnded(r.SessionID)
	_, stamped := s.turns.End(r.SessionID)
	return stamped
}

func (s *Service) queueTurnEnded(ctx context.Context, r SessionRef, at time.Time) {
	stamped := s.endTurnContext(ctx, r)
	updates := s.supervise.runs.Ended(s.sessionKey(r.MachineID, r.SessionID), at)
	go func() {
		s.recordSupervisionRuns(context.WithoutCancel(ctx), updates...)
		s.finishTurn(ctx, r, stamped)
	}()
}

func (s *Service) TurnEnded(ctx context.Context, r SessionRef) {
	s.finishTurn(ctx, r, s.endTurnContext(ctx, r))
}

func (s *Service) finishTurn(ctx context.Context, r SessionRef, stamped bool) {
	if s.sessionDeleted(ctx, r.MachineID, r.SessionID) {
		return
	}
	s.agents.Wake()
	s.conditions.SessionsChanged()
	if stamped {
		s.publish(context.WithoutCancel(ctx))
	}
	s.stopTurnEnded(r.MachineID, r.SessionID, time.Now()) // the turn a Stop interrupted, if one did (silent_turns.go)
	go s.registerInlineTurn(context.WithoutCancel(ctx), r)
	s.afterSettle(context.WithoutCancel(ctx), s.registerInlineTurnSettled, r.MachineID, r.SessionID)
	s.availTurnEnded(ctx, r.MachineID, r.SessionID, time.Now()) // an assistant conversation's round (availability.go)
	s.roomAgent.TurnEnded(r.SessionID)                          // a shared chat's conversation takes what waited
	s.tasks.wakes.Stop(s.wakeKey(r.MachineID, r.SessionID), time.Now())
	s.afterTaskEnd(context.WithoutCancel(ctx), r.MachineID, r.SessionID)
	go s.workTurnEnded(context.WithoutCancel(ctx), r.MachineID, r.SessionID)    // its triage (agents_work_turns.go)
	go s.channelTurnEnded(context.WithoutCancel(ctx), r.MachineID, r.SessionID) // a channel's answer, the sync mirror
	// A usage limit marks the launcher there until it resets (launcher_health.go).
	s.afterSettle(context.WithoutCancel(ctx), s.launcherLimitTurnSettled, r.MachineID, r.SessionID)
	// An assistant turn that failed is logged.
	s.afterSettle(context.WithoutCancel(ctx), s.assistantTurnSettled, r.MachineID, r.SessionID)
	if s.rollover != nil && s.isMain(ctx, r.SessionID) {
		s.afterSettle(context.WithoutCancel(ctx), func(ctx context.Context, machine, id string) { s.rollover.OnTurnEnded(ctx, machine, id) }, r.MachineID, r.SessionID)
	}
	s.titleAfterTurn(ctx, r.MachineID, r.SessionID)
	if s.isMain(ctx, r.SessionID) || s.supervises(r.SessionID) || s.supervises(leaderRef(s.canonical(r.MachineID), r.SessionID)) {
		s.countNextMoves(ctx, s.todoViewNow(), machineSessions{})
	}
}

// afterSettle runs settled for machine's session sid once its turn stayed still (settleDelay, read now), on a timer:
// a goroutine asleep through the window would hold a stack per pending turn end (#2472). Each call is its own run.
func (s *Service) afterSettle(ctx context.Context, settled func(context.Context, string, string), machine, sid string) {
	time.AfterFunc(s.settleDelay(ctx), func() { settled(ctx, machine, sid) })
}

// InteractionResolved: the user dealt with a card of a task's agent: the conversation keeps a record of it, and the
// todo of the agent the calls made in it (its decisions).
func (s *Service) InteractionResolved(ctx context.Context, r InteractionResolved) {
	if f := s.ixResolved; f != nil {
		f(r)
	}
	s.availAskEnded(r, time.Now()) // who answered it, and after how long (availability.go)
	s.taskPlanApproval()
	s.taskAnswered(ctx, r.Interaction, r.Resolution, r.Status)
	s.cardDecisions(ctx, r.Interaction, r.Resolution, r.Status)
	s.escalatedResolved(ctx, r.Interaction, r.Resolution, r.Status) // an approval the user gave on an escalation (ask_route.go)
	// A quiet task's waiting notice may still be in its delay window or queued behind a turn: drop it now unless the
	// task still waits on another card. An agent machine the recheck cannot reach is not an answer, so the notice
	// is left for the drain-time recheck.
	if t, ok := s.taskOf(ctx, r.Interaction.MachineID, r.Interaction.SessionID); r.Status != "failed" && ok && t.Quiet {
		if waits, known := s.taskNeedsRecheck(ctx, t); known && !waits {
			if s.dropQueuedNeeds(t.ID) {
				s.publish(ctx)
			}
		}
	}
}

// SessionsChanged: messages from other conversations go to those no longer running; the todos follow the list
// (todo_sessions.go).
func (s *Service) SessionsChanged(ctx context.Context, d DeviceSessions) {
	s.conditions.SessionsChanged()
	if f := s.sessionsSeen; f != nil {
		f(d)
	}
	if s.retractConfirmedStartUnknowns(ctx, d.Sessions) {
		s.drainRelays(d.MachineID, d.Sessions)
	}
	s.undeliveredSeen(d)                      // kept owner messages go once their conversation runs again (undelivered.go)
	s.originsChanged(d.MachineID, d.Sessions) // conversations from before origins were noted (origins.go)
	// The conversations' spaces, before what may tell an extension of a to-do (conversation_space.go).
	s.conversationSpacesListed(d.MachineID, d.Sessions)
	s.todosSessionsChanged(ctx, d)
	s.watchExecution(ctx, d)
	s.compactionsSeen(ctx, d.MachineID, d.Sessions)
	if cfg, ok := s.settingsLastGood(ctx); ok && s.rollover != nil && cfg.Main != "" && cfg.mainRouteMachine() == d.MachineID {
		s.rollover.ObserveUsage(ctx, d.MachineID, cfg.Main, d.Sessions, mainCompactWindowOf(cfg))
	}
	s.taskSpacesSessionsChanged(ctx, d)
	s.todoRunsChanged(d.MachineID) // a to-do's view may file it elsewhere now (todo_view_push.go)
	s.taskStageSessions(ctx, d)
	s.nativeArchivesListed(d) // agent_archive_native.go
	s.followStarts(ctx, d)    // the app's starts, for launcher health (launcher_health_starts.go)
	s.agentNamesChanged(d)
	s.terminals.Listed(ctx, d.MachineID, d.Sessions) // the main conversation's banner (assistant/terminalwait)
	s.roomAgent.Listed(d.Sessions)                   // what the colleague of each shared chat sees its assistant doing
}

type (
	DispatchGuard       = dispatchguard.Policy
	DispatchGuardTarget = dispatchguard.Target
)

// ToolsFor is the assistant's own tool list for one conversation.
func (s *Service) ToolsFor(ctx context.Context, machine, session string) []proto.Tool {
	return s.guard.FilterTools(ctx, machine, session, s.Tools(ctx))
}

// requestLang is the language the request asked for (the hub's relay passes Accept-Language on), else the user's.
func (s *Service) requestLang(r *http.Request) i18n.Lang {
	if l := i18n.From(r.Context()); l != "" {
		return l
	}
	return i18n.FromRequest(r).Or(s.lang(r.Context()))
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) lifecycleNode(machine string) bool {
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	return ok && nodes.NodeAnnounced(machine, nodeproto.Lifecycle)
}

func (s *Service) newLifecycleDomain() *lifecycle.Domain {
	return lifecycle.New(lifecycle.Dependencies{
		Store: storeOf[lifecycle.Store](s),
		Nodes: func() []string {
			var nodes []string
			for _, m := range s.fleetMachines() {
				if s.lifecycleNode(m.ID) {
					nodes = append(nodes, m.ID)
				}
			}
			return nodes
		},
		Call: s.nodeCall,
		Scope: func(ctx context.Context, machine, id string) (string, bool, error) {
			if _, deleted, err := s.deletedConversation(ctx, machine, id); err != nil || deleted {
				return "", false, err
			}
			if row, ok := s.nodeSession(machine, id); ok {
				if space := spaceOf(row); space != "" {
					return proto.LifecycleRef(space), true, nil
				}
			}
			return "", true, nil
		},
		Ready: s.lifecycleReady,
		AllowSession: func(ctx context.Context, machine, id string) bool {
			m, ok := s.fleetMachine(machine)
			return ok && m.ID == machine && s.conversationAvailable(ctx, machine, id) == nil
		},
		AllowTodo: func(ctx context.Context, id string) bool {
			if s.ensureTodosLoaded(ctx) != nil {
				return false
			}
			_, found := s.todoNow(id)
			return found
		},
		UserOnly: userOnly,
		Now:      time.Now,
		Ticker: func(interval time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(interval)
			return t.C, t.Stop
		},
		Logf: s.logf,
	})
}

// Language supplies the owner's language to the extension manager.
func (s *Service) Language(ctx context.Context) i18n.Lang { return s.lang(ctx) }
