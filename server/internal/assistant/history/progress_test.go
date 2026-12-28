package history

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type countPage struct {
	Page
	StrictRead bool `json:"strict_read"`
}

func (p countPage) ReadPhysical(_ context.Context, _ PhysicalRead) (json.RawMessage, error) {
	return json.Marshal(p)
}

func TestTranscriptCountMeasuresOnlyCompleteSourceRows(t *testing.T) {
	t.Parallel()
	source := countPage{
		Page: Page{History: "run", FromSeq: new(0), ToSeq: new(60), HasMore: new(false),
			Items: []proto.Item{{ID: "call", Seq: 15}, {ID: "result", Seq: 15}, {ID: "reply", Seq: 42}}},
		StrictRead: true,
	}
	tests := []struct {
		name string
		edit func(*countPage)
		want int
		ok   bool
	}{
		{"sparse positions", func(_ *countPage) {}, 3, true},
		{"earlier page remains", func(p *countPage) { p.HasMore = new(true) }, 0, false},
		{"missing acknowledgment", func(p *countPage) { p.StrictRead = false }, 0, false},
		{"partial coverage", func(p *countPage) { p.Partial = true }, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			page := source
			tc.edit(&page)
			reader := New(Dependencies{Source: page})
			count, ok := reader.TranscriptCount(t.Context(), "box", "worker")
			if count.Entries != tc.want || ok != tc.ok {
				t.Fatalf("count = %+v, verified = %t", count, ok)
			}
		})
	}
}
