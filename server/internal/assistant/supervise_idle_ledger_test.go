package assistant

func idlePendingForReplayTest(s *Service, g superviseSignal) bool {
	b := &s.supervise
	b.mu.Lock()
	defer b.mu.Unlock()
	cur, ok := b.Pending[g.id()]
	return ok && cur.Key == g.Key
}

// A ledger-only idle is the remaining durable form after a manager stopped between judgment and gathering. Resuming
// work acknowledges exactly that old turn; a genuinely newer stopped turn still replays after its own restart.
