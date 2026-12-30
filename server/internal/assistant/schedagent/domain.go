// Package schedagent owns direct coding-Agent execution for scheduled tasks:
// validation and normalization of AgentTarget (reuse_agent / new_agent),
// dispatch with busy policy (skip / queue) and stopped-agent auto-resume,
// active-run push ownership, and silent-patrol / on-demand notification.
package schedagent

import (
	"context"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Clock supplies time so domain tests run deterministically with a fake clock.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// MachineInfo is the narrow computer metadata schedagent reads.
type MachineInfo struct {
	ID        string
	Name      string
	Home      string
	Online    bool
	Reachable bool
}

// StartAgentRequest describes a new coding Agent to launch for a new_agent scheduled task.
type StartAgentRequest struct {
	TaskID         string
	TaskLabel      string
	MachineID      string
	Cwd            string
	Launcher       string
	Model          string
	Effort         string
	Tier           string
	PermissionMode string
	Prompt         string
	MessageSource  *proto.MessageSource
	ClientMsgID    string
}

// AgentExecutionInfo records the concrete Agent execution metadata for run history and adoption.
type AgentExecutionInfo struct {
	MachineID      string
	Launcher       string
	Agent          string
	Model          string
	Effort         string
	Cwd            string
	PermissionMode string
	Fingerprint    string
}

// RunRecord is the scheduled-run snapshot handed between the scheduler and schedagent.
type RunRecord struct {
	ID                 string
	Kind               string
	RefID              string
	Title              string
	Due                time.Time
	At                 time.Time
	Of                 time.Time
	Manual             bool
	Retried            bool
	Reported           bool
	MachineID          string
	SessionID          string
	Conversation       string
	ConversationReason string
	TargetMode         string
	Execution          *AgentExecutionInfo
}

// ResultNotification is pushed to the owner (and optionally noted in the main feed) when an Agent run reports news.
type ResultNotification struct {
	TaskID      string
	TaskLabel   string
	Space       string
	MachineID   string
	MachineName string
	SessionID   string
	SessionName string
	Summary     string
	PushAsked   bool
	FromReport  bool
	Lang        i18n.Lang
}

// Host is the narrow set of assistant capabilities schedagent calls.
type Host interface {
	Device(ctx context.Context, machineID string) (MachineInfo, bool)
	// FindSession is the session as its computer lists it; an error when the computer cannot say now.
	FindSession(ctx context.Context, machineID, sessionID string) (proto.Session, bool, error)
	SessionStopCause(ctx context.Context, machineID, sessionID string) (proto.StopCause, error)
	SendToAgent(ctx context.Context, machineID string, params map[string]any) (queued bool, err error)
	ResumeAgent(ctx context.Context, machineID string, sess proto.Session, text string, msgSource *proto.MessageSource, clientMsgID string, delegated bool) error
	StartNewAgent(ctx context.Context, req StartAgentRequest) (sess proto.Session, usedLauncher string, err error)
	AdoptAgentSession(taskID, machineID, sessionID, launcher, spec string, ex AgentExecutionInfo)
	LastTurnItems(ctx context.Context, machineID, sessionID string) ([]proto.Item, bool)
	PushResult(ctx context.Context, req ResultNotification)
	NotifyWaitingSkip(ctx context.Context, taskID, taskLabel, space, machineID, machineName, sessionID string)
	SkipRun(run RunRecord, why error) error
	FailRun(ctx context.Context, taskID, taskLabel, repeat, space string, run RunRecord, err error) error
	// RunSent records a delivered run and watches it; queued: behind the turn its Agent is on. Finish follows.
	RunSent(run RunRecord, queued bool)
	// RunReported notes on the run's record that its Agent told the owner itself.
	RunReported(runID string)
	// AskMain puts a run's question or blocker into the main conversation, which answers in the Agent's session. False
	// when there is no main conversation or the run is a track's, whose words stay out of it.
	AskMain(ctx context.Context, run ActiveRun, kind, report string) bool
	Lang(ctx context.Context) i18n.Lang
}

// Dependencies configures a schedagent Domain.
type Dependencies struct {
	Host            Host
	Clock           Clock
	Logf            func(string, ...any)
	OwnershipGrace  time.Duration
	StartReportLead time.Duration
	StartReportLag  time.Duration
}

// Domain coordinates direct Agent execution for scheduled tasks.
type Domain struct {
	host            Host
	clock           Clock
	logf            func(string, ...any)
	ownershipGrace  time.Duration
	startReportLead time.Duration
	startReportLag  time.Duration
	tracker         *runTracker
}

const (
	defaultOwnershipGrace  = 5 * time.Minute
	defaultStartReportLead = 30 * time.Second
	defaultStartReportLag  = 2 * time.Minute
)

// New constructs a schedagent Domain with defaults for optional dependencies.
func New(deps Dependencies) *Domain {
	clock := deps.Clock
	if clock == nil {
		clock = realClock{}
	}
	logf := deps.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	grace := deps.OwnershipGrace
	if grace <= 0 {
		grace = defaultOwnershipGrace
	}
	lead := deps.StartReportLead
	if lead <= 0 {
		lead = defaultStartReportLead
	}
	lag := deps.StartReportLag
	if lag <= 0 {
		lag = defaultStartReportLag
	}
	return &Domain{
		host:            deps.Host,
		clock:           clock,
		logf:            logf,
		ownershipGrace:  grace,
		startReportLead: lead,
		startReportLag:  lag,
		tracker:         newRunTracker(clock, grace, lead, lag),
	}
}

// OwnsFinishedTurn reports whether machine/session's finished turn starting at turnStart belongs to a
// scheduled Agent run managed by this domain, so fleet_push does not duplicate or leak silent pushes.
func (d *Domain) OwnsFinishedTurn(machineID, sessionID string, turnStart time.Time) bool {
	if d == nil {
		return false
	}
	return d.tracker.ownsFinishedTurn(machineID, sessionID, turnStart)
}

// HandleReport handles a report_to_supervisor call from an Agent currently running a scheduled task: done goes to the
// owner, a question or blocker to the main conversation, which set the schedule up, or else to the owner too.
// Returns handled=false when the Agent is not running an active scheduled task.
func (d *Domain) HandleReport(ctx context.Context, machineID, sessionID, kind, text string, evidence []string) (handled bool, reply string, err error) {
	if d == nil || d.host == nil || machineID == "" || sessionID == "" {
		return false, "", nil
	}
	run, ok := d.tracker.running(machineID, sessionID)
	if !ok {
		return false, "", nil
	}
	if kind == "progress" {
		return true, "Progress noted for scheduled task " + run.TaskLabel + ".", nil
	}
	if kind != "done" && d.host.AskMain(ctx, run, kind, strings.Join(append([]string{strings.TrimSpace(text)}, evidence...), "\n")) {
		return true, "Reported for scheduled task " + run.TaskLabel + ": the main conversation has it and answers in this session.", nil
	}
	d.tracker.markReported(run.RunID)
	d.host.RunReported(run.RunID)
	sess, _, _ := d.host.FindSession(ctx, machineID, sessionID)
	sess.SessionID = sessionID
	d.host.PushResult(ctx, d.result(ctx, run, sess, buildReportSummary(text, evidence), true))
	return true, "Reported for scheduled task " + run.TaskLabel + ": the owner has been notified.", nil
}

// EnrichView copies target's config fields and attaches live computer/session display metadata.
func (d *Domain) EnrichView(ctx context.Context, target *assistantwire.AgentTarget, runMachine, runSession string) *assistantwire.AgentTarget {
	cp := target.ConfigOnly()
	if cp == nil {
		return nil
	}
	if dev, ok := d.host.Device(ctx, cp.MachineID); ok && dev.Name != "" {
		cp.MachineName = dev.Name
	}
	lookupMachine, lookupSession := cp.MachineID, cp.SessionID
	if cp.Mode == assistantwire.TargetModeNewAgent && runSession != "" {
		if runMachine != "" {
			lookupMachine = runMachine
		}
		lookupSession = runSession
	}
	if lookupMachine != "" && lookupSession != "" {
		if c, ok, _ := d.host.FindSession(ctx, lookupMachine, lookupSession); ok {
			cp.SessionTitle = strings.TrimSpace(c.Title)
			cp.SessionAgent = c.Agent
			cp.SessionState = c.State
			if cp.SessionState == "" {
				cp.SessionState = c.Status
			}
		}
	}
	return cp
}

// Describe returns a concise English target summary enriched with live computer and Agent titles.
func (d *Domain) Describe(ctx context.Context, target *assistantwire.AgentTarget, runMachine, runSession string, freshEachRun bool) string {
	if target == nil {
		return ""
	}
	view := d.EnrichView(ctx, target, runMachine, runSession)
	if view == nil {
		return ""
	}
	return DescribeTarget(view, runMachine, runSession, freshEachRun, view.MachineName, view.SessionTitle)
}

// TargetTask is the narrow task snapshot passed to Dispatch.
type TargetTask struct {
	ID             string
	Title          string
	Label          string
	Prompt         string
	Repeat         string
	EveryText      string
	Space          string
	PermissionMode string
	PushAsked      bool
	FreshEachRun   bool
	Target         *assistantwire.AgentTarget
	RunMachineID   string
	RunSessionID   string
	RunLauncher    string
	RunAgentSpec   string
	Calendar       bool
}
