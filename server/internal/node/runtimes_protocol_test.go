package node

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func listedRuntime(t *testing.T, n *Node, id string) (*fakeRuntime, *runtimeConn) {
	t.Helper()
	rt := dialRuntime(t, n, dshHello())
	if err := rt.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": id}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "runtime listed", func() bool { return n.runtimes.ownerOf(id) != nil })
	return rt, n.runtimes.ownerOf(id)
}

func TestRuntimeSessionPublishesCoalesce(t *testing.T) {
	n, hub := runtimeNode(t)
	_, h := listedRuntime(t, n, "coalesce")
	waitFor(t, "initial list", func() bool { return len(hub.lastList()) > 0 })
	waitFor(t, "initial build finished", func() bool {
		building, _, _ := n.listPush.State()
		return !building
	})
	_, _, before := n.listPush.State()
	offlineCache.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 20 {
			raw := json.RawMessage(fmt.Sprintf(`{"sessions":[{"session_id":"coalesce","title":"title-%d"}]}`, i))
			n.runtimeHost.event(h, "runtime.sessions", raw)
		}
	}()
	returned := false
	select {
	case <-done:
		returned = true
	case <-time.After(time.Second):
	}
	offlineCache.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("session events did not finish")
	}
	if !returned {
		t.Fatal("runtime.sessions blocked on session list construction")
	}
	waitFor(t, "latest list", func() bool {
		for _, s := range hub.lastList() {
			if s.SessionID == "coalesce" && s.Title == "title-19" {
				return true
			}
		}
		return false
	})
	waitFor(t, "coalesced builds finished", func() bool {
		building, _, _ := n.listPush.State()
		return !building
	})
	_, _, pushed := n.listPush.State()
	builds := pushed - before
	if builds != 2 {
		t.Fatalf("burst built %d lists, want 2", builds)
	}
}

func TestRuntimeSessionPublishWaitsForBotmuxConfig(t *testing.T) {
	old := botmuxBin
	botmuxBin = func() string { return "/opt/botmux/bin/botmux" }
	t.Cleanup(func() { botmuxBin = old })
	w := &wireRec{}
	n, _ := runtimeNodeTapped(t, nil, w)
	_, h := listedRuntime(t, n, "configured")
	waitFor(t, "initial runtime build", func() bool {
		building, _, pushed := n.listPush.State()
		return pushed > 0 && !building
	})
	if got := len(w.changed()); got != 0 {
		t.Fatalf("published %d incomplete lists before botmux configuration", got)
	}
	configureNode(t, n, map[string]any{"botmux": false})
	n.runtimeHost.event(h, "runtime.sessions", json.RawMessage(`{"sessions":[{"session_id":"configured","title":"ready"}]}`))
	waitFor(t, "configured runtime list", func() bool { return len(w.changed()) > 0 })
	waitFor(t, "configured build finished", func() bool {
		building, _, _ := n.listPush.State()
		return !building
	})
}

func TestRuntimeSessionPublishUsesRevs(t *testing.T) {
	w := &wireRec{}
	n, _ := runtimeNodeTapped(t, nil, w)
	_, h := listedRuntime(t, n, "revision")
	waitFor(t, "initial runtime build", func() bool {
		building, _, pushed := n.listPush.State()
		return pushed > 0 && !building
	})
	before := len(w.changed())
	n.runtimeHost.event(h, "runtime.sessions", json.RawMessage(`{"sessions":[{"session_id":"revision","rev":5}]}`))
	waitFor(t, "revision build finished", func() bool {
		building, _, _ := n.listPush.State()
		return !building
	})
	if got := len(w.changed()); got != before {
		t.Fatalf("revision-only update sent a full list: %d -> %d", before, got)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, line := range w.lines {
		var msg struct {
			Event  string `json:"event"`
			Params struct {
				Revs map[string]int64 `json:"revs"`
			} `json:"params"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Event == "sessions.revs" && msg.Params.Revs["revision"] == 5 {
			return
		}
	}
	t.Fatal("revision-only update did not send sessions.revs")
}

func TestRuntimePublishSharesNotifyQueue(t *testing.T) {
	w := &wireRec{}
	n, _ := runtimeNodeTapped(t, nil, w)
	_, h := listedRuntime(t, n, "mixed")
	waitFor(t, "initial runtime build", func() bool {
		building, _, pushed := n.listPush.State()
		return pushed > 0 && !building
	})
	before := len(w.changed())
	offlineCache.Lock()
	n.publishSessionsSoon()
	n.runtimeHost.event(h, "runtime.sessions", json.RawMessage(`{"sessions":[{"session_id":"mixed","rev":5}]}`))
	n.notifySessionsSoon()
	done := n.publishSessionsSoon()
	offlineCache.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("mixed list requests did not finish")
	}
	if got := len(w.changed()); got != before+1 {
		t.Fatalf("full-list notification lost behind runtime revisions: %d -> %d", before, got)
	}
	building, _, pushed := n.listPush.State()
	if pushed != 3 || building {
		t.Fatalf("mixed requests built %d lists, building=%v", pushed, building)
	}
}

func TestRuntimeLatestFoldKeepsCurrentNarration(t *testing.T) {
	n, _ := runtimeNode(t)
	rt, _ := listedRuntime(t, n, "fold")
	items := []proto.Item{
		{ID: "u", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Build it"},
		{ID: "t1", Seq: 2, Role: "assistant", Kind: proto.KindThinking, Text: "First"},
		{ID: "t2", Seq: 3, Role: "assistant", Kind: proto.KindThinking, Text: "Second"},
		{ID: "t3", Seq: 4, Role: "assistant", Kind: proto.KindThinking, Text: "Third"},
		{ID: "n", Seq: 5, Role: "assistant", Kind: proto.KindText, Narration: true, Text: "Still working"},
	}
	rt.mu.Lock()
	rt.answer = func(method string, params json.RawMessage) (any, error) {
		var p struct {
			Through int `json:"through_seq"`
		}
		_ = json.Unmarshal(params, &p)
		if p.Through == 4 {
			return map[string]any{"items": items[1:4], "more": false}, nil
		}
		return map[string]any{"items": items, "history": "h", "to_seq": 5}, nil
	}
	rt.mu.Unlock()
	for _, before := range []int{0, 10} {
		t.Run(fmt.Sprintf("before_%d", before), func(t *testing.T) {
			raw, err := nodeCall(t, n, "session.items", map[string]any{"session_id": "fold", "fold_work": true, "before_seq": before})
			if err != nil {
				t.Fatal(err)
			}
			var page struct {
				Items   []proto.Item `json:"items"`
				History string       `json:"history"`
				ToSeq   int          `json:"to_seq"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				t.Fatal(err)
			}
			narration, folds := 0, 0
			for _, it := range page.Items {
				if it.Narration {
					narration++
				}
				if it.Kind == proto.KindFold {
					folds++
				}
			}
			if narration != 1 || folds != 1 || page.History != "h" || page.ToSeq != 5 {
				t.Fatalf("folded page = %s; want the narration in the open, one fold and preserved span", raw)
			}
		})
	}
	raw, err := nodeCall(t, n, "session.items", map[string]any{
		"session_id": "fold", "fold_work": true, "fold_range": true, "from_seq": 2, "through_seq": 4,
		"from_id": "t1", "through_id": "t3",
	})
	if err != nil {
		t.Fatal(err)
	}
	var rangePage struct {
		Items       []proto.Item `json:"items"`
		FoldedRange bool         `json:"folded_range"`
		FromSeq     int          `json:"from_seq"`
		ToSeq       int          `json:"to_seq"`
	}
	if err := json.Unmarshal(raw, &rangePage); err != nil || !rangePage.FoldedRange ||
		rangePage.FromSeq != 2 || rangePage.ToSeq != 4 || len(rangePage.Items) != 1 ||
		rangePage.Items[0].ID != "fold:t1" || rangePage.Items[0].Fold.ThroughID != "t3" {
		t.Fatalf("runtime folded range = %s (%v)", raw, err)
	}
}

func TestRuntimeDeltaWaitsForPendingDelta(t *testing.T) {
	n, hub := runtimeNode(t)
	_, h := listedRuntime(t, n, "delta")
	n.deltaMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.runtimeEvent(h, "session.delta", json.RawMessage(`{"session_id":"delta","text":"current"}`))
	}()
	early := false
	select {
	case <-done:
		early = true
	case <-time.After(100 * time.Millisecond):
	}
	n.deltaMu.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("delta did not finish")
	}
	if early {
		t.Fatal("runtime delta bypassed a pending delta")
	}
	waitFor(t, "delta forwarded", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.deltas) == 1
	})
}

func TestRuntimeWatchHistoryLifecycle(t *testing.T) {
	for _, action := range []string{"unwatch", "reset", "unwatched"} {
		t.Run(action, func(t *testing.T) {
			n, _ := runtimeNode(t)
			_, h := listedRuntime(t, n, "lifecycle")
			push := func(seq int) {
				n.runtimeEvent(h, "session.items", json.RawMessage(fmt.Sprintf(`{"session_id":"lifecycle","history":"h","to_seq":%d,"items":[]}`, seq)))
			}
			if action != "unwatched" {
				n.runtimes.watch(h, "lifecycle", 20, "", nil)
			}
			push(20)
			switch action {
			case "unwatch":
				n.runtimes.unwatch("lifecycle")
			case "reset":
				n.runtimes.resetWatches()
			}
			n.runtimes.watch(h, "lifecycle", 20, "", nil)
			push(5)
			if got := n.runtimes.lastPushed("lifecycle"); got != 5 {
				t.Fatalf("new watch retained old history after %s: cursor %d, want 5", action, got)
			}
		})
	}
}
