package harnesspolicy

import "github.com/shannon0321/jarvis/server/internal/proto"

// Main keeps a quarter of a small window free for the closing turn. A 100k
// reserve suffices on larger windows, with the same 700k ceiling on every harness.
const MainRolloverTrigger = 700_000

func MainRolloverTokens(effectiveWindow int) int {
	reserve := min(effectiveWindow/4, 100_000)
	return min(MainRolloverTrigger, effectiveWindow-reserve)
}

// LegacyContextUsage returns occupied tokens and the smallest known ceiling for the
// active native session. A zero ceiling leaves the choice to the caller.
func LegacyContextUsage(row proto.Session) (used, window int) {
	used, window = int(row.ContextTokens), int(row.ContextWindow)
	limit := func(n int) {
		if n > 0 && (window <= 0 || n < window) {
			window = n
		}
	}
	if b := row.ContextBreakdown(); b != nil && b.AutoCompactThreshold != nil {
		limit(*b.AutoCompactThreshold)
	}
	if row.Facets == nil {
		return used, window
	}
	if t := row.Facets.ContextTelemetry; t != nil {
		limit(int(t.ContextWindow))
		limit(int(t.CompactThresholdTokens))
		if used == 0 && t.UsedTokens != nil {
			used = int(*t.UsedTokens)
		}
	}
	if m := row.Facets.Context; m != nil && m.Source == proto.ContextSourceReported {
		limit(int(m.Window))
		limit(int(m.AutoCompactAt))
		if used == 0 {
			used = int(m.Used)
		}
	}
	return used, window
}
