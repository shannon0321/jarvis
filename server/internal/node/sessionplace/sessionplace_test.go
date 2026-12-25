package sessionplace

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAStartingSessionIsInTheSpaceItWasAskedForOrGiven(t *testing.T) {
	var s proto.Session
	Starting(&s, Asked("", ""))
	if s.SpaceID != "" || s.SpaceKind != "" || s.WorkspaceID != "" {
		t.Fatalf("a start asked for no space is in none until its host makes one: %+v", s)
	}
	Starting(&s, Asked("", "w1"))
	if s.SpaceKind != host.Herdr || s.SpaceID != "w1" || s.WorkspaceID != "w1" || s.SlotID != "" || s.TabID != "" {
		t.Fatalf("a start is in the workspace it was asked for, on the default host: %+v", s)
	}
	Starting(&s, Place{Kind: host.Botmux, SpaceID: "w2", SlotID: "t2"})
	if s.SpaceKind != host.Botmux || s.SpaceID != "w2" || s.WorkspaceID != "w2" || s.SlotID != "t2" || s.TabID != "t2" {
		t.Fatalf("a start is in the space and tab its host made for it: %+v", s)
	}
}

func TestNamesComeFromTheLayoutThatHoldsThem(t *testing.T) {
	spaces, slots := ByID([]host.Space{{ID: "w1", Label: "app", Number: 3, ParentID: "w0"}}, []host.Slot{{ID: "t1", Label: "agent-1", Number: 2}})
	s := proto.Session{SpaceID: "w1", SlotID: "t1"}
	Name(&s, spaces, slots)
	if s.SpaceName != "app" || s.SpaceIndex != 3 || s.ParentSpaceID != "w0" || s.SlotName != "agent-1" || s.SlotIndex != 2 {
		t.Fatalf("named from the layout: %+v", s)
	}
	fresh := proto.Session{SpaceID: "w-new", SpaceName: "kept"}
	Name(&fresh, spaces, slots)
	if fresh.SpaceName != "kept" || fresh.SlotName != "" {
		t.Fatalf("a space the layout does not hold yet keeps its name: %+v", fresh)
	}
}
