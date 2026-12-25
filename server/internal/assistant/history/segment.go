package history

import "github.com/shannon0321/jarvis/server/internal/conversationlog"

func (p Params) forward() bool { return p.After != nil || p.Through != nil }

// positions normalizes public cursors to the same (from, through] interval.
func (p Params) positions(end int) conversationlog.Range {
	r := conversationlog.Range{From: max(0, intValue(p.After)), Through: end}
	if p.Through != nil {
		r.From, r.Through = max(0, intValue(p.From)-1), *p.Through
	}
	if p.Before != nil && *p.Before > 0 {
		r.Through = min(r.Through, *p.Before-1)
	}
	return r
}

// Native range replies can omit the generation. Use the versioned incremental
// cursor and clip the result at the public end of the requested interval.
func (p Params) segmentQuery(seg conversationlog.Segment, from, through, limit, turns int) map[string]any {
	q := map[string]any{"session_id": seg.SessionID, "limit": limit, "lazy_images": p.LazyImages, "strict_read": p.Strict, "turn_telemetry": p.TurnTelemetry}
	if p.forward() {
		q["after_seq"] = max(0, from-seg.Offset)
		return q
	}
	if seg.FrozenEnd != nil || p.Before != nil && *p.Before > 0 {
		q["before_seq"] = through - seg.Offset + 1
	}
	if turns > 0 {
		q["turns"], q["visible_exchanges"] = turns, p.VisibleExchanges
	}
	return q
}

// logicalSpan supports native pages without explicit coverage. A missing end
// provides only a partial preview, even when individual items have positions.
func (p Page) logicalSpan(seg conversationlog.Segment) (int, int, error) {
	from, through := intValue(p.FromSeq), intValue(p.ToSeq)
	if p.ToSeq == nil {
		for _, it := range p.Items {
			through = max(through, it.Seq)
		}
	}
	if p.FromSeq == nil && p.HasMore != nil && *p.HasMore && len(p.Items) > 0 {
		from = p.Items[0].Seq - 1
	}
	return seg.Span(from, through)
}
