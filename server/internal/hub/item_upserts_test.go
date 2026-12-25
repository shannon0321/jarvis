package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hub/itemframes"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBoundedFoldedRangeKeepsAnAnswerSharingTheFoldEnd(t *testing.T) {
	from, to := 2, 9
	items := []proto.Item{
		{ID: "fold:begin#0", Seq: 2, Kind: proto.KindFold, Fold: &proto.Fold{ThroughSeq: 6, ThroughID: "end#0",
			LatestThinking: &proto.Item{Text: strings.Repeat("x", itemframes.PageLimit/3)},
			Activity:       &proto.FoldActivity{Latest: &proto.FoldStep{Kind: "thinking"}}}},
		sampleUpsert("end#1", 6, strings.Repeat("x", itemframes.PageLimit/3)),
		sampleUpsert("next#0", 7, strings.Repeat("x", itemframes.PageLimit/2)),
	}
	source := itemframes.Page{Items: items, FoldedRange: true, Span: itemSpan{FromSeq: &from, ToSeq: &to}}
	b, err := itemframes.BoundedPage(source, itemframes.Range)
	var decoded itemframes.Page
	if err != nil || json.Unmarshal(b, &decoded) != nil {
		t.Fatalf("encode folded range: %v", err)
	}
	if !decoded.FoldedRange || !decoded.More || decoded.ToSeq == nil || *decoded.ToSeq != 6 ||
		len(decoded.Items) != 2 || decoded.Items[1].ID != "end#1" || !reflect.DeepEqual(decoded.Items[0].Fold.Activity, items[0].Fold.Activity) {
		t.Fatalf("bounded correction lost or skipped a same-line sibling: %d bytes, %d items, more=%t", len(b), len(decoded.Items), decoded.More)
	}
}

func sampleUpsert(id string, seq int, text string) proto.Item {
	return proto.Item{ID: id, Seq: seq, Kind: proto.KindText, Role: "assistant", Text: text}
}

func TestItemUpsertFramesAreBoundedAndLossless(t *testing.T) {
	address := [2]string{"fixture-machine", "session"}
	from, to := 19, 22
	items := []proto.Item{sampleUpsert("old", 4, "Updated old row"), sampleUpsert("same#0", 20, strings.Repeat("前😀", 22_000)),
		sampleUpsert("same#1", 20, "Sibling"), sampleUpsert("latest", 22, "Latest row")}
	page := itemframes.Page{Items: items, Span: itemSpan{History: "history", FromSeq: &from, ToSeq: &to}}
	event := itemframes.UpdateEvent(address, page, "fixture:7")
	legacy, err := marshalItems(event)
	if err != nil {
		t.Fatal(err)
	}
	frames := itemframes.Frames(address[0], address[1], event)
	if len(frames) < 2 {
		t.Fatalf("large update sent in %d frames", len(frames))
	}
	var restored bytes.Buffer
	var total, peak, nextPart int
	var batches []struct {
		itemframes.Page
		Cursor string `json:"item_cursor"`
	}
	for i, raw := range frames {
		var fragment itemframes.FragmentFrame
		if len(raw) > itemframes.FrameLimit || json.Unmarshal(raw, &fragment) != nil {
			t.Fatalf("invalid frame %d (%d bytes)", i, len(raw))
		}
		total += len(raw)
		peak = max(peak, len(raw))
		if fragment.Type == "item_fragment" {
			if fragment.Part.Index != nextPart {
				t.Fatalf("out of order fragment %d", i)
			}
			nextPart++
			restored.Write(fragment.Part.Data)
			if nextPart != fragment.Part.Total {
				continue
			}
			if itemframes.Digest(restored.Bytes()) != fragment.Part.Digest {
				t.Fatal("corrupt item fragment")
			}
			raw = restored.Bytes()
		}
		batches = append(batches, struct {
			itemframes.Page
			Cursor string `json:"item_cursor"`
		}{})
		if err := json.Unmarshal(raw, &batches[len(batches)-1]); err != nil {
			t.Fatal(err)
		}
	}
	if len(batches) != 3 || *batches[0].FromSeq != 19 || *batches[0].ToSeq != 19 ||
		*batches[1].FromSeq != 19 || *batches[1].ToSeq != 20 ||
		*batches[2].FromSeq != 20 || *batches[2].ToSeq != 22 ||
		batches[0].Cursor != "" || batches[1].Cursor != "" || batches[2].Cursor != "fixture:7" {
		t.Fatal("coverage or resume cursor advanced before an entire group was present")
	}
	got := append(append(batches[0].Items, batches[1].Items...), batches[2].Items...)
	if !reflect.DeepEqual(got, items) {
		t.Fatal("item upserts did not reproduce every original item")
	}
	t.Logf("WS unbounded=%d bytes, negotiated=%d frames / %d peak bytes / %d total bytes", len(legacy), len(frames), peak, total)
}

func TestNegotiatedHTTPItemPagesKeepCompleteSequenceGroups(t *testing.T) {
	var items []proto.Item
	for seq := 10; seq <= 13; seq++ {
		for block := range 2 {
			items = append(items, sampleUpsert(fmt.Sprintf("row-%d#%d", seq, block), seq, strings.Repeat("x", 45_000)))
		}
	}
	from, to := 9, 14
	page := itemframes.Page{Items: items, Span: itemSpan{History: "history", FromSeq: &from, ToSeq: &to}}
	node := wireNode(t, func(raw json.RawMessage) any { return page })
	h := &Hub{}
	call := func(query string, negotiated bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?"+query, nil)
		r.SetPathValue("sid", "s1")
		if negotiated {
			r.Header.Set(featuresHeader, proto.FeatureSessionItemUpserts)
		}
		w := httptest.NewRecorder()
		h.sessionItems(w, r, node)
		if w.Code != 200 {
			t.Fatalf("status=%d, response=%s", w.Code, w.Body.String())
		}
		return w
	}
	unbounded := call("lazy_images=1", false)
	if unbounded.Body.Len() <= itemframes.PageLimit {
		t.Fatalf("legacy body unexpectedly capped at %d bytes", unbounded.Body.Len())
	}
	for _, test := range []struct {
		query       string
		first, last int
		from, to    int
		more, after bool
	}{
		{"lazy_images=1", 12, 13, 11, 14, true, false},
		{"after_seq=9", 10, 11, 9, 11, false, true},
	} {
		w := call(test.query, true)
		var got itemframes.Page
		if w.Body.Len() > itemframes.PageLimit || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
			len(got.Items) != 4 || got.Items[0].Seq != test.first || got.Items[3].Seq != test.last ||
			got.FromSeq == nil || *got.FromSeq != test.from || got.ToSeq == nil || *got.ToSeq != test.to ||
			got.HasMore != test.more || got.MoreAfter != test.after {
			t.Fatalf("query %q: invalid page, %d bytes, %d items, from=%v to=%v more=%t after=%t",
				test.query, w.Body.Len(), len(got.Items), got.FromSeq, got.ToSeq, got.HasMore, got.MoreAfter)
		}
		t.Logf("HTTP %q unbounded=%d bytes, negotiated=%d bytes", test.query, unbounded.Body.Len(), w.Body.Len())
	}
}

func TestHTTPFragmentsKeepAnOversizedFoldAndItsSibling(t *testing.T) {
	items := []proto.Item{
		{ID: "fold:example", Kind: proto.KindFold, Seq: 6, Role: "assistant", Fold: &proto.Fold{
			Changes: []proto.FoldChange{{Path: strings.Repeat("😀", 80_000)}},
		}},
		sampleUpsert("sibling", 6, "Same source line"),
	}
	from, to := 5, 8
	group := itemframes.Page{Items: items, Span: itemSpan{History: "example", FromSeq: &from, ToSeq: &to}}
	for _, scenario := range []struct {
		name      string
		direction itemframes.Direction
	}{
		{"newest", itemframes.Backward},
		{"fold range", itemframes.Range},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			source, expected := group, group
			if scenario.direction == itemframes.Range {
				source.Items = append(slices.Clone(items), sampleUpsert("next", 7, "Next source line"))
				expected.More = true
			}
			raw, err := marshalItems(expected)
			if err != nil {
				t.Fatal(err)
			}
			var restored bytes.Buffer
			var peak, count int
			for i := 0; ; i++ {
				r := httptest.NewRequest("GET", "/items", nil)
				if i > 0 {
					r.URL.RawQuery = fmt.Sprintf("item_part=%d&item_digest=%s", i, itemframes.Digest(raw))
				}
				w := httptest.NewRecorder()
				writeBoundedItemPage(w, r, source, scenario.direction)
				var payload itemframes.PageFragment
				if w.Code != 200 || w.Body.Len() > itemframes.PageLimit || json.Unmarshal(w.Body.Bytes(), &payload) != nil || payload.Part.Index != i {
					t.Fatalf("invalid page fragment %d: status=%d size=%d", i, w.Code, w.Body.Len())
				}
				peak, count = max(peak, w.Body.Len()), payload.Part.Total
				restored.Write(payload.Part.Data)
				if i+1 == count {
					break
				}
			}
			if !bytes.Equal(restored.Bytes(), raw) {
				t.Fatal("an oversized fold, its sibling or the range continuation was lost")
			}
			r := httptest.NewRequest("GET", "/items?item_part=1&item_digest=stale", nil)
			w := httptest.NewRecorder()
			writeBoundedItemPage(w, r, source, scenario.direction)
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "item_page_changed") {
				t.Fatalf("stale page part status=%d", w.Code)
			}
			t.Logf("HTTP oversized group=%d bytes, negotiated=%d parts / %d peak bytes", len(raw), count, peak)
		})
	}
}

func itemTestWatch(h *Hub, address [2]string, token string) (*client, *itemUpsertWatch) {
	c := &client{out: make(chan []byte, 32), urlFeatures: map[string]bool{proto.FeatureSessionItemUpserts: true},
		subs: map[[2]string]bool{address: true}}
	return c, h.beginItemWatch(c, address, token)
}

func TestItemWatchReplaysEntireMissedOldSequenceUpdateOnReconnect(t *testing.T) {
	h := &Hub{}
	node := wireNode(t, func(raw json.RawMessage) any {
		to := 99
		return itemframes.Page{Items: []proto.Item{}, Span: itemSpan{History: "history", FromSeq: &to, ToSeq: &to}}
	})
	address := [2]string{node.cfg.ID, "session"}
	h.byID = map[string]*Machine{address[0]: node}
	first, watch := itemTestWatch(h, address, "")
	if !h.finishItemWatch(first, node, address[1], watch) {
		t.Fatal("initial watch failed")
	}
	var anchor struct {
		Cursor string `json:"item_cursor"`
	}
	if err := json.Unmarshal(<-first.out, &anchor); err != nil || anchor.Cursor == "" {
		t.Fatalf("initial cursor absent: %s, %v", anchor.Cursor, err)
	}
	// The first client is gone before it receives any part of the last update. Its transcript is covered through 99.
	to := 99
	oldRow := sampleUpsert("updated", 4, "Revised older row")
	h.itemsToSubscribers(address[0], address[1], []proto.Item{oldRow},
		itemSpan{History: "history", FromSeq: &to, ToSeq: &to}, false)

	second, resumed := itemTestWatch(h, address, anchor.Cursor)
	h.sendItemBacklog(context.Background(), second, node, address[1], to, resumed)
	if len(second.out) != 3 {
		t.Fatalf("got %d frames, want backlog, old-sequence replay and live cursor", len(second.out))
	}
	<-second.out
	var replay struct {
		itemframes.Page
		Cursor string `json:"item_cursor"`
	}
	if err := json.Unmarshal(<-second.out, &replay); err != nil || len(replay.Items) != 1 ||
		replay.Items[0].ID != oldRow.ID || replay.Items[0].Text != oldRow.Text || replay.Items[0].Seq != 4 ||
		replay.ToSeq == nil || *replay.ToSeq != to || replay.Cursor == anchor.Cursor {
		t.Fatalf("resumed upsert %+v (%v)", replay, err)
	}
}

func TestExpiredItemWatchSignalsAuthoritativeResnapshot(t *testing.T) {
	h := &Hub{}
	node := wireNode(t, func(json.RawMessage) any { t.Fatal("expired watch must obtain an authoritative snapshot"); return nil })
	address := [2]string{node.cfg.ID, "session"}
	h.byID = map[string]*Machine{address[0]: node}
	_, watch := itemTestWatch(h, address, "")
	_, token, _ := h.itemUpdates.Replay(address, watch.after)
	for range itemframes.JournalEntries + 1 {
		h.itemUpdates.Append(address, []byte("{}"))
	}
	c, expired := itemTestWatch(h, address, token)
	h.sendItemBacklog(context.Background(), c, node, address[1], 19, expired)
	if len(c.out) != 1 || !bytes.Contains(<-c.out, []byte(`"item_reset":true`)) {
		t.Fatal("expired cursor did not request a resnapshot")
	}
}

func TestScopedSocketKeepsItsLegacyItemProjection(t *testing.T) {
	h := &Hub{}
	c := &client{role: roleScoped, urlFeatures: map[string]bool{proto.FeatureSessionItemUpserts: true}}
	if h.beginItemWatch(c, [2]string{"m1", "session"}, "") != nil {
		t.Fatal("scoped socket selected the owner item journal")
	}
}

func TestItemWatchDoesNotRestoreAnEarlierHistoryAfterBacklog(t *testing.T) {
	h := &Hub{}
	node := wireNode(t, func(json.RawMessage) any {
		return itemframes.Page{Items: []proto.Item{}, Span: itemSpan{History: "replacement"}}
	})
	address := [2]string{node.cfg.ID, "session"}
	h.byID = map[string]*Machine{address[0]: node}
	_, watch := itemTestWatch(h, address, "")
	_, token, _ := h.itemUpdates.Replay(address, watch.after)
	h.itemsToSubscribers(address[0], address[1], []proto.Item{sampleUpsert("obsolete", 3, "Obsolete row")},
		itemSpan{History: "original"}, false)

	c, resumed := itemTestWatch(h, address, token)
	h.sendItemBacklog(context.Background(), c, node, address[1], 19, resumed)
	if len(c.out) != 2 {
		t.Fatalf("got %d frames, want replacement backlog and current cursor", len(c.out))
	}
	if raw := <-c.out; !bytes.Contains(raw, []byte(`"history":"replacement"`)) {
		t.Fatalf("missing replacement history: %s", raw)
	}
}

func TestBoundedFoldRangeKeepsSiblingBlocksAndReportsMore(t *testing.T) {
	items := make([]proto.Item, 0, 6)
	for seq := 5; seq <= 7; seq++ {
		for block := range 2 {
			items = append(items, sampleUpsert(fmt.Sprintf("row-%d#%d", seq, block), seq, strings.Repeat("x", 45_000)))
		}
	}
	node := wireNode(t, func(raw json.RawMessage) any {
		if !bytes.Contains(raw, []byte(`"through_seq":7`)) || !bytes.Contains(raw, []byte(`"lazy_images":true`)) {
			t.Fatalf("negotiated fold range forwarded %s", raw)
		}
		return itemframes.Page{Items: items}
	})
	r := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?from_seq=5&through_seq=7", nil)
	r.SetPathValue("sid", "s1")
	r.Header.Set(featuresHeader, proto.FeatureSessionItemUpserts)
	w := httptest.NewRecorder()
	(&Hub{}).sessionItems(w, r, node)
	var got itemframes.Page
	if w.Code != 200 || w.Body.Len() > itemframes.PageLimit || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		!got.More || got.MoreAfter || got.HasMore || len(got.Items) != 4 || got.Items[3].Seq != 6 {
		t.Fatalf("range status=%d bytes=%d count=%d more=%t more_after=%t", w.Code, w.Body.Len(), len(got.Items), got.More, got.MoreAfter)
	}
}

func TestConversationDeletionPurgesRetainedItemPayloads(t *testing.T) {
	h, node := conversationsHub(t)
	const id = "trip-0002"
	address := [2]string{node.m.cfg.ID, id}
	_, watch := itemTestWatch(h, address, "")
	h.itemsToSubscribers(address[0], id, []proto.Item{sampleUpsert("synthetic", 4, "Retained before deletion")},
		itemSpan{History: "history"}, false)
	entries, _, _ := h.itemUpdates.Replay(address, watch.after)
	if len(entries) != 1 {
		t.Fatalf("expected the original journal entry, got %d", len(entries))
	}
	row, ok := node.m.session(id)
	if !ok {
		t.Fatal("synthetic conversation is missing")
	}
	row.SetDeleted(true)
	node.m.rememberConversationDeleted(row)
	h.conversationDeletedPush(node.m, id)
	h.itemsToSubscribers(address[0], id, []proto.Item{sampleUpsert("late", 5, "Late update")},
		itemSpan{History: "history"}, false)
	entries, _, _ = h.itemUpdates.Replay(address, watch.after)
	if len(entries) != 0 {
		t.Fatalf("deleted conversation retained %d updates", len(entries))
	}
}

func BenchmarkNegotiatedItemJournal12Sockets(b *testing.B) {
	h := &Hub{clients: map[*client]struct{}{}}
	node := newMachine(h, MachineConfig{ID: "fixture-machine"})
	address := [2]string{node.cfg.ID, "fixture-session"}
	h.byID = map[string]*Machine{address[0]: node}
	clients := make([]*client, 0, 12)
	for i := range 12 {
		c, watch := itemTestWatch(h, address, "")
		c.acceptLang = []i18n.Lang{i18n.En, i18n.ZhHans}[i%3]
		if !h.finishItemWatch(c, node, address[1], watch) {
			b.Fatal("could not establish watch")
		}
		<-c.out
		addTestClient(h, c)
		clients = append(clients, c)
	}
	items := make([]proto.Item, 0, 32)
	for i := range 32 {
		items = append(items, sampleUpsert(fmt.Sprint(i+1), i+1, strings.Repeat("Synthetic text ", 800)))
	}
	from, to := 0, 32
	span := itemSpan{History: "history", FromSeq: &from, ToSeq: &to}
	var waits []time.Duration
	var peak int
	for b.Loop() {
		start, stop := make(chan struct{}), make(chan struct{})
		done := make(chan time.Duration, 1)
		go func() {
			var longest time.Duration
			close(start)
			for {
				before := time.Now()
				h.itemUpdates.Latest() // reads the store's global mutex
				longest = max(longest, time.Since(before))
				select {
				case <-stop:
					done <- longest
					return
				default:
					runtime.Gosched()
				}
			}
		}()
		<-start
		h.itemsToSubscribers(address[0], address[1], items, span, false)
		close(stop)
		waits = append(waits, <-done)
		for _, c := range clients {
			if len(c.out) < 2 {
				b.Fatal("the negotiated batch was not split")
			}
			for len(c.out) > 0 {
				peak = max(peak, len(<-c.out))
			}
		}
	}
	slices.Sort(waits)
	b.ReportMetric(float64(waits[(len(waits)-1)*50/100].Nanoseconds()), "p50-peak-journal-ns")
	b.ReportMetric(float64(waits[(len(waits)-1)*99/100].Nanoseconds()), "p99-peak-journal-ns")
	b.ReportMetric(float64(peak), "peak-frame-B")
}

func TestItemUpsertsReuseNativeFramesAcrossReaderForms(t *testing.T) {
	h := &Hub{clients: map[*client]struct{}{}}
	node := newMachine(h, MachineConfig{ID: "fixture-machine"})
	address := [2]string{node.cfg.ID, "fixture-session"}
	h.byID = map[string]*Machine{address[0]: node}
	watch := func(lang i18n.Lang, ring bool) *client {
		t.Helper()
		c, state := itemTestWatch(h, address, "")
		c.acceptLang = lang
		c.meta.features = map[string]bool{featureCardRing: ring}
		if !h.finishItemWatch(c, node, address[1], state) {
			t.Fatal("failed to negotiate the item watch")
		}
		<-c.out
		addTestClient(h, c)
		return c
	}
	english := watch(i18n.En, true)
	chinese := watch(i18n.ZhHans, true)
	view := watch(i18n.En, false)

	h.itemsToSubscribers(address[0], address[1], []proto.Item{
		{ID: "reply", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: ringReply},
	}, itemSpan{}, false)
	a, b, c := <-english.out, <-chinese.out, <-view.out
	if len(a) == 0 || len(b) == 0 || &a[0] != &b[0] {
		t.Fatal("readers with the same native item projection did not share one encoded frame")
	}
	if !bytes.Contains(a, []byte("persona-card")) || !bytes.Contains(c, []byte("persona-view")) {
		t.Fatal("reader-specific card projection was lost")
	}
}

func TestTranscriptContractsAcrossHTTPPushAndReplay(t *testing.T) {
	const input = `{"tool_name":"persona_settings","url":"persona://x","text":"<persona-file/>","target_kind":"persona","big":9007199254740993}`
	items := []proto.Item{
		{ID: "tool", Seq: 1, Role: "assistant", Kind: proto.KindToolUse, ToolName: "persona_settings", ToolInput: json.RawMessage(input)},
		{ID: "message", Seq: 2, Role: "user", Kind: proto.KindText, Text: "<persona-context>example</persona-context> <persona-contextual>"},
	}
	address := [2]string{"m1", "s1"}
	h := &Hub{}
	m, _ := itemsWire(t, h, func(method string) any {
		if method == "session.item" {
			return items[0]
		}
		return itemframes.Page{Items: items}
	})
	h.byID = map[string]*Machine{address[0]: m}
	for _, canonical := range []bool{false, true} {
		tool, text := compat.SettingsTool, "<jarvis-context>example</jarvis-context> <persona-contextual>"
		if canonical {
			tool, text = "persona_settings", "<persona-context>example</persona-context> <persona-contextual>"
		}
		check := func(hop string, body []byte) {
			t.Helper()
			var page itemframes.Page
			if hop == "full" {
				page.Items = make([]proto.Item, 1)
				if err := json.Unmarshal(body, &page.Items[0]); err != nil {
					t.Fatal(err)
				}
			} else if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 2 || page.Items[1].Text != text {
				t.Fatalf("%s (v1=%t) %s: %v", hop, canonical, body, err)
			}
			if row := page.Items[0]; row.ToolName != tool || string(row.ToolInput) != input {
				t.Fatalf("%s (v1=%t) got %s and %s", hop, canonical, row.ToolName, row.ToolInput)
			}
		}
		for _, route := range []string{"page", "bounded", "full"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/m1/s1/items", nil)
			req.SetPathValue("sid", address[1])
			if canonical {
				req.Header.Add(featuresHeader, compat.Feature)
			}
			if route == "bounded" {
				req.Header.Add(featuresHeader, proto.FeatureSessionItemUpserts)
			}
			w := httptest.NewRecorder()
			if route == "full" {
				req.SetPathValue("iid", "tool")
				h.sessionItemFull(w, req, m)
			} else {
				h.sessionItems(w, req, m)
			}
			check(route, w.Body.Bytes())
		}
		c := &client{out: make(chan []byte, 4), subs: map[[2]string]bool{address: true}, urlFeatures: map[string]bool{compat.Feature: canonical}}
		live, watch := itemTestWatch(h, address, "")
		live.canonicalContracts.Store(canonical)
		if !h.finishItemWatch(live, m, address[1], watch) {
			t.Fatal("watch not ready")
		}
		<-live.out
		h.clients = map[*client]struct{}{c: {}, live: {}}
		h.itemsToSubscribers(address[0], address[1], items, itemSpan{}, false)
		if len(c.out) != 1 || len(live.out) != 1 {
			t.Fatal("missing live update")
		}
		check("classic", <-c.out)
		check("upsert", <-live.out)
		if !h.readItemBacklog(t.Context(), c, m, address[1], 0, nil) || len(c.out) != 1 {
			t.Fatal("missing backlog")
		}
		check("backlog", <-c.out)
		entries, token, available := h.itemUpdates.Replay(address, watch.after)
		frames, ok := replayItemFrames(address, watch, entries, readerForm(live), token, available)
		if !ok || len(frames) != 2 {
			t.Fatalf("got %d replay frames", len(frames))
		}
		check("replay", frames[0])
	}
}
