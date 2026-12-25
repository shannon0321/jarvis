package hub

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestInteractionNotificationLinksToCard(t *testing.T) {
	for _, kind := range []string{proto.IxPermission, proto.IxPlan, proto.IxQuestion, proto.IxScreen} {
		p := interactionPayload(proto.Interaction{ID: "ix1", Kind: kind, MachineID: "m", SessionID: "s", SessionTitle: "t"}, "box")
		if p["interaction_id"] != "ix1" || p["machine_id"] != "m" || p["session_id"] != "s" {
			t.Errorf("%s: ids %v", kind, p)
		}
	}
}
