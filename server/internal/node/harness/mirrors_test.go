package harness

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDeduplicateRuntimeMirrorsDropsShadowAndPreservesExternal(t *testing.T) {
	t.Parallel()
	rows := []proto.Session{
		{SessionID: "agy-persona-1", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: true, Status: proto.StatusWorking},
		{SessionID: "agy-inner-1", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: false, Status: proto.StatusIdle},
		{SessionID: "agy-persona-arch", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: true, Archived: true, Status: proto.StatusIdle},
		{SessionID: "agy-inner-arch", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: false, Status: proto.StatusIdle},
		{SessionID: "agy-external-1", Agent: "agy", SourceKind: proto.SourceRuntime, StartedByPersona: false, Status: proto.StatusIdle},
	}
	convMap := map[string]string{
		"agy-persona-1":    "inner-1",
		"agy-inner-1":      "inner-1",
		"agy-persona-arch": "inner-arch",
		"agy-inner-arch":   "inner-arch",
		"agy-external-1":   "external-1",
	}
	got := DeduplicateRuntimeMirrors(rows, func(id string) string { return convMap[id] })
	if len(got) != 3 {
		t.Fatalf("got %d rows (%+v), want 3", len(got), got)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.SessionID)
		if r.SessionID == "agy-persona-1" && !slices.Contains(r.Aliases(), "agy-inner-1") {
			t.Fatalf("managed row missing canonical alias: %+v", r.Aliases())
		}
		if r.SessionID == "agy-persona-arch" && !slices.Contains(r.Aliases(), "agy-inner-arch") {
			t.Fatalf("archived managed row missing canonical alias: %+v", r.Aliases())
		}
	}
	if !slices.Equal(ids, []string{"agy-persona-1", "agy-persona-arch", "agy-external-1"}) {
		t.Fatalf("deduplicated ids = %v", ids)
	}
}
