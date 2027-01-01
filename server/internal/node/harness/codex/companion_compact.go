package codex

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (r *Runtime) compact(ctx context.Context, s *companionSession, thread string) error {
	progress := &proto.Compaction{State: proto.CompactionRunning, StartedAt: r.cfg.Clock.Now().UTC()}
	r.mu.Lock()
	idle := s.turn == ""
	if idle {
		s.contextEvents.RequestIdleCompaction()
	}
	s.row.Compaction = progress
	r.publishLocked()
	r.unlockAndSend()
	err := s.process.wire.Call(ctx, "thread/compact/start", map[string]string{"threadId": thread}, nil)
	if err != nil {
		r.mu.Lock()
		if s.row.Compaction == progress {
			if idle {
				s.contextEvents.CancelIdleCompaction()
			}
			s.row.Compaction = nil
			r.publishLocked()
		}
		r.unlockAndSend()
	}
	return err
}
