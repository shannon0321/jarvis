package claude

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (c *connection) idleLoop() {
	ttl := c.cfg.IdleTTL
	if ttl <= 0 {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.reapIdle(c.cfg.Clock.Now(), ttl)
		}
	}
}

func (c *connection) reapIdle(now time.Time, ttl time.Duration) {
	if ttl <= 0 || c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	sessions := slices.Collect(maps.Values(c.sessions))
	c.mu.Unlock()
	type retirement struct {
		session *session
		worker  *worker
		record  stored
	}
	var batch []retirement
	for _, s := range sessions {
		if w, rec := c.takeIdle(s, now, ttl); w != nil {
			batch = append(batch, retirement{s, w, rec})
		}
	}
	if len(batch) > 0 {
		c.publishSoon()
	}
	idlereap.StopAll(batch, func(retired retirement) {
		// Keep the operation slot until the old process has exited so that a
		// concurrent send cannot resume the same native transcript too soon.
		defer retired.session.op.Unlock()
		c.keepLogged(retired.record)
		retired.worker.retire(c.ctx)
	})
}

func (c *connection) takeIdle(s *session, now time.Time, ttl time.Duration) (*worker, stored) {
	if !s.op.TryLock() {
		return nil, stored{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.worker
	// Serialize the decision with Drain. The locks below cover only local state.
	c.storeMu.Lock()
	defer c.storeMu.Unlock()
	if c.draining || w == nil || w.used.Since().IsZero() || !w.used.Idle(now, ttl) ||
		!s.native || s.launch.Fork || w.cron || now.Before(w.wakeAt) || !s.quiet(now) ||
		(s.row.Status != proto.StatusIdle && s.row.Status != proto.StatusDone) {
		s.op.Unlock()
		return nil, stored{}
	}
	s.worker = nil
	c.bridge.ProcessEnded(&s.row, false, harness.ProcessReaped)
	harness.EndWork(&s.row, now.UTC())
	return w, s.record()
}

func (w *worker) retire(ctx context.Context) {
	if harness.CloseInputAndWait(ctx, w.proc.Input(), w.done, 2*time.Second) {
		return
	}
	w.stop()
	select {
	case <-w.done:
	case <-ctx.Done():
	}
}

// idleTimer describes one native call. A successful receipt makes it part of
// the worker's state, independently of the timers shown in transcript history.
type idleTimer struct {
	delay time.Duration
	stop  bool
	cron  bool
}

func decodeIdleTimer(name string, raw json.RawMessage) *idleTimer {
	switch name {
	case "CronCreate":
		return &idleTimer{cron: true}
	case "ScheduleWakeup":
		var in struct {
			Delay float64 `json:"delaySeconds"`
			Stop  bool    `json:"stop"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil
		}
		delay := min(max(in.Delay, 0), time.Hour.Seconds())
		return &idleTimer{delay: time.Duration(delay * float64(time.Second)), stop: in.Stop}
	default:
		return nil
	}
}

func (t *idleTimer) apply(w *worker, now time.Time) {
	switch {
	case t.cron:
		// One-off and repeating jobs can both live in the process. Keep it
		// until exit because a delete receipt need not account for all jobs.
		w.cron = true
	case t.stop:
		w.wakeAt = time.Time{}
	default:
		w.wakeAt = now.Add(t.delay + time.Minute)
	}
}
