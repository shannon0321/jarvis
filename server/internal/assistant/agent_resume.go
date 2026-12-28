package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The assistant's resume of a stopped agent (#8099). A stopped agent is read-only (node stopped.go, #4754): no message
// wakes it, and Persona's own follow-ups (rework, relayed answers, digests) are still never delivered to it. What the
// assistant may do is resume it, as the user's Resume on its terminal page does, when it sends that agent more work:
// agent_send to a stopped agent resumes it, moreWorkReason the reason the user sees. The resume is
//
//   - the same node call as the user's Resume: session.start with resume_session_id and a node-side recovery guard
//     (node node.go fillResume: the session's own launcher, directory, model and permission mode; the shell it left
//     when that is still there, else a new tab), the text as its first message;
//   - supervised: the agent is on an open task of this conversation already, or the call gives task (the main
//     conversation), which makes it one as agent_send with a task does (wakeResumed); only the main conversation in a
//     turn the owner's own message started may wake the owner's session with no task (agentguard.PlainResume);
//   - visible: the phone's confirmation and the task's card say which agent was resumed and why (resume_note);
//   - compacted before the text goes in when its context is nearly full (#11137): resumed without a first message,
//     then the text sent with compact_if_full, so the node runs the runtime's own /compact and sends once it is done
//     (node compact_before_send.go). Only a failed compaction, or a runtime Persona cannot compact, falls back to a
//     replacement, saying why;
//   - refused for user/unknown stops, offline computers, or the node's own start refusals. The main conversation's own
//     agent_send, which acts for the owner, also resumes an Agent that ended without an owner's Stop (told to quit:
//     exit; ended on its own: unknown) when its node takes that (capabilities.delegated_resume): session.start with
//     resume_delegated, which the node rechecks under the same lock (node stop_provenance.go). An owner's Stop (user)
//     stays the owner's Resume's, and so does every stop a lead, a scheduled run or an automatic follow-up meets.

func (s *Service) checkAgentSendSettings(ctx context.Context, am Device, c proto.Session, model, effort string, settingsOnly bool) error {
	efforts := c.Efforts
	if model != "" && c.Launcher != "" && s.acceptsEffort(ctx, am.ID, c.Launcher, effort) {
		efforts = append(slices.Clone(efforts), effort) // the session lists the levels of the model it runs now
	}
	if err := agentguard.CheckSendSettings(c.Agent, efforts, model, effort); err != nil {
		return err
	}
	if model != "" && !s.supervisionTiers(ctx).AllowsModel(c.Launcher, model) {
		return fmt.Errorf("model %q is configured on a different launcher than %q; nothing was sent", model, c.Launcher)
	}
	if (model != "" || effort != "") && !settingsOnly && !s.nodeTakesAgentSendSettings(am.ID) {
		return fmt.Errorf("the node on %s does not support changing model or effort with agent_send; nothing was sent", am.Name)
	}
	return nil
}

func (s *Service) applyAgentSettingsOnly(ctx context.Context, machine, self string, am Device, c proto.Session, model, effort string, stopped, combined bool, args json.RawMessage) (string, error) {
	t, theirs, err := s.supervisedElsewhere(ctx, self, am, c)
	if err != nil {
		return "", err
	}
	main := s.isMain(ctx, self) && (!theirs || s.mayReviewForLeader(ctx, self, t))
	if theirs && !main {
		return "", fmt.Errorf("%s is on another conversation's open task %s (%q); only its supervisor may change its settings", agentLabel(c), t.ID, t.Title)
	}
	e, _ := s.workEntry([2]string{am.ID, c.SessionID})
	recovering := main && e.InteractionID != "" && !wentOn(c, e) && workerror.OffersModelRecovery(e.Work)
	if err := agentguard.SettingsOnlyCheck(agentLabel(c), am.Name, c, stopped, combined, recovering); err != nil {
		return "", err
	}
	if _, err := s.ownerAction(ctx, machine, self, am.ID, c.SessionID); err != nil {
		return "", err
	}
	change := agentguard.FormatSettingsChange(model, effort)
	if ok, err := s.confirmOutbound(ctx, machine, self, "agent_send", change, agentLabel(c)+" · "+am.Name+"\n\n"+change, args); err != nil {
		return "", err
	} else if !ok {
		return "The user declined on the phone: nothing was changed.", nil
	}
	if err := s.call(ctx, am.ID, DeviceSessionModes, agentguard.SettingsModeParams(c.SessionID, model, effort), nil); err != nil {
		return "", err
	}
	return agentguard.SettingsOnlyReceipt(agentLabel(c), am.Name, model, effort), nil
}

// agentContextSelection resolves the exact launcher, model and effort before any send is queued.
func (s *Service) agentContextSelection(ctx context.Context, am Device, c proto.Session, model, effort string, policy *proto.ContextPolicy, stopped bool) (*proto.LaunchBinding, error) {
	if !s.nodeContextPolicy(am.ID) || c.Launcher == "" {
		return nil, contextpolicy.Refuse(contextpolicy.Unsupported)
	}
	previous := contextpolicy.Binding(c)
	if previous != nil {
		model, effort = cmp.Or(model, previous.Model), cmp.Or(effort, previous.Effort)
		pinned, _, _ := contextpolicy.Inherit(contextpolicy.Layer{Policy: policy}, contextpolicy.Layer{Policy: &previous.Policy})
		if model == previous.Model && effort == previous.Effort && pinned.Equal(&previous.Policy) {
			if contextpolicy.Project(c).State == contextpolicy.Mismatch {
				return nil, contextpolicy.Refuse(contextpolicy.StaleBinding)
			}
			return previous, nil
		}
		policy = &pinned
	}
	if c.RequestedModel != nil {
		model = cmp.Or(model, *c.RequestedModel)
	}
	model, effort = cmp.Or(model, c.Model), cmp.Or(effort, c.Effort)
	params := map[string]any{"context_policy": policy}
	if err := s.resolveLaunchSelection(ctx, am.ID, models.SelectionRequest{Launcher: c.Launcher, Model: model, Effort: effort,
		ExplicitLauncher: true, ExplicitModel: model != ""}, params); err != nil {
		return nil, err
	}
	if !stopped || c.BackgroundWorking || len(c.Queued) != 0 || c.PendingInteractions != 0 {
		return nil, contextpolicy.Refuse(contextpolicy.RequiresRebind)
	}
	binding, _ := params["context_binding"].(*proto.LaunchBinding)
	return binding, nil
}

func putAgentContext(params map[string]any, binding *proto.LaunchBinding) {
	params["launcher"], params["model"], params["effort"] = binding.Launcher, binding.Model, binding.Effort
	params["context_policy"], params["context_binding"] = binding.Policy, binding
}

func (s *Service) applyAgentContextOnly(ctx context.Context, machine, self string, am Device, c proto.Session, binding *proto.LaunchBinding, combined bool, args json.RawMessage) (proto.ToolResult, error) {
	if combined {
		return proto.ToolResult{}, contextpolicy.Refuse(contextpolicy.RequiresRebind)
	}
	ctx, err := s.supervisoryAction(ctx, machine, self, am.ID, c.SessionID)
	if err != nil {
		return proto.ToolResult{}, err
	}
	if _, err := s.ownerAction(ctx, machine, self, am.ID, c.SessionID); err != nil {
		return proto.ToolResult{}, err
	}
	if contextpolicy.Equal(binding, contextpolicy.Binding(c)) {
		return agentContextReceipt(c, binding), nil
	}
	delegated, err := s.resumeCheck(ctx, self, am, c, nil, s.isMain(ctx, self))
	if err != nil {
		return proto.ToolResult{}, err
	}
	requested, _ := json.Marshal(binding.Policy)
	change := i18n.T(s.lang(ctx), "context-policy.context_policy_rebind", i18n.Args{
		"requested": i18n.Verbatim(string(requested)),
	})
	if ok, err := s.confirmOutbound(ctx, machine, self, "agent_send", change, agentLabel(c)+" · "+am.Name+"\n\n"+change, args); err != nil {
		return proto.ToolResult{}, err
	} else if !ok {
		return proto.ErrorResult(proto.ToolErrorDeclined, "The user declined on the phone: nothing was changed.", 0), nil
	}
	params := resumeParams(c, "", delegated)
	putAgentContext(params, binding)
	var result struct {
		Session proto.Session `json:"session"`
	}
	if err := s.sessionDriver(am.ID).Resume(ctx, params, &result); err != nil {
		return proto.ToolResult{}, err
	}
	return agentContextReceipt(result.Session, binding), nil
}

func agentContextReceipt(row proto.Session, binding *proto.LaunchBinding) proto.ToolResult {
	data, _ := json.Marshal(struct {
		Delivery string               `json:"delivery"`
		Context  contextpolicy.Report `json:"context"`
	}{"none", contextpolicy.Describe(contextpolicy.Override, binding.Policy, binding, contextpolicy.Native(row), binding.Capability)})
	result := proto.TextResult(string(data), false)
	result.StructuredContent = data
	return result
}

func (s *Service) nodeTakesAgentSendSettings(machine string) bool {
	node, ok := s.physicalDevices().(nodeAnnouncer)
	return ok && node.NodeAnnounced(machine, nodeproto.AgentSendSettings)
}

// moreWorkReason is why an agent_send resumed a stopped agent, as its task's card and the phone say it.
func (s *Service) moreWorkReason(ctx context.Context) string {
	return i18n.T(s.lang(ctx), "assistant-tasks.resume_more_work")
}

// stoppedAfterSend resolves a race with the Node's next inventory update.
// Only a verified natural stop permits a second call with the same input.
func (s *Service) stoppedAfterSend(ctx context.Context, machine, id string) (proto.StopCause, bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var info struct {
		StopCause proto.StopCause `json:"stop_cause"`
	}
	err := s.call(ctx, machine, "session.info", map[string]any{"session_id": id}, &info)
	return info.StopCause, err == nil && agentguard.NaturalStop(info.StopCause)
}

// resumeAllowed checks a resume before anything is asked or started: the computer reachable, room left in the agent's
// context, and a task of self's it will be on (one it is on, or task, which the send's checks go on with). Only
// recorded non-user stops: the automatic flows that resume (rework, routed PR events, inbox forwards) use it.
func (s *Service) resumeAllowed(ctx context.Context, self string, am Device, c proto.Session, task *sendTask) error {
	_, err := s.resumeCheck(ctx, self, am, c, task, false)
	return err
}

// resumeCheck is resumeAllowed for agent_send. forOwner: the call is the main conversation's, which acts for the
// owner and may also resume an Agent that ended without an owner's Stop (exit, unknown) when its node takes that;
// delegated then says the resume needs session.start's resume_delegated.
func (s *Service) resumeCheck(ctx context.Context, self string, am Device, c proto.Session, task *sendTask,
	forOwner bool) (delegated bool, err error) {
	delegated, err = s.resumeEligibility(ctx, am, c, forOwner)
	if err != nil {
		return false, err
	}
	if task != nil {
		return delegated, nil // sendTaskAllowed checks it next, as for any hand-off
	}
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return false, err
	}
	t, ok := s.openTodoOfAgent(am.ID, c.SessionID)
	if !ok {
		// The owner's own turn may wake the owner's session with no task: nothing is made, nothing is supervised.
		if a, _ := ownerfence.ActionOf(ctx); agentguard.PlainResume(s.isMain(ctx, self), a.Owner.Seq != 0) {
			return delegated, nil
		}
		return false, errors.New(agentguard.NoTaskRefusal(agentLabel(c), s.isMain(ctx, self)))
	}
	if err := othersTask(c, t, self); err != nil {
		return false, fmt.Errorf("%w; it is not yours to resume. Nothing was started or sent", err)
	}
	return delegated, nil
}

// resumeEligibility verifies the original session's resume capability before changing task state.
func (s *Service) resumeEligibility(ctx context.Context, am Device, c proto.Session, forOwner bool) (delegated bool, err error) {
	cause := proto.StopUnknown
	nodeTakes := false
	if c.Capabilities != nil {
		cause = c.Capabilities.StopCause
		nodeTakes = c.Capabilities.DelegatedResume
	}
	if c.Archived {
		// Archive snapshots may predate the stop or a later user close. Only the node's saved cause authorizes resume.
		var info struct {
			StopCause proto.StopCause `json:"stop_cause"`
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.call(cctx, am.ID, "session.info", map[string]any{"session_id": c.SessionID}, &info)
		cancel()
		if err != nil {
			return false, agentguard.ResumeFailed(agentLabel(c), am.Name, fmt.Errorf("could not verify the node's stop cause: %w", err))
		}
		cause = info.StopCause
	}
	if !cause.AllowsSupervisorResume() {
		if !forOwner || !cause.AllowsDelegatedResume() || !nodeTakes {
			return false, proto.RefuseWork(proto.WorkErrorResumeRefused, errors.New(agentguard.ResumeRefused(agentLabel(c), am.Name, cause, forOwner, nodeTakes)))
		}
		delegated = true // an Agent that ended without an owner's Stop, resumed for the owner (node resume_delegated)
	}
	if d, ok := s.device(ctx, am.ID); !ok || !d.Reachable {
		return false, proto.RefuseWork(proto.WorkErrorComputer, agentguard.ResumeFailed(agentLabel(c), am.Name, machineOffline(am.Name)))
	}
	if contextFull(c) && !agentguard.Compactable(c) {
		return false, proto.RefuseWork(proto.WorkErrorResumeRefused, agentguard.ResumeFailed(agentLabel(c), am.Name, fmt.Errorf("its context is nearly full (%d of %d tokens) and %s, so it cannot be compacted "+
			"before your text goes in", c.ContextTokens, c.ContextWindow, agentguard.NotCompactable(c))))
	}
	return delegated, nil
}

// contextFull: what the model saw in c's latest reply fills proto.ContextNearlyFullShare of its window (both known).
func contextFull(c proto.Session) bool {
	return proto.ContextNearlyFull(int(c.ContextTokens), int(c.ContextWindow))
}

// compactSendWait bounds a send that may compact first: a compaction takes minutes (node compactBeforeSendDeadline).
const compactSendWait = 15 * time.Minute

// resumeParams are the node's session.start params for resuming c with text as its first message: the user's Resume
// (the node fills in what the session ran with) plus the prompt and an eligibility recheck on that node; delegated:
// the main conversation's resume for the owner of an Agent that ended without an owner's Stop (resumeCheck).
func resumeParams(c proto.Session, text string, delegated bool) map[string]any {
	p := map[string]any{"resume_session_id": c.SessionID, "prompt": text, "resume_automatic": true}
	if delegated {
		p["resume_delegated"] = true
	}
	return p
}

// resumeAndSend resumes stopped agent c of am with params' text as its first message (resumeParams) and says so in
// conversation self: on task's card when the send made or found one, else on the open task of self's it is on.
// handed is what the receipt says of the attachments. The text is noted before it goes, as any agent_send's
// (noteAgentSend, #7539).
func (s *Service) resumeAndSend(ctx context.Context, self string, am Device, c proto.Session, delegated bool, params map[string]any, why, told, handed string,
	task *handedTask) (proto.ToolResult, error) {
	return s.resumeAndSendOnTask(ctx, self, am, c, delegated, params, why, told, handed, task, "")
}

func (s *Service) resumeAndSendOnTask(ctx context.Context, self string, am Device, c proto.Session, delegated bool, params map[string]any,
	why, told, handed string, task *handedTask, todoID string) (proto.ToolResult, error) {
	text, _ := params["text"].(string)
	wait := 5 * time.Minute // a resume can take minutes
	if contextFull(c) {
		wait += compactSendWait // and then a compaction (#11137)
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	sendNote, err := s.noteAgentSend(sctx, self, am.ID, c.SessionID, todoID, text) // more from its task's conversation reopens an accepted task (#6726, #7539)
	if err != nil {
		return proto.ToolResult{}, task.sendFailed(sctx, s, err)
	}
	var res struct {
		Session proto.Session `json:"session"`
	}
	c.MachineID = am.ID
	inputID, _ := params["client_msg_id"].(string)
	full := contextFull(c) // resumeAllowed let only a compactable one through
	startParams := resumeParams(c, text, delegated)
	for _, key := range []string{"model", "effort", "agent_send_settings", "launcher", "context_policy", "context_binding"} {
		if value, ok := params[key]; ok {
			startParams[key] = value
		}
	}
	if full {
		// Resumed without a first message, then the text sent with compact_if_full: the node compacts it with its own
		// /compact first and sends once that is done (#11137).
		delete(startParams, "prompt")
	} else {
		// The first message keeps its input id: without one the resume reads as the session's opening input again, and
		// its causality would keep that turn's trust (causalSend).
		for _, key := range []string{"client_msg_id", "once_id"} {
			if id, ok := params[key]; ok {
				startParams[key] = id
			}
		}
	}
	err = s.sessionDriver(am.ID).Resume(sctx, startParams, &res)
	if err != nil {
		if full && sendUnknown(err) {
			// This start carried no prompt. Keep supervision of the possibly resumed agent, but no turn is
			// attributed to text that the second call never sent.
			sendNote.sent(sctx, rpc.NotSent(err))
			if task != nil && task.made {
				s.taskCard(sctx, task.self, task.todo.ID, task.wake)
			}
			return proto.ToolResult{}, fmt.Errorf("%w (the agent may have resumed without a first message; check with agent_read before resuming again)", err)
		}
		sendNote.sent(sctx, err)
		if sendUnknown(err) {
			return agentSendFailure(c, inputID, err, task.sendFailed(sctx, s, err))
		}
		return agentSendFailure(c, inputID, err, task.sendFailed(sctx, s, agentguard.ResumeFailed(agentLabel(c), am.Name, err)))
	}
	compacted := ""
	delivery := "and sent"
	state := "delivered"
	if full {
		send := maps.Clone(params)
		delete(send, "model")
		delete(send, "effort")
		delete(send, "context_policy")
		delete(send, "context_binding")
		delete(send, "launcher")
		delete(send, "agent_send_settings") // The resumed process already took the settings.
		if binding, ok := startParams["context_binding"].(*proto.LaunchBinding); ok {
			send["context_binding_fingerprint"] = binding.Fingerprint
		}
		send["compact_if_full"] = true
		var sent agentSendReply
		err = s.call(sctx, am.ID, DeviceSessionSend, send, &sent)
		sendNote.sent(sctx, err, sent)
		if err != nil {
			if sendUnknown(err) {
				return agentSendFailure(c, inputID, err, task.sendFailed(sctx, s, err))
			}
			if errCode(err) == proto.CodeCompactFailed {
				return agentSendFailure(c, inputID, err, task.sendFailed(sctx, s, agentguard.CompactFailed(agentLabel(c), am.Name, err, true)))
			}
			return agentSendFailure(c, inputID, err, task.sendFailed(sctx, s, fmt.Errorf("resumed %s on %s, but the text did not go in: %w", agentLabel(c), am.Name, err)))
		}
		s.logf("resume %s on %s: context %d of %d, compacted before the text: %v", short(c.SessionID), am.ID, c.ContextTokens, c.ContextWindow, sent.Compacted)
		if sent.Compacted {
			compacted = fmt.Sprintf(" Its context was nearly full (%d of %d tokens), so it compacted it with its own /compact first.", c.ContextTokens, c.ContextWindow)
		} else if sent.Queued {
			delivery = "and queued the message for compaction"
			state = "waiting"
		}
	} else {
		sendNote.sent(sctx, err)
	}
	s.logf("resume %s on %s for %s: %s", short(c.SessionID), am.ID, self, why)
	note := s.resumeNote(sctx, c, am, why)
	said := ""
	if task != nil {
		said = task.sent(sctx, s, told)
		s.noteResume(sctx, self, task.todo.ID, am.ID, c.SessionID, note)
		s.ensureSupervisor(sctx, task.todo.ID) // made or kept by adoptAgent; never left without a supervisor
	} else if todoID != "" {
		s.noteResume(sctx, self, todoID, am.ID, c.SessionID, note)
	} else if t, ok := s.openTodoOfAgent(am.ID, c.SessionID); !ok {
		said = agentguard.PlainResumeReceipt // allowed only for the owner's own turn (resumeCheck)
	} else {
		s.ensureSupervisor(sctx, t.ID) // its task goes on with a supervisor, as a successor's does (tasks_successor.go)
		if _, err := s.appendFeed(sctx, self, feedRouted, t.ID, map[string]string{"text": told, "from": routedFromAssistant,
			"machine_id": am.ID, "session_id": c.SessionID}); err != nil {
			s.logf("task %s: routed feed: %v", t.ID, err)
		}
		s.noteResume(sctx, self, t.ID, am.ID, c.SessionID, note)
		said = fmt.Sprintf(" It works for your task %s (%q).", t.ID, t.Title)
	}
	receipt := fmt.Sprintf("Resumed %s on %s (same session, with its context, on its own launcher and permission mode) %s.",
		agentLabel(c), am.Name, delivery) + compacted + handed + said + sendNote.reopenWords()
	return toolreg.WorkResult(receipt, agents.AgentSendReceipt(c, inputID, state, cmp.Or(todoID, task.receiptTodoID())), nil)
}

// resumeNote is the line the user reads about a resume: which agent, where, and why.
func (s *Service) resumeNote(ctx context.Context, c proto.Session, am Device, why string) string {
	return i18n.T(s.lang(ctx), "assistant-tasks.resume_note", i18n.Args{"agent": agentLabel(c), "machine": am.Name, "why": why})
}

// noteResume puts the resume's note on task id's card in conversation self, as Persona's, naming the run it resumed
// (machine, sid; #10465).
func (s *Service) noteResume(ctx context.Context, self, id, machine, sid, note string) {
	if _, err := s.appendFeed(ctx, self, feedRouted, id, map[string]string{"text": note, "from": routedFromAssistant,
		"machine_id": machine, "session_id": sid}); err != nil {
		s.logf("task %s: resume feed: %v", id, err)
	}
}
