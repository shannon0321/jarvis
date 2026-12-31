package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLogicalLiveInputPositionUsesTheActiveSegmentAcrossTwoRebinds(t *testing.T) {
	s, hub, store, _ := logicalPairAt(t, 1000, "agy")
	ctx := t.Context()
	events := func() []devicewire.NodeEvent {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		var out []devicewire.NodeEvent
		for _, told := range hub.told {
			if told.event == devicewire.EventNode {
				var ev devicewire.NodeEvent
				if err := json.Unmarshal(told.params, &ev); err != nil {
					t.Fatal(err)
				}
				out = append(out, ev)
			}
		}
		return out
	}
	publish := func(event string, params any) map[string]json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(params)
		before := len(events())
		if s.NodeEvent("server", event, raw) {
			t.Fatal("managed notification escaped via the physical route")
		}
		out := events()
		if len(out) == before {
			return nil
		}
		if len(out) != before+1 || out[before].Event != event || out[before].MachineID != "server" {
			t.Fatalf("unexpected notifications: %+v", out[before:])
		}
		var projected map[string]json.RawMessage
		if err := json.Unmarshal(out[before].Params, &projected); err != nil {
			t.Fatal(err)
		}
		return projected
	}
	check := func(event string, params any, want map[string]string) {
		t.Helper()
		got := publish(event, params)
		if string(got["session_id"]) != `"side-chat"` {
			t.Fatalf("%s public route: %s", event, got)
		}
		for field, value := range want {
			if string(got[field]) != value {
				t.Fatalf("%s %s=%s, want %s", event, field, got[field], value)
			}
		}
	}
	start := func(session string, seq uint32) proto.TurnBoundary {
		return proto.TurnBoundary{SessionID: session, Turn: seq, InputSeq: seq, ClientMessageID: "delivery"}
	}
	check(proto.EventTurnStarted, start("side-chat", 999), map[string]string{"input_seq": "999", "turn": "999", "client_msg_id": `"delivery"`})
	if got := publish(proto.EventTurnStarted, start("side-chat", 1001)); got != nil {
		t.Fatalf("live position beyond freeze escaped: %+v", got)
	}
	if got := publish(proto.EventTurnStarted, start("target-chat", 3)); got != nil {
		t.Fatalf("prepared source escaped: %+v", got)
	}
	second := activatePair(t, store)
	s.logicalRebind(ctx, second)
	bridge := events()
	var page historyPage
	if err := json.Unmarshal(bridge[len(bridge)-1].Params, &page); err != nil || page.History != second.History || intValue(page.FromSeq) != 1000 || intValue(page.ToSeq) != 1000 {
		t.Fatalf("second source bridge: %+v (%v)", page, err)
	}
	item := proto.Item{ID: "input#0", Seq: 3, Role: "user", Kind: proto.KindText, ClientMsgID: "delivery"}
	projected := publish("session.items", map[string]any{"session_id": "target-chat", "history": "h2", "items": []proto.Item{item}, "from_seq": 2, "to_seq": 3})
	var items []proto.Item
	if err := json.Unmarshal(projected["items"], &items); err != nil || len(items) != 1 || items[0].Seq != 1003 || items[0].ID != "segment:two:input#0" || items[0].ClientMsgID != item.ClientMsgID {
		t.Fatalf("input Item projection: %+v (%v)", items, err)
	}
	check(proto.EventTurnStarted, start("target-chat", 3), map[string]string{"input_seq": "1003", "turn": "3", "client_msg_id": `"delivery"`})
	check("session.delta", proto.SessionTextDelta{SessionID: "target-chat", Text: "answer", LiveAnchor: proto.LiveAnchor{Turn: 3, Rev: 2, InputSeq: 3}}, map[string]string{"input_seq": "1003", "turn": "3", "rev": "2", "text": `"answer"`})
	// A draining runtime can still send whole snapshots containing simulated input.
	const echo = "Sent.\n\nuser\n<USER_REQUEST>\nSupervision: a task needs you\n</USER_REQUEST>"
	projected = publish("session.items", map[string]any{"session_id": "target-chat", "history": "h2",
		"items": []proto.Item{{ID: "reply", Seq: 4, Role: "assistant", Kind: proto.KindText, Text: echo}}})
	items = nil
	if err := json.Unmarshal(projected["items"], &items); err != nil || len(items) != 1 || items[0].Text != "Sent." || items[0].Seq != 1004 {
		t.Errorf("live reply: %+v (%v)", items, err)
	}
	check("session.delta", proto.SessionTextDelta{SessionID: "target-chat", Text: echo, LiveAnchor: proto.LiveAnchor{Turn: 3, Rev: 3, InputSeq: 3}}, map[string]string{"input_seq": "1003", "rev": "3", "text": `"Sent."`})
	check(proto.EventTurnEnded, start("target-chat", 3), map[string]string{"input_seq": "1003", "turn": "3"})
	check("session.delta", proto.SessionTextDelta{SessionID: "target-chat", Text: "thinking", Phase: "thinking", LiveAnchor: proto.LiveAnchor{Turn: 4, Rev: 1, NativeInputID: "native-uuid", ClientMessageID: "delivery"}}, map[string]string{"input_seq": "", "turn": "4", "native_input_id": `"native-uuid"`, "client_msg_id": `"delivery"`, "phase": `"thinking"`})
	check(proto.EventTurnEnded, proto.TurnBoundary{SessionID: "target-chat", Turn: 4}, map[string]string{"input_seq": "", "turn": "4"})
	check("session.delta", json.RawMessage(`{"session_id":"target-chat","input_seq":null,"text":""}`), map[string]string{"input_seq": "null", "turn": ""})

	check("session.delta", json.RawMessage(`{"session_id":"target-chat","input_seq":0,"future":9007199254740993}`), map[string]string{"input_seq": "0", "future": "9007199254740993"})
	if got := publish("session.delta", json.RawMessage(`{"session_id":"target-chat","input_seq":"wrong"}`)); got != nil {
		t.Fatal("invalid physical anchor was published")
	}

	if err := store.ResolveConversationSwitch(ctx, "server", "side-chat", "operation", "accepted", ""); err != nil {
		t.Fatal(err)
	}
	op := managerstore.ConversationSwitch{OperationID: "next", ExpectedEpoch: second.Epoch, SourceSegment: "two", Request: json.RawMessage(`{}`)}
	if err := store.BeginConversationSwitch(ctx, "server", "side-chat", op); err != nil {
		t.Fatal(err)
	}
	if err := store.PrepareConversationSegment(ctx, "server", "side-chat", "next", conversationlog.Segment{ID: "three", MachineID: "server", SessionID: "third-chat", Engine: "agy", SourceHistory: "h3"}, 5); err != nil {
		t.Fatal(err)
	}
	if err := store.ActivateConversationSegment(ctx, "server", "side-chat", "next", second.Epoch); err != nil {
		t.Fatal(err)
	}
	third, err := store.LogicalConversation(ctx, "server", "side-chat")
	if err != nil {
		t.Fatal(err)
	}
	s.logicalRebind(ctx, third)
	for _, retired := range []string{"side-chat", "target-chat"} {
		if got := publish(proto.EventTurnEnded, start(retired, 3)); got != nil {
			t.Fatalf("retired %s affected the active turn: %+v", retired, got)
		}
	}
	check(proto.EventTurnStarted, start("third-chat", 3), map[string]string{"input_seq": "1008", "turn": "3", "client_msg_id": `"delivery"`})
}

func TestFeedAnchorFollowsThePublishedTailAcrossRollover(t *testing.T) {
	s, hub, store, _ := logicalPairAt(t, 1000, "agy")
	ctx := t.Context()
	check := func(session string, want *int) {
		t.Helper()
		it, err := s.appendFeed(ctx, session, "plan", "plan-id", nil)
		if err != nil || !reflect.DeepEqual(it.AfterSeq, want) {
			t.Fatalf("%s feed anchor=%v (present=%t), want %v (present=%t): %v", session, intValue(it.AfterSeq), it.AfterSeq != nil, intValue(want), want != nil, err)
		}
		saved, err := s.feedItem(ctx, it.ID)
		if err != nil || saved == nil || !reflect.DeepEqual(saved.AfterSeq, want) {
			t.Fatalf("persisted feed item: %+v (%v)", saved, err)
		}
	}
	check("main-chat", new(6))
	setSettings(t, s, func(cfg *Settings) { cfg.Main = "side-chat" })
	check("side-chat", new(1000))
	activatePair(t, store)
	var tail *int
	var unavailable bool
	var history = "h2"
	hub.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID != "target-chat" || !p.LazyImages || (p.After == nil && p.Limit != 1) {
			return nil, fmt.Errorf("unexpected history request: %+v", p)
		}
		if unavailable {
			return nil, errors.New("fake source is offline")
		}
		return historyPage{History: history, ToSeq: tail, Items: []proto.Item{}}, nil
	})
	check("side-chat", nil)
	tail = new(0)
	check("side-chat", new(1000))
	tail = new(3)
	check("side-chat", new(1003))
	unavailable = true
	check("side-chat", nil)
	unavailable = false
	var public historyPage
	if err := s.call(ctx, "server", DeviceSessionItems, map[string]any{"session_id": "side-chat", "after_seq": 1000, "lazy_images": true}, &public); err != nil || intValue(public.ToSeq) != 1003 {
		t.Fatalf("public history position: %+v (%v)", public, err)
	}
	if err := store.PutConversationPage(ctx, managerstore.ConversationPage{MachineID: "server", SessionID: "target-chat", History: "h2", ThroughSeq: 3, Tail: true}); err != nil {
		t.Fatal(err)
	}
	unavailable = true
	check("side-chat", new(1003))
	unavailable, tail = false, new(0) // a source that does not find its transcript
	check("side-chat", new(1003))
	history = "rewritten"
	check("side-chat", nil)
}

func TestFeedAnchorOmitsATailReadAcrossActivation(t *testing.T) {
	s, hub, store, rt := historyFixture(t)
	ctx := t.Context()
	const machine, session = "server", "main-chat"
	if err := store.AdoptConversation(ctx, machine, session, "one", "claude", "h1"); err != nil {
		t.Fatal(err)
	}
	hub.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		op := managerstore.ConversationSwitch{OperationID: "switch", ExpectedEpoch: 1, SourceSegment: "one", Request: json.RawMessage(`{}`)}
		if err := store.BeginConversationSwitch(ctx, machine, session, op); err != nil {
			return nil, err
		}
		target := conversationlog.Segment{ID: "two", MachineID: machine, SessionID: "target-chat", Engine: "agy", SourceHistory: "h2"}
		if err := store.PrepareConversationSegment(ctx, machine, session, op.OperationID, target, 6); err != nil {
			return nil, err
		}
		if err := store.ActivateConversationSegment(ctx, machine, session, op.OperationID, op.ExpectedEpoch); err != nil {
			return nil, err
		}
		return rt.page(machine, raw)
	})
	it, err := s.appendFeed(ctx, session, "plan", "plan-id", nil)
	if err != nil || it.AfterSeq != nil {
		t.Fatalf("feed reused the previous epoch's tail: %+v (%v)", it, err)
	}
	active, err := store.LogicalConversation(ctx, machine, session)
	if err != nil || active == nil || active.Epoch != 2 {
		t.Fatalf("the test did not activate the target: %+v (%v)", active, err)
	}
}

func TestLogicalActiveRevisionBroadcastUsesPublicSession(t *testing.T) {
	s, hub, store, _ := logicalPair(t, "agy")
	c := activatePair(t, store)
	const rev = 500
	if s.NodeEvent("server", "sessions.revs", json.RawMessage(`{"revs":{"target-chat":500,"side-chat":999}}`)) {
		t.Fatal("physical revisions escaped")
	}
	fleetSettled(s)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for _, msg := range hub.told {
		var event devicewire.NodeEvent
		if msg.event != devicewire.EventNode || json.Unmarshal(msg.params, &event) != nil || event.Event != "sessions.revs" {
			continue
		}
		var data struct {
			Revs map[string]int64 `json:"revs"`
		}
		if err := json.Unmarshal(event.Params, &data); err != nil || len(data.Revs) != 1 || data.Revs[c.SessionID] != rev {
			t.Fatalf("logical revision: %v %v", data.Revs, err)
		}
		return
	}
	t.Fatal("no revision event")
}

func TestFeedAnchorReadsTheSourceOnlyWhenTheStoredTailIsUnverified(t *testing.T) {
	s, hub, store, rt := historyFixture(t)
	ctx := t.Context()
	const machine, id = "server", "main-chat"
	if err := s.historySync(ctx, store, machine, proto.Session{SessionID: id, Assistant: true, Rev: 100}); err != nil {
		t.Fatal(err)
	}
	before := rt.reads
	if got := s.feedTailSeq(ctx, machine, id); intValue(got) != 6 || rt.reads != before {
		t.Fatalf("current tail = %d, extra source reads = %d", intValue(got), rt.reads-before)
	}
	rt.items = append(rt.items, proto.Item{ID: "new", Seq: 7, Role: "user", Kind: proto.KindText})
	hub.setSessions(machine, proto.Session{SessionID: id, Assistant: true, Rev: 101})
	if got := s.feedTailSeq(ctx, machine, id); intValue(got) != 7 {
		t.Fatalf("new revision anchored at %d", intValue(got))
	}
	hub.setSessions(machine, proto.Session{SessionID: id, Assistant: true, Rev: 100})
	s.historySignal(machine, id)
	if got := s.feedTailSeq(ctx, machine, id); intValue(got) != 7 {
		t.Fatalf("unverified tail anchored at %d", intValue(got))
	}
}
