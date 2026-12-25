package rollover

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// SummaryInput builds the bounded model input for explicit switches without a prepared handoff.
func SummaryInput(items []proto.Item, session, history, previousSummary string, sourcePartial, hasMore bool) (input []byte, partial bool) {
	summaryTurns := []prompts.HandoffTurn{}
	size := 0
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Kind != proto.KindText || (item.Role != "user" && item.Role != "assistant") || prompts.DecisionDelivery(item) != nil {
			continue
		}
		if item.Stored != nil && !item.Stored.Complete {
			partial = true
			continue
		}
		text := strings.TrimSpace(transcript.StripInjected(item.Text))
		if text == "" {
			continue
		}
		if size+len(text) > 120000 {
			partial = true
			break
		}
		size += len(text)
		summaryTurns = append(summaryTurns, prompts.HandoffTurn{Role: item.Role, Text: text})
	}
	slices.Reverse(summaryTurns)
	partial = partial || sourcePartial || hasMore
	payload := map[string]any{"previous_summary": previousSummary, "history": summaryTurns}
	if !sourcePartial && history != "" {
		if refs := transcript.SummaryReferences(items, session, history); len(refs) > 0 {
			payload["result_refs"] = refs
		}
	}
	input, _ = json.Marshal(payload)
	return input, partial
}

// WaitLogicalSummary waits for a model pause to end on an explicit switch.
func WaitLogicalSummary(ctx context.Context, run func() (assistantwire.ModelCompleteResult, error)) (assistantwire.ModelCompleteResult, error) {
	for {
		out, err := run()
		if err == nil {
			return out, nil
		}
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != assistantwire.CodeModelPaused {
			return out, err
		}
		var pause assistantwire.ModelPause
		_ = json.Unmarshal(re.Data, &pause)
		until, _ := time.Parse(time.RFC3339, pause.Until)
		wait := time.Until(until)
		if wait < time.Second {
			wait = time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return out, ctx.Err()
		case <-timer.C:
		}
	}
}

// RenderSegment prepends an already enclosed rollover checkpoint once, or
// wraps the summary and excerpts of an explicit model switch.
func (h LegacyHandoff[P]) RenderSegment(language, text string) string {
	if h.Rollover {
		return h.Summary + "\n\n" + text
	}
	turns := make([]prompts.HandoffTurn, 0, len(h.Recent))
	for _, t := range h.Recent {
		turns = append(turns, prompts.HandoffTurn{Role: t.Role, Text: t.Text})
	}
	return prompts.RenderSegmentHandoff(prompts.SegmentHandoff{Language: language, Summary: h.Summary, Recent: turns, Text: text, Partial: h.Partial})
}
