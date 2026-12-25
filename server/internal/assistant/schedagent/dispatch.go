package schedagent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// ErrTaskBusy signals that the target Agent is currently working or waiting on the user and if_busy is skip.
var ErrTaskBusy = i18n.Err("assistant-schedule.busy_skipped")

var errAgentGone = errors.New("scheduled target agent is gone")

// Dispatch runs a single occurrence of an Agent-targeted scheduled task (reuse_agent or new_agent).
// It sends directly to the Agent (or launches/resumes it) without creating any intermediate Assistant conversation,
// and records the run as sent; Finish follows once its turn is over.
func (d *Domain) Dispatch(
	ctx context.Context,
	task TargetTask,
	run RunRecord,
	due, now time.Time,
	loc *time.Location,
	manual bool,
) (proto.Session, error) {
	target := task.Target.ConfigOnly()
	if target == nil {
		return proto.Session{}, errors.New("missing agent target")
	}
	run.TargetMode = target.Mode
	am, ok := d.host.Device(ctx, target.MachineID)
	if !ok || (!am.Online && !am.Reachable) {
		return proto.Session{}, d.host.FailRun(ctx, task.ID, task.Label, task.Repeat, task.Space, run, i18n.Err("assistant-schedule.execution_offline"))
	}
	clientMsgID := prompts.ScheduleDeliveryID(run.ID)
	msgSource := buildMessageSource(task, run.ID)

	switch target.Mode {
	case assistantwire.TargetModeReuseAgent:
		return d.dispatchReuse(ctx, task, target, am, run, due, now, loc, manual, msgSource, clientMsgID)
	case assistantwire.TargetModeNewAgent:
		return d.dispatchNew(ctx, task, target, am, run, due, now, loc, manual, msgSource, clientMsgID)
	default:
		err := i18n.Err("assistant-schedule.bad_target_mode", i18n.Args{"mode": target.Mode})
		return proto.Session{}, d.host.FailRun(ctx, task.ID, task.Label, task.Repeat, task.Space, run, err)
	}
}

func (d *Domain) dispatchReuse(
	ctx context.Context,
	task TargetTask,
	target *assistantwire.AgentTarget,
	am MachineInfo,
	run RunRecord,
	due, now time.Time,
	loc *time.Location,
	manual bool,
	msgSource *proto.MessageSource,
	clientMsgID string,
) (proto.Session, error) {
	sess, queued, err := d.sendToExisting(ctx, task, target, am, target.SessionID, run, due, now, loc, manual, msgSource, clientMsgID, true)
	if err != nil {
		if errors.Is(err, ErrTaskBusy) {
			return proto.Session{}, err
		}
		if errors.Is(err, errAgentGone) {
			goneErr := i18n.Err("assistant-schedule.target_agent_gone", i18n.Args{"machine": cmp.Or(am.Name, am.ID)})
			return proto.Session{}, d.host.FailRun(ctx, task.ID, task.Label, task.Repeat, task.Space, run, goneErr)
		}
		return proto.Session{}, d.host.FailRun(ctx, task.ID, task.Label, task.Repeat, task.Space, run, err)
	}
	run.MachineID = am.ID
	run.SessionID = sess.SessionID
	run.Conversation = "resumed"
	run.Execution = &AgentExecutionInfo{
		MachineID: am.ID,
		Launcher:  sess.Launcher,
		Agent:     sess.Agent,
		Model:     sess.Model,
		Cwd:       sess.Cwd,
	}
	d.sent(task, run, queued)
	return sess, nil
}

func (d *Domain) dispatchNew(
	ctx context.Context,
	task TargetTask,
	target *assistantwire.AgentTarget,
	am MachineInfo,
	run RunRecord,
	due, now time.Time,
	loc *time.Location,
	manual bool,
	msgSource *proto.MessageSource,
	clientMsgID string,
) (proto.Session, error) {
	wantSpec := SpecFingerprint(target, task.PermissionMode)
	startsFresh := task.FreshEachRun && task.Repeat != "once"
	hasBound := task.RunSessionID != "" && (task.RunMachineID == "" || task.RunMachineID == am.ID)

	if hasBound {
		specChanged := task.RunAgentSpec != "" && task.RunAgentSpec != wantSpec
		if !specChanged {
			if startsFresh {
				// Respect if_busy:"skip" against the previous run's Agent so fresh runs do not pile up.
				if target.BusyPolicy() != assistantwire.AgentBusyQueue {
					prev, ok, err := d.host.FindSession(ctx, am.ID, task.RunSessionID)
					if err != nil { // it may be at work
						return proto.Session{}, d.host.FailRun(ctx, task.ID, task.Label, task.Repeat, task.Space, run, err)
					}
					if ok && sessionBusy(prev) {
						run.MachineID, run.SessionID = am.ID, prev.SessionID
						_ = d.host.SkipRun(run, ErrTaskBusy)
						if !manual && (prev.State == proto.StateNeedsYou || prev.PendingInteractions > 0) {
							d.host.NotifyWaitingSkip(ctx, task.ID, task.Label, task.Space, am.ID, am.Name, prev.SessionID)
						}
						return proto.Session{}, ErrTaskBusy
					}
				}
			} else {
				sess, queued, err := d.sendToExisting(ctx, task, target, am, task.RunSessionID, run, due, now, loc, manual, msgSource, clientMsgID, false)
				if err == nil {
					run.MachineID = am.ID
					run.SessionID = sess.SessionID
					run.Conversation = "resumed"
					run.Execution = &AgentExecutionInfo{
						MachineID:      am.ID,
						Launcher:       cmp.Or(sess.Launcher, target.Launcher),
						Agent:          sess.Agent,
						Model:          cmp.Or(sess.Model, target.Model),
						Effort:         target.Effort,
						Cwd:            cmp.Or(sess.Cwd, target.Cwd),
						PermissionMode: cmp.Or(task.PermissionMode, sess.PermissionMode),
						Fingerprint:    wantSpec,
					}
					d.sent(task, run, queued)
					return sess, nil
				}
				if errors.Is(err, ErrTaskBusy) {
					return proto.Session{}, err
				}
				if !errors.Is(err, errAgentGone) {
					return proto.Session{}, d.host.FailRun(ctx, task.ID, task.Label, task.Repeat, task.Space, run, err)
				}
				run.ConversationReason = "conversation_gone"
				d.logf("task %s: bound agent %s is gone; starting a new agent", task.ID, shortID(task.RunSessionID))
			}
		} else {
			run.ConversationReason = "execution_changed"
			d.logf("task %s: new_agent config changed; starting a new agent", task.ID)
		}
	}

	promptText := renderAgentPrompt(task, due, now, loc, manual, false)
	sess, usedLauncher, err := d.host.StartNewAgent(ctx, StartAgentRequest{
		TaskID:         task.ID,
		TaskLabel:      task.Label,
		MachineID:      am.ID,
		Cwd:            target.Cwd,
		Launcher:       target.Launcher,
		Model:          target.Model,
		Effort:         target.Effort,
		Tier:           target.Tier,
		PermissionMode: task.PermissionMode,
		Prompt:         promptText,
		MessageSource:  msgSource,
		ClientMsgID:    clientMsgID,
	})
	if err != nil {
		return proto.Session{}, d.host.FailRun(ctx, task.ID, task.Label, task.Repeat, task.Space, run, err)
	}
	sess.MachineID = cmp.Or(sess.MachineID, am.ID)
	ex := AgentExecutionInfo{
		MachineID:      sess.MachineID,
		Launcher:       cmp.Or(usedLauncher, sess.Launcher, target.Launcher),
		Agent:          sess.Agent,
		Model:          cmp.Or(sess.Model, target.Model),
		Effort:         target.Effort,
		Cwd:            cmp.Or(sess.Cwd, target.Cwd),
		PermissionMode: cmp.Or(task.PermissionMode, sess.PermissionMode),
		Fingerprint:    wantSpec,
	}
	run.MachineID = sess.MachineID
	run.SessionID = sess.SessionID
	run.Conversation = "new"
	run.Execution = &ex

	d.host.AdoptAgentSession(task.ID, sess.MachineID, sess.SessionID, ex.Launcher, wantSpec, ex)
	d.sent(task, run, false)
	return sess, nil
}

func (d *Domain) sendToExisting(
	ctx context.Context,
	task TargetTask,
	target *assistantwire.AgentTarget,
	am MachineInfo,
	sessionID string,
	run RunRecord,
	due, now time.Time,
	loc *time.Location,
	manual bool,
	msgSource *proto.MessageSource,
	clientMsgID string,
	isReuse bool,
) (proto.Session, bool, error) {
	sess, ok, err := d.host.FindSession(ctx, am.ID, sessionID)
	if err != nil {
		return proto.Session{}, false, err // not known to be gone: no other Agent takes its place
	}
	if !ok {
		return proto.Session{}, false, errAgentGone
	}
	if sess.Assistant {
		return proto.Session{}, false, i18n.Err("assistant-schedule.target_must_be_agent")
	}
	if sess.SourceKind != "" && (sess.Capabilities == nil || !sess.Capabilities.Send) && !IsStoppedAgent(sess) {
		return proto.Session{}, false, i18n.Err("assistant-schedule.target_agent_readonly")
	}
	// Skipping is for a task that comes again. A one-off that is due waits behind the Agent's turn: skipped, it was gone.
	if sessionBusy(sess) && target.BusyPolicy() != assistantwire.AgentBusyQueue && (manual || task.Repeat != "once") {
		run.MachineID, run.SessionID = am.ID, sess.SessionID
		_ = d.host.SkipRun(run, ErrTaskBusy)
		if !manual && (sess.State == proto.StateNeedsYou || sess.PendingInteractions > 0) {
			d.host.NotifyWaitingSkip(ctx, task.ID, task.Label, task.Space, am.ID, am.Name, sess.SessionID)
		}
		return proto.Session{}, false, ErrTaskBusy
	}

	promptText := renderAgentPrompt(task, due, now, loc, manual, true)
	active := ActiveRun{
		RunID:       run.ID,
		TaskID:      task.ID,
		TaskLabel:   task.Label,
		Space:       task.Space,
		MachineID:   am.ID,
		SessionID:   sess.SessionID,
		ClientMsgID: clientMsgID,
		PushAsked:   task.PushAsked,
		StartedAt:   d.clock.Now(),
	}
	d.tracker.begin(active)

	stopped := IsStoppedAgent(sess) || IsExitedTerminal(sess)
	if stopped {
		delegated, err := d.checkResumeAllowed(ctx, am, sess)
		if err != nil {
			d.tracker.cancel(run.ID)
			return proto.Session{}, false, err
		}
		if err := d.host.ResumeAgent(ctx, am.ID, sess, promptText, msgSource, clientMsgID, delegated); err != nil {
			d.tracker.cancel(run.ID)
			if !isReuse && isSessionGoneError(err) {
				return proto.Session{}, false, errAgentGone
			}
			return proto.Session{}, false, err
		}
		sess.MachineID = cmp.Or(sess.MachineID, am.ID)
		return sess, false, nil
	}

	params := map[string]any{
		"session_id":     sess.SessionID,
		"text":           promptText,
		"message_source": msgSource,
		"client_msg_id":  clientMsgID,
	}
	queued, err := d.host.SendToAgent(ctx, am.ID, params)
	if err != nil {
		d.tracker.cancel(run.ID)
		if !isReuse && isSessionGoneError(err) {
			return proto.Session{}, false, errAgentGone
		}
		return proto.Session{}, false, err
	}
	sess.MachineID = cmp.Or(sess.MachineID, am.ID)
	return sess, queued, nil
}

func (d *Domain) checkResumeAllowed(ctx context.Context, am MachineInfo, sess proto.Session) (delegated bool, err error) {
	cause := proto.StopUnknown
	nodeTakes := false
	if sess.Capabilities != nil {
		cause = sess.Capabilities.StopCause
		nodeTakes = sess.Capabilities.DelegatedResume
	}
	if sess.Archived {
		c, err := d.host.SessionStopCause(ctx, am.ID, sess.SessionID)
		if err != nil {
			return false, err
		}
		cause = c
	}
	if cause.AllowsSupervisorResume() {
		return false, nil
	}
	if cause.AllowsDelegatedResume() && nodeTakes {
		return true, nil
	}
	return false, i18n.Err("assistant-schedule.target_agent_stopped", i18n.Args{"machine": cmp.Or(am.Name, am.ID)})
}

// Track has the domain answer for a run's turn: its reports and its pushes. It keeps what is known of a run already
// tracked, and takes over one that a restarted manager found under way.
func (d *Domain) Track(task TargetTask, run RunRecord) {
	started := run.At // before its Agent's turn began, however long that took
	if started.IsZero() {
		started = d.clock.Now()
	}
	d.tracker.ensure(ActiveRun{
		RunID:       run.ID,
		TaskID:      task.ID,
		TaskLabel:   task.Label,
		Space:       task.Space,
		MachineID:   run.MachineID,
		SessionID:   run.SessionID,
		ClientMsgID: prompts.ScheduleDeliveryID(run.ID),
		PushAsked:   task.PushAsked,
		Reported:    run.Reported,
		StartedAt:   started,
	})
}

func (d *Domain) sent(task TargetTask, run RunRecord, queued bool) {
	d.Track(task, run)
	d.host.RunSent(run, queued)
}

// Finish ends a tracked run and pushes its Agent's result. ok is false when the run failed (told as every failed run
// is) or its turn was not seen to end.
func (d *Domain) Finish(ctx context.Context, runID string, ok bool) {
	run, tracked := d.tracker.complete(runID)
	// An Agent that reported already told the owner (report_to_supervisor): no second push.
	if !tracked || !ok || run.Reported {
		return
	}
	latest, hasLatest, _ := d.host.FindSession(ctx, run.MachineID, run.SessionID)
	items, hasItems := d.host.LastTurnItems(ctx, run.MachineID, run.SessionID)
	var reply string
	var found, toolOnly bool
	if hasItems {
		reply, found, toolOnly = ExtractTurnReply(items, run.ClientMsgID, run.RunID)
	}
	if !found && !toolOnly && reply == "" && hasLatest {
		reply = strings.TrimSpace(latest.LastText)
	}
	reply = textfmt.ReplyPreview(reply)
	if run.PushAsked && reply == "" {
		return
	}
	latest.SessionID = run.SessionID
	d.host.PushResult(ctx, d.result(ctx, run, latest, reply, false))
}

func (d *Domain) result(ctx context.Context, run ActiveRun, sess proto.Session, summary string, fromReport bool) ResultNotification {
	machine, _ := d.host.Device(ctx, run.MachineID)
	return ResultNotification{
		TaskID:      run.TaskID,
		TaskLabel:   run.TaskLabel,
		Space:       run.Space,
		MachineID:   run.MachineID,
		MachineName: cmp.Or(machine.Name, run.MachineID),
		SessionID:   run.SessionID,
		SessionName: agentDisplayName(sess),
		Summary:     summary,
		PushAsked:   run.PushAsked,
		FromReport:  fromReport,
		Lang:        d.host.Lang(ctx),
	}
}

func renderAgentPrompt(task TargetTask, due, now time.Time, loc *time.Location, manual, continued bool) string {
	r := prompts.AgentTaskRun{
		Label:     task.Label,
		Once:      task.Repeat == "once",
		Interval:  task.Repeat == "interval",
		Every:     task.EveryText,
		Due:       due.In(loc),
		Prompt:    task.Prompt,
		Continued: continued,
	}
	if late := now.Sub(due); !manual && !task.Calendar && late > 2*time.Minute {
		r.Late = formatLate(late)
	}
	return prompts.RenderAgentTaskRun(r)
}

func formatLate(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func buildMessageSource(task TargetTask, runID string) *proto.MessageSource {
	kind := proto.SourcePatrol
	if task.Repeat == "once" {
		kind = proto.SourceFollowup
	}
	push := ""
	if task.PushAsked {
		push = assistantwire.PushAsked
	}
	return &proto.MessageSource{
		Kind:          kind,
		Title:         task.Label,
		Push:          push,
		ScheduleRunID: runID,
	}
}

func sessionBusy(c proto.Session) bool {
	return c.Status == proto.StatusWorking || c.State == proto.StateWorking || c.State == proto.StateNeedsYou
}

func isSessionGoneError(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	if errors.As(err, &re) && (re.Code == assistantwire.CodeGone || re.Code == "not_found" || re.Code == "session_not_found") {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "is gone") || strings.Contains(msg, "no such session")
}
