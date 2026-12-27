package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentrows"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/fleettext"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/taskworkspace"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Assistant conversations have tools for their tasks, coding Agents, schedules and Persona settings.
// The runtime's native question tool handles choices and confirmation.
// The hub lists them with its own and sends their calls here (Handler.Tool). Those on the hub's
// interaction queue and inbox call those apps' data methods (tools_apps.go); one that is still an app's to run goes to
// that app (AppTool).

// toolNames are the tools only assistant conversations get; their descriptions and schemas are in prompts/mcp.
var toolNames = toolreg.AssistantNames()

var (
	toolFields  = toolreg.Fields
	fieldString = toolreg.FieldString
)

// toolAgentArchiveCall is agent_archive: archive, or with restore bring the session back.
func (s *Service) toolAgentArchiveCall(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	fields, err := toolFields("agent_archive", args)
	if err != nil {
		return "", err
	}
	var restore bool
	_ = json.Unmarshal(fields["restore"], &restore)
	if restore {
		for _, k := range []string{"close", "force"} {
			if _, given := fields[k]; given {
				return "", fmt.Errorf("agent_archive: restore brings a session back; %s does not go with it", k)
			}
		}
	}
	return s.toolAgentArchive(ctx, machine, self, args, !restore, "", nil)
}

// toolAgentsList is agents_list: the Agents, or with kind conversations the conversations.
func (s *Service) toolAgentsList(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	fields, err := toolFields("agents_list", args)
	if err != nil {
		return "", err
	}
	if _, given := fields["kind"]; given {
		switch fieldString(fields, "kind") {
		case "conversations":
			for _, f := range []string{"state", "machine", "include_external"} {
				if _, agents := fields[f]; agents {
					return "", fmt.Errorf("agents_list: %s is for the Agents, not kind conversations", f)
				}
			}
			return s.toolConversationsList(ctx, self, args)
		case "agents", "":
			for _, f := range []string{"include_archived", "limit"} {
				if _, conversations := fields[f]; conversations {
					return "", fmt.Errorf("agents_list: %s is for kind conversations", f)
				}
			}
		default:
			return "", errors.New("agents_list: kind must be agents or conversations")
		}
	}
	var a struct{ State, Machine, Query string }
	_ = json.Unmarshal(args, &a)
	// The main conversation acts for the owner: its reuse hints include resuming an Agent that ended on its own.
	ctx = ownerfence.WithObserver(ctx, s.ownerInputRef(machine, self))
	main := s.isMain(ctx, self)
	includeStatus, external := main && string(fields["include_status"]) == "true", string(fields["include_external"]) == "true"
	budget := readsize.ListPreview
	if includeStatus {
		budget = readsize.StatusListPreview
	}
	agents := s.describeAgentsFor(ctx, main, external, a.State, a.Machine, a.Query, s.agentCallerSpace(ctx, machine, self), budget)
	if !includeStatus {
		return agents, nil
	}
	todos, todoErr := s.toolTodo(ctx, machine, "", "todo_list", json.RawMessage(`{"limit":15}`))
	machines, machineErr := s.listToolMachinesSummary(ctx)
	return fleettext.StatusReadback(agents, todos, machines, todoErr, machineErr), nil
}

// toolAgentReadCall is agent_read: an Agent's transcript, or with conversation one of the assistant's.
func (s *Service) toolAgentReadCall(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	fields, err := toolFields("agent_read", args)
	if err != nil {
		return "", err
	}
	ctx = ownerfence.WithObserver(ctx, s.ownerInputRef(machine, self))
	if _, given := fields["conversation"]; given {
		if _, agent := fields["session_id"]; agent {
			return "", errors.New("agent_read: conversation goes without session_id")
		}
		return s.toolConversationRead(ctx, self, args)
	}
	var a struct {
		SessionID string `json:"session_id"`
		readsize.Query
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}

	if err := agentguard.CheckSessionArg(a.SessionID); err != nil {
		return "", err
	}
	return s.toolAgentRead(ctx, a.SessionID, a.Query, s.agentCallerSpace(ctx, machine, self))
}

// Tools are the assistant's tools (assistant.tools).
func (s *Service) Tools(ctx context.Context) []proto.Tool {
	return s.toolRegistry(nil, nil).Catalog(toolreg.Session{Policy: sessioncap.Builtin(sessioncap.Assistant, nil), Knowledge: s.knowledge.Mounted()}, nil)
}

func toolsNamed(names []string) []proto.Tool { return toolreg.Named(names) }

// Tool runs one of the assistant's MCP tools for the conversation call.SessionID on machine call.MachineID. A result
// the main conversation gets names, once each, the supervision reports queued for the end of its turn
// (supervision.Pointers): the turn hears of them at its next tool call. Their text still comes by the queue.
func (s *Service) tool(ctx context.Context, call ToolCall) proto.ToolResult {
	res := s.toolResult(ctx, call)
	if main := s.settings(ctx).Main; !res.IsError && main != "" && call.SessionID == main {
		if line := supervision.NoticeOf(&s.supervise.pointers, main, s.queuedDigestSignals(main), func(g superviseSignal) supervision.Signal {
			return supervision.Signal(g)
		}, func(id string) string { t, _ := s.todoNow(id); return t.Title }); line != "" {
			res.Content = append(res.Content, proto.Content{Type: "text", Text: line})
		}
	}
	return res
}

func (s *Service) toolResult(ctx context.Context, call ToolCall) proto.ToolResult {
	call.Name = compat.Tool(call.Name)
	if err := s.assistantCeilings(ctx, call); err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	meta, err := s.toolSession(ctx, call.MachineID, call.SessionID, true, false)
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	// This entry point is the authenticated assistant conversation's own catalog.
	registry := s.toolRegistry(nil, nil)
	entry, ok := registry.Resolve(meta.Session, call.Name)
	if !ok || !s.isOwnTool(ctx, call.Name) {
		return proto.TextResult(registry.Refusal(meta.Session, call.Name).Error(), true)
	}
	fence := causalToolFence{class: call.Name, mutates: entry.MutatesExternal}
	ctx, err = s.authorizeTool(ctx, registry, meta, call, fence, true)
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	return toolreg.Result(entry.Invoke(s.callerContext(ctx, call), meta.Call, call.Arguments))
}

// assistantCeilings are what a call of an assistant tool passes, however it was allowed.
func (s *Service) assistantCeilings(ctx context.Context, call ToolCall) error {
	if err := s.conversationAvailable(ctx, call.MachineID, call.SessionID); err != nil {
		return err
	}
	if s.recordedInbox(ctx, call.MachineID, call.SessionID) {
		return i18n.Err("rpc-errors.retired_inbox")
	}
	if err := s.guardRefusal(ctx, call.MachineID, call.SessionID, call.Name); err != nil {
		return err
	}
	if call.Name == "task_plan" {
		if err := s.dispatchToolGuard(ctx, call.MachineID, call.SessionID, call.Name); err != nil {
			return err
		}
		return s.workerRefusal(ctx, call.MachineID, call.SessionID)
	}
	return nil
}

// callerContext is what an assistant tool's handler reads its caller from.
func (s *Service) callerContext(ctx context.Context, call ToolCall) context.Context {
	ctx = withToolCaller(ctx, call.MachineID, call.SessionID)
	if s.outwardReader(ctx, call.MachineID, call.SessionID) {
		ctx = withOutwardReader(ctx)
	}
	return ctx
}

// appTool runs a tool that is app's (app.call app.tool).
func (s *Service) appTool(ctx context.Context, app string, call ToolCall, args json.RawMessage) proto.ToolResult {
	var res proto.ToolResult
	params := map[string]any{"name": compat.LegacyTool(call.Name), "arguments": args, "machine_id": call.MachineID,
		"session_id": call.SessionID}
	mcpWaitParams(ctx, params)
	if err := s.appCall(ctx, app, AppTool, params, &res); err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	return res
}

type assistantToolHandler func(*Service, context.Context, string, string, json.RawMessage) (proto.ToolResult, error)

func textTool(fn func(*Service, context.Context, string, string, json.RawMessage) (string, error)) assistantToolHandler {
	return func(s *Service, ctx context.Context, machine, self string, args json.RawMessage) (proto.ToolResult, error) {
		text, err := fn(s, ctx, machine, self, args)
		return proto.TextResult(text, false), err
	}
}

var assistantHandlers = map[string]assistantToolHandler{
	"task_plan":   refusalReceipt("task_plan", (*Service).toolTaskPlanFrom),
	"task_review": textTool((*Service).reviewFromTool),
	"todo_list":   todoHandler("todo_list"), "todo_get": todoHandler("todo_get"),
	"todo_create": todoHandler("todo_create"), "todo_update": todoHandler("todo_update"),
	"interaction_answer": textTool(func(s *Service, ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
		return s.toolInteractionAnswer(ownerfence.WithObserver(ctx, s.ownerInputRef(machine, self)), self, args)
	}),
	"ask_escalate": textTool(func(s *Service, ctx context.Context, _, self string, args json.RawMessage) (string, error) {
		return s.toolAskEscalate(ctx, self, args)
	}),
	"machine_exec": textTool((*Service).toolMachineExec),
	"machines_list": textTool(func(s *Service, ctx context.Context, _, _ string, args json.RawMessage) (string, error) {
		return s.toolMachinesList(ctx, args)
	}),
	"machine_redeploy": textTool(func(s *Service, ctx context.Context, machine, _ string, args json.RawMessage) (string, error) {
		return s.toolMachineRedeploy(ctx, machine, args)
	}),
	"schedule_state_set": textTool((*Service).toolScheduleStateSet),
	"list_followups": textTool(func(s *Service, ctx context.Context, _, self string, _ json.RawMessage) (string, error) {
		space, _ := s.knownSpace(ctx, self)
		return s.describeSchedule(ctx, space), nil
	}),
	"schedule_followup": scheduleChange((*schedule.Domain).ToolScheduleFollowup),
	"schedule_update":   scheduleChange((*schedule.Domain).ToolScheduleUpdate),
	"schedule_cancel":   scheduleChange((*schedule.Domain).ToolScheduleCancel),
	"agents_list":       textTool((*Service).toolAgentsList),
	"agent_read":        textTool((*Service).toolAgentReadCall),
	"agent_send":        refusalReceipt("agent_send", (*Service).sendFromTool),
	"agent_archive":     textTool((*Service).toolAgentArchiveCall),
}

// refusalReceipt gives a refused dispatch tool's error result the receipt of its refusal code (proto.WorkRefusal), so a
// client reads why it was refused from the code rather than the words. A result with a receipt of its own keeps it.
func refusalReceipt(tool string, handler assistantToolHandler) assistantToolHandler {
	return func(s *Service, ctx context.Context, machine, self string, args json.RawMessage) (proto.ToolResult, error) {
		res, err := handler(s, ctx, machine, self, args)
		return withRefusalReceipt(tool, s.lang(ctx), res, err)
	}
}

// withRefusalReceipt gives a refused agent_send or task_plan its code and, for the owner's card, why in their words
// (the model reads the English result).
func withRefusalReceipt(tool string, lang i18n.Lang, res proto.ToolResult, err error) (proto.ToolResult, error) {
	if err != nil && len(res.StructuredContent) == 0 && (tool == "agent_send" || tool == "task_plan") {
		code, details := contextpolicy.ErrorDetails(err)
		return toolreg.WorkResult("", proto.WorkReceipt{V: 1, Tool: tool, ErrorCode: cmp.Or(code, proto.WorkRefusalCode(err)),
			ErrorDetails: details, Reason: clip(oneLine(i18n.Localize(err, lang)), 240)}, err)
	}
	return res, err
}

// scheduleChange runs a tool that changes the schedule. A conversation the dispatch policy limits may not change the
// schedule that gives it its class, not even delete its own task (dispatch_policy.go).
func scheduleChange(tool func(*schedule.Domain, context.Context, string, string, json.RawMessage) (string, error)) assistantToolHandler {
	return textTool(func(s *Service, ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
		if err := s.dispatchScheduleGuard(ctx, machine, self); err != nil {
			return "", err
		}
		return tool(s.sched, ctx, machine, self, args)
	})
}

func todoHandler(name string) assistantToolHandler {
	return textTool(func(s *Service, ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
		return s.toolTodo(ctx, machine, self, name, args)
	})
}

func (s *Service) reviewFromTool(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	res, err := s.toolTaskReview(ownerfence.WithObserver(ctx, s.ownerInputRef(machine, self)), self, args)
	if v, verdictErr := supervision.ReadVerdict(args); err == nil && verdictErr == nil && v.ReachesOwner() {
		s.promoteSupervision(self)
	}
	return res, err
}

func (s *Service) sendFromTool(ctx context.Context, machine, self string, args json.RawMessage) (proto.ToolResult, error) {
	const agentSendName = "agent_send"
	var a struct {
		SessionID string `json:"session_id"`
		Text      string `json:"text"`
		// Task: new work handed to this agent becomes a supervised task of the main conversation (agent_control.go),
		// read from RawTask by givenTask (nil: a reply).
		Task    *sendTask           `json:"-"`
		RawTask json.RawMessage     `json:"task"`
		Handoff *taskHandoffRequest `json:"handoff"`
		// Attachments: the user's pictures and files, by their paths on this conversation's computer (#2437).
		Attachments   []int           `json:"attachments"`
		Model         string          `json:"model"`
		Effort        string          `json:"effort"`
		ContextPolicy json.RawMessage `json:"context_policy"`
		// Interrupt cuts the current turn. Nonempty text is a separate follow-up.
		Interrupt bool `json:"interrupt"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return proto.ToolResult{}, fmt.Errorf("arguments: %w", err)
	}
	policy, err := contextpolicy.Decode(a.ContextPolicy)
	if err != nil {
		return proto.ToolResult{}, err
	}
	setsContext := !contextpolicy.Empty(policy)
	a.Task = givenTask(a.RawTask)
	onlyText := a.Task == nil && a.Handoff == nil && strings.TrimSpace(a.Model) == "" && strings.TrimSpace(a.Effort) == "" &&
		len(a.Attachments) == 0 && !setsContext
	if cv, cerr := s.ownSpaceConversation(ctx, self, a.SessionID, false); cerr == nil { // an assistant conversation (agents_list kind conversations)
		if err := s.guardRefusal(ctx, machine, self, "conversation_send"); err != nil { // the guard's name for it, as stored
			return proto.ToolResult{}, err
		}
		if !onlyText || a.Interrupt {
			return proto.ToolResult{}, errors.New("a conversation takes only text. Use an Agent for task, handoff, model, effort, context_policy, attachments or interrupt")
		}
		return s.toolConversationSend(ctx, self, cv, a.Text)
	}
	if err := agentguard.CheckSessionArg(a.SessionID); err != nil {
		return proto.ToolResult{}, fmt.Errorf("%w; nothing was sent", err)
	}
	space := s.agentCallerSpace(ctx, machine, self)
	am, c, err := s.findAgentInSpace(ctx, "", a.SessionID, &space)
	if err != nil {
		return proto.ToolResult{}, err
	}
	if c.Assistant {
		return proto.ToolResult{}, fmt.Errorf("that is an assistant conversation, not a coding agent")
	}
	ctx = withAgentSend(ctx, a.Text)
	if a.Interrupt {
		if !onlyText {
			return proto.ToolResult{}, errors.New("interrupt accepts only optional follow-up text. Send task, handoff, model, effort, context_policy or attachments separately")
		}
		return s.interruptSendGuarded(ctx, machine, self, am, c, a.Text, args, nil)
	}
	if c.SourceKind != "" && (c.Capabilities == nil || !c.Capabilities.Send) && !stoppedAgent(c) {
		return proto.ToolResult{}, proto.RefuseWork(proto.WorkErrorViewOnly, fmt.Errorf("this Agent is view-only: %s", c.ReadOnlyReason))
	}
	a.Model, a.Effort = strings.TrimSpace(a.Model), strings.TrimSpace(a.Effort)
	settingsOnly := strings.TrimSpace(a.Text) == "" && (a.Model != "" || a.Effort != "" || setsContext)
	if !settingsOnly && strings.TrimSpace(a.Text) == "" {
		return proto.ToolResult{}, fmt.Errorf("text is empty")
	}
	if err := s.checkAgentSendSettings(ctx, am, c, a.Model, a.Effort, settingsOnly); err != nil {
		return proto.ToolResult{}, err
	}
	if !settingsOnly && (a.Model != "" || a.Effort != "" || setsContext) && (a.Handoff != nil || exitText(a.Text)) {
		return proto.ToolResult{}, fmt.Errorf("use model, effort or context_policy with a regular work message or omit text for settings only")
	}
	// A terminal Agent that ended without an owner's Stop takes only the owner's own message on its node: for this
	// tool it is stopped too, and resume brings it back (exitedTerminal).
	stopped := stoppedAgent(c) || agentguard.ExitedTerminal(c)
	var binding *proto.LaunchBinding
	pinned := contextpolicy.Binding(c)
	if setsContext || (a.Model != "" || a.Effort != "") && pinned != nil && !contextpolicy.Empty(&pinned.Policy) {
		binding, err = s.agentContextSelection(ctx, am, c, a.Model, a.Effort, policy, stopped)
		if err != nil {
			return proto.ToolResult{}, err
		}
	}
	if settingsOnly {
		if setsContext || binding != nil {
			return s.applyAgentContextOnly(ctx, machine, self, am, c, binding, a.Task != nil || a.Handoff != nil || len(a.Attachments) > 0, args)
		}
		reply, err := s.applyAgentSettingsOnly(ctx, machine, self, am, c, a.Model, a.Effort, stopped, a.Task != nil || a.Handoff != nil || len(a.Attachments) > 0, args)
		return proto.TextResult(reply, false), err
	}
	ctx, err = s.supervisoryAction(ctx, machine, self, am.ID, c.SessionID)
	if err != nil {
		return proto.ToolResult{}, err
	}
	forOwner := s.isMain(ctx, self)
	var handoff *preparedHandoff
	if a.Handoff != nil {
		if a.Task != nil || c.Status == proto.StatusOffline || stopped || exitText(a.Text) {
			return proto.ToolResult{}, fmt.Errorf("a handoff needs an existing running Agent and a work message")
		}
		handoff, err = s.prepareTaskHandoff(ctx, self, am.ID, c.SessionID, *a.Handoff)
		if err != nil {
			return proto.ToolResult{}, err
		}
	}
	// The to-do the Agent already works on, named again with nothing to change, is a plain message (repeatedTask).
	var repeated *sendTask
	if a.Task != nil {
		if h, err := s.repeatedTask(ctx, self, am, c, *a.Task, a.Text); err != nil {
			return proto.ToolResult{}, err
		} else if h != nil {
			repeated, a.Task = a.Task, nil
		}
	}
	resume, delegated := false, false
	if stopped { // read-only (#4754): a message does not start it, a resume does (#8099)
		if exitText(a.Text) {
			return proto.TextResult(fmt.Sprintf("%s has already stopped: nothing was sent.", agentLabel(c)), false), nil
		}
		// Resume preserves the caller's stop authority.
		resume = true
		if delegated, err = s.resumeCheck(ctx, self, am, c, a.Task, forOwner); err != nil {
			return proto.ToolResult{}, err
		}
	}
	queued := queuedSendOf(ctx) // a task that waited for this Agent, replayed now (task_queue.go)
	var atts []string
	if queued != nil {
		atts = queued.Attachments
	} else if atts, err = s.turnAttachments(ctx, machine, self, a.Attachments); err != nil {
		return proto.ToolResult{}, fmt.Errorf("%w; nothing was sent", err)
	}
	behind := "" // the to-do a task for a busy Agent waits behind
	if a.Task != nil && queued == nil {
		if behind, err = s.queueBehind(ctx, self, am, c, *a.Task, a.Text); err != nil {
			return proto.ToolResult{}, err
		}
	}
	if a.Task != nil { // refused before the user is asked to confirm a send that would not go
		if err := s.sendTaskAllowed(ctx, self, am, c, *a.Task, a.Text, behind != ""); err != nil {
			return proto.ToolResult{}, err
		}
	} else if err := s.exitAllowed(ctx, self, am, c, a.Text, len(atts)); err != nil {
		return proto.ToolResult{}, err
	}
	var parent taskParent
	if a.Task != nil && queued == nil && strings.TrimSpace(a.Task.TodoID) == "" {
		ref := strings.TrimSpace(a.Task.PartOf)
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(a.RawTask, &fields)
		_, explicit := fields["part_of"]
		if !explicit && ref == "" {
			ref = s.lastTodoOfAgent(ctx, am.ID, c.SessionID)
		}
		if parent, err = s.resolveTaskParent(ctx, self, ref, true); err != nil {
			if explicit {
				return proto.ToolResult{}, fmt.Errorf("%w; nothing was sent", err)
			}
			parent = taskParent{}
		}
		if parent.title != "" && parent.first == "" {
			parent = taskParent{} // A single new task stays standalone.
		}
	}
	summary := agentLabel(c) + " · " + am.Name + "\n\n" + a.Text
	if resume { // the phone says it resumes the agent, and why
		summary = s.resumeNote(ctx, c, am, s.moreWorkReason(ctx)) + "\n\n" + a.Text
	}
	words := a.Text // the words the agent gets: the text, and a task's title and done_when
	if a.Task != nil {
		words = strings.Join(append([]string{a.Task.Title, a.Text}, a.Task.DoneWhen...), "\n\n")
	}
	if queued == nil { // a queued task was confirmed when it was queued
		if ok, err := s.confirmOutbound(ctx, machine, self, agentSendName, words, summary, args); err != nil {
			return proto.ToolResult{}, err
		} else if !ok {
			return proto.TextResult("The user declined on the phone: nothing was sent to that agent.", false), nil
		}
	}
	parentLocked := parent.title != ""
	unlockParent := func() {
		if parentLocked {
			s.taskParentMu.Unlock()
			parentLocked = false
		}
	}
	if parentLocked {
		s.taskParentMu.Lock()
		defer unlockParent()
		if parent, err = s.refreshTaskParent(ctx, self, parent); err != nil {
			return proto.ToolResult{}, err
		}
		defer s.discardEmptyTaskParent(ctx, parent)
		if err := s.createTaskParent(ctx, self, "", parent); err != nil {
			return proto.ToolResult{}, err
		}
	}
	if a.Task != nil && queued == nil {
		a.Task.PartOf = parent.id
	}
	if behind != "" {
		return s.queueSend(ctx, machine, self, am, c, args, *a.Task, a.Text, atts, behind)
	}
	var task *handedTask
	if a.Task != nil {
		if task, err = s.handTask(ctx, self, am, c, *a.Task, a.Text); err != nil {
			// Another task reached the free Agent between the checks and the hand-off: this one waits behind it.
			if queued != nil || proto.WorkRefusalCode(err) != proto.WorkErrorAgentBusy {
				return proto.ToolResult{}, err
			}
			if behind, qerr := s.queueBehind(ctx, self, am, c, *a.Task, a.Text); qerr == nil && behind != "" {
				return s.queueSend(ctx, machine, self, am, c, args, *a.Task, a.Text, atts, behind)
			}
			return proto.ToolResult{}, err
		}
	} else if repeated != nil { // again after the phone: the Agent may have left that to-do meanwhile
		if task, err = s.repeatedTask(ctx, self, am, c, *repeated, a.Text); err == nil && task == nil {
			err = fmt.Errorf("%s no longer works on to-do %s; nothing was sent", agentLabel(c), strings.TrimSpace(repeated.TodoID))
		}
		if err != nil {
			return proto.ToolResult{}, err
		}
	}
	unlockParent()
	text := a.Text
	if a.Task == nil {
		if t, theirs, err := s.supervisedElsewhere(ctx, self, am, c); err != nil {
			return proto.ToolResult{}, err // Unknown task ownership must not strip message provenance.
		} else if theirs {
			if err := exitRefused(c, t, a.Text, len(atts)); err != nil {
				return proto.ToolResult{}, err
			}
			text = prompts.RenderSideConversation(a.Text)
		}
	}
	if a.Task != nil {
		text, err = s.withStandingAuthorizations(ctx, am.ID, c.Cwd, text)
		if err != nil {
			return proto.ToolResult{}, task.sendFailed(ctx, s, rpc.NotSent(err))
		}
		if task.brief != "" { // a member is told its part first
			text = task.brief + "\n\n" + text
		} else if sv := task.todo.Supervision; sv != nil && len(sv.DoneWhen) > 0 { // the criteria, as a new task's prompt has them
			text += "\n\n" + prompts.RenderTaskDoneWhen(sv.DoneWhen)
		}
	}
	if handoff != nil {
		text = prompts.RenderTodoHandoff(prompts.TodoHandoff{Text: text, Head: handoff.Head, Until: handoff.until.Format(time.RFC3339)})
	}
	if a.Task != nil { // the work handed to it brings the rules of its repository along (tellRules)
		work := knowledge.Place{Origin: s.folderOrigin(am.ID, c.Cwd), Title: a.Task.Title, Texts: append([]string{a.Text, a.Task.Title}, a.Task.DoneWhen...)}
		if t, ok := s.todoNow(a.Task.TodoID); ok {
			if work.Title == "" {
				work.Title = t.Title
			}
			work.Texts = append(work.Texts, t.Title)
		}
		ctx = knowledge.HandingOver(ctx, s.sessionKey(am.ID, c.SessionID), work)
	}
	params := sendParams(c.SessionID, text, true) // a notice that Enter only closes goes first; the node refuses any other dialog
	if handoff == nil && s.nodeTakesAgentSendSettings(am.ID) {
		params["receipt_only"] = true
	}
	if a.Model != "" || a.Effort != "" {
		params["agent_send_settings"] = true
		params["model"], params["effort"] = a.Model, a.Effort
	}
	if binding != nil {
		if stopped {
			putAgentContext(params, binding)
		} else {
			delete(params, "agent_send_settings")
			delete(params, "model")
			delete(params, "effort")
			params["context_binding_fingerprint"] = binding.Fingerprint
		}
	}
	inputID := ""
	switch {
	case handoff != nil:
		inputID = handoff.ID
	case queued != nil:
		inputID = queued.InputID
	case !exitText(a.Text):
		inputID = "agent-send-" + randomHex(16)
	}
	if inputID != "" {
		params["client_msg_id"] = inputID
	}
	reopened := "" // A plain message that reopens the Agent's closed to-do says so.
	c.MachineID = am.ID
	withReceipt := func(text, delivery string) (proto.ToolResult, error) {
		return toolreg.WorkResult(text+reopened, agents.AgentSendReceipt(c, inputID, delivery, task.receiptTodoID()), nil)
	}
	var handed handedAttachments
	if mentioned := s.mentionedAttachments(ctx, machine, self, a.Text, atts); len(atts)+len(mentioned) > 0 {
		handed = s.handAttachments(ctx, machine, am.ID, atts, mentioned)
		params["text"] = withAttachments(text, handed)
	}
	sending, _ := params["text"].(string)
	if c.SourceKind == proto.SourceClaudeDesktop && inputID != "" && !strings.HasPrefix(strings.TrimSpace(sending), "/") {
		params["text"] = prompts.RelayMessageText(sending, nil, inputID)
	}
	if resume {
		return s.resumeAndSend(ctx, self, am, c, delegated, params, s.moreWorkReason(ctx), a.Text, handed.said(), task)
	}
	if c.Status != proto.StatusOffline {
		lctx, cancel := context.WithTimeout(ctx, liveSendWait)
		defer cancel()
		note, err := s.noteAgentSend(lctx, self, am.ID, c.SessionID, "", sending) // more from its task's conversation reopens an accepted task (#6726, #7539)
		if err != nil {
			return proto.ToolResult{}, task.sendFailed(ctx, s, err)
		}
		if reopened = note.reopenWords(); !note.reopens() && handoff == nil {
			lctx = ctx
		}
		if contextFull(c) && agentguard.Compactable(c) {
			params["compact_if_full"] = true
			var ccancel context.CancelFunc
			lctx, ccancel = context.WithTimeout(context.WithoutCancel(ctx), compactSendWait)
			defer ccancel()
		}
		var sent agentSendReply
		if handoff != nil {
			err = s.sendTaskHandoff(lctx, self, handoff, params, &sent)
		} else {
			err = s.call(lctx, am.ID, DeviceSessionSend, params, &sent)
		}
		note.sent(lctx, err, sent) // an unknown answer counts for the agent's next turn: it may still arrive
		if text, receipt := agents.DesktopSendReceipt(c, inputID, sent.Input, sent.InteractionHeld, err, task.todoID()); receipt.V != 0 && (err == nil || !task.assigns()) {
			if receipt.TodoID != "" { // delivery confirmed
				task.sent(ctx, s, a.Text)
				receipt.TodoID = task.receiptTodoID()
			}
			return toolreg.WorkResult(text, receipt, nil)
		}
		if errCode(err) == proto.CodeAgentStopped && !sendUnknown(err) {
			if cause, ok := s.stoppedAfterSend(ctx, am.ID, c.SessionID); ok {
				c.Status = proto.StatusOffline
				c.Capabilities = &proto.SessionCapabilities{StopCause: cause}
				if row, found := s.agentSession(ctx, am.ID, c.SessionID); found && row.Capabilities != nil {
					c.Capabilities.DelegatedResume = row.Capabilities.DelegatedResume
				}
				if task != nil {
					task.wake = wakeResumed
				}
				if delegated, err = s.resumeCheck(ctx, self, am, c, a.Task, forOwner); err != nil {
					return proto.ToolResult{}, task.sendFailed(ctx, s, err)
				}
				return s.resumeAndSend(ctx, self, am, c, delegated, params, s.moreWorkReason(ctx), a.Text, handed.said(), task)
			}
		}
		if err != nil {
			if errCode(err) == proto.CodeCompactFailed && !sendUnknown(err) {
				err = agentguard.CompactFailed(agentLabel(c), am.Name, err, false)
			}
			return agentSendFailure(c, inputID, err, task.sendFailed(ctx, s, err))
		}
		if handoff != nil {
			return withReceipt(fmt.Sprintf("Handoff %s confirmed for %s. It is waiting for %s to report the result.",
				handoff.ID, handoff.origin, handoff.Target.Title)+handed.said(), "delivering")
		}
		if sent.CompactAfterTurn {
			return withReceipt(agentguard.CompactionReceipt(c.Status, agentLabel(c), am.Name)+
				handed.said()+task.sent(ctx, s, a.Text), "waiting")
		}
		if sent.Compacted {
			return withReceipt(fmt.Sprintf("Sent to %s on %s after compacting its nearly full context with its own /compact.",
				agentLabel(c), am.Name)+handed.said()+task.sent(ctx, s, a.Text), "delivered")
		}
		if sent.Queued {
			reason := "it is in the middle of a turn and reads the message once what it is doing now ends."
			if sent.InteractionHeld {
				reason = "it will receive the message once the owner answers or closes the open request."
			}
			return withReceipt(fmt.Sprintf("Queued for %s on %s: %s", agentLabel(c), am.Name, reason)+handed.said()+task.sent(ctx, s, a.Text), "waiting")
		}
		return withReceipt(fmt.Sprintf("Sent to %s on %s.", agentLabel(c), am.Name)+handed.said()+task.sent(ctx, s, a.Text), "delivered")
	}
	// A dormant branch may take minutes to start its first turn.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	note, err := s.noteAgentSend(sctx, self, am.ID, c.SessionID, "", sending)
	if err != nil {
		return proto.ToolResult{}, task.sendFailed(sctx, s, err)
	}
	var sent agentSendReply
	err = s.call(sctx, am.ID, DeviceSessionSend, params, &sent)
	note.sent(sctx, err, sent)
	if err != nil {
		return agentSendFailure(c, inputID, err, task.sendFailed(sctx, s, err))
	}
	reopened = note.reopenWords()
	return withReceipt(fmt.Sprintf("Resumed %s on %s (same session, directory and launcher) and sent.", agentLabel(c), am.Name)+handed.said()+task.sent(sctx, s, a.Text), "delivered")
}

func agentSendFailure(c proto.Session, inputID string, cause, err error) (proto.ToolResult, error) {
	receipt := agents.SendFailureReceipt(c, inputID, cause, sendUnknown(cause))
	if code, details := contextpolicy.ErrorDetails(cause); code != "" {
		receipt.ErrorCode, receipt.ErrorDetails = code, details
	}
	return toolreg.WorkResult("", receipt, err)
}

// agentStartTimeout bounds the wait for a startAgent answer: the node creates the session and launches the agent
// first, and a machine waking from sleep or a launcher cold start can take minutes. Same bound as a quiet task's
// own start (tasks_start.go's taskStartTimeout). A var so tests shorten it instead of sleeping past it.
var agentStartTimeout = taskStartTimeout

// agentStartAdoptWindow bounds how fresh a listed session's last sign of life must be to count as the one an
// unanswered start created.
var agentStartAdoptWindow = 10 * time.Minute

// agentStartListTimeout bounds the sessions.list calls around a start (the before snapshot and each adoption
// attempt), so they never spend the start's own wait.
var agentStartListTimeout = 15 * time.Second

// agentStartAdoptRetry is the one wait before a second adoption list: the hub's held list can lag the node.
var agentStartAdoptRetry = 200 * time.Millisecond

// startResultUnknown: the answer to session.start never came back (the wait ran out or the link dropped while it
// was out), though the node may already have built the session and launched the agent. An offline machine, a
// missing one or a request the node refused is definite and stays an error; rpc.ErrDropped answers the same words
// as rpc.ErrClosed (a relay passes them through), so the rpc.Error message form counts too.
func startResultUnknown(err error) bool {
	if p, ok := errors.AsType[*taskworkspace.Problem](err); ok {
		return p.Code == "operation_unknown"
	}
	var re *rpc.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, rpc.ErrClosed) || errors.As(err, &re) && re.Message == rpc.ErrClosed.Error()
}

// sendUnknown reports whether a failed node write may have taken effect. An explicit delivery result takes
// precedence over the transport's words. An uncoded error relayed across the bus keeps only its message.
func sendUnknown(err error) bool {
	if _, ok := errors.AsType[*completedNodeWriteError](err); ok {
		return true // a later validation error describes a different operation
	}
	if err == nil || errors.Is(err, rpc.ErrNotSent) {
		return false
	}
	if _, ok := errors.AsType[*nodeSilentError](err); ok {
		return true // the request went out and no answer came back in time (tool_node_wait.go)
	}
	switch nodeDelivered(err) {
	case "none":
		return false
	case "unknown", "yes":
		return true
	}
	var re *rpc.Error
	if errors.As(err, &re) {
		if re.Code != "" {
			return re.Code == devicewire.CodeDeadline || re.Code == devicewire.CodeNodeClosed || re.Code == assistantwire.CodeDeliveryUnknown
		}
		return noSendAnswer(re.Message)
	}
	return startResultUnknown(err) || noSendAnswer(err.Error())
}

// Only the transport's complete, canonical message substitutes for a lost Go error type.
func noSendAnswer(message string) bool {
	return message == context.DeadlineExceeded.Error() || message == context.Canceled.Error() || message == rpc.ErrClosed.Error()
}

// scheduledUnknown is sendUnknown for a scheduled message, which is sent again by itself when it did not go. A node from
// before it marked what a runtime left unanswered says that only in the transport's words behind the runtime's name
// ("codex: rpc: connection closed"). Those tell nobody anything for certain, and are no reason to send it twice.
func scheduledUnknown(err error) bool {
	if sendUnknown(err) {
		return true
	}
	re, ok := errors.AsType[*rpc.Error](err)
	return ok && re.Code == "" && len(re.Data) == 0 &&
		slices.ContainsFunc([]error{rpc.ErrClosed, context.DeadlineExceeded, context.Canceled}, func(lost error) bool { return strings.HasSuffix(re.Message, ": "+lost.Error()) })
}

// A node already answered a write successfully, but the manager could not validate or decode the answer.
// Keep the original error for diagnostics without turning it into permission to send again.
type completedNodeWriteError struct{ error }

func (e *completedNodeWriteError) Unwrap() error { return e.error }

func tracksNodeWrite(method string) bool {
	return method == DeviceSessionSend || method == DeviceSessionStart || method == devicewire.MethodCloseTaskTerminal
}

func beforeNodeWrite(method string, err error) error {
	if tracksNodeWrite(method) {
		return rpc.NotSent(err)
	}
	return err
}

func afterNodeWrite(method string, err error) error {
	if err != nil && tracksNodeWrite(method) {
		return &completedNodeWriteError{err}
	}
	return err
}

// nodeMayHaveTaken counts only a delivery the node itself marked as possible or confirmed.
func nodeMayHaveTaken(err error) bool {
	d := nodeDelivered(err)
	return d == "unknown" || d == "yes"
}

func nodeDelivered(err error) string {
	var re *rpc.Error
	if !errors.As(err, &re) || len(re.Data) == 0 {
		return ""
	}
	var d struct {
		Delivered string `json:"delivered"`
	}
	_ = json.Unmarshal(re.Data, &d)
	return d.Delivered
}

// liveSendWait bounds a send to an agent that runs when the send may reopen its accepted task (agent_send), and the
// owner's message on a task's card: its node types it in at once. A var so tests shorten it.
var liveSendWait = 90 * time.Second

// knownSessionIDs is the machine's session ids before a start; nil when the list could not be read (no heuristic
// adoption, though an exact expectID can still be reconciled).
func (s *Service) knownSessionIDs(ctx context.Context, machine string) map[string]bool {
	list, err := s.sessions(ctx, machine)
	if err != nil {
		return nil
	}
	ids := make(map[string]bool, len(list))
	for _, sess := range list {
		ids[sess.SessionID] = true
	}
	return ids
}

// adoptStartedSession lives in session_adopt.go: exact match on the start's own session id, then a heuristic that
// never takes a session already linked to an open todo.

// ---- manager-owned interactions ----

// ownerTurn: the owner's own message started the turn this tool call belongs to, as agent_resume's PlainResume
// reads it (the supervised action's owner input) or, for a conversation's own call, as its latest message says
// (callerOrigin).
func (s *Service) ownerTurn(ctx context.Context, self string) bool {
	if a, ok := ownerfence.ActionOf(ctx); ok && a.Owner.Seq != 0 {
		return true
	}
	o := s.callerOrigin(ctx, self)
	return o.StartedBy == briefByOwner && o.Request != nil && len(o.Request.Via) == 0
}

// ask waits on a permission requested by the manager's own tools.
func (s *Service) ask(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	if r, ok := s.mainAutoAllow(ctx, ix); ok {
		return r, nil
	}
	return s.waitCard(ctx, s.ownCard(ctx, ix), nil, cardOfManager)
}

// pendingQuestions lists manager-owned cards and the detached questions whose
// results the manager must deliver, including questions recovered from disk.
func (s *Service) pendingQuestions() []proto.Interaction {
	b := &s.askLaters
	b.mu.Lock()
	s.loadAskLaterLocked(context.Background())
	later := slices.Clone(b.list)
	b.mu.Unlock()

	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	out := []proto.Interaction{}
	for _, a := range later {
		ix := a.Interaction
		if !a.opening && s.fleet.interactions[ix.ID].canRestoreDetachedQuestion() {
			out = append(out, ix)
		}
	}
	for _, p := range s.fleet.interactions {
		if p.managerOwned || p.prepared != nil {
			out = append(out, p.ix)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Action takes the user's answer to one of the questions out, or to a card about an agent's turn (agents_work_act.go)
// (op answer, the answer a proto.Resolution).
func (s *Service) Action(ctx context.Context, a Action) (ActionResult, error) {
	if a.Op != "answer" {
		return ActionResult{}, fmt.Errorf("unknown op %q", a.Op)
	}
	var r proto.Resolution
	if len(a.Answer) > 0 {
		if err := json.Unmarshal(a.Answer, &r); err != nil {
			return ActionResult{}, err
		}
	}
	if mine, err := s.workAnswer(ctx, a.InteractionID, r); mine {
		return ActionResult{OK: err == nil}, err
	}
	s.fleet.mu.Lock()
	p := s.fleet.interactions[a.InteractionID]
	owned := p != nil && (p.managerOwned || p.prepared != nil)
	var session string
	if owned {
		session = p.ix.SessionID
	}
	s.fleet.mu.Unlock()
	if owned {
		if !r.Cancel {
			s.ownerHeard(session)
		}
		err := s.resolveAnswer(ctx, a.InteractionID, r, true, nil, nil)
		return ActionResult{OK: err == nil}, err
	}
	ix, ok := s.detachedQuestion(a.InteractionID)
	if !ok {
		return ActionResult{}, errGone(a.InteractionID)
	}
	if r.Cancel && (!ix.CanCancel || !r.IsQuestionCancel()) {
		return ActionResult{}, errInvalidQuestionCancel
	}
	r = honest(ix, r)
	if err := s.ledgerCardDecisions(ctx, ix, r, "resolved"); err != nil {
		return ActionResult{}, err
	}
	if !r.Cancel {
		s.ownerHeard(ix.SessionID)
	}
	err := s.askLaterEnded(ctx, ix, r)
	return ActionResult{OK: err == nil}, err
}

// ---- agents ----

// machineByName is the machine by its id, else by its name or ssh alias (any case).
func (s *Service) machineByName(ctx context.Context, id string) (Device, bool) {
	return agentguard.MatchMachine(s.devices(ctx), id)
}

func (s *Service) machineIDs(ctx context.Context) string {
	return agentguard.MachineIDs(s.devices(ctx))
}

// agentCallerSpace uses the calling conversation on its own machine. Calls without
// a known session can reach only the ordinary space, as with knownSpace.
func (s *Service) agentCallerSpace(ctx context.Context, machine, self string) string {
	if self != "" && machine != "" {
		if c, ok := s.session(ctx, machine, self); ok {
			return runSpace(c) // a space's subdirectories count for the tools' access boundary
		}
	}
	return ""
}

func (s *Service) findAgent(ctx context.Context, machine, id string) (Device, proto.Session, error) {
	return s.findAgentInSpace(ctx, machine, id, nil)
}

// findAgentInSpace resolves a full id or prefix among eligible sessions. An empty
// machine searches all of them. A nil space preserves the lookup for other callers.
func (s *Service) findAgentInSpace(ctx context.Context, machine, id string, space *string, readAliases ...bool) (Device, proto.Session, error) {
	id = strings.TrimSpace(id)
	if m, sid, ok := agentguard.QualifiedSession(id); ok && machine == "" { // as todo_get prints it
		if _, known := s.machineByName(ctx, m); known {
			machine = m
		}
		id = sid
	}
	if id == "" {
		return Device{}, proto.Session{}, errors.New("session_id is required")
	}
	visible := func(c proto.Session) bool {
		return agentguard.SessionVisible(c) && (space == nil || runSpace(c) == *space)
	}
	var devices []Device
	if machine == "" {
		devices = s.devices(ctx)
	} else if m, ok := s.machineByName(ctx, machine); ok {
		if c, ok := s.agentSession(ctx, m.ID, id); ok && visible(c) {
			return m, c, nil
		}
		devices = []Device{m}
	}
	var candidates []agentguard.SessionMatch
	for _, m := range devices {
		list, _ := s.sessions(ctx, m.ID)
		for _, c := range list {
			alias := len(readAliases) > 0 && readAliases[0] && slices.Contains(c.Aliases(), id)
			if (alias || strings.HasPrefix(c.SessionID, id)) && visible(c) {
				candidates = append(candidates, agentguard.SessionMatch{Machine: m, Session: c, Alias: alias})
			}
		}
	}
	match, err := agentguard.ResolveSession(id, candidates)
	if match.Alias {
		match.Session.SessionID = id
	}
	return match.Machine, match.Session, err
}

func (s *Service) agentSession(ctx context.Context, machine, id string) (proto.Session, bool) {
	var c proto.Session
	var ok bool
	if s.fleetOn() {
		c, ok = s.decoratedSession(machine, id)
	} else {
		c, ok = s.session(ctx, machine, id)
	}
	if ok && c.SessionID == id {
		if rows := s.deletionRows(ctx, machine, []proto.Session{c}, false); len(rows) != 0 {
			return rows[0], true
		}
	}
	return proto.Session{}, false
}

// agents_list's default view (state "" or "active") lists what goes on, then the Agents follow-up work can go back to:
// the live ones at rest (agentsIdleShown of them) and the ones that ended in the last agentsEndedWindow
// (agentsEndedShown), newest first. Every other state lists at most agentsListShown rows.
const (
	agentsListShown   = 60
	agentsIdleShown   = 8 // one line each in the default view: their last words are agent_read's
	agentsEndedShown  = 10
	agentsEndedWindow = 24 * time.Hour
)

func agentsEndedRow(c proto.Session) bool { return agentguard.EndedSession(c) }

func reuseHint(c proto.Session, forOwner bool) string {
	return agentguard.ReuseHint(c, agentguard.ListState(c), forOwner)
}

// agentTodoRef is the to-do an Agent works for, or else the latest one it worked for (closed), for agents_list.
type agentTodoRef struct {
	id, title         string
	closed, retryable bool
	at                time.Time
}

// agentTodos maps (machine, session) to agentTodoRef; nil when the to-dos cannot be read.
func (s *Service) agentTodos(ctx context.Context) map[[2]string]agentTodoRef {
	if s.ensureTodosLoaded(ctx) != nil {
		return nil
	}
	todoRead := s.todos.Read()
	defer todoRead.Close()
	out := map[[2]string]agentTodoRef{}
	for k, id := range todoRead.ActiveOwners() {
		if t := todoRead.Item(id); t != nil && t.DoneAt == nil && !t.Cancelled() {
			out[k] = agentTodoRef{id: id, title: t.Title}
		}
	}
	for _, t := range todoRead.Entries() {
		closedAt := cmp.Or(t.DoneAt, t.CancelledAt, t.StartFailedAt)
		if closedAt == nil {
			continue
		}
		for _, a := range t.Agents {
			k := [2]string{a.MachineID, a.SessionID}
			if cur, ok := out[k]; ok && (!cur.closed || !closedAt.After(cur.at)) {
				continue
			}
			out[k] = agentTodoRef{id: t.ID, title: t.Title, closed: true, retryable: t.FailedStart(), at: *closedAt}
		}
	}
	return out
}

// describeAgentsFor is agents_list's answer; forOwner: the caller is the main conversation (reuseHint); external: list
// the outside histories it would leave out (agentguard.HideExternal), as a search and state all do.
func (s *Service) describeAgentsFor(ctx context.Context, forOwner, external bool, state, machine, query, space string, previewBudget int) string {
	query = strings.TrimSpace(query)
	external = external || query != "" || state == "all"
	if state == "" && query == "" {
		state = "active"
	}
	now := time.Now()
	var res struct {
		Interactions []proto.Interaction `json:"interactions"`
	}
	_ = s.call(ctx, DeviceAll, DeviceInteractionsList, map[string]any{}, &res)
	type pendingCard struct {
		text   string
		holder string
		folded bool
		source [2]string
	}
	pending := map[[2]string][]pendingCard{}
	folded := map[[2]string]bool{}
	for _, ix := range res.Interactions {
		if sp := identity.SpaceAt(ix.Cwd); sp != "" && sp != space {
			continue
		}
		what := ix.Summary
		if ix.Kind == proto.IxQuestion && len(ix.Questions) > 0 {
			what = "question: " + questionSummary(ix)
		} else if ix.Kind == proto.IxPlan {
			what = "plan awaiting approval: " + planTitle(ix.Plan)
		} else if ix.Kind == proto.IxPermission {
			what = permissionSummary(ix)
		} else if ix.Kind == proto.IxScreen {
			what = "terminal dialog waiting for you"
		}
		session := ix.SessionID
		source := [2]string{ix.MachineID, session}
		isFolded := ix.FoldedUnder != "" && ix.FoldedUnder != session
		if isFolded {
			folded[source] = false // include a folded card only after checking its own session
			session = ix.FoldedUnder
		}
		k := [2]string{ix.MachineID, session}
		// The id goes after the clip: a long request must not cut it off, or interaction_answer has nothing to answer.
		id := " (interaction_id=" + ix.ID + ")"
		pending[k] = append(pending[k], pendingCard{clip(what, max(400-utf8.RuneCountInString(id), 1)) + id, s.cardHolder(ctx, ix.ID), isFolded, source})
	}
	var rows []agentrows.Row
	var offline, unresponsive []string
	hidden := 0
	todos := s.agentTodos(ctx)
	foldedClosed := map[agentrows.Group]int{}
	want, wanted := Device{}, false
	if machine != "" {
		want, wanted = s.machineByName(ctx, machine)
	}
	for _, m := range s.devices(ctx) {
		if machine != "" && (!wanted || want.ID != m.ID) {
			continue
		}
		if !m.Online {
			offline = append(offline, m.Name)
		} else if s.devs != nil {
			if _, sample, _ := s.devs.MachineResources(m.ID); sample != nil {
				if stale, silent := s.silentNode(m, sample, time.Now()); stale {
					unresponsive = append(unresponsive, fmt.Sprintf("%s (nothing reported for %s)", m.Name, silent.Round(time.Second)))
				}
			}
		}
		list, muted, _ := s.sessionsMuted(ctx, m.ID)
		for _, c := range list {
			if c.HiddenByDirectory() || c.IsDeleted() || runSpace(c) != space {
				continue
			}
			if source := [2]string{m.ID, c.SessionID}; c.FoldedUnder() != "" {
				if _, tracked := folded[source]; tracked {
					folded[source] = true
				}
			}
			if c.Assistant || c.FoldedUnder() != "" || c.IsAgyRuntimeChild() {
				continue
			}
			c.State = c.FoldedState()
			group := agentrows.Active
			// Archived ones are out of the apps' lists: only "archived" lists them, and "all" with them marked.
			switch state {
			case "", "all":
			case "archived":
				if !c.Archived {
					continue
				}
			case "active":
				key := [2]string{m.ID, c.SessionID}
				todo := todos[key]
				listState, ended := agentguard.ListState(c), agentsEndedRow(c)
				endedRecently := ended && !c.UpdatedAt.IsZero() && now.Sub(c.UpdatedAt) < agentsEndedWindow
				closedUnread := todo.closed && !todo.retryable && listState == proto.StateUnread &&
					!agentguard.RelayBusy(c) && !c.BackgroundWorking && !c.AwaitsReply && len(pending[key]) == 0
				switch {
				case closedUnread && query == "":
					if !c.Archived && !muted[c.SessionID] {
						switch {
						case !ended:
							foldedClosed[agentrows.Idle]++
						case endedRecently:
							foldedClosed[agentrows.Ended]++
						}
					}
					continue
				case closedUnread || c.AwaitsReply || listState == proto.StateNeedsYou ||
					!ended && (listState == proto.StateWorking || listState == proto.StateUnread):
				case query != "" || muted[c.SessionID]: // explicit active searches and muted rows skip the reuse groups
					continue
				case ended:
					if !endedRecently {
						continue
					}
					group = agentrows.Ended
				case listState == proto.StateIdle:
					group = agentrows.Idle
				default:
					continue
				}
			case "ended":
				if !agentsEndedRow(c) {
					continue
				}
			case "done":
				if agentguard.SnapshotGroupOf(c, now) != agentguard.SnapshotDone || muted[c.SessionID] {
					continue
				}
			case "muted":
				if agentguard.SnapshotGroupOf(c, now) == agentguard.SnapshotOutside || !muted[c.SessionID] {
					continue
				}
			default:
				if agentguard.ListState(c) != state {
					continue
				}
			}
			if c.Archived && state != "all" && state != "archived" {
				continue
			}
			if k := [2]string{m.ID, c.SessionID}; !external && agentguard.HideExternal(c, todos[k].id != "" && !todos[k].closed, len(pending[k]) > 0) {
				hidden++
				continue
			}
			todo := todos[[2]string{m.ID, c.SessionID}]
			rows = append(rows, agentrows.Row{Machine: m, Session: c, Group: group, TodoID: todo.id, TodoTitle: todo.title})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Group != rows[j].Group {
			return rows[i].Group < rows[j].Group
		}
		if ri, rj := agentrows.Rank(agentguard.ListState(rows[i].Session), rows[i].Session.AwaitsReply), agentrows.Rank(agentguard.ListState(rows[j].Session), rows[j].Session.AwaitsReply); ri != rj {
			return ri < rj
		}
		return rows[i].Session.UpdatedAt.After(rows[j].Session.UpdatedAt)
	})
	var partial bool
	if query != "" {
		rows, partial = agentrows.NewSearch(query, s.call).Filter(ctx, rows)
	}
	// Bound each group (the default view's) or the whole list, newest first within each, and say what was left out.
	limits := map[agentrows.Group]int{agentrows.Active: agentsListShown}
	if state == "active" {
		limits[agentrows.Idle], limits[agentrows.Ended] = agentsIdleShown, agentsEndedShown
	}
	shown := map[agentrows.Group]int{}
	more := map[agentrows.Group]int{}
	kept := rows[:0]
	for _, r := range rows {
		if shown[r.Group] >= limits[r.Group] {
			more[r.Group]++
			continue
		}
		shown[r.Group]++
		kept = append(kept, r)
	}
	rows = kept
	writeRow := func(r agentrows.Row, compact bool) string {
		var b strings.Builder
		c := r.Session
		fmt.Fprintf(&b, "- [%s] %s · machine=%s session_id=%s · %s", agentguard.ListStateLabel(c), textfmt.ListLabel(c), r.Machine.ID, c.SessionID, c.Cwd)
		if c.SourceKind != "" {
			fmt.Fprintf(&b, " · source=%s instance=%s", c.SourceKind, c.SourceInstanceID)
			if agentguard.ViewOnly(c) { // agent_send's refusal gives the reason
				b.WriteString(" · view-only")
			}
		}
		if c.Archived {
			b.WriteString(" · archived")
		}
		if c.Launcher != "" {
			fmt.Fprintf(&b, " · launcher=%s", c.Launcher)
			if c.OffLauncher { // its claude was resumed without Persona's command (#11792)
				fmt.Fprintf(&b, " (off_launcher: started on it, but its claude now runs without Persona's start command, "+
					"e.g. herdr's bare resume after a restart, so not on %s)", c.Launcher)
			}
		}
		if model := agentrows.Model(c); model != "" { // with launcher=: the model a reuse goes on with
			fmt.Fprintf(&b, " · model=%s", model)
			if c.Effort != "" {
				fmt.Fprintf(&b, " effort=%s", c.Effort)
			}
		}
		if sandbox := agentguard.Sandbox(c); sandbox != "" {
			fmt.Fprintf(&b, " · sandbox=%s", sandbox)
		}
		if used, limit := contextpolicy.Usage(c); used > 0 && limit > 0 { // full where its CLI compacts it
			fmt.Fprintf(&b, " · context=%d%%", min(100, used*100/limit))
		}
		if t, ok := todos[[2]string{r.Machine.ID, c.SessionID}]; ok {
			if t.closed {
				fmt.Fprintf(&b, " · todo=%s (closed)", t.id)
			} else {
				fmt.Fprintf(&b, " · todo=%s", t.id)
			}
		}
		if reset, ok := usagelimit.Reset(c); ok { // stopped on its subscription's usage limit (usage_limit.go)
			fmt.Fprintf(&b, " · usage_limit resets_at=%s", reset.Format(time.RFC3339))
		} else if c.TurnErrorKind == proto.TurnErrorUsageLimit && c.TurnError != "" {
			b.WriteString(" · usage_limit")
		}
		if agentguard.UpstreamStallRow(c) { // stalled on an exhausted upstream pool or consecutive 5xx turns (fleet_upstream.go, #13372)
			b.WriteString(" · upstream_unavailable")
			if n := s.upstreamAttempts(r.Machine.ID, c); n >= upstreamStallAfter {
				fmt.Fprintf(&b, " attempts=%d", n)
			}
		}
		if !c.UpdatedAt.IsZero() {
			fmt.Fprintf(&b, " · %s", ago(c.UpdatedAt))
		}
		if mode := agentguard.UltracodeState(c.Ultracode); mode != "" {
			fmt.Fprintf(&b, " · ultracode=%s", mode)
		}
		if c.Loop != nil {
			b.WriteString(" · /loop")
		}
		if n := len(c.Background); n > 0 {
			fmt.Fprintf(&b, " · background tasks %d", n)
		}
		if state == "done" {
			b.WriteString(" · work=done")
		}
		if state == "muted" {
			b.WriteString(" · muted")
		}
		if hint := reuseHint(c, forOwner); hint != "" && state != "muted" {
			fmt.Fprintf(&b, " · reuse=%s", hint)
		}
		b.WriteString("\n")
		b.WriteString(s.ownerInputs.ShowObserved(ctx, s.ownerInputRef(r.Machine.ID, c.SessionID)))
		// A row of the reuse groups (and of done, muted and ended) says what it concluded, which is what a reuse needs.
		conclusion := ""
		if c.Work != nil && c.Work.Phase != proto.WorkWorking && c.Work.Line != "" {
			conclusion = clip(oneLine(c.Work.Line), readsize.FreeText)
		}
		reuseRow := r.Group != agentrows.Active || state == "ended"
		if conclusion != "" && (query != "" || state == "done" || state == "muted" || reuseRow) && !compact {
			fmt.Fprintf(&b, "    conclusion: %s\n", conclusion)
		}
		for _, w := range runningWorkflows(c, now) { // its turn ended to wait for them: not done (#2935)
			fmt.Fprintf(&b, "    background workflow running (waiting on its result; not finished): %s\n", prompts.RenderSnapshotWorkflow(w))
		}
		for _, p := range pending[[2]string{r.Machine.ID, c.SessionID}] {
			if !p.folded || folded[p.source] {
				fmt.Fprintf(&b, "    %s: %s\n", p.holder, p.text)
			}
		}
		if c.AwaitsReply && c.Asks != "" {
			fmt.Fprintf(&b, "    asking you, no reply yet: %s\n", c.Asks)
		}
		if agentguard.UpstreamStallRow(c) {
			fmt.Fprintf(&b, "    upstream error: %s\n", clip(oneLine(c.TurnError), 300))
		}
		// Why it waits, while it does (a dialog's first line, a host's reason), as the apps' rows show it; else its last
		// words, which a reuse row leaves to its conclusion when it has one.
		if last := c.LastText; c.State == proto.StateNeedsYou && strings.TrimSpace(c.AttentionReason) != "" {
			fmt.Fprintf(&b, "    last said: %s\n", clip(oneLine(c.AttentionReason), readsize.FreeText))
		} else if last != "" && (!reuseRow || conclusion == "") && !compact {
			fmt.Fprintf(&b, "    last said: %s\n", clip(oneLine(last), readsize.FreeText))
		}
		return b.String()
	}
	// The rows come to about readsize.ListPreview bytes: the idle and ended groups lose their tails first, then the
	// free text of the active rows goes, then the tail of the working and unread ones. A row that needs you stays.
	var b strings.Builder
	if partial {
		fmt.Fprintln(&b, prompts.RenderAgentSearchPartial())
	}
	if len(offline) > 0 {
		fmt.Fprintf(&b, "(offline machines: %s)\n", strings.Join(offline, ", "))
	}
	if len(unresponsive) > 0 { // the link is up but the node is not answering: its agents' states below may be old
		fmt.Fprintf(&b, "(unresponsive machines, calls to them may hang: %s)\n", strings.Join(unresponsive, ", "))
	}
	if machine == "" || wanted {
		b.WriteString(s.healthLines(ctx, want.ID))
	}
	foot := b.String()
	b.Reset()
	order := []agentrows.Group{agentrows.Active, agentrows.Idle, agentrows.Ended}
	fit := make([]readsize.Group, len(order))
	for g, grp := range order {
		fit[g].Sticky = grp == agentrows.Active
		for _, r := range rows {
			if r.Group == grp {
				pinned := agentguard.ListState(r.Session) == proto.StateNeedsYou || len(pending[[2]string{r.Machine.ID, r.Session.SessionID}]) > 0
				// An idle row of the default view is its one line: what it said last is agent_read's, not the list's.
				fit[g].Rows = append(fit[g].Rows, readsize.Row{Full: writeRow(r, state == "active" && grp == agentrows.Idle), Short: writeRow(r, true), Pinned: pinned})
			}
		}
	}
	if previewBudget <= 0 {
		previewBudget = readsize.ListPreview
	}
	text, left := readsize.FitRows(previewBudget-len(foot)-readsize.ListReserve, fit)
	if len(rows) == 0 && len(more) == 0 && len(foldedClosed) == 0 {
		b.WriteString("No agents match.\n")
	}
	for gi, g := range order {
		more[g] += left[gi]
		if state == "active" && (len(rows) > 0 || len(more) > 0 || len(foldedClosed) > 0) {
			switch {
			case g == agentrows.Active:
				b.WriteString("Active (needs you, working, finished unread):\n")
				if len(text[gi]) == 0 && more[g] == 0 {
					b.WriteString("- none\n")
				}
			case len(text[gi]) == 0 && more[g] == 0 && foldedClosed[g] == 0:
				continue
			case g == agentrows.Idle:
				b.WriteString("Idle, live and at rest (newest first; agent_send goes on with one in its own context):\n")
			default:
				fmt.Fprintf(&b, "Ended in the last %d hours (newest first; reuse= says how to go on with one in its own context):\n",
					int(agentsEndedWindow.Hours()))
			}
		}
		for _, row := range text[gi] {
			b.WriteString(row)
		}
		if n := foldedClosed[g]; n > 0 {
			fmt.Fprintf(&b, "(%d finished unread with closed to-dos: agents_list state=unread)\n", n)
		}
		if n := more[g]; n > 0 {
			switch {
			case state != "active":
				fmt.Fprintf(&b, "(%d more not shown, older ones: narrow with machine, query or state)\n", n)
			case g == agentrows.Idle:
				fmt.Fprintf(&b, "(%d more idle: agents_list state=idle)\n", n)
			case g == agentrows.Ended:
				fmt.Fprintf(&b, "(%d more ended in the last %d hours: agents_list state=ended)\n", n, int(agentsEndedWindow.Hours()))
			default:
				fmt.Fprintf(&b, "(%d more active: agents_list state=working or state=unread lists them)\n", n)
			}
		}
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "(+%d external view-only histories hidden: include_external=true lists them)\n", hidden)
	}
	return b.String() + foot
}

func (s *Service) toolAgentRead(ctx context.Context, id string, q readsize.Query, space string) (string, error) {
	m, c, err := s.findAgentInSpace(ctx, "", id, &space, true)
	if err != nil {
		return "", err
	}
	return s.agentTranscript(ctx, m, c, q)
}

func (s *Service) agentTranscript(ctx context.Context, m Device, c proto.Session, q readsize.Query) (string, error) {
	text, err := s.readAgentPage(ctx, m.ID, c.SessionID, q, readsize.AgentHeading(agentLabel(c), m.Name, agentguard.ListStateLabel(c), c),
		s.ownerInputs.ShowObserved(ctx, s.ownerInputRef(m.ID, c.SessionID)), false)
	// Main sends the owner to a long reply. It is told so beside the links, not in the tool's description, which every
	// request carries. A read that fills the answer is a history, not a reply.
	rule := "\n" + prompts.SuperviseRule("reply_link") + "\n"
	if reader, ok := ownerfence.ObserverOf(ctx); ok && len(text) > longRead && len(text)+len(rule) < textfmt.TranscriptMaxBytes && s.isMainOn(ctx, reader.Machine, reader.Session) {
		text += rule
	}
	return text, err
}

// longRead is how many bytes of an Agent's words are more than Main would tell again.
const longRead = 2000

func (s *Service) readAgentPage(ctx context.Context, machine, session string, q readsize.Query, head, observed string, conversation bool) (string, error) {
	if o, ok := ownerfence.ObserverOf(ctx); ok && !q.Scope.Bound() {
		q.Scope = s.readViews.Bind(ctx, s.canonical(o.Machine)+"\x00"+o.Session, machine, session, conversation, s.agentCallerSpace(ctx, o.Machine, o.Session))
	}
	params, err := q.Params(session)
	if err != nil {
		return "", err
	}
	var page readsize.Page
	if err := s.call(ctx, machine, DeviceSessionItems, params, &page); err != nil {
		return "", err
	}
	link := func(id string) string {
		if id == "" {
			return ""
		}
		return deeplink.At(sessionPath(machine, session, conversation), id)
	}
	if q.Since != nil && page.MoreAfter && !page.Partial && page.ToSeq != nil && *page.ToSeq > *q.Since && q.MatchesHistory(page.History, *page.ToSeq) {
		budget := q.RenderBudget(len(head))
		count, size := q.RenderedSize(page.Items, link)
		for steps := 1; steps < readsize.MaxSinceSeqPages && page.MoreAfter && !page.Partial && page.ToSeq != nil; steps++ {
			if count > 0 && size >= budget {
				break
			}
			nextParams := map[string]any{
				"session_id":  session,
				"lazy_images": true,
				"after_seq":   *page.ToSeq,
				"limit":       readsize.SinceSeqPageLimit,
			}
			var next readsize.Page
			if err := s.call(ctx, machine, DeviceSessionItems, nextParams, &next); err != nil {
				break
			}
			if next.Partial || next.History != page.History || next.ToSeq == nil || *next.ToSeq <= *page.ToSeq {
				break
			}
			combined := make([]proto.Item, 0, len(page.Items)+len(next.Items))
			combined = append(combined, page.Items...)
			combined = append(combined, next.Items...)
			nextCount, nextSize := q.RenderedSize(combined, link)
			if count > 0 && nextSize > budget {
				break
			}
			page.Items, page.ToSeq, page.MoreAfter = combined, next.ToSeq, next.MoreAfter
			count, size = nextCount, nextSize
		}
	}
	return page.Render(q, head, observed, link), nil
}

// permissionSummary is what an approval card asks and, when the agent said, why it asks.
func permissionSummary(ix proto.Interaction) string {
	what := "permission needed for " + ix.ToolName
	if ix.Summary != "" {
		what += ": " + ix.Summary
	}
	if ix.Reason != "" {
		what += " (why it asks: " + ix.Reason + ")"
	}
	return what
}

// cardHolder says whom pending card id waits for, as agents_list puts it: the user, who sees it, or the conversation
// that holds it before they do.
func (s *Service) cardHolder(ctx context.Context, id string) string {
	main := s.settings(ctx).Main
	s.fleet.mu.Lock()
	defer s.fleet.mu.Unlock()
	p := s.fleet.interactions[id]
	switch {
	case p == nil || p.route == nil:
		return "waiting for you"
	case p.route.to == main:
		return "held by Main, not shown to the user yet"
	}
	return "held by its supervisor, not shown to the user yet"
}

// questionSummary is every question of an interaction with its options, so agents_list carries what answering one
// (interaction_answer) needs without a second call: "Send? (Send / Don't send)".
func questionSummary(ix proto.Interaction) string {
	parts := make([]string, 0, len(ix.Questions))
	for _, q := range ix.Questions {
		part := q.Question
		if len(q.Options) > 0 {
			part += "（" + ownerfence.OptionLabels(q) + "）"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " / ")
}

// sendParams are an agent_send's session.send parameters.
func sendParams(session, text string, dismissNotice bool) map[string]any {
	return agentguard.SendParams(session, text, "", dismissNotice)
}

func sendParamsWithInputID(session, text, id string) map[string]any {
	return agentguard.SendParams(session, text, id, false)
}
