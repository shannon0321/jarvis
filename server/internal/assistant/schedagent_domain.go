package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/assistant/fleettext"
	"github.com/shannon0321/jarvis/server/internal/assistant/knowledge"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedagent"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) newSchedAgentDomain() *schedagent.Domain {
	return schedagent.New(schedagent.Dependencies{Host: schedAgentHost{s}, Logf: s.logf})
}

type schedAgentHost struct{ s *Service }

func (h schedAgentHost) Device(ctx context.Context, machineID string) (schedagent.MachineInfo, bool) {
	d, ok := h.s.device(ctx, machineID)
	if !ok {
		return schedagent.MachineInfo{}, false
	}
	return schedagent.MachineInfo{ID: d.ID, Name: d.Name, Home: d.Home, Online: d.Online, Reachable: d.Reachable}, true
}

func (h schedAgentHost) FindSession(ctx context.Context, machineID, sessionID string) (proto.Session, bool, error) {
	return h.s.sessionNow(ctx, machineID, sessionID)
}

func (h schedAgentHost) SessionStopCause(ctx context.Context, machineID, sessionID string) (proto.StopCause, error) {
	var info struct {
		StopCause proto.StopCause `json:"stop_cause"`
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := h.s.call(cctx, machineID, "session.info", map[string]any{"session_id": sessionID}, &info)
	return info.StopCause, err
}

func (h schedAgentHost) SendToAgent(ctx context.Context, machineID string, params map[string]any) (bool, error) {
	sid, _ := params["session_id"].(string)
	send := maps.Clone(params)
	sctx := ctx
	if c, ok := h.s.session(ctx, machineID, sid); ok && contextFull(c) && agentguard.Compactable(c) {
		send["compact_if_full"] = true
		var cancel context.CancelFunc
		sctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), compactSendWait)
		defer cancel()
	}
	var sent agentSendReply
	err := h.s.call(sctx, machineID, DeviceSessionSend, send, &sent)
	return sent.Queued, err
}

func (h schedAgentHost) ResumeAgent(ctx context.Context, machineID string, c proto.Session, text string, msgSource *proto.MessageSource, clientMsgID string, delegated bool) error {
	wait, full := 5*time.Minute, contextFull(c) && agentguard.Compactable(c)
	if full {
		wait += compactSendWait
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	p := resumeParams(c, text, delegated)
	if msgSource != nil {
		p["message_source"] = msgSource
	}
	if full {
		delete(p, "prompt")
	} else if clientMsgID != "" {
		p["client_msg_id"] = clientMsgID
	}
	var res struct{ Session proto.Session }
	if err := h.s.call(sctx, machineID, DeviceSessionStart, p, &res); err != nil || !full {
		return err
	}
	return h.s.call(sctx, machineID, DeviceSessionSend, map[string]any{
		"session_id": c.SessionID, "text": text, "compact_if_full": true, "message_source": msgSource, "client_msg_id": clientMsgID,
	}, nil)
}

func (h schedAgentHost) StartNewAgent(ctx context.Context, req schedagent.StartAgentRequest) (proto.Session, string, error) {
	am, ok := h.s.device(ctx, req.MachineID)
	if !ok || (!am.Online && !am.Reachable) {
		return proto.Session{}, "", i18n.Err("assistant-schedule.execution_offline")
	}
	cwd := proto.ExpandHome(req.Cwd, am.Home)
	if assistantWorkspace(am, cwd) {
		return proto.Session{}, "", i18n.Err("rpc-errors.agent_assistant_workspace")
	}
	title := clip(oneLine(req.TaskLabel), 40)
	tab := fleettext.TabSlug(title)
	p := map[string]any{
		"cwd": cwd, "launcher": req.Launcher, "model": req.Model, "effort": req.Effort, "tier": strings.TrimSpace(req.Tier),
		"permission_mode": req.PermissionMode, "tab_name": tab, "title": title, "prompt": req.Prompt,
	}
	if req.MessageSource != nil {
		p["message_source"] = req.MessageSource
	}
	if req.ClientMsgID != "" {
		p["client_msg_id"] = req.ClientMsgID
	}
	own, err := h.s.resolveStart(ctx, p)
	if err != nil {
		return proto.Session{}, "", err
	}
	_, fit, err := h.s.fitNewLauncher(ctx, am, own, p)
	if err != nil {
		return proto.Session{}, "", err
	}
	if err := checkHostLauncher(p, fit); err != nil {
		return proto.Session{}, "", err
	}
	if mode, _ := p["permission_mode"].(string); mode != "" && own.permission == "" && !fit.supportsPermissionMode(mode) {
		delete(p, "permission_mode")
	}
	if err := h.s.wireStartSpeed(ctx, am.ID, p); err != nil {
		return proto.Session{}, "", err
	}
	h.s.selectNativeHost(ctx, am, fit, p)
	setPlanThen(p, false)
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentStartTimeout)
	defer cancel()
	prompt, told := h.s.rulesFirst(sctx, am.ID, req.Prompt, knowledge.Place{Origin: h.s.folderOrigin(am.ID, cwd), Texts: []string{title, req.Prompt}})
	p["prompt"] = prompt
	var res struct{ Session proto.Session }
	err = h.s.call(sctx, am.ID, DeviceSessionStart, p, &res)
	if err != nil {
		return proto.Session{}, "", err
	}
	told(res.Session.SessionID)
	res.Session.MachineID, res.Session.Cwd = cmp.Or(res.Session.MachineID, am.ID), cmp.Or(res.Session.Cwd, cwd)
	used, _ := p["launcher"].(string)
	h.s.nameStartedAgent(sctx, am.ID, res.Session, cmp.Or(title, tab))
	return res.Session, cmp.Or(res.Session.Launcher, used), nil
}

func (h schedAgentHost) AdoptAgentSession(taskID, machineID, sessionID, launcher, spec string, ex schedagent.AgentExecutionInfo) {
	h.s.sched.AdoptConversation(taskID, machineID, sessionID, launcher, &spec, toTaskExecution(&ex))
}

func (h schedAgentHost) LastTurnItems(ctx context.Context, m, id string) ([]proto.Item, bool) {
	return h.s.lastTurnItems(ctx, m, id)
}

func (h schedAgentHost) Lang(ctx context.Context) i18n.Lang { return h.s.lang(ctx) }

func (h schedAgentHost) PushResult(ctx context.Context, req schedagent.ResultNotification) {
	l, title, body := req.Lang, req.TaskLabel, cmp.Or(clip(strings.TrimSpace(req.Summary), 300), i18n.T(req.Lang, "hub-machine.done"))
	subtitle := req.MachineName
	if req.SessionName != "" && req.SessionName != title {
		subtitle += " · " + req.SessionName
	}
	redact := h.s.exitPolicy(ctx, title+"\n"+body, req.SessionID, req.Space).Redact
	if redact {
		title, body = h.s.redactedNotice(ctx, l, req.Space)
	}
	if res, err := h.s.pushResult(ctx, Notification{Subtitle: subtitle, DeviceID: req.MachineID, SessionID: req.SessionID, Title: title, Body: body, Asked: true, Level: assistantwire.LevelP1, Attention: assistantwire.AttentionFYI}); err == nil && !res.Held {
		h.s.channelsPushed(req.MachineID, req.SessionID, title, body)
	}
}

func (h schedAgentHost) NotifyWaitingSkip(ctx context.Context, taskID, taskLabel, space, machineID, machineName, sessionID string) {
	h.s.tellWaitingSkip(ctx, schedule.Task{ID: taskID, Title: taskLabel, Space: space, RunMachineID: machineID, RunSessionID: sessionID}, Device{ID: machineID, Name: machineName})
}

func (h schedAgentHost) SkipRun(run schedagent.RunRecord, why error) error {
	sr := fromAgentRunRecord(run)
	if errors.Is(why, schedagent.ErrTaskBusy) {
		sr.BusySkipped = true
		_ = h.s.sched.SkipRun(sr, schedule.ErrTaskBusy)
		return schedagent.ErrTaskBusy
	}
	return h.s.sched.SkipRun(sr, why)
}

func (h schedAgentHost) FailRun(ctx context.Context, taskID, taskLabel, repeat, space string, run schedagent.RunRecord, err error) error {
	_, failErr := h.s.failTaskRun(ctx, schedule.Task{ID: taskID, Title: taskLabel, Repeat: repeat, Space: space}, fromAgentRunRecord(run), err, scheduledUnknown(err))
	return failErr
}

func (h schedAgentHost) RunSent(run schedagent.RunRecord, queued bool) {
	sr := fromAgentRunRecord(run)
	sr.Phase, sr.Queued = schedule.PhaseRunning, queued
	h.s.sched.MarkWait(run.RefID, "")
	h.s.sched.RecordRun(sr)
	t, ok := h.s.scheduledTask(context.Background(), run.RefID)
	if !ok { // deleted while it was sent
		t = schedule.Task{ID: run.RefID, Title: run.Title}
	}
	go h.s.sched.WatchRun(sr, t, queued)
}

func (h schedAgentHost) RunReported(runID string) { h.s.sched.RunReported(runID) }

func (h schedAgentHost) AskMain(ctx context.Context, run schedagent.ActiveRun, kind, report string) bool {
	main := h.s.settings(ctx).Main
	if main == "" || run.Space != "" {
		return false
	}
	text := prompts.RenderScheduleReport(prompts.ScheduleReport{Blocked: kind == upReportBlocked, Report: report})
	h.s.relayOrQueue(ctx, main, relayMsg{From: run.SessionID, FromTitle: run.TaskLabel, Tool: "conversation_send",
		ScheduleRunID: run.RunID, Hop: 1, At: time.Now().UTC(), Text: text})
	return true
}

func toTaskExecution(ex *schedagent.AgentExecutionInfo) *schedule.TaskExecution {
	if ex == nil {
		return nil
	}
	return &schedule.TaskExecution{MachineID: ex.MachineID, Launcher: ex.Launcher, Agent: ex.Agent, Model: ex.Model, Effort: ex.Effort, Cwd: ex.Cwd, PermissionMode: ex.PermissionMode, Fingerprint: ex.Fingerprint}
}

func fromAgentRunRecord(r schedagent.RunRecord) schedule.ScheduleRun {
	return schedule.ScheduleRun{
		ID: r.ID, Kind: r.Kind, RefID: r.RefID, Title: r.Title, Due: r.Due, At: r.At, Manual: r.Manual, Retried: r.Retried, Status: schedule.RunOK,
		MachineID: r.MachineID, SessionID: r.SessionID, Conversation: r.Conversation, ConversationReason: r.ConversationReason, TargetMode: r.TargetMode, Execution: toTaskExecution(r.Execution), StartedAt: r.Of,
	}
}

func (s *Service) resolveAgentTarget(ctx context.Context, raw json.RawMessage, freshEachRun bool) (*assistantwire.AgentTarget, bool, error) {
	parsed, present, err := schedagent.ParseTargetJSON(raw)
	if err != nil || !present || parsed == nil {
		return parsed, present, err
	}
	validated, err := schedagent.ValidateTarget(parsed, freshEachRun, func(name string) (schedagent.MachineInfo, bool) {
		m, ok := s.machineByName(ctx, name)
		return schedagent.MachineInfo{ID: m.ID, Name: m.Name, Home: m.Home, Online: m.Online, Reachable: m.Reachable}, ok
	}, func(m, id string) (proto.Session, bool) { return s.session(ctx, m, id) })
	if err == nil && validated.Effort != "" {
		run := map[string]any{"launcher": validated.Launcher, "tier": validated.Tier}
		if _, err := s.resolveStart(ctx, run); err != nil {
			return nil, true, err
		}
		launcher, _ := run["launcher"].(string)
		if !s.acceptsEffort(ctx, validated.MachineID, cmp.Or(launcher, "claude"), validated.Effort) {
			return nil, true, i18n.Err("assistant-schedule.bad_effort", i18n.Args{"effort": strconv.Quote(validated.Effort)})
		}
	}
	return validated, true, err
}

func toAgentRunRecord(r schedule.ScheduleRun) schedagent.RunRecord {
	return schedagent.RunRecord{ID: r.ID, Kind: r.Kind, RefID: r.RefID, Title: r.Title, Due: r.Due, At: r.At, Of: r.StartedAt, Manual: r.Manual,
		Retried: r.Retried, MachineID: r.MachineID, SessionID: r.SessionID, Reported: r.Reported}
}

func agentTargetTask(t schedule.Task) schedagent.TargetTask {
	_, body := t.PromptParts()
	return schedagent.TargetTask{
		ID: t.ID, Title: t.Title, Label: t.Label(), Prompt: body, Repeat: t.Repeat, EveryText: everyText(t.EveryMinutes), Space: t.Space,
		PermissionMode: t.PermissionMode, PushAsked: t.PushesOnlyAsked(), FreshEachRun: t.FreshEachRun, Target: t.AgentTarget,
		RunMachineID: t.RunMachineID, RunSessionID: t.RunSessionID, RunLauncher: t.RunLauncher, RunAgentSpec: t.RunAgentSpec, Calendar: t.Calendar(),
	}
}

func (s *Service) enrichAgentTargetView(ctx context.Context, t *schedule.Task) {
	t.AgentTarget = s.schedAgent.EnrichView(ctx, t.AgentTarget, t.RunMachineID, t.RunSessionID)
}

func (s *Service) describeAgentTarget(ctx context.Context, t schedule.Task) string {
	return s.schedAgent.Describe(ctx, t.AgentTarget, t.RunMachineID, t.RunSessionID, t.StartsFresh())
}

func (s *Service) runAgentTask(ctx context.Context, t schedule.Task, run schedule.ScheduleRun, due, now time.Time, loc *time.Location, manual bool) (proto.Session, error) {
	sess, err := s.schedAgent.Dispatch(ctx, agentTargetTask(t), toAgentRunRecord(run), due, now, loc, manual)
	if errors.Is(err, schedagent.ErrTaskBusy) {
		return proto.Session{}, schedule.ErrTaskBusy
	}
	return sess, err
}

func (s *Service) schedAgentReport(ctx context.Context, machine, session, kind, text string, evidence []string) (bool, string, error) {
	return s.schedAgent.HandleReport(ctx, s.canonical(machine), session, kind, text, evidence)
}
