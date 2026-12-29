package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Idle retirement applies only to unassigned Agents. The supervision stall watch
// wakes the supervisor or Main when an open assignment stops progressing.

const (
	// defaultIdleCloseHours is idle_close_hours when unset; 0 turns the pass off.
	defaultIdleCloseHours = 12
	maxIdleCloseHours     = 24 * 365
)

// idleCloseAfter is how long an agent must be idle before it is closed; 0 when the pass is off.
func (cfg Settings) idleCloseAfter() time.Duration {
	return time.Duration(boundedIntOr(cfg.IdleCloseHours, 0, maxIdleCloseHours, defaultIdleCloseHours)) * time.Hour
}

// idleSeen: (machine, session) → when the pass first saw it running. A resumed agent's last activity can be
// old until its first step lands, so the idle time counts from the later of the two.
type idleSeen map[[2]string]time.Time

// idleCloseable says whether c, first seen running at since, may be closed for being idle.
func idleCloseable(c proto.Session, since, now time.Time, idle time.Duration, openTask bool) bool {
	if c.Work != nil && (c.Work.Phase == proto.WorkBlocked || c.Work.WakeAt != nil) {
		return false
	}
	if openTask {
		return false
	}
	return retirableAfter(c, since, now, idle)
}

// closeIdleAgents retires the agents on reachable machines that have been idle for too long (idleCloseable).
func (s *Service) closeIdleAgents(ctx context.Context, refused taskCloseRefused, seen idleSeen) {
	idle := s.settings(ctx).idleCloseAfter()
	if idle <= 0 || !s.todosLoaded() {
		return
	}
	now := time.Now()
	running := map[[2]string]bool{}
	for _, d := range s.devices(ctx) {
		if !d.Reachable {
			for k := range seen { // an unreachable machine keeps what was seen
				if k[0] == d.ID {
					running[k] = true
				}
			}
			continue
		}
		list, err := s.listedSessions(ctx, d.ID) // an archive row is offline: never closed, never running
		if err != nil {
			for k := range seen {
				if k[0] == d.ID {
					running[k] = true
				}
			}
			continue
		}
		for _, c := range list {
			if !idlereap.Running(c) {
				continue
			}
			key := [2]string{d.ID, c.SessionID}
			running[key] = true
			since, ok := seen[key]
			if !ok {
				seen[key] = now
				since = now
			}
			open := s.activeTodoOf(d.ID, c.SessionID) != ""
			if !idleCloseable(c, since, now, idle, open) || refused.Skip(key, c.UpdatedAt, now, taskCloseRetry) {
				continue
			}
			s.retireAgent(ctx, refused, "idle", d.ID, c, now)
		}
	}
	for k := range seen {
		if !running[k] {
			delete(seen, k)
		}
	}
}
