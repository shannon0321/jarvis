package assistant

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// ---- what the task's events say ----

// taskNotice is what happened to task t's Agent session (state: done, needs, interrupted): a supervised task's
// supervisor gets a signal, any other quiet task's conversation its notice.
func (s *Service) taskNotice(ctx context.Context, t Todo, machine, session, state, ask, text string) {
	s.taskNoticeOfStart(ctx, t, machine, session, state, ask, text, "", nil, nil)
}

// taskStartFailed gives each retry a distinct key, even when the failure reason repeats.
func (s *Service) taskStartFailed(ctx context.Context, t Todo, machine string, start *StartRemedy, reason string) {
	key := reason
	if t.ClosedForGood() {
		return
	} else if start != nil && start.State == remedying && start.Attempt > 0 {
		key = fmt.Sprintf("retry %d: %s", start.Attempt, reason)
	} else if t.ReopenedAt != nil {
		key = fmt.Sprintf("retry %s: %s", t.ReopenedAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano), reason)
	}
	s.taskNoticeOfStart(ctx, t, machine, "", "failed", "", reason, key, nil, start)
}

// taskNoticeOf is taskNotice, with files a done turn handed over to
// its conversation's computer (task_files.go, #10511), which a notice lists outside its text's clip.
func (s *Service) taskNoticeOf(ctx context.Context, t Todo, machine, state, ask, text string, files []taskFile) {
	s.taskNoticeOfStart(ctx, t, machine, "", state, ask, text, "", files, nil)
}

// taskNoticeOfStart also carries the failure key and any saved remedy state.
func (s *Service) taskNoticeOfStart(ctx context.Context, t Todo, machine, session, state, ask, text, failureKey string, files []taskFile, start *StartRemedy) {
	// A reporting conversation keeps its own quiet notice even though main now supervises the task (#5732). Main's own
	// quiet tasks use only the supervision digest, so they are not told twice.
	if t.Quiet && t.Origin != "" {
		if _, reporting := s.reporterOf(ctx, t.Origin); reporting {
			if s.reporterStopped(ctx, t.Origin) {
				return
			}
			s.quietNotify(ctx, t, machine, state, ask, text, files)
		}
	}
	if t.Supervision == nil {
		if !t.Quiet {
			if state == "failed" && t.Origin != "" {
				s.notifyTaskFailed(ctx, t, machine, text)
				if s.settings(ctx).Main == "" {
					// Without main there is no new acceptance authority (#5732), but the dispatching conversation still
					// hears the failed start through the ordinary no-main digest fallback (#10126).
					s.signal(superviseSignal{Todo: t.ID, Kind: sigWorkerFault, FaultKind: "start_failed", Key: failureKey, Detail: text, At: time.Now()})
				}
			}
			return
		}
		s.quietNotify(ctx, t, machine, state, ask, text, files)
		return
	}
	if state == "failed" && !t.Quiet && t.Origin != "" && !s.isMain(ctx, t.Origin) &&
		!s.isLeaderRef(t.Supervision.Supervisor) {
		// A side conversation's task, whoever supervises it now: the user still gets the failure push they got before
		// the task had a ledger (#5081), and the supervisor its signal. A
		// worker's stays their supervisor's business.
		s.notifyTaskFailed(ctx, t, machine, text)
	}
	g := superviseSignal{Todo: t.ID, Machine: machine, Session: session, Detail: text, At: time.Now()}
	switch state {
	case "failed":
		g.Kind, g.Key, g.FaultKind = sigWorkerFault, failureKey, "start_failed"
	case "interrupted":
		s.workerTurnFault(ctx, t, machine, session, text)
		return
	default:
		return
	}
	s.signal(g)
}

// closedSince reports whether to-do id closed, or was closed and reopened, after work began: a judgment of that work
// comes too late.
func (s *Service) closedSince(id string, work time.Time) bool {
	t, ok := s.todoNow(id)
	return !ok || t.DoneAt != nil || t.ReopenedAt != nil && t.ReopenedAt.After(work)
}

var verdictWords = map[string]string{verdictNotDone: "not finished", verdictWaiting: "waiting on someone else or something else", verdictNeedsUser: "needs the user to decide",
	verdictUnsure: "cannot tell whether it is finished", verdictUndelivered: "finished but not live yet"}

// supervisedWorking: one of supervised task t's agents started a turn: a review waiting is moot (the work goes on),
// and a parked task is parked no longer (someone sent its agent something: it is supervised as before, parked.go).
func (s *Service) supervisedWorking(ctx context.Context, t Todo) {
	waits := func(v *Supervision) bool {
		return v.State == reviewPending || v.State == supervision.MainCloseout || v.State == reviewParked
	}
	if t.Supervision == nil || !waits(t.Supervision) {
		return
	}
	if _, _, err := s.updateSupervision(ctx, t.ID, func(v *Supervision) bool {
		if !waits(v) {
			return false
		}
		v.State = supervision.ResumedState(v.Round)
		return true
	}); err != nil {
		s.logf("task %s: supervision: %v", t.ID, err)
	}
}

// notifyTaskFailed pushes a failure notification to the user's phone when a task started from a side conversation
// (neither supervised nor quiet) could not start, so the user is informed with next steps (#5081).
// Muted conversations send nothing; a conversation of a space that redacts omits the task title.
func (s *Service) notifyTaskFailed(ctx context.Context, t Todo, machine, reason string) {
	here := s.settings(ctx).MachineID
	if here == "" {
		here = machine
	}
	if t.Origin == "" || s.muted(here, t.Origin) {
		return
	}
	l := s.lang(ctx)
	title := i18n.T(l, "assistant-tasks.task_failed_title", i18n.Args{"name": t.Title})
	// the lock screen does not name a task whose push says something sensitive (usage.go, scene 4)
	if space, _ := s.selfSpace(ctx, t.Origin); s.exitPolicy(ctx, t.Title+"\n"+reason, t.Origin, space).Redact {
		title = i18n.T(l, "assistant-tasks.task_failed_title_redacted")
	}
	r := strings.TrimRight(strings.TrimSpace(reason), ".。") // i18n-ignore: trailing full stops trimmed, not text
	body := i18n.T(l, "assistant-tasks.task_failed_body_no_reason")
	if r != "" {
		body = i18n.T(l, "assistant-tasks.task_failed_body", i18n.Args{"reason": r})
	}
	sub := s.machineName(machine)
	if sub == "" {
		sub = "Persona"
	}
	s.push(ctx, Notification{ // its retry is the owner's to take
		Attention: assistantwire.AttentionDecide,
		Subtitle:  sub,
		DeviceID:  here,
		SessionID: t.Origin,
		Title:     title,
		Body:      body,
	})
}
