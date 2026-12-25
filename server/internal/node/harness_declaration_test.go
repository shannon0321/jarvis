package node

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harnesscaps"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Every surface reports one engine's model switch and protocol family as its declaration says: a session row the node
// describes and the launcher pickers (harnesspolicy.Engine is the single source).
func TestEverySurfaceReportsTheEngineDeclaration(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"claude", "codex", "agy"} {
		e, ok := harnesspolicy.EngineOf(id)
		if !ok {
			t.Fatalf("%s has no declaration", id)
		}
		row := harnesscaps.Describe(proto.Session{Agent: id, Capabilities: &proto.SessionCapabilities{Send: true, Model: proto.Bool(true)}})
		launcher := harnesspolicy.DescribeLauncher(proto.Launcher{Name: id}, false)
		if row.ModelSwitchPolicy != e.ModelSwitch || launcher.ModelSwitchPolicy != e.ModelSwitch || harness.FamilyOf(id) != e.Family {
			t.Errorf("%s: row %s, launcher %s, family %s; declared %s, %s", id, row.ModelSwitchPolicy,
				launcher.ModelSwitchPolicy, harness.FamilyOf(id), e.ModelSwitch, e.Family)
		}
	}
	ids := func(f harnesspolicy.Family) []string {
		var out []string
		for _, e := range harnesspolicy.EnginesOf(f) {
			out = append(out, e.ID)
		}
		return out
	}
	if app, acp, stream := ids(harnesspolicy.FamilyAppServer), ids(harnesspolicy.FamilyACP), ids(harnesspolicy.FamilyStreamJSON); !slices.Equal(app, []string{"codex"}) ||
		!slices.Equal(acp, []string{"agy"}) || !slices.Equal(stream, []string{"claude"}) {
		t.Fatalf("protocol families: app-server %v, acp %v, stream-json %v", app, acp, stream)
	}
}
