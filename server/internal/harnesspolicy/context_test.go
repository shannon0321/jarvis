package harnesspolicy

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLegacyContextUsageHonorsSmallerReportedLimits(t *testing.T) {
	t.Parallel()
	row := proto.Session{Agent: "agy", Launcher: "custom"}
	if _, w := LegacyContextUsage(row); w != 0 {
		t.Fatalf("invented a window without telemetry: %d", w)
	}
	row.ContextWindow = 1_048_576
	if _, w := LegacyContextUsage(row); w != 1_048_576 {
		t.Fatalf("model window: %d", w)
	}
	row.Facets = &proto.SessionFacets{ContextTelemetry: &proto.ContextTelemetry{CompactThresholdTokens: 900_000}}
	if _, w := LegacyContextUsage(row); w != 900_000 {
		t.Fatalf("native checkpoint: %d", w)
	}
	row.Facets.Context = &proto.ContextMeter{Source: proto.ContextSourceReported, Used: 125000, Window: 256000, AutoCompactAt: 230000}
	if used, w := LegacyContextUsage(row); used != 125000 || w != 230000 {
		t.Fatalf("meter: %d/%d", used, w)
	}
	row.SetContextBreakdown(&proto.ContextBreakdown{AutoCompactThreshold: proto.Int(210000)})
	if _, w := LegacyContextUsage(row); w != 210000 {
		t.Fatalf("breakdown: %d", w)
	}
	row.Facets.ContextTelemetry = &proto.ContextTelemetry{UsedTokens: proto.Int64(138000), CompactThresholdTokens: 200000}
	if used, w := LegacyContextUsage(row); used != 138000 || w != 200000 {
		t.Fatalf("telemetry: %d/%d", used, w)
	}
}

func TestMainRolloverReservesRoomBeforeCompaction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ window, full int }{
		{1_048_576, 800_000}, {1_000_000, 800_000}, {900_000, 800_000}, {899_999, 799_999},
		{800_000, 700_000}, {600_000, 500_000}, {400_001, 300_001}, {400_000, 300_000}, {200_000, 150_000}, {200_001, 150_001}, {0, 0},
	} {
		if got := MainRolloverTokens(tc.window); got != tc.full {
			t.Errorf("window %d: full at %d, want %d", tc.window, got, tc.full)
		}
	}
}
