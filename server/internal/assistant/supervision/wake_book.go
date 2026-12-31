package supervision

import (
	"context"
	"maps"
	"strings"
	"sync"
	"time"
)

// WakeMark records that the wake Key about a to-do was told, or kept in the durable relay queue, to Target.
type WakeMark struct {
	Key    string    `json:"key"`
	Target string    `json:"target,omitempty"`
	At     time.Time `json:"at"`
	Count  int       `json:"count,omitempty"` // wakes told for Key's set; absent on marks written before they were counted
}

// WakeStore is the settings table the marks live in.
type WakeStore interface {
	Setting(ctx context.Context, key string, v any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

// WakeBook remembers, across restarts, which wake of one kind each open to-do had, so that a sweep raises no wake twice.
// Setting names where the marks are kept. Store may be nil, or return nil: the marks then live in memory only.
type WakeBook struct {
	Setting string
	Store   func() WakeStore
	Now     func() time.Time
	Logf    func(string, ...any)

	mu     sync.Mutex
	loaded bool
	marks  map[string]WakeMark
}

func (b *WakeBook) store() WakeStore {
	if b.Store == nil {
		return nil
	}
	return b.Store()
}

// load reads the marks once; b.mu is held.
func (b *WakeBook) load(ctx context.Context) error {
	if b.loaded {
		return nil
	}
	if st := b.store(); st != nil {
		loaded := map[string]WakeMark{}
		if _, err := st.Setting(ctx, b.Setting, &loaded); err != nil {
			return err
		}
		b.marks = loaded
	}
	b.loaded = true
	return nil
}

// change saves the marks as edit leaves them, when it changed any.
func (b *WakeBook) change(ctx context.Context, edit func(map[string]WakeMark) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	err := b.load(ctx)
	if err == nil {
		next := maps.Clone(b.marks)
		if next == nil {
			next = map[string]WakeMark{}
		}
		if !edit(next) {
			return
		}
		if st := b.store(); st != nil {
			err = st.PutSetting(ctx, b.Setting, next)
		}
		if err == nil {
			b.marks = next
			return
		}
	}
	b.Logf("supervise: %s: %v", b.Setting, err)
}

// Of is the mark kept for to-do id, nil when it has none.
func (b *WakeBook) Of(ctx context.Context, id string) (*WakeMark, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.load(ctx); err != nil {
		return nil, err
	}
	if m, ok := b.marks[id]; ok {
		return &m, nil
	}
	return nil, nil
}

const handoverAttempt = "handover:"

// HandoverKey names the first wake to a successor for the same set.
func (m WakeMark) HandoverKey(to string) string {
	set, _, _ := strings.Cut(m.Key, "#")
	return set + "#" + handoverAttempt + to
}

// Told starts a fresh count on explicit handover. A missing target on a
// persisted receipt does not tell us whether the recipient changed.
func (b *WakeBook) Told(ctx context.Context, g Signal) {
	b.change(ctx, func(marks map[string]WakeMark) bool {
		cur, ok := marks[g.Todo]
		if ok && cur.Key == g.Key {
			return false
		}
		previous, _, _ := strings.Cut(cur.Key, "#")
		set, attempt, _ := strings.Cut(g.Key, "#")
		count := 1
		if previous == set && !strings.HasPrefix(attempt, handoverAttempt) {
			count += cur.Count
		}
		marks[g.Todo] = WakeMark{Key: g.Key, Target: g.To, At: b.Now().UTC(), Count: count}
		return true
	})
}

// Forget drops the marks of the to-dos gone says so of.
func (b *WakeBook) Forget(ctx context.Context, gone func(id string) bool) {
	b.change(ctx, func(marks map[string]WakeMark) bool {
		before := len(marks)
		maps.DeleteFunc(marks, func(id string, _ WakeMark) bool { return gone(id) })
		return len(marks) != before
	})
}
