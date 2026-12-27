package harness

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestFillSpaceDirectoriesMixedPanes(t *testing.T) {
	t.Parallel()
	spaces := []host.Space{
		{ID: "explicit", Label: "explicit", Cwd: "/work/explicit"},
		{ID: "single", Label: "other"},
		{ID: "majority", Label: "Custom Name"},
		{ID: "label-tie", Label: "app"},
		{ID: "named-tie", Label: "team · service"},
		{ID: "unlabeled-tie"},
		{ID: "ambiguous-label", Label: "app"},
		{ID: "empty", Label: "empty"},
	}
	panes := []host.Agent{
		{WorkspaceID: "explicit", Cwd: "/tmp/foreign"},
		{WorkspaceID: "single", Cwd: "/work/single/"},
		{WorkspaceID: "majority", Cwd: "/work/main"},
		{WorkspaceID: "majority", Cwd: "/work/main"},
		{WorkspaceID: "majority", Cwd: "/work/main/"},
		{WorkspaceID: "majority", Cwd: "/tmp"},
		{WorkspaceID: "majority", Cwd: "/var/tmp"},
		{WorkspaceID: "label-tie", Cwd: "/work/app"},
		{WorkspaceID: "label-tie", Cwd: "/tmp"},
		{WorkspaceID: "named-tie", Cwd: "/work/service"},
		{WorkspaceID: "named-tie", Cwd: "/tmp/scratch"},
		{WorkspaceID: "unlabeled-tie", Cwd: "/tmp/one"},
		{WorkspaceID: "unlabeled-tie", Cwd: "/tmp/two"},
		{WorkspaceID: "ambiguous-label", Cwd: "/work/a/app"},
		{WorkspaceID: "ambiguous-label", Cwd: "/work/b/app"},
	}
	FillSpaceDirectories(spaces, panes)

	want := map[string]string{
		"explicit":        "/work/explicit",
		"single":          "/work/single",
		"majority":        "/work/main",
		"label-tie":       "/work/app",
		"named-tie":       "/work/service",
		"unlabeled-tie":   "",
		"ambiguous-label": "",
		"empty":           "",
	}
	for _, s := range spaces {
		if s.Cwd != want[s.ID] {
			t.Errorf("space %q: Cwd = %q, want %q", s.ID, s.Cwd, want[s.ID])
		}
	}
}

func TestMarkOfflineRequiresAQuietBoundary(t *testing.T) {
	t.Parallel()
	shared := &proto.SessionCapabilities{}
	for _, tc := range []struct {
		row  proto.Session
		want proto.StopCause
	}{
		{proto.Session{Status: proto.StatusIdle, Capabilities: shared}, proto.StopIdle},
		{proto.Session{Status: proto.StatusDone, Capabilities: shared}, proto.StopIdle},
		{proto.Session{Status: proto.StatusWorking, Capabilities: shared}, proto.StopUnknown},
		{proto.Session{Status: proto.StatusOffline, Capabilities: shared}, proto.StopUnknown},
		{proto.Session{Status: proto.StatusIdle, Capabilities: shared, AwaitingFirstMessage: true}, proto.StopUnknown},
		{proto.Session{Status: proto.StatusIdle, TurnError: "failed", Capabilities: shared}, proto.StopUnknown},
		{proto.Session{Status: proto.StatusDone, TurnErrorCode: "failed", Capabilities: shared}, proto.StopUnknown},
		{proto.Session{Status: proto.StatusIdle, Facets: &proto.SessionFacets{Turn: &proto.TurnState{Open: true}}, Capabilities: shared}, proto.StopUnknown},
		{proto.Session{Status: proto.StatusIdle, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopUser}}, proto.StopUser},
	} {
		MarkOffline(&tc.row)
		if tc.row.Status != proto.StatusOffline || tc.row.Capabilities.StopCause != tc.want || shared.StopCause != "" {
			t.Fatalf("got %q, want %q, shared %q", tc.row.Capabilities.StopCause, tc.want, shared.StopCause)
		}
	}
}

func TestRetainMovingSessionsUpsertAndTake(t *testing.T) {
	t.Parallel()
	prev := []proto.Session{{SessionID: "moving", Status: proto.StatusIdle}, {SessionID: "gone", Status: proto.StatusIdle}}
	next := []proto.Session{{SessionID: "stay", Status: proto.StatusWorking}}
	kept := RetainMovingSessions(prev, next, func(id string) bool { return id == "moving" })
	if len(kept) != 2 || kept[0].SessionID != "stay" || kept[1].SessionID != "moving" {
		t.Fatalf("RetainMovingSessions = %+v", kept)
	}
	// Upsert replaces an existing stale entry instead of duplicating it.
	replaced := UpsertSession([]proto.Session{{SessionID: "moving", Status: proto.StatusOffline, TurnError: "stale"}},
		proto.Session{SessionID: "moving", Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{StopCause: proto.StopIdle}})
	if len(replaced) != 1 || replaced[0].TurnError != "" || replaced[0].Capabilities.StopCause != proto.StopIdle {
		t.Fatalf("UpsertSession = %+v", replaced)
	}
	rest, taken, ok := TakeSession(kept, "moving")
	if !ok || taken.SessionID != "moving" || len(rest) != 1 || rest[0].SessionID != "stay" {
		t.Fatalf("TakeSession = %+v, %+v, %v", rest, taken, ok)
	}
}
