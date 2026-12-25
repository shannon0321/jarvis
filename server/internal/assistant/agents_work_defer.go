package assistant

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/workerror"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func deferredWorkOption(q proto.Question, answer string) bool {
	return workerror.DeferredOption(q, answer, func(label string) bool {
		switch canonicalAnswer(label) {
		case answerSkip, answerNotNow, answerHold:
			return true
		}
		return false
	})
}

// deferWorkCard commits the decision before acknowledging it or removing the
// pending card. A failed write leaves the same card retryable; neither path sends
// an answer to the agent or changes another turn's work.
func (s *Service) deferWorkCard(ctx context.Context, ix proto.Interaction, line string) error {
	key := [2]string{ix.MachineID, ix.SessionID}
	unlock := s.lockWorkWrite(key)
	defer unlock()
	s.work.mu.Lock()
	e, ok := s.work.entries[key]
	if !ok || e.InteractionID != ix.ID {
		delete(s.work.cards, ix.ID)
		s.work.mu.Unlock()
		s.publishSoon()
		return nil
	}
	saved := *e
	saved.InteractionID, saved.Work.InteractionID = "", ""
	saved.WakeAt, saved.Work.WakeAt = nil, nil
	saved.Work.Deferred = true
	saved.UpdatedAt = time.Now().UTC()
	if line != "" {
		saved.Work.Line = line
	}
	s.work.mu.Unlock()
	if st := s.workDB(); st != nil {
		writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := st.PutSessionWork(writeCtx, saved)
		cancel()
		if err != nil {
			s.work.mu.Lock()
			if current := s.work.entries[key]; current != nil && current.InteractionID == ix.ID {
				s.work.cards[ix.ID] = ix
			}
			s.work.mu.Unlock()
			return fmt.Errorf("save deferred work card: %w", err)
		}
	}
	s.work.mu.Lock()
	if current := s.work.entries[key]; current != nil && current.TurnAt.Equal(saved.TurnAt) {
		// A tick can clear this card while the database write is in flight.
		// Merge the terminal decision into the same turn's latest state so its
		// queued write cannot remove Deferred; a genuinely new turn wins.
		current.InteractionID, current.Work.InteractionID = "", ""
		current.WakeAt, current.Work.WakeAt = nil, nil
		current.Work.Deferred = true
		if line != "" {
			current.Work.Line = line
		}
		if current.UpdatedAt.Before(saved.UpdatedAt) {
			current.UpdatedAt = saved.UpdatedAt
		}
	}
	delete(s.work.cards, ix.ID)
	delete(s.work.approved, key)
	s.work.mu.Unlock()
	s.publishSoon()
	return nil
}

// lockWorkWrite orders persistence for one session without blocking snapshots or
// the work of other sessions on a database round trip.
func (s *Service) lockWorkWrite(key [2]string) func() {
	s.work.mu.Lock()
	s.work.init()
	if s.work.writes == nil {
		s.work.writes = map[[2]string]*sync.Mutex{}
	}
	m := s.work.writes[key]
	if m == nil {
		m = &sync.Mutex{}
		s.work.writes[key] = m
	}
	s.work.mu.Unlock()
	m.Lock()
	return m.Unlock
}
