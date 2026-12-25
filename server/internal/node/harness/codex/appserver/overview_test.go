package appserver

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

func TestDiscoveredThreadPublishesUsageAndDetachedCommandLifecycle(t *testing.T) {
	t.Parallel()
	var overview Overview
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	input := func(method, raw string) {
		t.Helper()
		ev, ok := DecodeEvent(method, json.RawMessage(raw))
		if !ok || !overview.Observe(ev, now) {
			t.Fatalf("did not consume %s", method)
		}
		now = now.Add(time.Second)
	}
	input("thread/tokenUsage/updated", `{"tokenUsage":{"modelContextWindow":1000,"last":{"inputTokens":800,"cachedInputTokens":791,"cacheWriteInputTokens":5,"outputTokens":30,"reasoningOutputTokens":18}}}`)
	input("item/completed", `{"item":{"type":"commandExecution","id":"call","command":"/bin/bash -lc 'cd /work/example && make check'","description":"Verify the build","status":"completed","processId":"shell"}}`)
	row := proto.Session{}
	overview.Apply(&row)
	turnmodel.ApplyOverview(&row)
	got := row.Facets.ContextTelemetry
	if *got.UsedTokens != 800 || got.ContextWindow != 1000 || *got.InputTokens != 4 || *got.CachedInputTokens != 791 ||
		*got.CacheWriteTokens != 5 || *got.OutputTokens != 30 || *got.ReasoningTokens != 18 {
		t.Fatalf("unexpected usage: %+v", got)
	}
	running := row.Facets.BackgroundTasks.Items
	if len(running) != 1 || running[0].Title != "Verify the build" || running[0].Status != proto.BackgroundTaskStatusRunning {
		t.Fatalf("unexpected running tasks: %+v", running)
	}
	input("item/completed", `{"item":{"type":"terminalInteraction","id":"poll","processId":"shell","exitCode":2}}`)
	row = proto.Session{}
	overview.Apply(&row)
	turnmodel.ApplyOverview(&row)
	ended := row.Facets.BackgroundTasks.Items
	if len(ended) != 1 || ended[0].Status != proto.BackgroundTaskStatusFailed || ended[0].DurationMs == nil || *ended[0].DurationMs != 1000 {
		t.Fatalf("unexpected ended tasks: %+v", ended)
	}
}
