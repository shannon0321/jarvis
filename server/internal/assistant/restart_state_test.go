package assistant

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The cards that reached the owner through an escalation are still known after a restart, so the owner's answer to one
// is kept as its to-do's decision.
func TestTheAskRoutesOfEscalatedCardsSurviveAManagerRestart(t *testing.T) {
	st := &memStore{}
	newFleetOn := func() *fleetTest {
		h := &hookedHub{fakeHub: newFakeHub()}
		d := newFleetDevs()
		d.add("mac", "Mac")
		s := New(Options{Hub: h, Logf: testLogf(t), Devices: d, Store: func() Store { return st }})
		return &fleetTest{t: t, s: s, d: d, f: h.fakeHub}
	}
	ix := proto.Interaction{ID: "ix_up", MachineID: "mac", SessionID: "s1", Kind: proto.IxPermission, ToolName: "Bash",
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	// A manager from before direct supervision persisted this escalation.
	if err := st.PutSetting(t.Context(), "assistant.ask_routes", map[string]any{"cards": map[string]any{ix.ID: map[string]any{"todo": "todo_1", "at": ix.CreatedAt}}}); err != nil {
		t.Fatal(err)
	}
	second := newFleetOn()
	if card, ok := second.s.askUp.Take(ix.ID); !ok || card.Todo != "todo_1" {
		t.Fatalf("after the restart the escalated card is forgotten: %+v %v", card, ok)
	}
}
