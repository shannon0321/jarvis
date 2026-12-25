package assistant

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func stampsOf(s *Service, id string) map[string]string {
	for _, v := range s.snapshot(context.Background()).Sessions {
		if v.SessionID == id {
			return v.TurnStamps
		}
	}
	return nil
}

func TestTheLedgerStampsTurnsAtTheirEndAndLateEffectsFlipThem(t *testing.T) {
	s, _ := newQuietService(t)
	ctx := context.Background()
	ref := SessionRef{MachineID: "m1", SessionID: "conv1"}
	s.turnCtx.Delivered("conv1", turnctx.OfSend(newTurnID(), &proto.MessageSource{Kind: proto.SourceSupervision}, "Check the task."))
	s.TurnStarted(ctx, ref)
	cur, _ := s.turnCtx.Current("conv1")
	if got := stampsOf(s, "conv1"); got["x"] != "" || len(got) != 0 {
		t.Fatalf("a running turn is stamped: %v", got)
	}
	s.TurnEnded(ctx, ref)
	if got := stampsOf(s, "conv1"); got[cur.TurnID] != "archived" {
		t.Fatalf("a supervision turn with no effect: %v (turn %q)", got, cur.TurnID)
	}
	s.promoteSupervision("conv1") // a card receipt later than the end
	if got := stampsOf(s, "conv1"); got[cur.TurnID] != "shown" {
		t.Fatalf("a late effect: %v", got)
	}
	in := turnctx.OfOwner("m9", "hello")
	in.At = cur.Started
	s.turnCtx.Delivered("conv1", in)
	s.TurnStarted(ctx, ref)
	s.TurnEnded(ctx, ref)
	if got := stampsOf(s, "conv1"); got["m9"] != "shown" {
		t.Fatalf("an owner turn: %v", got)
	}
}

// superviseTurn runs one supervision turn of conv1: items arrive live while it runs (registerInlineViews), then it ends.
// It returns the turn's id.
func superviseTurn(t *testing.T, s *Service, live ...proto.Item) string {
	t.Helper()
	ctx := context.Background()
	ref := SessionRef{MachineID: "server", SessionID: "conv1"}
	s.turnCtx.Delivered("conv1", turnctx.OfSend(newTurnID(), &proto.MessageSource{Kind: proto.SourceSupervision}, "Check the task."))
	s.TurnStarted(ctx, ref)
	cur, _ := s.turnCtx.Current("conv1")
	if len(live) > 0 {
		s.registerInlineViews(ctx, SessionItems{MachineID: "server", SessionID: "conv1", Items: live})
	}
	s.TurnEnded(ctx, ref)
	synctest.Wait()
	return cur.TurnID
}

func newCardLedgerService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.ownModels = true // no model server: the test runs in a synctest bubble
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	f.setSessions("server", proto.Session{SessionID: "conv1", Assistant: true, Status: proto.StatusIdle})
	s := newServiceOn(t, f, newMemInlineViewStore())
	t.Cleanup(func() {
		s.fleet.q.Close()
	})
	return s, f
}

const ledgerCard = "Which one?\n```persona-view\n" + `{"fallback":"Choose","sections":[{"items":[{"type":"button","title":"Yes","action":{"id":"yes","reply":"Choose yes"}}]}]}` + "\n```\n"

func TestASupervisionTurnThatWritesACardIsShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := newCardLedgerService(t)
		card := proto.Item{ID: "card#0", Role: "assistant", Kind: proto.KindText, Text: ledgerCard}
		f.setItems(card)
		turn := superviseTurn(t, s, card)
		if got := stampsOf(s, "conv1"); got[turn] != "shown" {
			t.Fatalf("a supervision turn that wrote a card: %v (turn %q)", got, turn)
		}
		// The same item again (a replay, the turn-end re-read) registers nothing, so the next quiet turn stays archived.
		prose := proto.Item{ID: "prose#0", Role: "assistant", Kind: proto.KindText, Text: "All good, the persona-view card above still stands."}
		f.setItems(card, prose)
		next := superviseTurn(t, s, card, prose)
		if got := stampsOf(s, "conv1"); got[next] != "archived" || got[turn] != "shown" {
			t.Fatalf("a replayed card promoted the next turn: %v (turns %q, %q)", got, turn, next)
		}
	})
}

func TestASupervisionTurnOfProseOnlyIsArchived(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := newCardLedgerService(t)
		prose := proto.Item{ID: "prose#0", Role: "assistant", Kind: proto.KindText, Text: "Nothing to show; a persona-view card is not needed."}
		f.setItems(prose)
		turn := superviseTurn(t, s, prose)
		if got := stampsOf(s, "conv1"); got[turn] != "archived" {
			t.Fatalf("a quiet supervision turn: %v (turn %q)", got, turn)
		}
	})
}

// No app watched the reply: the card is registered after the turn ended (registerInlineTurn), a late effect.
func TestACardRegisteredAfterTheTurnEndedShowsTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, f := newCardLedgerService(t)
		f.setItems(proto.Item{ID: "late#0", Role: "assistant", Kind: proto.KindText, Text: ledgerCard})
		turn := superviseTurn(t, s)
		if got := stampsOf(s, "conv1"); got[turn] != "shown" {
			t.Fatalf("a card registered after the end: %v (turn %q)", got, turn)
		}
		keys, err := s.conversationViewBlockKeys(context.Background(), "conv1")
		if err != nil || len(keys) != 1 || keys[0] != "late#0/0" {
			t.Fatalf("keys %v %v", keys, err)
		}
	})
}
