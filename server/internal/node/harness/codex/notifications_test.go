package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestInstalledAppServerNotificationsDoNotProduceUnhandledAlerts(t *testing.T) {
	t.Parallel()
	// The fixture methods and required params come from the ServerNotification.json
	// emitted by app-server generate-json-schema for Codex 0.171.0.
	for _, fixture := range []struct {
		dialect string
		count   int
	}{{"codex", 87}} {
		t.Run(fixture.dialect, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile("testdata/" + fixture.dialect + "-server-notifications.json")
			if err != nil {
				t.Fatal(err)
			}
			var notifications map[string]json.RawMessage
			if err := json.Unmarshal(raw, &notifications); err != nil {
				t.Fatal(err)
			}
			if len(notifications) != fixture.count {
				t.Fatalf("schema notifications = %d, want %d", len(notifications), fixture.count)
			}
			for method, params := range notifications {
				t.Run(method, func(t *testing.T) {
					if bytes.Equal(params, []byte("null")) {
						params = nil
					}
					r := NewRuntime(Config{Dialect: fixture.dialect, Clock: clockFixture{}, OnUnhandledEvent: func(e UnhandledEvent) {
						t.Errorf("declared notification was unhandled: %+v", e)
					}})
					s := &companionSession{
						row:    proto.Session{SessionID: "session", SourceThreadID: "fixture-id"},
						turn:   "fixture-id",
						deltas: make(map[string]string),
						live:   make(map[string]int),
					}
					p := &companion{r: r, primary: s, threads: map[string]*companionSession{"fixture-id": s}}
					p.event(Message{Method: method, Params: params})
					for _, item := range s.items {
						if item.Facets != nil && item.Facets.Notice != nil && item.Facets.Notice.Code == proto.NoticeCodeUnknownEvent {
							t.Errorf("declared notification produced a chat alert: %+v", item.Facets.Notice)
						}
					}
				})
			}
		})
	}
}

func TestSafetyBufferingKeepsActiveTurnAndStreamIntact(t *testing.T) {
	t.Parallel()
	now := clockFixture{}.Now()
	var output bytes.Buffer
	r := NewRuntime(Config{Clock: clockFixture{}, OnUnhandledEvent: func(e UnhandledEvent) {
		t.Errorf("buffering was unhandled: %+v", e)
	}})
	r.ctx = t.Context()
	r.peer.Store(rpc.New("fixture", &output))
	t.Cleanup(func() { r.peer.Load().Close(nil) })
	s := &companionSession{
		row:  proto.Session{SessionID: "session", SourceThreadID: "thread", Status: proto.StatusWorking},
		turn: "turn", ready: true, watched: true, deltas: make(map[string]string),
	}
	s.row.SetTurnPhase(proto.TurnPhaseResponding, "")
	r.sessions[s.row.SessionID] = s
	p := &companion{r: r, primary: s, threads: map[string]*companionSession{"thread": s}}
	emit := func(method, params string) { p.event(Message{Method: method, Params: json.RawMessage(params)}) }

	emit("item/agentMessage/delta", `{"threadId":"thread","turnId":"turn","itemId":"answer","delta":"first"}`)
	emit(MethodSafetyBufferingUpdated, `{"threadId":"other","turnId":"turn","model":"fixture","showBufferingUi":true,"reasons":[],"useCases":[]}`)
	emit(MethodSafetyBufferingUpdated, `{"threadId":"thread","turnId":"old","model":"fixture","showBufferingUi":false,"reasons":[],"useCases":[]}`)
	if !s.row.UpdatedAt.IsZero() {
		t.Fatal("unrelated buffering updated the active turn")
	}
	for _, params := range []string{
		`{"threadId":"thread","turnId":"turn","model":"fixture","showBufferingUi":true,"reasons":[],"useCases":[]}`,
		`{"threadId":"thread","turnId":"turn","model":"fixture","showBufferingUi":false,"reasons":[],"useCases":[]}`,
	} {
		s.row.UpdatedAt = time.Time{}
		emit(MethodSafetyBufferingUpdated, params)
		if !s.row.UpdatedAt.Equal(now) || s.row.Status != proto.StatusWorking || s.row.Facets.TurnPhase != proto.TurnPhaseResponding {
			t.Fatalf("buffering changed the open turn: %+v", s.row)
		}
	}
	emit("item/agentMessage/delta", `{"threadId":"thread","turnId":"turn","itemId":"answer","delta":" second"}`)
	if len(s.items) != 0 || !bytes.Contains(output.Bytes(), []byte(`"text":"first second"`)) {
		t.Fatalf("buffering interrupted normal streaming or wrote a chat item: %s", output.Bytes())
	}
}

func TestReasoningDeltasUpsertInPlaceAcrossToolEvents(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	r := NewRuntime(Config{Clock: clockFixture{}, OnUnhandledEvent: func(e UnhandledEvent) {
		t.Errorf("unexpected event: %+v", e)
	}})
	r.ctx = t.Context()
	r.peer.Store(rpc.New("fixture", &output))
	t.Cleanup(func() { r.peer.Load().Close(nil) })
	s := r.newSession(Profile{Name: "fixture"}, t.TempDir())
	s.row.SourceThreadID, s.turn, s.ready, s.watched = "thread", "turn", true, true
	p := &companion{r: r, primary: s, threads: map[string]*companionSession{"thread": s}}
	emit := func(method, params string) {
		p.event(Message{Method: method, Params: json.RawMessage(`{"threadId":"thread","turnId":"turn",` + params + "}")})
	}
	emit("item/reasoning/summaryTextDelta", `"itemId":"thought","summaryIndex":0,"delta":"**Review"`)
	emit("item/started", `"item":{"id":"command","type":"commandExecution","command":"pwd","status":"inProgress"}`)
	emit("item/reasoning/summaryPartAdded", `"itemId":"thought","summaryIndex":1`)
	emit("item/reasoning/summaryTextDelta", `"itemId":"thought","summaryIndex":1,"delta":"**Checking tests**"`)
	emit("item/reasoning/summaryTextDelta", `"itemId":"thought","summaryIndex":0,"delta":"ing changes**"`)
	emit("item/reasoning/textDelta", `"itemId":"thought","contentIndex":0,"delta":"Detailed reasoning"`)

	const summary = "**Reviewing changes**\n\n**Checking tests**"
	if len(s.items) != 2 || s.items[0].ID != "thought" || s.items[0].Kind != proto.KindThinking ||
		s.items[0].Text != summary || s.items[0].Facets.TurnID != "turn" || s.items[1].ID != "command" {
		t.Fatalf("live ordering or summary changed: %+v", s.items)
	}
	if bytes.Contains(output.Bytes(), []byte(`"method":"session.delta"`)) || !bytes.Contains(output.Bytes(), []byte(`"update":true`)) {
		t.Fatalf("reasoning did not use item upserts: %s", output.Bytes())
	}
	emit("item/completed", `"item":{"id":"thought","type":"reasoning","summary":["**Reviewing changes**","**Checking tests**"]}`)
	emit("item/reasoning/summaryTextDelta", `"itemId":"thought","summaryIndex":1,"delta":"late"`)
	if len(s.items) != 2 || s.items[0].Seq != 1 || s.items[0].Text != summary || len(s.reasoning) != 0 {
		t.Fatalf("completed reasoning was duplicated or overwritten: %+v", s.items)
	}
}
