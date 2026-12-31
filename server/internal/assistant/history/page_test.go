package history

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type pageRows []conversationlog.Item

func (p pageRows) ConversationItems(context.Context, string, string, string, int, int, int, bool) ([]conversationlog.Item, error) {
	return p, nil
}

func (p pageRows) ConversationExchangeItems(_ context.Context, _, _, _ string, _, _, limit, turns int, boundary func(proto.Item) bool) ([]conversationlog.Item, int, error) {
	items := make([]proto.Item, len(p))
	for i := range p {
		items[i] = p[i].Item
	}
	start, seen := proto.ExchangeStart(items, turns, limit, boundary)
	return p[start:], seen, nil
}

func TestPageReturnsPartialCoverageAndReferenceWithoutAnIncompleteNativeImage(t *testing.T) {
	t.Parallel()
	last := 12
	record := &conversationlog.ConversationHistory{
		MachineID: "machine", SessionID: "chat", History: "native",
		TailSeq: &last, Coverage: []conversationlog.Range{{From: 10, Through: last}},
	}
	st := pageRows{{SourceBytes: 512, Item: proto.Item{
		ID: "item#0", Seq: last, Kind: proto.KindImage, Role: "assistant",
		Image: &proto.Image{Mime: "image/png", Lazy: true},
	}}}
	if _, ok := ProjectPage(t.Context(), st, record, Params{LazyImages: true}, true, false); ok {
		t.Fatal("a covered suffix satisfied a complete online read")
	}
	if _, ok := ProjectPage(t.Context(), st, record, Params{}, true, true); ok {
		t.Fatal("the incomplete image satisfied a read requiring its content")
	}
	page, ok := ProjectPage(t.Context(), st, record, Params{LazyImages: true}, true, true)
	if !ok || !page.Partial || len(page.Items) != 1 || *page.FromSeq != 10 || *page.ToSeq != last {
		t.Fatalf("partial page: %+v", page)
	}
	item := page.Items[0]
	if item.Stored == nil || item.Stored.Complete || item.Stored.SourceBytes != 512 || item.Stored.MachineID != record.MachineID ||
		item.Stored.SessionID != record.SessionID || item.Stored.History != record.History || item.Stored.ItemID != item.ID {
		t.Fatalf("source reference: %+v", item.Stored)
	}
}

func TestRememberBatchMergesCompatiblePagesWithoutLosingFullItems(t *testing.T) {
	t.Parallel()
	item := func(id string, seq int) proto.Item { return proto.Item{ID: id, Seq: seq, Text: id} }
	ready := conversationlog.ConversationPage{History: "first", ExpectedHistory: "first", Revision: 4,
		FromSeq: 2, ThroughSeq: 5, Items: []proto.Item{item("lower", 3), item("original", 5)}}
	next := conversationlog.ConversationPage{History: "first", ExpectedHistory: "first", Revision: 4, Tail: true,
		FromSeq: 4, ThroughSeq: 10, Items: []proto.Item{item("original", 5), item("last", 9)}}
	next.Items[0].FullSize = 100
	if !mergePages(&ready, next) || ready.FromSeq != 2 || ready.ThroughSeq != 10 || !ready.Tail {
		t.Fatalf("did not merge adjacent coverage: %+v", ready)
	}
	if !slices.EqualFunc(ready.Items, []proto.Item{item("lower", 3), item("original", 5), item("last", 9)}, func(a, b proto.Item) bool {
		return a.ID == b.ID && a.Seq == b.Seq && a.FullSize == b.FullSize
	}) {
		t.Fatalf("overlap changed an existing full item: %+v", ready.Items)
	}
	next.History = "second"
	if mergePages(&ready, next) {
		t.Fatal("generation boundary was coalesced")
	}
	next.History, next.FromSeq, next.ThroughSeq = "first", 11, 15
	if mergePages(&ready, next) {
		t.Fatal("gap was reported as coverage")
	}
}

func TestArchiveReadUsesReferencesWithoutChangingLiveOrStrictReads(t *testing.T) {
	t.Parallel()
	raw := strings.Repeat("detail", 1500)
	items := []proto.Item{
		{Role: "assistant", Kind: proto.KindToolUse, ToolUseID: "a", ToolName: "read"},
		{ID: "original", Kind: proto.KindToolResult, ToolUseID: "a", Text: raw, Outcome: &proto.ToolOutcome{Status: proto.OutcomeOK}},
		{Role: "assistant", Kind: proto.KindText, Text: "done"},
		{Role: "user", Kind: proto.KindText, Text: "next"},
	}
	for _, tc := range []struct {
		before                *int
		strict, partial, want bool
	}{{nil, false, false, false}, {new(8), true, false, false}, {new(8), false, true, false}, {new(8), false, false, true}} {
		page := Page{History: "epoch", Items: items, Partial: tc.partial}
		page.ApplyPresentation(Params{SessionID: "session", Before: tc.before, Strict: tc.strict})
		if got := page.Items[1]; (got.FullSize > 0) != tc.want || items[1].Text != raw || tc.want && !strings.Contains(got.Text, "original") {
			t.Fatal("bad archive boundary")
		}
	}
}

func TestPageCoverageIsIndependentOfDeferredPayloads(t *testing.T) {
	t.Parallel()
	last := 102
	h := &conversationlog.ConversationHistory{MachineID: "machine", SessionID: "chat", History: "generation", TailSeq: &last, Coverage: []conversationlog.Range{{From: 100, Through: last}}}
	rows := pageRows{
		{Item: proto.Item{ID: "input", Seq: 101, Role: "user", Kind: proto.KindText, Text: "Inspect"}, Complete: true},
		{Item: proto.Item{ID: "tool", Seq: last, Kind: proto.KindToolResult, Text: strings.Repeat("a", 4096), FullSize: 8192}},
		{Item: proto.Item{ID: "image", Seq: last, Kind: proto.KindImage, Image: &proto.Image{Lazy: true}}},
	}
	page, ok := ProjectPage(t.Context(), rows, h, Params{Turns: 1, LazyImages: true}, true, false)
	if !ok || page.Partial || page.History != h.History || *page.FromSeq != 100 || *page.ToSeq != last || !*page.HasMore || len(page.Items) != 3 {
		t.Fatalf("wrong page: %+v", page)
	}
	for _, it := range page.Items[1:] {
		if it.Stored == nil || it.Stored.ItemID != it.ID || it.Stored.History != h.History || conversationlog.PayloadComplete(it) {
			t.Fatalf("missing reference: %s", it.ID)
		}
	}
	h.TailSeq = nil
	page, ok = ProjectPage(t.Context(), rows, h, Params{Turns: 1, LazyImages: true}, true, true)
	if !ok || !page.Partial {
		t.Fatal("unknown tail was trusted")
	}
}

func TestStoredReplyProjectsOnlyItsOwnTurn(t *testing.T) {
	t.Parallel()
	last := 2
	h := &conversationlog.ConversationHistory{History: "h", TailSeq: &last, Coverage: []conversationlog.Range{{Through: last}}}
	const raw = "Sent.\n\nuser\n<USER_REQUEST>\nSupervision: a task needs you"
	rows := pageRows{
		{Complete: true, Item: proto.Item{ID: "answer", Seq: 1, Role: "assistant", Kind: proto.KindText, Text: raw}},
		{Complete: true, Item: proto.Item{ID: "ask", Seq: 2, Role: "user", Kind: proto.KindText, Text: raw}},
	}
	page, ok := ProjectPage(t.Context(), rows, h, Params{}, true, false)
	if !ok || len(page.Items) != 2 || page.Items[0].Text != "Sent." || page.Items[1].Text != raw || rows[0].Item.Text != raw {
		t.Fatalf("replayed page: %+v", page)
	}
}
