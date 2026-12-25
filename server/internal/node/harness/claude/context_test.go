package claude

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOverviewKeepsProviderOccupancySeparateFromClaudeDiagnostic(t *testing.T) {
	t.Parallel()
	var usage contextUsage
	if err := json.Unmarshal([]byte(`{"totalTokens":17200,"maxTokens":200000,"autoCompactThreshold":167000,"isAutoCompactEnabled":true,
		"mcpTools":[{"name":"current_tool","isLoaded":true},{"name":"later_tool","isLoaded":false}],
		"memoryFiles":[],
		"categories":[{"id":"system_prompt","kind":"used","tokens":7000},
		{"id":"system_tools","kind":"used","tokens":6200},{"id":"mcp_tools","kind":"used","tokens":4000},
		{"id":"mcp_tools_deferred","kind":"deferred","tokens":5000},
		{"id":"free_space","kind":"free","tokens":149800},{"id":"autocompact_buffer","kind":"buffer","tokens":33000}]}`), &usage); err != nil {
		t.Fatal(err)
	}
	out := proto.ContextTelemetry{UsedTokens: proto.Int64(20_000), InputTokens: proto.Int64(0)}
	usage.apply(&out)
	if *out.UsedTokens != 20_000 || out.ContextWindow != 200_000 || out.CompactThresholdTokens != 167_000 || len(out.Segments) != 6 {
		t.Fatalf("telemetry: %+v", out)
	}
	deferred := out.Segments[3]
	if deferred.Allocation != "deferred" || deferred.ItemCount == nil || *deferred.ItemCount != 1 ||
		len(deferred.Items) != 1 || deferred.Items[0] != "later_tool" {
		t.Fatalf("deferred inventory: %+v", deferred)
	}
	if out.Segments[4].Allocation != "free" || out.Segments[5].Allocation != "buffer" {
		t.Fatalf("window allocation: %+v", out.Segments)
	}
	for _, segment := range out.Segments {
		if segment.Exact {
			t.Fatalf("diagnostic category claimed to be exact: %+v", segment)
		}
	}
}
