package wiring

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
)

const (
	// flowWindow is how far back a rule's counts go, as the flow's own.
	flowWindow = 24 * time.Hour
	// How long the Inbox keeps a receipt: a handled one, and a failed or uncertain one.
	settledDays, attentionDays = 30, 90
	// runsShown is how many of a rule's latest receipts it shows opened.
	runsShown = 5
)

// flowRows are the inbox rules that did something lately, have something open or are held back.
func flowRows(facts *wiringstore.InboxFacts) []assistantwire.WiringRow {
	if facts == nil {
		return nil
	}
	type rule struct {
		f       assistantwire.WiringFlowFacts
		paused  string
		handled int // what was not a filing
	}
	rules := map[string]*rule{}
	of := func(id, source string) *rule {
		r := rules[id]
		if r == nil {
			r = &rule{f: assistantwire.WiringFlowFacts{Sources: []string{}}}
			rules[id] = r
		}
		if source != "" && !slices.Contains(r.f.Sources, source) {
			r.f.Sources = append(r.f.Sources, source)
		}
		return r
	}
	for _, c := range facts.Recent {
		r := of(c.RuleID, c.Source)
		switch {
		case c.State == assistantwire.InboxDeliveryPending || c.State == assistantwire.InboxDeliveryRunning:
			r.f.Waiting += c.Count
			r.handled += c.Count
		case strings.HasPrefix(c.Reason, "gate_"):
			r.f.Gated += c.Count
		case c.State == assistantwire.InboxDeliveryDelivered:
			r.f.Delivered += c.Count
			r.handled += c.Count
		case c.State != assistantwire.InboxDeliveryFailed && c.State != assistantwire.InboxDeliveryUncertain:
			r.handled += c.Count
		}
	}
	for _, c := range facts.Open {
		r := of(c.RuleID, c.Source)
		r.handled += c.Count
		if c.State == assistantwire.InboxDeliveryFailed {
			r.f.Failed += c.Count
		} else {
			r.f.Uncertain += c.Count
		}
	}
	for _, p := range facts.Paused {
		of(p.RuleID, "").paused = p.By
	}
	rows := make([]assistantwire.WiringRow, 0, len(rules))
	for id, r := range rules {
		slices.Sort(r.f.Sources)
		r.f.Group = "consume"
		if r.f.Gated > 0 && r.handled == 0 {
			r.f.Group = "gate"
		}
		row := assistantwire.WiringRow{ID: rowID(flowRow, id), Kind: "inbox_rule", Title: id, RuleID: id, Enabled: true,
			State: "active", Partition: assistantwire.WiringRegular, Coverage: coverageObserved,
			Links: []assistantwire.WiringLink{{Type: "inbox"}}, WiringFlowFacts: &r.f}
		switch {
		case r.paused == pausedByBreaker:
			row.Paused, row.State, row.ExceptionReason, row.Partition = true, "tripped", assistantwire.WiringAlertTripped, assistantwire.WiringException
		case r.f.Failed+r.f.Uncertain > 0:
			row.State, row.ExceptionReason, row.Partition = "attention", assistantwire.WiringAlertUncertain, assistantwire.WiringException
		}
		if r.paused != "" && !row.Paused {
			row.Paused, row.State = true, "paused"
		}
		rows = append(rows, row)
	}
	return rows
}

// channelRows are the ways in as rows, each with how many rules take what comes through it.
func channelRows(channels []Channel, flows []assistantwire.WiringRow) []assistantwire.WiringRow {
	kinds := map[string]string{ChatPlugins: "channel_plugin", Connectors: "inbox_connector", HTTPPush: "http_ingest"}
	rows := make([]assistantwire.WiringRow, 0, len(channels))
	for _, c := range channels {
		rules := 0
		for _, f := range flows {
			if c.Source != "" && slices.Contains(f.Sources, c.Source) {
				rules++
			}
		}
		row := assistantwire.WiringRow{ID: rowID(channelRow, c.Class+"\x00"+c.ID), Kind: kinds[c.Class], Title: c.Title,
			Enabled: c.State != "disabled", State: c.State, Coverage: c.Coverage, LastObservedAt: c.LastObservedAt,
			Partition: assistantwire.WiringRegular, Links: []assistantwire.WiringLink{{Type: "inbox"}},
			WiringChannelFacts: &assistantwire.WiringChannelFacts{Class: c.Class, Source: c.Source, Toggle: c.Toggle,
				TrustSelfReported: c.TrustSelfReported, RulesCount: rules, DirectMain: c.DirectMain, Received: c.Received,
				LastEventAt: c.LastEventAt}}
		switch c.State {
		case "unauthenticated", "read_error":
			row.Partition, row.ExceptionReason = assistantwire.WiringException, assistantwire.WiringAlertSourceDown
		case "disabled":
			row.Partition = assistantwire.WiringInactive
		}
		rows = append(rows, row)
	}
	return rows
}

// inboxSection is the flow of the last day, the rules over it and the ways in: a page of rules, with the ways in beside
// them when both fit one page together.
func (d *Domain) inboxSection(ctx context.Context, out *assistantwire.Wiring, s snapshot, q Query) error {
	inbox := &assistantwire.WiringInboxSection{Window: "24h", SettledDays: settledDays, AttentionDays: attentionDays,
		Source: q.Source, Groups: []assistantwire.WiringChannelGroup{}, Flows: []assistantwire.WiringRow{},
		Coverage: assistantwire.WiringInboxCoverage{Flow: coverageUnobserved, Channels: coverageUnobserved}}
	var channels []Channel
	if d.deps.Inbox != nil {
		if flow, err := d.deps.Inbox.Flow(ctx); err != nil {
			d.deps.Logf("wiring: inbox flow: %v", err)
		} else {
			inbox.Flow, inbox.Coverage.Flow = &flow, coverageObserved
		}
		var err error
		if channels, err = d.deps.Inbox.Channels(ctx); err != nil {
			d.deps.Logf("wiring: channels: %v", err)
		} else {
			inbox.Coverage.Channels = coverageObserved
		}
	}
	if s.facts != nil {
		uncertain := 0
		for _, c := range s.facts.Open {
			if c.State == assistantwire.InboxDeliveryUncertain {
				uncertain += c.Count
			}
		}
		inbox.UncertainOpen, inbox.NextFlushAt = &uncertain, s.facts.NextFlushAt
	}
	flows := flowRows(s.facts)
	ways := channelRows(channels, flows)
	for _, class := range []string{ChatPlugins, Connectors, HTTPPush} {
		group := assistantwire.WiringChannelGroup{Class: class}
		for _, r := range ways {
			if r.Class != class {
				continue
			}
			group.Count++
			if r.Partition == assistantwire.WiringException {
				group.Attention++
			}
		}
		inbox.Groups = append(inbox.Groups, group)
	}
	if q.Source != "" {
		flows = slices.DeleteFunc(flows, func(r assistantwire.WiringRow) bool { return !slices.Contains(r.Sources, q.Source) })
	}
	if q.Class != "" {
		ways = slices.DeleteFunc(ways, func(r assistantwire.WiringRow) bool { return r.Class != q.Class })
	}
	out.Inbox = inbox
	if q.List == assistantwire.WiringListChannels {
		page, list := paginate(assistantwire.WiringListChannels, ways, q.paging(q.Class))
		split(&list, page)
		out.List = list
		return nil
	}
	together := len(flows)+len(ways) <= onePage
	page, list := paginate(assistantwire.WiringListFlows, flows, q.paging(q.Source))
	if q.List == assistantwire.WiringListFlows {
		inbox.Flows = page
	}
	out.List = list
	if together && len(ways) > 0 {
		all, _ := paginate(assistantwire.WiringListChannels, ways, pageQuery{})
		inactive, _ := paginate(assistantwire.WiringListChannels, ways, pageQuery{Inactive: true})
		inbox.Channels = append(slices.Clone(all), inactive...)
	}
	return nil
}
