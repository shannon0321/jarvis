// Package agentqueue keeps the follow-up tasks handed to an Agent that is still on another one, first in, first out
// per Agent and across manager restarts. The assistant hands each on once its Agent is free.
package agentqueue

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Key is the setting that holds the queue.
const Key = "assistant.agent_queue"

// Store is where the queue is kept.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

// Agent is the Agent a task waits for.
type Agent struct {
	Machine string          `json:"machine_id"`
	Session proto.SessionID `json:"session_id"`
}

// Entry is one queued task: the to-do that holds it and the hand-off to replay, as its caller wrote it.
type Entry struct {
	TodoID string          `json:"todo_id"`
	Agent  Agent           `json:"agent"`
	Behind string          `json:"behind"` // the to-do it waited behind when queued
	At     time.Time       `json:"at"`
	Send   json.RawMessage `json:"send"`
}

// Queue is the queued tasks in arrival order. An Agent's head is claimed while it is being handed on, so that two
// passes never hand one task, or two tasks of one Agent, on at once.
type Queue struct {
	mu      sync.Mutex
	store   func() Store // nil, or returning nil: kept in memory only
	now     func() time.Time
	entries []Entry
	loaded  bool
	pending map[string]bool      // durable entries whose local activation is still in progress
	claimed map[Agent]string     // the Agents with a claimed head → its to-do
	away    map[string]time.Time // since when each waiting task's computer was found away
}

// New is an empty queue over store, stamping entries with now.
func New(store func() Store, now func() time.Time) *Queue {
	return &Queue{store: store, now: now, claimed: map[Agent]string{}, pending: map[string]bool{}, away: map[string]time.Time{}}
}

func (q *Queue) backing() Store {
	if q.store == nil {
		return nil
	}
	return q.store()
}

func (q *Queue) loadLocked(ctx context.Context) error {
	st := q.backing()
	if q.loaded || st == nil {
		q.loaded = true
		return nil
	}
	var kept []Entry
	if _, err := st.Setting(ctx, Key, &kept); err != nil {
		return err
	}
	q.entries, q.loaded = kept, true
	return nil
}

func (q *Queue) saveLocked(ctx context.Context) error {
	st := q.backing()
	if st == nil {
		return nil
	}
	list := q.entries
	if list == nil {
		list = []Entry{}
	}
	return st.PutSetting(ctx, Key, list)
}

// Push appends e, stamped with the time; ahead is how many tasks of its Agent wait before it.
func (q *Queue) Push(ctx context.Context, e Entry) (int, error) {
	return q.PushBeforeDispatch(ctx, e, nil)
}

// PushBeforeDispatch persists e before its local activation. A dispatcher
// cannot claim the entry until activation succeeds. If activation fails,
// restore the old durable queue before releasing it.
func (q *Queue) PushBeforeDispatch(ctx context.Context, e Entry, activate func() error) (int, error) {
	q.mu.Lock()
	if err := q.loadLocked(ctx); err != nil {
		q.mu.Unlock()
		return 0, err
	}
	ahead := q.depthLocked(e.Agent)
	e.At = q.now().UTC()
	q.entries = append(q.entries, e)
	if err := q.saveLocked(ctx); err != nil {
		q.entries = q.entries[:len(q.entries)-1]
		q.mu.Unlock()
		return 0, err
	}
	if activate != nil {
		q.pending[e.TodoID] = true
	}
	q.mu.Unlock()

	if activate != nil {
		err := activate()
		if err != nil {
			_, dropErr := q.Drop(context.WithoutCancel(ctx), e.TodoID)
			err = errors.Join(err, dropErr)
		}
		q.mu.Lock()
		delete(q.pending, e.TodoID)
		q.mu.Unlock()
		if err != nil {
			return 0, err
		}
	}
	return ahead, nil
}

// Last is the newest task waiting for a, a claimed one included; false when none waits.
func (q *Queue) Last(ctx context.Context, a Agent) (Entry, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.loadLocked(ctx); err != nil {
		return Entry{}, false, err
	}
	for i := len(q.entries) - 1; i >= 0; i-- {
		if q.entries[i].Agent == a {
			return q.entries[i], true, nil
		}
	}
	return Entry{}, false, nil
}

// Waiting returns the durable queue in dispatch order.
func (q *Queue) Waiting(ctx context.Context) ([]Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.loadLocked(ctx); err != nil {
		return nil, err
	}
	return slices.Clone(q.entries), nil
}

// Held is a waiting task whose Agent's computer has been away since Since.
type Held struct {
	Entry
	Since time.Time
}

// HeldAway are the waiting tasks whose Agent's computer, by what away says of it now, has been away for wait or longer.
func (q *Queue) HeldAway(ctx context.Context, wait time.Duration, away func(machine string) bool) ([]Held, error) {
	q.mu.Lock()
	if err := q.loadLocked(ctx); err != nil {
		q.mu.Unlock()
		return nil, err
	}
	entries := slices.Clone(q.entries)
	q.mu.Unlock()
	gone := map[string]bool{}
	for _, e := range entries {
		if _, asked := gone[e.Agent.Machine]; !asked {
			gone[e.Agent.Machine] = away(e.Agent.Machine) // outside the lock, as Claim's accept
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	for machine, away := range gone {
		if _, known := q.away[machine]; away && !known {
			q.away[machine] = now
		}
	}
	maps.DeleteFunc(q.away, func(machine string, _ time.Time) bool { return !gone[machine] })
	var held []Held
	for _, e := range entries {
		if since, ok := q.away[e.Agent.Machine]; ok && now.Sub(since) >= wait {
			held = append(held, Held{Entry: e, Since: since})
		}
	}
	return held, nil
}

func (q *Queue) depthLocked(a Agent) int {
	n := 0
	for _, e := range q.entries {
		if e.Agent == a {
			n++
		}
	}
	return n
}

// Claim takes the head of each Agent's queue that accept agrees to and no earlier claim holds, oldest first. Each is
// held until Drop or Release.
func (q *Queue) Claim(ctx context.Context, accept func(Entry) bool) ([]Entry, error) {
	q.mu.Lock()
	heads, seen := []Entry{}, map[Agent]bool{}
	if err := q.loadLocked(ctx); err != nil {
		q.mu.Unlock()
		return nil, err
	}
	for _, e := range q.entries {
		if !seen[e.Agent] && q.claimed[e.Agent] == "" && !q.pending[e.TodoID] {
			heads = append(heads, e)
		}
		seen[e.Agent] = true
	}
	q.mu.Unlock()
	var out []Entry
	for _, e := range heads {
		if !accept(e) { // outside the lock: it reads the to-dos and the Agent's computer
			continue
		}
		q.mu.Lock()
		// Another pass may have claimed or dropped it while accept ran.
		if i := slices.IndexFunc(q.entries, func(x Entry) bool { return x.Agent == e.Agent }); i >= 0 && q.entries[i].TodoID == e.TodoID && q.claimed[e.Agent] == "" {
			q.claimed[e.Agent] = e.TodoID
			out = append(out, e)
		}
		q.mu.Unlock()
	}
	return out, nil
}

// Release gives a claimed entry back to the head of its Agent's queue, to be tried again.
func (q *Queue) Release(e Entry) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.claimed[e.Agent] == e.TodoID {
		delete(q.claimed, e.Agent)
	}
}

// Drop removes the entry of to-do todoID, releasing its claim; false when there is none.
func (q *Queue) Drop(ctx context.Context, todoID string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.loadLocked(ctx); err != nil {
		return false, err
	}
	i := slices.IndexFunc(q.entries, func(e Entry) bool { return e.TodoID == todoID })
	if i < 0 {
		return false, nil
	}
	if a := q.entries[i].Agent; q.claimed[a] == todoID {
		delete(q.claimed, a)
	}
	q.entries = slices.Delete(q.entries, i, i+1)
	return true, q.saveLocked(ctx)
}

// Prune drops every unclaimed entry gone reports (a claimed one is its dispatcher's to drop). gone is called with the
// lock held and must not call back into the queue.
func (q *Queue) Prune(ctx context.Context, gone func(Entry) bool) ([]Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := q.loadLocked(ctx); err != nil {
		return nil, err
	}
	var dropped []Entry
	q.entries = slices.DeleteFunc(q.entries, func(e Entry) bool {
		if q.claimed[e.Agent] == e.TodoID || q.pending[e.TodoID] || !gone(e) {
			return false
		}
		dropped = append(dropped, e)
		return true
	})
	if len(dropped) == 0 {
		return nil, nil
	}
	return dropped, q.saveLocked(ctx)
}
