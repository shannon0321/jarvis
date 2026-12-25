package codex

import (
	"context"
	"os"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (r *Runtime) idleLoop(ctx context.Context) {
	ttl := idlereap.TTL(os.Getenv(idlereap.EnvTTL))
	if ttl <= 0 {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.reapIdle(r.cfg.Clock.Now(), ttl)
		}
	}
}

// quietLocked covers the whole app-server, including child threads with
// independent turns, cards and commands. The caller owns r.mu.
func (r *Runtime) quietLocked(s *companionSession) bool {
	id, now := s.row.SessionID, r.cfg.Clock.Now()
	if r.sessions[id] != s || r.starts[id] != nil || r.starts[s.row.SourceThreadID] != nil || s.busy(now) {
		return false
	}
	if p := s.process; p != nil {
		if p.receiving.Load() != 0 {
			return false
		}
		if p.wire != nil {
			p.wire.mu.Lock()
			pending := len(p.wire.pending) > 0
			p.wire.mu.Unlock()
			if pending {
				return false
			}
		}
		for _, child := range p.threads {
			if child != s && child.busy(now) {
				return false
			}
		}
	}
	return true
}

func (s *companionSession) busy(now time.Time) bool {
	row := s.row
	if s.turn != "" || s.recovery != nil || s.rebuildingThread || s.inputRPC != nil || s.pendingInput != "" || s.interruption != nil ||
		len(s.cards) != 0 || len(s.processIDs) != 0 || row.AtWork() || row.Status == proto.StatusBlocked || row.BackgroundWorking ||
		len(row.Queued) > 0 || row.Loop != nil || len(row.Ports) > 0 || row.Compaction != nil && row.Compaction.State == proto.CompactionRunning ||
		row.Status != proto.StatusOffline && row.Facets != nil && row.Facets.Turn != nil && row.Facets.Turn.Open || row.Goal != nil && row.Goal.Status == "active" {
		return true
	}
	for _, w := range row.Workflows {
		if w.Running {
			return true
		}
	}
	for _, d := range s.deliveries {
		if d.unknown && s.process != nil && now.Before(d.until) {
			return true
		}
	}
	return false
}

// lastStatus keeps the last foreground observation across a release or restart.
// A record without an observation stays unknown, even after another adoption.
func (s *companionSession) lastStatus() string {
	row := &s.row
	switch {
	case row.Status == proto.StatusOffline:
		if row.Capabilities != nil && row.Capabilities.StopCause == proto.StopIdle {
			return proto.StatusIdle
		}
		return ""
	case s.turn != "" || s.recovery != nil || row.Status == proto.StatusWorking ||
		row.Status == proto.StatusBlocked || row.Facets != nil && row.Facets.Turn != nil && row.Facets.Turn.Open:
		return proto.StatusWorking
	default:
		return row.Status
	}
}

// goOffline captures the outcome before dropping the native turn. Resume creates
// a fresh session, without the retired process's stop cause or failure.
func (s *companionSession) goOffline(now time.Time) {
	if s.lastStatus() == proto.StatusWorking && s.row.TurnError == "" {
		s.row.TurnError = i18n.T(i18n.Default, "rpc-errors.companion_turn_lost")
	}
	harness.MarkOffline(&s.row)
	harness.EndWork(&s.row, now)
	clear(s.processIDs)
	s.turn = ""
	s.toolsOver()
}

func (r *Runtime) reapIdle(now time.Time, ttl time.Duration) {
	r.mu.Lock()
	var batch []*companion
	for _, s := range r.sessions {
		if p := s.process; p != nil && p.used.Idle(now, ttl) && r.reserveIdleLocked(s) {
			batch = append(batch, p)
		}
	}
	r.mu.Unlock()
	idlereap.StopAll(batch, func(p *companion) { _ = r.finishIdle(p) })
	if len(batch) > 0 {
		r.mu.Lock()
		r.publishLocked()
		r.mu.Unlock()
	}
}

// Reserve both public and native start keys before detaching. The next
// send waits for the old process group outside the registry and operation
// locks, then uses the ordinary thread/resume and ticket binding path.
func (r *Runtime) reserveIdleLocked(s *companionSession) bool {
	p := s.process
	if r.draining || p == nil || p.primary != s || p.retired || p.ephemeral || !s.ready || s.row.Assistant ||
		s.row.IsSubagent || s.row.Archived || s.row.Status != proto.StatusIdle || s.row.SourceThreadID == "" ||
		p.threads[s.row.SourceThreadID] != s || !r.quietLocked(s) || !s.op.TryLock() {
		return false
	}
	defer s.op.Unlock()
	if r.starts == nil {
		r.starts = make(map[string]chan struct{})
	}
	ch := make(chan struct{})
	r.starts[s.row.SessionID], r.starts[s.row.SourceThreadID] = ch, ch
	p.retired = true
	for _, t := range p.threads {
		t.goOffline(r.cfg.Clock.Now().UTC())
		t.process = nil
	}
	return true
}

func (r *Runtime) finishIdle(p *companion) error {
	if proc, ok := p.stream.(*stdioProcess); ok {
		proc.graceful(p.done)
	}
	err := p.close()
	r.mu.Lock()
	row := p.primary.row
	close(r.starts[row.SessionID])
	delete(r.starts, row.SessionID)
	delete(r.starts, row.SourceThreadID)
	r.mu.Unlock()
	return err
}
