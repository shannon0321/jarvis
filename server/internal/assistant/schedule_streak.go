package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// pushStreak tells the user t has not gone through its last count runs (#4658): which task, how many, and the last
// run's reason, in the conversation that run was in. Nothing repeats it until the task goes through once. It says
// whether it pushed: not into a muted conversation, where the run's own failure push is all the user gets (#4785).
func (s *Service) pushStreak(t schedule.Task, count int, last schedule.ScheduleRun) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if last.SessionID != "" && s.muted(last.MachineID, last.SessionID) {
		return false
	}
	l := s.lang(ctx)
	name := t.LabelIn(l)
	why := clip(oneLine(last.Error), 300)
	// the lock screen does not name a task whose push says something sensitive (usage.go, scene 4)
	if s.exitPolicy(ctx, name+"\n"+why, last.SessionID, t.Space).Redact {
		name, _ = s.redactedNotice(ctx, l, t.Space)
	}
	if why == "" {
		why = i18n.T(l, "assistant-schedule.streak_unknown")
	}
	n := Notification{SessionID: last.SessionID, DeviceID: last.MachineID, Attention: assistantwire.AttentionFYI,
		Title: i18n.T(l, "assistant-schedule.streak", i18n.Args{"name": name, "count": count}),
		Body:  i18n.T(l, "assistant-schedule.streak_body", i18n.Args{"reason": why, "count": count})}
	if last.MachineID != "" {
		if m, ok := s.device(ctx, last.MachineID); ok {
			n.Subtitle = m.Name
		}
	}
	s.push(ctx, n)
	return true
}
