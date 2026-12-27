package harnesspolicy

import "github.com/shannon0321/jarvis/server/internal/proto"

// Every turn of the main conversation sends its whole context again, so a large window costs input on every wake: it
// goes on in a fresh segment at MainRolloverTrigger on every harness, or at three quarters of a smaller window.
const MainRolloverTrigger = 450_000

// MainRolloverTokens is where a main conversation with this effective window is full: it rolls over there.
func MainRolloverTokens(effectiveWindow int) int {
	return min(MainRolloverTrigger, (effectiveWindow*3+3)/4)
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
