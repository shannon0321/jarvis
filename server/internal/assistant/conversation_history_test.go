package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// historyRuntime is a fake normalized runtime. No CLI or model process is started.
type historyRuntime struct {
	mu      sync.Mutex
	items   []proto.Item
	history string
	offline bool
	reads   int
	after   []int
}

func (rt *historyRuntime) page(_ string, raw json.RawMessage) (any, error) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.reads++
	if rt.offline {
		return nil, errors.New("fake runtime is offline")
	}
	var p historyParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Strict {
		return map[string]any{"items": rt.items, "strict_read": true}, nil
	}
	from, end := 0, 0
	if p.After != nil {
		from = *p.After
		rt.after = append(rt.after, from)
	}
	for _, it := range rt.items {
		end = max(end, it.Seq)
	}
	end = max(end, from)
	items := []proto.Item{}
	for _, it := range rt.items {
		if it.Seq <= from || (p.Before != nil && *p.Before > 0 && it.Seq >= *p.Before) {
			continue
		}
		items = append(items, it)
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 500
	}
	if p.Turns > 0 {
		limit = p.Turns * 2
	}
	more, hasMore := false, false
	if len(items) > limit {
		if p.After != nil {
			items = items[:limit]
			end = items[len(items)-1].Seq
			more = true
		} else {
			items = items[len(items)-limit:]
			from = items[0].Seq - 1
			hasMore = true
		}
	}
	if p.Before != nil && *p.Before > 0 {
		end = *p.Before - 1
	}
	return map[string]any{"items": items, "history": rt.history, "from_seq": from, "to_seq": end,
		"has_more": hasMore, "more_after": more}, nil
}

func historyFixture(t *testing.T, logs ...func(string, ...any)) (*Service, *fakeHub, *managerstore.Store, *historyRuntime) {
	t.Helper()
	database := todoTestDB(t)
	logf := testLogf(t)
	if len(logs) > 0 {
		logf = logs[0]
	}
	f := newFakeHub().withMachine()
	s := withSettings(t, f, New(Options{Hub: f, Store: func() Store { return database }, Logf: logf}))
	setSettings(t, s, func(cfg *Settings) { cfg.Main = "main-chat" })
	for _, id := range []string{"main-chat", "lead-chat", "side-chat", "coding-agent"} {
		f.known[id] = true
	}
	f.setSessions("server",
		proto.Session{SessionID: "main-chat", Assistant: true, Rev: 100},
		proto.Session{SessionID: "lead-chat", Assistant: true, Rev: 100},
		proto.Session{SessionID: "side-chat", Assistant: true, Archived: true, Rev: 100},
		proto.Session{SessionID: "coding-agent", PaneID: "pane-1", Rev: 100})
	rt := &historyRuntime{history: "h1", items: []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "question one"},
		{ID: "a1", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "answer one"},
		{ID: "u2", Seq: 3, Role: "user", Kind: proto.KindText, Text: "same words"},
		{ID: "a2", Seq: 4, Role: "assistant", Kind: proto.KindText, Text: "answer two"},
		{ID: "u3", Seq: 5, Role: "user", Kind: proto.KindText, Text: "same words"},
		{ID: "a3", Seq: 6, Role: "assistant", Kind: proto.KindText, Text: "answer three"},
	}}
	f.answerNode(DeviceSessionItems, rt.page)
	f.answerNode("session.item", func(_ string, raw json.RawMessage) (any, error) {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		if rt.offline {
			return nil, errors.New("fake runtime is offline")
		}
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		for _, it := range rt.items {
			if it.ID == p.ItemID {
				it.FullSize = 0
				return it, nil
			}
		}
		return nil, errors.New("fake source item not found")
	})
	f.answerNode(DeviceAssistantHandoff, func(_ string, _ json.RawMessage) (any, error) {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		if rt.offline {
			return nil, errors.New("fake runtime is offline")
		}
		return map[string]any{"summary": "source engine compaction"}, nil
	})
	return s, f, database, rt
}

func TestAgyConversationHistoryReplacesLegacyRuntimeIDs(t *testing.T) {
	s, _, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	const machine, id = "server", "main-chat"
	row := proto.Session{SessionID: id, Assistant: true, Rev: 6}
	rt.history = "agy:legacy"
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	const canonical = "agy-native-v1:11111111-2222-4333-8444-555555555555"
	rt.history, rt.after = canonical, nil
	for i := range rt.items {
		rt.items[i].ID = "native-" + rt.items[i].ID
	}
	row.Rev = 1 << 51
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	if len(rt.after) < 2 || rt.after[0] != 4 || rt.after[1] != 0 {
		t.Fatalf("generation change did not re-read from the start: %v", rt.after)
	}
	stored, err := database.ConversationItems(ctx, machine, id, canonical, 0, 6, 20, false)
	if err != nil || len(stored) != len(rt.items) {
		t.Fatalf("durable items: %d rows, error %v", len(stored), err)
	}
	for i, item := range stored {
		if item.Item.ID != rt.items[i].ID || item.Item.Text != rt.items[i].Text {
			t.Fatalf("item %d duplicated or retained its old identity: %+v", i, item.Item)
		}
	}
	old, err := database.ConversationItem(ctx, machine, id, canonical, "u1")
	if err != nil || old != nil {
		t.Fatalf("legacy item survived the generation replacement: %+v, %v", old, err)
	}
}

// A row of the last exchange changes after the sync stored it (a tool's result lands on its call); the next sync reads
// that exchange again, and a check that found nothing new does not.
func TestConversationHistoryKeepsAnEditToTheLastExchange(t *testing.T) {
	s, _, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	const machine, id = "server", "main-chat"
	row := proto.Session{SessionID: id, Assistant: true, Rev: 6}
	sync := func(want ...int) {
		t.Helper()
		rt.mu.Lock()
		rt.after = nil
		rt.mu.Unlock()
		if err := s.historySync(ctx, st, machine, row); err != nil {
			t.Fatal(err)
		}
		if len(want) > 0 && (len(rt.after) == 0 || rt.after[0] != want[0]) {
			t.Fatalf("read after %v, want it to start after %d", rt.after, want[0])
		}
	}
	text := func(item string) string {
		t.Helper()
		stored, err := database.ConversationItem(ctx, machine, id, "h1", item)
		if err != nil || stored == nil {
			t.Fatalf("stored %s: %v, %v", item, stored, err)
		}
		return stored.Item.Text
	}
	sync(0)

	rt.items[5].Text = "answer three, corrected"
	rt.items = append(rt.items, proto.Item{ID: "a4", Seq: 7, Role: "assistant", Kind: proto.KindText, Text: "and one more"})
	row.Rev = 7
	sync(4)
	if got := text("a3"); got != "answer three, corrected" {
		t.Fatalf("the edited row is stored as %q", got)
	}
	if got := text("a4"); got != "and one more" {
		t.Fatalf("the new row is stored as %q", got)
	}

	s.history.mu.Lock()
	clear(s.history.probed) // the periodic check of a conversation that did not move
	s.history.mu.Unlock()
	sync(7)
}

// A last exchange longer than one page is read to its end and on, once.
func TestConversationHistoryRereadsAnExchangeLongerThanAPage(t *testing.T) {
	s, _, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	const machine, id = "server", "main-chat"
	for seq := 7; seq <= 1200; seq++ {
		rt.items = append(rt.items, proto.Item{ID: fmt.Sprint("w", seq), Seq: seq, Role: "assistant", Kind: proto.KindText, Text: "work"})
	}
	row := proto.Session{SessionID: id, Assistant: true, Rev: 6}
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	for seq := 1201; seq <= 1500; seq++ {
		rt.items = append(rt.items, proto.Item{ID: fmt.Sprint("w", seq), Seq: seq, Role: "assistant", Kind: proto.KindText, Text: "work"})
	}
	rt.items[1190].Text = "corrected"
	rt.after, row.Rev = nil, 7
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	if want := []int{800, 1300, 1500}; !slices.Equal(rt.after, want[:len(rt.after)]) || len(rt.after) < 2 {
		t.Fatalf("read after %v, want %v", rt.after, want)
	}
	edited, err := database.ConversationItem(ctx, machine, id, "h1", rt.items[1190].ID)
	if err != nil || edited == nil || edited.Item.Text != "corrected" {
		t.Fatalf("the edited row: %+v, %v", edited, err)
	}
	h, err := st.ConversationHistory(ctx, machine, id)
	if err != nil || h.TailSeq == nil || *h.TailSeq != 1500 {
		t.Fatalf("stored history: %+v, %v", h, err)
	}
}

func TestMainReplyStopsAtGeneratedSupervision(t *testing.T) {
	s, _, db, rt := historyFixture(t)
	const frame = "\n\nuser\n<USER_REQUEST>\nSupervision: a task needs you\n</USER_REQUEST>\n<ADDITIONAL_METADATA>later clock</ADDITIONAL_METADATA>"
	const answer = "Sending the revised draft."
	rt.items[1].Text = answer + frame
	rt.items[2].Text = "Real next input" + frame
	ctx := t.Context()
	row := proto.Session{SessionID: "main-chat", Assistant: true, Rev: 100}
	if err := s.historySync(ctx, s.historyDB(ctx), "server", row); err != nil {
		t.Fatal(err)
	}
	stored, err := db.ConversationItem(ctx, "server", row.SessionID, rt.history, "a1")
	if err != nil || stored == nil || stored.Item.Text != answer {
		t.Errorf("stored reply: %+v, %v", stored, err)
	}
	for _, strict := range []bool{true, false} {
		var page historyPage
		if err := s.call(ctx, "server", DeviceSessionItems, map[string]any{"session_id": row.SessionID, "strict_read": strict}, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 6 || page.Items[1].Text != answer || page.Items[2].Text != rt.items[2].Text {
			t.Errorf("strict=%v: reply or following input crossed a turn boundary", strict)
		}
	}
}

func TestHistorySweepStopsReprobingQuietAndZeroRevConversations(t *testing.T) {
	s, f, _, rt := historyFixture(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }

	var reads atomic.Int32
	f.answerNode(DeviceSessionItems, func(m string, raw json.RawMessage) (any, error) {
		reads.Add(1)
		return rt.page(m, raw)
	})
	old := now.Add(-2 * time.Hour)
	quiet := proto.Session{SessionID: "side-chat", Assistant: true, Status: proto.StatusOffline, Archived: true, Rev: 100, UpdatedAt: old}
	zeroRev := proto.Session{SessionID: "lead-chat", Assistant: true, Status: proto.StatusOffline, Rev: 0, UpdatedAt: old, LastText: "done"}
	active := proto.Session{SessionID: "main-chat", Assistant: true, Status: proto.StatusWorking, Rev: 100, UpdatedAt: now}
	f.setSessions("server", quiet, zeroRev, active)

	ctx := t.Context()
	st := s.historyDB(ctx)
	s.historySweep(ctx, st)
	if reads.Load() == 0 {
		t.Fatal("initial sweep did not sync conversations")
	}

	// Immediate repeat sweep must issue zero RPCs, including for rev=0 quiet rows.
	reads.Store(0)
	s.historySweep(ctx, st)
	if got := reads.Load(); got != 0 {
		t.Fatalf("immediate repeat sweep issued %d RPCs, want 0", got)
	}

	// After 31s, only the active working conversation re-probes (after_seq + BareSource).
	now = now.Add(31 * time.Second)
	reads.Store(0)
	s.historySweep(ctx, st)
	if got := reads.Load(); got != 2 {
		t.Fatalf("31s sweep with 1 active + 2 quiet rows issued %d RPCs, want 2", got)
	}

	// Once the active conversation settles past historyActiveWindow, all three go quiet.
	active.Status = proto.StatusIdle
	active.UpdatedAt = now.Add(-historyActiveWindow - time.Second)
	f.setSessions("server", quiet, zeroRev, active)
	now = now.Add(time.Hour)
	reads.Store(0)
	s.historySweep(ctx, st)
	if got := reads.Load(); got != 0 {
		t.Fatalf("settled sweep after 1h issued %d RPCs, want 0", got)
	}

	// A revision advance on a quiet row or metadata change on a rev=0 row immediately syncs.
	quiet.Rev = 101
	zeroRev.LastText = "new reply"
	f.setSessions("server", quiet, zeroRev, active)
	reads.Store(0)
	s.historySweep(ctx, st)
	if got := reads.Load(); got == 0 {
		t.Fatal("updated quiet and rev=0 rows were not re-synced")
	}

	// A historySignal hint on an otherwise unchanged quiet row also forces a sync.
	reads.Store(0)
	s.historySignal("server", "side-chat")
	s.historySweep(ctx, st)
	if got := reads.Load(); got == 0 {
		t.Fatal("historySignal did not wake sync for quiet row")
	}
}

func TestHistorySyncSkipsRedundantFullItemUpgradesAndUnblocksLaterItems(t *testing.T) {
	s, f, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	const machine, id = "server", "main-chat"

	big1 := "tool-one-" + strings.Repeat("a", 5000)
	big2 := "tool-two-" + strings.Repeat("b", 5000)
	big3 := "tool-three-" + strings.Repeat("c", 5000)
	fullItems := []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "run tools"},
		{ID: "t1", Seq: 2, Role: "assistant", Kind: proto.KindToolResult, Text: big1},
		{ID: "t2", Seq: 3, Role: "assistant", Kind: proto.KindToolResult, Text: big2},
		{ID: "t3", Seq: 4, Role: "assistant", Kind: proto.KindToolResult, Text: big3},
	}
	setLight := func() {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		rt.items = make([]proto.Item, len(fullItems))
		for i, it := range fullItems {
			rt.items[i] = transcript.LightItem(it)
		}
	}
	setLight()

	var itemCalls []string
	var callsMu sync.Mutex
	f.answerNode("session.item", func(_ string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		callsMu.Lock()
		itemCalls = append(itemCalls, p.ItemID)
		callsMu.Unlock()
		for _, it := range fullItems {
			if it.ID == p.ItemID {
				return it, nil
			}
		}
		return nil, errors.New("not found")
	})

	row := proto.Session{SessionID: id, Assistant: true, Status: proto.StatusWorking, Rev: 10}
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	// First sync upgrades the first two large items (per-page cap = 2).
	if !slices.Equal(itemCalls, []string{"t1", "t2"}) {
		t.Fatalf("first sync upgraded %v, want [t1 t2]", itemCalls)
	}

	// Second sync on the same exchange must skip already-complete t1/t2 and upgrade t3.
	itemCalls = nil
	row.Rev = 11
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(itemCalls, []string{"t3"}) {
		t.Fatalf("second sync upgraded %v, want [t3]", itemCalls)
	}

	// Third sync on the same exchange must issue zero session.item calls.
	itemCalls = nil
	row.Rev = 12
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	if len(itemCalls) != 0 {
		t.Fatalf("third sync issued redundant session.item calls: %v", itemCalls)
	}

	// Editing t1's full content invalidates the match and re-fetches t1.
	fullItems[1].Text = "tool-one-edited-" + strings.Repeat("z", 5010)
	setLight()
	row.Rev = 13
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(itemCalls, []string{"t1"}) {
		t.Fatalf("edited item sync upgraded %v, want [t1]", itemCalls)
	}
	stored, err := database.ConversationItem(ctx, machine, id, "h1", "t1")
	if err != nil || stored == nil || !stored.Complete || stored.Item.Text != fullItems[1].Text {
		t.Fatalf("edited t1 stored as complete=%v len=%d err=%v", stored != nil && stored.Complete, len(stored.Item.Text), err)
	}
}

func BenchmarkHistorySweepIdle(b *testing.B) {
	const count = 250
	database := todoTestDB(b)
	f := newFakeHub().withMachine()
	s := withSettings(b, f, New(Options{Hub: f, Store: func() Store { return database }, Logf: func(string, ...any) {}}))
	rt := &historyRuntime{history: "h1", items: []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "question"},
		{ID: "a1", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "answer"},
	}}
	var rpcs atomic.Int64
	f.answerNode(DeviceSessionItems, func(m string, raw json.RawMessage) (any, error) {
		rpcs.Add(1)
		return rt.page(m, raw)
	})
	f.answerNode(DeviceAssistantHandoff, func(string, json.RawMessage) (any, error) {
		rpcs.Add(1)
		return map[string]any{"summary": "compaction"}, nil
	})
	old := time.Now().Add(-2 * time.Hour)
	rows := make([]proto.Session, count)
	for i := range count {
		id := fmt.Sprintf("chat-%03d", i)
		rev := int64(100 + i)
		if i < 3 {
			rev = 0
		}
		f.known[id] = true
		rows[i] = proto.Session{
			SessionID: id, Assistant: true, Status: proto.StatusOffline,
			Rev: rev, UpdatedAt: old,
		}
	}
	f.setSessions("server", rows...)
	ctx := b.Context()
	st := s.historyDB(ctx)
	s.historySweep(ctx, st) // initial sync

	for _, tc := range []struct {
		name string
		age  time.Duration
	}{
		{"immediate_tick", 0},
		{"after_31s_idle", 31 * time.Second},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			rpcs.Store(0)
			b.ResetTimer()
			for range b.N {
				if tc.age > 0 {
					b.StopTimer()
					past := time.Now().Add(-tc.age)
					s.history.mu.Lock()
					for k := range s.history.probed {
						s.history.probed[k] = past
					}
					s.history.mu.Unlock()
					b.StartTimer()
				}
				s.historySweep(ctx, st)
			}
			b.StopTimer()
			b.ReportMetric(float64(rpcs.Load())/float64(b.N), "rpcs/sweep")
		})
	}
}
