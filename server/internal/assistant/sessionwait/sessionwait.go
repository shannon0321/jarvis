// Package sessionwait says, for an Agent whose turn is over, whether its own work goes on, else what will bring it back:
// the one place where that is decided. Nodes report facts (background work, timers, how a turn ended); every list, view
// and page reads the answer off the row (proto.Session.Wait) and works out nothing of its own.
//
// Two rules hold for every row (sessionwait_test.go): a wait never stands beside an open turn, and work that moves is
// never a wait. Nothing is stored: a row that changes is judged anew, so no wait outlives its reason.
package sessionwait

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

const (
	// commandMoves is how long a background command counts as work: one that is still there later hangs, or serves.
	commandMoves = 2 * time.Hour
	// late is how long past its time a timer or a retry still counts, and limitLate a usage limit past its reset (its CLI
	// goes on within that): after it nothing came of the wait.
	late, limitLate = 5 * time.Minute, 10 * time.Minute

	maxWho, maxWhat = 40, 80
)

// serves finds the commands that stay up until somebody stops them: a development server is no work of the turn's.
var serves = lazyre.New(`(?i)\b(?:(?:npm|pnpm|yarn|bun)(?: run)? (?:dev|start|serve|preview|watch)\b|vite(?: dev| serve| preview)?(?:\s+-|\s*$)|next (?:dev|start)\b|` +
	`http\.server\b|nodemon\b|uvicorn\b|gunicorn\b|flask run\b|webpack(?:-dev-server| serve)\b|storybook dev\b|docker[ -]compose up\b)`)

// Moving reports whether work of s's own goes on after its turn: a subagent, a workflow or a background command. A
// command is none that only waits, serves, was started over two hours ago, or belongs to an engine that nobody tells of
// its end (harnesspolicy SleepsThroughCommands).
func Moving(s *proto.Session, now time.Time) bool {
	return slices.ContainsFunc(s.Subagents, func(a proto.Subagent) bool { return a.Running }) ||
		slices.ContainsFunc(s.Workflows, func(w proto.Workflow) bool { return w.Running }) ||
		slices.ContainsFunc(s.Background, func(t proto.BackgroundTask) bool {
			switch t.Kind {
			case proto.TaskKindAgent, proto.TaskKindWorkflow:
				return true
			case proto.TaskKindMonitor:
				return false
			}
			return wakes(s) && !onlyWaits(t) && !serves.MatchString(t.Command) && (t.StartedAt.IsZero() || now.Sub(t.StartedAt) < commandMoves)
		})
}

// Of is what brings s back by itself, the first of its reasons in the order of assistantwire.TodoWaitKinds; nil while
// its turn is open, it starts, waits for the owner, cannot be reached or moves (Moving), and when nothing would.
func Of(s *proto.Session, now time.Time) *proto.SessionWait {
	if !rests(s) || Moving(s, now) {
		return nil
	}
	ended := s.UpdatedAt
	if s.CompletedAt != nil {
		ended = *s.CompletedAt
	}
	var all []proto.SessionWait
	add := func(kind, who, what string, until, since time.Time) {
		all = append(all, proto.SessionWait{Kind: kind, Who: line(who, maxWho), What: line(what, maxWhat), Until: utc(until), Since: utc(since)})
	}
	w := s.Work
	blocked := w != nil && w.Phase == proto.WorkBlocked
	var wake time.Time
	if blocked && w.WakeAt != nil {
		wake = *w.WakeAt
	}
	if blocked && w.On == proto.WaitExternal && w.Wait != "" && w.ResetsAt == nil {
		add(assistantwire.TodoWaitKindOutside, "", w.Wait, wake, ended)
	}
	switch reset := s.TurnErrorResetsAt; {
	case s.TurnError != "" && s.TurnErrorKind == proto.TurnErrorUsageLimit && reset == nil:
		add(assistantwire.TodoWaitKindModel, "", "", time.Time{}, ended)
	case s.TurnError != "" && s.TurnErrorKind == proto.TurnErrorUsageLimit && now.Before(reset.Add(limitLate)):
		add(assistantwire.TodoWaitKindModel, "", "", *reset, ended)
	case blocked && w.On == proto.WaitTransient && now.Before(wake.Add(late)):
		add(assistantwire.TodoWaitKindModel, "", w.Line, wake, ended)
	}
	if blocked && w.On == proto.WaitAgent {
		who := ""
		if w.Agent != nil {
			who = w.Agent.Label
		}
		add(assistantwire.TodoWaitKindAgent, who, w.Wait, wake, ended)
	}
	for _, t := range s.Background {
		if t.Kind == proto.TaskKindMonitor && (t.ExpiresAt == nil || now.Before(*t.ExpiresAt)) || t.Kind != proto.TaskKindMonitor && wakes(s) && onlyWaits(t) {
			add(assistantwire.TodoWaitKindCommand, "", cmp.Or(t.Description, t.Command), time.Time{}, t.StartedAt)
		}
	}
	for _, t := range timers(s, now) {
		add(assistantwire.TodoWaitKindTimer, "", t.Prompt, t.NextAt, ended)
	}
	if len(all) == 0 {
		return nil
	}
	all[0].More = len(all) - 1
	return &all[0]
}

// rests: s's turn is over and nobody is asked: nothing starts, runs or waits for an answer.
func rests(s *proto.Session) bool {
	if s.Starting || s.PendingInteractions > 0 || s.AwaitsReply || s.Status == proto.StatusWorking || s.Status == proto.StatusBlocked ||
		s.Facets != nil && (s.Facets.TurnPhase != "" || s.Facets.Turn != nil && s.Facets.Turn.Open) {
		return false
	}
	return s.State == proto.StateIdle || s.State == proto.StateUnread || s.State == proto.StateUnknown
}

// HasOneShotTimer reports whether s rests on an active one-shot timer it set itself in Facets.Timers (not a repeating
// cron/interval patrol or legacy Loop self-wake) whose fire time has not gone past late.
func HasOneShotTimer(s *proto.Session, now time.Time) bool {
	if s == nil || s.Archived || s.Status == proto.StatusOffline || s.Status == proto.StatusInterrupted || !rests(s) || s.Facets == nil {
		return false
	}
	for _, t := range s.Facets.Timers {
		if t.Timer != nil && t.Status == proto.TaskStatusScheduled && t.Timer.Cron == "" && (t.Timer.IntervalS == 0 || t.Timer.MaxRuns == 1) &&
			!t.Timer.NextAt.IsZero() && now.Before(t.Timer.NextAt.Add(late)) {
			return true
		}
	}
	return false
}

// timers are the times s set itself, the soonest first; a cron's next one is not known. One long past its time woke nobody.
func timers(s *proto.Session, now time.Time) []proto.TimerSpec {
	var out []proto.TimerSpec
	if s.Facets != nil {
		for _, t := range s.Facets.Timers {
			if t.Timer != nil && t.Status == proto.TaskStatusScheduled {
				out = append(out, *t.Timer)
			}
		}
	}
	if l := s.Loop; l != nil && len(out) == 0 {
		out = append(out, proto.TimerSpec{NextAt: l.NextAt, Prompt: cmp.Or(l.Prompt, l.Reason)})
	}
	out = slices.DeleteFunc(out, func(t proto.TimerSpec) bool { return !t.NextAt.IsZero() && !now.Before(t.NextAt.Add(late)) })
	slices.SortStableFunc(out, func(a, b proto.TimerSpec) int {
		if a.NextAt.IsZero() != b.NextAt.IsZero() {
			return cmp.Compare(btoi(a.NextAt.IsZero()), btoi(b.NextAt.IsZero()))
		}
		return a.NextAt.Compare(b.NextAt)
	})
	return out
}

// onlyWaits: background command t does nothing itself: it sleeps, polls, watches CI or follows a file.
func onlyWaits(t proto.BackgroundTask) bool {
	switch turnmodel.CommandKind(t.Command) {
	case "waiting", "ci", "read_files": // a command that reads a file and is still there follows it
		return true
	}
	return false
}

// wakes: the end of a background command starts a turn of s's.
func wakes(s *proto.Session) bool {
	e, _ := harnesspolicy.EngineOf(s.Agent)
	return !e.SleepsThroughCommands
}

func line(s string, most int) string {
	return textfmt.Clip(textfmt.OneLine(strings.TrimSpace(s)), most)
}

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
