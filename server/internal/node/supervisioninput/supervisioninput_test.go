package supervisioninput

import (
	"context"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A supervision message waits for an idle conversation unless the manager let it into the running turn and the
// conversation's agent takes input mid-turn; any other send is not a supervision message and never waits here.
func TestOnlyAnAllowedSupervisionMessageGoesIntoAnAbsorbingTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	supervision := &proto.MessageSource{Kind: proto.SourceSupervision}
	for _, c := range []struct {
		name          string
		src           *proto.MessageSource
		allow, absorb bool
		is, waits     bool
	}{
		{name: "owner's message", absorb: true},
		{name: "another source", src: &proto.MessageSource{Kind: proto.SourceConversation}, allow: true, absorb: true},
		{name: "handoff always between turns", src: &proto.MessageSource{Kind: proto.SourceRollover}, allow: true, absorb: true, is: true, waits: true},
		{name: "supervision between turns", src: supervision, absorb: true, is: true, waits: true},
		{name: "supervision allowed, agent absorbs", src: supervision, allow: true, absorb: true, is: true},
		{name: "supervision allowed, agent does not absorb", src: supervision, allow: true, is: true, waits: true},
	} {
		got := With(ctx, c.src, c.allow)
		if Is(got) != c.is || WaitsForIdle(got, c.absorb) != c.waits {
			t.Errorf("%s: Is=%v WaitsForIdle=%v, want %v %v", c.name, Is(got), WaitsForIdle(got, c.absorb), c.is, c.waits)
		}
	}
}
