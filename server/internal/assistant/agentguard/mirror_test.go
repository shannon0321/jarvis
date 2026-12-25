package agentguard

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSuppressManagedMirrorsHidesActiveAndArchivedMirrorsWhileKeepingExternal(t *testing.T) {
	t.Parallel()
	managed := proto.Session{SessionID: "agy-persona-1", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: true}
	managed.SetAliases([]string{"agy-inner-1"})

	archivedOwner := proto.Session{SessionID: "agy-persona-old", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: true}
	archivedOwner.SetAliases([]string{"agy-inner-old"})
	archivedSnap := ArchiveSnapshot(archivedOwner)
	if !slices.Contains(archivedSnap.Aliases(), "agy-inner-old") {
		t.Fatalf("ArchiveSnapshot dropped aliases: %+v", archivedSnap.Aliases())
	}

	list := []proto.Session{
		managed,
		{SessionID: "agy-inner-1", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: false},
		{SessionID: "agy-inner-old", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: false},
		{SessionID: "agy-external", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: false},
	}
	got := SuppressManagedMirrors(list, func(yield func(proto.Session) bool) {
		yield(archivedSnap)
	})
	var ids []string
	for _, s := range got {
		ids = append(ids, s.SessionID)
	}
	if !slices.Equal(ids, []string{"agy-persona-1", "agy-external"}) {
		t.Fatalf("remaining ids = %v, want [agy-persona-1 agy-external]", ids)
	}
}
