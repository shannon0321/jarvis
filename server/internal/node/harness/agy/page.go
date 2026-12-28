package agy

import (
	"sort"
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// WithLiveItems appends controller-owned items after the native cursor. A native
// append changes the view's history because it moves the live items' sequences.
// The native reader and its send-evidence cursor remain untouched.
func WithLiveItems(h *Projection, ref Ref, session string, live []proto.Item) *Projection {
	if h == nil {
		h = empty(ref)
		if ref.Conversation == "" {
			h.token += session
		}
	}
	if len(h.workItems)+len(live) == 0 {
		return h
	}
	first := live
	if len(h.workItems) > 0 {
		first = h.workItems
	}
	view := *h
	view.token += ":live:" + strconv.Itoa(h.seq) + ":" + first[0].ID
	if len(h.workItems) != 0 && len(live) != 0 {
		view.token += ":" + strconv.Itoa(len(h.workItems))
	}
	view.items = make([]proto.Item, 0, len(h.items)+len(h.workItems)+len(live))
	view.items = append(view.items, h.items...)
	for _, group := range [][]proto.Item{h.workItems, live} {
		for _, item := range group {
			view.seq++
			item.Seq = view.seq
			view.items = append(view.items, item)
		}
	}
	return &view
}

type PageParams struct {
	ItemID           string `json:"item_id"`
	History          string `json:"history"`
	SinceSeq         int    `json:"since_seq"`
	BeforeSeq        int    `json:"before_seq"`
	AfterSeq         *int   `json:"after_seq"`
	Limit            int    `json:"limit"`
	Turns            int    `json:"turns"`
	VisibleExchanges bool   `json:"visible_exchanges"`
	FromSeq          int    `json:"from_seq"`
	ThroughSeq       int    `json:"through_seq"`
	FromID           string `json:"from_id"`
	ThroughID        string `json:"through_id"`
	UserInputs       bool   `json:"user_inputs"`
	FoldWork         bool   `json:"fold_work"`
	FoldRange        bool   `json:"fold_range"`
	StrictRead       bool   `json:"strict_read"`
	SourceRows       bool   `json:"source_rows"`
}

func LightItems(items []proto.Item) []proto.Item {
	out := make([]proto.Item, 0, len(items))
	for _, it := range items {
		out = append(out, transcript.LightItem(it))
	}
	return out
}

func agyIndex(items []proto.Item, seq int) int {
	return sort.Search(len(items), func(i int) bool { return items[i].Seq >= seq })
}

func AfterIndex(items []proto.Item, seq int) int {
	return sort.Search(len(items), func(i int) bool { return items[i].Seq > seq })
}

func (h Projection) After(since int) (items []proto.Item, span transcript.Span, more bool) {
	items = h.items[AfterIndex(h.items, since):]
	span = transcript.Span{History: h.token, From: since, To: max(since, h.seq)}
	if len(items) > 500 {
		// Keep every item from the same native step on the same page.
		end := AfterIndex(items, items[499].Seq)
		more = end < len(items)
		items = items[:end]
		if more {
			span.To = items[end-1].Seq
		}
	}
	return LightItems(items), span, more
}

func agyUserInput(it proto.Item) bool {
	return it.Role == "user" && (it.Kind == proto.KindText || (it.Kind == proto.KindImage && it.ToolUseID == ""))
}

func (h Projection) Page(p PageParams) any {
	if p.UserInputs {
		positions := transcript.UserInputPositions(h.items)
		return proto.UserInputIndex{Total: len(positions), Inputs: positions, History: h.token}
	}
	items := h.items
	if p.ThroughSeq > 0 {
		from, to := agyIndex(items, p.FromSeq), AfterIndex(items, p.ThroughSeq)
		items = items[min(from, to):to]
		if p.FoldRange && p.FoldWork && p.FromSeq >= 0 && p.FromSeq <= p.ThroughSeq {
			through, more := p.ThroughSeq, false
			if len(items) > 2000 {
				end := AfterIndex(items, items[1999].Seq)
				more = end < len(items)
				items = items[:end]
				if more {
					through = items[end-1].Seq
				}
			}
			folded, found := transcript.FoldWorkRange(LightItems(items), p.FromSeq, p.ThroughSeq, more, p.FromID, p.ThroughID)
			if !found {
				return map[string]any{"items": []proto.Item{}}
			}
			return map[string]any{
				"items": folded, "more": more, "folded_range": true,
				"history": h.token, "from_seq": p.FromSeq, "to_seq": through,
			}
		}
		if len(items) > 1000 {
			end := AfterIndex(items, items[999].Seq)
			return map[string]any{"items": LightItems(items[:end]), "more": end < len(items)}
		}
		return map[string]any{"items": LightItems(items), "more": false}
	}
	if p.AfterSeq != nil {
		page, span, more := h.After(*p.AfterSeq)
		return withSpan(map[string]any{"items": page, "has_more": false, "more_after": more}, span, true)
	}
	span := transcript.Span{History: h.token, To: h.seq}
	if p.BeforeSeq > 0 {
		items = items[:agyIndex(items, p.BeforeSeq)]
		span.To = 0
		if len(items) > 0 {
			span.To = items[len(items)-1].Seq
		}
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 80
	}
	start := max(0, len(items)-min(limit, 500))
	if p.Turns > 0 && p.VisibleExchanges {
		start, _ = transcript.VisibleExchangeStart(items, p.Turns)
	} else if p.Turns > 0 {
		turns := min(p.Turns, 10)
		start = max(0, len(items)-2000)
		lastSeq := -1
		for i := len(items) - 1; i >= start; i-- {
			if agyUserInput(items[i]) && items[i].Seq != lastSeq {
				lastSeq = items[i].Seq
				turns--
				if turns == 0 {
					start = i
					break
				}
			}
		}
	}
	if start > 0 {
		start = agyIndex(items, items[start].Seq)
	}
	items = LightItems(items[start:])
	if p.FoldWork {
		items = transcript.FoldWork(items)
	}
	result := withSpan(map[string]any{"items": items, "has_more": start > 0}, span, false)
	if p.StrictRead && p.SourceRows {
		if p.BeforeSeq > 0 {
			result["to_seq"] = min(h.seq, p.BeforeSeq-1)
		}
		if start > 0 {
			span.From = items[0].Seq - 1
		}
		result["from_seq"] = span.From
		result["strict_read"] = true
	}
	return result
}

func withSpan(m map[string]any, sp transcript.Span, continues bool) map[string]any {
	if sp.History != "" {
		m["history"] = sp.History
	}
	m["to_seq"] = sp.To
	if continues {
		m["from_seq"] = sp.From
	}
	return m
}
