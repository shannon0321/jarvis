package itemframes

import (
	"sync"
	"sync/atomic"
)

// Store serializes journal bookkeeping and provides a separate ordering lock for each active conversation.
// Encoding and socket admission use only the conversation lock.
type Store struct {
	mu      sync.Mutex
	started atomic.Bool
	pipes   map[[2]string]*pipe
	journal Journal
}

type pipe struct {
	mu    sync.Mutex
	users int
}

func (s *Store) Lock(address [2]string) func() {
	s.mu.Lock()
	if s.pipes == nil {
		s.pipes = make(map[[2]string]*pipe)
	}
	p := s.pipes[address]
	if p == nil {
		p = &pipe{}
		s.pipes[address] = p
	}
	p.users++
	s.mu.Unlock()
	p.mu.Lock()
	return func() {
		p.mu.Unlock()
		s.mu.Lock()
		p.users--
		if p.users == 0 {
			delete(s.pipes, address)
		}
		s.mu.Unlock()
	}
}

func (s *Store) Started() bool { return s.started.Load() }

// Begin starts the journal when the first negotiated watch arrives and resolves its resume token.
func (s *Store) Begin(epoch, token string) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started.Load() {
		s.journal.Start(epoch)
		s.started.Store(true)
	}
	if token == "" {
		return s.journal.Latest(), true
	}
	return s.journal.Cursor(token)
}

func (s *Store) Latest() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.journal.Latest()
}

func (s *Store) Append(address [2]string, body []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.journal.Token(s.journal.Append(address, body))
}

func (s *Store) Replay(address [2]string, after uint64) ([]Entry, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, available := s.journal.Replay(address, after)
	return entries, s.journal.Token(s.journal.Latest()), available
}

func (s *Store) Purge(address [2]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.journal.Purge(address)
}
