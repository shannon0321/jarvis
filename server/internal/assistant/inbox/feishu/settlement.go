package feishu

import (
	"context"
	"slices"
	"time"
)

const (
	settleEvery   = 20 * time.Minute
	settleSpacing = time.Minute
	settlePerPass = 8
)

type Candidate struct {
	ID        string
	UpdatedAt time.Time
}

// Settlement reads live evidence and records version-checked filings. Commit
// persists those filings together once the pass finishes.
type Settlement interface {
	Candidates() []Candidate
	Event(id string) (Event, bool)
	File(id, version string, reply Reply, now time.Time)
	Commit(context.Context)
}

// Settle checks a bounded number of events in the background, oldest check
// first. The receipt closes after their filings have been committed.
func (s *Source) Settle(ctx context.Context) <-chan struct{} {
	if !s.pass.TryLock() {
		return nil
	}
	now := s.now()
	if now.Sub(s.lastPass) < settleSpacing {
		s.pass.Unlock()
		return nil
	}
	s.lastPass = now
	batch := s.book.OpenSettlement()
	candidates := batch.Candidates()
	present := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		present[c.ID] = true
	}
	for id := range s.asked {
		if !present[id] {
			delete(s.asked, id)
		}
	}
	todo := slices.DeleteFunc(candidates, func(c Candidate) bool { return now.Sub(s.asked[c.ID]) < settleEvery })
	slices.SortFunc(todo, func(a, b Candidate) int {
		if c := s.asked[a.ID].Compare(s.asked[b.ID]); c != 0 {
			return c
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	todo = todo[:min(len(todo), settlePerPass)]
	for _, c := range todo {
		s.asked[c.ID] = now
	}
	if len(todo) == 0 {
		s.pass.Unlock()
		return nil
	}
	done := make(chan struct{})
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer close(done)
		defer s.pass.Unlock()
		for _, c := range todo {
			event, ok := batch.Event(c.ID)
			if !ok {
				continue
			}
			reply, err := s.OwnerReply(ctx, event)
			if err != nil {
				s.logf("inbox: looking for %s handled elsewhere: %v", c.ID, err)
				continue
			}
			if reply.Position != "" {
				batch.File(c.ID, event.Last, reply, s.now())
			}
		}
		batch.Commit(ctx)
	}()
	return done
}
