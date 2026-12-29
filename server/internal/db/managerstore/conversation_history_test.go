package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func historyDB(t testing.TB) (*Store, string) {
	t.Helper()
	url := freshDatabase(t)
	d, err := openSets(context.Background(), url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d, url
}

func historyItem(id string, seq int, text string) proto.Item {
	return proto.Item{ID: id, Seq: seq, Role: "user", Kind: proto.KindText, Text: text}
}

func TestConversationHistoryDurabilityReplayOrderAndGeneration(t *testing.T) {
	d, url := historyDB(t)
	ctx := context.Background()
	p := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", Revision: 10,
		ThroughSeq: 10, Tail: true, Items: []proto.Item{
			historyItem("z", 2, "same words"), historyItem("a", 2, "second block"), historyItem("b", 8, "same words"),
		}}
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.ExpectedHistory = "h1"
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	// A new connection/process sees the actual committed data, not an in-memory cache.
	restarted, err := openSets(ctx, url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	h, err := restarted.ConversationHistory(ctx, "box", "chat")
	if err != nil || h == nil || h.TailSeq == nil || *h.TailSeq != 10 || !conversationlog.Covers(h.Coverage, 0, 10) {
		t.Fatalf("durable coverage %+v, %v", h, err)
	}
	rows, err := restarted.ConversationItems(ctx, "box", "chat", "h1", 0, 10, 1, false)
	if err != nil || len(rows) != 2 || rows[0].Item.ID != "z" || rows[1].Item.ID != "a" {
		t.Fatalf("source line split or reordered: %+v %v", rows, err)
	}
	rows, err = restarted.ConversationItems(ctx, "box", "chat", "h1", 0, 10, 100, true)
	if err != nil || len(rows) != 3 {
		t.Fatalf("replay duplicated rows or identical text lost: %d %v", len(rows), err)
	}
	// Replacement deletes the old generation and fences an earlier in-flight fetch.
	newPage := ConversationPage{MachineID: "box", SessionID: "chat", History: "h2", ExpectedHistory: "h1", ThroughSeq: 1, Tail: true,
		Items: []proto.Item{historyItem("new", 1, "replacement")}}
	if err := d.PutConversationPage(ctx, newPage); err != nil {
		t.Fatal(err)
	}
	if err := d.PutConversationPage(ctx, p); !errors.Is(err, ErrConversationHistoryChanged) {
		t.Fatalf("late generation accepted: %v", err)
	}
	if _, err := d.ConversationItems(ctx, "box", "chat", "h1", 0, 10, 100, false); !errors.Is(err, ErrConversationHistoryChanged) {
		t.Fatalf("old reader accepted: %v", err)
	}
	rows, err = d.ConversationItems(ctx, "box", "chat", "h2", 0, 10, 100, false)
	if err != nil || len(rows) != 1 || rows[0].Item.ID != "new" {
		t.Fatalf("mixed generations: %+v %v", rows, err)
	}
}

func TestConversationExchangeIndexReturnsExactSequenceGroups(t *testing.T) {
	d, _ := historyDB(t)
	ctx := t.Context()
	page := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", ThroughSeq: 7, Tail: true,
		Items: []proto.Item{
			historyItem("older", 1, "Earlier question"),
			{ID: "answer", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "Earlier answer"},
			historyItem("next", 3, "Next question"),
			{ID: "photo", Seq: 3, Role: "user", Kind: proto.KindImage},
			{ID: "review", Seq: 5, Role: "user", Kind: proto.KindText, Text: "Synthetic review", Injected: &proto.Injected{Kind: proto.InjectedSystem, State: "supervise"}},
			{ID: "response", Seq: 7, Role: "assistant", Kind: proto.KindText, Text: "Reviewed"},
		}}
	if err := d.PutConversationPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	// A broken payload just outside the window detects any fallback that
	// decodes the entire prefix to compensate for stale exchange hints.
	if _, err := d.Exec(ctx, "UPDATE conversation_items SET payload=X'00' WHERE item_id='answer'"); err != nil {
		t.Fatal(err)
	}
	for _, hint := range []any{nil, false, true} {
		if _, err := d.Exec(ctx, "UPDATE conversation_items SET exchange_boundary=$1", hint); err != nil {
			t.Fatal(err)
		}
		rows, seen, err := d.ConversationExchangeItems(ctx, "box", "chat", "h1", 0, 7, 64, 2, transcript.IsVisibleExchange)
		if err != nil || seen != 2 || len(rows) != 4 || rows[0].Item.ID != "next" || rows[1].Item.ID != "photo" || rows[3].Item.ID != "response" {
			t.Fatalf("hint=%v: rows=%v seen=%d err=%v", hint, rows, seen, err)
		}
	}
	rows, _, err := d.ConversationExchangeItems(ctx, "box", "chat", "h1", 0, 7, 3, 3, transcript.IsVisibleExchange)
	if err != nil || len(rows) != 4 || rows[0].Item.ID != "next" {
		t.Fatalf("item limit split the boundary group: rows=%v err=%v", rows, err)
	}
}

func BenchmarkConversationExchangePage(b *testing.B) {
	d, _ := historyDB(b)
	ctx := b.Context()
	const sourceRows, rowsPerRound = 5760, 144
	parts := make([]proto.Item, 0, sourceRows)
	for i := 1; i <= sourceRows; i++ {
		item := proto.Item{ID: strconv.Itoa(i), Seq: i, Kind: proto.KindText, Role: "assistant", Text: "A synthetic transcript row"}
		if i%rowsPerRound == 1 || i > sourceRows-192 && i%24 == 1 {
			item.Role = "user"
			item.Injected = &proto.Injected{Kind: proto.InjectedSystem, State: "supervise"}
		}
		parts = append(parts, item)
	}
	page := ConversationPage{MachineID: "box", SessionID: "chat", History: "indexed"}
	for from := 0; from < sourceRows; {
		through := min(from+500, sourceRows)
		page.FromSeq, page.ThroughSeq, page.Tail, page.Items = from, through, through == sourceRows, parts[from:through]
		if err := d.PutConversationPage(ctx, page); err != nil {
			b.Fatal(err)
		}
		page.ExpectedHistory, from = page.History, through
	}
	b.Run("LegacyTurnCandidateRows", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			rows, err := d.ConversationItems(ctx, "box", "chat", "indexed", 0, sourceRows, 2000, true)
			if err != nil || len(rows) != 2000 {
				b.Fatalf("legacy rows=%d err=%v", len(rows), err)
			}
		}
	})
	b.Run("SixVisibleExchanges", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			rows, _, err := d.ConversationExchangeItems(ctx, "box", "chat", "indexed", 0, sourceRows, 512, 6, transcript.IsVisibleExchange)
			if err != nil || len(rows) != 144 {
				b.Fatalf("exchange rows=%d err=%v", len(rows), err)
			}
		}
	})
}

func TestConversationPageReplayPreservesRowsAndCheckpointedSummary(t *testing.T) {
	d, _ := historyDB(t)
	ctx := t.Context()
	item := historyItem("compact", 1, "A compacted history")
	item.Compact = &proto.Compact{}
	page := ConversationPage{MachineID: "box", SessionID: "chat", History: "history", Revision: 1, ThroughSeq: 1, Tail: true, Items: []proto.Item{item}}
	if err := d.PutConversationPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	if err := d.PutConversationSummary(ctx, "box", "chat", "history", 1, "Historical summary"); err != nil {
		t.Fatal(err)
	}
	read := func() (string, string, bool) {
		t.Helper()
		var itemCTID, headCTID string
		var known bool
		err := d.QueryRow(ctx, `SELECT hex(i.payload),h.updated_at,h.summary_known FROM conversation_items i
			JOIN conversation_histories h USING (machine_id, session_id)
			WHERE i.machine_id='box' AND i.session_id='chat'`).Scan(&itemCTID, &headCTID, &known)
		if err != nil {
			t.Fatal(err)
		}
		return itemCTID, headCTID, known
	}
	oldItem, oldHead, _ := read()
	page.ExpectedHistory = page.History
	if err := d.PutConversationPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	if item, head, known := read(); item != oldItem || head != oldHead || !known {
		t.Fatalf("unchanged replay changed stored rows or summary: item %s, head %s, summary known %t", item, head, known)
	}
	page.Items[0].Text = "A different compaction"
	if err := d.PutConversationPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	if item, head, known := read(); item == oldItem || head == oldHead || known {
		t.Fatalf("changed compaction did not update its row or invalidate summary: item %s, head %s, summary known %t", item, head, known)
	}
}

func TestConversationHistoryPartialEmptyAndBoundedUpgrade(t *testing.T) {
	d, _ := historyDB(t)
	ctx := context.Background()
	p := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", ThroughSeq: 20, Tail: true,
		Items: []proto.Item{historyItem("big", 18, strings.Repeat("x", 100000))}}
	p.FromSeq = 10
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	h, err := d.ConversationHistory(ctx, "box", "chat")
	if err != nil || conversationlog.Covers(h.Coverage, 0, 20) {
		t.Fatalf("tail called complete: %+v %v", h, err)
	}
	rows, err := d.ConversationItems(ctx, "box", "chat", "h1", 0, 20, 100, false)
	if err != nil || len(rows) != 1 || rows[0].Complete {
		t.Fatalf("overflow not referenced: %+v %v", rows, err)
	}
	raw, _ := json.Marshal(rows[0].Item)
	if len(raw) > conversationlog.MaxItemBytes || rows[0].SourceBytes < 100000 {
		t.Fatal("unbounded stored payload or lost source size")
	}
	p.FromSeq, p.ThroughSeq, p.Tail = 0, 10, false
	p.ExpectedHistory = "h1"
	p.Items = []proto.Item{historyItem("small", 3, "full")}
	p.Items[0].FullSize = 100
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	h, err = d.ConversationHistory(ctx, "box", "chat")
	if err != nil || !conversationlog.Covers(h.Coverage, 0, 20) {
		t.Fatalf("prefix did not reconcile: %+v %v", h, err)
	}
	// A complete item upgrades a truncated page, and replay cannot downgrade it.
	rows, err = d.ConversationItems(ctx, "box", "chat", "h1", 0, 10, 100, false)
	if err != nil || len(rows) != 1 || rows[0].Complete {
		t.Fatalf("truncated row called complete: %+v %v", rows, err)
	}
	p.Items[0].FullSize = 0
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.FromSeq, p.ThroughSeq = 0, 10
	p.Items[0].FullSize = 100
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	rows, _ = d.ConversationItems(ctx, "box", "chat", "h1", 0, 10, 100, false)
	if len(rows) != 1 || !rows[0].Complete || rows[0].Item.FullSize != 0 {
		t.Fatal("degraded a complete item")
	}
	p.SessionID, p.Items, p.ThroughSeq, p.Tail = "empty", nil, 0, true
	p.History, p.ExpectedHistory = "", ""
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	h, err = d.ConversationHistory(ctx, "box", "empty")
	if err != nil || h == nil || h.TailSeq == nil || *h.TailSeq != 0 {
		t.Fatalf("empty versus missing lost: %+v %v", h, err)
	}

}

func TestConversationHistoryTailInvalidationAndStaleRevision(t *testing.T) {
	d, _ := historyDB(t)
	ctx := context.Background()
	p := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", Revision: 100, ThroughSeq: 1, Tail: true,
		Items: []proto.Item{historyItem("first", 1, "first")}}
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.ExpectedHistory, p.Revision, p.FromSeq, p.ThroughSeq, p.Tail = "h1", 200, 1, 2, false
	p.Items = []proto.Item{historyItem("next", 2, "next")}
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	h, err := d.ConversationHistory(ctx, "box", "chat")
	if err != nil || h.TailSeq != nil {
		t.Fatalf("old tail survived new revision: %+v %v", h, err)
	}
	p.Revision, p.Tail = 100, true
	if err := d.PutConversationPage(ctx, p); !errors.Is(err, ErrConversationHistoryChanged) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	p.Revision, p.History = 200, "h2"
	if err := d.PutConversationPage(ctx, p); !errors.Is(err, ErrConversationHistoryChanged) {
		t.Fatalf("partial replacement accepted: %v", err)
	}
}

func TestConversationHistoryKeepsJSONToolBytesIncludingNUL(t *testing.T) {
	d, _ := historyDB(t)
	ctx := context.Background()
	it := historyItem("tool-result", 1, "literal \\u0000 and NUL \x00 stay distinct")
	it.Kind = proto.KindToolResult
	it.ToolInput = json.RawMessage(`{"literal":"\\u0000","nul":"\u0000","number":9007199254740993}`)
	p := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", ThroughSeq: 1, Tail: true, Items: []proto.Item{it}}
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ConversationItems(ctx, "box", "chat", "h1", 0, 1, 100, false)
	if err != nil || len(rows) != 1 || rows[0].Item.Text != it.Text || string(rows[0].Item.ToolInput) != string(it.ToolInput) {
		t.Fatalf("tool bytes changed or JSONB rejected an escaped NUL: %+v %v", rows, err)
	}
	if _, err := d.Exec(ctx, `UPDATE conversation_items SET payload=$1`, []byte(strings.Repeat("x", conversationlog.MaxItemBytes+1))); err == nil {
		t.Fatal("database did not enforce the payload ceiling")
	}
}

func TestConversationSummaryIsBoundedAndGenerationFenced(t *testing.T) {
	d, _ := historyDB(t)
	ctx := t.Context()
	p := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", Revision: 10, ThroughSeq: 0, Tail: true}
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := d.PutConversationSummary(ctx, "box", "chat", "h1", 10, "source compaction"); err != nil {
		t.Fatal(err)
	}
	h, err := d.ConversationHistory(ctx, "box", "chat")
	if err != nil || h.Summary != "source compaction" || !h.SummaryKnown {
		t.Fatalf("summary %+v %v", h, err)
	}
	if err := d.PutConversationSummary(ctx, "box", "chat", "h1", 9, "stale"); !errors.Is(err, ErrConversationHistoryChanged) {
		t.Fatalf("stale summary accepted: %v", err)
	}
	if err := d.PutConversationSummary(ctx, "box", "chat", "h1", 10, strings.Repeat("x", conversationlog.MaxItemBytes+1)); err == nil {
		t.Fatal("unbounded summary")
	}
	p.ExpectedHistory, p.History = "h1", "h2"
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	h, err = d.ConversationHistory(ctx, "box", "chat")
	if err != nil || h.Summary != "" || h.SummaryKnown {
		t.Fatalf("old summary survived replacement %+v %v", h, err)
	}
	if err := d.PutConversationSummary(ctx, "box", "chat", "h1", 10, "late"); !errors.Is(err, ErrConversationHistoryChanged) {
		t.Fatalf("old generation summary accepted: %v", err)
	}
}

func TestConversationDeletionCascadesAndFencesConcurrentHistory(t *testing.T) {
	d, _ := historyDB(t)
	ctx := context.Background()
	p := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", ThroughSeq: 1, Tail: true,
		Items: []proto.Item{historyItem("i1", 1, "private content")}}
	if err := d.PutConversationPage(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.ExpectedHistory = "h1"
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := d.PutConversationPage(ctx, p)
			if err != nil && !errors.Is(err, ErrConversationDeleted) {
				t.Errorf("concurrent ingestion: %v", err)
			}
		}()
	}
	if err := d.PutConversationDeletion(ctx, "box", "chat", json.RawMessage(`{"session_id":"chat"}`)); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := d.PutConversationPage(ctx, p); !errors.Is(err, ErrConversationDeleted) {
		t.Fatalf("recreated deleted content: %v", err)
	}
	var remaining int
	if err := d.QueryRow(ctx, `SELECT (SELECT count(*) FROM conversation_histories)+(SELECT count(*) FROM conversation_items)`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("deleted rows/references remain: %d %v", remaining, err)
	}
}
