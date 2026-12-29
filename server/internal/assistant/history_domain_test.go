package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	ownerbus "github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Count the actual dispatch frames while the native transport runs. The old
// bypass key hid repeated entry from store-call counters.
type historyDispatch struct{ call, logical, durable int }

func currentHistoryDispatch() historyDispatch {
	var pcs [64]uintptr
	stack := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs[:])])
	var counts historyDispatch
	for {
		frame, more := stack.Next()
		switch {
		case strings.HasSuffix(frame.Function, "assistant.(*Service).call"):
			counts.call++
		case strings.HasSuffix(frame.Function, "assistant.(*Service).logicalCall"):
			counts.logical++
		case strings.HasSuffix(frame.Function, "assistant.(*Service).historyCall"):
			counts.durable++
		}
		if !more {
			return counts
		}
	}
}

type historyDevices struct {
	*fleetDevs
	onCall    func(context.Context, string, string, json.RawMessage) (json.RawMessage, error)
	onRequest func(context.Context, devicewire.NodeCall) (any, error)
}

func (d *historyDevices) CallNode(ctx context.Context, machine, method string, raw json.RawMessage) (json.RawMessage, error) {
	return d.onCall(ctx, machine, method, raw)
}

func (d *historyDevices) Request(ctx context.Context, method string, raw json.RawMessage) (any, bool, error) {
	if method != devicewire.MethodCall {
		return nil, false, nil
	}
	var call devicewire.NodeCall
	if err := json.Unmarshal(raw, &call); err != nil {
		return nil, true, err
	}
	out, err := d.onRequest(ctx, call)
	return out, true, err
}

const nativeHistoryPage = `{"history":"source-history","items":[{"id":"question#0","seq":1,"role":"user","kind":"text","text":"example"}],"from_seq":0,"to_seq":1,"has_more":false}`

func TestPhysicalHistorySourceReadsInlineDevicesWithoutDispatchReentry(t *testing.T) {
	ctx := asToolCall(t.Context())
	st := todoTestDB(t)
	physical := &historyDevices{fleetDevs: newFleetDevs()}
	physical.add("box", "Test computer")
	b := NewBusHub(BusOptions{Devices: physical})
	s := New(Options{Hub: b, Store: func() Store { return st }, Devices: physical})
	b.opts.Devices = s.devs // the production Serve assembly installs the logical proxy on the bus
	if _, ok := b.opts.Devices.(*logicalDevices); !ok {
		t.Fatal("fixture did not install logical devices")
	}
	reads := 0
	physical.onCall = func(ctx context.Context, machine, method string, raw json.RawMessage) (json.RawMessage, error) {
		reads++
		if got := currentHistoryDispatch(); got != (historyDispatch{}) {
			t.Errorf("native source entered dispatch: %+v", got)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("native read lost its tool deadline")
		}
		if machine != "box" || method != DeviceSessionItems || string(raw) != `{"session_id":"native"}` {
			t.Errorf("unexpected source request %s %s %s", machine, method, raw)
		}
		return json.RawMessage(nativeHistoryPage), nil
	}
	var page historyPage
	if err := s.historySource(ctx, "box", DeviceSessionItems, map[string]any{"session_id": "native"}, &page); err != nil || reads != 1 || page.History != "source-history" {
		t.Fatalf("native inline read: reads=%d history=%q err=%v", reads, page.History, err)
	}
}

func TestPhysicalHistorySourceStrictRemoteReadHonorsDeletionBeforeAndAfterTransport(t *testing.T) {
	ctx := t.Context()
	s, hub, st, _ := historyFixture(t)
	params := map[string]any{"session_id": "side-chat", "strict_read": true}
	reads := 0
	hub.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		reads++
		if got := currentHistoryDispatch(); got != (historyDispatch{call: 1}) {
			t.Errorf("strict source re-entered dispatch: %+v", got)
		}
		if string(raw) != `{"session_id":"side-chat","strict_read":true}` {
			t.Errorf("strict source received %s", raw)
		}
		if err := st.PutConversationDeletion(ctx, "server", "side-chat", json.RawMessage(`{"machine_id":"server","session_id":"side-chat"}`)); err != nil {
			return nil, err
		}
		return json.RawMessage(nativeHistoryPage), nil
	})
	var page historyPage
	var gone *rpc.Error
	err := s.call(ctx, "server", DeviceSessionItems, params, &page)
	if !errors.As(err, &gone) || gone.Code != "conversation_deleted" || reads != 1 || page.History != "" {
		t.Fatalf("mid-read deletion: reads=%d history=%q err=%v", reads, page.History, err)
	}
	err = s.historySource(ctx, "server", DeviceSessionItems, params, &page)
	if !errors.As(err, &gone) || gone.Code != "conversation_deleted" || reads != 1 {
		t.Fatalf("pre-read deletion: reads=%d err=%v", reads, err)
	}
}

func TestPhysicalHistorySourceFillsDurablePageWithoutReenteringIt(t *testing.T) {
	ctx := t.Context()
	s, hub, store, runtime := historyFixture(t)
	reads := 0
	hub.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
		reads++
		if got := currentHistoryDispatch(); got != (historyDispatch{call: 1, durable: 1}) {
			t.Errorf("durable source re-entered dispatch: %+v", got)
		}
		if strings.Contains(string(raw), "fold_work") || !strings.Contains(string(raw), `"future":9007199254740993`) {
			t.Errorf("native query: %s", raw)
		}
		return runtime.page(machine, raw)
	})
	var page historyPage
	if err := s.call(ctx, "server", DeviceSessionItems, map[string]any{"session_id": "main-chat", "fold_work": true, "future": int64(9007199254740993)}, &page); err != nil || reads != 1 || page.History != "h1" {
		t.Fatalf("durable read: reads=%d history=%q err=%v", reads, page.History, err)
	}
	waitFor(t, "durable page persists after the reply", func() bool {
		kept, err := store.ConversationHistory(ctx, "server", "main-chat")
		return err == nil && kept != nil && kept.History == page.History
	})
}

func TestPhysicalHistorySourceKeepsLogicalNodeCallAuthority(t *testing.T) {
	ctx := t.Context()
	_, _, st, _ := logicalPair(t, "codex")
	root := activatePair(t, st)
	physical := &historyDevices{fleetDevs: newFleetDevs()}
	physical.add("server", "Test computer")
	b := NewBusHub(BusOptions{Devices: physical})
	s := New(Options{Hub: b, Store: func() Store { return st }, Devices: physical})
	b.svc, b.opts.Devices = s, s.devs
	b.helloOnce.Do(func() { close(b.helloed) })
	call := devicewire.NodeCall{
		MachineID: "server", Method: DeviceSessionItems, Params: json.RawMessage(`{"session_id":"side-chat","strict_read":true,"turns":1}`),
		Caller:    &devicewire.Caller{Kind: "owner", Issuer: "fixture", CredentialID: "owner-app"},
		TimeoutMS: 1250, Request: "source-read",
	}
	reads := 0
	physical.onRequest = func(_ context.Context, got devicewire.NodeCall) (any, error) {
		reads++
		if frames := currentHistoryDispatch(); frames != (historyDispatch{logical: 1}) {
			t.Errorf("logical source re-entered dispatch: %+v", frames)
		}
		var params historyParams
		if err := json.Unmarshal(got.Params, &params); err != nil || params.SessionID != "target-chat" || !params.Strict {
			t.Errorf("physical logical request: %s (%v)", got.Params, err)
		}
		got.Params = call.Params // projection changes source parameters, not the envelope
		if !reflect.DeepEqual(got, call) {
			t.Errorf("lost logical transport metadata: got %+v, want %+v", got, call)
		}
		return json.RawMessage(strings.Replace(nativeHistoryPage, "source-history", "h2", 1)), nil
	}
	raw, _ := json.Marshal(call)
	result, err := b.answer(ctx, devicewire.MethodCall, raw)
	var page historyPage
	out, ok := result.(json.RawMessage)
	if err != nil || !ok || json.Unmarshal(out, &page) != nil || reads != 1 || len(page.Items) != 1 || page.History != root.History {
		t.Fatalf("logical read: reads=%d result=%s err=%v", reads, out, err)
	}
	call.Params = json.RawMessage(`{"session_id":"target-chat","strict_read":true}`)
	raw, _ = json.Marshal(call)
	if _, err := b.answer(ctx, devicewire.MethodCall, raw); err == nil || reads != 1 {
		t.Fatalf("private segment lookup reached the native transport: reads=%d err=%v", reads, err)
	}
}

func TestPhysicalHistorySourceReachesRemoteOwnerBusWithoutProjectedFleet(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	st := todoTestDB(t)
	if err := st.AdoptConversation(ctx, "remote", "native", "segment", "codex", "source-history"); err != nil {
		t.Fatal(err)
	}
	requests := make(chan DeviceCall, 2)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conn := ownerbus.NewConn(r.Context(), ws)
		peer := rpc.New("test owner hub", conn)
		peer.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
			switch method {
			case assistantwire.MethodHello:
				return map[string]any{}, nil
			case assistantwire.MethodDevice:
				var call DeviceCall
				if err := json.Unmarshal(raw, &call); err != nil {
					return nil, err
				}
				requests <- call
				return json.RawMessage(nativeHistoryPage), nil
			default:
				return nil, &rpc.Error{Code: "unknown_method", Message: method}
			}
		}
		_ = peer.Serve(r.Context(), conn)
	}))
	defer remote.Close()
	physical := newFleetDevs()
	physical.add("local", "Test computer")
	b := NewBusHub(BusOptions{Hub: remote.URL, Token: "fixture", Devices: physical})
	s := New(Options{Hub: b, Store: func() Store { return st }, Devices: physical})
	b.opts.Devices = s.devs
	if !b.opts.Devices.Has("remote") || physical.Has("remote") {
		t.Fatal("fixture must distinguish the public and physical fleets")
	}
	done := make(chan error, 1)
	go func() { done <- b.client.Run(ctx) }()
	defer func() { cancel(); <-done }()
	if err := b.client.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	var page historyPage
	if err := s.historySource(ctx, "remote", DeviceSessionItems, map[string]any{"session_id": "native"}, &page); err != nil || page.History != "source-history" {
		t.Fatalf("owner bus read: history=%q err=%v", page.History, err)
	}
	select {
	case call := <-requests:
		if call.Device != "remote" || call.Method != DeviceSessionItems || string(call.Params) != `{"session_id":"native"}` {
			t.Fatalf("owner bus received %+v", call)
		}
	default:
		t.Fatal("owner bus did not receive a source request")
	}
	if len(requests) != 0 {
		t.Fatal("owner bus received repeated source requests")
	}
}

func TestPhysicalHistorySourceReadsFullInlineViewFromNativeItem(t *testing.T) {
	ctx := t.Context()
	s, hub, st, _ := historyFixture(t)
	const machine, sid, id = "server", "main-chat", "native#1"
	const seq = 9
	hub.setSessions(machine, proto.Session{SessionID: sid, Assistant: true, Launcher: "agy", Status: proto.StatusDone, Rev: seq})
	text := "Example choices\n```persona-view\n" +
		`{"fallback":"Choose","sections":[{"items":[{"type":"row","title":"One","action":{"id":"one","reply":"Example choice"}}]}]}` +
		"\n```"
	full := proto.Item{ID: id, Seq: seq, Role: "assistant", Kind: proto.KindText, Text: text}
	truncated := full
	truncated.Text, truncated.FullSize = "Example choices", len(text)
	tailReads, itemReads := 0, 0
	hub.answerNode(DeviceSessionItems, func(_ string, _ json.RawMessage) (any, error) {
		tailReads++
		if got := currentHistoryDispatch(); got != (historyDispatch{}) {
			t.Errorf("inline tail re-entered dispatch: %+v", got)
		}
		end := seq
		return historyPage{Items: []proto.Item{truncated}, ToSeq: &end}, nil
	})
	hub.answerNode("session.item", func(_ string, raw json.RawMessage) (any, error) {
		itemReads++
		if got := currentHistoryDispatch(); got != (historyDispatch{}) {
			t.Errorf("inline item re-entered dispatch: %+v", got)
		}
		if string(raw) != `{"item_id":"native#1","session_id":"main-chat"}` {
			t.Errorf("wrong inline item: %s", raw)
		}
		return full, nil
	})
	s.reconcileInlineMain(ctx, SessionRef{MachineID: machine, SessionID: sid})
	keys, err := st.AssistantViewBlockKeys(ctx, sid)
	if err != nil || tailReads != 1 || itemReads != 1 || len(keys) != 1 || keys[0] != id+"/0" {
		t.Fatalf("inline source: tail=%d items=%d keys=%v err=%v", tailReads, itemReads, keys, err)
	}
}

type receiptReads struct {
	*managerstore.Store
	keys []string
}

func (st *receiptReads) TranscriptReceipts(ctx context.Context, machine, session string, ids []string) (map[string]proto.TranscriptReceipt, error) {
	st.keys = append(st.keys, ids...)
	return st.Store.TranscriptReceipts(ctx, machine, session, ids)
}

func TestDeviceHistoryReadsOnlyAuthoredReceiptsAndPreservesOpaqueFields(t *testing.T) {
	ctx := t.Context()
	st := &receiptReads{Store: todoTestDB(t)}
	physical := &historyDevices{fleetDevs: newFleetDevs()}
	physical.add("box", "Test computer")
	b := NewBusHub(BusOptions{Devices: physical})
	s := New(Options{Hub: b, Store: func() Store { return st }, Devices: physical})
	b.svc, b.opts.Devices = s, s.devs
	b.helloOnce.Do(func() { close(b.helloed) })

	const words = "same words decision_resumed rov_dead"
	wake := prompts.RenderDecisionWake(prompts.DecisionResumeWake, words)
	key := prompts.DecisionReceiptID(wake)
	if err := st.PutTranscriptReceipt(ctx, "box", "chat", key, proto.TranscriptReceipt{Decisions: []proto.ResumedDecision{{ID: "decision", Answer: "Wait"}}}); err != nil {
		t.Fatal(err)
	}
	var source json.RawMessage
	physical.onRequest = func(_ context.Context, request devicewire.NodeCall) (any, error) {
		if request.Request != "fixture" || request.TimeoutMS != 1250 {
			t.Fatal("native read lost the caller envelope")
		}
		return source, nil
	}
	read := func(method, params, input string) json.RawMessage {
		t.Helper()
		source = json.RawMessage(input)
		raw, _ := json.Marshal(devicewire.NodeCall{MachineID: "box", Method: method, Params: json.RawMessage(params), Request: "fixture", TimeoutMS: 1250})
		result, err := b.answer(ctx, devicewire.MethodCall, raw)
		out, ok := result.(json.RawMessage)
		if err != nil || !ok || !json.Valid(out) || string(source) != input {
			t.Fatalf("invalid reply or modified source from %s: %v", method, err)
		}
		if _, err := rpc.Marshal(out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	item := func(id, text string) string {
		encoded, _ := json.Marshal(text)
		return `{"id":"` + id + `","role":"user","kind":"text","text":` + string(encoded) + `,"source":{"kind":"system","future":{"counter":9007199254740993}},"queued":false}`
	}
	const params = `{"session_id":"chat","strict_read":true}`
	plain := item("one", words) + "," + item("two", words) + "," + item("paste", prompts.ProtectUserMessage(wake))
	page := `{ "items": [` + plain + `], "extra": false }`
	if got := read(DeviceSessionItems, params, page); string(got) != page || len(st.keys) != 0 {
		t.Fatalf("ordinary words triggered projection: %s %v", got, st.keys)
	}
	authored := item("wake", wake)
	index := `{"history":"v1","inputs":[],"total":0,"items":[` + authored + `]}`
	if got := read(DeviceSessionItems, `{"session_id":"chat","user_inputs":true}`, index); string(got) != index || len(st.keys) != 0 {
		t.Fatal("a position index entered receipt projection")
	}
	mixed := `{"items":[` + plain + "," + authored + `],"extra":false}`
	raw := read(DeviceSessionItems, params, mixed)
	var got historyPage
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Items) != 4 || len(st.keys) != 1 || st.keys[0] != key ||
		!strings.Contains(string(raw), `"extra":false`) || strings.Contains(string(raw), `"ts":`) || strings.Count(string(raw), `"queued":false`) != 4 || strings.Count(string(raw), `"counter":9007199254740993`) != 4 {
		t.Fatalf("page lost identity or opaque data: %s %v", raw, err)
	}
	for i, it := range got.Items {
		if (it.Receipt != nil) != (i == 3) {
			t.Fatalf("wrong receipt for item %d", i)
		}
	}
	raw = read("session.item", `{"session_id":"chat","item_id":"wake"}`, authored)
	var full proto.Item
	if err := json.Unmarshal(raw, &full); err != nil || full.Receipt == nil || !reflect.DeepEqual(full.Receipt, got.Items[3].Receipt) ||
		len(st.keys) != 2 || !strings.Contains(string(raw), `"counter":9007199254740993`) {
		t.Fatalf("full item lost receipt or opaque data: %s %v", raw, err)
	}
}

func TestLogicalReceiptMatchesAcrossLivePageAndFullItem(t *testing.T) {
	ctx := t.Context()
	s, hub, store, _ := logicalPair(t, "codex")
	root := activatePair(t, store)
	const words = "same words decision_resumed rov_dead"
	text := prompts.RenderDecisionWake(prompts.DecisionResumeWake, words)
	key := prompts.DecisionReceiptID(text)
	receipt := proto.TranscriptReceipt{Decisions: []proto.ResumedDecision{{ID: "decision", Answer: "Wait"}}}
	if err := store.PutTranscriptReceipt(ctx, root.MachineID, root.SessionID, key, receipt); err != nil {
		t.Fatal(err)
	}
	items := []proto.Item{
		{ID: "one", Seq: 1, Role: "user", Kind: proto.KindText, Text: words},
		{ID: "two", Seq: 2, Role: "user", Kind: proto.KindText, Text: words},
		{ID: "wake", Seq: 3, Role: "user", Kind: proto.KindText, Text: text},
	}
	source := map[string]any{"session_id": "target-chat", "history": "h2", "from_seq": 0, "to_seq": 3, "items": items, "future": true}
	hub.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) { return source, nil })
	hub.answerNode("session.item", func(string, json.RawMessage) (any, error) { return items[2], nil })
	raw, _ := json.Marshal(source)
	if s.NodeEvent("server", DeviceSessionItems, raw) {
		t.Fatal("logical event escaped through the physical route")
	}
	live := lastHistoryEvent(t, hub)
	var event, page historyPage
	if err := json.Unmarshal(live.Params, &event); err != nil || !strings.Contains(string(live.Params), `"future":true`) {
		t.Fatalf("missing live projection: %s %v", live.Params, err)
	}
	if err := s.call(ctx, "server", DeviceSessionItems, map[string]any{"session_id": root.SessionID, "after_seq": 6, "strict_read": true}, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 || !reflect.DeepEqual(event.Items, page.Items) || event.History != root.History || page.History != root.History ||
		page.Items[0].Receipt != nil || page.Items[1].Receipt != nil || !reflect.DeepEqual(page.Items[2].Receipt, &receipt) {
		t.Fatalf("live and history disagree: %+v / %+v", event, page)
	}
	var full proto.Item
	if err := s.call(ctx, "server", "session.item", map[string]any{"session_id": root.SessionID, "item_id": "segment:two:wake", "strict_read": true}, &full); err != nil || !reflect.DeepEqual(full, page.Items[2]) {
		t.Fatalf("full item disagrees with the projected page: %+v %v", full, err)
	}
}

func TestNativeReceiptsStayOutOfDurableSourceAndSurviveOfflineReads(t *testing.T) {
	ctx := t.Context()
	s, hub, st, rt := historyFixture(t)
	const session = "main-chat"
	rt.items[0].Text = prompts.RenderDecisionWake(prompts.DecisionResumeWake, "Continue.")
	receipt := proto.TranscriptReceipt{Decisions: []proto.ResumedDecision{{ID: "decision", Answer: "Wait"}}}
	if err := st.PutTranscriptReceipt(ctx, "server", session, prompts.DecisionReceiptID(rt.items[0].Text), receipt); err != nil {
		t.Fatal(err)
	}
	if err := s.historySync(ctx, st, "server", proto.Session{SessionID: session, Rev: 100}); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"session_id": session}
	var page historyPage
	if err := s.call(ctx, "server", DeviceSessionItems, params, &page); err != nil || page.Partial || len(page.Items) != len(rt.items) || !reflect.DeepEqual(page.Items[0].Receipt, &receipt) {
		t.Fatalf("fresh page: %+v %v", page, err)
	}
	var full proto.Item
	if err := s.call(ctx, "server", "session.item", map[string]string{"session_id": session, "item_id": rt.items[0].ID}, &full); err != nil || !reflect.DeepEqual(full.Receipt, &receipt) {
		t.Fatalf("full item: %+v %v", full, err)
	}
	plain, _ := json.Marshal(map[string]any{"session_id": session, "items": rt.items[1:]})
	if !s.NodeEvent("server", DeviceSessionItems, plain) {
		t.Fatal("ordinary native page must be relayed unchanged")
	}
	live, _ := json.Marshal(map[string]any{"session_id": session, "items": rt.items, "future": false})
	if s.NodeEvent("server", DeviceSessionItems, live) {
		t.Fatal("receipt-bearing event was forwarded twice")
	}
	event := lastHistoryEvent(t, hub)
	var pushed historyPage
	if err := json.Unmarshal(event.Params, &pushed); err != nil || !reflect.DeepEqual(pushed.Items, page.Items) || !strings.Contains(string(event.Params), `"future":false`) {
		t.Fatalf("live projection: %s %v", event.Params, err)
	}
	rt.offline = true
	if err := s.call(ctx, "server", DeviceSessionItems, params, &page); err != nil || !page.Partial || len(page.Items) != len(rt.items) || !reflect.DeepEqual(page.Items[0].Receipt, &receipt) {
		t.Fatalf("offline page: %+v %v", page, err)
	}
	var handoff mainHandoff
	if err := s.call(ctx, "server", DeviceAssistantHandoff, params, &handoff); err != nil || !handoff.Partial || handoff.Summary != "source engine compaction" {
		t.Fatalf("offline handoff: %+v %v", handoff, err)
	}
	row, err := st.ConversationItem(ctx, "server", session, rt.history, rt.items[0].ID)
	if err != nil || row == nil || row.Item.Receipt != nil {
		t.Fatalf("display receipt persisted as native content: %+v %v", row, err)
	}
}

func lastHistoryEvent(t *testing.T, hub *fakeHub) devicewire.NodeEvent {
	t.Helper()
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for i := len(hub.told) - 1; i >= 0; i-- {
		if told := hub.told[i]; told.event == devicewire.EventNode {
			var event devicewire.NodeEvent
			if err := json.Unmarshal(told.params, &event); err != nil {
				t.Fatal(err)
			}
			return event
		}
	}
	t.Fatal("no relayed node event")
	return devicewire.NodeEvent{}
}
