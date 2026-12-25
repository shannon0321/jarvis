package assistant

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A live, idle Codex runtime session archived in Persona is archived in Codex too, and its row comes back changed by
// that: archived in Codex, its thread unloaded (offline), its last activity as it was. That echo of the archive keeps it
// archived; a real new turn in it (a newer last activity) still restores it.
func TestALiveIdleCodexArchiveEchoStaysArchivedAndANewTurnRestoresIt(t *testing.T) {
	ft := newFleetTest(t)
	last := time.Now().Add(-time.Hour).UTC()
	live := proto.Session{MachineID: "mac", SessionID: "codex-live", Agent: "codex", SourceKind: proto.SourceRuntime,
		SourceInstanceID: "codex", Status: proto.StatusIdle, State: proto.StateIdle, Title: "closed task", UpdatedAt: last}
	ft.d.setSessions("mac", []proto.Session{live})
	if w := archiveRequest(ft.s, "mac", live.SessionID, roleFull, true); w.Code != 200 {
		t.Fatalf("archive: %d %s", w.Code, w.Body)
	}
	echo := live
	echo.Archived, echo.Status, echo.State = true, proto.StatusOffline, proto.StateOffline
	ft.d.setSessions("mac", []proto.Session{echo})
	for range 3 {
		for _, row := range ft.s.decorated("mac") {
			if row.SessionID == live.SessionID && !row.Archived {
				t.Fatalf("the archive's own echo restored the session: %+v", row)
			}
		}
	}
	if got := archiveRows(t, ft.s); len(got) != 1 || got[0].SessionID != live.SessionID {
		t.Fatalf("archived list = %+v", got)
	}
	turn := echo
	turn.Archived, turn.Status, turn.State, turn.UpdatedAt = false, proto.StatusWorking, proto.StateWorking, time.Now().UTC()
	ft.d.setSessions("mac", []proto.Session{turn})
	ft.s.decorated("mac")
	if got := archiveRows(t, ft.s); len(got) != 0 {
		t.Fatalf("a new turn left the session archived: %+v", got)
	}
}
