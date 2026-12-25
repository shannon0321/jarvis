package proto

import (
	"encoding/json"
	"testing"
)

func TestSessionReadsLegacyContextAlongsideCanonicalFields(t *testing.T) {
	t.Parallel()
	var row Session
	err := json.Unmarshal([]byte(`{"context_tokens":780,"context_window":1000,"input_tokens":10,
		"cache_read_tokens":740,"cache_write_tokens":25,"output_tokens":1200,"reasoning_tokens":0,
		"facets":{"context_telemetry":{"input_tokens":0,"output_tokens":20}}}`), &row)
	if err != nil {
		t.Fatal(err)
	}
	got := row.Facets.ContextTelemetry
	match := func(value *int64, expected int64) bool { return value != nil && *value == expected }
	if !match(got.InputTokens, 0) || !match(got.CachedInputTokens, 740) || !match(got.CacheWriteTokens, 25) ||
		!match(got.OutputTokens, 20) || !match(got.ReasoningTokens, 0) || row.OutputTokens != 1200 {
		t.Fatalf("decoded legacy context = %+v", got)
	}
}
