package managerstore

import (
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTurnTelemetryPersistsAndFencesHistory(t *testing.T) {
	d, url := historyDB(t)
	ctx := t.Context()
	record := conversationlog.TurnTelemetryRecord{InputID: "input", InputSeq: 10, ThroughSeq: 15,
		Telemetry: proto.TurnTelemetry{Turns: 1, WallMS: proto.Int64(0), WallSource: "native", TokenUsage: "unavailable", OutputBytes: 3}}
	if err := d.PutTurnTelemetry(ctx, "box", "chat", "generation-a", []conversationlog.TurnTelemetryRecord{record}); err != nil {
		t.Fatal(err)
	}
	stale := record
	stale.ThroughSeq, stale.Telemetry.OutputBytes = 14, 2
	if err := d.PutTurnTelemetry(ctx, "box", "chat", "generation-a", []conversationlog.TurnTelemetryRecord{stale}); err != nil {
		t.Fatal(err)
	}
	restarted, err := openSets(ctx, url, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	got, err := restarted.TurnTelemetry(ctx, "box", "chat", "generation-a", 10, 10)
	if err != nil || len(got) != 1 || got[0].ThroughSeq != 15 || got[0].Telemetry.OutputBytes != 3 ||
		got[0].Telemetry.WallMS == nil || *got[0].Telemetry.WallMS != 0 {
		t.Fatalf("loaded telemetry = %+v, %v", got, err)
	}
	if got, err := restarted.TurnTelemetry(ctx, "box", "chat", "generation-b", 10, 10); err != nil || len(got) != 0 {
		t.Fatalf("other generation got %+v, %v", got, err)
	}
	if err := d.PutConversationDeletion(ctx, "box", "chat", json.RawMessage(`{"session_id":"chat"}`)); err != nil {
		t.Fatal(err)
	}
	if err := restarted.PutTurnTelemetry(ctx, "box", "chat", "generation-a", []conversationlog.TurnTelemetryRecord{record}); !errors.Is(err, ErrConversationDeleted) {
		t.Fatalf("telemetry resurrected a deleted conversation: %v", err)
	}
	if got, err := restarted.TurnTelemetry(ctx, "box", "chat", "generation-a", 10, 10); err != nil || len(got) != 0 {
		t.Fatalf("telemetry survived deletion: %+v, %v", got, err)
	}
}

func TestConversationIngestionPersistsTurnTelemetry(t *testing.T) {
	d, _ := historyDB(t)
	ctx := t.Context()
	input := historyItem("input", 1, "start")
	answer := proto.Item{ID: "answer", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "ok"}
	end := proto.Item{ID: "end", Seq: 3, Role: "system", Kind: proto.KindTurnDuration,
		TurnDuration: &proto.TurnDuration{DurationMS: 500}}
	page := ConversationPage{MachineID: "box", SessionID: "chat", History: "h1", ThroughSeq: 3, Tail: true,
		Items: []proto.Item{input, answer, end}}
	if err := d.PutConversationPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	got, err := d.TurnTelemetry(ctx, "box", "chat", "h1", 1, 3)
	if err != nil || len(got) != 1 || got[0].InputID != "input" || got[0].Telemetry.OutputBytes != 2 {
		t.Fatalf("stored telemetry = %+v, %v", got, err)
	}
}
