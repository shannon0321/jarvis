package turnmodel

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOverviewFillsPartialFacetsWithoutChangingMeasuredZeroOrNativeTaskStatus(t *testing.T) {
	t.Parallel()
	row := proto.Session{ContextTokens: 78, ContextWindow: 100, OutputTokens: 2048,
		Background: []proto.BackgroundTask{{ID: "native", Kind: "shell"}, {ID: "legacy", Kind: "shell", Command: "/bin/bash -lc 'cd /work/example && make build'"}},
		Facets: &proto.SessionFacets{
			Context:          &proto.ContextMeter{Used: 78, Source: proto.ContextSourceReported, CacheReadTokens: proto.Int64(78)},
			ContextTelemetry: &proto.ContextTelemetry{InputTokens: proto.Int64(0)},
			BackgroundTasks:  &proto.BackgroundTaskSnapshot{Items: []proto.BackgroundTaskItem{{ID: "native", Status: "stopped"}}},
		},
	}
	ApplyOverview(&row)
	reading := row.Facets.ContextTelemetry
	if reading.ContextWindow != 100 || *reading.UsedTokens != 78 || *reading.CachedInputTokens != 78 || *reading.InputTokens != 0 || reading.OutputTokens != nil {
		t.Fatalf("unexpected context: %+v", reading)
	}
	items := row.Facets.BackgroundTasks.Items
	if len(items) != 2 || items[0].Status != "stopped" || items[1].Title != "make build" || items[1].Status != "running" {
		t.Fatalf("unexpected tasks: %+v", items)
	}
}
