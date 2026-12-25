package inbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	groupConcurrency = 4
	groupAttempts    = 3
	groupCallTimeout = 30 * time.Second
	groupRetryWait   = time.Second
)

// Grouping is a validated connector assignment of a batch's messages.
type Grouping struct {
	Model      bool
	Candidates []string
	Events     []Assignment
}

type Assignment struct {
	Existing                     string
	Messages                     []string
	Title, Summary, Tier, Reason string
	Continues                    string
	Reopen                       *bool
	Urgent                       bool
	Settled                      string

	// Direct-chat fallback may combine new and existing entries into one rule floor.
	DMJoined, DMAssigned bool
	RuleFloor            string
	RuleFloorDefault     bool
}

// RelateBatches admits one batch at a time per source and conversation. Unhandled
// batches are left to the connector to report again on its next collection.
func (d *Domain) RelateBatches(ctx context.Context, source assistantwire.InboxSource, things []connector.InboxThing) []connector.InboxThing {
	rest := things[:0:0]
	for _, thing := range things {
		if thing.Group == nil {
			rest = append(rest, thing)
			continue
		}
		if !source.Group {
			d.groups.mu.Lock()
			if d.groups.undeclared == nil {
				d.groups.undeclared = map[string]bool{}
			}
			report := !d.groups.undeclared[source.ID]
			d.groups.undeclared[source.ID] = true
			d.groups.mu.Unlock()
			if report {
				d.deps.Logf("inbox: %s: hands batches to relate but does not declare group: they are dropped", source.ID)
			}
			continue
		}
		if thing.Thread == "" || thing.Group.Batch == "" || len(thing.Group.New) == 0 {
			continue
		}
		d.startBatch(context.WithoutCancel(ctx), source, thing)
	}
	return rest
}

func (d *Domain) startBatch(ctx context.Context, source assistantwire.InboxSource, thing connector.InboxThing) {
	key := [2]string{source.ID, thing.Thread}
	g := &d.groups
	g.mu.Lock()
	if _, busy := g.running[key]; busy || len(g.running) >= groupConcurrency {
		g.mu.Unlock()
		return
	}
	if g.running == nil {
		g.running = map[[2]string]struct{}{}
	}
	g.running[key] = struct{}{}
	g.wg.Add(1)
	g.mu.Unlock()
	go func() {
		defer func() {
			g.mu.Lock()
			delete(g.running, key)
			g.mu.Unlock()
			g.wg.Done()
		}()
		d.relateBatch(ctx, source, thing)
	}()
}

func (d *Domain) relateBatch(ctx context.Context, source assistantwire.InboxSource, t connector.InboxThing) {
	events := d.groupingCandidates(source.ID, t.Thread)
	plan, err := d.fallbackGroup(ctx, source.ID, t, events)
	switch {
	case errors.Is(err, errNoFallback):
		d.noteFallback(source.ID, true)
	case err != nil:
		d.deps.Logf("inbox: %s: batch %s: fallback grouping failed: %v", source.ID, t.Group.Batch, err)
	default:
		d.noteFallback(source.ID, false)
		d.WriteGrouping(ctx, source, t, &plan)
	}
}

func (d *Domain) noteFallback(source string, missing bool) {
	g := &d.groups
	g.mu.Lock()
	if g.missingFallback == nil {
		g.missingFallback = map[string]bool{}
	}
	previous := g.missingFallback[source]
	g.missingFallback[source] = missing
	g.mu.Unlock()
	switch {
	case missing && !previous:
		d.deps.Logf("inbox: %s: relating by the connector's rules: connector has no group.fallback", source)
	case !missing && previous:
		d.deps.Logf("inbox: %s: relating by the model again", source)
	}
}

// errNoFallback: the connector has no group.fallback (it answered an unknown method).
var errNoFallback = errors.New("no group.fallback")

// Unsupported says whether a connector answered that it has no such method.
func Unsupported(err error) bool {
	var re *rpc.Error
	if errors.As(err, &re) {
		switch re.Code {
		case "unknown_method", "unsupported", "no_capability":
			return true
		}
	}
	return false
}

// fallbackGroup has the connector group the batch by structure and holds its answer to the rules (each new message
// once; an existing event a listed one, open or done).
func (d *Domain) fallbackGroup(ctx context.Context, source string, t connector.InboxThing, events []connector.GroupEvent) (Grouping, error) {
	listed := map[string]bool{}
	candidateIDs := make([]string, 0, len(events))
	in := connector.GroupFallback{Thread: t.Thread, Batch: t.Group.Batch, Events: []connector.GroupEvent{}}
	for _, e := range events {
		listed[e.ID] = true
		candidateIDs = append(candidateIDs, e.ID)
		in.Events = append(in.Events, e)
	}
	cctx, cancel := context.WithTimeout(ctx, groupCallTimeout)
	defer cancel()
	res, err := d.deps.GroupSource.Fallback(cctx, source, in)
	if Unsupported(err) {
		return Grouping{}, errNoFallback
	}
	if err != nil {
		return Grouping{}, err
	}
	want := map[string]bool{}
	for _, m := range t.Group.New {
		want[m] = true
	}
	take := func(m string) error {
		if !want[m] {
			return fmt.Errorf("message %q is not one of the batch's, or placed twice", m)
		}
		delete(want, m)
		return nil
	}
	plan := Grouping{Candidates: candidateIDs}
	at := map[string]int{}
	for _, a := range res.Assign {
		if !listed[a.Event] {
			return Grouping{}, fmt.Errorf("event %q is not one of those it was given", a.Event)
		}
		if err := take(a.Message); err != nil {
			return Grouping{}, err
		}
		i, ok := at[a.Event]
		if !ok {
			i = len(plan.Events)
			at[a.Event] = i
			plan.Events = append(plan.Events, Assignment{Existing: a.Event})
		}
		plan.Events[i].Messages = append(plan.Events[i].Messages, a.Message)
	}
	keys := map[string]bool{}
	for _, n := range res.New {
		if n.Key == "" || keys[n.Key] || len(n.Messages) == 0 {
			return Grouping{}, fmt.Errorf("new event %q: no key, a key twice, or no messages", n.Key)
		}
		keys[n.Key] = true
		for _, m := range n.Messages {
			if err := take(m); err != nil {
				return Grouping{}, err
			}
		}
		pe := Assignment{Messages: n.Messages, Title: n.Title}
		if n.RuleTier.Known() {
			pe.Tier = string(n.RuleTier)
		}
		plan.Events = append(plan.Events, pe)
	}
	if len(want) > 0 {
		return Grouping{}, fmt.Errorf("%d message(s) placed nowhere", len(want))
	}
	return plan, nil
}

// AppendEvent is one group.append (at the hub), tried groupAttempts times; an answer without an id is a failure. The
// tries carry one append id: one whose answer was lost on the way (the plugin wrote it) is answered by the hub from
// what the plugin said, not written again.
func (d *Domain) AppendEvent(ctx context.Context, source string, a connector.GroupAppend) (connector.InboxThing, error) {
	var err error
	wait := groupRetryWait
	for try := range groupAttempts {
		if try > 0 {
			select {
			case <-ctx.Done():
				return connector.InboxThing{}, ctx.Err()
			case <-d.deps.Clock.After(wait):
			}
			wait *= 2
		}
		cctx, cancel := context.WithTimeout(ctx, groupCallTimeout)
		thing, appendErr := d.deps.GroupSource.Append(cctx, source, a)
		cancel()
		err = appendErr
		if err == nil && thing.ID == "" {
			err = errors.New("the answer has no id")
		}
		if err == nil {
			return thing, nil
		}
	}
	return connector.InboxThing{}, err
}
