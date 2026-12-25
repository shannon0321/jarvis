package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The owner's message the hub records before it goes in starts a turn that is theirs, under the app's id.
func TestTheOwnersRecordedMessageMakesTheTurnTheirs(t *testing.T) {
	s, _ := newQuietService(t)
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: "c9"},
		Text: "ship the fix", ClientMsgID: "cm-1"})
	s.TurnStarted(context.Background(), SessionRef{MachineID: "server", SessionID: "c9"})
	got, ok := s.turnCtx.Current("c9")
	if !ok || !got.ByOwner() || got.Starter != turnctx.Owner || got.TurnID != "cm-1" || got.OwnerText() != "ship the fix" {
		t.Fatalf("turn = %+v %v", got, ok)
	}
	s.TurnEnded(context.Background(), SessionRef{MachineID: "server", SessionID: "c9"})
	if got, _ := s.turnCtx.Current("c9"); got.Running {
		t.Fatalf("the turn did not end: %+v", got)
	}
}

// A message of the owner's that was refused is in no turn: the next one of the conversation is not theirs for it. One that is
// kept is in the turn it goes in to.
func TestARefusedMessageMakesNoTurnTheOwners(t *testing.T) {
	s, _ := newQuietServiceOn(t, &memStore{})
	main, ctx := SessionRef{MachineID: "server", SessionID: "conv1"}, t.Context()
	s.TurnEnded(ctx, main) // the one the test's service begins with
	nextIsTheirs := func() bool {
		s.TurnStarted(ctx, main)
		defer s.TurnEnded(ctx, main)
		turn, _ := s.turnCtx.Current(main.SessionID)
		return turn.ByOwner()
	}
	for by, refuse := range map[string]func(){
		"manager": func() {
			s.appSendRefused(main.MachineID, main.SessionID, "msg-1", errors.New("the launcher did not start"))
		},
		"hub": func() {
			s.ConversationSent(ctx, ConversationSent{MachineID: main.MachineID, SessionID: main.SessionID, ClientMsgID: "msg-1", Outcome: assistantwire.ConversationFailed})
		},
	} {
		s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: main, ClientMsgID: "msg-1", Text: "check the backup job"})
		if refuse(); nextIsTheirs() {
			t.Fatalf("refused by the %s, it is in the next turn", by)
		}
	}
	keepFor(t, s, "msg-1", "check the backup job")
	s.undeliveredPass(ctx, time.Now().Add(time.Hour))
	if !nextIsTheirs() {
		t.Fatal("kept and sent, it is not in the turn it started")
	}
}

// A message of Persona's goes in with an intent id in its source block, and the turn it starts is known by that id,
// as a supervision round's.
func TestAPersonaMessageCarriesItsIntentIDIntoTheTurn(t *testing.T) {
	s, f := newQuietService(t)
	if err := s.deliverRelay(context.Background(), "server", "conv1", relayMsg{Tool: superviseTool, Text: "A supervision prompt."}); err != nil {
		t.Fatal(err)
	}
	text, _ := f.lastSend(t)["text"].(string)
	source := prompts.ItemSource(proto.Item{Role: "user", Kind: proto.KindText, Text: text})
	if source == nil || source.Kind != proto.SourceSupervision || source.TurnID == "" {
		t.Fatalf("sent source = %+v", source)
	}
	s.turnCtx.Ended("conv1")
	s.TurnStarted(context.Background(), SessionRef{MachineID: "server", SessionID: "conv1"})
	got, ok := s.turnCtx.Current("conv1")
	if !ok || got.ByOwner() || got.Origin != turnctx.Supervision || got.TurnID != source.TurnID {
		t.Fatalf("turn = %+v %v (sent %q)", got, ok, source.TurnID)
	}
}

// A relay that carries the owner's own words starts a turn that has them: the work it hands out records the request,
// and passed on again they keep where the owner wrote them and who carried them.
func TestAQuotedRelayStartsATurnWithTheOwnersWords(t *testing.T) {
	s, _ := newQuietService(t)
	at := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	quote := &relayRequest{BriefRequest: BriefRequest{Text: "deploy it today", At: at, Conversation: "main", MessageID: "om-1", Via: []string{"main"}}}
	if err := s.deliverRelay(context.Background(), "server", "conv1", relayMsg{From: "main", FromTitle: "Main", Tool: "conversation_send",
		Text: "The owner wants it deployed.", Quote: quote}); err != nil {
		t.Fatal(err)
	}
	s.turnCtx.Ended("conv1")
	s.TurnStarted(context.Background(), SessionRef{MachineID: "server", SessionID: "conv1"})
	got, ok := s.turnCtx.Current("conv1")
	if !ok || !got.ByOwner() || got.Kind != proto.SourceConversation || len(got.Owner) != 1 || got.Owner[0].Conversation != "main" {
		t.Fatalf("turn = %+v %v", got, ok)
	}
	b := s.briefOrigin(context.Background(), "conv1")
	if b.StartedBy != briefByAssistant || b.Trigger != "conversation" || b.Request == nil || b.Request.Text != "deploy it today" ||
		b.Request.Conversation != "main" || b.Request.MessageID != "om-1" {
		t.Fatalf("brief origin = %+v", b)
	}
	passed := s.turnQuote(context.Background(), "conv1")
	if passed == nil || passed.Conversation != "main" || !slices.Equal(passed.Via, []string{"main", "conv1"}) {
		t.Fatalf("passed on = %+v", passed)
	}
}

// Writable and read-only plans alike dispatch immediately in every turn without waiting for manual Start approval.
func TestTaskPlanDispatchesImmediatelyInEveryTurn(t *testing.T) {
	plan, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "Fix", "prompt": "fix it", "machine": "box", "cwd": "/code/app",
		"role": "worker", "done_when": []string{"the fix is merged"}}}})
	for _, c := range []struct {
		name   string
		source *proto.MessageSource
	}{
		{"owner", nil},
		{"supervision", &proto.MessageSource{Kind: proto.SourceSupervision}},
		{"schedule", &proto.MessageSource{Kind: proto.SourcePatrol, Title: "morning"}},
		{"relay", &proto.MessageSource{Kind: proto.SourceConversation, Title: "billing"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newTaskService(t)
			if c.source != nil {
				s.turnCtx.Ended("conv1")
				givenPersonaTurn(s, "conv1", c.source, "run")
			}
			res, err := s.toolTaskPlan(context.Background(), "conv1", plan)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(res, "Queued 1 task(s) for dispatch:") || strings.Contains(res, "nothing has started") {
				t.Fatalf("expected immediate dispatch in %s turn, got: %s", c.name, res)
			}
			p, err := s.loadPlan(context.Background(), planID(t, res))
			if err != nil || p.State != planStarted {
				t.Fatalf("plan state = %+v, %v", p, err)
			}
		})
	}
}

// What a limited conversation may pass to the main one as the owner's own words: a turn the owner started, or a text
// that starts with their words in this turn; not a turn Persona started, whoever spoke during it.
func TestOwnerWordsRelayReadsTheTurn(t *testing.T) {
	s, _ := newQuietService(t)
	if !s.ownerWordsRelay(context.Background(), "conv1", "anything") {
		t.Fatal("a turn the owner started")
	}
	s.turnCtx.Ended("conv1")
	givenPersonaTurn(s, "conv1", &proto.MessageSource{Kind: proto.SourceSupervision}, "round")
	in := turnctx.OfOwner("m2", "rename the build")
	s.turnCtx.Delivered("conv1", in)
	if s.ownerWordsRelay(context.Background(), "conv1", "something else") {
		t.Fatal("a supervision round the owner spoke in is not theirs to relay")
	}
	if !s.ownerWordsRelay(context.Background(), "conv1", "rename the build, please") {
		t.Fatal("a text that starts with the owner's words in this turn")
	}
	if s.ownerWordsRelay(context.Background(), "never-seen", "x") {
		t.Fatal("a turn not known is no one's")
	}
}
