package supervision

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// LeaderReportRoute snapshots the assignment that authorized the report. The
// write port must validate the same assignment against the current task.
type LeaderReportRoute struct {
	Task, Conversation, Machine, Session, ParkReviewer string
	LinkedAt                                           time.Time
}

type LeaderReports interface {
	ReportRoute(context.Context, string, string) (LeaderReportRoute, bool)
	AllowReport(machine, session string, at time.Time) bool
	RecordProgress(context.Context, string, string, string, time.Time)
	OpenEscalation(context.Context, LeaderReportRoute, Escalation, string) error
	QueueReport(Signal)
}

// ReportToOrigin sends a supervisor's report above its current assignment.
func (d *Domain) ReportToOrigin(ctx context.Context, machine, session, kind, body string, evidence []string, now time.Time) (string, error) {
	r, ok := d.reports.ReportRoute(ctx, machine, session)
	if !ok {
		return "", fmt.Errorf("your task has no available conversation above it for review")
	}
	if !d.reports.AllowReport(r.Machine, r.Session, now) {
		return "", fmt.Errorf("too many reports: combine what remains into one report later")
	}
	if kind == "progress" || kind == "blocked" && r.ParkReviewer == r.Conversation {
		d.reports.RecordProgress(ctx, r.Task, kind, body, now)
		return "Noted on the to-do." + ParkedAboveNote(kind == "blocked"), nil
	}
	if e := Escalate(kind, body, r.Machine+"/"+r.Session, now); e != nil {
		if err := d.reports.OpenEscalation(ctx, r, *e, textfmt.Clip(textfmt.OneLine(body), 200)); err != nil {
			return "", err
		}
	}
	d.reports.QueueReport(Signal{Todo: r.Task, Kind: "worker_input", To: r.Conversation, SupervisorUp: true,
		Key: now.UTC().Format(time.RFC3339Nano), At: now, Machine: r.Machine, Session: r.Session,
		Report: kind, Detail: body, Evidence: evidence, SourcePermission: devicewire.SourcePermissionFrom(ctx)})
	return "Queued for the originating conversation.", nil
}

const undeliveredOptions = "Resume it with agent_send (a message resumes a closed Agent), take its workers over with task_review on them, " +
	"or cancel the to-do with task_review."

// UnreachableLeaderSignal directs a report its supervisor Agent will not take to the conversation above it, with its
// original observation time and key.
func UnreachableLeaderSignal(g Signal, to, session string) Signal {
	return Signal{Todo: g.Todo, Kind: "worker_input", Report: "blocked", SupervisorUp: true, To: to, At: g.At, Unreachable: true,
		Key: "leader-unreachable@" + g.Todo + "@" + g.Kind + "@" + g.Key,
		Detail: fmt.Sprintf("Its supervisor Agent %s cannot be reached, so what it was to handle could not be delivered (%s: %s). %s",
			session, g.Kind, textfmt.Clip(textfmt.OneLine(g.Detail), 300), undeliveredOptions)}
}

// UndeliveredDetail is what Main reads when signal g has waited since st began for a supervisor Agent that did not take
// it. g stays in the outbox and is tried again.
func UndeliveredDetail(st Stall, g Signal, now time.Time) string {
	_, session, _ := strings.Cut(g.Delivery.To, "/")
	return fmt.Sprintf("stalled: %s for %s; its supervisor Agent %s has not taken what it was to handle (%s: %s): its computer is away, "+
		"or the message waits for approval there. It is tried again. %s", StallWords(st.Reason), Ago(st.Since, now), session, g.Kind,
		textfmt.Clip(textfmt.OneLine(g.Detail), 300), undeliveredOptions)
}
