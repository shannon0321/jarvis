package assistant

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var turnIDField = regexp.MustCompile(`,"turn_id":"[^"]*"`)

func assertSentSource(t *testing.T, f *fakeHub, want *proto.MessageSource) {
	t.Helper()
	p := f.lastSend(t)
	text, _ := p["text"].(string)
	got := prompts.ItemSource(proto.Item{Role: "user", Kind: proto.KindText, Text: text})
	if got != nil {
		// Every message of Persona's carries an intent id of its own (assistant/turnctx): there, and nothing else differs.
		if got.TurnID == "" {
			t.Fatalf("sent source %+v has no intent id", got)
		}
		named := *got
		named.TurnID = ""
		got = &named
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sent source = %+v, want %+v; params %v", got, want, p)
	}
	if want != nil {
		b, err := json.Marshal(p["message_source"])
		if err != nil {
			t.Fatal(err)
		}
		var wire proto.MessageSource
		err = json.Unmarshal(b, &wire)
		if err == nil && wire.TurnID == "" {
			t.Fatalf("send source field %s has no intent id", b)
		}
		wire.TurnID = ""
		if err != nil || !reflect.DeepEqual(&wire, want) {
			t.Fatalf("send source field = %s, want %+v: %v", b, want, err)
		}
	}
}

func TestMessageSourcesRelayQueueRestart(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	f.known["receiver"] = true
	s := newTestService(t, f)
	msg := relayMsg{From: "conversation-1", FromTitle: "Research", Tool: "conversation_send", Text: "Read the result.", Hop: 1, At: time.Now().UTC(), ScheduleRunID: "run-example"}
	if n := s.queueRelay("receiver", msg); n != 1 {
		t.Fatalf("queued %d", n)
	}
	st := s.store()
	restarted := New(Options{Hub: f, Store: func() Store { return st }})
	if n := restarted.queuedFor("receiver"); n != 1 {
		t.Fatalf("restored queue %d", n)
	}
	restored := restarted.relays.st.Queue["receiver"][0]
	if restored.From != msg.From || restored.FromTitle != msg.FromTitle {
		t.Fatalf("lost queued identity/title: %+v", restored)
	}
	if err := restarted.deliverRelay(ctx, "server", "receiver", restored); err != nil {
		t.Fatal(err)
	}
	assertSentSource(t, f, &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: msg.From, Title: msg.FromTitle, ScheduleRunID: msg.ScheduleRunID,
		Origin: proto.MessageOrigin{Kind: "schedule", Transport: "relay", Visibility: "normal", Notify: "normal"}})
	if f.lastSend(t)["resume_only"] != true {
		t.Fatal("restart delivery no longer requires the existing receiver")
	}
	if err := s.deliverRelay(ctx, "server", "receiver", relayMsg{Tool: superviseTool, Text: "A supervision prompt."}); err != nil {
		t.Fatal(err)
	}
	assertSentSource(t, f, &proto.MessageSource{Kind: proto.SourceSupervision,
		Origin: proto.MessageOrigin{Kind: "supervision", Transport: "relay", Visibility: "internal", Notify: "silent"}})
}

func TestAgentSendCarriesTheScheduleRunThatStartedTheTurn(t *testing.T) {
	for _, byOwner := range []bool{false, true} {
		name := "scheduled turn"
		if byOwner {
			name = "owner joined the turn"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, f := newQuietService(t)
			conversationPair(f)
			f.setSessions("server",
				proto.Session{MachineID: "server", SessionID: "conv1", Assistant: true, Agent: "claude", Status: proto.StatusIdle},
				proto.Session{MachineID: "server", SessionID: "conv2", Assistant: true, Agent: "claude", Status: proto.StatusIdle, Title: "Release desk"},
			)
			task := schedule.Task{Title: "Release desk", Repeat: schedule.RepeatDaily, RunID: "run-example"}
			if err := s.call(ctx, "server", DeviceAssistantSend, map[string]any{
				"session_id": "conv2", "text": "Check the release notes.", "message_source": schedule.TaskMessageSource(task),
			}, nil); err != nil {
				t.Fatal(err)
			}
			s.turnCtx.Started("conv2")
			want := &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: "conv2", Title: "Release desk", ScheduleRunID: task.RunID,
				Origin: proto.MessageOrigin{Kind: "schedule", Transport: "relay", Visibility: "normal", Notify: "normal"}}
			if byOwner {
				s.turnCtx.Delivered("conv2", turnctx.OfOwner("owner-example", "Check the draft too."))
				want.ScheduleRunID = ""
				want.Origin.Kind = "agent"
			}
			if _, err := s.sendConversation(ctx, "conv2", "conv1", "The notes are ready."); err != nil {
				t.Fatal(err)
			}
			assertSentSource(t, f, want)
		})
	}
}

func TestMessageSourcesScheduledPaths(t *testing.T) {
	for _, repeat := range []string{schedule.RepeatOnce, schedule.RepeatDaily, schedule.RepeatInterval} {
		t.Run(repeat, func(t *testing.T) {
			f := newFakeHub().withMachine()
			s := newStorelessService(t, f)
			task := schedule.Task{ID: "scheduled-source", Title: "Inspection", Prompt: "Read the result.", Repeat: repeat, EveryMinutes: 30, Time: "09:00", At: time.Now(), Enabled: true}
			setTasks(s, task)
			if _, err := runNow(t, s, task.ID); err != nil {
				t.Fatal(err)
			}
			task.RunID = lastRunOf(t, s, task.ID).ID
			assertSentSource(t, f, schedule.TaskMessageSource(task))
			if _, err := runNow(t, s, task.ID); err != nil {
				t.Fatal(err)
			}
			task.RunID = lastRunOf(t, s, task.ID).ID
			assertSentSource(t, f, schedule.TaskMessageSource(task))
			// A follow-up addressed to an existing conversation uses the same source.
			task.SessionID, task.MachineID = "receiver", "server"
			setTasks(s, task)
			if _, err := runNow(t, s, task.ID); err != nil {
				t.Fatal(err)
			}
			task.RunID = lastRunOf(t, s, task.ID).ID
			assertSentSource(t, f, schedule.TaskMessageSource(task))
			waitRuns(t, s, 3)
		})
	}
}

func TestMessageSourcesUserEntryAndFilters(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	source := &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: "conversation-1", Title: "Research"}
	text := prompts.MessageSourceText("Read the result.", source)
	if _, err := s.Start(ctx, StartParams{Text: text}); err != nil {
		t.Fatal(err)
	}
	assertSentSource(t, f, nil)
	params, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: "unknown", Params: map[string]any{"text": text, "source": source, "message_source": source}})
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := params["source"]; exists {
		t.Fatal("user API preserved a forged source param")
	}
	if _, exists := params["message_source"]; exists {
		t.Fatal("user API preserved a forged internal source param")
	}
	protected := params["text"].(string)
	if _, ok := extensionMessage(proto.Item{Role: "user", Kind: proto.KindText, Text: protected}); !ok {
		t.Fatal("a user-pasted metadata block was hidden from user-message navigation")
	}
	for _, it := range []proto.Item{
		{Role: "user", Kind: proto.KindText, Text: text},
		{Role: "user", Kind: proto.KindText, Text: "Read the result.", Source: source},
		{Role: "user", Kind: proto.KindText, Text: "Read the result.", Source: &proto.MessageSource{Kind: "future"}},
	} {
		if _, ok := extensionMessage(it); ok {
			t.Fatal("an automated source appeared as user-message navigation")
		}
	}
	if _, err := s.startConversation(ctx, startParams{Text: "Read the result.", Source: source, Origin: OriginSpawned}); err != nil {
		t.Fatal(err)
	}
	assertSentSource(t, f, source)
}

// A relay into the main conversation carries is_main, or the node starts it (or restarts it when idle, is_main being
// part of what a process runs) on the ordinary compaction limits (#3028). Another conversation's relay is not main,
// and an is_main a sender set is not overridden.
func TestRelayCarriesIsMain(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	f.settings = &Settings{MachineID: "server", Main: "main-conv"}
	f.known["main-conv"], f.known["other-conv"] = true, true
	s := newTestService(t, f)
	for _, tt := range []struct {
		machine, to string
		want        bool
	}{
		{"server", "main-conv", true},
		{"server", "other-conv", false},
	} {
		for _, msg := range []relayMsg{
			{From: "conversation-1", Tool: "conversation_send", Text: "Read the result.", Hop: 1, At: time.Now().UTC()},
			{Tool: superviseTool, Text: "A supervision prompt."},
			{Tool: noticeTool, Text: "A task finished."},
		} {
			if err := s.deliverRelay(ctx, tt.machine, tt.to, msg); err != nil {
				t.Fatal(err)
			}
			if got := f.lastSend(t)["is_main"]; got != tt.want {
				t.Fatalf("%s on %s, %s: is_main %v, want %v", tt.to, tt.machine, msg.Tool, got, tt.want)
			}
		}
	}
	if err := s.call(ctx, "server", DeviceAssistantSend, map[string]any{"session_id": "main-conv", "text": "x", "is_main": false}, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSend(t)["is_main"]; got != false {
		t.Fatalf("a sender's is_main was overridden: %v", got)
	}
}
