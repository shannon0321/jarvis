package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

// changedTo reports whether an inbox.changed announcement for id went out.
func changedTo(h *inboxHub, id string) bool {
	for _, c := range h.in.changes() {
		for _, x := range c.Items {
			if x.ID == id {
				return true
			}
		}
	}
	return false
}

// stateOf is the item's stored form, under the inbox lock.
func stateOf(h *inboxHub, it *InboxItem) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(itemState(it))
}

// Every pass that writes inbox rows (#4366): with the store down the item gets back what its row holds (chain,
// handling, suggestion and filing included), no change event goes out, and the next pass converges once the store is
// back. The start is the exception: its conversation is live on a machine.
func TestInboxSaveFailureRollback(t *testing.T) {
	ctx := context.Background()
	t.Run("triage", func(t *testing.T) {
		h, st := newBulkFailHub(t)
		it := actionItem("a", time.Now())
		it.Kind = KindGroup
		it.Tier, it.TriagedAt, it.Read = "", "", true // read elsewhere: rule triage files FYI, and a failed save reopens it
		h.items["a"] = it
		before := stateOf(h, it)
		st.failAll = true
		h.triageInbox(ctx)
		if stateOf(h, it) != before || !it.open() || it.TriagedAt != "" || st.hasRow("a") || changedTo(h, "a") {
			t.Fatalf("the failed triage stuck: %+v", it)
		}
		st.failAll = false
		h.triageInbox(ctx)
		if it.open() || !st.hasRow("a") {
			t.Fatalf("the next pass did not converge: open=%v", it.open())
		}
	})
	t.Run("group keeps its events", func(t *testing.T) {
		// The batch is spent once its events are written: undone, they would never come back (and a connector with
		// meta would get stale meta). Memory keeps them; the row catches up at their next save.
		h, st := newBulkFailHub(t)
		now := time.Now()
		old := &InboxItem{ID: "example:th#m1", Source: "example", Kind: KindGroup, Tier: TierFYI, Last: "m0",
			TriagedAt: "m0", UpdatedAt: now, Context: "(m1)", Group: &InboxGroup{Connector: "example", Thread: "th"}}
		h.items[old.ID] = old
		c := assistantwire.InboxSource{ID: "example", Name: "Example"}
		thing := connector.InboxThing{Kind: KindGroup, Thread: "th", At: now, Last: "batch",
			Group: &connector.ThingGroup{New: []string{"m1", "m2"}}, Context: "(m1)\n(m2)"}
		plan := &Grouping{Model: true, Events: []Assignment{
			{Existing: "example:th#m1", Messages: []string{"m1"}, Title: "T1", Tier: TierFYI, Reason: "r"},
			{Messages: []string{"m2"}, Title: "T2", Tier: TierFYI, Reason: "r"},
		}}
		st.failAll = true
		h.WriteGrouping(ctx, c, thing, plan)
		if h.items["example:th#m2"] == nil || old.Last != "batch" || st.hasRow("example:th#m1") {
			t.Fatalf("the events were undone: m2=%v old.Last=%q", h.items["example:th#m2"], old.Last)
		}
		st.failAll = false
		h.saveInbox(ctx, []*InboxItem{old})
		if !st.hasRow("example:th#m1") {
			t.Fatal("the next save did not catch the row up")
		}
	})
	t.Run("group racing a dismiss", func(t *testing.T) {
		h, st := newBulkFailHub(t)
		now := time.Now()
		id := "example:th#m1"
		old := &InboxItem{ID: id, Source: "example", Kind: KindGroup, Tier: TierFYI, Last: "m0",
			TriagedAt: "m0", UpdatedAt: now, Context: "(m1)", Group: &InboxGroup{Connector: "example", Thread: "th"}}
		h.items[id] = old
		c := assistantwire.InboxSource{ID: "example", Name: "Example"}
		thing := connector.InboxThing{Kind: KindGroup, Thread: "th", At: now, Last: "batch",
			Group: &connector.ThingGroup{New: []string{"m1", "m2"}}, Context: "(m1)\n(m2)"}
		plan := &Grouping{Model: true, Events: []Assignment{
			{Existing: id, Messages: []string{"m1", "m2"}, Title: "T1", Tier: TierFYI, Reason: "r"},
		}}
		second := make(chan error, 1)
		st.failOnce = map[string]bool{id: true}
		st.failHook = func(failedID string) {
			go func() {
				_, err := h.SetDone(ctx, failedID, true, true)
				second <- err
			}()
			waitForItem(t, h, failedID, func(it *InboxItem) bool { return it.DoneBy == "dismissed" })
		}
		h.WriteGrouping(ctx, c, thing, plan)
		if err := <-second; err != nil {
			t.Fatalf("the concurrent dismiss: %v", err)
		}
		if it := h.items[id]; it.open() || it.DoneBy != "dismissed" || st.doneAt(id) == nil {
			t.Fatalf("the event's rollback rewound the dismissal: %+v", it)
		}
	})
	t.Run("mute", func(t *testing.T) {
		h, st := newBulkFailHub(t)
		seedFailItems(h, "a")
		before := stateOf(h, h.items["a"])
		st.failAll = true
		mute := InboxMute{Source: "mail", Tag: connector.TagSender, Value: "shop@example.com", Name: "Shop"}
		if _, _, err := h.addMute(ctx, mute); !errors.Is(err, ErrNotPersisted) {
			t.Fatalf("mute with the store down: %v", err)
		}
		if it := h.items["a"]; !it.open() || stateOf(h, it) != before || st.hasRow("a") {
			t.Fatalf("the failed mute filed the item in memory (chain %d) or wrote a row", len(it.Chain))
		}
		st.failAll = false
		if _, settled, err := h.addMute(ctx, mute); err != nil || settled != 1 {
			t.Fatalf("the idempotent retry: settled=%d err=%v", settled, err)
		}
	})
	t.Run("mute in a round", func(t *testing.T) {
		h, st := newBulkFailHub(t)
		seedFailItems(h, "a")
		it := h.items["a"]
		o := mutesOf(it)[0]
		h.mutes = []InboxMute{{ID: "m1", Source: it.Source, Tag: o.Tag, Value: o.Value, Name: "x"}}
		before := stateOf(h, it)
		st.failAll = true
		if err := h.Collect(ctx, assistantwire.InboxRound{Round: roundPoll}); err != nil {
			t.Fatal(err)
		}
		if !it.open() || stateOf(h, it) != before || st.hasRow("a") {
			t.Fatalf("the round's failed mute filing stuck: done %v chain %d", it.DoneAt, len(it.Chain))
		}
		st.failAll = false
		if err := h.Collect(ctx, assistantwire.InboxRound{Round: roundPoll}); err != nil || it.open() || !st.hasRow("a") {
			t.Fatalf("the next round did not file it: %v open=%v", err, it.open())
		}
	})
	t.Run("mute racing a dismiss", func(t *testing.T) {
		h, st := newBulkFailHub(t)
		seedFailItems(h, "a")
		second := make(chan error, 1)
		st.failOnce = map[string]bool{"a": true}
		st.failHook = func(id string) {
			go func() {
				_, err := h.SetDone(ctx, "a", true, true)
				second <- err
			}()
			waitForItem(t, h, id, func(it *InboxItem) bool { return it.DoneBy == "dismissed" })
		}
		mute := InboxMute{Source: "mail", Tag: connector.TagSender, Value: "shop@example.com", Name: "Shop"}
		if _, _, err := h.addMute(ctx, mute); !errors.Is(err, ErrNotPersisted) {
			t.Fatalf("the failed mute: %v", err)
		}
		if err := <-second; err != nil {
			t.Fatalf("the concurrent dismiss: %v", err)
		}
		if it := h.items["a"]; it.open() || it.DoneBy != "dismissed" || st.doneAt("a") == nil {
			t.Fatalf("the rollback rewound the dismissal: %+v", it)
		}
	})
}

// changedAfter reports whether an inbox.changed announcement for id went out after the first n.
func changedAfter(h *inboxHub, n int, id string) bool {
	for _, c := range h.in.changes()[n:] {
		for _, x := range c.Items {
			if x.ID == id {
				return true
			}
		}
	}
	return false
}

// announcedNothing reports whether every inbox.changed so far named no item.
func announcedNothing(h *inboxHub) bool {
	for _, c := range h.in.changes() {
		if len(c.Items) != 0 {
			return false
		}
	}
	return true
}

// storedItem is what the store's row of id holds (the zero item without one).
func storedItem(t *testing.T, st *inboxPutFailStore, id string) InboxItem {
	t.Helper()
	st.imu.Lock()
	raw := st.rows[id]
	st.imu.Unlock()
	var it InboxItem
	if raw != nil {
		if err := json.Unmarshal(raw, &it); err != nil {
			t.Fatal(err)
		}
	}
	return it
}

// roundHub is newBulkFailHub with the example connector (a plugin's when extension) holding things.
func roundHub(t *testing.T, extension bool, things ...connector.InboxThing) (*inboxHub, *inboxPutFailStore, *inboxConnector) {
	t.Helper()
	h, st := newBulkFailHub(t)
	c := &inboxConnector{things: things}
	h.addConnector(c, extension)
	return h, st, c
}

// round hands the inbox one round of the sources and waits for rule triage to finish.
func (h *inboxHub) round(t *testing.T, kind string) {
	t.Helper()
	ctx := context.Background()
	if err := h.Collect(ctx, h.in.read(ctx, kind)); err != nil {
		t.Fatal(err)
	}
	h.triaging.Lock()
	h.triaging.Unlock()
}

// What a round changed in items whose rows then fail is undone (#91): the item holds what its row does and nothing is
// announced. The sources hand the same things in again, so the next round, with the store back, brings them in.
func TestInboxRoundRollsBackFailedRows(t *testing.T) {
	now := time.Now()
	thread := thing("a", now).Thread
	t.Run("a new item is forgotten", func(t *testing.T) {
		h, st, _ := roundHub(t, false, thing("a", now))
		st.failAll = true
		h.round(t, roundPoll)
		if it := itemOf(h, "example", thread); it != nil || !announcedNothing(h) {
			t.Fatalf("the failed new item stuck: %+v", it)
		}
		st.failAll = false
		h.round(t, roundPoll)
		if it := itemOf(h, "example", thread); it == nil || !st.hasRow(it.ID) || !changedTo(h, it.ID) {
			t.Fatalf("the next round did not bring it in: %+v", it)
		}
	})
	t.Run("a plugin's new item a rule tiered is forgotten", func(t *testing.T) {
		h, st, _ := roundHub(t, true, thing("a", now))
		st.failAll = true
		h.round(t, roundPoll)
		if it := itemOf(h, "example", thread); it != nil || !announcedNothing(h) {
			t.Fatalf("the failed new item stuck: %+v", it)
		}
		st.failAll = false
		h.round(t, roundPoll)
		if it := itemOf(h, "example", thread); it == nil || !st.hasRow(it.ID) {
			t.Fatalf("the next round did not bring it in: %+v", it)
		}
	})
	t.Run("a new move is undone", func(t *testing.T) {
		h, st, c := roundHub(t, false, thing("a", now.Add(-time.Minute)))
		h.round(t, roundPoll)
		it := itemOf(h, "example", thread)
		before, n := stateOf(h, it), len(h.in.changes())
		c.things = []connector.InboxThing{thing("b", now)}
		st.failAll = true
		h.round(t, roundPoll)
		if stateOf(h, it) != before || itemOf(h, "example", thread) != it || changedAfter(h, n, it.ID) {
			t.Fatalf("the failed move stuck: last %q, count %d, chain %d", it.Last, it.Count, len(it.Chain))
		}
		st.failAll = false
		h.round(t, roundPoll)
		if it.Last != "b" || it.Count != 2 || storedItem(t, st, it.ID).Last != "b" {
			t.Fatalf("the next round did not move it: last %q, count %d, stored %q", it.Last, it.Count, storedItem(t, st, it.ID).Last)
		}
	})
	t.Run("only the failed rows are undone", func(t *testing.T) {
		one, two := thing("a", now.Add(-time.Minute)), thing("a", now.Add(-time.Minute))
		two.Thread = "example-org/example-repo#13"
		h, st, c := roundHub(t, false, one, two)
		h.round(t, roundPoll)
		a, b := itemOf(h, "example", one.Thread), itemOf(h, "example", two.Thread)
		before := stateOf(h, a)
		one.Last, two.Last = "b", "b"
		c.things = []connector.InboxThing{one, two}
		st.fail = map[string]bool{a.ID: true}
		h.round(t, roundPoll)
		if stateOf(h, a) != before || b.Last != "b" || storedItem(t, st, b.ID).Last != "b" {
			t.Fatalf("failed row: last %q; written row: last %q, stored %q", a.Last, b.Last, storedItem(t, st, b.ID).Last)
		}
	})
	t.Run("a thing that is over leaves its item open", func(t *testing.T) {
		h, st, c := roundHub(t, false, thing("a", now))
		h.round(t, roundPoll)
		it := itemOf(h, "example", thread)
		before := stateOf(h, it)
		over := thing("a", now)
		over.Done = connector.DoneRead
		c.things = []connector.InboxThing{over}
		st.failAll = true
		h.round(t, roundPoll)
		if !it.open() || stateOf(h, it) != before {
			t.Fatalf("the failed filing stuck: done by %q", it.DoneBy)
		}
		st.failAll = false
		h.round(t, roundPoll)
		if it.open() || st.doneAt(it.ID) == nil {
			t.Fatalf("the next round did not file it: open %v", it.open())
		}
	})
	t.Run("an item its connector settles stays open", func(t *testing.T) {
		h, st := newBulkFailHub(t)
		h.addConnector(&settlingConnector{}, false)
		old := thing("a", now)
		old.Thread, old.Tier = "old:1", TierFYI
		h.mu.Lock()
		h.applyConnector("example", "Example", []connector.InboxThing{old}, now)
		h.mu.Unlock()
		it := itemOf(h, "example", old.Thread)
		before := stateOf(h, it)
		st.failAll = true
		h.round(t, roundPoll)
		if !it.open() || stateOf(h, it) != before {
			t.Fatalf("the failed settling stuck: done by %q, reason %q", it.DoneBy, it.Reason)
		}
		st.failAll = false
		h.round(t, roundPoll)
		if it.open() || it.Reason != "示例：按新规则合并" || st.doneAt(it.ID) == nil {
			t.Fatalf("the next round did not settle it: open %v, reason %q", it.open(), it.Reason)
		}
	})
	t.Run("an item moved and muted in one round is undone once", func(t *testing.T) {
		tagged := func(last string, at time.Time) connector.InboxThing {
			th := thing(last, at)
			th.Tags = []connector.Tag{{Key: connector.TagSender, Value: "bob", Name: "bob"}}
			return th
		}
		h, st, c := roundHub(t, false, tagged("a", now.Add(-time.Minute)))
		h.round(t, roundPoll)
		it := itemOf(h, "example", thread)
		before := stateOf(h, it)
		h.mu.Lock()
		h.mutes = []InboxMute{{ID: "m1", Source: "example", Tag: connector.TagSender, Value: "bob", Name: "bob"}}
		h.mu.Unlock()
		c.things = []connector.InboxThing{tagged("b", now)}
		st.failAll = true
		h.round(t, roundPoll)
		if !it.open() || stateOf(h, it) != before {
			t.Fatalf("the failed move and filing stuck: last %q, done by %q", it.Last, it.DoneBy)
		}
		st.failAll = false
		h.round(t, roundPoll)
		if it.open() || it.Last != "b" || st.doneAt(it.ID) == nil {
			t.Fatalf("the next round: open %v, last %q", it.open(), it.Last)
		}
	})
}
