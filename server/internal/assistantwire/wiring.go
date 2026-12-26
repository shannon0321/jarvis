package assistantwire

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Settings › Wiring (assistant/wiring): what the owner's Agents have wired up, read only, and two brakes. Every route
// is a full-access device's: none has an extension scope. The wiring snapshot uses only manager state. The Android
// route probes enabled computers. Pause changes source availability, reload refreshes its catalog, and dry run
// only validates or matches.
const (
	WiringRoute        = "GET /api/v1/assistant/wiring"
	WiringBrickRoute   = "GET /api/v1/assistant/wiring/bricks/{id}"
	WiringTraceRoute   = "GET /api/v1/assistant/wiring/trace"
	WiringPauseRoute   = "POST /api/v1/assistant/wiring/pause"
	WiringDryRunRoute  = "POST /api/v1/assistant/wiring/dry-run"
	WiringAndroidRoute = "GET /api/v1/assistant/wiring/android"
)

func init() {
	Routes = append(Routes, WiringRoute, WiringBrickRoute, WiringTraceRoute, WiringPauseRoute, WiringDryRunRoute, WiringAndroidRoute)
}

// FeatureSettingsWiring is in the hello's features while the manager serves the routes above.
const FeatureSettingsWiring = "settings_wiring_v1"
const FeatureWiringSourceMachines = "wiring_source_machines_v1"
const FeatureWiringAndroidStatus = "wiring_android_status_v1"

type WiringAndroidStatusResponse struct {
	SourceID string                         `json:"source_id"`
	Machines []string                       `json:"machines"`
	Statuses map[string]proto.AndroidStatus `json:"statuses"`
}

// The codes of a wiring request that cannot be answered.
const (
	CodeWiringInvalid     = "wiring_invalid"      // a parameter the manager cannot read
	CodeWiringNotFound    = "wiring_not_found"    // no such row
	CodeWiringUnavailable = "wiring_unavailable"  // the store could not be read or written
	CodeWiringNotPausable = "wiring_not_pausable" // nothing can hold that one back
)

// The sections, lists and partitions of Wiring.
const (
	WiringTools = "tools"
	WiringHooks = "hooks"
	WiringInbox = "inbox"

	WiringListSources      = "sources"
	WiringListHooks        = "hooks"
	WiringListFlows        = "flows"
	WiringListRoles        = "roles"
	WiringListNodes        = "nodes"
	WiringListChannels     = "channels"
	WiringListRepositories = "repositories"

	WiringException = "exception"
	WiringRegular   = "regular"
	WiringInactive  = "inactive"
)

// The targets of a wiring operation.
const (
	WiringPauseHook     = "hook"
	WiringPauseSource   = "source"
	WiringPauseAllHooks = "all_hooks"
	WiringReloadSource  = "reload"
	WiringMachineSource = "source_machine"
)

const (
	MCPSourceMachine = "source_machine"
	MCPSourceAll     = "all"
)

// MCPSourceMachines describes where an MCP source runs and which sessions can see it.
type MCPSourceMachines struct {
	MachineID    string   `json:"machine_id,omitempty"`
	Machines     []string `json:"machines,omitempty"`
	MachineScope string   `json:"machine_scope,omitempty"`
}

func (m MCPSourceMachines) IDs() []string {
	ids := slices.Clone(m.Machines)
	if m.MachineID != "" {
		ids = append(ids, m.MachineID)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (m MCPSourceMachines) Scope() string {
	if m.MachineScope != "" {
		return m.MachineScope
	}
	if len(m.Machines) > 0 {
		return MCPSourceMachine
	}
	// The legacy machine ID sets the execution host; access still comes from the role.
	return MCPSourceAll
}

// Wiring is GET /api/v1/assistant/wiring: a header every section shares and one section's page. Nil and unobserved
// values are not zero: what has no evidence yet says so.
type Wiring struct {
	Section             string             `json:"section"`
	Revision            string             `json:"revision"` // of what is configured, not of what runs
	PolicyRevision      int64              `json:"policy_revision"`
	DeclarationRevision string             `json:"declaration_revision"`
	StartedAt           time.Time          `json:"started_at"` // the manager's: the trace starts there
	Floor               []string           `json:"floor"`      // tools no policy takes away, for the selected kind
	KernelInvariants    []string           `json:"kernel_invariants"`
	Capabilities        WiringCapabilities `json:"capabilities"`
	Alerts              WiringAlerts       `json:"alerts"`
	Exceptions          []WiringAlertGroup `json:"exceptions"`
	Launchers           []WiringLauncher   `json:"launchers"`
	Nodes               WiringNodeSummary  `json:"nodes"`
	Rules               WiringRules        `json:"rules"`
	ConfigError         string             `json:"config_error,omitempty"`
	Policy              *WiringActivation  `json:"policy,omitempty"` // the owner's tool policy, when there is one

	Tools *WiringToolSection  `json:"tools,omitempty"`
	Hooks *WiringHookSection  `json:"hooks,omitempty"`
	Inbox *WiringInboxSection `json:"inbox,omitempty"`
	List  WiringList          `json:"list"`
}

// WiringCapabilities say which safe operations this manager can carry out.
type WiringCapabilities struct {
	DryRun          bool `json:"dry_run"`
	GlobalHookPause bool `json:"global_hook_pause"`
	// HookPauseScope is what a global pause holds back: "manager" (the hooks it runs itself) and "extensions" (the ones
	// extensions add, on every computer). A computer's own hook files are not held.
	HookPauseScope []string `json:"hook_pause_scope,omitempty"`
	InboxRetry     bool     `json:"inbox_retry"` // POST /api/v1/inbox/runs/{run_id}/retry answers
}

// WiringAlerts are what needs a look; nil is not known, never none.
type WiringAlerts struct {
	TrippedHooks      *int  `json:"tripped_hooks"`
	OfflineNodes      *int  `json:"offline_nodes"`
	UncertainInbox    *int  `json:"uncertain_inbox"`
	OverflowRoles     *int  `json:"overflow_roles"`
	AllHooksPaused    *bool `json:"all_hooks_paused"`
	AwaitingApproval  *int  `json:"awaiting_approval"`
	DefinitionChanged *int  `json:"definition_changed"`
}

// The kinds of alert group.
const (
	WiringAlertTripped    = "tripped_hooks"
	WiringAlertOffline    = "offline_nodes"
	WiringAlertUncertain  = "uncertain_inbox"
	WiringAlertOverflow   = "overflow_roles"
	WiringAlertPaused     = "all_hooks_paused"
	WiringAlertAwaiting   = "awaiting_approval"
	WiringAlertChanged    = "definition_changed"
	WiringAlertConfig     = "config_error"
	WiringAlertSourceDown = "source_error"
)

// WiringAlertGroup is one kind of trouble, how much of it, and where to look.
type WiringAlertGroup struct {
	Kind  string       `json:"kind"`
	Count int          `json:"count"`
	Links []WiringLink `json:"links"`
}

// WiringLink is a place in the app: a row (brick), a section, the inbox, the connections or a computer.
type WiringLink struct {
	Type string `json:"type"` // brick | section | inbox | node
	ID   string `json:"id,omitempty"`
}

// WiringLauncher is a launcher the selected kind runs on and whether a named capability of it was seen.
type WiringLauncher struct {
	Name             string     `json:"name"`
	Capability       string     `json:"capability"`
	CapabilityStatus string     `json:"capability_status"` // confirmed | absent | unobserved
	ObservedAt       *time.Time `json:"observed_at,omitempty"`
}

// WiringNodeSummary counts the computers, and names up to three that are away.
type WiringNodeSummary struct {
	Total       int             `json:"total"`
	Online      int             `json:"online"`
	Offline     int             `json:"offline"`
	OfflineList []WiringNodeRef `json:"offline_list"`
}

// WiringNodeRef is a computer that is away.
type WiringNodeRef struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	LastObservedAt *time.Time `json:"last_observed_at,omitempty"`
}

// WiringRules would count the owner's standing rules; nothing reads them without possibly scanning the store's
// checkout, so they are unobserved.
type WiringRules struct {
	Coverage string `json:"coverage"`
}

// WiringActivation is where an approved definition stands: active, inactive, awaiting_approval or definition_changed
// (paused is apart from it).
type WiringActivation struct {
	ActivationState string `json:"activation_state"`
	ActiveRevision  int64  `json:"active_revision,omitempty"`
	PendingRevision int64  `json:"pending_revision,omitempty"`
	Paused          bool   `json:"paused,omitempty"`
}

// WiringList is the page of the section's collection: the exceptions first, on the same page allowance as the others,
// and each row once. The tool sources and the inbox rules stand in their section instead of here.
type WiringList struct {
	Name       string       `json:"name"`
	Counts     WiringCounts `json:"counts"`
	Exceptions []WiringRow  `json:"exceptions,omitempty"`
	Items      []WiringRow  `json:"items,omitempty"`
	Page       int          `json:"page"`
	TotalPages int          `json:"total_pages"`
	HasMore    bool         `json:"has_more"`
	NextCursor string       `json:"next_cursor,omitempty"`
	Reset      bool         `json:"reset,omitempty"` // the cursor was made for other filters: this is page 1 again
}

// WiringCounts add up: total = exceptions + regular + inactive, over every page.
type WiringCounts struct {
	Total      int `json:"total"`
	Exceptions int `json:"exceptions"`
	Regular    int `json:"regular"`
	Inactive   int `json:"inactive"`
}

// WiringRow is one row of any collection; the facts of its kind are written beside the common ones.
type WiringRow struct {
	ID              string       `json:"id"`
	Kind            string       `json:"kind"` // tool_source | hook | inbox_rule | channel_plugin | inbox_connector | http_ingest | role | node
	Title           string       `json:"title"`
	Name            string       `json:"name,omitempty"`
	Summary         string       `json:"summary,omitempty"`
	Enabled         bool         `json:"enabled"`
	Paused          bool         `json:"paused,omitempty"`
	Pausable        bool         `json:"pausable,omitempty"` // POST pause can hold it back
	State           string       `json:"state"`
	Origin          string       `json:"origin,omitempty"`
	Author          string       `json:"author,omitempty"`
	ExceptionReason string       `json:"exception_reason,omitempty"`
	Partition       string       `json:"partition,omitempty"`
	Links           []WiringLink `json:"links,omitempty"`
	ActivationState string       `json:"activation_state,omitempty"`
	ActiveRevision  int64        `json:"active_revision,omitempty"`
	PendingRevision int64        `json:"pending_revision,omitempty"`
	Coverage        string       `json:"coverage,omitempty"` // observed | partial | unobserved
	LastObservedAt  *time.Time   `json:"last_observed_at,omitempty"`
	RuleID          string       `json:"rule_id,omitempty"`
	EagerBytes      int          `json:"eager_bytes,omitempty"`

	*WiringSourceFacts
	*WiringHookFacts
	*WiringFlowFacts
	*WiringChannelFacts
	*WiringRoleFacts
	*WiringNodeFacts
}

// WiringSourceFacts is a tool source: where its tools come from and how many are declared up front (eager), loaded
// through persona_call (lazy), turned off by the owner's policy (off) or asked about before they run (ask).
type WiringSourceFacts struct {
	Machines              []string `json:"machines,omitempty"`
	MachineScope          string   `json:"machine_scope,omitempty"`
	ConfigurableByMachine bool     `json:"configurable_by_machine,omitempty"`
	ServerID              string   `json:"server_id"`
	Transport             string   `json:"transport"` // builtin | connector | extension | stdio | streamable-http
	RunOn                 string   `json:"run_on"`    // manager | computers
	Health                string   `json:"health"`    // ready | stopped | disabled | unauthenticated | limited | error | tripped | unobserved
	SecretIsolated        bool     `json:"secret_isolated,omitempty"`
	Eager                 int      `json:"eager"`
	Lazy                  int      `json:"lazy"`
	Off                   int      `json:"off"`
	Ask                   int      `json:"ask"`
	Overrides             int      `json:"overrides"` // tools the owner's policy moved or asks about
}

// WiringHookFacts is a hook rule. A counter is there only when something was recorded: none is not zero.
type WiringHookFacts struct {
	Event             string     `json:"event"`
	Plane             string     `json:"plane"` // node | manager
	Mode              string     `json:"mode"`  // gate | observe
	Handler           string     `json:"handler"`
	Action            string     `json:"action,omitempty"` // a declarative rule's answer
	Closed            bool       `json:"closed,omitempty"` // stopped by the breaker, and still refusing what it matches
	HitsSinceStart    *int       `json:"hits_since_start,omitempty"`
	RunsSinceStart    *int       `json:"runs_since_start,omitempty"`
	BlockedSinceStart *int       `json:"blocked_since_start,omitempty"`
	LastHitAt         *time.Time `json:"last_hit_at,omitempty"`
	CounterWindow     string     `json:"counter_window"` // since_start | retained
}

// WiringFlowFacts is an inbox rule over the last day.
type WiringFlowFacts struct {
	Sources   []string `json:"sources"`
	Group     string   `json:"group"` // gate (filed, no model) | consume
	Delivered int      `json:"delivered"`
	Waiting   int      `json:"waiting"`
	Uncertain int      `json:"uncertain"`
	Failed    int      `json:"failed"`
	Gated     int      `json:"gated"`
}

// WiringChannelFacts is a way in: a chat plugin that talks with the main conversation, a connector the inbox pulls
// from, or an address that pushes to the inbox.
type WiringChannelFacts struct {
	Class             string        `json:"class"`            // chat_plugins | connectors | http_push
	Source            string        `json:"source,omitempty"` // the id an inbox rule's sources name
	Toggle            *WiringToggle `json:"toggle,omitempty"`
	TrustSelfReported bool          `json:"trust_self_reported,omitempty"`
	RulesCount        int           `json:"rules_count,omitempty"`
	DirectMain        bool          `json:"direct_main,omitempty"`
	Received          int           `json:"received,omitempty"` // pushes in the last seven days
	LastEventAt       *time.Time    `json:"last_event_at,omitempty"`
}

// WiringToggle is the switch that turns a channel on and off: PUT
// /api/v1/extensions/{extension}/-/contributions/{point}/{id} {enabled}.
type WiringToggle struct {
	Extension string `json:"extension"`
	Point     string `json:"point"`
	ID        string `json:"id"`
}

// WiringRoleFacts is what a kind of conversation declares, as list=roles has it.
type WiringRoleFacts struct {
	LazyCount     int `json:"lazy_count"`
	OverflowCount int `json:"overflow_count"`
}

// WiringNodeFacts is a computer, as list=nodes has it.
type WiringNodeFacts struct {
	Online bool `json:"online"`
}

// WiringToolSection is the Tools section: the selected kind of conversation and its sources.
type WiringToolSection struct {
	Kind        string             `json:"kind"`
	Role        string             `json:"role,omitempty"`
	RoleOptions []WiringRoleOption `json:"role_options"`
	Roles       []WiringRole       `json:"roles"` // the selected one alone
}

// WiringRoleOption is a kind of conversation that can be selected.
type WiringRoleOption struct {
	Kind string `json:"kind"`
}

// WiringRole is what the selected kind declares up front and behind persona_call, and against which cap.
type WiringRole struct {
	Kind            string      `json:"kind"`
	Role            string      `json:"role"`
	Launcher        string      `json:"launcher,omitempty"`
	Scope           string      `json:"scope"` // discovery: what a new conversation of the kind lists
	EagerBytes      int         `json:"eager_bytes"`
	LazyCount       int         `json:"lazy_count"`
	BudgetBytes     int         `json:"budget_bytes,omitempty"`
	BudgetKind      string      `json:"budget_kind,omitempty"` // agy_declarations
	BudgetApplies   bool        `json:"budget_applies"`        // the kind's launcher is Antigravity's now
	Overflow        []string    `json:"overflow"`              // up front, but Antigravity keeps behind persona_call
	OverflowCount   int         `json:"overflow_count"`
	TokenStatus     string      `json:"token_status"` // unobserved: bytes are never called tokens
	ServerSummaries []WiringRow `json:"server_summaries"`
}

// WiringHookSection is the Hooks section: the phase chosen and how many rules each has.
type WiringHookSection struct {
	Phase       string         `json:"phase"`
	PhaseCounts map[string]int `json:"phase_counts"`
}

// WiringInboxSection is the Channels and inbox section.
type WiringInboxSection struct {
	Flow          *InboxFlowSnapshot   `json:"flow,omitempty"`
	Window        string               `json:"window"` // 24h
	UncertainOpen *int                 `json:"uncertain_open,omitempty"`
	NextFlushAt   *time.Time           `json:"next_flush_at,omitempty"`
	SettledDays   int                  `json:"settled_days"`   // how long a handled receipt is kept
	AttentionDays int                  `json:"attention_days"` // and a failed or uncertain one
	Source        string               `json:"source,omitempty"`
	Groups        []WiringChannelGroup `json:"groups"`
	Channels      []WiringRow          `json:"channels,omitempty"`
	Flows         []WiringRow          `json:"flows"`
	Coverage      WiringInboxCoverage  `json:"coverage"`
}

// WiringChannelGroup counts one class of ways in, and those of it that want a look.
type WiringChannelGroup struct {
	Class     string `json:"class"`
	Count     int    `json:"count"`
	Attention int    `json:"attention,omitempty"`
}

// WiringInboxCoverage says which of the two halves was read.
type WiringInboxCoverage struct {
	Flow     string `json:"flow"`
	Channels string `json:"channels"`
}

// WiringBrick is one row opened (GET .../bricks/{id}).
type WiringBrick struct {
	Row   WiringRow          `json:"row"`
	Tools *WiringSourceTools `json:"tools,omitempty"`
	Hook  *WiringHookDetail  `json:"hook,omitempty"`
	Flow  *WiringFlowDetail  `json:"flow,omitempty"`
}

// WiringSourceTools are a source's tools for one kind of conversation: by default those the floor, the owner or the
// kind decides about, the progressive ones folded into a count until include_lazy=1 asks for them.
type WiringSourceTools struct {
	Kind            string       `json:"kind"`
	Items           []WiringTool `json:"items"`
	Total           int          `json:"total"` // across the pages, the folded ones left out
	FoldedLazyCount int          `json:"folded_lazy_count"`
	Page            int          `json:"page"`
	TotalPages      int          `json:"total_pages"`
}

// WiringTool is one tool; exposure says when it loads, approval whether a call waits for the owner.
type WiringTool struct {
	Name     string `json:"name"`
	Exposure string `json:"exposure"` // eager | lazy | off
	Approval string `json:"approval"` // allow | ask
	Floor    bool   `json:"floor,omitempty"`
	Override bool   `json:"override,omitempty"`
	Overflow bool   `json:"overflow,omitempty"`
	Bytes    int    `json:"bytes,omitempty"`
}

// WiringHookDetail is a rule's declaration, redacted and bounded, and its latest recorded events.
type WiringHookDetail struct {
	Event                string           `json:"event"`
	Plane                string           `json:"plane"`
	Mode                 string           `json:"mode"`
	OriginFile           string           `json:"origin_file"`
	RawDeclaration       string           `json:"raw_declaration"`
	DeclarationTruncated bool             `json:"declaration_truncated,omitempty"`
	Recent               []WiringTraceRow `json:"recent"`
}

// WiringFlowDetail is an inbox rule's latest receipts.
type WiringFlowDetail struct {
	Runs []InboxDeliverySummary `json:"runs"`
}

// WiringTrace is GET .../trace: newest first, from the manager's memory since it started.
type WiringTrace struct {
	Items      []WiringTraceRow `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
	Coverage   WiringCoverage   `json:"coverage"`
}

// The domains and outcomes of a trace row.
const (
	WiringDomainTool   = "tool"
	WiringDomainHook   = "hook"
	WiringDomainInbox  = "inbox"
	WiringDomainA2A    = "a2a"
	WiringDomainWiring = "wiring"

	WiringOutcomeAllowed     = "allowed"
	WiringOutcomeDenied      = "denied"
	WiringOutcomeAsked       = "asked"
	WiringOutcomeFailed      = "failed"
	WiringOutcomeUncertain   = "uncertain"
	WiringOutcomeSuppressed  = "suppressed"
	WiringOutcomeTransformed = "transformed"
	WiringOutcomePassed      = "passed"
	WiringOutcomePaused      = "paused"
	WiringOutcomeResumed     = "resumed"
	WiringOutcomeSent        = "sent"      // a message to another Agent was taken
	WiringOutcomeDelivered   = "delivered" // an Inbox delivery reached its conversation
	WiringOutcomeSkipped     = "skipped"   // an Inbox delivery had nothing left to send
)

// WiringTraceRow is one thing the manager saw happen: metadata only, never arguments, results, addresses or secrets.
type WiringTraceRow struct {
	Seq            int64     `json:"seq"`
	At             time.Time `json:"at"`
	Domain         string    `json:"domain"`
	SourceID       string    `json:"source_id,omitempty"`
	Event          string    `json:"event"`
	Plane          string    `json:"plane"`
	PolicyRevision int64     `json:"policy_revision,omitempty"`
	Stage          string    `json:"stage"`
	RuleID         string    `json:"rule_id,omitempty"`
	BrickID        string    `json:"brick_id,omitempty"`
	Session        string    `json:"session,omitempty"`
	CausationID    string    `json:"causation_id,omitempty"`
	InvocationID   string    `json:"invocation_id,omitempty"`
	ReceiptID      string    `json:"receipt_id,omitempty"`
	DurationMS     int64     `json:"duration_ms,omitempty"`
	Outcome        string    `json:"outcome"`
}

// WiringCoverage says how much of the past the trace holds. restarted and resnapshot_required end a continuation: the
// app reads the newest page again only when the owner asks.
type WiringCoverage struct {
	StartedAt          time.Time       `json:"started_at"`
	RingWrapped        bool            `json:"ring_wrapped"`
	Restarted          bool            `json:"restarted"`
	OfflineNodes       []WiringNodeRef `json:"offline_nodes"`
	OfflineCount       int             `json:"offline_count"`
	EarliestSeq        int64           `json:"earliest_seq"`
	NewestSeq          int64           `json:"newest_seq"`
	ResnapshotRequired bool            `json:"resnapshot_required"`
	// Unobserved names what nothing records: what a computer's own hooks do, for one.
	Unobserved []string `json:"unobserved"`
}

// WiringPauseRequest is POST .../pause: a hook or a tool source by its row id, or every user hook. Resuming restores
// only what the owner had approved.
type WiringPauseRequest struct {
	Target    string `json:"target"`
	ID        string `json:"id,omitempty"`
	Paused    *bool  `json:"paused"`
	MachineID string `json:"machine_id,omitempty"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

// WiringPauseResult is what holds afterwards.
type WiringPauseResult struct {
	Target          string    `json:"target"`
	ID              string    `json:"id,omitempty"`
	Paused          bool      `json:"paused"`
	ActivationState string    `json:"activation_state,omitempty"`
	AllHooksPaused  bool      `json:"all_hooks_paused"`
	Machines        *[]string `json:"machines,omitempty"`
}

// MCPSourceReloadResult is the approved source and the tools discovered at its existing revision.
type MCPSourceReloadResult struct {
	ID    string   `json:"id"`
	Tools []string `json:"tools"`
}

// WiringDryRunRequest is POST .../dry-run: one invocation to match or one settings document to validate.
type WiringDryRunRequest struct {
	Event      string          `json:"event"`
	RuleID     string          `json:"rule_id,omitempty"` // that rule alone
	ToolName   string          `json:"tool_name,omitempty"`
	ToolKind   string          `json:"tool_kind,omitempty"`
	Command    string          `json:"command,omitempty"`
	Path       string          `json:"path,omitempty"`
	Cwd        string          `json:"cwd,omitempty"`
	Role       string          `json:"role,omitempty"`
	Harness    string          `json:"harness,omitempty"`
	SignalKind string          `json:"signal_kind,omitempty"`
	MCPImport  json.RawMessage `json:"mcp_import,omitempty"`
	LegoBundle json.RawMessage `json:"lego_bundle,omitempty"`
}

// WiringDryRun is which rules would match, in the order they would run. Nothing runs: Executed is always false.
type WiringDryRun struct {
	Event      string            `json:"event"`
	Plane      string            `json:"plane"`
	Matches    []WiringDryMatch  `json:"matches"`
	Evaluated  int               `json:"evaluated"`
	Invalid    []string          `json:"invalid"` // rules whose matcher does not compile, so match nothing
	AllPaused  bool              `json:"all_hooks_paused"`
	Unobserved []string          `json:"unobserved"`
	Executed   bool              `json:"executed"`
	Validation *ValidationReport `json:"validation,omitempty"`
	Preview    json.RawMessage   `json:"preview,omitempty"` // the settings planner's effects, including role and budget impact
}

// WiringDryMatch is a rule that matched and what it would do.
type WiringDryMatch struct {
	ID            string `json:"id"`
	RuleID        string `json:"rule_id"`
	Title         string `json:"title"`
	Order         int    `json:"order"`
	Handler       string `json:"handler"`
	Action        string `json:"action,omitempty"`
	FailurePolicy string `json:"failure_policy,omitempty"`
	WouldExecute  string `json:"would_execute_handler,omitempty"` // command | http | extension
	Paused        bool   `json:"paused,omitempty"`
}
