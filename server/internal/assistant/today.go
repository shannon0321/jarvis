package assistant

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
)

// todayFailedMax: how many recent failures a briefing lists.
const todayFailedMax = 8

// todayFailed is one thing that did not go through overnight.
type todayFailed struct {
	Kind    string    `json:"kind"`          // "task": a dispatched task whose agent did not start; "routine": a scheduled run
	ID      string    `json:"id"`            // the todo / the scheduled task
	Ref     string    `json:"ref,omitempty"` // "routine": the run's id
	Title   string    `json:"title"`
	At      time.Time `json:"at"`            // when it failed
	Why     string    `json:"why,omitempty"` // the reason, one line, short
	Skipped bool      `json:"skipped,omitempty"`
}

// dayStart is the first instant of now's calendar day in now's location. Where the clocks jump forward at midnight
// (America/Santiago, America/Havana, America/Asuncion), that midnight does not exist and time.Date answers 23:00 the
// evening before; the day then begins at the jump, 01:00.
func dayStart(now time.Time) time.Time {
	y, m, d := now.Date()
	t := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	if t.Day() != d {
		_, end := t.ZoneBounds()
		return end
	}
	return t
}

// todayFailures is what did not go through since since, newest first: the conversation's tasks whose agent did
// not start (conversation "*": any conversation's), and the scheduled runs that failed or were skipped.
func (s *Service) todayFailures(ctx context.Context, conversation string, since time.Time, loc *time.Location) ([]todayFailed, int) {
	var out []todayFailed
	for _, t := range s.todosOf(ctx, conversation) {
		if conversation != "*" && t.Origin != conversation || !t.FailedStart() || t.StartFailedAt.Before(since) {
			continue
		}
		out = append(out, todayFailed{Kind: "task", ID: t.ID, Title: t.Title, At: t.StartFailedAt.In(loc),
			Why: clip(oneLine(t.StartError), 60)})
	}
	for _, r := range s.sched.MissedRuns(ctx, since) {
		out = append(out, todayFailed{Kind: "routine", ID: r.RefID, Ref: r.ID, Title: clip(r.Title, 60),
			At: r.At.In(loc), Why: clip(oneLine(r.Error), 60), Skipped: r.Status == schedule.RunSkipped})
	}
	slices.SortStableFunc(out, func(a, b todayFailed) int { return b.At.Compare(a.At) })
	total := len(out)
	if len(out) > todayFailedMax {
		out = out[:todayFailedMax]
	}
	return out, total
}

// todayFinished is the tasks that were closed since since without a failed start, newest first (conversation "*": any
// conversation's).
func (s *Service) todayFinished(ctx context.Context, conversation string, since time.Time, loc *time.Location) []todayDone {
	var out []todayDone
	for _, t := range s.todosOf(ctx, conversation) {
		if conversation != "*" && t.Origin != conversation || t.DoneAt == nil || t.DoneAt.Before(since) {
			continue
		}
		out = append(out, todayDone{ID: t.ID, Title: t.Title, At: t.DoneAt.In(loc)})
	}
	slices.SortStableFunc(out, func(a, b todayDone) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// todayDone is one task closed in the window todayFinished looks at.
type todayDone struct {
	ID    string
	Title string
	At    time.Time
}
