package assistant

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
)

const acceptMorningHour = 9

// acceptLoop retires ended asks and sweeps decisions past their deadline.
func (s *Service) acceptLoop(ctx context.Context) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	due := time.NewTicker(decisionSweepEvery)
	defer due.Stop()
	s.verifySupervisedAsks(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-due.C:
			s.goSweepDecisionDeadlines(time.Now())
			if !s.taskStarting.BeginPass() {
				continue
			}
			go func() {
				defer s.taskStarting.Finish()
				s.settleSeatLaunches(ctx) // before the inputs: a seat found now gets its own with it
				s.retryTaskFirstInputs(ctx)
			}()
		case <-tick.C:
			now := time.Now()
			s.verifySupervisedAsks(ctx)
			s.retryAcceptance(now)
			s.remindAcceptance(now)
		}
	}
}

// retryAcceptance retires ended or stale asks and marks any legacy uncarded asks as NoCard.
func (s *Service) retryAcceptance(_ time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	b := &s.accept
	b.mu.Lock()
	active, err := s.activeAcceptLocked(ctx)
	if err != nil {
		b.mu.Unlock()
		return
	}
	var ids []string
	seen := map[string]time.Time{}
	for id, a := range active {
		due := acceptCardDue(a)
		if due || !retiredDecision(a) && !a.AskedAt.IsZero() && a.AcceptedAt.IsZero() {
			ids = append(ids, id)
			seen[id] = a.AskedAt
		}
	}
	b.mu.Unlock()
	slices.Sort(ids)
	for _, id := range ids {
		t, ok := s.todoNow(id)
		if f := s.acceptSweepHook; f != nil {
			f(id)
		}
		b.mu.Lock()
		a, err := s.readAcceptLocked(ctx, id)
		due := acceptCardDue(a)
		if err != nil || a == nil || !a.AskedAt.Equal(seen[id]) || (!due && (!a.AcceptedAt.IsZero() || retiredDecision(a))) {
			b.mu.Unlock()
			continue
		}
		if (!ok && due) || (ok && (acceptAskEnded(a, t) || acceptAskStale(a, t))) {
			s.saveAcceptLocked(ctx, id, nil)
			b.mu.Unlock()
			continue
		}
		if due {
			a.NoCard = true
			s.saveAcceptLocked(ctx, id, a)
		}
		b.mu.Unlock()
	}
}

func (s *Service) remindAcceptance(now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	loc := s.location(ctx)
	local := now.In(loc)
	hh, mm := s.briefingClock(ctx)
	if local.Hour()*60+local.Minute() < hh*60+mm+s.briefingGrace(ctx, local, hh*60+mm) {
		return
	}
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	b := &s.accept
	b.mu.Lock()
	active, err := s.activeAcceptLocked(ctx)
	if err != nil {
		b.mu.Unlock()
		return
	}
	var due []string
	seen := map[string]time.Time{}
	for id, a := range active {
		if a.MessageID != "" && !a.Conclusion && a.AcceptedAt.IsZero() && a.AskedAt.Before(today) && a.RemindedAt.Before(today) {
			due = append(due, id)
			seen[id] = a.AskedAt
		}
	}
	b.mu.Unlock()
	slices.Sort(due)
	for _, id := range due {
		t, ok := s.todoNow(id)
		if f := s.acceptSweepHook; f != nil {
			f(id)
		}
		b.mu.Lock()
		a, err := s.readAcceptLocked(ctx, id)
		if err != nil || a == nil || !a.AskedAt.Equal(seen[id]) {
			b.mu.Unlock()
			continue
		}
		if !ok || acceptAskEnded(a, t) || acceptAskStale(a, t) {
			s.saveAcceptLocked(ctx, id, nil)
		}
		b.mu.Unlock()
	}
}

func (s *Service) briefingClock(ctx context.Context) (int, int) {
	tasks, err := s.sched.Tasks(ctx)
	if err != nil {
		return acceptMorningHour, 0
	}
	for _, t := range tasks {
		if t.ID != "morning" || !t.Enabled || t.Repeat != schedule.RepeatDaily {
			continue
		}
		if m := hhmm.FindStringSubmatch(t.Time); m != nil {
			hh, _ := strconv.Atoi(m[1])
			mm, _ := strconv.Atoi(m[2])
			return hh, mm
		}
	}
	return acceptMorningHour, 0
}
