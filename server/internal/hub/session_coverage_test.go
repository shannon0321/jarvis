package hub

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestInventoryOwnershipReplay(t *testing.T) {
	var rows []proto.Session
	if err := json.Unmarshal([]byte(`[
 {"machine_id":"demo","session_id":"history","agent":"other","on_demand":true},
 {"machine_id":"demo","session_id":"live","source_kind":"codex_history","on_demand":false,"aliases":["native"]},
 {"machine_id":"demo","session_id":"worker","source_kind":"runtime","source_instance_id":"other","child_only":true,"parent_session_id":"missing"},
 {"machine_id":"demo","session_id":"question","source_kind":"runtime","source_instance_id":"agy","title":"Swarm Worker (test)","status":"blocked","state":"needs_you","asking_parent_session_id":"missing"}
 ]`), &rows); err != nil {
		t.Fatal(err)
	}
	h, m := hierarchyHub(t)
	m.sessions = rows
	base := "machine_id=demo&summary=1&limit=50"
	roots := pageIDs(runtimePage(t, h, base+"&roots=1"))
	slices.Sort(roots)
	if !slices.Equal(roots, []string{"demo/history", "demo/live", "demo/question"}) {
		t.Fatalf("roots %v", roots)
	}
	if got := pageIDs(runtimePage(t, h, base+"&parent_session_id=missing")); !slices.Equal(got, []string{"demo/worker"}) {
		t.Fatalf("missing parent lookup %v", got)
	}
	have := haveOf(encodeSessions(rows))
	if len(have) != 3 || have["history"] != nil || have["live"] == nil {
		t.Fatalf("incorrect snapshot %s", have)
	}
	rows[1].SetOnDemand(true)
	next := encodeSessions(rows)
	msg, after := sessionsDelta("demo", next, have)
	var delta pushed
	if err := json.Unmarshal(msg, &delta); err != nil || len(delta.Upsert) != 1 || delta.Upsert[0].SessionID != "live" ||
		!slices.Equal(delta.Upsert[0].Aliases(), []string{"native"}) || len(delta.Remove) != 0 || len(after) != 3 || !unchanged(next, after) {
		t.Fatalf("unexpected transition %s (%v)", msg, err)
	}
}
