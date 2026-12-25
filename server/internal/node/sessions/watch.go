package sessions

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/keylock"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const WatchInterval = 250 * time.Millisecond
const maxSubagentWatches = 16

// WatchClock schedules transcript scans independently of source-native I/O.
type WatchClock interface {
	After(time.Duration) <-chan time.Time
	Ticker(time.Duration) (<-chan time.Time, func())
}

// WatchFeed is the source-specific reading and disconnect behavior for a single watch.
type WatchFeed interface {
	Tick(int)
	End()
}

type Watch struct {
	id       string
	ctx      context.Context
	cancel   context.CancelFunc
	subagent bool
	feed     WatchFeed
	armed    atomic.Bool
	ticks    int
}

func (w *Watch) Arm() { w.armed.Store(true) }

type watchRegistry struct {
	mu      *sync.Mutex // shared with the node's file cache so registration and eviction stay atomic
	evict   func()      // called under mu after a watch is removed
	clock   WatchClock
	active  map[string]*Watch
	pending map[string]*pendingWatch
	pumping bool
	pushes  keylock.Map[string]
}

type pendingWatch struct{ cancel context.CancelFunc }

// OpenWatch registers a feed before its initial read. The caller arms it when its backlog is sent.
func (d *Domain) OpenWatch(parent context.Context, id string, subagent bool, setup func(context.Context) WatchFeed) (*Watch, error) {
	r := &d.watches
	r.mu.Lock()
	if r.active[id] != nil {
		r.mu.Unlock()
		return nil, nil
	}
	if subagent {
		count := 0
		for _, w := range r.active {
			if w.subagent {
				count++
			}
		}
		if count >= maxSubagentWatches {
			r.mu.Unlock()
			return nil, fmt.Errorf("too many subagent conversations followed (%d): close one first", maxSubagentWatches)
		}
	}
	ctx, cancel := context.WithCancel(parent)
	w := &Watch{id: id, ctx: ctx, cancel: cancel, subagent: subagent, feed: setup(ctx)}
	if r.active == nil {
		r.active = make(map[string]*Watch)
	}
	r.active[id] = w
	if !r.pumping {
		r.pumping = true
		go r.pump()
	}
	r.mu.Unlock()
	context.AfterFunc(ctx, func() {
		r.mu.Lock()
		if r.active[id] == w {
			delete(r.active, id)
			r.evict()
		}
		r.mu.Unlock()
		w.feed.End()
	})
	return w, nil
}

// WaitForTranscript reserves a missing transcript's watch. The pending reservation is canceled by Unwatch.
func (d *Domain) WaitForTranscript(parent context.Context, id string, attach func(context.Context) bool) {
	r := &d.watches
	r.mu.Lock()
	if r.active[id] != nil || r.pending[id] != nil {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	wait := &pendingWatch{cancel: cancel}
	if r.pending == nil {
		r.pending = make(map[string]*pendingWatch)
	}
	r.pending[id] = wait
	r.mu.Unlock()
	go func() {
		defer func() {
			r.mu.Lock()
			if r.pending[id] == wait {
				delete(r.pending, id)
			}
			r.mu.Unlock()
		}()
		for range 120 {
			select {
			case <-ctx.Done():
				return
			case <-r.clock.After(500 * time.Millisecond):
			}
			if attach(ctx) {
				return
			}
		}
		cancel()
	}()
}

func (d *Domain) Unwatch(id string) {
	r := &d.watches
	r.mu.Lock()
	w, pending := r.active[id], r.pending[id]
	delete(r.active, id)
	r.evict()
	delete(r.pending, id)
	r.mu.Unlock()
	if w != nil {
		w.cancel()
	}
	if pending != nil {
		pending.cancel()
	}
}

func (d *Domain) Watched(id string) bool {
	r := &d.watches
	r.mu.Lock()
	defer r.mu.Unlock()
	return d.WatchedLocked(id)
}

// WatchedLocked reads membership while the caller holds the shared file-cache lock.
func (d *Domain) WatchedLocked(id string) bool { return d.watches.active[id] != nil }

func (d *Domain) Feed(id string) WatchFeed {
	r := &d.watches
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.active[id]; w != nil {
		return w.feed
	}
	return nil
}

// PushLock orders each session's transcript read and subsequent pushes. It returns the unlock.
func (d *Domain) PushLock(id string) func() { return d.watches.pushes.Lock(id) }

func (r *watchRegistry) pump() {
	ticks, stop := r.clock.Ticker(WatchInterval)
	defer stop()
	var watches []*Watch
	for range ticks {
		r.mu.Lock()
		if len(r.active) == 0 {
			r.pumping = false
			r.mu.Unlock()
			return
		}
		for _, w := range r.active {
			watches = append(watches, w)
		}
		r.mu.Unlock()
		for _, w := range watches {
			if w.armed.Load() && w.ctx.Err() == nil {
				w.ticks++
				w.feed.Tick(w.ticks)
			}
		}
		clear(watches)
		watches = watches[:0]
	}
}

// CatchUp sends every transcript item after since in bounded pages.
func CatchUp(id string, file *transcript.File, since int, push func(string, []proto.Item, transcript.Span)) int {
	for {
		items, more, span := file.After(since, 500)
		push(id, file.WithImages(items), span)
		since = span.To
		if !more {
			return since
		}
	}
}
