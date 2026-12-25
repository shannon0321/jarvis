package node

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	claudeterminal "github.com/shannon0321/jarvis/server/internal/node/harness/claude/terminal"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// liveEvery is how often a watched, working Claude's status line is read (in whole ticks of the watch pump,
// session_watch.go); liveReadTimeout bounds one read.
var (
	liveEvery       = time.Second
	liveReadTimeout = 3 * time.Second
)

// liveLines is how much of the visible screen is read: the status line sits right above the input box at the bottom.
const liveLines = 60

// liveTicks is liveEvery in ticks of the watch pump (at least one).
func liveTicks() int { return max(1, int(liveEvery/sessions.WatchInterval)) }

// liveWatch is a watch's status line: whether a read is under way, and what went out last.
type liveWatch struct {
	reading atomic.Bool // a read is under way: the pump does not start another
	mu      sync.Mutex  // orders the pushes, so a read that ends after the watch did sends nothing
	last    *proto.SessionLive
	ended   bool
}

// pumpLive is a watch's status line, read once every liveTicks ticks of the pump: about once a second while the agent
// works, pushed as session.live only when it changed (At aside), and live: null once the turn stops or the line goes
// (when something was sent; endLive sends it when the watch ends). The read runs in a goroutine of its own, one at a
// time per watch, so a slow screen read holds up neither the transcript nor another session; an agent at rest with
// nothing out costs no goroutine.
func (n *Node) pumpLive(w *watch) {
	lw := &w.live
	if lw.reading.Load() {
		return // the last read is still under way: this one is skipped, as a busy ticker's was
	}
	pane := n.livePane(w.id)
	if pane == "" {
		lw.mu.Lock()
		shown := lw.last != nil
		lw.mu.Unlock()
		if !shown {
			return
		}
	}
	lw.reading.Store(true)
	go func() {
		defer lw.reading.Store(false)
		var l *proto.SessionLive
		if pane != "" {
			var ok bool
			if l, ok = n.readLive(w.ctx, pane); !ok {
				return
			}
		}
		n.setLive(w, l)
	}()
}

// setLive pushes l as the watch's status line, unless it is the one that went out last (At aside) or the watch ended.
func (n *Node) setLive(w *watch, l *proto.SessionLive) {
	lw := &w.live
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if l != nil && l.RetryError != "" && lw.last != nil {
		// The retry banner has no counters of its own. Keep the last ordinary metrics while it is on screen;
		// current thinking is different state and is not carried over.
		previous := *lw.last
		if l.Verb == "" {
			l.Verb = previous.Verb
		}
		if l.ElapsedS == 0 {
			l.ElapsedS = previous.ElapsedS
		}
		if l.TokensDown == 0 {
			l.TokensDown = previous.TokensDown
		}
		if l.ThoughtS == 0 {
			l.ThoughtS = previous.ThoughtS
		}
	}
	if lw.ended || sameLive(l, lw.last) {
		return
	}
	lw.last = l
	n.pushLive(w.id, l)
}

// endLive: the watch ended (session.unwatch, or its connection closed). A line that went out ends with null.
func (n *Node) endLive(w *watch) {
	lw := &w.live
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.ended = true
	if lw.last != nil {
		lw.last = nil
		n.pushLive(w.id, nil)
	}
}

func (n *Node) pushLive(id string, l *proto.SessionLive) {
	if n.peer != nil {
		n.tell(&n.liveText, "session.live", map[string]any{"session_id": id, "live": l}, nil)
	}
}

// liveHosts are the hosts whose screens readLive reads (#3904). botmux has no screen of its own.
var liveHosts = map[string]bool{host.Herdr: true}

// livePane is the pane whose status line is read for session id: "" when it is not a working Claude on a screen
// readLive can read (then the line is null).
func (n *Node) livePane(id string) string {
	a, found := n.agent(id)
	if !found || a.Agent != "claude" || a.AgentStatus != proto.StatusWorking || a.PaneID == "" ||
		!liveHosts[n.hosts.Ref(a.PaneID).Kind] || n.isAssistantSession(id) {
		return ""
	}
	return a.PaneID
}

// readLive is the status line on pane now: nil when it shows none; ok is false when the screen could not be read (keep
// what was sent; a failing read is not logged, it would be every second).
func (n *Node) readLive(ctx context.Context, pane string) (*proto.SessionLive, bool) {
	rctx, cancel := context.WithTimeout(ctx, liveReadTimeout)
	defer cancel()
	text, err := n.readPane(rctx, pane, "visible", liveLines)
	if err != nil {
		return nil, false
	}
	l, ok := claudeterminal.ParseStatus(text)
	if !ok {
		return nil, true
	}
	l.At = time.Now().UTC().Format(time.RFC3339)
	return &l, true
}

// sameLive compares two status lines without when they were read.
func sameLive(a, b *proto.SessionLive) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.At, y.At = "", ""
	return x == y
}

// backgroundWaits supplies the live process identity from the host inventory.
func (n *Node) backgroundWaits(s *proto.Session) bool {
	return n.bgWait.Waits(s, func() map[string]int {
		out := map[string]int{}
		for _, c := range n.liveClaudes() {
			if c.SessionID != "" {
				out[c.SessionID] = c.pid
			}
		}
		return out
	})
}
