package db

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestCausalStateAndA2AOnRealManagerSchema(t *testing.T) {
	ctx := t.Context()
	d, err := Open(ctx, dbtest.Path(t), ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cause := CausalLineage{RootID: "demo", DispatchGen: 1, Trust: "external_untrusted"}
	insert := func(session string) {
		t.Helper()
		if err := d.UpdateCausalState(ctx, "box", session, now, func(CausalState) CausalState {
			return CausalState{CausalLineage: cause, Active: true}
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert("archived")
	insert("deleted")
	insert("deleted-insert")
	insert("archive-update")
	insert("live")
	if err := d.PutSessionArchives(ctx, []SessionArchive{{Session: ArchiveSummary{MachineID: "box", SessionID: "archived"}, Archived: true}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.PutSessionArchives(ctx, []SessionArchive{{Session: ArchiveSummary{MachineID: "box", SessionID: "archive-update"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.PutSessionArchives(ctx, []SessionArchive{{Session: ArchiveSummary{MachineID: "box", SessionID: "archive-update"}, Archived: true}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.PutSetting(ctx, ConversationDeletionsKey, map[string]json.RawMessage{conversationDeletionKey("box", "deleted-insert"): json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutConversationDeletion(ctx, "box", "deleted", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	for session, want := range map[string]CausalLineage{"archived": {}, "archive-update": {}, "deleted": {}, "deleted-insert": {}, "live": cause} {
		got, err := d.CausalState(ctx, "box", session)
		if err != nil || got.CausalLineage != want {
			t.Fatalf("%s => %+v, %v; want %+v", session, got, err, want)
		}
	}

	row := A2ARow{ID: "launch", Owner: "demo", Request: "open", TargetMachine: "box", TargetSession: "live",
		State: "sending", Body: json.RawMessage(`{"start":{}}`), Causal: cause}
	if got, err := d.A2ACreate(ctx, row); err != nil || got.Causal != cause {
		t.Fatalf("create = %+v, %v", got, err)
	}
	if got, err := d.A2AOpeningCausal(ctx, row.ID, row.TargetMachine, row.TargetSession); err != nil || got == nil || *got != cause {
		t.Fatalf("opening = %+v, %v", got, err)
	}
	if ok, pending, err := d.A2AReserveSpawnTurn(WithCausal(ctx, cause), row.ID, "follow-up", 1); err != nil || !ok || !pending {
		t.Fatalf("reserve = %t %t %v", ok, pending, err)
	}
	var spawned CausalLineage
	err = d.pool.QueryRow(ctx, `SELECT causal_root_id, causal_gen, causal_trust FROM a2a_spawn_turns WHERE launch_id=$1`, row.ID).
		Scan(&spawned.RootID, &spawned.DispatchGen, &spawned.Trust)
	if err != nil || spawned != cause {
		t.Fatalf("reserved lineage = %+v, %v", spawned, err)
	}
	for _, statement := range []string{
		`UPDATE session_causal_state SET dispatch_gen=2`,
		`UPDATE a2a_messages SET causal_gen=2`,
		`UPDATE a2a_spawn_turns SET causal_gen=2`,
	} {
		if _, err := d.pool.Exec(ctx, statement); err == nil {
			t.Fatalf("generation constraint did not reject %s", statement)
		}
	}
}
