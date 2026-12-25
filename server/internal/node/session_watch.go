package node

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// watch adapts the transcript, status line or native feed to the shared session watch pump.
type watch struct {
	ctx       context.Context
	id        string
	f         *transcript.File
	n         *Node
	reading   atomic.Bool
	live      liveWatch
	dbHistory bool
	liveEvery int
	agy       *agyWatch
}

type sessionClock struct{}

func (sessionClock) Now() time.Time { return time.Now() }

func (sessionClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func (sessionClock) Ticker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

const followEvery = 4

// watchFor is watch for the hub connection that owns parent: the transcript loop ends with that connection, so a
// resident node that opens a new Node per reconnect is not left with a reader per watch from the one before.
func (n *Node) watchFor(parent context.Context, id string, since int) error {
	f, err := n.file(id)
	if err != nil {
		if !n.knownSession(id) {
			return err
		}
		// A session that just started has no transcript until claude writes its first line: watch once it exists,
		// sending everything written before the watch began. A pending watch is canceled by unwatch.
		n.sessionDomain().WaitForTranscript(parent, id, func(ctx context.Context) bool {
			f, err := n.file(id)
			if err != nil {
				return false
			}
			unlock := n.pushLock(id)
			if _, err := f.Refresh(); err == nil {
				since = sessions.CatchUp(id, f, since, n.pushItems)
			}
			unlock()
			// An unwatch before this callback ends also cancels the watch it installs.
			_ = n.watchFor(ctx, id, since)
			return true
		})
		return nil
	}
	_, dbHistory := n.codexSource(id)
	_, _, sub := splitSubagent(id)
	w, err := n.sessionDomain().OpenWatch(parent, id, sub, func(ctx context.Context) sessions.WatchFeed {
		return &watch{ctx: ctx, id: id, f: f, n: n, dbHistory: dbHistory, liveEvery: liveTicks()}
	})
	if w == nil {
		return err
	}

	// Catch up on lines appended after the hub's last seen seq, then stream. Without a seq (the hub has not seen this
	// session since it started) the lines this Refresh appends still go out — the watch pump only pushes what
	// later Refreshes find — unless it is the first read of the file: that is the whole history, the subscriber's backlog.
	unlock := n.pushLock(id)
	readBefore := f.LastSeq() > 0
	if fresh, span, err := f.RefreshSpan(); err == nil {
		if since > 0 {
			sessions.CatchUp(id, f, since, n.pushItems)
		} else if readBefore && span.To > span.From {
			n.pushItems(id, fresh, span)
		}
	}
	unlock()
	w.Arm()
	return nil
}

func (n *Node) pushItems(id string, items []proto.Item, span transcript.Span) {
	if n.peer == nil {
		return
	}
	n.mu.Lock()
	f := n.files[id]
	n.mu.Unlock()
	agentUsage(f, items) // finished subagents' results carry what they used (agent_usage.go)
	items = n.echoed(id, f, items)
	n.ttft.annotate(id, items, true)
	_ = n.peer.Notify("session.items", withSpan(map[string]any{"session_id": id, "items": nonNil(items)}, span, true))
}

func (n *Node) pushLock(id string) (unlock func()) { return n.sessionDomain().PushLock(id) }

func (n *Node) unwatch(id string) { n.sessionDomain().Unwatch(id) }

// refresh parses new transcript lines and pushes them to the hub when the session is watched — also when the new
// lines hold no items (titles, modes): the batch still tells clients they have everything up to its to_seq, so the
// next one does not look like it skipped something.
func (n *Node) refresh(id string, f *transcript.File) error {
	return n.refreshRead(id, f.RefreshSpan)
}

func (n *Node) refreshExport(id string, f *transcript.File) error {
	return n.refreshRead(id, f.RefreshExportSpan)
}

func (n *Node) refreshRead(id string, read func() ([]proto.Item, transcript.Span, error)) error {
	defer n.pushLock(id)()
	fresh, span, err := read()
	if err != nil || span.To == span.From {
		return err
	}
	if n.lifecycle != nil {
		hooks, _ := n.hooks.get(id)
		_, codex := n.codexSource(id)
		if err := n.lifecycle.Transcript(id, fresh, span, hooks.seen(), codex); err != nil {
			n.logger.Printf("lifecycle transcript: %v", err)
		}
	}
	if n.sessionDomain().Watched(id) {
		n.pushItems(id, fresh, span)
	}
	return nil
}

// Tick reads only a changed transcript. Every fourth tick it follows the path the inventory reads.
func (w *watch) Tick(tick int) {
	n := w.n
	if w.agy != nil {
		if !w.agy.native.Load() && tick%8 == 0 && w.reading.CompareAndSwap(false, true) {
			go func() {
				defer w.reading.Store(false)
				n.armAgyWatch(w)
			}()
		}
		return
	}
	if tick%w.liveEvery == 0 {
		n.pumpLive(w) // claudestatus.go
	}
	if w.reading.Load() { // still reading: this tick is skipped, as a busy ticker's was
		return
	}
	// The path is cached: a lookup and a stat, a search at most every 30 s. A file being read (Changed says true without
	// waiting for it) is followed in the goroutine that reads it, so the pump never waits for another's parse.
	follow := tick%followEvery == 0
	// A Codex rollout disappearing can require a new projection.
	refreshHistory := follow && w.dbHistory
	if !w.f.Changed() && !refreshHistory {
		if !follow || !n.followCopy(w.id, w.f) {
			return // at rest
		}
		follow = false // moved: what the new path has is read below
	}
	w.reading.Store(true)
	go func() {
		defer w.reading.Store(false)
		if refreshHistory {
			n.indexedCodexFile(w.id)
		}
		if follow {
			n.followCopy(w.id, w.f)
		}
		_ = n.refresh(w.id, w.f)
	}()
}

func (w *watch) End() { w.n.endLive(w) }

// watch keeps a session's transcript streaming to the hub. Outside of a hub connection (tests that drive the method
// directly) there is nothing to end it but session.unwatch; Serve's calls go through watchFor, so the stream stops
// when its connection does.
func (n *Node) watch(id string, since int) error {
	return n.watchFor(context.Background(), id, since)
}
