package hub

import (
	"bytes"
	"log"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The hub says when a chat's live stream has started (session_watching_v1), to those that follow it and asked to hear.

func (a *app) follows(t *testing.T, session string, features ...string) {
	t.Helper()
	a.send(t, map[string]any{"type": "client_hello", "platform": "web", "features": features})
	a.send(t, map[string]any{"type": "subscribe", "machine_id": "m1", "session_id": session})
}

func (a *app) heard(session string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, m := range a.msgs {
		if m["type"] == "watching" && m["machine_id"] == "m1" && m["session_id"] == session {
			n++
		}
	}
	return n
}

// Each app that opens a followed chat hears it once: from the watch it caused, or by itself when the watch runs
// already. One that asks again hears it again, and one that did not ask for the message never gets it.
func TestEachSubscriberHearsThatTheStreamRuns(t *testing.T) {
	mh, n, m := watchedHub(t)
	first, second, old := dialApp(t, mh, mh.h.cfg.Token), dialApp(t, mh, mh.h.cfg.Token), dialApp(t, mh, mh.h.cfg.Token)
	first.follows(t, "s1", proto.FeatureSessionWatching)
	eventually(t, 5*time.Second, "the first app told", func() bool { return first.heard("s1") == 1 })
	second.follows(t, "s1", proto.FeatureSessionWatching)
	eventually(t, 5*time.Second, "the second app told", func() bool { return second.heard("s1") == 1 })
	old.follows(t, "s1")
	eventually(t, 5*time.Second, "the older app following", func() bool { return subscribers(m, "s1") == 3 })
	first.follows(t, "s1", proto.FeatureSessionWatching)
	eventually(t, 5*time.Second, "the first app told again", func() bool { return first.heard("s1") == 2 })
	for name, a := range map[string]*app{"second": second, "old": old} {
		a.pongWithin(t, "p-"+name, "at the end")
	}
	if second.heard("s1") != 1 || old.heard("s1") != 0 {
		t.Fatalf("the second app heard it %d times, the older one %d", second.heard("s1"), old.heard("s1"))
	}
	if got := watchCalls(n); !slices.Equal(got, []string{"session.watch"}) {
		t.Fatalf("the node got %v, want one watch", got)
	}
}

// A watch the computer refuses is asked again while anyone follows the chat, a bounded number of times, and giving up
// is in the log. The next subscribe starts over.
func TestARefusedWatchIsAskedAgain(t *testing.T) {
	mh, n, m := watchedHub(t, time.Millisecond, time.Millisecond, time.Millisecond)
	var logMu sync.Mutex
	var logs bytes.Buffer
	mh.h.logger = log.New(lockedWriter{&logMu, &logs}, "", 0)
	gaveUp := func() bool {
		logMu.Lock()
		defer logMu.Unlock()
		return strings.Contains(logs.String(), "session.watch s2: not taken after 3 more tries")
	}
	n.mu.Lock()
	n.failWatch = 2
	n.mu.Unlock()
	a := dialApp(t, mh, mh.h.cfg.Token)
	a.follows(t, "s1", proto.FeatureSessionWatching)
	eventually(t, 5*time.Second, "told once the watch is taken", func() bool { return a.heard("s1") == 1 })
	if got := n.count("session.watch"); got != 3 {
		t.Fatalf("session.watch sent %d times, want 3", got)
	}

	n.mu.Lock()
	n.failWatch, n.calls = 100, nil
	n.mu.Unlock()
	b := dialApp(t, mh, mh.h.cfg.Token)
	b.follows(t, "s2", proto.FeatureSessionWatching)
	eventually(t, 5*time.Second, "the hub giving up", gaveUp)
	time.Sleep(20 * time.Millisecond)
	if got := n.count("session.watch"); got != 4 || b.heard("s2") != 0 {
		t.Fatalf("session.watch sent %d times, want 4; the app heard it %d times", got, b.heard("s2"))
	}
	n.mu.Lock()
	n.failWatch = 0
	n.mu.Unlock()
	b.follows(t, "s2", proto.FeatureSessionWatching)
	eventually(t, 5*time.Second, "told after subscribing again", func() bool { return b.heard("s2") == 1 })
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.watchRetry) != 0 {
		t.Fatalf("retries left: %v", m.watchRetry)
	}
}

// Nobody follows the chat any more: its refused watch is not asked again.
func TestARefusedWatchIsLeftWhenTheChatCloses(t *testing.T) {
	mh, n, m := watchedHub(t, 50*time.Millisecond)
	n.mu.Lock()
	n.failWatch = 1
	n.mu.Unlock()
	a := dialApp(t, mh, mh.h.cfg.Token)
	a.follows(t, "s1", proto.FeatureSessionWatching)
	eventually(t, 5*time.Second, "the refused watch", func() bool { return n.count("session.watch") == 1 })
	a.send(t, map[string]any{"type": "unsubscribe", "machine_id": "m1", "session_id": "s1"})
	waitWatchStateGone(t, m, "s1")
	time.Sleep(100 * time.Millisecond)
	if got := n.count("session.watch"); got != 1 {
		t.Fatalf("session.watch sent %d times after the app left", got)
	}
}
