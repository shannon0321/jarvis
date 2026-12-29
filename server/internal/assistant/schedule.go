package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedagent"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// What the assistant does on its own is one list of tasks, each with a schedule:
//   - once: a follow-up the assistant scheduled from a conversation (schedule_followup), or the user in the app;
//   - daily: at a time on some weekdays (the morning briefing on weekdays at 09:00…), set up in the app, or by a cron from schedule_followup;
//   - interval: every N minutes (a 30-minute patrol), from schedule_followup's `every` or the app;
//   - cron: on a 5-field cron expression in the user's time zone ("*/30 9-18 * * 1-5"), from either tool's `cron` or
//     the app (schedule_cron.go). It runs as a daily one does: a time missed by more than 30 minutes is skipped.
// A daily, interval or cron task may set Until. Once that time has passed, the scheduler turns the task off and records a
// skipped run instead of running it. A one-off ignores Until.
// A run goes into the conversation the task came from (SessionID), else into the task's own conversation
// (RunSessionID: the first run starts it, later ones continue it so each run sees the ones before), with the task's
// own launcher, permission mode and effort ("" = the assistant's defaults). A finished run pushes its answer like any agent turn
// (Machine.notifyFinished). The list and the history of runs live in the settings, so they outlive a hub
// restart: a run is recorded in the write that consumes its occurrence (no repeats) and is taken up again by the next
// manager (schedule/run.go), a once / interval task missed while the hub was down runs once when it is back (and is told
// how late it is), a daily one missed by more than 30 minutes is skipped and the skip shows in the history.
//
// Until 2026-10-31 routines and follow-ups were two lists; a follow-up vanished from the app the moment it started,
// so a patrol re-scheduling itself at the end of each run was nowhere to be seen (or stopped) while a run was stuck
// on an approval. loadSchedule moves the old lists over once, ids and times kept.

var (
	hhmm          = schedcron.HHMM
	parseCron     = schedcron.Parse
	parseWhen     = schedcron.ParseWhen
	everyText     = schedcron.EveryText
	until         = schedcron.Until
	humanDuration = schedcron.HumanDuration
)

// Run runs what the assistant does on its own until ctx ends: the scheduled tasks, closing finished tasks' agents, the
// knowledge base.
func (s *Service) Run(ctx context.Context) {
	defer s.mcpSources.Close()
	s.running.Store(&ctx)
	go s.agents.RunDelivery(ctx)
	go s.conditions.Run(ctx)
	go s.decisions.Run(ctx)
	go s.consumers.Run(ctx) // the Inbox's deliveries (assistant/inboxconsumers)
	go s.rows.Run(ctx)
	go s.peerA2A.Run(ctx)
	go s.rooms.Run(ctx)
	s.roomAgent.WaitsChanged() // a question or held words still waiting for the owner
	if s.lifecycle != nil {
		go s.lifecycle.Run(ctx)
	}
	go s.resourceLoop(ctx)
	go s.transcriptionReadyLoop(ctx)
	recoverCtx, cancel := context.WithTimeout(ctx, taskFailTimeout)
	if err := s.recoverTaskStarts(recoverCtx, s.tasks.recoverBefore); err != nil {
		s.logf("recover interrupted task starts: %v", err)
	}
	s.recoverSendsOut(recoverCtx) // sends of more for accepted tasks the manager before this one left out (tasks_sends_out.go)
	s.recoverApprovalJournals(recoverCtx)
	cancel()
	go s.delayedWaitsRecoveryLoop(ctx) // task receipt rechecks left by the previous manager
	go s.taskCloseLoop(ctx)            // the agents of finished tasks (tasks_close.go)
	go s.superviseLoop(ctx)            // the tasks the main conversation follows up (supervise_signals.go)
	go s.workLoop(ctx)                 // due wakes and retries, cards past their day, missed turns (agents_work_tick.go)
	go s.replyLoop(ctx)                // questions the user looked at and left unanswered (agents_reply.go)
	go s.remindLoop(ctx)               // the todos' reminders (todo_plan.go)
	go s.channelLoop(ctx)              // the channels' runs that lost their watcher (channels.go)
	go s.toolUseLoop(ctx)              // storing the tool calls' usage (tool_use.go)
	go s.memoryMergeLoop(ctx)          // telling the user what the node merged into the one memory (memory_merge.go)
	go s.viewActionLoop(ctx)           // durable card reply outbox
	go s.acceptLoop(ctx)               // "Please verify" cards that did not go out, and reminders each morning (acceptance.go)
	go s.admissionQueueLoop(ctx)       // plan tasks the admission gate parked: timed retries until they start or time out (task_queue.go)
	go s.instructionsLoop(ctx)         // the CLAUDE.md on the assistant's machine (start.go)
	go s.historyLoop(ctx)              // durable assistant history, on by default
	go s.undeliveredLoop(ctx)          // the owner's messages that could not go in (undelivered.go)
	s.sched.ScheduleLoop(ctx)
	s.todoViewsStop() // the To-dos view's timers (todo_view_push.go)
}

func (s *Service) dispatchScheduledTask(t schedule.Task, run schedule.ScheduleRun) (proto.Session, error) {
	due, now, manual, retried := run.Due, run.StartedAt, run.Manual, run.Retried
	policy := taskExecutionPolicyOf(s.hello(context.Background()))
	ctx := devicewire.WithTaskExecutionWait(devicewire.WithTaskExecutionEvidence(context.Background()))
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute+policy.wait)
	defer cancel()
	loc := s.location(ctx)
	t, model, err := s.taskRunSnapshot(ctx, t)
	run.Kind, run.Title = t.Kind(), t.Label()
	if err != nil {
		// schedule.Task/model admission precedes normal fact preparation; its failure still needs this run's fixed facts.
		if t.Facts || t.Report {
			t.FactsText = s.runFacts(ctx, t, time.Now())
		}
		return s.failTaskRun(ctx, t, run, err, false)
	}
	if t.CreatedBy == taskleader.FollowupCreator {
		return proto.Session{}, s.sched.SkipRun(run, errors.New("this supervisor follow-up was retired; use the to-do check timer"))
	}
	// A retry continues a run that was already admitted. A one-off follow-up must never be condition-skipped.
	if !manual && !retried && t.Repeat != schedule.RepeatOnce && t.RunIf != nil {
		message, skip := s.sched.CheckRoutine(ctx, t)
		if skip {
			run.Phase, run.Status, run.Error, run.ConditionSkipped = "", schedule.RunSkipped, message, true
			s.sched.RecordRun(run)
			return proto.Session{}, nil
		}
		run.RunIfError = message
	}
	if t.AgentTarget != nil {
		return s.runAgentTask(ctx, t, run, due, now, loc, manual)
	}
	legacyExecution := policy.legacyFallback && t.SessionID == "" && t.Space == "" &&
		t.ExecutionMachineID == "" && t.Cwd == "" && model.override == (ModelBinding{})
	fresh := t.StartsFresh()
	if fresh {
		// Override the destination only for this dispatch. Keeping the origin on the saved task
		// lets the user restore same-chat runs without losing where the follow-up came from.
		t.SessionID = ""

	}
	if !manual && t.Repeat != schedule.RepeatOnce { // a one-off is never held back: skipped it would be lost (schedule_ready.go)
		if err := s.gateRun(ctx, t); err != nil { // not set up yet: skipped, nothing pushed (schedule_ready.go)
			s.logf("task %s: the main conversation is not ready; skipped", t.ID)
			return proto.Session{}, s.sched.SkipRun(run, err)
		}
	}
	startRun := func() {
		taskRunCompatibilityEvidence(ctx, &run)
		s.startScheduledRun(run, t)
	}
	if t.Repeat != schedule.RepeatOnce {
		t = s.sched.OpenRunState(run.ID, t)
	}
	t.FactsText = s.runFacts(ctx, t, time.Now()) // the run's facts, worked out once (north_star.go)
	t.RunID = run.ID
	schedule.IsolateScheduledConversation(&t, s.mayBeMainNow(ctx))
	sourceFull := t.SessionID != "" && s.outgrown(ctx, t, t.MachineID, t.SessionID)
	if sourceFull {
		run.ConversationReason = "context_full" // this run and later ones use the task's own conversation
	}
	if t.SessionID != "" && !sourceFull {
		sourceCwd, sourceOK := s.taskSourceCwd(ctx, t)
		if m, ok := s.device(ctx, t.MachineID); ok && m.Online && sourceOK {
			// A follow-up the assistant scheduled for itself is a turn of that conversation: it keeps the
			// conversation's launcher like a message from the phone does. On the task's category launcher (Agents
			// then) it moved the main conversation onto another one (plain claude, not logged in there) for good (#1518).
			params, err := s.taskSourceParams(ctx, t, schedule.TaskPrompt(t, due, now, loc, manual, false), sourceCwd, s.lang(ctx))
			if err == nil {
				if err := s.validateTaskSelections(ctx, t.MachineID, t.SessionID, params, t.PromptSelections); err != nil {
					return s.failTaskRun(ctx, t, run, err, false)
				}
			}
			unsent := err != nil // model preparation has not sent the task's message
			if err == nil {
				err = s.call(ctx, m.ID, DeviceAssistantSend, params, nil)
				// Offline/no-device and capability-gate errors are pre-dispatch; gone is a resume-only preflight refusal.
				// A lost RPC answer or closed link says nothing about whether the turn already started.
				unsent = taskSourceDefinitelyUnsent(err, t.SessionID)
			}
			if err == nil {
				run.MachineID, run.SessionID = t.MachineID, t.SessionID
				run.Conversation = "source"
				run.Execution = s.sourceTaskExecution(ctx, t, params)
				s.scheduledWake(t.SessionID, time.Now()) // a new chain of messages between conversations (#10099)
				s.logf("task %s ran %s after its time", t.ID, schedule.Lateness(due, time.Now()))
				startRun()
				return proto.Session{MachineID: t.MachineID, SessionID: t.SessionID}, nil
			}
			if !unsent {
				return s.failSourceTaskRun(ctx, t, run, err)
			}
			s.logf("task %s into %s refused before delivery: %v; using its own conversation", t.ID, t.SessionID, err)
		}
		run.ConversationReason = "source_unavailable"
	}
	ex, err := s.taskExecution(ctx, t, true, model.effective)
	run.Execution = &ex
	if err != nil {
		return s.failTaskRun(ctx, t, run, err, false)
	}
	s.logf("task %s resolved execution: retried=%t launcher=%q model=%q effort=%q task_model=%t task_effort=%t", t.ID, retried,
		ex.Launcher, ex.Model, ex.Effort, model.override.Model != "", model.override.Effort != "")
	here, launcher := ex.MachineID, ex.Launcher
	ex.LegacyCompatible = legacyExecution && !proto.IsExternalLauncher(launcher)
	t.PermissionMode = ex.PermissionMode
	run.Conversation = "new"
	// With default directories, prepare once per run so the canonical node directory is part of compatibility.
	if t.Cwd == "" {
		ex.Cwd, err = s.prepareSpace(ctx, here, t.Space)
		if err != nil {
			return s.failTaskRun(ctx, t, run, err, false)
		}
	}
	run.Execution = &ex
	if t.RunSessionID != "" {
		m, ok := s.device(ctx, t.RunMachineID)
		switch {
		case s.taskConversationChanged(t, ex, model.override, &run):
		case t.RunLauncher != launcher:
			run.ConversationReason = "execution_changed"
			s.logf("task %s: launcher %s → %s, its conversation %s can't go on; starting a new one", t.ID, t.RunLauncher, launcher, short(t.RunSessionID))
		case t.Repeat != schedule.RepeatOnce && s.mayBeMain(ctx, t.RunSessionID):
			s.logf("task %s: its conversation %s is (or may be) the main one; starting a new one", t.ID, short(t.RunSessionID))
		case t.RunMachineID != here || !ok:
			run.ConversationReason = "execution_changed"
			s.logf("task %s: the assistant moved off %s, its conversation %s stays there; starting a new one", t.ID, t.RunMachineID, short(t.RunSessionID))
		case t.Repeat != schedule.RepeatOnce && s.sessionBusy(ctx, m.ID, t.RunSessionID):
			s.logf("task %s: its conversation %s is still on the last run; skipped", t.ID, short(t.RunSessionID))
			run.MachineID, run.SessionID = t.RunMachineID, t.RunSessionID
			err := s.sched.SkipRun(run, schedule.ErrTaskBusy)
			if !manual { // Run now is answered busy_wait in the app
				s.tellWaitingSkip(ctx, t, m)
			}
			return proto.Session{}, err
		case fresh:
			// Keep the prior session for busy detection, then start a new one below.
		case s.outgrown(ctx, t, m.ID, t.RunSessionID):
			run.ConversationReason = "context_full"
		default:
			resumed := ex
			// Older snapshots without provenance may have started with explicit choices.
			resumed.LegacyCompatible = ex.LegacyCompatible && (t.RunExecution == nil || t.RunExecution.LegacyCompatible) &&
				s.taskOwnOrigin(ctx, t) && !s.mayBeMain(ctx, t.RunSessionID)
			params := taskResumeParams(t, schedule.TaskPrompt(t, due, now, loc, manual, true), resumed)
			err := s.finishModel(ctx, "task."+t.ID, params, ModelBinding{Provider: launcherProvider(ex.Launcher), Model: ex.Model, Effort: ex.Effort})
			preparationFailed := err != nil // no task text has been sent while building the model parameters
			if err == nil {
				err = s.resumeOwn(ctx, m.ID, t.RunSessionID, params, t.PromptSelections)
			}
			if err == nil {
				run.MachineID, run.SessionID = t.RunMachineID, t.RunSessionID
				run.Conversation = "resumed"
				run.Execution = &resumed
				s.scheduledWake(t.RunSessionID, time.Now()) // a new chain of messages between conversations (#10099)
				s.logf("task %s ran %s after its time (its conversation %s)", t.ID, schedule.Lateness(due, time.Now()), short(t.RunSessionID))
				startRun()
				return proto.Session{MachineID: t.RunMachineID, SessionID: t.RunSessionID}, nil
			}
			if !taskConversationUnavailable(err, t.RunSessionID) {
				return s.failTaskRun(ctx, t, run, err, !preparationFailed && scheduledUnknown(err))
			}
			run.ConversationReason = "conversation_gone"
			s.logf("task %s into its conversation %s: %v; starting a new one", t.ID, short(t.RunSessionID), err)
		}
	}
	sp := taskStartParams(t, schedule.TaskPrompt(t, due, now, loc, manual, false), ex)
	sp.TaskModel.Speed = model.effective.Speed
	sess, err := s.startConversation(ctx, sp)
	if err != nil {
		s.logf("task %s: %v", t.ID, err)
		return s.failTaskRun(ctx, t, run, err, scheduledUnknown(err))
	}
	run.MachineID, run.SessionID = sess.MachineID, sess.SessionID
	s.logf("task %s ran %s after its time (new conversation %s, kept for the next runs)", t.ID, schedule.Lateness(due, time.Now()), short(sess.SessionID))
	s.adoptConversation(t.ID, sess.MachineID, sess.SessionID, sess.Launcher, ex)
	s.titleFixed(sess.MachineID, sess.SessionID, time.Now(), titleTask, t.Label()) // "MMDD | scheduled | task name", the same for every run in it
	startRun()
	return sess, nil
}

// resumeOwn sends a run into the task's own conversation sid on machine (params: its assistant.send). A conversation
// whose last turn ended "Not logged in" may have been made in a profile with no login, as every conversation the hub
// started was until #6015; a conversation cannot move to another profile, so every later run there failed the same way.
// It is resumed only in the profile the hub's conversations start in (signedInProfile): the node refuses it before
// starting anything when it is in another one, and the run starts a new conversation, signed in (startConversation),
// which the task keeps (#6186). One already in that profile is resumed as before, and so is any on a node too old to
// be told a profile, whose conversations are all in that one. Only Claude Code has profiles: the node refuses a
// config_dir for Codex or a runtime's conversation every time, so theirs are resumed as before, also one the node lists
// with no agent: it says so before starting anything, and the run goes on in it without the profile (#6884).
func (s *Service) resumeOwn(ctx context.Context, machine, sid string, params map[string]any, promptSelections bool) error {
	if c, ok := s.session(ctx, machine, sid); ok && signedOut(c) && (c.Agent == "" || c.Agent == "claude") {
		params["config_dir"] = signedInProfile
	}
	if err := s.validateTaskSelections(ctx, machine, sid, params, promptSelections); err != nil {
		return err
	}
	err := s.call(ctx, machine, DeviceAssistantSend, params, nil)
	if _, asked := params["config_dir"]; asked && (nodeOutdated(err) || profileRefused(err)) {
		delete(params, "config_dir")
		err = s.call(ctx, machine, DeviceAssistantSend, params, nil)
	}
	return err
}

// oneOffFailed tells the user that a one-off's scheduled run failed. It is off as soon as it is due and has no next time,
// so recorded as failed and nothing else, the follow-up the user counted on was gone without a word (#5030). A repeating
// task runs again at its next time and has its streak notice (#4658).
func (s *Service) oneOffFailed(ctx context.Context, t schedule.Task, run schedule.ScheduleRun) {
	if t.Repeat != schedule.RepeatOnce {
		return
	}
	l := s.lang(ctx)
	name := t.LabelIn(l)
	body := clip(oneLine(run.Error), 300)
	// the lock screen does not name a task whose push says something sensitive (usage.go, scene 4)
	if s.exitPolicy(ctx, name+"\n"+body, run.SessionID, t.Space).Redact {
		name, _ = s.redactedNotice(ctx, l, t.Space)
	}
	s.push(ctx, Notification{Title: i18n.T(l, "assistant-schedule.run_failed", i18n.Args{"name": name}), Body: body, Attention: assistantwire.AttentionFYI})
}

// sessionBusy: the conversation is on a turn or waiting for the user (an approval, a question).
func (s *Service) sessionBusy(ctx context.Context, machine, id string) bool {
	c, ok := s.session(ctx, machine, id)
	return ok && (c.Status == proto.StatusWorking || c.State == proto.StateWorking || c.State == proto.StateNeedsYou)
}

// tellWaitingSkip pushes that t's run was skipped because its last run waits on the user (an approval, a question):
// only they can let it go on, and the morning brief not coming said nothing of why (#4499). Once per wait (waitKey). A last run
// that is only still working is not told (it ends by itself) and clears the mark, as does one no longer waiting. A
// muted conversation is not pushed.
func (s *Service) tellWaitingSkip(ctx context.Context, t schedule.Task, m Device) {
	key := ""
	if c, ok := s.session(ctx, m.ID, t.RunSessionID); ok && (c.State == proto.StateNeedsYou || c.PendingInteractions > 0) {
		key = s.waitKey(m.ID, t.RunSessionID, c)
	}
	told := s.sched.MarkWait(t.ID, key)
	if key == "" {
		return
	}
	if told || s.muted(m.ID, t.RunSessionID) {
		return
	}
	l := s.lang(ctx)
	name := t.LabelIn(l)
	// the lock screen does not name a task whose name says something sensitive (usage.go, scene 4)
	if s.exitPolicy(ctx, name, t.RunSessionID, t.Space).Redact {
		name, _ = s.redactedNotice(ctx, l, t.Space)
	}
	s.push(ctx, Notification{Subtitle: m.Name, DeviceID: m.ID, SessionID: t.RunSessionID,
		Title: i18n.T(l, "assistant-schedule.waiting_skipped", i18n.Args{"name": name}), Body: i18n.T(l, "assistant-schedule.waiting_skipped_body"), Attention: assistantwire.AttentionFYI})
}

// waitKey names the wait session is in: the cards it waits on (their ids), else when it entered the state it is in.
// A card answered and a new one raised is another wait.
func (s *Service) waitKey(machine, session string, c proto.Session) string {
	s.fleet.mu.Lock()
	var ids []string
	for id, p := range s.fleet.interactions {
		if p.ix.SessionID == session {
			ids = append(ids, id)
		}
	}
	mk, marked := s.fleet.stateSince[[2]string{machine, session}]
	s.fleet.mu.Unlock()
	if len(ids) > 0 {
		slices.Sort(ids)
		return session + "|" + strings.Join(ids, ",")
	}
	at := c.StateSince
	if marked && !mk.at.IsZero() {
		at = mk.at
	}
	return session + "|" + c.State + "@" + at.UTC().Format(time.RFC3339Nano)
}

// startScheduledRun records a sent run and follows its turn. The node accepts `assistant.send` before the model answers,
// so a run whose turn ends in an API error (quota, no such model, upstream 503) is only known to have failed later: the
// watcher settles and reports it.
func (s *Service) startScheduledRun(run schedule.ScheduleRun, t schedule.Task) {
	s.sched.MarkWait(t.ID, "")
	if t.Facts || t.Report {
		s.briefSent(t.ID, run.SessionID, run.Retried)
	}
	if !t.PushesOnlyAsked() {
		s.noteReportTurn(run.SessionID) // its answer is pushed however quick it was (#3438)
	}
	run.Phase = schedule.PhaseRunning
	s.sched.RecordRun(run)
	go s.sched.WatchRun(run, t, false)
}

// silentRun: the run's turn is known to have ended with no output, so failing it (and running the task again) is
// safe. A wrong verdict runs the whole task twice (mail, messages sent again), so all of these must hold:
//   - silentTurn: no reply, no tool call, not stopped by the user;
//   - the turn is the run's: its prompt is the task's (the user may have sent the conversation another message
//     since, and the node's last turn is then that one);
//   - it is known to have ended: the watcher saw it working before it went idle (ran), or the turn has its end
//     marker (turn_duration). A changed last item alone may be the prompt landing while the session's state still
//     lags, and an assistant item may be thinking while the model goes on (#3777 review).
//
// All of it is judged on the latest turn alone, from the prompt that started it: the node's one-turn page starts at
// the last prompt it counts as a user's, and a run's prompt is an injected one it does not count, so in a chat the task
// reuses the page also holds the previous run, whose reply would hide this run's silence (#8901).
func silentRun(items []proto.Item, t schedule.Task, ran bool) bool {
	_, items = splitLastTurn(items)
	if !silentTurn(items) {
		return false
	}
	prefix, body := t.PromptParts()
	if t.RunID != "" && prefix != "" && strings.TrimSpace(body) == "" {
		// splitLastTurn starts at the latest unqueued prompt when one is present.
		item := items[0]
		source := prompts.ItemSource(item)
		if item.Role != "user" || item.Kind != proto.KindText || item.Queued || item.ClientMsgID != "" || item.From != "" ||
			source == nil || source.ScheduleRunID != t.RunID || (source.Kind != proto.SourcePatrol && source.Kind != proto.SourceFollowup) {
			return false
		}
	} else {
		if ask, _ := turnExchange(items); !runAsk(ask, body) {
			return false
		}
	}
	if ran {
		return true
	}
	for _, it := range items {
		if it.TurnDuration != nil || it.Kind == proto.KindTurnDuration {
			return true
		}
	}
	return false // an assistant item proves nothing: thinking is one, and the model may still be on its turn
}

// runAsk: ask is the message a run of a task with prompt sent (taskPrompt: the header, a blank line, the prompt), not
// a message of the user's that only mentions it ("where's the briefing?" for the task "briefing").
func runAsk(ask, prompt string) bool {
	ask, prompt = strings.TrimSpace(ask), strings.TrimSpace(prompt)
	if prompt == "" {
		return false
	}
	if ask == prompt {
		return true
	}
	// The prompt as a paragraph of its own after the header: followed by the end or a line break (the KB hint).
	_, rest, ok := strings.Cut(ask, "\n\n"+prompt)
	return ok && (rest == "" || strings.HasPrefix(rest, "\n"))
}

// lastItemID is the newest item's id ("" when there is none); ok is false when the node could not be asked.
func (s *Service) lastItemID(ctx context.Context, machine, sid string) (string, bool) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(cctx, machine, DeviceSessionItems, map[string]any{"session_id": sid, "limit": 1, "lazy_images": true}, &res); err != nil {
		return "", false
	}
	if len(res.Items) == 0 {
		return "", true
	}
	return res.Items[len(res.Items)-1].ID, true
}

// stillEnded: the turn read as items is still where the conversation stands, idle with the same last item. Asked
// right before a run is failed as silent: a turn that went on meanwhile (the model was slow to its first token) is
// not failed, its task not run again over it.
func (s *Service) stillEnded(ctx context.Context, machine, sid string, items []proto.Item) bool {
	if len(items) == 0 {
		return false
	}
	c, ok := s.session(ctx, machine, sid)
	if !ok || c.Status == proto.StatusWorking || c.State == proto.StateWorking || c.Starting {
		return false
	}
	id, ok := s.lastItemID(ctx, machine, sid)
	return ok && id == items[len(items)-1].ID
}

// lastTurnAPIError is the text of the turn's last answer when it is a model API error; "" otherwise.
func (s *Service) lastTurnAPIError(ctx context.Context, machine, sid string) string {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(cctx, machine, DeviceSessionItems, map[string]any{"session_id": sid, "limit": 8, "lazy_images": true}, &res); err != nil {
		return ""
	}
	for i := len(res.Items) - 1; i >= 0; i-- {
		it := res.Items[i]
		if it.Role != "assistant" && it.Kind != "" && it.Kind != "text" {
			continue
		}
		text := strings.TrimSpace(it.Text)
		if text == "" {
			continue
		}
		if apiErrorText(text) || cutOff(text) { // cutOff: also the limit's and the lost sign-in's own lines
			return text
		}
		return ""
	}
	return ""
}

func cutOff(answer string) bool { return turnmodel.LegacyTurnCutOff(answer) }

func apiErrorText(text string) bool { return turnmodel.LegacyAPIErrorText(text) }

// adoptConversation makes a new conversation task id's own, and keeps it listed on
// its machine however quiet it gets (keepListed), so the app can open it and the next run can see it is busy.
func (s *Service) adoptConversation(id, machine, session, launcher string, execution ...schedule.TaskExecution) {
	var observed *schedule.TaskExecution
	if len(execution) > 0 {
		observed = &execution[0]
	}
	s.sched.AdoptConversation(id, machine, session, launcher, nil, observed)
}

// keepListed tells the hub the conversations their machines are to list however long they are quiet have changed
// (the snapshot's profile: keptSessions); it configures the nodes.
func (s *Service) keepListed(ctx context.Context) { s.publish(ctx) }

func (s *Service) validateScheduleTodo(ctx context.Context, self string, id *string) error {
	if id == nil || strings.TrimSpace(*id) == "" {
		return nil
	}
	if self == "" {
		return errors.New("a supervising conversation is required for todo_id")
	}
	*id = strings.TrimSpace(*id)
	if err := s.ensureTodosLoaded(ctx); err != nil {
		return err
	}
	t, ok := s.todoNow(*id)
	t = s.withBrief(t)
	if !ok || t.DoneAt != nil || t.Supervision == nil {
		return errors.New("todo_id must name an open, supervised to-do")
	}
	if t.Origin != self && t.Supervision.Supervisor != self && !s.isMain(ctx, self) &&
		!s.mayReviewForLeader(ctx, self, t) {
		return errors.New("this conversation does not supervise todo_id")
	}
	return nil
}

type scheduleHost struct{ s *Service }
type scheduleClock struct{}
type scheduleTimer struct{ *time.Timer }

const turnPollInterval = 2 * time.Second

func (scheduleClock) Now() time.Time                          { return time.Now() }
func (scheduleClock) After(d time.Duration) <-chan time.Time  { return time.After(d) }
func (scheduleClock) NewTimer(d time.Duration) schedule.Timer { return scheduleTimer{time.NewTimer(d)} }
func (t scheduleTimer) Done() <-chan time.Time                { return t.C }

func (s *Service) scheduleDependencies() schedule.Dependencies {
	host := scheduleHost{s}
	return schedule.Dependencies{
		Store:                  func() schedule.Store { return s.store() },
		Clock:                  scheduleClock{},
		Dispatch:               host,
		Conversations:          host,
		Configuration:          host,
		Notifications:          host,
		Location:               s.location,
		Language:               s.lang,
		RequestLanguage:        s.requestLang,
		RequestContextLanguage: s.requestCtxLang,
		FullRole:               fullRole,
		Logf:                   s.logf,
		ModelConflict:          errModelConflict,
		NewID:                  randomHex,
	}
}

func (h scheduleHost) DispatchTask(task schedule.Task, run schedule.ScheduleRun) (proto.Session, error) {
	return h.s.dispatchScheduledTask(task, run)
}
func (h scheduleHost) RunInterrupted(t schedule.Task, run schedule.ScheduleRun) {
	_, _ = h.s.failTaskRun(context.Background(), t, run, schedule.ErrInterrupted, true)
}
func (h scheduleHost) RunResumed(t schedule.Task, run schedule.ScheduleRun) {
	if run.TargetMode != "" {
		h.s.schedAgent.Track(agentTargetTask(t), toAgentRunRecord(run))
	} else {
		h.s.noteReportTurnAt(run.SessionID, run.At)
	}
}
func (h scheduleHost) Standby(ctx context.Context) bool { return h.s.hello(ctx).Assistant.Standby }
func (h scheduleHost) OwnerPresence(now time.Time) map[string]time.Time {
	return h.s.ownersPresent(now)
}
func (h scheduleHost) RunHold(present map[string]time.Time, t schedule.Task, due, now time.Time) time.Duration {
	return h.s.runHold(present, t, due, now)
}
func (h scheduleHost) RoutineCheck(ctx context.Context, machine string, params proto.RoutineCheckParams) (proto.RoutineCheckResult, error) {
	result := proto.RoutineCheckResult{ExitCode: -1}
	call := h.s.call
	if h.s.devs != nil {
		call = h.s.nodeCall
	}
	err := call(ctx, machine, proto.MethodRoutineCheck, params, &result)
	return result, err
}
func (h scheduleHost) PushStreak(t schedule.Task, n int, run schedule.ScheduleRun) bool {
	return h.s.pushStreak(t, n, run)
}
func (h scheduleHost) Main(ctx context.Context) (string, bool) { return h.s.knownMain(ctx) }
func (h scheduleHost) HomeMachine(ctx context.Context) string  { return h.s.settings(ctx).MachineID }
func (h scheduleHost) SelfSpace(ctx context.Context, session string) (string, bool) {
	return h.s.selfSpace(ctx, session)
}
func (h scheduleHost) SpaceAllowed(ctx context.Context, space string) bool {
	return h.s.taskSpaceAllowed(ctx, space)
}
func (h scheduleHost) Session(ctx context.Context, machine, session string) (proto.Session, bool) {
	return h.s.session(ctx, machine, session)
}
func (h scheduleHost) SessionDeleted(ctx context.Context, machine, session string) bool {
	return h.s.sessionDeleted(ctx, machine, session)
}
func (h scheduleHost) ConversationAvailable(ctx context.Context, machine, session string) error {
	return h.s.conversationAvailable(ctx, machine, session)
}
func (h scheduleHost) Page(ctx context.Context, machine, session string, turns int) ([]proto.Item, bool) {
	var res struct {
		Items []proto.Item `json:"items"`
	}
	err := h.s.call(ctx, machine, DeviceSessionItems, map[string]any{"session_id": session, "turns": turns, "lazy_images": true}, &res)
	return res.Items, err == nil
}
func (h scheduleHost) LastItemID(ctx context.Context, machine, session string) (string, bool) {
	return h.s.lastItemID(ctx, machine, session)
}
func (h scheduleHost) LastTurnError(ctx context.Context, machine, session string) string {
	return h.s.lastTurnAPIError(ctx, machine, session)
}
func (h scheduleHost) TurnPoll() time.Duration {
	if h.s.turnPoll > 0 {
		return h.s.turnPoll
	}
	return turnPollInterval
}
func (h scheduleHost) DescribeAgentTarget(ctx context.Context, task schedule.Task) string {
	return h.s.describeAgentTarget(ctx, task)
}
func (h scheduleHost) ResolveAgentTarget(ctx context.Context, raw json.RawMessage, fresh bool) (*assistantwire.AgentTarget, bool, error) {
	return h.s.resolveAgentTarget(ctx, raw, fresh)
}
func (h scheduleHost) ValidateSavedAgentTarget(target *assistantwire.AgentTarget, fresh bool) (*assistantwire.AgentTarget, error) {
	return schedagent.ValidateTarget(target, fresh, nil, nil)
}
func (h scheduleHost) SameAgentTarget(a, b *assistantwire.AgentTarget) bool {
	return schedagent.SameConfig(a, b)
}
func (h scheduleHost) CheckSourceRestore(ctx context.Context, old, next schedule.Task) error {
	return h.s.checkTaskSourceRestore(ctx, old, next)
}
func (h scheduleHost) ValidateScheduleTodo(ctx context.Context, src string, id *string) error {
	return h.s.validateScheduleTodo(ctx, src, id)
}
func (h scheduleHost) ValidateTaskModel(ctx context.Context, id string, launcher, model, effort *string) error {
	return h.s.validateTaskModel(ctx, id, launcher, model, effort)
}
func (h scheduleHost) SetTaskModel(ctx context.Context, id string, launcher, model, effort *string) error {
	return h.s.setTaskModel(ctx, id, launcher, model, effort)
}
func (h scheduleHost) ForgetTaskModel(ctx context.Context, id string) { h.s.forgetTaskModel(ctx, id) }
func (h scheduleHost) LockModels()                                    { h.s.models.mu.Lock() }
func (h scheduleHost) UnlockModels()                                  { h.s.models.mu.Unlock() }
func (h scheduleHost) ModelRevision(ctx context.Context, task string) (int64, error) {
	record, err := h.s.modelRecord(ctx, "task."+task)
	return record.Revision, err
}
func (h scheduleHost) PrepareEdit(ctx context.Context, old schedule.Task, task *schedule.Task, raw map[string]json.RawMessage, create bool) (schedule.ModelEdit, error) {
	edit, err := h.s.prepareTaskExecutionEdit(ctx, old, task, raw)
	if err != nil {
		return schedule.ModelEdit{}, err
	}
	if create || task.PromptSelections && (edit.record != nil || schedule.TaskInputEditNeedsValidation(old, *task)) {
		if err := h.s.validateTaskInput(ctx, *task, edit.record); err != nil {
			return schedule.ModelEdit{}, schedule.InputValidationError{Err: err}
		}
	}
	prepared := schedule.ModelEdit{Revision: edit.revision}
	if edit.record != nil {
		prepared.Key = modelRecordKey("task." + task.ID)
		prepared.Document, err = json.Marshal(edit.record)
	}
	return prepared, err
}
func (h scheduleHost) EnrichExecutionView(ctx context.Context, task *schedule.Task) {
	if task.AgentTarget != nil {
		h.s.enrichAgentTargetView(ctx, task)
		if task.AgentTarget != nil && task.AgentTarget.MachineID != "" {
			task.MachineID = task.AgentTarget.MachineID
		}
		task.Launcher, task.Model, task.Effort = "", "", ""
		return
	}
	if task.MachineID == "" {
		task.MachineID = h.s.settings(ctx).MachineID
	}
	task.Launcher, task.Model, task.Effort = "", "", ""
	if record, err := h.s.modelRecord(ctx, "task."+task.ID); err == nil {
		task.Launcher = strings.TrimPrefix(record.Binding.Provider, "launcher.")
		task.Model, task.Effort, task.ModelRevision = record.Binding.Model, record.Binding.Effort, record.Revision
	} else {
		task.ExecutionError = err.Error()
	}
	if execution, err := h.s.taskExecution(ctx, *task, false); err == nil {
		task.Execution = &execution
	} else {
		task.ExecutionError = err.Error()
	}
}
func (h scheduleHost) ScheduleChanged(ctx context.Context) {
	h.s.publish(ctx)
	h.s.event(ctx, map[string]any{"type": "assistant_schedule"})
}
func (h scheduleHost) KeepScheduledSessions(ctx context.Context) { h.s.keepListed(ctx) }

func (s *Service) scheduleRoutes() {
	s.taskInputRoutes()
	s.sched.RegisterRoutes(s.handle)
}

func (s *Service) taskViews(ctx context.Context) []TaskView { return s.sched.TaskViews(ctx) }
func (s *Service) scheduledTask(ctx context.Context, id string) (schedule.Task, bool) {
	return s.sched.ScheduledTask(ctx, id)
}
func (s *Service) describeSchedule(ctx context.Context, space string) string {
	return s.sched.DescribeSchedule(ctx, space)
}
func (s *Service) toolScheduleStateSet(ctx context.Context, machine, session string, args json.RawMessage) (string, error) {
	return s.sched.ToolScheduleStateSet(ctx, machine, session, args)
}

func (h scheduleHost) SilentScheduledTurn(ctx context.Context, machine, sid string, t schedule.Task, ran bool) bool {
	items, read := h.s.lastTurnItems(ctx, machine, sid)
	return read && silentRun(items, t, ran) && h.s.stillEnded(ctx, machine, sid, items)
}

func (h scheduleHost) CoverFinishedPush(session string) {
	h.s.coverFinishedPush(session)
}

// RunEnded reports how a watched run ended: an Agent's result goes to the owner, a failure of either kind is pushed
// unless the streak notice already told it.
func (h scheduleHost) RunEnded(ctx context.Context, t schedule.Task, run schedule.ScheduleRun, seen, streakTold bool) {
	s := h.s
	if run.TargetMode != "" {
		s.schedAgent.Finish(ctx, run.ID, seen && run.Status == schedule.RunOK)
	}
	if run.Status != schedule.RunFailed {
		if seen && run.TargetMode == "" && t.Inbox == schedule.InboxEvery {
			s.inboxPostRun(ctx, t, run)
		}
		return
	}
	if (t.Facts || t.Report) && s.briefFallback(ctx, run, t) {
		return
	}
	if streakTold {
		return
	}
	l := s.lang(ctx)
	name := t.LabelIn(l)
	if s.exitPolicy(ctx, name+"\n"+run.Error, run.SessionID, t.Space).Redact {
		name, _ = s.redactedNotice(ctx, l, t.Space)
	}
	s.push(ctx, Notification{Subtitle: s.machineName(run.MachineID), DeviceID: run.MachineID, SessionID: run.SessionID,
		Title: i18n.T(l, "assistant-schedule.run_failed", i18n.Args{"name": name}), Body: run.Error, Attention: assistantwire.AttentionFYI})
}
