package wiring

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/builtinmcp"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
)

func (d *Domain) androidStatuses(ctx context.Context, machine string) (assistantwire.WiringAndroidStatusResponse, error) {
	ops, ok := d.ops.(androidStatusReader)
	if !ok {
		return assistantwire.WiringAndroidStatusResponse{}, ErrUnavailable
	}
	machines, statuses, err := ops.AndroidStatuses(ctx, machine)
	return assistantwire.WiringAndroidStatusResponse{SourceID: rowID(sourceRow, builtinmcp.Android), Machines: machines, Statuses: statuses}, err
}

func (d *Domain) reload(ctx context.Context, req assistantwire.WiringPauseRequest) (assistantwire.MCPSourceReloadResult, error) {
	var out assistantwire.MCPSourceReloadResult
	if req.Paused != nil || req.Enabled != nil {
		return out, fmt.Errorf("%w: reload takes no paused or enabled field", ErrInvalid)
	}
	prefix, id, ok := rowOf(req.ID)
	if !ok || prefix != sourceRow {
		return out, ErrNotFound
	}
	if d.ops == nil {
		return out, ErrUnavailable
	}
	if req.MachineID != "" {
		if ops, ok := d.ops.(interface {
			ReloadMCPSourceOn(context.Context, string, string) (assistantwire.MCPSourceReloadResult, error)
		}); ok {
			return ops.ReloadMCPSourceOn(ctx, id, req.MachineID)
		}
		return out, ErrUnavailable
	}
	return d.ops.ReloadMCPSource(ctx, id)
}

func (d *Domain) preflight(ctx context.Context, req assistantwire.WiringDryRunRequest) (assistantwire.WiringDryRun, error) {
	importing := len(req.MCPImport) != 0
	if req.Event != "" || importing && len(req.LegoBundle) != 0 {
		return assistantwire.WiringDryRun{}, fmt.Errorf("%w: submit one of event, mcp_import or lego_bundle", ErrInvalid)
	}
	if d.ops == nil {
		return assistantwire.WiringDryRun{}, ErrUnavailable
	}
	var validation assistantwire.ValidationReport
	var preview json.RawMessage
	var err error
	if importing {
		preview, err = d.ops.PreviewMCPImport(ctx, req.MCPImport)
		if issues := assistantwire.ValidationIssues(err); issues != nil || err == nil {
			validation = assistantwire.NewValidationReport("mcp_sources", issues)
			err = nil
		}
	} else {
		validation, preview, err = d.ops.PreviewLegoBundle(ctx, req.LegoBundle)
	}
	if err != nil {
		return assistantwire.WiringDryRun{}, err
	}
	return assistantwire.WiringDryRun{Plane: "manager", Matches: []assistantwire.WiringDryMatch{}, Invalid: []string{},
		Unobserved: []string{}, Validation: &validation, Preview: preview}, nil
}

// Brick opens one row: a source's tools for a kind, a rule's declaration and latest events, or an inbox rule's latest
// receipts. kind and lazy and page are a source's alone.
func (d *Domain) Brick(ctx context.Context, id, kind string, lazy bool, page int) (assistantwire.WiringBrick, error) {
	prefix, own, ok := rowOf(id)
	if !ok {
		return assistantwire.WiringBrick{}, ErrNotFound
	}
	if kind == "" {
		kind = "main"
	}
	if !slices.Contains(Kinds, kind) {
		return assistantwire.WiringBrick{}, fmt.Errorf("%w: unknown kind", ErrInvalid)
	}
	s, err := d.collect(ctx)
	if err != nil {
		return assistantwire.WiringBrick{}, err
	}
	var rows []assistantwire.WiringRow
	switch prefix {
	case sourceRow:
		rows = d.sourceRows(s, kind)
	case hookRow:
		rows = d.hookRows(s)
	case flowRow:
		rows = flowRows(s.facts)
	case channelRow:
		if d.deps.Inbox != nil {
			channels, err := d.deps.Inbox.Channels(ctx)
			if err != nil {
				return assistantwire.WiringBrick{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
			}
			rows = channelRows(channels, flowRows(s.facts))
		}
	}
	i := slices.IndexFunc(rows, func(r assistantwire.WiringRow) bool { return r.ID == id })
	if i < 0 {
		return assistantwire.WiringBrick{}, ErrNotFound
	}
	out := assistantwire.WiringBrick{Row: rows[i]}
	switch prefix {
	case sourceRow:
		out.Tools = sourceTools(s.kinds[kind], own, lazy, kind, page)
	case hookRow:
		out.Hook = d.hookDetail(s.rules[i]) // hookRows keeps the rules' order
	case flowRow:
		runs, err := d.deps.Inbox.Runs(ctx, own, runsShown)
		if err != nil {
			return assistantwire.WiringBrick{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if runs == nil {
			runs = []assistantwire.InboxDeliverySummary{}
		}
		for i := range runs { // the words of a failure stay with the Inbox: here its state and reason code say it
			runs[i].Error, runs[i].Outcome = "", ""
		}
		out.Flow = &assistantwire.WiringFlowDetail{Runs: runs}
	}
	return out, nil
}

// traceUnobserved is what the ring never holds: what a computer's own hooks and tools do, and what passed untouched.
var traceUnobserved = []string{"computer_hooks", "passed_calls"}

// TracePage is a page of the ring, with what it covers.
func (d *Domain) TracePage(ctx context.Context, q TraceQuery) (assistantwire.WiringTrace, error) {
	out, err := d.deps.Trace.page(q)
	if err != nil {
		return out, err
	}
	out.Coverage.OfflineNodes, out.Coverage.Unobserved = []assistantwire.WiringNodeRef{}, traceUnobserved
	if d.deps.Fleet != nil {
		summary := nodeSummary(d.deps.Fleet.Computers(ctx))
		out.Coverage.OfflineNodes, out.Coverage.OfflineCount = summary.OfflineList, summary.Offline
	}
	return out, nil
}

// Pause holds back a hook or a configured source, or every user hook, and lets it go again. Letting go never brings a
// definition the owner did not approve into force.
func (d *Domain) Pause(ctx context.Context, req assistantwire.WiringPauseRequest) (assistantwire.WiringPauseResult, error) {
	var out assistantwire.WiringPauseResult
	if req.Target == assistantwire.WiringMachineSource {
		return d.setSourceMachine(ctx, req)
	}
	if req.Enabled != nil || req.MachineID != "" {
		return out, ErrInvalid
	}
	if req.Paused == nil {
		return out, fmt.Errorf("%w: paused is true or false", ErrInvalid)
	}
	paused := *req.Paused
	st := d.deps.Store()
	if st == nil {
		return out, fmt.Errorf("%w: no database", ErrUnavailable)
	}
	var kind, id string
	switch req.Target {
	case assistantwire.WiringPauseAllHooks:
		if req.ID != "" {
			return out, fmt.Errorf("%w: all_hooks takes no id", ErrInvalid)
		}
		kind, id = managerstore.BrickHook, wiringstore.AllHooks
	case assistantwire.WiringPauseHook:
		prefix, own, ok := rowOf(req.ID)
		if !ok || prefix != hookRow {
			return out, ErrNotFound
		}
		kind, id = managerstore.BrickHook, strings.Split(own, "\x00")[0]
		if err := d.pausableHook(ctx, st, id, paused); err != nil {
			return out, err
		}
	case assistantwire.WiringPauseSource:
		prefix, own, ok := rowOf(req.ID)
		if !ok || prefix != sourceRow {
			return out, ErrNotFound
		}
		kind, id = managerstore.BrickSource, own
		if _, found, err := st.ExtensionBrick(ctx, kind, id); err != nil {
			return out, fmt.Errorf("%w: %w", ErrUnavailable, err)
		} else if !found {
			return out, d.unconfiguredSource(ctx, id)
		}
	default:
		return out, fmt.Errorf("%w: target is hook, source or all_hooks", ErrInvalid)
	}
	b, err := st.SetExtensionBrickPaused(ctx, kind, id, paused, pausedByOwner, "")
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if kind == managerstore.BrickHook && d.deps.HooksChanged != nil {
		d.deps.HooksChanged()
	}
	all := paused && req.Target == assistantwire.WiringPauseAllHooks
	if req.Target != assistantwire.WiringPauseAllHooks {
		brake, found, err := st.ExtensionBrick(ctx, managerstore.BrickHook, wiringstore.AllHooks)
		if err != nil {
			return out, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		all = found && brake.Paused
	}
	out = assistantwire.WiringPauseResult{Target: req.Target, ID: req.ID, Paused: paused, AllHooksPaused: all}
	if b.Body != "" || b.PendingDigest != "" {
		out.ActivationState = b.State(d.deps.CardLive(b.Kind, b.PendingCardID))
	}
	row := assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainWiring, Event: "pause", Plane: "manager",
		Stage: "owner", Outcome: assistantwire.WiringOutcomePaused}
	if !paused {
		row.Event, row.Outcome = "resume", assistantwire.WiringOutcomeResumed
	}
	switch req.Target {
	case assistantwire.WiringPauseHook:
		row.RuleID = id
	case assistantwire.WiringPauseSource:
		row.SourceID = id
		if d.deps.Changed != nil {
			d.deps.Changed()
		}
	default:
		row.RuleID = wiringstore.AllHooks
	}
	d.deps.Trace.Publish(row)
	return out, nil
}

func (d *Domain) setSourceMachine(ctx context.Context, req assistantwire.WiringPauseRequest) (assistantwire.WiringPauseResult, error) {
	var out assistantwire.WiringPauseResult
	if req.Enabled == nil || req.Paused != nil || req.MachineID == "" {
		return out, ErrInvalid
	}
	prefix, id, ok := rowOf(req.ID)
	if !ok || prefix != sourceRow {
		return out, ErrNotFound
	}
	ops, ok := d.ops.(interface {
		SetMCPSourceMachine(context.Context, string, string, bool) ([]string, error)
	})
	if !ok {
		return out, ErrUnavailable
	}
	machines, err := ops.SetMCPSourceMachine(ctx, id, req.MachineID, *req.Enabled)
	if err != nil {
		return out, err
	}
	if machines == nil {
		machines = []string{}
	}
	return assistantwire.WiringPauseResult{Target: req.Target, ID: req.ID, Machines: &machines}, nil
}

// pausableHook: a rule can be held when the manager or an extension declares it, or it is kept in the store; letting a
// pause go also reaches one whose rule has gone since.
func (d *Domain) pausableHook(ctx context.Context, st Store, id string, paused bool) error {
	bricks, err := st.ExtensionBricks(ctx, managerstore.BrickHook)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	found := false
	for _, r := range d.declaredRules(ctx, bricks) {
		if r.Config.ID != id {
			continue
		}
		found = true
		if r.From == FromFile {
			return fmt.Errorf("%w: a rule of a hook file is held by editing the file", ErrNotPausable)
		}
	}
	if found {
		return nil
	}
	if !paused && slices.ContainsFunc(bricks, func(b managerstore.ExtensionBrick) bool { return b.ID == id && b.Paused }) {
		return nil
	}
	return ErrNotFound
}

// unconfiguredSource is why a source with no definition of its own cannot be paused.
func (d *Domain) unconfiguredSource(ctx context.Context, id string) error {
	c, err := d.deps.Catalog.Kind(ctx, "main")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if id == PersonaSource || slices.ContainsFunc(c.Sources, func(s Source) bool { return s.ID == id }) {
		return fmt.Errorf("%w: only a custom MCP source is paused here", ErrNotPausable)
	}
	return ErrNotFound
}
