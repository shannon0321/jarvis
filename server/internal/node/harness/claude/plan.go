package claude

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// planEvent adapts tool calls and receipts to the standard execution-plan channel.
func (d *decoder) planEvent(child string, item *proto.Item, receipt json.RawMessage) {
	if !transcript.IsPlanTool(item.ToolName) {
		return
	}
	tracker := d.plans[child]
	if tracker == nil {
		tracker = &transcript.PlanTracker{}
		d.plans[child] = tracker
	}
	var toolResult struct {
		Task json.RawMessage `json:"task"`
	}
	if item.Kind == proto.KindToolResult && item.ToolName == "TaskCreate" {
		_ = json.Unmarshal(receipt, &toolResult)
	}
	event := *item
	event.TS = d.cfg.Clock.Now()
	plan := tracker.Observe(event, toolResult.Task)
	if plan == nil {
		return
	}
	item.Facets.Plan = plan
	if child == "" {
		d.s.row.Plan = tracker.Plan
		facets := proto.SessionFacets{}
		if d.s.row.Facets != nil {
			facets = *d.s.row.Facets
		}
		facets.Plan = &proto.SessionPlan{Entries: plan.Entries, At: event.TS}
		d.s.row.Facets = &facets
	}
}
