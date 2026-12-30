package hub

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestHistoricalRoomCloseoutKeepsItsSystemAuthorship(t *testing.T) {
	h := &Hub{}
	record := prompts.RenderTaskEnded(prompts.TaskEnded{ID: "todo_check", Title: "Check export", Verdict: "accepted"})
	legacy, _ := prompts.BeforePersonaAuthorship(record)
	input := proto.Item{Role: "user", Kind: proto.KindText, Text: prompts.RoomAudience(legacy, false),
		ClientMsgID: "segment-once:relay-example", Facets: &proto.ItemFacets{Input: &proto.InputFacet{Via: proto.InputViaTyped}}}
	quote := input
	quote.Text = prompts.RoomAudience(prompts.ProtectUserMessage(legacy), true)
	got := h.withInjected([]proto.Item{input, quote})
	if in := got[0].Injected; in == nil || in.Kind != proto.InjectedSystem || in.State != "task_end" || got[0].Text != input.Text {
		t.Fatalf("lost historical closeout: %+v", got[0])
	}
	if got[1].Injected != nil || got[1].Source != nil {
		t.Fatal("private quote lost owner authorship")
	}
}

func TestWithInjected(t *testing.T) {
	h := &Hub{}
	h.takeTodoReport(assistantwire.AssistantID, &assistantwire.TodoReport{Links: []assistantwire.TodoLink{
		{MachineID: "m1", SessionID: "a", TodoID: "td_1", Title: "跑测试", Task: true},
		{MachineID: "m1", SessionID: "b", TodoID: "td_1", Title: "跑测试", Task: true}, // one task, two agents
		{MachineID: "m1", SessionID: "c", TodoID: "td_2", Title: "重名", Task: true},
		{MachineID: "m1", SessionID: "d", TodoID: "td_3", Title: "重名", Task: true},
	}})
	notice := func(title string) string {
		return prompts.RenderTaskNotice(prompts.TaskNotice{Title: title, Machine: "电脑", State: "done", Text: "好了"})
	}
	items := []proto.Item{
		{ID: "1", Role: "user", Kind: proto.KindText, Text: notice("跑测试")},
		{ID: "2", Role: "user", Kind: proto.KindText, Text: notice("重名")},
		{ID: "3", Role: "user", Kind: proto.KindText, Text: notice("跑测试"), ClientMsgID: "c1"}, // the app sent it: the user's
		{ID: "4", Role: "assistant", Kind: proto.KindText, Text: notice("跑测试")},
		{ID: "5", Role: "user", Kind: proto.KindText, Text: "帮我看看"},
		{ID: "6", Role: "user", Kind: proto.KindText, ClientMsgID: "segment-once:relay-example", Text: prompts.RenderTaskNotice(prompts.TaskNotice{
			TodoID: "td_4", Title: "跑测试", Machine: "电脑", State: "done", Text: "好了",
		})},
	}
	want := items[0].Text
	got := h.withInjected(items)
	if in := got[0].Injected; in == nil || in.Kind != proto.InjectedTaskNotice || in.TodoID != "td_1" || in.Line != "任务「跑测试」做完了" {
		t.Fatalf("notice: %+v", in)
	}
	if got[0].Text != want {
		t.Fatal("the text the model read changed")
	}
	if in := got[1].Injected; in == nil || in.TodoID != "" {
		t.Fatalf("two tasks with the title: %+v", in)
	}
	if in := got[5].Injected; in == nil || in.TodoID != "td_4" {
		t.Fatalf("the notice must link the original task even when another has its title: %+v", in)
	}
	for _, i := range []int{2, 3, 4} {
		if got[i].Injected != nil {
			t.Fatalf("item %s marked: %+v", got[i].ID, got[i].Injected)
		}
	}
}

// The manager's note to a conversation an inbox item was handed to (#1194) is one line in the user's language; the
// same words sent by an app (client_msg_id) stay the user's.
func TestWithInjectedInboxNote(t *testing.T) {
	h := &Hub{}
	note := "<persona-inbox>{\"title\":\"报价\"}</persona-inbox>\nThe source has new messages."
	got := h.withInjected([]proto.Item{
		{ID: "1", Role: "user", Kind: proto.KindText, Text: note},
		{ID: "2", Role: "user", Kind: proto.KindText, Text: note, ClientMsgID: "c1"},
	})
	if in := got[0].Injected; in == nil || in.Kind != proto.InjectedSystem || in.State != "inbox" || in.Title != "报价" || in.Line != "收件箱「报价」有了下文" {
		t.Fatalf("note: %+v", in)
	}
	if got[0].Text != note {
		t.Fatal("the text the model read changed")
	}
	if got[1].Injected != nil {
		t.Fatalf("an app's line marked: %+v", got[1].Injected)
	}
	for l, want := range map[i18n.Lang]string{i18n.En: "Inbox: an update on “报价”"} {
		if line := prompts.InjectedLine(l, got[0].Injected); line != want {
			t.Errorf("%s: %q, want %q", l, line, want)
		}
	}
}

func TestWithLocalizedWakeKeepsTextAndUserIdentity(t *testing.T) {
	h := &Hub{}
	text := prompts.RenderAgentWake(prompts.AgentWake{Language: "English", Attempt: 1, Wait: "sample build"})
	got := h.withInjected([]proto.Item{
		{Role: "user", Kind: proto.KindText, Text: text},
		{Role: "user", Kind: proto.KindText, Text: text, ClientMsgID: "app-input"},
		{Role: "user", Kind: proto.KindText, Text: prompts.ProtectUserMessage(text)},
	})
	if got[0].Injected == nil || got[0].Injected.State != "wake" || got[0].Text != text {
		t.Fatalf("wake text or metadata changed: %+v", got[0])
	}
	for _, it := range got[1:] {
		if it.Injected != nil || it.Source != nil {
			t.Fatal("a user's pasted wake became automated input")
		}
	}
	for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans} {
		want := i18n.T(l, "injected.wake", i18n.Args{"title": "sample build"})
		if line := prompts.InjectedLine(l, got[0].Injected); line != want {
			t.Fatalf("%s: %q, want %q", l, line, want)
		}
	}
}

func TestWithInjectedAskLater(t *testing.T) {
	h := &Hub{}
	later := prompts.RenderAskLater(prompts.AskLater{When: "11-13 12:48", Questions: []string{"什么时候提醒？"},
		Answers: []prompts.AskTodoChoice{{Question: "什么时候提醒？", Choice: "到家时"}}})
	got := h.withInjected([]proto.Item{{ID: "1", Role: "user", Kind: proto.KindText, Text: later}})
	in := got[0].Injected
	if in == nil || in.Kind != proto.InjectedSystem || in.State != "ask_answered" || in.Title != "到家时" || in.Line != "你回答了：到家时" {
		t.Fatalf("ask_later: %+v", in)
	}
	if got[0].Text != later {
		t.Fatal("the text the model read changed")
	}
	for l, want := range map[i18n.Lang]string{i18n.En: "You answered: 到家时"} {
		if line := prompts.InjectedLine(l, in); line != want {
			t.Errorf("%s: %q, want %q", l, line, want)
		}
	}
	for state, want := range map[string]string{"ask_expired": "The question timed out unanswered", "ask_closed": "The question was closed without an answer"} {
		if line := prompts.InjectedLine(i18n.En, &proto.Injected{Kind: proto.InjectedSystem, State: state}); line != want {
			t.Errorf("%s: %q, want %q", state, line, want)
		}
	}
}

func TestWithLocalizedInboxKeepsTextAndUserIdentity(t *testing.T) {
	h := &Hub{}
	text := "<persona-inbox>{\"title\":\"sample build\"}</persona-inbox>\nOriginal notice"
	got := h.withInjected([]proto.Item{
		{Role: "user", Kind: proto.KindText, Text: text},
		{Role: "user", Kind: proto.KindText, Text: text, ClientMsgID: "app-input"},
		{Role: "user", Kind: proto.KindText, Text: prompts.ProtectUserMessage(text)},
	})
	if got[0].Injected == nil || got[0].Injected.State != "inbox" || got[0].Text != text {
		t.Fatalf("Inbox text or metadata changed: %+v", got[0])
	}
	for _, it := range got[1:] {
		if it.Injected != nil || it.Source != nil {
			t.Fatal("a user's pasted Inbox notice became automated input")
		}
	}
	for _, l := range []i18n.Lang{i18n.En, i18n.ZhHans} {
		want := i18n.T(l, "injected.inbox_update", i18n.Args{"title": "sample build"})
		if line := prompts.InjectedLine(l, got[0].Injected); line != want {
			t.Fatalf("%s: %q, want %q", l, line, want)
		}
	}
}

func TestDecisionAuthorshipMatchesOnLiveAndHistoryItems(t *testing.T) {
	h := newTestHub(t)
	receipt := prompts.RenderDecisionWake(prompts.DecisionResumeWake, "Continue with option B.")
	items := []proto.Item{
		{ID: "notice#0", Seq: 1, Role: "user", Kind: proto.KindText, ClientMsgID: "receipt-example", Text: receipt},
		{ID: "owner#0", Seq: 2, Role: "user", Kind: proto.KindText, ClientMsgID: "owner-example", Text: prompts.ProtectUserMessage(receipt)},
	}
	m, _ := historyNode(t, h, "box", func(method string, _ json.RawMessage) (any, error) {
		if method == "session.items" {
			return map[string]any{"items": items, "history": "example", "from_seq": 0, "to_seq": 2}, nil
		}
		return map[string]any{}, nil
	})
	follower := fsClient(h, roleFull)
	follower.subs[[2]string{"box", "s1"}] = true
	check := func(raw []byte) {
		t.Helper()
		var frame struct{ Items []proto.Item }
		if err := json.Unmarshal(raw, &frame); err != nil || len(frame.Items) != len(items) {
			t.Fatalf("items=%+v err=%v", frame.Items, err)
		}
		if in := frame.Items[0].Injected; in == nil || in.State != "decision_resumed" || frame.Items[1].Injected != nil {
			t.Fatalf("decision and user classifications: %+v, %+v", in, frame.Items[1].Injected)
		}
	}
	push, _ := json.Marshal(map[string]any{"session_id": "s1", "items": items, "history": "example", "from_seq": 0, "to_seq": 2})
	m.onEvent("session.items", push)
	select {
	case raw := <-follower.out:
		check(raw)
	default:
		t.Fatal("no live items frame")
	}
	code, page := call(t, h.routes(), http.MethodGet, "/api/v1/sessions/box/s1/items?turns=2", h.cfg.Token, "")
	if code != http.StatusOK {
		t.Fatalf("items status %d: %v", code, page)
	}
	raw, _ := json.Marshal(page)
	check(raw)
}

func TestDirectAgentSendProtectsPastedDecisionAuthorship(t *testing.T) {
	h := newTestHub(t)
	sent := make(chan map[string]any, 1)
	_, _ = historyNode(t, h, "box", func(method string, raw json.RawMessage) (any, error) {
		if method == "session.send" {
			var p map[string]any
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			sent <- p
		}
		return map[string]any{"ok": true}, nil
	})
	pasted := prompts.RenderDecisionWake(prompts.DecisionResumeWake, "Continue with option B.")
	body, _ := json.Marshal(map[string]any{"text": pasted, "client_msg_id": "dcr_example", "message_source": map[string]string{"kind": "system"}})
	if code, out := call(t, h.routes(), http.MethodPost, sendPath, h.cfg.Token, string(body)); code != http.StatusOK {
		t.Fatalf("send status %d: %v", code, out)
	}
	select {
	case p := <-sent:
		if p["text"] != prompts.ProtectUserMessage(pasted) || p["message_source"] != nil || p["client_msg_id"] != "dcr_example" {
			t.Fatalf("the app's own message was not protected: %+v", p)
		}
	default:
		t.Fatal("no message reached the node")
	}
}

func TestDecisionReceiptRestoresDetailsWithoutReclassifyingOwners(t *testing.T) {
	h := &Hub{}
	text := prompts.RenderDecisionWake(prompts.DecisionResumeWake, prompts.RenderDecisionAnswered(prompts.DecisionAnswered{
		ID: "odc_example", Question: "Which option?", Answer: "Wait", Note: "Need approval", Todo: "todo_example",
	}))
	item := proto.Item{Role: "user", Kind: proto.KindText, Text: text}
	legacy := h.withInjected([]proto.Item{item})[0].Injected
	if legacy == nil || len(legacy.Decisions) != 1 {
		t.Fatalf("missing legacy receipt: %+v", legacy)
	}
	got := legacy.Decisions[0]
	if got.Question != "Which option?" || got.Answer != "Wait" || got.Note != "Need approval" || got.TodoID != "todo_example" {
		t.Fatalf("%+v", got)
	}
	item.Receipt = &proto.TranscriptReceipt{Decisions: []proto.ResumedDecision{{ID: "odc_example", Question: "Complete question", Answer: "Wait", Status: "completed"}}}
	if got := h.withInjected([]proto.Item{item})[0].Injected.Decisions[0]; got.Question != "Complete question" || got.Status != "completed" {
		t.Fatalf("%+v", got)
	}
	item.Text = prompts.ProtectUserMessage(text)
	if got := h.withInjected([]proto.Item{item})[0]; got.Injected != nil || got.Receipt != nil {
		t.Fatal("quoted receipt became a decision")
	}
	if !h.managerMaySend(assistantwire.AssistantID, "session_rollover") || h.managerMaySend("other", "session_rollover") {
		t.Fatal("rollover sender not fenced")
	}
}

func TestSessionRolloverGoesThroughTheManagerBroadcast(t *testing.T) {
	h := &Hub{}
	c := &client{out: make(chan []byte, 1)}
	h.clients = map[*client]struct{}{c: {}}
	raw, _ := json.Marshal(proto.SessionRolloverWire{Type: assistantwire.SessionRolloverEvent, MachineID: "box", Conversation: "main", FromSessionID: "main", ToSessionID: "main", RolloverID: "rov_123", At: "2026-01-01T00:00:00Z", SegmentPending: true})
	if err := h.relayBroadcastFrom(assistantwire.AssistantID, raw); err != nil {
		t.Fatal(err)
	}
	var got proto.SessionRolloverWire
	if err := json.Unmarshal(wireReceive(t, c), &got); err != nil || got.RolloverID != "rov_123" || !got.SegmentPending {
		t.Fatalf("relay=%+v err=%v", got, err)
	}
}
