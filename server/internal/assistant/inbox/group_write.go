package inbox

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
)

func (d *Domain) WriteGrouping(ctx context.Context, source assistantwire.InboxSource, batch connector.InboxThing, plan *Grouping) {
	candidates := d.groupCandidates(source.ID, batch.Thread, plan.Events)
	joinDMFallback(source.ID, batch, plan, candidates, d.deps.Clock.Now())
	foldNoise(source.ID, batch.Thread, plan, candidates)
	var saved []*InboxItem
	for _, e := range plan.Events {
		a := connector.GroupAppend{Thread: batch.Thread, Messages: e.Messages, Continues: e.Continues}
		var existing *EventText
		if e.Existing != "" {
			meta, current := d.existingEvent(e.Existing)
			if current == nil {
				a.Continues = e.Existing
			} else {
				a.Event, a.Meta, existing = current.ID, meta, current
			}
		}
		var thing connector.InboxThing
		if source.Meta {
			var err error
			thing, err = d.AppendEvent(ctx, source.ID, a)
			if err != nil {
				event := a.Event
				if event == "" {
					event = "a new event"
				}
				d.deps.Logf("inbox: %s: batch %s: writing %s: %v", source.ID, batch.Group.Batch, event, err)
				continue
			}
		} else {
			thing = ComposeEvent(source.ID, batch, a, existing)
		}
		e.Continues = a.Continues
		if it := d.putEvent(source, batch.Thread, e, thing, plan.Model); it != nil && !containsItem(saved, it) {
			saved = append(saved, it)
		}
	}
	// The connector already spent the batch. Keep accepted events in memory if writing fails.
	d.mu.Lock()
	saved = d.followMerged(saved, d.deps.Clock.Now())
	d.planArrivals(saved, func(*InboxItem) {}) // no round to undo: a failed event stays in memory as planned
	d.mu.Unlock()
	for id := range d.saveInbox(ctx, saved) {
		d.deps.Logf("inbox: %s: event %s could not be saved; it stays in memory until its next save", source.ID, id)
	}
	if len(saved) > 0 {
		d.RouteTasks(ctx)
	}
}

func (d *Domain) groupCandidates(source, thread string, assignments []Assignment) map[string]GroupCandidate {
	d.mu.Lock()
	defer d.mu.Unlock()
	candidates := make(map[string]GroupCandidate)
	for _, it := range d.items {
		if it.Group != nil && it.Group.Connector == source && SameConversation(it.Group.Thread, thread) {
			candidates[it.ID] = groupingCandidate(it)
		}
	}
	for _, e := range assignments {
		if it := d.items[e.Existing]; it != nil {
			candidates[it.ID] = groupingCandidate(it)
		}
	}
	return candidates
}

func (d *Domain) existingEvent(id string) (json.RawMessage, *EventText) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if it := d.items[id]; it != nil {
		return it.Meta, &EventText{ID: it.ID, Title: it.Title, Context: it.Context}
	}
	return nil, nil
}
