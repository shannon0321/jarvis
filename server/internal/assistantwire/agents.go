package assistantwire

import (
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- the Agents business: the manager's ----
//
// The manager triages an agent's turn once it ends (rules first, then a model), sends "Continue" after a transient model
// error, wakes an agent when what it waits for should be over, and opens a card for what the user is to decide; it
// names the tabs of new agents and says what a new or resumed agent runs on ("Models" › Agents, a model picked for one
// start). The hub only carries it: it tells the manager what happened (session.turn_started / turn_ended,
// session.seen), shows what the manager reports (Snapshot.Work on the session lists, the cards among
// Snapshot.Interactions) and asks it to fill in a start (agents.start_params, agents.resume_params, agents.tab_name).

// AgentsConfig is manager.json "agents" (Hello.Agents, over the hub's hello): what the manager does about agents'
// turns by default.
type AgentsConfig struct {
	Triage   TriageConfig   `json:"triage,omitzero"`
	Delegate DelegateConfig `json:"delegate,omitzero"`
	// LauncherHealth is manager.json agents.launcher_health: checking each machine's launchers.
	LauncherHealth LauncherHealthConfig `json:"launcher_health,omitzero"`
	// Review is manager.json agents.review: the independent reviewer of a supervised task's finished change (#2173,
	// docs/assistant/unified-entry.md "Independent review").
	Review ReviewConfig `json:"review,omitzero"`
	// EffectGate is manager.json agents.effect_gate: the commands Agents run only as an accepted request's effect piece.
	EffectGate proto.EffectGateConfig `json:"effect_gate,omitzero"`
}

// A2AConfig is the manager's A2A scope, its confirmed personal computers: Disabled on a standby manager.
type A2AConfig struct {
	Disabled bool `json:"-"`
}

// A2AToolNames are the A2A tools every session in scope gets, whatever its harness: the node binds their caller
// (CallerTools) and the A2A-only catalogs (session MCP tickets, daemons, `personad tool`) keep exactly these.
// Sessions are peers: a2a_send messages one, a2a_create starts one, a2a_read reads one's recent conversation (#13831).
var A2AToolNames = []string{"a2a_sessions", "a2a_read", "a2a_create", "a2a_send"}

func IsA2ATool(name string) bool {
	return slices.Contains(A2AToolNames, name)
}

// ReviewConfig is manager.json agents.review: when a supervised task's agent is judged done, a reviewer agent started
// with Launcher (a launcher on the agent's computer), Model and Effort (its defaults when empty) and Permission (a
// permission mode; default plan) reviews the change before the task waits for review. TimeoutMinutes bounds one
// review (default 30). Off unless Launcher is set: there is no default reviewer, so the review runs on a model the
// user picked, apart from the agents'.
type ReviewConfig struct {
	Launcher       string `json:"launcher,omitempty"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	Permission     string `json:"permission,omitempty"`
	TimeoutMinutes int    `json:"timeout_minutes,omitempty"`
}

// On: a reviewer launcher is configured.
func (c ReviewConfig) On() bool { return strings.TrimSpace(c.Launcher) != "" }

// Timeout is TimeoutMinutes, 30 minutes when unset.
func (c ReviewConfig) Timeout() time.Duration {
	if c.TimeoutMinutes <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(c.TimeoutMinutes) * time.Minute
}

// PermissionMode is Permission, plan when unset: the launcher reads and answers, it does not edit.
func (c ReviewConfig) PermissionMode() string {
	if p := strings.TrimSpace(c.Permission); p != "" {
		return p
	}
	return "plan"
}

// LauncherHealthConfig is manager.json agents.launcher_health: how often each machine's launchers are checked.
type LauncherHealthConfig struct {
	// Enabled: check on a schedule (unset: off). Off, failed starts are still recorded and
	// steer new agents away.
	Enabled *bool `json:"enabled,omitempty"`
	// IntervalMinutes between two checks of one launcher on one machine. Default 30.
	IntervalMinutes int `json:"interval_minutes,omitempty"`
}

// DelegateConfig is manager.json agents.delegate: an agent's question goes to the assistant before the user
type DelegateConfig struct {
	// Enabled: off unless true.
	Enabled *bool `json:"enabled,omitempty"`
	// TimeoutSeconds: how long the hub waits for the assistant before it asks the user as it would have. Default 180.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
	// Rules are the user's own, read with the built-in ones ("add the missing tests, don't ask me" …). They cannot take a red line off
	// the user: an answer that would set one off is left to them all the same.
	Rules string `json:"rules,omitempty"`
}

// On: the switch, off unless set true.
func (c DelegateConfig) On() bool { return c.Enabled != nil && *c.Enabled }

// Timeout is TimeoutSeconds, 3 minutes when unset.
func (c DelegateConfig) Timeout() time.Duration {
	if c.TimeoutSeconds <= 0 {
		return 3 * time.Minute
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

// TriageConfig is manager.json agents.triage: the limits, and the switches a hub whose user never saved them starts with
// (unset: off, but for transient_retry).
type TriageConfig struct {
	Enabled      *bool `json:"enabled,omitempty"`
	AutoContinue *bool `json:"auto_continue,omitempty"`
	Wake         *bool `json:"wake,omitempty"`
	Decide       *bool `json:"decide,omitempty"`

	// TransientRetry: the initial value of the transient_retry switch (unset: on): "Continue" after a transient model
	// error, as a rule, whether or not the triage itself is on.
	TransientRetry *bool `json:"transient_retry,omitempty"`
	// MaxRetries is retained for rolling compatibility; temporary model retries have no attempt limit.
	MaxRetries int `json:"max_retries,omitempty"`
	// RetryBaseSeconds: the first "Continue" after a transient error waits this long, each next one twice as long as
	// the one before (a rate limit four times as long). Default 15.
	RetryBaseSeconds int `json:"retry_base_seconds,omitempty"`
	// AccountExhaustionMaxRetries bounds automatic continuations for coding Agents, including task-leader Agents,
	// when the provider says no upstream account is available. All Assistant conversations keep their existing
	// recovery: main, leader and background-supervision chats, side chats, scheduled-task and health chats, and
	// meeting rooms. Zero (the default) disables these continuations; a positive value compares the shared consecutive
	// transient retry count with that bound. Ordinary transient failures are not limited by this setting.
	AccountExhaustionMaxRetries int `json:"account_exhaustion_max_retries,omitempty"`
	// MaxWakes: wakes for one wait before asking the user. Default 6.
	MaxWakes int `json:"max_wakes,omitempty"`
	// SettleSeconds: how long a stopped session stays stopped before its turn is triaged. Default 15.
	SettleSeconds int `json:"settle_seconds,omitempty"`
	// JustFinishedHours: how long after its turn ended a done turn nobody has seen stays Just finished on the lists
	// (proto.WorkState.JustFinished, #9751). Default 3.
	JustFinishedHours int `json:"just_finished_hours,omitempty"`
}

// WorkReport is the snapshot's work (Snapshot.Work): where each agent stands after its latest turn, as the manager
// found it. The hub puts a session's on the lists while the session is still stopped on that turn (Work.TurnAt), and
// none at all while On is false; what an agent shows while it works or asks on its own card is the hub's to say.
type WorkReport struct {
	On       bool          `json:"on"` // Settings › session triage is on
	Sessions []SessionWork `json:"sessions"`
}

// SessionWork is one session's work state in the report; Work.TurnAt is the end of the turn it is about.
type SessionWork struct {
	MachineID string          `json:"machine_id"`
	SessionID string          `json:"session_id"`
	Work      proto.WorkState `json:"work"`
}

// CodeGone is manager.action's refusal of an answer whose question or card is not there any more (answered, withdrawn,
// expired): final, the hub does not keep the answer to try again (any other error it does).
const CodeGone = "gone"

// WorkCardTool is the tool_name of the manager's cards about an agent's turn (among Snapshot.Interactions, answered
// like its other questions with manager.action): the lists put an agent's own question before one of these.
const WorkCardTool = "persona_triage"

// AgentOwnTools are the Persona tools an Agent Persona starts calls without a permission card (#4966,
// docs/integrations/claude-integration.md "Persona tools Agents call without a card"): the agent's own tools (the
// manager's agentToolNames) and a Supervisor Agent's task_review. The manager scopes each call to the session the
// node identifies and limits task_review to supervised work. The node allows them on the command line of Claude
// Agents it starts (--allowedTools). The phone's tools and connectors keep their own permissions.
var AgentOwnTools = []string{"report_to_supervisor", "task_review"}

// ManagerTools are Persona MCP calls authorized by the manager. This list
// excludes connectors, phone tools and direct command execution.
var ManagerTools = slices.Concat(ManagedSupervisorTools(), RoomTools, ConditionTools,
	DecisionTools, DecisionRequestTools, A2AToolNames, InboxTools, []string{
		"tool_info", "persona_call", "knowledge_search", "knowledge_read", "knowledge_scan", "knowledge_create", "knowledge_patch",
		"schedule_followup", "schedule_update", "schedule_state_set", "schedule_cancel", "list_followups",
		"machines_list", "machine_redeploy", "agents_list", "agent_archive", "persona_settings",
		"task_plan", "todo_list", "todo_create", "todo_update", "session_rollover",
	})

// AgentToolNames are the manager's tools of the agents (not the assistant's conversations), its agentToolNames:
// reporting to the supervisor. Each acts
// for the agent calling it, so the node names the session of the caller's pane for every one of them (CallerTools).
var AgentToolNames = []string{"report_to_supervisor"}

// CallerTools are the tools that act for the session calling them. A call that names no session goes as the session of
// the caller's pane, and the manager authorizes the tool for it. The list is made of the ones that define those tools,
// so a tool added there cannot be offered to an Agent and then reach the manager without its caller (#9089). task_plan
// is bound too, so the manager refuses a stale call in the Agent's own scope. machine_exec is a supervisor Agent's, for
// its workers' computers.
var CallerTools = slices.Concat(AgentToolNames, A2AToolNames, ManagedSupervisorTools(), ConditionTools,
	[]string{"task_plan", "secret_store", "persona_call", "machine_exec"})

// ProcessBoundTool: of CallerTools, one that reads or writes what only its caller may see (a mailbox, a secret). The
// node binds it to the calling process and never takes the pane or session a request names for it.
func ProcessBoundTool(name string) bool {
	return IsA2ATool(name) || name == "secret_store" || name == "persona_call"
}

const (
	// MethodAgentStartParams: AgentStartParams → AgentStartReply: an Agent the app starts (POST /api/v1/sessions), with
	// the effective launcher and acknowledgement. CodeBadRequest goes to the app as HTTP 400.
	MethodAgentStartParams = "agents.start_params"
	// MethodAgentResumeParams: AgentResumeParams → {params}: a message that resumes an Agent nothing says the launcher
	// of (started outside Persona), with the launcher and model it is to run on.
	MethodAgentResumeParams = "agents.resume_params"
	// EventSessionSeen: SessionSeen, one way: the user looked at a session in an app.
	EventSessionSeen = "session.seen"
)

// AgentStartParams is agents.start_params's params: Params are POST /api/v1/sessions's (the node's session.start);
// NameFrom is kept on the wire for backwards compatibility with older hubs. Lang
// is the app's language, the one a refusal is said in ("": the user's; an older hub sends none).
type AgentStartParams struct {
	MachineID string         `json:"machine_id"`
	Params    map[string]any `json:"params"`
	NameFrom  string         `json:"name_from,omitempty"`
	Lang      string         `json:"lang,omitempty"`
}

// AgentStartReply.Ack classifies the time to the node's reply after launcher
// resolution. A manager predating this contract omits it.
type AgentStartReply struct {
	Params       map[string]any `json:"params"`
	LauncherNote string         `json:"launcher_note,omitempty"`
	Ack          string         `json:"ack,omitempty"`
}

const (
	StartPending = "pending"
	StartReady   = "ready"
)

// AgentResumeParams is agents.resume_params's params: Params are the message's (the node's session.send; the hub
// sends none and puts the answer's over its own: a message may carry pictures).
type AgentResumeParams struct {
	MachineID string         `json:"machine_id"`
	SessionID string         `json:"session_id"`
	Params    map[string]any `json:"params"`
}

// SessionSeen is session.seen's params.
type SessionSeen struct {
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id"`
	At        time.Time `json:"at"`
}

// agentRoutes are the Agents business's routes the manager answers (agents_routes.go there): its switches, its
// numbers, renaming the tabs nobody named.
var agentRoutes = []string{
	"GET /api/v1/agents/display-settings",
	"PUT /api/v1/agents/display-settings",
	"GET /api/v1/agents/triage",
	"PUT /api/v1/agents/triage",
	"GET /api/v1/sessions/{mid}/{sid}/overview/background",
}

func init() { Routes = append(Routes, agentRoutes...) }

// AgentsDisplay is GET / PUT /api/v1/agents/display-settings' answer (and agents.display.get's, from the default
// manager): how the apps list Agents.
type AgentsDisplay struct {
	UseHerdrTabName bool `json:"use_herdr_tab_name"`
}

// AgentsDisplayPut requires an explicit choice, including false.
type AgentsDisplayPut struct {
	UseHerdrTabName *bool `json:"use_herdr_tab_name"`
}
