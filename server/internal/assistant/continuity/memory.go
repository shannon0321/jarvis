// Package continuity owns what a conversation still knows.
//
// A conversation keeps its public id for life; the native context behind it does not last. A compaction summarizes it
// away, and a rollover or an engine switch starts the next native segment with none. All of them are one event, a lost
// context, with two consequences: whatever Persona leaves out because the conversation was told it before has to be
// told again (Memory), and the records it works from have to be given back (Domain).
package continuity

import (
	"context"
	"sync"
	"time"
)

// Reader is a conversation or an Agent by its public identity, the one its tool calls and messages are handled under
// whichever native session runs it.
type Reader struct{ Machine, Session string }

// mostCompactions bounds the compactions Memory remembers; past it they are forgotten, and one still running counts
// again.
const mostCompactions = 4096

// Memory is every store that leaves out what a reader was already told. They forget together, so that none can go on
// counting on a context that is gone.
type Memory struct {
	forget []func(context.Context, Reader)

	mu          sync.Mutex
	compactions map[Reader]time.Time // when the last compaction seen of each reader began
}

// NewMemory is the memory made of the stores forget clears of one reader.
func NewMemory(forget ...func(context.Context, Reader)) *Memory { return &Memory{forget: forget} }

// Lost: r's context is gone, so nothing it was told counts as known. Saying so twice only tells it twice.
func (m *Memory) Lost(ctx context.Context, r Reader) {
	if r.Session == "" {
		return
	}
	for _, forget := range m.forget {
		forget(ctx, r)
	}
}

// Compacting: r's session row shows a compaction that began at started. Any runtime's row says so, an Agent's too, for
// which no node asks for its context. Each counts once.
func (m *Memory) Compacting(ctx context.Context, r Reader, started time.Time) {
	m.mu.Lock()
	if m.compactions[r].Equal(started) {
		m.mu.Unlock()
		return
	}
	if m.compactions == nil || len(m.compactions) >= mostCompactions {
		m.compactions = map[Reader]time.Time{}
	}
	m.compactions[r] = started
	m.mu.Unlock()
	m.Lost(ctx, r)
}
