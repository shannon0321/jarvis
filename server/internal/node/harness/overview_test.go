package harness

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestOverviewChannelsPreserveMeasurementsAndProjectBackgroundWork(t *testing.T) {
	t.Parallel()
	for _, profile := range Profiles() {
		if profile.Hooks.Session == nil {
			continue
		}
		t.Run(profile.ID, func(t *testing.T) {
			start := time.Unix(10, 0).UTC()
			end := start.Add(3 * time.Second)
			command := `/bin/bash -lc 'cd "/work with space" && source ../.venv/bin/activate && go test ./...'`
			row := proto.Session{Facets: &proto.SessionFacets{Context: &proto.ContextMeter{
				Used: 243_000, Window: 828_000, Source: proto.ContextSourceReported, InputTokens: proto.Int64(0),
			}}, Subagents: []proto.Subagent{
				{ID: "foreground", Running: true},
				{ID: "background", Background: true, Running: true, Description: "Run checks"},
			}}
			row.SetContextBreakdown(&proto.ContextBreakdown{Source: proto.ContextBreakdownEstimated, ToolOutputs: proto.Int(176_300)})
			row.SetBackgroundEnded([]proto.BackgroundTask{{ID: "async", Kind: proto.TaskKindShell, Command: command,
				Status: proto.TaskStatusFailed, StartedAt: start, EndedAt: &end}})
			New(profile, NativeDisplay{}).ProjectSession(&row)
			if got := row.Facets.ContextTelemetry; got == nil || *got.UsedTokens != 243_000 || got.ContextWindow != 828_000 || *got.InputTokens != 0 || len(got.Segments) != 0 {
				t.Fatalf("telemetry: %+v", got)
			}
			got := row.Facets.BackgroundTasks.Items
			if len(got) != 2 || got[0].Title != "go test ./..." || got[0].DetailCommand != command || got[0].Status != "failed" ||
				got[0].DurationMs == nil || *got[0].DurationMs != 3_000 || got[1].Kind != "subagent" || got[1].Status != "running" {
				t.Fatalf("background: %+v", got)
			}
		})
	}
}
