package modelcatalog

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestMessagesMetadata(t *testing.T) {
	for _, tc := range []struct {
		body           string
		window, output int
		efforts        []string
	}{
		{`{"max_input_tokens":936000,"max_tokens":32000,"capabilities":{"effort":{"supported":false},"image_input":{"supported":true}}}`, 936000, 32000, nil},
		{`{"max_input_tokens":1000000,"max_tokens":64000,"capabilities":{"effort":{"supported":true,"high":{"supported":true},"max":{"supported":false}},"image_input":{"supported":true}}}`, 1000000, 64000, []string{"high"}},
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.body), &fields); err != nil {
			t.Fatal(err)
		}
		m := proto.ProviderModel{ID: "example", DefaultEffort: "low"}
		if !MessagesMetadata(fields, &m) || m.ContextWindow != tc.window || m.MaxOutputTokens != tc.output || m.ImageInput == nil || !*m.ImageInput || m.NoEffort != (len(tc.efforts) == 0) {
			t.Fatalf("%+v", m)
		}
		if row := Builtin("claude").Catalog.ProviderModel(m); !slices.Equal(row.Efforts, tc.efforts) {
			t.Fatal(row.Efforts)
		}
	}
}

func TestVerifiedRejectsDrift(t *testing.T) {
	approved := []proto.ProviderModel{{ID: "a", ContextWindow: 512000}, {ID: "b", NoEffort: true}, {ID: "c"}}
	live := []MessageModel{{ProviderModel: proto.ProviderModel{ID: "a", ContextWindow: 1000000}}, {ProviderModel: approved[1]}, {ProviderModel: proto.ProviderModel{ID: "d"}}}
	if rows := Verified(approved, live); len(rows) != 1 || rows[0].ID != "b" {
		t.Fatalf("%+v", rows)
	}
}
