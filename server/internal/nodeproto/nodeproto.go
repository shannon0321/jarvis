// Package nodeproto is the node protocol's handshake contract (manager ↔ device, AGENTS/protocol/protocol.md "Node handshake"):
// the protocol version and the capability names a node announces in node.info, and the version a manager speaks.
// It holds only constants and name lists and imports nothing, so the manager, the node and any other implementation
// can share it without depending on each other.
//
// Compatibility is decided by these, not by build strings: a node and a manager built from different commits work
// together as long as their protocol ranges overlap and the node has the capabilities the manager requires. A build
// difference is only an upgrade hint.
package nodeproto

// EventRestarting announces a planned resident exec; CodeRestarting refuses a request before it starts.
// Both are optional: older managers ignore the event and newer managers never replay an ambiguous dropped call.
const (
	EventRestarting = "node.restarting"
	CodeRestarting  = "node_restarting"
)

// RPCReadLimit is the inbound message budget on both ends of an established node RPC connection.
// Whole snapshots can exceed 64 MiB even on a link that splits them into small frames.
const RPCReadLimit = 128 << 20

// EventUpdatePreflightFailed reports a refused resident reload for a committed node update.
const EventUpdatePreflightFailed = "node.update.preflight_failed"

// PersonaContracts is the optional bidirectional naming capability. It does not
// change the node protocol floor or become a required capability.
const PersonaContracts = "persona_contracts_v1"

// MCPWait is the additive enum-only wait-update contract. As a hub feature it gates local MCP opt-in; as a manager
// capability it gates hub-mediated relays; as a node capability it promises to preserve call_id across computer.call
// and its nested computer.elicit. An old peer on any hop keeps the conservative unknown fallback.
const MCPWait = "mcp_wait_v1"

// InterruptQueue lets an Agent interrupt also cancel pending runtime inputs.
const InterruptQueue = "interrupt_queue_v1"

// NativeInterrupt guarantees that session.interrupt never uses the Claude peer inbox.
const NativeInterrupt = "native_interrupt_v1"

// ExternalLauncherInventory is optional source-scoped discovery from a trusted node-local adapter registration.
// It is announced dynamically only while that registration is enabled, never as execution authority.
const ExternalLauncherInventory = "external_launcher_inventory_v1"

// Version is the node protocol this code speaks. Raise it only for a change an older peer cannot follow (a method
// whose params or results changed meaning); additions go in as capabilities instead.
//
// Protocol 0 is the implicit version of nodes from before the handshake: they leave protocol and capabilities out.
const Version = 1

// MinVersion is the oldest announcing node protocol a manager built from this code still drives. Nodes from before
// the handshake (protocol 0) are not judged by it: the manager keeps working with them as before.
const MinVersion = 1

// MinManagerVersion is what a node built from this code announces as protocol_min: the oldest manager protocol it
// still answers.
const MinManagerVersion = 1

// Capabilities a node announces (stable names: never renamed or reused; a node drops one only with a protocol bump).
const (
	// Sessions: sessions.list / session.watch / session.unwatch / session.start / session.send and the session events.
	Sessions = "sessions"
	// SessionEchoStatus supports checking and conditionally resending a held message by its client_msg_id.
	SessionEchoStatus = "session_echo_status"
	// ModelConfiguration: assistant.send / assistant.warm / session.start / session.send take a launcher's model and
	// model_fingerprint. Older nodes said so with node.info's model_configuration.
	ModelConfiguration = "model_configuration"
	// AssistantConfigDir: assistant.send / assistant.warm / session.send honor an explicit
	// config_dir and preserve the selected Claude profile when resuming a conversation.
	AssistantConfigDir = "assistant_config_dir"
	// AssistantSupervisionInstructions is a retired capability. Older managers require the announcement
	// before sending the legacy optional field, which this node ignores.
	AssistantSupervisionInstructions = "assistant_supervision_instructions"
	// SessionSkills: session.skills and validated explicit skill selections on ordinary session.send.
	SessionSkills = "session_skills_v1"
	// TaskExecution validates task directories and refuses execution substitutions.
	TaskExecution = "task_execution"
	// WorktreeReclaim remains a valid empty-result RPC for older managers.
	WorktreeReclaim = "worktree_reclaim_v1"
	// TaskInput validates structured scheduled prompt selections before save and delivery.
	TaskInput = "task_input"
	// OwnerControls separates verified owner actions from legacy RPCs that can carry arbitrary params.
	OwnerControls = "owner_controls_v1"
	// SourcePermissions isolates node-attested Agent messages from caller parameters.
	SourcePermissions = "source_permissions_v1"
	// AssistantServiceTier: assistant.send takes service_tier for a new Codex conversation and acknowledges it before
	// the first turn. A node without it would start the conversation and silently drop an explicit, billable choice.
	AssistantServiceTier = "assistant_service_tier"
	// SessionStartSpeed: session.start takes speed for a new terminal Codex or Claude Code Agent.
	// A node without it would silently drop the explicit choice and start at the launcher's own speed.
	SessionStartSpeed = "session_start_speed"
	// SpeedOverrides accepts canonical speed on assistant starts and explicit standard on Agent starts.
	SpeedOverrides = "speed_overrides"
	// NodeUpdate: the node.update.* methods. Whether an update can run right now is still
	// node.info's node_update / node_update_reason.
	NodeUpdate = "node_update"
	// MachineUID: node.info's machine_uid.
	MachineUID = "machine_uid"
	// HerdrServer: herdr.server.status / herdr.server.start and node.info's herdr_running / herdr_running_known.
	HerdrServer = "herdr_server"
	// PluginNodeCall: plugin.node.call for the programs in node.info's builtin_programs.
	PluginNodeCall = "plugin_node_call"
	// Ultracode: session.start takes ultracode and session.ultracode switches it (AGENTS/protocol/protocol.md "Claude Code
	// ultracode"). A node without it would start a session and drop the field without a word.
	Ultracode = "ultracode"
	// StartGoal: session.start takes goal, a Claude Code or Codex /goal typed after the first message is in.
	// A node without it would start the session and drop
	// the goal without a word.
	StartGoal = "start_goal"
	// DenyDirs: assistant.prepare takes deny_dirs, the track directories (each with its track's slug) the assistant's
	// other conversations' Read and Edit are denied, and the node tells a conversation in one as that track's.
	// A node without it keeps no track directory: a conversation
	// of a track is not started on it.
	DenyDirs = "deny_dirs_v1"
	// Preview: preview.servers / preview.start / preview.open, dev server previews in a headless browser on the
	// computer.
	Preview = "preview"
	// Clipboard: clipboard.get / clipboard.set and node.info's clipboard.
	Clipboard = "clipboard"
	// LauncherSwitch: session.modes takes launcher, a switch of a running Claude Code Agent to another launcher that
	// its next session.send carries out (docs/integrations/claude-integration.md "Switching a running Agent to another
	// provider"). A node without it would drop launcher and apply the model on the launcher the Agent runs on.
	LauncherSwitch = "launcher_switch"
	// ModelHTTP: model.http, a direct-API model request an API connection sends through this computer
	ModelHTTP = "model_http"
	// EngineSwitch: session.modes takes a launcher of the other engine (Claude Code ↔ Codex) for a running terminal
	// Agent, kept as its pending switch (Session.pending_switch.agent); its next session.send with apply_switch starts
	// that engine in the same terminal with a handoff summary, or resumes the conversation's earlier session of it, and
	// the conversation's earlier sessions are named on the row now running it (engine_history) and left out of the
	// list (AGENTS/protocol/protocol.md "Switching a running Agent to another engine"). A node without it refuses such a
	// pick (switch_unsupported / switch_other_agent).
	EngineSwitch = "engine_switch"
	// ModelRun: model.run, an API purpose's request answered by a launcher's CLI run headless on this computer
	ModelRun = "model_run"
	// PaneCwd: panes.new takes cwd, a folder to start the new terminal in (the file page's Open Terminal Here, #5832);
	// without it the hub answers node_outdated rather than open the terminal somewhere else.
	PaneCwd = "pane_cwd"
	// PaneNewSpace: panes.new with cwd on a computer whose engine opens tabs but has no workspace opens a new workspace
	// there (#6362). The hub answers node_outdated to a request that asks for this (new_space) when the node lacks it.
	PaneNewSpace = "pane_new_space"
	// NodeUpdateIdle: node.update.commit waits only for what the restart would interrupt, the conversations the node
	// runs headless and launches still starting; terminal Agents and their background work do not hold it back.
	// sessions.list answers update_busy, that check, and the hub waits on it;
	// for a node without it (or a list without the field) it waits on the old rule, every Agent idle.
	NodeUpdateIdle = "node_update_idle"
	// NodeUpdateStage permits staging a verified image while current turns finish.
	NodeUpdateStage = "node_update_stage"
	// ManagerDrain lets a resident retain original tool attempts across a Manager replacement.
	ManagerDrain           = "manager_drain_v1"
	MethodManagerDrain     = "node.update.drain"
	MethodManagerAdmission = "node.manager.admission"
	// MachineDiagnose: machine.diagnose and machine.cleanup, a computer's bounded self-description (largest process
	// groups, folders, rebuildable caches, tools) and the emptying of caches from its own catalog.
	// Without it the manager answers node_outdated.
	MachineDiagnose = "machine_diagnose"
	// StartContinue: start.continue, an answer to the startup question a start's new tab stopped on (shell_waiting),
	// typed into the kept tab while the question is still there, and the start run again there under the same id
	// (AGENTS/protocol/protocol.md "Answering a start's question"). Without it the manager answers node_outdated.
	StartContinue = "start_continue"
	// LauncherCheckAssistantTurn: launchers.check takes assistant_turn (with conversation, config_dir, model and effort)
	// and runs a Claude Code launcher's check as the assistant runs that conversation's turn: its profile, environment,
	// Persona's MCP server and tool flags. Its answer says so
	// (assistant_turn); an older node runs the plain check, which proves nothing about the main chat's own failure.
	LauncherCheckAssistantTurn = "launcher_check_assistant_turn"
	// StartAnswer: start.answer, the same answer typed into a failed start's kept tab by its pane, for a planned task
	// the hub starts again in that tab itself (AGENTS/protocol/protocol.md "Answering a start's question"). Without it
	// the manager answers node_outdated.
	StartAnswer = "start_answer"
	// AssistantToolSearchFallback: an assistant turn a gateway refused for Claude Code's tool search is resent once with
	// every tool loaded, and that launcher and model start so from then on (docs/integrations/claude-integration.md
	// "Tool search behind a gateway"). Only then do the hub's words for tool_search_unsupported say Persona now sends
	// every tool there; an older node keeps tool search on, and a retry meets the same refusal.
	AssistantToolSearchFallback = "assistant_tool_search_fallback"
	// AgentDirsBlocked: node.configure's agent_dirs_blocked, the Agent folder rules that block (#10053): the node keeps
	// sessions working there out of every list and sends nothing of them. Without it the manager only hides them.
	AgentDirsBlocked = "agent_dirs_blocked"
	// NodeLanes: the node answers rpc.lanes and frames its connection when the manager asks, its messages on the lanes of
	// ControlLane and BulkLane (AGENTS/protocol/protocol.md "Lanes"). Without it the manager never asks, and the connection
	// stays JSON lines.
	NodeLanes = "node_lanes_v1"
	// NodeResume: a resident node keeps a framed connection whose transport ended for ResumeWindow and takes it back
	// when the manager comes again with its token (rpc.Peer.EnableResume, AGENTS/protocol/protocol.md "Resuming"). Only
	// a resident node announces it: one started for the connection ends with it. Without it the manager never asks.
	NodeResume = "node_resume_v1"
	// ResumeOutsideHealth: session.start takes resume_outside_health, the hub's mark on a resume an extension's token
	// asked for of a conversation its computer does not list (#10941): the node resumes it only when it has the
	// conversation and every directory it knows it by (where it started, where it last was, its record's) is outside
	// the health space and the Agent folders kept out of Persona, else refuses resume_unknown before anything else
	// reads the id. Without it the hub refuses such a resume itself: an older node would start a new conversation
	// under an id it has nothing of.
	ResumeOutsideHealth = "resume_outside_health"
)

// ResumeWindowSeconds is how long the manager tries to resume a dropped connection that can resume, from when it
// noticed the drop: the machine shows as connected meanwhile and its calls wait, as during a reconnect.
const ResumeWindowSeconds = 30

// ResumeKeepSeconds is how long a resident node keeps such a connection for the manager, from when it noticed the drop.
// The node may notice first (it read the end, or its silence check fired) while nothing told the manager: its next
// ping comes up to 30 s later and its silence check takes 15 s more, then it tries. The node keeps it past all that.
const ResumeKeepSeconds = 60

// ControlLane and BulkLane say which messages of a framed node connection go on those lanes (rpc.Peer.EnableLanes,
// AGENTS/protocol/protocol.md "Lanes"): a method names a request and its answer, an event itself. Every other request and
// answer goes on the interactive lane, every other event on the events lane, rpc.cancel on control. Both ends use these
// lists; a name one end does not know only changes the order its own side writes in.
var (
	// ControlLane: the heartbeat, and the port streams' credit, which bulk waits for.
	ControlLane = []string{"ping", "stream.ack"}
	// BulkLane: what carries a file's or a package's bytes, and a forwarded port's.
	BulkLane = []string{"file.chunk", "file.read", "file.upload.chunk", "node.update.chunk", "stream.data"}
)

// Error codes in the manager's answers to a resident node's replayed notifications (a notify with spool_id,
// AGENTS/protocol/protocol.md "When the manager is away"). Both mean "not now, through no fault of the notification": the node
// keeps it without counting a try, and only its age limits it.
const (
	// ErrSpoolBusy: the manager is still handing an earlier try of it to the hub.
	ErrSpoolBusy = "spool_busy"
	// ErrHubAway: the manager has no connection to the hub right now.
	ErrHubAway = "hub_away"
)

// Required are the capabilities a manager built from this code cannot drive a node without.
var Required = []string{Sessions}

// The programs a node can run as (node.info's program): personad, everything (it may run a hub or a manager too), or
// persona-node, the device's own. A node from before program was reported leaves
// it out: it is personad.
const (
	ProgramPersonad    = "personad"
	ProgramPersonaNode = "persona-node"
)

// RestartExitCode is how a resident node on Windows, which has no exec, asks its supervisor to start the installed
// program again at once: it exits with this code after an update or a rollback put another file in place
// (nodeupdate.Restart), and persona-link's scheduled-task supervisor restarts it without its usual delay.
const RestartExitCode = 75

// AgentSendSettings lets a supervised send apply a model or effort to its existing conversation.
const AgentSendSettings = "agent_send.settings.v1"

const SessionToolPreparation = "session_tools.prepare.v1"

// Announced is what a node built from this code announces.
var Announced = []string{NativeInterrupt, InterruptQueue, AgentSendSettings, SessionToolPreparation, SourcePermissions, OwnerControls, SessionSkills, CreationReceipt, PersonaContracts, MCPWait, Sessions, SessionEchoStatus, ModelConfiguration, AssistantConfigDir, AssistantSupervisionInstructions, AssistantServiceTier, SessionStartSpeed, SpeedOverrides, TaskExecution, WorktreeReclaim, TaskInput, NodeUpdate, MachineUID, HerdrServer, PluginNodeCall, Ultracode, Preview, Clipboard, LauncherSwitch, ModelHTTP, EngineSwitch, ModelRun, PaneCwd, NodeUpdateIdle, PaneNewSpace, MachineDiagnose, StartGoal, StartContinue, LauncherCheckAssistantTurn, StartAnswer, AssistantToolSearchFallback, AgentDirsBlocked, NodeLanes, ResumeOutsideHealth, DenyDirs}

// CreationReceipt preserves opaque creation IDs on every ordinary new-start path.
const CreationReceipt = "creation_receipt.v1"

// These methods are emitted only by the devices manager after owner verification.
const (
	OwnerInterrupt  = "session.owner_interrupt"
	OwnerCardAnswer = "codex.owner_answer"
)

// SourceSend is emitted only by a devices manager holding source provenance.
const SourceSend = "session.source_send"

// UsageFileWindows is announced by managers that replace scoped file usage windows.
const UsageFileWindows = "usage_file_windows_v1"

// NodeInfoQuery is sent by the manager during connection setup.
type NodeInfoQuery struct {
	ManagerFeatures []string `json:"manager_features,omitempty"`
}
