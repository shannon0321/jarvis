package itemframes

import "github.com/shannon0321/jarvis/server/internal/proto"

type Direction uint8

const (
	Backward Direction = iota
	After
	Range
)

type Page struct {
	Items       []proto.Item `json:"items"`
	HasMore     bool         `json:"has_more"`
	MoreAfter   bool         `json:"more_after,omitempty"`
	More        bool         `json:"more,omitempty"`
	FoldedRange bool         `json:"folded_range,omitempty"`
	StrictRead  bool         `json:"strict_read,omitempty"`
	Partial     bool         `json:"partial,omitempty"`
	Span
}

// Span is where a batch of items sits in the transcript (node: transcript.Span), passed through to the apps:
// history names the version of the file (it changes when the file is replaced and seqs start over), from_seq the seq
// the batch continues from (only for batches that continue: catch-up, live pushes, after_seq), to_seq the last line it
// accounts for. Older nodes send none of it.
type Span struct {
	History string `json:"history,omitempty"`
	FromSeq *int   `json:"from_seq,omitempty"`
	ToSeq   *int   `json:"to_seq,omitempty"`
}

func (sp Span) Into(m map[string]any) map[string]any {
	if sp.History != "" {
		m["history"] = sp.History
	}
	if sp.FromSeq != nil {
		m["from_seq"] = *sp.FromSeq
	}
	if sp.ToSeq != nil {
		m["to_seq"] = *sp.ToSeq
	}
	return m
}

// BoundedPage selects as many complete sequence groups as fit. If the very first group is too large, the
// transport fragments that group, keeping its cursor indivisible even for a single large item.
func BoundedPage(page Page, direction Direction) ([]byte, error) {
	if page.Items == nil {
		page.Items = []proto.Item{}
	}
	raw, err := Marshal(page)
	if err != nil || len(raw) <= PageLimit || len(page.Items) == 0 {
		return raw, err
	}
	items := page.Items
	forward := direction != Backward
	from, to := 0, len(items)
	lastThrough := 0
	used := 1024
	if forward {
		to = 0
	} else {
		from = len(items)
	}
	for from > 0 || to < len(items) {
		lo, hi, through := from, to, 0
		if forward {
			lo, hi = to, to+1
			through = items[lo].Seq
			if page.FoldedRange {
				through = foldedThrough(items[lo])
			}
			for hi < len(items) && (items[hi].Seq == through || page.FoldedRange && items[hi].Seq < through) {
				if page.FoldedRange {
					through = max(through, foldedThrough(items[hi]))
				}
				hi++
			}
		} else {
			lo, hi = from-1, from
			for lo > 0 && items[lo-1].Seq == items[hi-1].Seq {
				lo--
			}
		}
		part, err := Marshal(items[lo:hi])
		if err != nil {
			return nil, err
		}
		used += len(part)
		if used > PageLimit && from != to {
			break
		}
		if forward {
			to = hi
			lastThrough = through
		} else {
			from = lo
		}
		if used >= PageLimit {
			break
		}
	}
	page.Items = items[from:to]
	if forward && to < len(items) {
		if direction == Range {
			page.More = true
			if page.FoldedRange {
				page.ToSeq = &lastThrough
			}
		} else {
			page.MoreAfter = true
			last := items[to-1].Seq
			if page.FromSeq != nil {
				last = max(last, *page.FromSeq)
			}
			page.ToSeq = &last
		}
	}
	if !forward && from > 0 {
		page.HasMore = true
		if page.FromSeq != nil {
			before := max(0, items[from].Seq-1)
			page.FromSeq = &before
		}
	}
	return Marshal(page)
}

func foldedThrough(item proto.Item) int {
	if item.Fold != nil {
		return max(item.Seq, item.Fold.ThroughSeq)
	}
	return item.Seq
}
