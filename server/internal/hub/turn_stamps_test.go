package hub

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestItemsToTheAppsCarryTheTurnStampOfTheSnapshot(t *testing.T) {
	h := &Hub{byID: map[string]*Machine{"machine": {}}, cfg: &Config{Machines: []MachineConfig{{ID: "machine"}}}}
	h.assistant.sessions = map[string]assistantwire.SessionView{
		"conv": {MachineID: "machine", SessionID: "conv", TurnStamps: map[string]string{"t1": "archived", "t2": "shown"}},
	}
	start := func(id, turn string) proto.Item {
		src := &proto.MessageSource{Kind: proto.SourceSupervision, TurnID: turn}
		return proto.Item{ID: id, Role: "user", Kind: proto.KindText, Text: prompts.MessageSourceText("Check the task.", src)}
	}
	items := []proto.Item{start("u1", "t1"), {ID: "f1", Role: "assistant", Kind: proto.KindFold, Fold: &proto.Fold{SupervisionUser: true}}, start("u2", "t2"), start("u3", "t3")}
	got := h.withInjectedIn("conv", items)
	if got[0].TurnVisibility != "archived" || got[1].Fold.SupervisionUser || got[2].TurnVisibility != "shown" || got[3].TurnVisibility != "" {
		t.Fatalf("stamps: %q %+v %q %q", got[0].TurnVisibility, got[1].Fold, got[2].TurnVisibility, got[3].TurnVisibility)
	}
	if got := h.withInjectedIn("other", []proto.Item{start("u1", "t1")}); got[0].TurnVisibility != "" {
		t.Fatal("another session took the stamp")
	}
}
