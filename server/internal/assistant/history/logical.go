package history

import (
	"context"
	"errors"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LogicalInputs counts visible sources before reading their positions. An empty
// active segment is still part of the logical generation.
func LogicalInputs(ctx context.Context, generation string, segments []conversationlog.Segment,
	read func(context.Context, string, string, map[string]any, any) error, observe func(context.Context, string, string, string) error) (proto.UserInputIndex, error) {
	out := proto.UserInputIndex{History: generation, Inputs: []proto.UserInputPosition{}, LogicalSegments: len(segments)}
	for _, seg := range segments {
		var source proto.UserInputIndex
		if err := read(ctx, seg.MachineID, assistantwire.DeviceSessionItems, map[string]any{"session_id": seg.SessionID, "user_inputs": true}, &source); err != nil {
			return proto.UserInputIndex{}, err
		}
		if source.Total != len(source.Inputs) || source.Inputs == nil {
			return proto.UserInputIndex{}, errors.New("incomplete source input positions")
		}
		if source.History != "" && source.History != seg.SourceHistory {
			if err := observe(ctx, seg.MachineID, seg.SessionID, source.History); err != nil {
				return proto.UserInputIndex{}, err
			}
		}
		for _, it := range source.Inputs {
			seq, visible, err := seg.ProjectSeq(it.Seq)
			if err != nil {
				return proto.UserInputIndex{}, err
			}
			if !visible {
				continue
			}
			out.Inputs = append(out.Inputs, proto.UserInputPosition{ID: seg.ItemID(it.ID), Seq: seq})
		}
	}
	out.Total = len(out.Inputs)
	return out, nil
}

// LogicalPage walks visible segments in paging order. Each source owns a
// disjoint interval of physical lines, including lines with no rendered item.
func (p Params) LogicalPage(machine, session, generation string, segments []conversationlog.Segment,
	read func(conversationlog.Segment, map[string]any) (Page, error)) (Page, error) {
	page := Page{History: generation, Items: []proto.Item{}}
	forward := p.forward()
	want := p.positions(conversationlog.MaxLogicalSeq)
	limit := p.PageLimit()
	remaining := min(p.Turns, 10)
	var coverage []conversationlog.Range
	for n := range segments {
		i := n
		if !forward {
			i = len(segments) - 1 - n
		}
		seg := segments[i]
		through := want.Through
		if seg.FrozenEnd != nil {
			end, err := seg.Seq(*seg.FrozenEnd)
			if err != nil {
				return page, err
			}
			through = min(through, end)
		}
		if through <= max(want.From, seg.Offset) {
			continue
		}
		source, err := read(seg, p.segmentQuery(seg, want.From, through, limit-len(page.Items), remaining))
		if err != nil {
			return page, err
		}
		base := len(page.Items)
		for _, item := range source.Items {
			it, visible, err := seg.Project(item, machine, session, generation)
			if err != nil {
				return page, err
			}
			if visible && it.Seq > want.From && it.Seq <= through {
				page.Items = append(page.Items, it)
			}
		}
		from, to, err := source.logicalSpan(seg)
		if err != nil {
			return page, err
		}
		coverage = conversationlog.MergeRanges(coverage, conversationlog.Range{From: from, Through: to})
		page.Partial = page.Partial || source.Partial || source.ToSeq == nil
		if forward {
			// A frozen source must cover its public end before we can
			// advance into the next segment, even if it reports no more.
			page.MoreAfter = to < through && (source.MoreAfter || seg.FrozenEnd != nil)
			if page.MoreAfter && !source.MoreAfter {
				page.Partial = true
			}
			if page.MoreAfter || to >= want.Through {
				break
			}
			if len(page.Items) >= limit {
				page.MoreAfter = i+1 < len(segments)
				break
			}
			continue
		}
		if remaining > 0 {
			start, seen := proto.ExchangeStart(page.Items[base:], remaining, limit-base, p.exchangeInput)
			page.Items = slices.Delete(page.Items, base, base+start)
			remaining -= seen
		}
		// Reverse each native block, then the combined page, preserving ties.
		slices.Reverse(page.Items[base:])
		if source.HasMore != nil && *source.HasMore || len(page.Items) >= limit || p.Turns > 0 && remaining == 0 {
			break
		}
	}
	if !forward {
		slices.Reverse(page.Items)
	}
	page.finishLogical(p, want, coverage)
	return page, nil
}

func (page *Page) finishLogical(p Params, want conversationlog.Range, coverage []conversationlog.Range) {
	forward, limit := p.forward(), p.PageLimit()
	from, to := want.From, want.From
	if len(coverage) > 0 {
		to = min(want.Through, coverage[len(coverage)-1].Through)
		if !forward {
			from = coverage[0].From
		}
	}
	if forward {
		last := min(limit, len(page.Items))
		for last < len(page.Items) && page.Items[last].Seq == page.Items[last-1].Seq {
			last++
		}
		page.Items = page.Items[:last]
		if last >= limit && page.Items[last-1].Seq < to {
			to = page.Items[last-1].Seq
			page.MoreAfter = true
		}
		if p.Through != nil {
			page.More, page.MoreAfter = page.MoreAfter, false
		}
	} else {
		first := max(0, len(page.Items)-limit)
		for first > 0 && page.Items[first].Seq == page.Items[first-1].Seq {
			first--
		}
		page.Items = page.Items[first:]
		if len(page.Items) >= limit || p.Turns > 0 && len(page.Items) > 0 {
			from = max(from, page.Items[0].Seq-1)
		}
		page.HasMore = new(from > 0)
	}
	to = max(from, to)
	page.FromSeq, page.ToSeq = &from, &to
	page.Partial = page.Partial || !conversationlog.Covers(coverage, from, to)
	page.ApplyPresentation(p)
}
