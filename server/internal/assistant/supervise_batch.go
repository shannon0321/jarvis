package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const maxSupervisionBatchMinutes = supervision.MaxBatchMinutes

// superviseRoutineCooldown is how long routine signals for a conversation wait after a supervision message went to it,
// so that several tasks' idle, report and all_stopped signals arriving one after another make one wake, not one every
// superviseUrgentEvery (#11614). Every wake re-reads the supervisor's whole context, which is what costs. Signals that
// wait on a decision (supervisionBatchImmediate) never wait for it and take the held ones with them.
var superviseRoutineCooldown = 10 * time.Minute

func (p superviseTimings) routineCooldown() time.Duration {
	return supervision.RoutineCooldown(p.cooldown, superviseRoutineCooldown, p.urgent, p.every)
}

// leaderSpacing is how long routine news waits after the last message to a supervisor Agent of several to-dos, so that
// their stops make one turn of it, not one each.
const leaderSpacing = 3 * time.Minute

// LeaderWaits holds routine news (worker_stopped, check_due) for a supervisor Agent while its turn runs (preventing
// mid-turn barges) and within leaderSpacing (3m) of its last message when it supervises several open to-dos. Urgent
// news (worker_input, worker_fault) never calls LeaderWaits and goes at once. Never holds longer than routineCooldown.
func (r *digestRun) LeaderWaits(ctx context.Context, to supervision.LeaderTarget, since, now time.Time) bool {
	s, most := r.s, r.s.superviseTimings().routineCooldown()
	if now.Sub(since) >= most {
		return false
	}
	if row, ok := s.session(ctx, to.Machine, to.Session); ok && row.Status == proto.StatusWorking {
		return true
	}
	ref := leaderRef(to.Machine, to.Session)
	s.supervise.mu.Lock()
	told := s.supervise.Told[ref]
	s.supervise.mu.Unlock()
	if told.IsZero() {
		return false
	}
	return now.Sub(told) < min(leaderSpacing, most) && len(s.openTodos(ctx, func(t *Todo) bool { return supervisorOf(*t) == ref })) > 1
}

func supervisionBatchMinutesOf(v Settings) int {
	return supervision.BatchMinutes(v.SupervisionBatchMinutes)
}

// directReview determines the lifetime of a Main-reviewed park.
func (s *Service) directReview(t Todo) bool {
	_, attached := todoSupervisorAgent(t)
	return t.Supervision != nil && !attached && !s.agentSupervised(t) && s.seatOf(t) == ""
}

// supervisionBatchImmediate bypasses the optional per-recipient batch and the routine cooldown (taskleader.BatchImmediate).
// It governs conversation batches (GateBatches); supervisor Agents are gated separately by GateLeaders/LeaderWaits,
// where routine worker_stopped signals wait while busy or within leaderSpacing.
func supervisionBatchImmediate(g superviseSignal) bool {
	return supervision.Signal(g).WorkerReview() || g.SupervisorUp || taskleader.BatchImmediate(g.Kind, g.Report)
}

// rescheduleSupervision makes a settings write take effect without waiting for an old timer. Existing nonzero batch
// deadlines stay anchored; setting zero releases them through the legacy scheduler on the newly scheduled pass.
func (s *Service) rescheduleSupervision() {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.Pending) > 0 {
		s.scheduleDigestLocked(time.Now())
	}
}

func (s *Service) setSupervisionBatchMinutes(ctx context.Context, raw json.RawMessage) (*ownChange, error) {
	var input *int
	if err := json.Unmarshal(raw, &input); err != nil || input == nil || *input < 0 || *input > maxSupervisionBatchMinutes {
		return nil, i18n.Err("assistant-settings_tool.bad_supervision_batch_minutes")
	}
	value := *input
	before := supervisionBatchMinutesOf(s.settings(ctx))
	if value == before {
		return &ownChange{summary: i18n.T(i18n.En, "assistant-settings_tool.supervision_batch_minutes_unchanged")}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_supervision_batch_minutes", i18n.Args{"before": before, "after": value})
	}, apply: func(ctx context.Context) (string, error) {
		if _, err := s.updateSettings(ctx, func(v *Settings) error { v.SupervisionBatchMinutes = &value; return nil }); err != nil {
			return "", err
		}
		s.settingsChanged(ctx)
		s.rescheduleSupervision()
		return i18n.T(i18n.En, "assistant-settings_tool.supervision_batch_minutes_saved", i18n.Args{"value": value}), nil
	}}, nil
}

func queueTiming(p superviseTimings, batch time.Duration) supervision.QueueTiming[superviseSignal] {
	return supervision.QueueTiming[superviseSignal]{
		Batch: batch, Cooldown: p.routineCooldown(), Recheck: p.gather, Immediate: supervisionBatchImmediate,
		Due: func(g superviseSignal, hold time.Time) time.Time {
			gather := supervision.Signal(g).Window(p.gather, p.completion)
			return g.descriptor().DueAt(g.At, g.NotBefore, hold, gather)
		},
	}
}
