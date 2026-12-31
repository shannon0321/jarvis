package sessionread

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Views interface {
	MarkSeen(context.Context, string, string, managerstore.SessionView) error
	SeenTimes(context.Context) (map[[2]string]managerstore.SessionView, error)
}

type Completions interface {
	RecordSessionCompletion(context.Context, string, string, time.Time) error
	SessionCompletions(context.Context) (map[[2]string]managerstore.SessionCompletion, error)
}

var _ Completions = (*managerstore.Store)(nil)

type Dependencies struct {
	Views       func() Views
	Completions func() Completions
	NoTable     error
	Logf        func(string, ...any)
}

type Book struct {
	deps Dependencies

	mu        sync.Mutex
	loaded    bool
	seen      map[[2]string]managerstore.SessionView
	completed map[[2]string]*time.Time // Immutable watermarks shared by projected rows.
	native    map[[2]string]nativeTurn
}

type nativeTurn struct {
	id    uint32
	ended bool
}

func New(deps Dependencies) *Book {
	return &Book{deps: deps, seen: map[[2]string]managerstore.SessionView{}, completed: map[[2]string]*time.Time{}, native: map[[2]string]nativeTurn{}}
}

func (b *Book) Loaded() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loaded
}

// Load merges durable views and completions with receipts and observations that arrived meanwhile.
func (b *Book) Load(ctx context.Context) bool {
	if b.Loaded() {
		return false
	}
	st := b.deps.Views()
	if st == nil {
		return false
	}
	seen, err := st.SeenTimes(ctx)
	if err != nil {
		if errors.Is(err, b.deps.NoTable) {
			b.mu.Lock()
			b.loaded = true
			b.mu.Unlock()
		} else {
			b.deps.Logf("load seen times: %v", err)
		}
		return false
	}
	var completed map[[2]string]managerstore.SessionCompletion
	if st := b.deps.Completions(); st != nil {
		completed, err = st.SessionCompletions(ctx)
		if err != nil {
			b.deps.Logf("load session completions: %v", err)
			return false
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded {
		return false
	}
	for key, view := range seen {
		if view.SeenAt.After(b.seen[key].SeenAt) {
			b.seen[key] = view
		}
	}
	for key, entry := range completed {
		if current := b.completed[key]; current == nil || entry.CompletedAt.After(*current) {
			at := entry.CompletedAt
			b.completed[key] = &at
		}
		if entry.SeenAt.After(b.seen[key].SeenAt) {
			b.seen[key] = entry.SessionView
		}
	}
	b.loaded = true
	return true
}

// ObserveBoundary uses canonical runtime events when a turn is too quick to appear in a working inventory.
func (b *Book) ObserveBoundary(machine, session string, turn uint32, ended bool, at time.Time) bool {
	key := [2]string{machine, session}
	b.mu.Lock()
	native := b.native[key]
	if !ended {
		if native.id != turn {
			b.native[key] = nativeTurn{id: turn}
		}
		b.mu.Unlock()
		return false
	}
	if native.id != turn || native.ended {
		b.mu.Unlock()
		return false
	}
	native.ended = true
	b.native[key] = native
	completion := b.advanceLocked(key, at)
	b.mu.Unlock()
	return b.persist(key, completion)
}

type TerminalStore interface {
	LogicalConversation(context.Context, string, string) (*managerstore.LogicalConversation, error)
	MarkTerminalPublished(context.Context, string, string, int64, string) error
	CommitTerminalTurn(context.Context, string, string, int64, proto.TerminalTurn) (bool, error)
}

var _ TerminalStore = (*managerstore.Store)(nil)

// Replay accepts native evidence even when its start was missed. It never
// consumes a different turn that started before the old end was replayed.
func (b *Book) Replay(ctx context.Context, st TerminalStore, machine, session string, epoch int64, end proto.TerminalTurn) (bool, error) {
	fresh, err := st.CommitTerminalTurn(ctx, machine, session, epoch, end)
	if err != nil || !fresh {
		return false, err
	}
	key := [2]string{machine, session}
	b.mu.Lock()
	if b.native[key].id == end.Turn {
		delete(b.native, key)
	}
	b.advanceLocked(key, end.At)
	b.mu.Unlock()
	return true, nil
}

// Complete uses an inventory transition when the source has no native boundary, or its end has not arrived.
func (b *Book) Complete(machine, session string, at time.Time) {
	key := [2]string{machine, session}
	b.mu.Lock()
	native := b.native[key]
	delete(b.native, key)
	var completion *time.Time
	if !native.ended {
		completion = b.advanceLocked(key, at)
	}
	b.mu.Unlock()
	b.persist(key, completion)
}

func (b *Book) advanceLocked(key [2]string, at time.Time) *time.Time {
	at = at.UTC().Truncate(time.Microsecond) // PostgreSQL round-trip precision.
	if previous := b.completed[key]; previous != nil && !at.After(*previous) {
		return nil
	}
	b.completed[key] = &at
	return &at
}

func (b *Book) persist(key [2]string, completion *time.Time) bool {
	if completion == nil {
		return false
	}
	if st := b.deps.Completions(); st != nil {
		if err := st.RecordSessionCompletion(context.Background(), key[0], key[1], *completion); err != nil {
			b.deps.Logf("record session completion: %v", err)
		}
	}
	return true
}

// Mark acknowledges one observed completion. A delayed receipt cannot mark a newer turn as read.
// Clients that omit the watermark use the legacy wall-clock receipt.
func (b *Book) Mark(ctx context.Context, machine, session string, completedAt time.Time, view managerstore.SessionView) bool {
	key := [2]string{machine, session}
	b.mu.Lock()
	if !completedAt.IsZero() {
		if current := b.completed[key]; current == nil || !completedAt.Equal(*current) {
			b.mu.Unlock()
			return false
		}
		view.SeenAt = completedAt
	}
	if !view.SeenAt.After(b.seen[key].SeenAt) {
		b.mu.Unlock()
		return false
	}
	b.seen[key] = view
	b.mu.Unlock()
	if st := b.deps.Views(); st != nil {
		if err := st.MarkSeen(context.WithoutCancel(ctx), machine, session, view); err != nil {
			b.deps.Logf("mark seen: %v", err)
		}
	}
	return true
}

func (b *Book) SeenAt(machine, session string) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seen[[2]string{machine, session}].SeenAt
}

// Decorate attaches watermarks to an owned copy of the inventory.
func (b *Book) Decorate(machine string, list []proto.Session) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range list {
		key := [2]string{machine, list[i].SessionID}
		view := b.seen[key]
		list[i].SeenAt, list[i].CompletedAt = view.SeenAt, b.completed[key]
		list[i].LastReadSeq, list[i].LastReadHistory = view.Seq, view.History
	}
}
