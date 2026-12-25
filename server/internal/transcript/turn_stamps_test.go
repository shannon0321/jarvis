package transcript

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func stampedRound(turn string, folded, folds bool) []proto.Item {
	src := &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: turn}
	return []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: prompts.MessageSourceText("Check the task.", src)},
		{ID: "fold:w1", Seq: 2, Role: "assistant", Kind: proto.KindFold, Fold: &proto.Fold{Items: 4, SupervisionUser: folded}},
		{ID: "a1", Seq: 3, Role: "assistant", Kind: proto.KindText, Text: "Looks fine."},
		{ID: "u2", Seq: 4, Role: "user", Kind: proto.KindText, ClientMsgID: "m1", Text: "thanks"},
		{ID: "fold:w2", Seq: 5, Role: "assistant", Kind: proto.KindFold, Fold: &proto.Fold{Items: 4, SupervisionUser: true}},
	}
}

func TestAnArchivedStampOverridesTheFoldedActionFlag(t *testing.T) {
	items := WithTurnStamps(stampedRound("turn1", true, true), map[string]string{"turn1": TurnArchived})
	if items[0].TurnVisibility != TurnArchived || items[1].Fold.SupervisionUser {
		t.Fatalf("archived not applied: %+v %+v", items[0].TurnVisibility, items[1].Fold)
	}
	if !items[4].Fold.SupervisionUser || items[3].TurnVisibility != "" {
		t.Fatal("the stamp reached past the next input")
	}
}

func TestAShownStampOverridesAMissingFoldedActionFlag(t *testing.T) {
	items := WithTurnStamps(stampedRound("turn1", false, true), map[string]string{"turn1": TurnShown})
	if items[0].TurnVisibility != TurnShown || !items[1].Fold.SupervisionUser {
		t.Fatalf("shown not applied: %+v", items[1].Fold)
	}
}

func TestATurnWithoutAStampKeepsTheParsedFlag(t *testing.T) {
	items := WithTurnStamps(stampedRound("turn1", true, true), map[string]string{"other": TurnArchived})
	if items[0].TurnVisibility != "" || !items[1].Fold.SupervisionUser {
		t.Fatal("an unstamped turn changed")
	}
	if got := WithTurnStamps(stampedRound("turn1", true, true), nil); got[1].Fold.SupervisionUser != true {
		t.Fatal("no stamps changed items")
	}
}

func TestTheStampIsReadBeforeTheToolCalls(t *testing.T) {
	src := &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: "t9"}
	start := proto.Item{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: prompts.MessageSourceText("Check.", src)}
	use := proto.Item{ID: "c1", Seq: 2, Role: "assistant", Kind: proto.KindToolUse, ToolUseID: "x", ToolName: "notify_user"}
	res := proto.Item{ID: "r1", Seq: 3, Role: "user", Kind: proto.KindToolResult, ToolUseID: "x"}
	items := []proto.Item{start, use, res}
	if !HasUserVisibleAction(items) {
		t.Fatal("legacy parsing lost")
	}
	archived := WithTurnStamps(append([]proto.Item(nil), items...), map[string]string{"t9": TurnArchived})
	if HasUserVisibleAction(archived) {
		t.Fatal("an archived stamp was not read first")
	}
	shown := WithTurnStamps([]proto.Item{start, {ID: "a", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "hi"}}, map[string]string{"t9": TurnShown})
	if !HasUserVisibleAction(shown) {
		t.Fatal("a shown stamp was not read first")
	}
	later := append(append([]proto.Item(nil), archived...), proto.Item{ID: "u2", Seq: 4, Role: "user", Kind: proto.KindText, ClientMsgID: "m", Text: "ok"})
	if !HasUserVisibleAction(later) {
		t.Fatal("a later input kept the stamp of an earlier turn")
	}
}

func TestOnlyASupervisionTurnsStampSaysAnythingAboutEffects(t *testing.T) {
	src := &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: "peer", TurnID: "r1"}
	items := []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: prompts.MessageSourceText("Relay.", src)},
		{ID: "fold:w", Seq: 2, Role: "assistant", Kind: proto.KindFold, Fold: &proto.Fold{Items: 3}},
	}
	got := WithTurnStamps(items, map[string]string{"r1": TurnShown})
	if got[0].TurnVisibility != TurnShown || got[1].Fold.SupervisionUser {
		t.Fatalf("a relay turn's shown stamp became an effect: %+v", got[1].Fold)
	}
}
