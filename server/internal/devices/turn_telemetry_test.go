package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type telemetryTestStore struct {
	*memStore
	records []conversationlog.TurnTelemetryRecord
}

func (s *telemetryTestStore) PutTurnTelemetry(_ context.Context, _, _, _ string, records []conversationlog.TurnTelemetryRecord) error {
	s.records = records
	return nil
}

func (s *telemetryTestStore) TurnTelemetry(_ context.Context, _, _, _ string, _, _ int) ([]conversationlog.TurnTelemetryRecord, error) {
	return s.records, nil
}

func TestTurnTelemetryOptInPreservesUnknownHistoryFields(t *testing.T) {
	store := &telemetryTestStore{memStore: newMemStore()}
	m := newMachine(New(Options{Store: store}), MachineConfig{ID: "device"})
	const raw = `{"history":"h","new_page_field":"x","items":[
		{"seq":1,"id":"input","kind":"text","role":"user","new_item_field":"y"},
		{"seq":2,"id":"answer","kind":"text","role":"assistant","text":"done"},
		{"seq":3,"id":"end","kind":"turn_duration","role":"system","turn_duration":{"duration_ms":0}}]}`
	page := json.RawMessage(raw)
	read := func(params string) json.RawMessage {
		return m.annotateTurnTelemetry(t.Context(), "session.items", json.RawMessage(params), page)
	}
	if got := read(`{"session_id":"chat"}`); !bytes.Equal(page, got) || len(store.records) != 0 {
		t.Fatalf("ordinary history read was changed: %s", got)
	}
	got := read(`{"session_id":"chat","turn_telemetry":1}`)
	var decoded struct {
		NewPageField string `json:"new_page_field"`
		Items        []struct {
			proto.Item
			NewItemField string `json:"new_item_field"`
		}
	}
	if err := json.Unmarshal(got, &decoded); err != nil || len(decoded.Items) != 3 || len(store.records) != 1 {
		t.Fatalf("expected a recorded projection: %s; %v", got, err)
	}
	first := decoded.Items[0]
	if decoded.NewPageField != "x" || first.NewItemField != "y" || first.TurnTelemetry == nil ||
		first.TurnTelemetry.WallMS == nil || *first.TurnTelemetry.WallMS != 0 || first.TurnTelemetry.OutputBytes != 4 ||
		decoded.Items[1].TurnTelemetry != nil {
		t.Fatalf("incorrect enrichment: %s", got)
	}
}
