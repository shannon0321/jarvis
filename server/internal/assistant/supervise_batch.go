package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/i18n"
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

func supervisionBatchMinutesOf(v Settings) int {
	return supervision.BatchMinutes(v.SupervisionBatchMinutes)
}

// directReview determines the lifetime of a Main-reviewed park.
func (s *Service) directReview(t Todo) bool {
	_, attached := todoSupervisorAgent(t)
	return t.Supervision != nil && !attached && !s.agentSupervised(t) &&
		(t.Supervision.SupervisorSource == autosupervise.Explicit || !wantsSupervisor(t))
}

// supervisionBatchImmediate bypasses the optional per-recipient batch and the routine cooldown (taskleader.BatchImmediate).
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
		Batch: batch, Cooldown: p.routineCooldown(), Immediate: supervisionBatchImmediate,
		Due: func(g superviseSignal, hold time.Time) time.Time {
			gather := supervision.Signal(g).Window(p.gather, p.completion)
			return g.descriptor().DueAt(g.At, g.NotBefore, hold, gather)
		},
	}
}
