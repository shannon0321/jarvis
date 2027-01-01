package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestMainConversationForkIsRefusedBeforePhysicalDispatch(t *testing.T) {
	s, _, d, _ := logicalPair(t, "codex")
	ctx := t.Context()
	for _, id := range []string{"unswitched-main", "side-chat"} {
		setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", id })
		params, _ := json.Marshal(map[string]string{"session_id": id, "at_item_id": "native-reply"})
		_, handled, err := s.logicalCall(ctx, "server", nodeproto.MethodSessionFork, params)
		var refusal *rpc.Error
		if !handled || !errors.As(err, &refusal) || refusal.Code != "fork_unsupported" {
			t.Fatalf("main %s: handled=%t, err=%v", id, handled, err)
		}
	}
	activatePair(t, d)
	for _, id := range []string{"side-chat", "target-chat"} {
		params, _ := json.Marshal(map[string]string{"session_id": id})
		if _, handled, err := s.logicalCall(ctx, "server", nodeproto.MethodSessionFork, params); !handled || err == nil {
			t.Fatalf("switched main %s: handled=%t, err=%v", id, handled, err)
		}
	}
}

func TestMainConversationDetailsDropLegacyForkCapabilities(t *testing.T) {
	s, _, _, _ := logicalPair(t, "codex")
	const id = "unswitched-main"
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", id })
	caps := &proto.SessionCapabilities{Fork: true, Harness: &proto.HarnessCapabilities{SupportsFork: true}}
	d := &logicalDevices{s: s, Devices: forkProjectionDevices{Devices: s.physicalDevices(), row: proto.Session{SessionID: id, Capabilities: caps}}}
	row, found := d.Session("server", id)
	if !found || row.CanFork || row.Capabilities.Fork || row.Capabilities.Harness.SupportsFork {
		t.Fatalf("main detail retained fork support: %+v", row.Capabilities)
	}
	if !caps.Fork || !caps.Harness.SupportsFork {
		t.Fatal("main detail mutated the underlying capabilities")
	}
}

type forkProjectionDevices struct {
	Devices
	row proto.Session
}

func (d forkProjectionDevices) Session(string, string) (proto.Session, bool) { return d.row, true }

func activatePair(t *testing.T, d *managerstore.Store) *managerstore.LogicalConversation {
	t.Helper()
	ctx := t.Context()
	if err := d.ActivateConversationSegment(ctx, "server", "side-chat", "operation", 1); err != nil {
		t.Fatal(err)
	}
	c, err := d.LogicalConversation(ctx, "server", "side-chat")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLogicalSummaryWaitsOnPausedFakeModel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	_, err := rollover.WaitLogicalSummary(ctx, func() (assistantwire.ModelCompleteResult, error) {
		calls++
		cancel()
		return assistantwire.ModelCompleteResult{}, &rpc.Error{Code: assistantwire.CodeModelPaused, Message: "fake quota pause", Data: json.RawMessage(`{"until":"2099-01-01T00:00:00Z"}`)}
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("pause polled the fake model: %d %v", calls, err)
	}
	calls = 0
	out, err := rollover.WaitLogicalSummary(t.Context(), func() (assistantwire.ModelCompleteResult, error) {
		calls++
		return assistantwire.ModelCompleteResult{Text: "fake summary"}, nil
	})
	if err != nil || calls != 1 || out.Text != "fake summary" {
		t.Fatalf("summary: %+v %v", out, err)
	}
}

func TestLogicalOperationReceiptIsScopedToConversation(t *testing.T) {
	first := &managerstore.LogicalConversation{MachineID: "m", SessionID: "first"}
	second := &managerstore.LogicalConversation{MachineID: "m", SessionID: "second"}
	if logicalNodeOperation(first, "same-id") == logicalNodeOperation(second, "same-id") {
		t.Fatal("two conversations shared a physical start receipt")
	}
	if logicalNodeOperation(first, "same-id") != logicalNodeOperation(first, "same-id") {
		t.Fatal("receipt changed after restart")
	}
}

func TestLogicalPhysicalDeliveryRequiresPositiveRefusalEvidence(t *testing.T) {
	for _, tc := range []struct {
		err     error
		refused bool
	}{
		{errors.New("connection lost after physical dispatch"), false},
		{context.DeadlineExceeded, false},
		{rpc.ErrClosed, false},
		{apierr.ErrOffline, true},
		{rpc.ErrNotSent, true},
		{&rpc.Error{Code: "busy", Data: json.RawMessage(`{"delivered":"unknown","nested":{"delivered":"none"}}`)}, false},
		{&rpc.Error{Code: "busy", Data: json.RawMessage(`{ "delivered" : "none" }`)}, true},
		{&rpc.Error{Code: "start_failed", Message: "start refused", Data: json.RawMessage(`{"delivered":"none"}`)}, true},
	} {
		if got := logicalNotTaken(tc.err); got != tc.refused {
			t.Fatalf("%v: refused=%v want=%v", tc.err, got, tc.refused)
		}
	}
}

func TestLogicalInputIdentityIgnoresRetiredSupervisionField(t *testing.T) {
	first, err := marshalLogicalInput(t.Context(), DeviceSessionSend, map[string]any{"text": "same content", "client_msg_id": "same-id", "supervision_instructions": "old role"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := marshalLogicalInput(t.Context(), DeviceSessionSend, map[string]any{"text": "same content", "client_msg_id": "same-id", "supervision_instructions": "new role"})
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) || strings.Contains(string(first), "role") {
		t.Fatalf("retired field retained in input identity: %s / %s", first, second)
	}
}

func TestRoomSwitchConsumesOldCloseoutWithoutTakingTheFirstOwnerTurn(t *testing.T) {
	s, f, d, c := logicalPair(t, "codex")
	ctx := t.Context()
	s.originSet(ctx, c.MachineID, c.SessionID, OriginRoom, "", "")
	legacy, _ := prompts.BeforePersonaAuthorship(prompts.RenderTaskEnded(prompts.TaskEnded{
		ID: "todo_check", Title: "Check export", Verdict: "accepted"}))
	var sends []string
	f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Text string }
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		sends = append(sends, p.Text)
		return map[string]bool{"ok": true}, nil
	})
	for _, params := range []map[string]string{
		{"once_id": "relay-example", "text": prompts.RoomAudience(legacy, false)},
		{"client_msg_id": "owner", "text": prompts.RoomAudience(legacy, true)},
	} {
		params["session_id"] = c.SessionID
		raw, _ := json.Marshal(params)
		if _, handled, err := s.logicalCall(ctx, c.MachineID, DeviceAssistantSend, raw); err != nil || !handled {
			t.Fatalf("queue input: handled=%v err=%v", handled, err)
		}
	}
	active := activatePair(t, d)
	if err := s.drainLogicalInput(ctx, d, active); err != nil || len(sends) != 0 {
		t.Fatalf("record started a turn: sends=%d err=%v", len(sends), err)
	}
	if err := s.drainLogicalInput(ctx, d, active); err != nil || len(sends) != 1 ||
		!strings.Contains(sends[0], "fake source summary") || !strings.Contains(sends[0], prompts.RoomAudience(legacy, true)) {
		t.Fatalf("owner lost the handoff or quoted text: sends=%d err=%v", len(sends), err)
	}
}

func TestDecisionReplayKeepsAuthorshipAndItsOriginalReceipt(t *testing.T) {
	legacy := prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_example", Question: "Ready?", Answer: "Yes"})
	for _, tc := range []struct{ name, once, previous, body string }{
		{name: "structured", once: "opaque-receipt", body: "Continue with option B."},
		{name: "authored", once: "opaque-old-receipt", previous: prompts.PersonaAuthoredText(legacy), body: legacy},
		{name: "plain", once: "dcr_saved_receipt", previous: legacy, body: legacy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, d, c := logicalPair(t, "codex")
			ctx := t.Context()
			once := tc.once
			marked := prompts.RenderDecisionWake(prompts.DecisionResumeWake, tc.body)
			type send struct {
				Session string `json:"session_id"`
				Client  string `json:"client_msg_id"`
				Once    string `json:"once_id"`
				Text    string `json:"text"`
			}
			var sends []send
			f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
				var p send
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				sends = append(sends, p)
				return map[string]string{"session_id": p.Session}, nil
			})
			deliver := func(text, once string) (result struct{ Queued, Duplicate bool }, err error) {
				raw, _ := json.Marshal(send{Session: c.SessionID, Once: once, Text: text})
				out, handled, err := s.logicalCall(ctx, c.MachineID, DeviceAssistantSend, raw)
				if !handled {
					t.Fatal("decision bypassed the logical conversation")
				}
				if err == nil {
					err = json.Unmarshal(out, &result)
				}
				return result, err
			}
			initial := cmp.Or(tc.previous, marked)
			if reply, err := deliver(initial, once); err != nil || !reply.Queued || reply.Duplicate || len(sends) != 0 {
				t.Fatalf("first admission: %+v, sends=%d, err=%v", reply, len(sends), err)
			}
			if reply, err := deliver(marked, once); err != nil || !reply.Queued || !reply.Duplicate || len(sends) != 0 {
				t.Fatalf("retry while frozen: %+v, sends=%d, err=%v", reply, len(sends), err)
			}
			if err := s.drainLogicalInput(ctx, d, activatePair(t, d)); err != nil {
				t.Fatal(err)
			}
			if reply, err := deliver(marked, once); err != nil || reply.Queued || !reply.Duplicate || len(sends) != 1 {
				t.Fatalf("retry after delivery: %+v, sends=%d, err=%v", reply, len(sends), err)
			}
			replayed := sends[0]
			if replayed.Session != "target-chat" || replayed.Client != "segment-once:"+once || replayed.Once != once ||
				!strings.Contains(replayed.Text, "fake source summary") {
				t.Fatalf("replay lost its target, checkpoint or receipt: %+v", replayed)
			}
			if in := prompts.TranscriptInjection(proto.Item{Role: "user", Kind: proto.KindText, Text: replayed.Text, ClientMsgID: replayed.Client}); in == nil || in.State != "decision_resumed" {
				t.Fatalf("replayed input is ordinary: %+v", replayed)
			}
			if _, err := deliver(marked+" Different input.", once); err == nil || len(sends) != 1 {
				t.Fatalf("receipt accepted different content: sends=%d err=%v", len(sends), err)
			}
			if _, err := deliver(prompts.RenderDecisionWake(prompts.DecisionClarifyWake, tc.body), once); err == nil || len(sends) != 1 {
				t.Fatalf("receipt accepted a different event kind: sends=%d err=%v", len(sends), err)
			}
			if reply, err := deliver(marked, "direct-receipt"); err != nil || reply.Queued || len(sends) != 2 {
				t.Fatalf("direct delivery: %+v, sends=%d, err=%v", reply, len(sends), err)
			}
			if direct := sends[1]; direct.Once != "direct-receipt" || direct.Client != "" || direct.Text != marked {
				t.Fatalf("direct delivery lost native provenance or receipt: %+v", direct)
			}
		})
	}
}

func TestPersonaRelaysKeepTheirDirectClientReceipts(t *testing.T) {
	s, f, d, _ := historyFixture(t, testLogf(t))
	const machine, session = "server", "lead-chat"
	if err := d.AdoptConversation(t.Context(), machine, session, "one", "claude", "h1"); err != nil {
		t.Fatal(err)
	}
	var delivered map[string]any
	f.answerNode(DeviceAssistantSend, func(_ string, raw json.RawMessage) (any, error) {
		delivered = nil
		return map[string]bool{"ok": true}, json.Unmarshal(raw, &delivered)
	})
	for _, relay := range []struct{ once, text string }{
		{"answer", prompts.RenderAskTodoAnswer(prompts.AskTodoAnswer{Dropped: true})},
		{"closed", prompts.RenderAskLater(prompts.AskLater{})},
		{"notice", prompts.RenderTaskNotice(prompts.TaskNotice{TodoID: "todo_example", Title: "Example", State: "done"})},
	} {
		raw, _ := json.Marshal(map[string]string{"session_id": session, "once_id": relay.once, "text": relay.text})
		if _, handled, err := s.logicalCall(t.Context(), machine, DeviceAssistantSend, raw); err != nil || !handled {
			t.Fatalf("logical relay %s: handled=%v err=%v", relay.once, handled, err)
		}
		if delivered["client_msg_id"] != "segment-once:"+relay.once || delivered["once_id"] != relay.once || delivered["text"] != relay.text {
			t.Fatalf("relay %s lost its client receipt: %+v", relay.once, delivered)
		}
	}
}

func logicalPair(t *testing.T, engine string, source ...string) (*Service, *fakeHub, *managerstore.Store, *managerstore.LogicalConversation) {
	t.Helper()
	return logicalPairAt(t, 6, engine, source...)
}

func logicalPairAt(t *testing.T, end int, engine string, source ...string) (*Service, *fakeHub, *managerstore.Store, *managerstore.LogicalConversation) {
	t.Helper()
	s, f, d, _ := historyFixture(t, func(string, ...any) {})
	src := "claude"
	if len(source) > 0 {
		src = source[0]
	}
	ctx := t.Context()
	for _, method := range []string{"assistant.segment.restore", "assistant.segment.retire"} {
		f.answerNode(method, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	}
	f.setSessions("server", proto.Session{SessionID: "side-chat", Assistant: true, Agent: src, Rev: 100}, proto.Session{SessionID: "target-chat", Assistant: true, Agent: engine, Rev: 100})
	if err := d.AdoptConversation(ctx, "server", "side-chat", "one", src, "h1"); err != nil {
		t.Fatal(err)
	}
	p, _ := json.Marshal(logicalSwitchRequest{OperationID: "operation", ExpectedEpoch: 1, MachineID: "server", Launcher: engine, Model: "target-model", Effort: "medium"})
	if err := d.BeginConversationSwitch(ctx, "server", "side-chat", managerstore.ConversationSwitch{OperationID: "operation", ExpectedEpoch: 1, SourceSegment: "one", Request: p}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutConversationHandoff(ctx, "server", "side-chat", "operation", json.RawMessage(`{"summary":"fake source summary","recent":[{"role":"user","text":"same conversation"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := d.PrepareConversationSegment(ctx, "server", "side-chat", "operation", conversationlog.Segment{ID: "two", MachineID: "server", SessionID: "target-chat", Engine: engine, SourceHistory: "h2", Launcher: engine, Model: "target-model", Effort: "medium"}, end); err != nil {
		t.Fatal(err)
	}
	c, err := d.LogicalConversation(ctx, "server", "side-chat")
	if err != nil {
		t.Fatal(err)
	}
	return s, f, d, c
}

func idleRolloverHistory(t *testing.T) (*Service, *fakeHub, *managerstore.Store, *managerstore.LogicalConversation, *historyRuntime) {
	t.Helper()
	s, f, d, old := historyFixture(t, func(string, ...any) {})
	ctx := t.Context()
	const machine, session, operation = "server", "main-chat", "rov_example"
	op := managerstore.ConversationSwitch{OperationID: operation, ExpectedEpoch: 1, SourceSegment: "root", Request: json.RawMessage(`{"automatic":true}`)}
	target := conversationlog.Segment{ID: operation, MachineID: machine, SessionID: "rolled-chat", Engine: "agy"}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(d.AdoptConversation(ctx, machine, session, "root", "agy", old.history))
	check(d.BeginConversationSwitch(ctx, machine, session, op))
	check(d.PrepareConversationSegment(ctx, machine, session, operation, target, 6))
	check(d.ActivateConversationSegment(ctx, machine, session, operation, 1))
	c, err := d.LogicalConversation(ctx, machine, session)
	check(err)
	return s, f, d, c, old
}

func TestAcceptedMissingSuccessorExposesOnlyTheFrozenPreview(t *testing.T) {
	s, f, d, c, old := idleRolloverHistory(t)
	ctx := t.Context()
	target, _ := c.Active()
	if err := d.ResolveConversationSwitch(ctx, c.MachineID, c.SessionID, target.ID, "accepted", ""); err != nil {
		t.Fatal(err)
	}
	missing := &rpc.Error{Code: proto.CodeNotFound, Data: json.RawMessage(`{"reason":"no_transcript"}`)}
	old.items = append(old.items, proto.Item{ID: "later", Seq: 7, Kind: proto.KindText, Role: "assistant", Text: "private tail"})
	var recovered bool
	f.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		switch p.SessionID {
		case c.SessionID:
			return old.page(machine, raw)
		case target.SessionID:
			if !recovered {
				return nil, missing
			}
			next := historyRuntime{history: "recovered", items: []proto.Item{{ID: "actual", Seq: 1, Kind: proto.KindText, Role: "user", Text: "visible"}}}
			return next.page(machine, raw)
		default:
			return nil, errors.New("unrelated session read")
		}
	})
	outside := context.WithValue(ctx, logicalTransportKey{}, devicewire.NodeCall{MachineID: c.MachineID, Method: DeviceSessionItems})
	read := func(ctx context.Context, p historyParams) (historyPage, error) {
		p.SessionID = c.SessionID
		var page historyPage
		err := s.call(ctx, c.MachineID, DeviceSessionItems, p, &page)
		return page, err
	}
	latest := historyParams{Turns: 1, VisibleExchanges: true}
	page, err := read(outside, latest)
	if err != nil || !page.Partial || page.History != c.History || intValue(page.ToSeq) != 6 ||
		len(page.Items) != 2 || page.Items[0].ID != "u3" || page.Items[1].ID != "a3" {
		t.Fatalf("frozen preview: %+v %v", page, err)
	}
	t.Logf("visible prefix ends at %d, rows=%d partial=%t", *page.ToSeq, len(page.Items), page.Partial)
	for _, query := range []struct {
		ctx context.Context
		p   historyParams
	}{{ctx, latest}, {outside, historyParams{Strict: true}}, {outside, historyParams{After: new(6)}}} {
		if _, err := read(query.ctx, query.p); !missingTranscript(err) {
			t.Fatalf("missing target supplied authoritative history: %v", err)
		}
	}
	missing.Data = json.RawMessage(`{"reason":"unknown_session"}`)
	if _, err := read(outside, latest); !errors.Is(err, missing) {
		t.Fatalf("unidentified session was treated as a known missing transcript: %v", err)
	}
	recovered = true
	page, err = read(outside, latest)
	if err != nil || page.Partial || len(page.Items) != 1 || page.Items[0].ID != target.ItemID("actual") || intValue(page.ToSeq) != 7 {
		t.Fatalf("same target did not resume at the original boundary: %+v %v", page, err)
	}
	current, err := d.LogicalConversation(ctx, c.MachineID, c.SessionID)
	if err != nil || current == nil || current.Epoch != c.Epoch || current.Switch != nil || len(current.Segments) != 2 {
		t.Fatalf("preview changed routing: %+v %v", current, err)
	}
}

func TestLogicalRolloverHistoryContinuesAcrossTheFirstNativeRecord(t *testing.T) {
	s, f, d, c, old := idleRolloverHistory(t)
	ctx := t.Context()
	active, _ := c.Active()
	old.items = append(old.items, proto.Item{ID: "private", Seq: 7, Kind: proto.KindText, Role: "assistant"})
	next := &historyRuntime{}
	f.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == active.SessionID {
			if next.history == "" {
				return json.RawMessage(`{"items":[],"has_more":false}`), nil
			}
			return next.page(machine, raw)
		}
		return old.page(machine, raw)
	})

	read := func(after, before *int, from, to int, ids ...string) historyPage {
		t.Helper()
		var page historyPage
		params := historyParams{SessionID: c.SessionID, Limit: 2, After: after, Before: before}
		if err := s.call(ctx, c.MachineID, DeviceSessionItems, params, &page); err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(page.Items))
		for _, it := range page.Items {
			got = append(got, it.ID)
		}
		if page.History != c.History || page.Partial || page.MoreAfter ||
			page.FromSeq == nil || *page.FromSeq != from || page.ToSeq == nil || *page.ToSeq != to || !slices.Equal(got, ids) {
			t.Fatalf("page (%d,%d] with IDs %v: got %+v", from, to, ids, page)
		}
		return page
	}

	latest := read(nil, nil, 4, 6, "u3", "a3")
	if latest.HasMore == nil || !*latest.HasMore {
		t.Fatal("frozen history lost its backward continuation")
	}
	read(nil, new(*latest.FromSeq+1), 2, 4, "u2", "a2")
	read(nil, new(*latest.ToSeq+2), 4, 6, "u3", "a3")

	var watch struct {
		SessionID string `json:"session_id"`
		Since     *int   `json:"since_seq"`
		History   string `json:"history"`
	}
	f.answerNode("session.watch", func(_ string, raw json.RawMessage) (any, error) {
		return map[string]bool{"ok": true}, json.Unmarshal(raw, &watch)
	})
	if err := s.call(ctx, c.MachineID, "session.watch", map[string]any{
		"session_id": c.SessionID, "history": c.History, "since_seq": *latest.ToSeq,
	}, nil); err != nil || watch.SessionID != active.SessionID || watch.Since == nil || *watch.Since != 0 || watch.History != "" {
		t.Fatalf("reconnected watch: %+v, err=%v", watch, err)
	}
	idle := read(latest.ToSeq, nil, 6, 6)

	next.history = "h2"
	next.items = []proto.Item{{ID: "first-input", Seq: 1, Kind: proto.KindText, Role: "user", Text: "Continue"}}
	if err := d.ResolveConversationSwitch(ctx, c.MachineID, c.SessionID, active.ID, "accepted", ""); err != nil {
		t.Fatal(err)
	}
	itemID := active.ItemID("first-input")
	appended := read(idle.ToSeq, nil, 6, 7, itemID)
	if appended.Items[0].Seq != 7 {
		t.Fatalf("first new item lost its logical position: %+v", appended.Items[0])
	}
	read(nil, nil, 5, 7, "a3", itemID)
}

// The line for a running subagent leads to the call that launched it: after a handover too, the row has to name that call
// as the chat does.
func TestLogicalRowNamesACallAsItsChatDoes(t *testing.T) {
	s, f, _, c, old := idleRolloverHistory(t)
	active, _ := c.Active()
	next := &historyRuntime{history: "h2", items: []proto.Item{
		{ID: "input", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Clean up"},
		{ID: "use", Seq: 2, Role: "assistant", Kind: proto.KindToolUse, ToolName: "Agent", ToolUseID: "call-1"},
	}}
	f.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.SessionID == active.SessionID {
			return next.page(machine, raw)
		}
		return old.page(machine, raw)
	})
	devs := &logicalDevices{s: s, Devices: forkProjectionDevices{row: proto.Session{SessionID: active.SessionID,
		Subagents: []proto.Subagent{{ID: "helper", ToolUseID: "call-1", Running: true}}}}}
	var page historyPage
	if err := s.call(t.Context(), c.MachineID, DeviceSessionItems, map[string]any{"session_id": c.SessionID}, &page); err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(page.Items, func(it proto.Item) bool { return it.Kind == proto.KindToolUse })
	s.logicalChanged()
	row, ok := devs.Session(c.MachineID, c.SessionID)
	if at < 0 || !ok || row.SessionID != c.SessionID || len(row.Subagents) != 1 {
		t.Fatalf("no call in the chat, or not the conversation's row: %d, %+v", at, row)
	}
	if got, want := row.Subagents[0].ToolUseID, page.Items[at].ToolUseID; got != want {
		t.Fatalf("the row names the call %q, the chat %q", got, want)
	}
}

func TestLogicalRolloverHistoryRejectsMissingGenerationOutsideIdleSource(t *testing.T) {
	const empty = `{"items":[],"has_more":false}`
	for _, tc := range []struct {
		name, response                   string
		retired, observed, older, strict bool
	}{
		{name: "nonempty", response: `{"items":[{"id":"first-input","seq":1}],"has_more":false}`},
		{name: "malformed empty", response: `{"items":[]}`},
		{name: "partial", response: `{"items":[],"has_more":false,"partial":true}`},
		{name: "claims coverage", response: `{"items":[],"has_more":false,"to_seq":1}`},
		{name: "retired", response: empty, retired: true},
		{name: "observed generation", response: empty, observed: true},
		{name: "older page without a readable latest page", response: empty, older: true},
		{name: "strict read", response: empty, strict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, d, c, old := idleRolloverHistory(t)
			ctx := t.Context()
			active, _ := c.Active()
			if tc.observed {
				if err := d.ObserveConversationSource(ctx, c.MachineID, active.SessionID, "h2"); err != nil {
					t.Fatal(err)
				}
			}
			badSession := active.SessionID
			if tc.retired {
				badSession = c.SessionID
			}
			f.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
				var p historyParams
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				if p.SessionID != badSession {
					return old.page(machine, raw)
				}
				if tc.older && p.Before == nil {
					return nil, &rpc.Error{Code: proto.CodeNotFound}
				}
				return json.RawMessage(tc.response), nil
			})
			p := historyParams{SessionID: c.SessionID, Strict: tc.strict}
			if tc.retired {
				p.Before = new(active.Offset + 1)
			} else if tc.older {
				p.Before = new(active.Offset + 2)
			}
			err := s.call(ctx, c.MachineID, DeviceSessionItems, p, new(historyPage))
			if err == nil || err.Error() != logicalRefusal(ctx, "missing_generation").Error() {
				t.Fatalf("expected missing_generation, got %v", err)
			}
			response := httptest.NewRecorder()
			apierr.Call(response, err)
			if response.Code != http.StatusConflict {
				t.Fatalf("expected HTTP 409, got %d", response.Code)
			}
		})
	}
}

func TestLogicalRangesUseOnlyIntersectingSourcesAndStopAtFoldEnd(t *testing.T) {
	for _, tc := range []struct {
		name, session string
		start, end    int
		first, last   string
	}{
		{"retired", "side-chat", 2, 4, "think#0", "result#0"},
		{"active", "target-chat", 8, 10, "segment:two:think#0", "segment:two:result#0"},
		{"across", "", 4, 8, "result#0", "segment:two:think#0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, d, _ := logicalPair(t, "agy", "agy")
			c := activatePair(t, d)
			f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
				var p historyParams
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				if tc.session != "" && p.SessionID != tc.session {
					t.Errorf("read unrelated session %s", p.SessionID)
				}
				// Native range replies can carry only items and more. Incremental pages have a generation.
				if p.Through != nil {
					return map[string]any{"items": []proto.Item{{ID: "think#0", Seq: 2}}, "more": false}, nil
				}
				token := "h1"
				if p.SessionID == "target-chat" {
					token = "h2"
				}
				rt := historyRuntime{history: token, items: []proto.Item{
					{ID: "input#0", Seq: 1, Kind: proto.KindText, Role: "user", Text: "Read"},
					{ID: "think#0", Seq: 2, Kind: proto.KindThinking, Role: "assistant", Text: "Check"},
					{ID: "tool#0", Seq: 3, Kind: proto.KindToolUse, ToolUseID: "call", ToolName: "Read"},
					{ID: "result#0", Seq: 4, Kind: proto.KindToolResult, ToolUseID: "call", Text: "Done"},
					{ID: "reply#0", Seq: 6, Kind: proto.KindText, Role: "assistant", Text: "Answer"},
					{ID: "past#0", Seq: 7, Kind: proto.KindText, Role: "assistant", Text: "Outside"},
				}}
				return rt.page("", raw)
			})
			params := map[string]any{"session_id": c.SessionID, "from_seq": tc.start, "through_seq": tc.end, "lazy_images": true}
			var page historyPage
			if err := s.call(t.Context(), "server", DeviceSessionItems, params, &page); err != nil {
				t.Fatal(err)
			}
			if page.History != c.History || page.More || len(page.Items) < 3 || page.Items[0].ID != tc.first || page.Items[len(page.Items)-1].ID != tc.last || intValue(page.ToSeq) != tc.end {
				t.Fatalf("wrong range: %+v", page)
			}
			if tc.session != "" {
				params["fold_work"], params["fold_range"], params["from_id"], params["through_id"] = true, true, tc.first, tc.last
				var refresh struct {
					Folded bool         `json:"folded_range"`
					Items  []proto.Item `json:"items"`
				}
				if err := s.call(t.Context(), "server", DeviceSessionItems, params, &refresh); err != nil || !refresh.Folded || len(refresh.Items) != 1 || refresh.Items[0].ID != "fold:"+tc.first || refresh.Items[0].Fold.ThroughID != tc.last {
					t.Fatalf("refresh=%+v err=%v", refresh, err)
				}
			}
		})
	}
}

func TestLogicalInputPositionsMatchBackwardPagesAcrossRollover(t *testing.T) {
	for _, frozen := range []int{725, 730} {
		t.Run(strconv.Itoa(frozen), func(t *testing.T) {
			s, f, d, _ := logicalPairAt(t, frozen, "agy", "agy")
			c := activatePair(t, d)
			f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
				var p historyParams
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				size, token := frozen+1, "h1"
				if p.SessionID == "target-chat" {
					size, token = 730-frozen, "h2"
				}
				id := func(n int) string { return "input-" + strconv.Itoa(n) + "#0" }
				if p.UserInputs {
					idx := proto.UserInputIndex{History: token, Total: size, Inputs: []proto.UserInputPosition{}}
					for n := 1; n <= size; n++ {
						idx.Inputs = append(idx.Inputs, proto.UserInputPosition{ID: id(n), Seq: n, Preview: "Same question"})
					}
					return idx, nil
				}
				end := size
				if p.Before != nil {
					end = min(end, *p.Before-1)
				}
				from := max(0, end-p.Turns)
				var items []proto.Item
				for n := from + 1; n <= end; n++ {
					items = append(items, proto.Item{ID: id(n), Seq: n, Role: "user", Kind: proto.KindText, Text: "Same question"})
				}
				return map[string]any{"history": token, "to_seq": end, "has_more": from > 0, "items": items}, nil
			})
			var index proto.UserInputIndex
			if err := s.call(t.Context(), "server", DeviceSessionItems, map[string]any{"session_id": c.SessionID, "user_inputs": true}, &index); err != nil || index.Total != 730 || index.LogicalSegments != 2 || index.History != c.History {
				t.Fatalf("index=%d err=%v", index.Total, err)
			}
			for _, n := range []int{600, 705, 725, 726, 729} {
				target := index.Inputs[n-1]
				var page historyPage
				if err := s.call(t.Context(), "server", DeviceSessionItems, map[string]any{"session_id": c.SessionID, "before_seq": n + 1, "turns": 7, "visible_exchanges": true}, &page); err != nil {
					t.Fatal(err)
				}
				if page.History != index.History || len(page.Items) != 7 || page.Items[6].ID != target.ID || page.Items[6].Seq != n ||
					target.Seq != n || target.Preview != page.Items[6].Text || page.Items[0].Seq != n-6 {
					t.Fatalf("input %d: target=%+v got=%+v", n, target, page)
				}
			}
		})
	}
}

func TestLogicalRangeResumesInsideTheFrozenSourceBeforeAdvancing(t *testing.T) {
	s, f, d, _ := logicalPair(t, "agy", "agy")
	c := activatePair(t, d)
	f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.After == nil {
			return nil, errors.New("missing versioned cursor")
		}
		token := "h1"
		if p.SessionID == "target-chat" {
			token = "h2"
		}
		end := *p.After + 2
		items := []proto.Item{{ID: "step-" + strconv.Itoa(end-1), Seq: end - 1}, {ID: "step-" + strconv.Itoa(end), Seq: end}}
		return map[string]any{"history": token, "from_seq": *p.After, "to_seq": end, "more_after": true, "items": items}, nil
	})
	for _, tc := range []struct {
		from, to int
		more     bool
	}{{4, 5, true}, {6, 8, false}} {
		var page historyPage
		if err := s.call(t.Context(), "server", DeviceSessionItems, map[string]any{"session_id": c.SessionID, "from_seq": tc.from, "through_seq": 8}, &page); err != nil {
			t.Fatal(err)
		}
		if page.More != tc.more || intValue(page.ToSeq) != tc.to || len(page.Items) != tc.to-tc.from+1 {
			t.Fatalf("from=%d more=%t to=%d items=%d", tc.from, page.More, intValue(page.ToSeq), len(page.Items))
		}
		for i, it := range page.Items {
			if it.Seq != tc.from+i {
				t.Fatalf("unexpected gap at %d", it.Seq)
			}
		}
	}
}

func TestLogicalNewestSixExchangesKeepPayloadReferencesAcrossSegments(t *testing.T) {
	s, _, d, _ := logicalPairAt(t, 12, "agy", "agy")
	c := activatePair(t, d)
	ctx := t.Context()
	for _, current := range []bool{false, true} {
		session, history, count := "side-chat", "h1", 6
		if current {
			session, history, count = "target-chat", "h2", 2
		}
		var items []proto.Item
		for i := 1; i <= count; i++ {
			input := proto.Item{ID: "input-" + strconv.Itoa(i), Seq: 2*i - 1, Kind: proto.KindText, Role: "user", Text: "Inspect"}
			response := proto.Item{ID: "answer-" + strconv.Itoa(i), Seq: 2 * i, Kind: proto.KindText, Role: "assistant", Text: "Done"}
			if i == count {
				if current {
					response.Kind, response.Text, response.Image = proto.KindImage, "", &proto.Image{Lazy: true, Mime: "image/png"}
				} else {
					response.Kind, response.Text, response.FullSize = proto.KindToolResult, strings.Repeat("a", 4096), 9000
				}
			}
			items = append(items, input, response)
		}
		if err := d.PutConversationPage(ctx, conversationlog.ConversationPage{MachineID: "server", SessionID: session, History: history, Revision: 100, Tail: true, ThroughSeq: 2 * count, Items: items}); err != nil {
			t.Fatal(err)
		}
	}
	query := map[string]any{"session_id": c.SessionID, "turns": 6, "visible_exchanges": true, "lazy_images": true}
	var page historyPage
	if err := s.call(ctx, "server", DeviceSessionItems, query, &page); err != nil {
		t.Fatal(err)
	}
	if page.Partial || page.History != c.History || len(page.Items) != 12 || !*page.HasMore || *page.FromSeq != 4 || *page.ToSeq != 16 {
		t.Fatalf("partial=%t positions=%d..%d items=%d", page.Partial, intValue(page.FromSeq), intValue(page.ToSeq), len(page.Items))
	}
	for _, i := range []int{7, 11} {
		it := page.Items[i]
		if it.Stored == nil || it.Stored.History != c.History || it.Stored.SessionID != c.SessionID || it.Stored.ItemID != it.ID || it.Stored.Complete {
			t.Fatalf("missing public reference for %s", it.ID)
		}
	}
	query["before_seq"] = page.Items[0].Seq
	var earlier historyPage
	if err := s.call(ctx, "server", DeviceSessionItems, query, &earlier); err != nil {
		t.Fatal(err)
	}
	if earlier.Partial || *earlier.HasMore || *earlier.ToSeq != *page.FromSeq || len(earlier.Items) != 4 {
		t.Fatalf("earlier: %+v", earlier)
	}
}

func TestLogicalEarlierPagesIgnoreStaleExchangeHints(t *testing.T) {
	s, f, d, _ := logicalPairAt(t, 2, "agy", "agy")
	c := activatePair(t, d)
	ctx := t.Context()
	for _, source := range []struct {
		session, history string
		count            int
	}{{"side-chat", "h1", 2}, {"target-chat", "h2", 6}} {
		var items []proto.Item
		for n := 1; n <= source.count; n++ {
			role := "user"
			if n > 3 {
				role = "assistant"
			}
			items = append(items, proto.Item{ID: strconv.Itoa(n), Seq: n, Role: role, Kind: proto.KindText, Text: "Example"})
		}
		if err := d.PutConversationPage(ctx, conversationlog.ConversationPage{MachineID: "server", SessionID: source.session, History: source.history, Revision: 100, Tail: true, ThroughSeq: source.count, Items: items}); err != nil {
			t.Fatal(err)
		}
	}
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
		t.Error("covered pages must not reread the native source")
		return nil, errors.New("unexpected native read")
	})
	for _, hint := range []any{true, false, nil} {
		if _, err := d.Exec(ctx, "UPDATE conversation_items SET exchange_boundary=$1", hint); err != nil {
			t.Fatal(err)
		}
		query := map[string]any{"session_id": c.SessionID, "turns": 2, "visible_exchanges": true}
		before := 9
		for _, want := range [][]int{{4, 5}, {2, 3}, {1}} {
			var page historyPage
			if err := s.call(ctx, "server", DeviceSessionItems, query, &page); err != nil {
				t.Fatal(err)
			}
			var got []int
			for i, it := range page.Items {
				if it.Seq != want[0]+i {
					t.Fatalf("hint=%v before=%d: unexpected item %d at %d", hint, before, it.Seq, i)
				}
				if it.Role == "user" {
					got = append(got, it.Seq)
				}
			}
			if !slices.Equal(got, want) || len(page.Items) != before-want[0] || page.History != c.History || page.Partial || *page.ToSeq != before-1 || *page.FromSeq != want[0]-1 || *page.HasMore != (want[0] > 1) {
				t.Fatalf("hint=%v before %d: inputs=%v span=(%d,%d] more=%v", hint, before, got, *page.FromSeq, *page.ToSeq, *page.HasMore)
			}
			before = *page.FromSeq + 1
			query["before_seq"] = before
		}
	}
}

func TestLogicalBackwardReadSpendsOnlyRemainingExchangesAcrossFrozenBoundary(t *testing.T) {
	s, f, d, _ := logicalPairAt(t, 5, "agy", "agy")
	c := activatePair(t, d)
	var calls []string
	f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		var p historyParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		calls = append(calls, p.SessionID)
		if !p.VisibleExchanges {
			t.Error("lost visible exchange budget")
		}
		if p.SessionID == "target-chat" {
			if p.Turns != 2 || p.Before != nil {
				t.Errorf("active request: %s", raw)
			}
			return historyPage{History: "h2", HasMore: new(false), ToSeq: new(3), Items: []proto.Item{
				{ID: "input", Seq: 1, Kind: proto.KindText, Role: "user", Text: "Later"},
				{ID: "answer", Seq: 3, Kind: proto.KindText, Role: "assistant", Text: "Done"},
			}}, nil
		}
		if p.Turns != 1 || intValue(p.Before) != 6 {
			t.Errorf("frozen request: %s", raw)
		}
		// A legacy page can omit from_seq. Preserve the whole boundary line
		// and clip private data even if the source returns it.
		return historyPage{History: "h1", HasMore: new(true), ToSeq: new(6), Items: []proto.Item{
			{ID: "question", Seq: 4, Kind: proto.KindText, Role: "user", Text: "Earlier"},
			{ID: "picture", Seq: 4, Kind: proto.KindImage, Role: "user"},
			{ID: "answer", Seq: 5, Kind: proto.KindText, Role: "assistant", Text: "Complete"},
			{ID: "private", Seq: 6, Kind: proto.KindText, Role: "user", Text: "Private tail"},
		}}, nil
	})
	page, err := s.logicalHistoryPage(t.Context(), d, c, historyParams{SessionID: c.SessionID, Turns: 2, VisibleExchanges: true})
	if err != nil || !slices.Equal(calls, []string{"target-chat", "side-chat"}) || page.Partial || !*page.HasMore || *page.FromSeq != 3 || *page.ToSeq != 8 {
		t.Fatalf("calls=%v page=%+v err=%v", calls, page, err)
	}
	want := []string{"question", "picture", "answer", "segment:two:input", "segment:two:answer"}
	if !slices.EqualFunc(page.Items, want, func(item proto.Item, id string) bool { return item.ID == id }) {
		t.Fatalf("wrong logical order: %+v", page.Items)
	}
}

func TestLogicalLegacyAndVisiblePagesCountOneExchangePerSourceLine(t *testing.T) {
	s, _, d, _ := logicalPairAt(t, 0, "agy", "agy")
	c := activatePair(t, d)
	items := []proto.Item{
		{ID: "first", Seq: 1, Role: "user", Kind: proto.KindText, Text: "First"},
		{ID: "answer", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "Answer"},
		{ID: "part1", Seq: 3, Role: "user", Kind: proto.KindText, Text: "Part one"},
		{ID: "part2", Seq: 3, Role: "user", Kind: proto.KindText, Text: "Part two"},
		{ID: "review", Seq: 4, Role: "user", Kind: proto.KindText, Text: "Review", Queued: true, Injected: &proto.Injected{Kind: proto.InjectedSystem, State: "supervise"}},
		{ID: "wake", Seq: 5, Role: "user", Kind: proto.KindText, Text: "Wake", Wake: true},
	}
	if err := d.PutConversationPage(t.Context(), conversationlog.ConversationPage{MachineID: "server", SessionID: "target-chat", History: "h2", Revision: 100, Tail: true, ThroughSeq: 5, Items: items}); err != nil {
		t.Fatal(err)
	}
	for _, visible := range []bool{false, true} {
		page, err := s.logicalHistoryPage(t.Context(), d, c, historyParams{SessionID: c.SessionID, Turns: 2, VisibleExchanges: visible})
		start := 0
		if visible {
			start = 2
		}
		if err != nil || page.Partial || *page.HasMore != visible || *page.FromSeq != start || *page.ToSeq != 5 || len(page.Items) != len(items)-start {
			t.Fatalf("visible=%v page=%+v err=%v", visible, page, err)
		}
	}
}

func TestLogicalRangeStopsAtUnprovenFrozenSuffix(t *testing.T) {
	segments := []conversationlog.Segment{
		{ID: "first", Ordinal: 1, FrozenEnd: new(6)},
		{ID: "next", Ordinal: 2, Offset: 6},
	}
	for _, p := range []historyParams{{After: new(2)}, {From: new(3), Through: new(8)}} {
		page, err := p.LogicalPage("machine", "chat", "generation", segments, func(seg conversationlog.Segment, _ map[string]any) (historyPage, error) {
			if seg.ID != "first" {
				t.Fatal("skipped an unobserved suffix")
			}
			return historyPage{FromSeq: new(2), ToSeq: new(4)}, nil
		})
		if err != nil || !page.Partial || *page.FromSeq != 2 || *page.ToSeq != 4 || page.MoreAfter != (p.After != nil) || page.More != (p.Through != nil) {
			t.Fatalf("gap in frozen source: %+v err=%v", page, err)
		}
	}
}
