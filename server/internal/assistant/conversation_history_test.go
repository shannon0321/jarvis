package assistant

import (
	"context"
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
	s, f, database, rt := historyFixture(t)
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

	// Once active settles past historyActiveWindow, none probe within the calm revalidation window.
	active.Status = proto.StatusIdle
	active.UpdatedAt = now.Add(-historyActiveWindow - time.Second)
	f.setSessions("server", quiet, zeroRev, active)
	now = now.Add(5 * time.Minute)
	reads.Store(0)
	s.historySweep(ctx, st)
	if got := reads.Load(); got != 0 {
		t.Fatalf("settled sweep at +5m issued %d RPCs, want 0", got)
	}

	// Past the calm revalidation window (historyQuietProbe + historyQuietJitter), quiet chats DO revalidate.
	now = now.Add(historyQuietProbe + historyQuietJitter)
	reads.Store(0)
	s.historySweep(ctx, st)
	if got := reads.Load(); got != 6 {
		t.Fatalf("calm revalidation sweep across 3 quiet rows issued %d RPCs, want 6", got)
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

	// Node reconnect dirties quiet rows so they revalidate immediately on the next sweep:
	// 2 RPCs each (after_seq + BareSource) for the two rev>0 rows, plus 1 full after_seq=0 read for rev=0.
	reads.Store(0)
	s.historyMachineReconnected("server")
	s.historySweep(ctx, st)
	if got := reads.Load(); got != 5 {
		t.Fatalf("post-reconnect sweep across 3 quiet rows issued %d RPCs, want 5", got)
	}

	// Same-rev cache hit must never bypass conversationAvailable after a durable deletion.
	if err := database.PutConversationDeletion(ctx, "server", "side-chat", json.RawMessage(`{"machine":"server","id":"side-chat"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.historySync(ctx, st, "server", quiet); err == nil {
		t.Fatal("same-rev cache hit bypassed conversationAvailable after deletion")
	}
	// Sweep evicts deleted and absent sessions from synced/probed maps.
	f.setSessions("server", active)
	s.historySweep(ctx, st)
	s.history.mu.Lock()
	_, keptQuiet := s.history.synced[historyKey{"server", "side-chat"}]
	_, keptAbsent := s.history.synced[historyKey{"server", "lead-chat"}]
	_, keptActive := s.history.synced[historyKey{"server", "main-chat"}]
	s.history.mu.Unlock()
	if keptQuiet || keptAbsent || !keptActive {
		t.Fatalf("eviction state: quiet=%v absent=%v active=%v", keptQuiet, keptAbsent, keptActive)
	}
}

func TestHistoryReconnectEdgeDirtiesQuietConversations(t *testing.T) {
	database := todoTestDB(t)
	devs := newFleetDevs()
	devs.add("server", "Server")
	f := newFakeHub().withMachine()
	f.known["main-chat"] = true
	s := withSettings(t, f, New(Options{Hub: f, Devices: devs, Store: func() Store { return database }, Logf: testLogf(t)}))
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }

	rt := &historyRuntime{history: "h1", items: []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "hello"},
		{ID: "a1", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "initial"},
	}}
	var reads atomic.Int32
	f.answerNode(DeviceSessionItems, func(m string, raw json.RawMessage) (any, error) {
		reads.Add(1)
		return rt.page(m, raw)
	})
	f.answerNode(DeviceAssistantHandoff, func(string, json.RawMessage) (any, error) {
		return map[string]any{"summary": "ok"}, nil
	})
	row := proto.Session{SessionID: "main-chat", Cwd: "/home/u/.persona/assistant", Assistant: true, Status: proto.StatusIdle, Rev: 10, UpdatedAt: now.Add(-time.Hour)}
	devs.mu.Lock()
	devs.machines["server"].connected = now
	devs.mu.Unlock()
	devs.setSessions("server", []proto.Session{row})
	s.setSessions("server", []proto.Session{row})

	ctx := t.Context()
	st := s.historyDB(ctx)
	s.historySweep(ctx, st)
	if reads.Load() == 0 {
		t.Fatal("initial sweep did not sync conversation")
	}
	reads.Store(0)
	s.historySweep(ctx, st)
	if reads.Load() != 0 {
		t.Fatalf("repeat sweep before reconnect issued %d RPCs, want 0", reads.Load())
	}

	// Simulate node reconnect with a newer ConnectedAt and unchanged Rev.
	devs.mu.Lock()
	devs.machines["server"].connected = now.Add(5 * time.Second)
	devs.mu.Unlock()
	s.setSessions("server", []proto.Session{row})
	reads.Store(0)
	s.historySweep(ctx, st)
	if reads.Load() == 0 {
		t.Fatal("node reconnect did not dirty quiet conversation for revalidation")
	}
}

func TestHistorySyncRefetchesSameLengthEditBeyondPreviewAndOutcomeChange(t *testing.T) {
	s, f, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	const machine, id = "server", "main-chat"

	prefix := strings.Repeat("a", 4200)
	fullItems := []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "run command"},
		{
			ID: "t1", Seq: 2, Role: "assistant", Kind: proto.KindToolResult,
			Text:    prefix + "-BEFORE-TAIL",
			Outcome: &proto.ToolOutcome{Status: proto.OutcomeBackground},
		},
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

	var itemCalls atomic.Int32
	f.answerNode("session.item", func(_ string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		itemCalls.Add(1)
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
	if itemCalls.Load() != 1 {
		t.Fatalf("first sync item calls = %d, want 1", itemCalls.Load())
	}

	// Same-length edit past the 4 KiB preview (preview and FullSize remain byte-for-byte identical).
	fullItems[1].Text = prefix + "-AFTER!-TAIL"
	setLight()
	row.Rev = 11
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	stored, err := database.ConversationItem(ctx, machine, id, "h1", "t1")
	if err != nil || stored == nil || !stored.Complete || !strings.HasSuffix(stored.Item.Text, "-AFTER!-TAIL") {
		t.Fatalf("same-length edit beyond 4 KiB was missed: stored=%+v err=%v", stored, err)
	}

	// Outcome-only change preserving ID, Seq, Text, and FullSize (running step -> ok with exit code).
	exit := 0
	fullItems[1].Outcome = &proto.ToolOutcome{Status: proto.OutcomeOK, ExitCode: &exit}
	setLight()
	row.Rev = 12
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	stored, err = database.ConversationItem(ctx, machine, id, "h1", "t1")
	if err != nil || stored == nil || stored.Item.Outcome == nil || stored.Item.Outcome.Status != proto.OutcomeOK {
		t.Fatalf("outcome-only transition was missed: stored=%+v err=%v", stored, err)
	}
}

type failingObserveStore struct {
	*managerstore.Store
	failRev atomic.Int32
	calls   atomic.Int32
}

func (w *failingObserveStore) ObserveConversationRevision(ctx context.Context, machine, session string, revision int64) error {
	w.calls.Add(1)
	if w.failRev.Add(-1) >= 0 {
		return errors.New("transient observe busy")
	}
	return w.Store.ObserveConversationRevision(ctx, machine, session, revision)
}

func TestHistorySyncRetriesObserveAfterTransientFailure(t *testing.T) {
	database := todoTestDB(t)
	wrapped := &failingObserveStore{Store: database}
	wrapped.failRev.Store(1)
	ctx := t.Context()
	if err := database.AdoptConversation(ctx, "server", "main-chat", "seg-1", "codex", "h1"); err != nil {
		t.Fatal(err)
	}

	f := newFakeHub().withMachine()
	s := withSettings(t, f, New(Options{Hub: f, Store: func() Store { return wrapped }, Logf: testLogf(t)}))
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }
	rt := &historyRuntime{history: "h1", items: []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "hi"},
		{ID: "a1", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "hello"},
	}}
	f.answerNode(DeviceSessionItems, rt.page)
	f.answerNode(DeviceAssistantHandoff, func(string, json.RawMessage) (any, error) {
		return map[string]any{"summary": "summary"}, nil
	})
	row := proto.Session{SessionID: "main-chat", Assistant: true, Status: proto.StatusIdle, Rev: 55, UpdatedAt: now.Add(-time.Hour)}
	f.setSessions("server", row)
	// Prime probedAt so the retry exercises the unchanged + non-zero probedAt path too.
	s.history.mu.Lock()
	s.history.probed = map[historyKey]time.Time{{"server", "main-chat"}: now.Add(-time.Second)}
	s.history.mu.Unlock()

	// First sync: Remember persists rev 55, then Observe fails transiently.
	if err := s.historySync(ctx, wrapped, "server", row); err == nil {
		t.Fatal("expected transient Observe failure")
	}
	c, err := database.LogicalConversation(ctx, "server", "main-chat")
	if err != nil || c.Segments[0].SourceRevision == 55 {
		t.Fatalf("revision unexpectedly observed on failed pass: %+v %v", c, err)
	}

	// Retry with same rev and already-complete DB history: Observe MUST run and commit rev 55.
	if err := s.historySync(ctx, wrapped, "server", row); err != nil {
		t.Fatalf("retry sync failed: %v", err)
	}
	c, err = database.LogicalConversation(ctx, "server", "main-chat")
	if err != nil || c.Segments[0].SourceRevision != 55 {
		t.Fatalf("retry did not observe rev 55: %+v %v", c, err)
	}
	before := wrapped.calls.Load()
	if err := s.historySync(ctx, wrapped, "server", row); err != nil {
		t.Fatal(err)
	}
	if wrapped.calls.Load() != before {
		t.Fatalf("synced row re-ran Observe after success: before=%d after=%d", before, wrapped.calls.Load())
	}
}

func TestHistorySegmentChangedForcesReobservationAfterConcurrentInsert(t *testing.T) {
	s, f, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }

	row := proto.Session{SessionID: "main-chat", Assistant: true, Status: proto.StatusIdle, Rev: 77, UpdatedAt: now.Add(-time.Hour)}
	f.setSessions("server", row)
	// Sync standalone conversation before it becomes a logical segment.
	s.historySweep(ctx, st)

	// Simulate concurrent segment insertion + post-commit notification.
	if err := database.AdoptConversation(ctx, "server", "main-chat", "seg-1", "codex", "h1"); err != nil {
		t.Fatal(err)
	}
	// Simulate an in-flight sync from before Adopt finishing with stale obsReq=0 after historySegmentChanged.
	s.historySegmentChanged("server", "main-chat")
	s.recordHistorySynced(historyKey{"server", "main-chat"}, 0, 0, now, row, true)
	s.history.mu.Lock()
	_, cached := s.history.synced[historyKey{"server", "main-chat"}]
	s.history.mu.Unlock()
	if cached {
		t.Fatal("stale concurrent sync overwrote pending segment observation")
	}

	// Next sweep must observe rev 77 on the newly committed logical segment.
	_ = rt
	s.historySweep(ctx, st)
	c, err := database.LogicalConversation(ctx, "server", "main-chat")
	if err != nil || c == nil || len(c.Segments) == 0 || c.Segments[0].SourceRevision != 77 {
		t.Fatalf("new segment did not receive revision 77: %+v %v", c, err)
	}
}

func TestHistorySyncHandoffErrorBacksOffForOneMinute(t *testing.T) {
	var logs []string
	var logMu sync.Mutex
	s, f, _, rt := historyFixture(t, func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	})
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }

	var handoffCalls atomic.Int32
	var failHandoff atomic.Bool
	failHandoff.Store(true)
	f.answerNode(DeviceAssistantHandoff, func(string, json.RawMessage) (any, error) {
		handoffCalls.Add(1)
		if failHandoff.Load() {
			return nil, errors.New("handoff unavailable")
		}
		return map[string]any{"summary": "recovered summary"}, nil
	})
	row := proto.Session{SessionID: "main-chat", Assistant: true, Status: proto.StatusIdle, Rev: 100, UpdatedAt: now.Add(-time.Hour)}
	f.setSessions("server", row)
	ctx := t.Context()
	st := s.historyDB(ctx)

	s.historySweep(ctx, st)
	if handoffCalls.Load() != 1 {
		t.Fatalf("initial sweep handoff calls = %d, want 1", handoffCalls.Load())
	}
	logMu.Lock()
	logged := slices.ContainsFunc(logs, func(line string) bool { return strings.Contains(line, "handoff unavailable") })
	logMu.Unlock()
	if !logged {
		t.Fatalf("handoff error was not logged: %v", logs)
	}

	// Immediate repeat sweep within 1m must back off (0 handoff retries).
	now = now.Add(30 * time.Second)
	s.historySweep(ctx, st)
	if handoffCalls.Load() != 1 {
		t.Fatalf("sweep during 1m backoff retried handoff: calls=%d", handoffCalls.Load())
	}

	// After 1m backoff expires, sweep retries and completes summary sync.
	failHandoff.Store(false)
	now = now.Add(31 * time.Second)
	s.historySweep(ctx, st)
	if handoffCalls.Load() != 2 {
		t.Fatalf("post-backoff sweep handoff calls = %d, want 2", handoffCalls.Load())
	}
	h, err := st.ConversationHistory(ctx, "server", "main-chat")
	if err != nil || h == nil || !h.SummaryKnown || h.Summary != "recovered summary" {
		t.Fatalf("recovered summary not persisted: %+v %v", h, err)
	}
	_ = rt
}

func TestHistorySweepReloadsLogicalIndexAfterMidSweepInvalidation(t *testing.T) {
	s, hub, st, raw := absorbedPair(t)
	ctx := t.Context()
	rt1 := &historyRuntime{history: "h1", items: []proto.Item{{ID: "a1", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: "one"}}}
	rt2 := &historyRuntime{history: "h2", items: []proto.Item{{ID: "a2", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: "two"}}}
	var adopted atomic.Bool
	raw.machines["connected"].call = func(method string, params json.RawMessage) (any, error) {
		switch method {
		case DeviceSessionItems:
			var p historyParams
			_ = json.Unmarshal(params, &p)
			if p.SessionID == "first-chat" {
				if adopted.CompareAndSwap(false, true) {
					// Adopt second-chat under original alias "server" mid-sweep and invalidate logical cache.
					if err := st.AdoptConversation(ctx, "server", "second-chat", "seg-second", "codex", "h2"); err != nil {
						return nil, err
					}
					s.logicalChanged()
				}
				return rt1.page("connected", params)
			}
			return rt2.page("connected", params)
		case DeviceAssistantHandoff:
			return map[string]any{"summary": "ok"}, nil
		}
		return map[string]any{}, nil
	}
	for _, method := range []string{DeviceSessionItems, DeviceAssistantHandoff} {
		hub.answerNode(method, func(machine string, params json.RawMessage) (any, error) {
			return raw.CallNode(ctx, machine, method, params)
		})
	}
	raw.setSessions("connected", []proto.Session{
		{SessionID: "first-chat", Cwd: "/home/u/.persona/assistant", Assistant: true, Status: proto.StatusIdle, Rev: 1},
		{SessionID: "second-chat", Cwd: "/home/u/.persona/assistant", Assistant: true, Status: proto.StatusIdle, Rev: 1},
	})
	s.historySweep(ctx, st)
	h, err := st.ConversationHistory(ctx, "server", "second-chat")
	if err != nil || h == nil || h.History != "h2" {
		t.Fatalf("mid-sweep logical invalidation was not reloaded: server=%+v err=%v", h, err)
	}
	if dup, err := st.ConversationHistory(ctx, "connected", "second-chat"); err != nil || dup != nil {
		t.Fatalf("second-chat synced under stale absorbed key: %+v %v", dup, err)
	}
}

func TestBareSourceConfirmationReadFailureReturnsRetryableError(t *testing.T) {
	s, f, _, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }
	const machine, id = "server", "main-chat"

	row := proto.Session{SessionID: id, Assistant: true, Status: proto.StatusWorking, Rev: 100, UpdatedAt: now}
	f.setSessions(machine, row)
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}

	// On the next probe, after_seq returns empty page, and BareSource's limit=1 confirmation read fails.
	f.answerNode(DeviceSessionItems, func(m string, raw json.RawMessage) (any, error) {
		var p historyParams
		_ = json.Unmarshal(raw, &p)
		if p.After == nil && p.Limit == 1 {
			return nil, errors.New("confirm read failed")
		}
		return rt.page(m, raw)
	})
	now = now.Add(31 * time.Second)
	err := s.historySync(ctx, st, machine, row)
	if err == nil || !strings.Contains(err.Error(), "confirm read failed") {
		t.Fatalf("failed BareSource confirmation read returned %v, want retryable error", err)
	}

	// Interactive historyCall with an uncached after_seq whose BareSource confirmation fails falls back to partial stored history.
	row.Rev = 101
	f.setSessions(machine, row)
	after := 6
	raw, _ := json.Marshal(historyParams{SessionID: id, After: &after, LazyImages: true})
	res, handled, callErr := s.historyCall(ctx, machine, DeviceSessionItems, raw, historyParams{SessionID: id, After: &after, LazyImages: true})
	page, ok := res.(historyPage)
	if callErr != nil || !handled || !ok || !page.Partial {
		t.Fatalf("historyCall on failed BareSource confirm: handled=%v page=%+v err=%v", handled, res, callErr)
	}
}

func TestHistoryReconnectRevZeroSameSeqEditAndInFlightRace(t *testing.T) {
	s, f, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }
	const machine, id = "server", "main-chat"
	k := historyKey{machine, id}

	row := proto.Session{SessionID: id, Assistant: true, Status: proto.StatusIdle, Rev: 0, UpdatedAt: now.Add(-time.Hour), LastText: "answer three"}
	f.setSessions(machine, row)
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	s.history.mu.Lock()
	hashBefore := s.history.synced[k].lastTextHash
	s.history.mu.Unlock()
	if hashBefore == 0 {
		t.Fatal("rev=0 sync did not record lastTextHash")
	}

	// Same-sequence edit on rev=0 across reconnect (even with identical LastText/UpdatedAt).
	rt.mu.Lock()
	rt.items[1].Text = "answer one, edited same-seq"
	rt.after = nil
	rt.mu.Unlock()
	s.historyMachineReconnected(machine)
	s.history.mu.Lock()
	hashAfterReconnect := s.history.synced[k].lastTextHash
	s.history.mu.Unlock()
	if hashAfterReconnect != hashBefore {
		t.Fatalf("reconnect discarded lastTextHash: got %d, want %d", hashAfterReconnect, hashBefore)
	}
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	afterSeqs := slices.Clone(rt.after)
	rt.mu.Unlock()
	if len(afterSeqs) == 0 || afterSeqs[0] != 0 {
		t.Fatalf("rev=0 reconnect did not re-read from seq 0: after=%v", afterSeqs)
	}
	stored, err := database.ConversationItem(ctx, machine, id, "h1", "a1")
	if err != nil || stored == nil || stored.Item.Text != "answer one, edited same-seq" {
		t.Fatalf("rev=0 same-seq edit missed across reconnect: %+v %v", stored, err)
	}

	// Concurrent reconnect during an in-flight historySync must not be overwritten by the stale completion.
	entered, release := make(chan struct{}), make(chan struct{})
	var blockOnce atomic.Bool
	blockOnce.Store(true)
	f.answerNode(DeviceSessionItems, func(m string, raw json.RawMessage) (any, error) {
		if blockOnce.CompareAndSwap(true, false) {
			close(entered)
			<-release
		}
		return rt.page(m, raw)
	})
	s.historyMachineReconnected(machine) // force an in-flight sync
	done := make(chan error, 1)
	go func() { done <- s.historySync(ctx, st, machine, row) }()
	<-entered
	// While sync is in flight, node reconnects again and edits seq 2 again.
	rt.mu.Lock()
	rt.items[1].Text = "answer one, after concurrent reconnect"
	rt.mu.Unlock()
	s.historyMachineReconnected(machine)
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("in-flight sync error: %v", err)
	}
	// The next sync MUST still observe the newer syncGen and pick up the concurrent edit.
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	stored, err = database.ConversationItem(ctx, machine, id, "h1", "a1")
	if err != nil || stored == nil || stored.Item.Text != "answer one, after concurrent reconnect" {
		t.Fatalf("in-flight completion overwrote reconnect invalidation: %+v %v", stored, err)
	}
}

func TestHistoryCallInteractiveWriteAdvancesObservePending(t *testing.T) {
	s, f, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }
	const machine, id = "server", "main-chat"
	k := historyKey{machine, id}

	if err := database.AdoptConversation(ctx, machine, id, "seg-1", "codex", "h1"); err != nil {
		t.Fatal(err)
	}
	row := proto.Session{SessionID: id, Assistant: true, Status: proto.StatusIdle, Rev: 100, UpdatedAt: now.Add(-time.Hour)}
	f.setSessions(machine, row)
	s.historySweep(ctx, st)

	// New turn arrives at rev 200; interactive historyCall persists it via RememberSoon before next sweep.
	rt.mu.Lock()
	rt.items = append(rt.items, proto.Item{ID: "a4", Seq: 7, Role: "assistant", Kind: proto.KindText, Text: "interactive tail"})
	rt.mu.Unlock()
	row.Rev = 200
	f.setSessions(machine, row)
	raw, _ := json.Marshal(historyParams{SessionID: id, LazyImages: true})
	if _, handled, err := s.historyCall(ctx, machine, DeviceSessionItems, raw, historyParams{SessionID: id, LazyImages: true}); err != nil || !handled {
		t.Fatalf("interactive historyCall: handled=%v err=%v", handled, err)
	}
	waitFor(t, "RememberSoon persists rev 200", func() bool {
		h, err := database.ConversationHistory(ctx, machine, id)
		return err == nil && h != nil && h.Revision == 200 && h.TailSeq != nil && *h.TailSeq == 7
	})

	// Next sweep hits complete DB state (h.Revision == 200) and MUST still advance logical source_revision.
	s.historySweep(ctx, st)
	c, err := database.LogicalConversation(ctx, machine, id)
	if err != nil || c == nil || len(c.Segments) == 0 || c.Segments[0].SourceRevision != 200 {
		t.Fatalf("interactive write missed logical revision observation: %+v %v", c, err)
	}
	s.history.mu.Lock()
	reqLen, doneLen := len(s.history.observeReq), len(s.history.observeDone)
	s.history.mu.Unlock()
	if reqLen != 0 || doneLen != 0 {
		t.Fatalf("observe maps retained caught-up entries: req=%d done=%d", reqLen, doneLen)
	}
	_ = k
}

func TestHistoryObserveMapsPruneAndStandaloneZeroRetention(t *testing.T) {
	database := todoTestDB(t)
	wrapped := &failingObserveStore{Store: database}
	f := newFakeHub().withMachine()
	s := withSettings(t, f, New(Options{Hub: f, Store: func() Store { return wrapped }, Logf: testLogf(t)}))
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }
	rt := &historyRuntime{history: "h1", items: []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "hi"},
		{ID: "a1", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "hello"},
	}}
	f.answerNode(DeviceSessionItems, rt.page)
	f.answerNode(DeviceAssistantHandoff, func(string, json.RawMessage) (any, error) {
		return map[string]any{"summary": "ok"}, nil
	})
	ctx := t.Context()
	st := s.historyDB(ctx)

	// Standalone synced session leaves zero entries in observeReq/observeDone.
	standalone := proto.Session{SessionID: "side-chat", Assistant: true, Status: proto.StatusIdle, Rev: 10, UpdatedAt: now.Add(-time.Hour)}
	f.setSessions("server", standalone)
	s.historySweep(ctx, st)
	s.history.mu.Lock()
	reqLen, doneLen := len(s.history.observeReq), len(s.history.observeDone)
	s.history.mu.Unlock()
	if reqLen != 0 || doneLen != 0 {
		t.Fatalf("standalone session retained observe entries: req=%d done=%d", reqLen, doneLen)
	}

	// Session with failed pending observe is pruned cleanly once absent from the machine's list.
	wrapped.failRev.Store(1)
	transient := proto.Session{SessionID: "lead-chat", Assistant: true, Status: proto.StatusIdle, Rev: 10, UpdatedAt: now.Add(-time.Hour)}
	f.setSessions("server", standalone, transient)
	s.historySweep(ctx, st)
	s.history.mu.Lock()
	_, hadReq := s.history.observeReq[historyKey{"server", "lead-chat"}]
	s.history.mu.Unlock()
	if !hadReq {
		t.Fatal("failed observe did not mark observeReq pending")
	}
	f.setSessions("server", standalone)
	s.historySweep(ctx, st)
	s.history.mu.Lock()
	_, stillReq := s.history.observeReq[historyKey{"server", "lead-chat"}]
	_, stillDone := s.history.observeDone[historyKey{"server", "lead-chat"}]
	_, stillProbed := s.history.probed[historyKey{"server", "lead-chat"}]
	_, stillProbedGen := s.history.probedGen[historyKey{"server", "lead-chat"}]
	s.history.mu.Unlock()
	if stillReq || stillDone || stillProbed || stillProbedGen {
		t.Fatalf("absent session not pruned: req=%v done=%v probed=%v probedGen=%v", stillReq, stillDone, stillProbed, stillProbedGen)
	}
}

func TestHistorySyncedOverflow4097DoesNotEvictProbedOrThrashRPCs(t *testing.T) {
	s, f, _, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }

	var reads atomic.Int32
	f.answerNode(DeviceSessionItems, func(m string, raw json.RawMessage) (any, error) {
		reads.Add(1)
		return rt.page(m, raw)
	})
	old := now.Add(-2 * time.Hour)
	first := proto.Session{SessionID: "side-chat", Assistant: true, Status: proto.StatusOffline, Rev: 100, UpdatedAt: old}
	overflow := proto.Session{SessionID: "main-chat", Assistant: true, Status: proto.StatusOffline, Rev: 100, UpdatedAt: old}
	overflowZero := proto.Session{SessionID: "lead-chat", Assistant: true, Status: proto.StatusOffline, Rev: 0, UpdatedAt: old}
	f.setSessions("server", first, overflow, overflowZero)

	// Sync first, then fill synced/probed to exact capacity (4096) with synthetic fresh quiet entries.
	if err := s.historySync(ctx, st, "server", first); err != nil {
		t.Fatal(err)
	}
	s.history.mu.Lock()
	for i := range historyMaxSynced - 1 {
		k := historyKey{"server", fmt.Sprintf("pad-%04d", i)}
		s.history.probed[k] = now
		s.history.probedGen[k] = 0
		s.history.synced[k] = historySynced{rev: int64(i + 1), updatedAt: old}
	}
	s.history.mu.Unlock()

	// Sync the 4,097th (rev>0) and 4,098th (rev=0) quiet sessions past capacity.
	if err := s.historySync(ctx, st, "server", overflow); err != nil {
		t.Fatal(err)
	}
	if err := s.historySync(ctx, st, "server", overflowZero); err != nil {
		t.Fatal(err)
	}
	s.history.mu.Lock()
	syncedLen := len(s.history.synced)
	probedLen := len(s.history.probed)
	_, firstStillProbed := s.history.probed[historyKey{"server", "side-chat"}]
	_, overflowProbed := s.history.probed[historyKey{"server", "main-chat"}]
	_, overflowZeroProbed := s.history.probed[historyKey{"server", "lead-chat"}]
	s.history.mu.Unlock()
	if syncedLen != historyMaxSynced {
		t.Fatalf("synced len = %d, want capped at %d", syncedLen, historyMaxSynced)
	}
	if probedLen != historyMaxSynced+2 || !firstStillProbed || !overflowProbed || !overflowZeroProbed {
		t.Fatalf("probed evicted on synced cap: len=%d first=%v overflow=%v overflowZero=%v", probedLen, firstStillProbed, overflowProbed, overflowZeroProbed)
	}

	// Subsequent ticks across cached and rev>0 overflow quiet rows must issue ZERO RPCs.
	reads.Store(0)
	now = now.Add(31 * time.Second)
	for range 3 {
		for _, row := range []proto.Session{first, overflow} {
			if err := s.historySync(ctx, st, "server", row); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := reads.Load(); got != 0 {
		t.Fatalf("4097+ rev>0 quiet sessions thrashed with %d RPCs, want 0", got)
	}

	// Overflowed rev=0 (!hasSynced) must NOT take the DB shortcut, so a LastText edit is detected.
	overflowZero.LastText = "edited while overflowed"
	reads.Store(0)
	if err := s.historySync(ctx, st, "server", overflowZero); err != nil {
		t.Fatal(err)
	}
	if got := reads.Load(); got == 0 {
		t.Fatal("overflowed rev=0 (!hasSynced) took DB shortcut and missed LastText edit")
	}
}

func TestHistoryReconnectRevZeroMultiPage4001CompletesWithoutLooping(t *testing.T) {
	s, f, database, rt := historyFixture(t)
	ctx := t.Context()
	st := s.historyDB(ctx)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s.history.clock = func() time.Time { return now }
	const machine, id = "server", "main-chat"
	k := historyKey{machine, id}

	// Build a 4,001-item conversation (> 8 pages * 500 items per sweep).
	items := make([]proto.Item, 4001)
	for i := range items {
		seq := i + 1
		items[i] = proto.Item{ID: fmt.Sprintf("it-%d", seq), Seq: seq, Role: "assistant", Kind: proto.KindText, Text: fmt.Sprintf("line %d", seq)}
	}
	rt.mu.Lock()
	rt.items = items
	rt.mu.Unlock()
	row := proto.Session{SessionID: id, Assistant: true, Status: proto.StatusIdle, Rev: 0, UpdatedAt: now.Add(-time.Hour), LastText: "line 4001"}
	f.setSessions(machine, row)

	// Initial sync takes 2 bounded sweeps (8 pages + 1 final page).
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}

	// Edit seq 4001 in place (beyond the 8-page yield boundary) and trigger a reconnect.
	rt.mu.Lock()
	rt.items[4000].Text = "line 4001 edited across reconnect"
	rt.after = nil
	rt.mu.Unlock()
	s.historyMachineReconnected(machine)

	// Sweep 1 covers pages 1..8 (after_seq 0..3500) and stores resume cursor at 4000.
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	s.history.mu.Lock()
	res, hasRes := s.history.resume[k]
	s.history.mu.Unlock()
	if !hasRes || res.after != 4000 {
		t.Fatalf("after 8-page yield: resume=%+v has=%v, want after=4000", res, hasRes)
	}

	// Sweep 2 resumes at after_seq=4000 (NOT 0!), completes page 9, clears resume, and updates item 4001.
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	afterSeqs := slices.Clone(rt.after)
	rt.mu.Unlock()
	if len(afterSeqs) != 9 || afterSeqs[0] != 0 || afterSeqs[8] != 4000 {
		t.Fatalf("multi-sweep rev=0 reconnect cursors = %v, want 9 reads starting 0..4000", afterSeqs)
	}
	s.history.mu.Lock()
	_, stillRes := s.history.resume[k]
	probedGen, syncGen := s.history.probedGen[k], s.history.syncGen[machine]
	s.history.mu.Unlock()
	if stillRes || probedGen != syncGen {
		t.Fatalf("post-completion state: resume=%v probedGen=%d syncGen=%d", stillRes, probedGen, syncGen)
	}
	stored, err := database.ConversationItem(ctx, machine, id, "h1", "it-4001")
	if err != nil || stored == nil || stored.Item.Text != "line 4001 edited across reconnect" {
		t.Fatalf("item 4001 not updated past page 8: %+v %v", stored, err)
	}

	// Sweep 3 must now be completely quiet (0 RPCs, no infinite loop).
	rt.mu.Lock()
	rt.after = nil
	rt.mu.Unlock()
	if err := s.historySync(ctx, st, machine, row); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	extraReads := len(rt.after)
	rt.mu.Unlock()
	if extraReads != 0 {
		t.Fatalf("settled post-reconnect sweep issued %d reads, want 0", extraReads)
	}
}

type nilAfterActivateStore struct {
	*managerstore.Store
	activated atomic.Bool
}

func (w *nilAfterActivateStore) ActivateConversationSegment(ctx context.Context, machine, session, op string, epoch int64) error {
	if err := w.Store.ActivateConversationSegment(ctx, machine, session, op, epoch); err != nil {
		return err
	}
	w.activated.Store(true)
	return nil
}

func (w *nilAfterActivateStore) LogicalConversation(ctx context.Context, machine, session string) (*managerstore.LogicalConversation, error) {
	if w.activated.Load() {
		return nil, nil // simulate root deleted concurrently before post-activation reload
	}
	return w.Store.LogicalConversation(ctx, machine, session)
}

func TestAdvanceLogicalConversationNilRootAfterActivationDoesNotPanic(t *testing.T) {
	s, f, database, _ := logicalPair(t, "codex")
	ctx := t.Context()
	f.answerNode("assistant.segment.retire", func(string, json.RawMessage) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	c, err := database.LogicalConversation(ctx, "server", "side-chat")
	if err != nil || c == nil || c.Switch == nil {
		t.Fatalf("prepared logical conversation: %+v %v", c, err)
	}
	wrapped := &nilAfterActivateStore{Store: database}
	if err := s.advanceLogicalConversation(ctx, wrapped, c); err != nil {
		t.Fatalf("nil root after activation returned error: %v", err)
	}
	if !wrapped.activated.Load() {
		t.Fatal("activation did not run")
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
