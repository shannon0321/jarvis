package schedule

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// A run's prompt is looked for in the latest turns of its conversation, as the node pages them: promptTurns of them
// while it is waited for, and the most a page has (lastLookTurns) before it is said that nobody read it.
const (
	promptTurns   = 4
	lastLookTurns = 10
)

// WatchRun follows a sent run, an Assistant's or an Agent's, until it is settled and its state is saved or dropped.
// attached: the conversation may have been on another turn since the message went in (it was queued there, or the
// manager restarted), so the run's own prompt must be seen before an idle conversation means that it ended.
func (s *Domain) WatchRun(run ScheduleRun, t Task, attached bool) {
	ctx, cancel := context.WithTimeout(context.Background(), RunMaxWatch)
	defer cancel()
	closed := false
	defer func() {
		if !closed { // a slot the run has after commitState closed it is a later turn's, with a watcher of its own
			s.closeRun(run.ID)
		}
	}()
	own := run.Phase == PhaseRunning // else its turn has ended already, and only its state is waited for
	if own {
		begun := s.turnBegun(ctx, run)
		if attached {
			begun = func(bool) bool { seen, _ := s.promptSeen(ctx, run, promptTurns); return seen }
		}
		ended, ran := s.waitIdle(ctx, run, begun)
		for !ended && run.Queued && t.Repeat == RepeatOnce && ctx.Err() == nil {
			seen, read := s.promptSeen(ctx, run, lastLookTurns)
			if read {
				if !seen {
					// Its Agent ended, or let its queue go, before it came to the message. A one-off has no next time to
					// make up for that.
					run.Phase, run.Status, run.Error, run.DeliveryUnknown = "", RunFailed, i18n.T(s.deps.Language(ctx), "assistant-schedule.never_read"), true
					s.RecordRun(run)
				}
				break
			}
			ended, ran = s.waitIdle(ctx, run, begun) // its computer is away, and the message waits there
		}
		if !ended {
			s.deps.Notifications.RunEnded(context.WithoutCancel(ctx), t, run, false, false) // the watch may have had its time
			return
		}
		run.Phase = ""
		streak := false
		if text := s.runFailure(ctx, t, run, ran && !attached); text != "" {
			s.deps.Logf("task %s run %s failed on %s: %s", t.ID, run.ID, textfmt.Short(run.SessionID), text)
			run.Status, run.Error = RunFailed, text
			streak = s.UpdateRun(run, RunFailed, text, t.Facts || t.Report)
		} else {
			s.UpdateRun(run, RunOK, "")
		}
		s.deps.Notifications.RunEnded(ctx, t, run, true, streak)
		if run.Status == RunFailed {
			return
		}
	}
	if staged, _ := s.runStaged(run.ID); !own || !staged {
		if !s.waitStaged(ctx, run.ID) {
			return
		}
		// Staged in a later turn, which has to end well too.
		if ended, _ := s.waitIdle(ctx, run, func(bool) bool { return true }); !ended || s.turnError(ctx, run) != "" {
			return
		}
	}
	closed = s.commitState(run.ID)
}

// turnError is why the conversation's last turn failed; "" when it did not.
func (s *Domain) turnError(ctx context.Context, run ScheduleRun) string {
	text := s.deps.Conversations.LastTurnError(ctx, run.MachineID, run.SessionID)
	if text == "" {
		if session, ok := s.deps.Conversations.Session(ctx, run.MachineID, run.SessionID); ok {
			text = session.TurnError
		}
	}
	return textfmt.Clip(textfmt.OneLine(text), 300)
}

func (s *Domain) runFailure(ctx context.Context, t Task, run ScheduleRun, ran bool) string {
	text := s.turnError(ctx, run)
	if text == "" && run.TargetMode == "" && s.deps.Conversations.SilentScheduledTurn(ctx, run.MachineID, run.SessionID, t, ran) {
		text = i18n.T(s.deps.Language(ctx), "assistant-tasks.silent_turn")
		// The fallback or failure notice covers this turn before its ordinary push can go out.
		s.deps.Notifications.CoverFinishedPush(run.SessionID)
	}
	return text
}

// waitIdle waits until the conversation of run is idle after its turn: two polls in a row read it so (one may be a
// status flap, a hookless Claude whose spinner was missed). A turn that waits on the owner is not over. begun says
// whether the turn has started, asked while the conversation reads idle; ran says it was seen working. ended is false
// when ctx ended or nothing was seen going on for RunWatchTimeout.
func (s *Domain) waitIdle(ctx context.Context, run ScheduleRun, begun func(ran bool) bool) (ended, ran bool) {
	poll := s.deps.Conversations.TurnPoll()
	idle, active := 0, s.deps.Clock.Now()
	for {
		select {
		case <-ctx.Done():
			return false, ran
		case <-s.deps.Clock.After(poll):
		}
		now := s.deps.Clock.Now()
		if now.Sub(active) >= RunWatchTimeout {
			return false, ran
		}
		c, ok := s.deps.Conversations.Session(ctx, run.MachineID, run.SessionID)
		if !ok {
			continue // not read: no sight of idle (and the debounce does not count it)
		}
		if c.Status == proto.StatusWorking || c.State == proto.StateWorking || c.State == proto.StateNeedsYou || c.Starting {
			ran, idle, active = true, 0, now
			continue
		}
		if !begun(ran) {
			idle = 0
			continue
		}
		if idle++; idle >= 2 {
			return true, ran
		}
	}
}

// turnBegun tells the turn of a run just sent into an idle conversation: seen working, or its last item changed (an
// immediate failure, a bad model, is idle before the first poll sees it working).
func (s *Domain) turnBegun(ctx context.Context, run ScheduleRun) func(ran bool) bool {
	before, known := s.deps.Conversations.LastItemID(ctx, run.MachineID, run.SessionID)
	return func(ran bool) bool {
		if ran {
			return true
		}
		id, ok := s.deps.Conversations.LastItemID(ctx, run.MachineID, run.SessionID)
		return ok && known && id != before
	}
}

// promptSeen: the run's own prompt is among its conversation's latest turns; read is false when they cannot be read now.
func (s *Domain) promptSeen(ctx context.Context, run ScheduleRun, turns int) (seen, read bool) {
	items, ok := s.deps.Conversations.Page(ctx, run.MachineID, run.SessionID, turns)
	return ok && slices.ContainsFunc(items, func(it proto.Item) bool {
		if it.Role != "user" || it.Kind != proto.KindText {
			return false
		}
		source := prompts.ItemSource(it)
		return it.ClientMsgID == prompts.ScheduleDeliveryID(run.ID) || source != nil && source.ScheduleRunID == run.ID
	}), ok
}
