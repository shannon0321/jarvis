package claude

import (
	"cmp"
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// idle reports whether nothing of the session's own is in flight: no turn, queued input, open card or background job.
// Guarded by the session mutex.
func (s *session) idle() bool {
	return s.turn == "" && len(s.order) == 0 && !s.row.AtWork() && s.row.Status != proto.StatusBlocked &&
		!s.row.BackgroundWorking && len(s.row.Queued) == 0
}

// relaunch replaces the idle worker w with one that resumes the same conversation on the requested model, effort
// and mode. The selection is checked before the old worker stops, so a refused change leaves the session as it
// was. An effort the session carried over that the new model does not allow is dropped; one the caller asked for
// is refused. The caller holds the session's operation lock.
func (c *connection) relaunch(ctx context.Context, s *session, w *worker, p params) error {
	s.mu.Lock()
	previous, requested := s.launch, s.row.RequestedModel
	busy := s.worker != w || !s.idle()
	s.mu.Unlock()
	if busy {
		return refuse("agent_busy")
	}
	next := previous
	next.Model, next.Effort, next.Mode = *p.Model, cmp.Or(p.Effort, previous.Effort), cmp.Or(p.Mode, previous.Mode)
	l, err := c.launcher(previous.Launcher)
	if err != nil {
		return err
	}
	if _, err := l.selection(next.Model, next.Effort); err != nil && p.Effort == "" && next.Effort != "" {
		next.Effort = ""
	}
	if _, err := l.selection(next.Model, next.Effort); err != nil {
		return err
	}
	s.mu.Lock()
	if s.worker != w || !s.idle() {
		s.mu.Unlock()
		return refuse("agent_busy")
	}
	s.worker = nil
	s.cancelCards(w)
	s.launch = next
	s.row.Model, s.row.RequestedModel, s.row.Effort = next.Model, p.Model, next.Effort
	s.row.PermissionMode = cmp.Or(next.Mode, proto.ModeDefault)
	s.mu.Unlock()
	w.stop()
	select { // the resumed worker must not share the transcript with the one still exiting
	case <-w.done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil {
		_, err = c.ready(ctx, s)
	}
	if err != nil {
		s.mu.Lock()
		s.launch = previous
		s.row.Model, s.row.RequestedModel, s.row.Effort = previous.Model, requested, previous.Effort
		s.row.PermissionMode = cmp.Or(previous.Mode, proto.ModeDefault)
		c.finishTurn(s, proto.StatusOffline)
		s.mu.Unlock()
		c.publish()
		return err
	}
	s.mu.Lock()
	c.askContext(s, s.worker)
	rec := s.record()
	s.mu.Unlock()
	c.keepLogged(rec)
	c.publish()
	return nil
}
