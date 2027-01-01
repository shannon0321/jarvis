package assistantwire

import (
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
)

// ---- the bus ----

// AssistantID is the bus identity the assistant connects as (a manager's token, hub/bustokens.go).
const AssistantID = "assistant"

// ReloadRefusal marks an offline error sent before dispatch.
const ReloadRefusal = `{"manager_reloading":true}`

// CompletesWork identifies tool calls that can settle work already admitted.
// They still use ordinary authorization and reply accounting during a drain.
func CompletesWork(name string) bool {
	switch name {
	case "interaction_answer", "ask_escalate", "decision_complete", "report_to_supervisor", "task_review", "lease_release":
		return true
	}
	return false
}

func IsReloadRefusal(err error) bool {
	var refusal interface {
		WireError() (string, json.RawMessage)
	}
	if !errors.As(err, &refusal) {
		return false
	}
	code, detail := refusal.WireError()
	var data struct {
		Reloading bool `json:"manager_reloading"`
	}
	return code == CodeAssistantOffline && json.Unmarshal(detail, &data) == nil && data.Reloading
}

// Capabilities a manager names in manager.hello's capabilities (stable names: never renamed or reused).
const (
	// CapabilityNodeRollout: the manager updates computers by itself only through its cautious rollout
	// (internal/devices/rollout), so the hub tells it the default "on" of auto_update_nodes; a manager without it is told
	// "on" only where somebody chose it.
	CapabilityNodeRollout = "node.rollout"
	// CapabilityConfigOwn: the manager reads its own sections of the configuration from its manager.json (owner,
	// notes, Agents, the models, a card's wait): the hello does not carry them any more, and a
	// manager without it runs on its built-in defaults.
	CapabilityConfigOwn = "config.own"
	// CapabilityAgentSessionArchives: the manager owns recoverable Codex/Claude archives.
	CapabilityAgentSessionArchives = "agent_session_archives"
	// CapabilityAgentNaming: ordinary full-user renames record manual intent before node dispatch.
	CapabilityAgentNaming = "agent_naming.v1"
	// CapabilitySessionsSideFold: the manager folds a Claude desktop app's side sessions (parent_agent_id) under the
	// session they were started from, folded_as "side", with folded_side and the children's sides rollup
	// (AGENTS/protocol/protocol.md "Session hierarchy", #7944). The hub lists the sessions_side_fold feature only while
	// every manager that carries Agents names it; until then clients keep drawing side sessions as rows.
	CapabilitySessionsSideFold = "sessions_side_fold"
	// CapabilityAgentSessionArchiveClose: the manager's archive also takes ?close=1, "Archive and close", which closes
	// the agent on its computer (session.retire) once archived (AGENTS/protocol/protocol.md "Agent session archives").
	CapabilityAgentSessionArchiveClose = "agent_session_archive_close"
	// CapabilityMachinesOwn: the manager keeps its own list of computers in its manager.json and takes the hub's edits
	// of it (devicewire MethodMachinesPut / Remove / Get) once the hub hands it MachinesOwn
	CapabilityMachinesOwn = "machines.own"
	// CapabilityTaskInput: the manager validates and saves structured scheduled prompts.
	CapabilityTaskInput = "task_input"
	// CapabilityAssistantSegments promises persistent logical routing and explicit switches.
	CapabilityAssistantSegments = "assistant_segments"
	// CapabilityAssistantStartServiceTier: the manager forwards a new conversation's native service_tier to the node,
	// which acknowledges it before the first turn (#6240). The hub lists the feature only for the default manager and
	// refuses an explicit tier sent to a manager that does not name this capability.
	CapabilityAssistantStartServiceTier = "assistant_start_service_tier"
	// CapabilityHTTPBodyStream: the manager takes MethodHTTPStreamed, a forwarded request whose body comes on a relay
	// stream of its own instead of inside the bus message (#6574). The hub sends a large body that way only to a
	// manager that names it; any other gets MethodHTTP as before.
	CapabilityHTTPBodyStream = "http_body_stream"
	// CapabilityMCPWait: the manager accepts enum-only mcp.wait updates through devices.notify for an explicitly
	// opted-in MCP call. The hub sends them only when this capability and the call's opaque id are both present.
	CapabilityMCPWait = "mcp_wait_v1"
	// CapabilityTodoView: the manager works out each to-do's view (#10226, TodoSummary): `view` on every row of
	// GET /api/v1/todos and on GET /api/v1/todos/{id}, and the list's `counts` (AGENTS/protocol/protocol.md, the to-dos
	// rows). The hub lists the todo_view feature only while every manager whose to-dos it merges names it; until then
	// clients keep their own rules, and draw a row without `view` as before.
	CapabilityTodoView = "todo_view"
	// CapabilityTodoTimeline: GET /api/v1/todos/{id} carries the rounds the paper shows (#10465), how many there are,
	// the to-do's results and what changed since the owner looked (TodoItemDetail). The hub lists the todo_timeline
	// feature only while every manager whose to-dos it merges names it; until then clients draw none of them.
	CapabilityTodoTimeline = "todo_timeline"
	// CapabilityTodoImages: the manager creates to-dos with images and serves their private bytes (#11084). The hub
	// lists todo_images only while every manager whose to-dos it merges names it, so an older manager never receives an
	// image create it would silently drop. Existing image metadata and byte reads remain available on capable managers.
	CapabilityTodoImages = "todo_images"
)

// BodyStream is where MethodHTTPStreamed's body comes from: the relay the hub holds with ID (devicewire.RelayPath
// ?id=, only the manager the request is for may take it), which carries exactly Size bytes as a body stream
// (bus.WriteBody) and then closes normally.
type BodyStream struct {
	ID   string `json:"id"`
	Size int64  `json:"size"`
}

// The methods and events, by direction. The assistant's handshake is manager.hello {id, host, os, arch, deploy,
// version, capabilities}; its answer is Hello (with the hub's name, role and managers besides).
const (
	// The assistant calls the hub (Hub).
	MethodHello          = "manager.hello"
	MethodDevice         = "device.call"
	MethodApp            = "app.call"
	MethodNotify         = "notify.request"
	MethodSnapshot       = "manager.snapshot"
	SessionRolloverEvent = "session_rollover"
	EventBroadcast       = "ws.broadcast" // one way

	// The hub calls the assistant (Handler).
	// MethodDrainReplies is also its manager.hello capability. A departing Hub
	// asks the Manager to finish passive waits and flush replies before closing the bus.
	MethodDrainReplies = "manager.drain_replies"
	MethodHTTP         = "http.request" // HTTPRequest → HTTPResponse
	// MethodHTTPStreamed is MethodHTTP for a large body: HTTPRequest without Body, with BodyStream saying where the
	// body comes from. The manager reads it whole before the route runs, so the bus carries no message of its size
	// and other calls are not held up behind it (#6574). A body that does not arrive whole is refused with
	// CodeBodyIncomplete before anything runs.
	MethodHTTPStreamed = "http.request_streamed"
	MethodTools        = "assistant.tools"
	MethodTool         = "assistant.tool"
	MethodContext      = "assistant.context"
	MethodAction       = "manager.action"

	// The hub tells the assistant (one way).
	EventUserSpoke           = "session.user_spoke"
	EventUserStopped         = "session.user_stopped" // the user stopped an assistant conversation's turn in an app
	EventTurnStarted         = "session.turn_started"
	EventTurnEnded           = "session.turn_ended"
	EventSessionsChanged     = "sessions.changed"
	EventInteractionResolved = "interaction.resolved"
	EventInteractionRaised   = "interaction.raised"
	EventUpdated             = "manager.updated" // Hello again: hub.json's assistant section or the machines changed
	EventResync              = "manager.resync"  // {}: report the whole snapshot again

	// EventStartEnded (StartEnded): how an app's start the node ran before answering went (POST /api/v1/sessions).
	EventStartEnded = "session.start_ended"

	// EventConversationSent (ConversationSent): how an app's message to one of the assistant's conversations went, as
	// the hub sent it (the north star's availability). An older manager ignores it.
	EventConversationSent = "session.assistant_sent"
)

// DispatchGuardTools are the assistant tools an opt-in dispatch guard may hide and refuse for an explicitly named
// conversation. List filtering and call admission use the same names, so a hidden tool is not left callable.
var DispatchGuardTools = []string{"task_plan", "agent_start", "conversation_send"}

// Error codes that cross the bus where a Go error would lose its kind (rpc.Error.Code).
const (
	CodeNoDevice         = "no_device"         // ErrNoDevice
	CodeMachineOffline   = "machine_offline"   // the machine's node is not connected (apierr.ErrOffline)
	CodeNodeClosed       = "node_closed"       // the link to the machine's node dropped during the call (rpc.ErrClosed)
	CodeStaleSnapshot    = "stale_snapshot"    // ErrStaleSnapshot
	CodeAssistantOffline = "assistant_offline" // the hub has no connection from the assistant
	// CodeLauncherOtherKind: a launcher of another agent kind picked for a message in an existing assistant
	// conversation (Data: conversation_agent, launcher, launcher_agent, delivered "none"): the hub answers 409, nothing
	// was sent, and the conversation keeps its agent (#4662).
	CodeLauncherOtherKind = "launcher_other_kind"
	// CodeConversationBusy means the current operation must wait for the conversation to become idle.
	CodeConversationBusy = "busy"
	// CodeTaskDirectoryMissing distinguishes a missing directory from permission and validation failures.
	CodeTaskDirectoryMissing = "task_directory_missing"
	// CodeBodyIncomplete: MethodHTTPStreamed's body did not arrive whole (the relay was not there, broke or carried
	// another size). Nothing ran: the hub sends the request again as MethodHTTP.
	CodeBodyIncomplete = "body_incomplete"
)

// HTTPRequest is http.request's params: an app's request on one of Routes, with an escaped URL path (header without
// the hub's credentials and hop-by-hop headers, the asking device's role in RoleHeader; body as base64).
// HandoffApprover is set by the hub on a card's answer from a device that may approve a hand-off card; Human on a new
// conversation a person's own app opens.
type HTTPRequest struct {
	// ModeActor is authenticated display provenance, never supplied by HTTP headers or a request body.
	ModeActor *devicewire.Actor `json:"mode_actor,omitempty"`
	// OwnerAnswer is the hub's verified full-device provenance for a relayed card answer.
	// It never comes from HTTP headers or the resolution body.
	Scoped          *ScopedIdentity    `json:"scoped_identity,omitempty"`
	Decision        *DeviceDecision    `json:"device_decision,omitempty"`
	OwnerAnswer     bool               `json:"owner_answer,omitempty"`
	Caller          *devicewire.Caller `json:"caller,omitempty"`
	HandoffApprover *HandoffApprover   `json:"handoff_approver,omitempty"`
	// Human is the hub's word that a person's own app opens this conversation (POST /api/v1/assistant/conversations
	// with a full device's credential, decided as for SendParams.Human): its first message counts as theirs
	// (WithHumanStart). Set by the hub on that route only, never from the request; an older hub never sends it.
	Human bool `json:"human,omitempty"`
	// ReplyInput marks a legacy authenticated app start for missing-reply recovery, as in SendParams.
	ReplyInput bool                `json:"reply_input,omitempty"`
	Method     string              `json:"method"`
	Path       string              `json:"path"`
	Query      string              `json:"query,omitempty"`
	Header     map[string][]string `json:"header,omitempty"`
	// BodyStream is set on MethodHTTPStreamed only, in place of Body: where the body comes from.
	BodyStream *BodyStream `json:"body_stream,omitempty"`
	// Body stays the last field: hub/bus_forward.go httpParams appends it to the rest as written.
	Body []byte `json:"body,omitempty"`
}

// HTTPResponse is http.request's answer, written back to the app unchanged.
type HTTPResponse struct {
	Status int                 `json:"status"`
	Header map[string][]string `json:"header,omitempty"`
	Body   []byte              `json:"body,omitempty"`
}

// WaitingRoutes are those of Routes whose answer waits until there is news: the hub tells the manager when their
// caller leaves (rpc.Cancelable), and the time one takes is no sign of a slow hub.
var WaitingRoutes = []string{RoomSyncRoute}

// Routes are the routes the assistant answers (net/http patterns): the hub relays the apps' requests on them as
// http.request. The assistant registers exactly these (assistant.TestRoutesAreTheWireOnes).
var Routes = []string{
	"GET /api/v1/sessions/archived",
	"POST /api/v1/sessions/{mid}/{sid}/archive",
	"POST /api/v1/sessions/{mid}/{sid}/unarchive",
	"GET /api/v1/assistant/conversations/{id}/always",
	"DELETE /api/v1/assistant/conversations/{id}/always/{hash}",
	"POST /api/v1/assistant/conversations/{id}/undelivered/{msg}/retry",
	"DELETE /api/v1/assistant/conversations/{id}/undelivered/{msg}",
	"GET /api/v1/assistant/conversations/{id}/feed",
	"POST /api/v1/assistant/conversations/{id}/route",
	"GET /api/v1/assistant/tasks",
	"GET /api/v1/assistant/tasks/cron",
	"POST /api/v1/assistant/tasks",
	"POST /api/v1/assistant/tasks/input-context",
	"PUT /api/v1/assistant/tasks/{id}",
	"DELETE /api/v1/assistant/tasks/{id}",
	"POST /api/v1/assistant/tasks/{id}/run",
	"POST /api/v1/assistant/tasks/{id}/skip-next",
	"DELETE /api/v1/assistant/tasks/{id}/skip-next",
	"POST /api/v1/assistant/tasks/{id}/fresh",
	"GET /api/v1/assistant/repositories",
	"POST /api/v1/assistant/repositories",
	"GET /api/v1/assistant/saved-prompts",
	"POST /api/v1/assistant/saved-prompts",
	"PUT /api/v1/assistant/saved-prompts/{id}",
	"GET /api/v1/assistant/runs",
	// The todos (the assistant's todos.go).
	"GET /api/v1/todos",
	"GET /api/v1/todos/{id}",                // one to-do as the list has it, with its view
	"GET /api/v1/todos/{id}/images/{image}", // one attached picture's exact bytes (todo_images.go, #11084)
	"GET /api/v1/todos/{id}/repositories",
	"PUT /api/v1/todos/{id}/repositories",
	"POST /api/v1/todos",
	"PATCH /api/v1/todos/{id}",
	"DELETE /api/v1/todos/{id}",
	"PUT /api/v1/todos/{id}/spaces/{mid}/{space...}",
	"DELETE /api/v1/todos/{id}/spaces/{mid}/{space...}",
	"PUT /api/v1/todos/{id}/agents/{mid}/{sid}",
	"PUT /api/v1/todos/{id}/agents/{mid}/{sid}/attach",
	"DELETE /api/v1/todos/{id}/agents/{mid}/{sid}",
	"GET /api/v1/todos/{id}/decisions",
	"POST /api/v1/todos/{id}/decisions",
	"PATCH /api/v1/todos/{id}/decisions/{did}",
	"PUT /api/v1/todos/{id}/thread",
	"DELETE /api/v1/todos/{id}/thread",
	"PUT /api/v1/todos/{id}/seen", // Got it on a Just finished to-do, and its Undo (todo_seen.go, #5707)
	"DELETE /api/v1/todos/{id}/seen",
	"POST /api/v1/todos/{id}/accept",
	// Any answer to a to-do's own ask, by the id its view lists (todo_asks_routes.go, #10465).
	"POST /api/v1/later/{id}/handled", // a question that can wait, marked handled (later.go)
	"POST /api/v1/todos/{id}/done-check",
	"POST /api/v1/todos/{id}/retry",
	"POST /api/v1/todos/{id}/start/answer", // the startup question a task's start stopped on, answered (start_answer.go, #10365)
	// Its settings and its main conversation (profile.go, start.go).
	"GET /api/v1/assistant",
	"PUT /api/v1/assistant",
	"GET /api/v1/assistant/readiness",
	"GET /api/v1/assistant/capabilities",
	"GET /api/v1/assistant/skills",
	"POST /api/v1/assistant/conversations",
	"POST /api/v1/assistant/conversations/{id}/compact",
	"PUT /api/v1/assistant/conversations/{id}/model", // the model a conversation's next messages run on (model_pick.go, #5033)
	"DELETE /api/v1/assistant/conversations/{id}/model",
	"POST /api/v1/assistant/main/new",
	"POST /api/v1/assistant/main/clear",
	// The channels (channels.go there).
	"GET /api/v1/channels",
	"POST /api/v1/assistant/conversations/{id}/views/{key}/actions",
	"POST /api/v1/assistant/conversations/{id}/views/{key}/html-actions",
	"GET /api/v1/assistant/segments",
	"PUT /api/v1/assistant/segments",
	"GET /api/v1/assistant/conversations/{id}/segments",
	"POST /api/v1/assistant/conversations/{id}/switch",
}
