package wiring

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

// The phases hooks are filtered by, and the events each holds.
const phaseAll = "all"

var phaseEvents = map[string][]string{
	"tools":   {"PreToolCall", "PostToolCall", "InteractionRequested"},
	"session": {"SessionStart", "UserInputSubmit", "TurnStart", "TurnEnd", "SessionIdle", "PreCompact", "NodeUpgrade"},
	"task":    {"TaskPlanned", "TaskSignalRaised", "TaskReviewed", "OwnerEscalated"},
	"inbox":   {"InboxReceived", "ChannelReceived", "ChannelSend"},
	"a2a":     {"A2ASend", "A2AReceived"},
}

// storeRules are the definitions kept in the store (extension_bricks, kind hook): the approved ones are in force; one
// waiting on a card or changed since it was approved is listed, and runs nowhere.
func storeRules(bricks []managerstore.ExtensionBrick) []Rule {
	var out []Rule
	for _, b := range bricks {
		body := cmp.Or(b.Body, b.PendingBody)
		if body == "" || b.ID == wiringstore.AllHooks {
			continue // a pause of a rule declared elsewhere, or the brake
		}
		var cfg hookwire.RuleConfig
		if json.Unmarshal([]byte(body), &cfg) != nil {
			cfg = hookwire.RuleConfig{}
		}
		cfg.ID = b.ID
		out = append(out, Rule{Config: cfg, From: FromStore, Origin: FromStore, Disabled: cfg.Off() || !b.Approved()})
	}
	return out
}

// mode: a gate runs before something happens and can change or stop it; an observer only watches.
func mode(c hookwire.RuleConfig) string {
	if c.Observes() {
		return "observe"
	}
	if c.Handler.Type == hookwire.Declarative {
		switch c.Handler.Action {
		case hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor, hookwire.TransformPayload, hookwire.Suppress, hookwire.ContinueTurn:
			return "gate"
		}
		return "observe"
	}
	switch c.Event {
	case hookwire.PreToolCall, hookwire.UserInputSubmit, hookwire.InteractionRequested, hookwire.TaskPlanned,
		hookwire.TaskReviewed, hookwire.TaskSignalRaised, hookwire.TurnEnd,
		hookwire.ChannelReceived, hookwire.ChannelSend:
		return "gate"
	}
	return "observe"
}

// held says whether the brake holds r back: every rule it runs itself and every extension's, not a computer's own file.
func held(r Rule) bool {
	return r.From != FromFile || r.Config.Event.Plane() == hookwire.Manager
}

// hookRows are the rules as rows, with what the ring recorded of each.
func (d *Domain) hookRows(s snapshot) []assistantwire.WiringRow {
	trace, _, _, wrapped := d.deps.Trace.snapshot()
	window := "since_start"
	if wrapped {
		window = "retained"
	}
	seen := map[string]int{}
	all := s.allHooksPaused()
	rows := make([]assistantwire.WiringRow, 0, len(s.rules))
	for _, r := range s.rules {
		id := r.Config.ID
		row := assistantwire.WiringRow{ID: rowID(hookRow, id), Kind: "hook", Title: cmp.Or(r.Title, id), Summary: r.Summary,
			Enabled: !r.Disabled, State: "active", Origin: r.Origin, Author: r.Author, RuleID: id,
			Partition: assistantwire.WiringRegular, Coverage: coverageUnobserved, Pausable: r.From != FromFile && d.deps.Store() != nil}
		if n := seen[row.ID]; n > 0 { // two files declaring one id: one row each, one pause
			row.ID = rowID(hookRow, fmt.Sprintf("%s\x00%d", id, n))
		}
		seen[rowID(hookRow, id)]++
		facts := &assistantwire.WiringHookFacts{Event: string(r.Config.Event), Plane: string(r.Config.Event.Plane()),
			Mode: mode(r.Config), Handler: string(r.Config.Handler.Type), CounterWindow: window}
		if r.Config.Handler.Type == hookwire.Declarative {
			facts.Action = string(r.Config.Handler.Action)
		}
		count(facts, &row, trace, id)
		row.WiringHookFacts = facts
		if r.Disabled {
			row.State, row.Partition = "disabled", assistantwire.WiringInactive
		}
		if b, ok := s.hookBrick(id); ok {
			if r.From == FromStore {
				d.applyBrick(&row, b)
			} else if b.Paused {
				row.Paused, row.State = true, "paused"
				if b.PausedBy == pausedByBreaker {
					row.State, row.ExceptionReason, row.Partition = "tripped", assistantwire.WiringAlertTripped, assistantwire.WiringException
				}
			}
		}
		if r.Tripped != "" && row.State == "active" { // the manager's breaker, kept nowhere else
			row.State, row.ExceptionReason, row.Partition = "tripped", assistantwire.WiringAlertTripped, assistantwire.WiringException
		}
		if row.State == "tripped" { // under the brake it holds nothing back
			facts.Closed = !(all && held(r)) && eval.PausedDecision(r.Config.Event, r.Config, "").Action != hookwire.Pass
		}
		if all && !row.Paused && row.State == "active" && held(r) {
			row.State = "held"
		}
		if _, compiled := matches(r.Config, hookwire.Invocation{Event: r.Config.Event}); !compiled {
			row.State, row.ExceptionReason, row.Partition = "invalid", "invalid_matcher", assistantwire.WiringException
		}
		rows = append(rows, row)
	}
	return rows
}

// count adds what the ring recorded of rule id to its row; nothing recorded stays absent, never zero.
func count(f *assistantwire.WiringHookFacts, row *assistantwire.WiringRow, trace []assistantwire.WiringTraceRow, id string) {
	hits, runs, blocked := 0, 0, 0
	for _, t := range trace {
		if t.Domain != assistantwire.WiringDomainHook || t.RuleID != id {
			continue
		}
		if f.LastHitAt == nil {
			at := t.At
			f.LastHitAt = &at
		}
		hits++
		if t.Stage == stageRun {
			runs++
		}
		if t.Outcome == assistantwire.WiringOutcomeDenied {
			blocked++
		}
	}
	if hits > 0 {
		f.HitsSinceStart, f.RunsSinceStart, f.BlockedSinceStart = &hits, &runs, &blocked
		row.Coverage = coveragePartial
	}
}

// The stages of a hook's trace row.
const (
	stageDecision = "decision" // the manager evaluated it
	stageRun      = "run"      // the manager ran an extension's handler for a computer
)

// hooksSection pages the rules of the phase chosen, the ones that want a look first.
func (d *Domain) hooksSection(out *assistantwire.Wiring, s snapshot, q Query) {
	rows := d.hookRows(s)
	needle := strings.ToLower(strings.TrimSpace(q.Search))
	counts := map[string]int{phaseAll: 0}
	var shown []assistantwire.WiringRow
	for _, row := range rows {
		if needle != "" && !strings.Contains(strings.ToLower(row.Title+"\n"+row.Summary+"\n"+row.RuleID), needle) {
			continue
		}
		if row.Partition != assistantwire.WiringInactive { // the folded ones are counted by their fold
			counts[phaseAll]++
			for phase, events := range phaseEvents {
				if slices.Contains(events, row.Event) {
					counts[phase]++
				}
			}
		}
		if q.Phase == phaseAll || slices.Contains(phaseEvents[q.Phase], row.Event) {
			shown = append(shown, row)
		}
	}
	out.Hooks = &assistantwire.WiringHookSection{Phase: q.Phase, PhaseCounts: counts}
	page, list := paginate(assistantwire.WiringListHooks, shown, q.paging(q.Phase, needle))
	if q.List == assistantwire.WiringListHooks {
		split(&list, page)
	}
	out.List = list
}

// declarationMax bounds the redacted declaration an opened rule shows.
const declarationMax = 4096

// hookDetail is rule r's declaration, redacted and bounded, and what the ring saw of it.
func (d *Domain) hookDetail(r Rule) *assistantwire.WiringHookDetail {
	h := r.Config.Handler
	handler := map[string]any{"type": h.Type}
	set := func(key string, v any, ok bool) {
		if ok {
			handler[key] = v
		}
	}
	if h.Target != nil {
		target := *h.Target
		target.Prompt, target.Cwd, target.ReuseKey = "", "", ""
		handler["target"] = target
	}
	set("settle", h.Settle, h.Settle != "")
	if r.Config.Event == hookwire.InboxReceived && len(h.TransformPayload) > 0 {
		var filing hookwire.InboxFiling
		if json.Unmarshal(h.TransformPayload, &filing) == nil {
			filing.Note = ""
			handler["transform_payload"] = filing
		}
	}
	set("action", h.Action, h.Action != "")
	set("reason", clip(h.Reason, 256), h.Reason != "")
	if len(h.Command) > 0 { // the program, never its arguments
		argv := []string{h.Command[0][strings.LastIndexAny(h.Command[0], `/\`)+1:]}
		if len(h.Command) > 1 {
			argv = append(argv, fmt.Sprintf("… (%d more)", len(h.Command)-1))
		}
		handler["command"] = argv
	}
	if u, err := url.Parse(h.URL); h.URL != "" && err == nil && u.Host != "" { // the host, never a path or query
		handler["url"] = u.Scheme + "://" + u.Host
	}
	set("secret_ref", h.SecretRef, h.SecretRef != "")
	set("extension_id", h.ExtensionID, h.ExtensionID != "")
	set("contribution_id", h.ContributionID, h.ContributionID != "")
	set("timeout_ms", h.TimeoutMS, h.TimeoutMS != 0)
	set("failure_policy", h.FailurePolicy, h.FailurePolicy != "")
	decl := map[string]any{"id": r.Config.ID, "event": r.Config.Event, "match": r.Config.Match, "handler": handler}
	if r.Config.Coalesce != nil {
		decl["coalesce"] = r.Config.Coalesce
	}
	if r.Config.Limits != nil {
		decl["limits"] = r.Config.Limits
	}
	if r.Config.Priority != 0 {
		decl["priority"] = r.Config.Priority
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(decl)
	raw := strings.TrimRight(buf.String(), "\n")
	out := &assistantwire.WiringHookDetail{Event: string(r.Config.Event), Plane: string(r.Config.Event.Plane()), Mode: mode(r.Config),
		OriginFile: r.Origin, RawDeclaration: clip(raw, declarationMax), DeclarationTruncated: len(raw) > declarationMax,
		Recent: []assistantwire.WiringTraceRow{}}
	if page, err := d.deps.Trace.page(TraceQuery{Limit: 5, RuleID: r.Config.ID, Domains: []string{assistantwire.WiringDomainHook}}); err == nil {
		out.Recent = page.Items
	}
	return out
}

// trippedWhy is why the breaker holds r, "" when it does not; the owner's own pause stands over it.
func trippedWhy(r Rule, b managerstore.ExtensionBrick, found bool) string {
	switch {
	case found && b.Paused && b.PausedBy != pausedByBreaker:
		return ""
	case found && b.Paused:
		return cmp.Or(b.PausedReason, r.Tripped, "breaker")
	}
	return r.Tripped
}

// matches says whether c's matcher accepts in, and whether it compiles at all. Only the matcher is tried: c's handler is
// swapped for a declarative one, and nothing is run.
func matches(c hookwire.RuleConfig, in hookwire.Invocation) (matched, compiled bool) {
	probe := c
	probe.Enabled, probe.Handler = nil, hookwire.HandlerConfig{Type: hookwire.Declarative, Decision: hookwire.Decision{Action: hookwire.Pass}}
	compiled = true
	engine := eval.New(eval.Dependencies{
		Rules: func(context.Context, hookwire.Invocation) []hookwire.RuleConfig { return []hookwire.RuleConfig{probe} },
		Logf: func(format string, _ ...any) {
			if strings.Contains(format, "invalid matcher") {
				compiled = false
			}
		},
	})
	return len(engine.Match(in)) == 1, compiled
}

// The bounds of a dry run's made-up invocation.
const dryCommandMax, dryFieldMax = 4096, 512

// DryRun matches a made-up invocation against the rules in force, in the order they would run, and runs none of them.
func (d *Domain) DryRun(ctx context.Context, req assistantwire.WiringDryRunRequest) (assistantwire.WiringDryRun, error) {
	event := hookwire.Event(req.Event)
	plane := event.Plane()
	if plane == "" {
		return assistantwire.WiringDryRun{}, fmt.Errorf("%w: unknown event", ErrInvalid)
	}
	if len(req.Command) > dryCommandMax {
		return assistantwire.WiringDryRun{}, fmt.Errorf("%w: command is too long", ErrInvalid)
	}
	for _, f := range []string{req.RuleID, req.ToolName, req.ToolKind, req.Path, req.Cwd, req.Role, req.Harness, req.SignalKind} {
		if len(f) > dryFieldMax {
			return assistantwire.WiringDryRun{}, fmt.Errorf("%w: a field is too long", ErrInvalid)
		}
	}
	s := snapshot{}
	if st := d.deps.Store(); st != nil {
		var err error
		if s.hooks, err = st.ExtensionBricks(ctx, managerstore.BrickHook); err != nil {
			return assistantwire.WiringDryRun{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}
	rules := d.declaredRules(ctx, s.hooks)
	only := req.RuleID
	if only != "" && !slices.ContainsFunc(rules, func(r Rule) bool { return r.Config.ID == only }) {
		return assistantwire.WiringDryRun{}, ErrNotFound
	}
	payload, _ := json.Marshal(map[string]any{"tool_name": req.ToolName, "raw_tool_name": req.ToolName, "tool_kind": req.ToolKind,
		"command": req.Command, "path": req.Path, "signal_kind": req.SignalKind,
		"tool_input": map[string]any{"command": req.Command, "path": req.Path, "file_path": req.Path}})
	in := hookwire.Invocation{Plane: plane, Event: event, Payload: payload,
		Session: hookwire.SessionContext{Role: req.Role, Harness: req.Harness, Cwd: req.Cwd}}
	// The order they run in: priority, then extensions before the manager's own files before workspaces.
	rank := func(r Rule) int {
		if r.From == FromFile {
			return 2
		}
		return 1
	}
	candidates := slices.DeleteFunc(rules, func(r Rule) bool {
		return r.Config.Event != event || r.Disabled || only != "" && r.Config.ID != only
	})
	slices.SortStableFunc(candidates, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(a.Config.Priority, b.Config.Priority), cmp.Compare(rank(a), rank(b)))
	})
	out := assistantwire.WiringDryRun{Event: req.Event, Plane: string(plane), Matches: []assistantwire.WiringDryMatch{},
		Invalid: []string{}, Evaluated: len(candidates), AllPaused: s.allHooksPaused(),
		Unobserved: []string{"computer_files", "workspace_files"}}
	for _, r := range candidates {
		ok, compiled := matches(r.Config, in)
		if !compiled {
			out.Invalid = append(out.Invalid, r.Config.ID)
		}
		if !ok {
			continue
		}
		m := assistantwire.WiringDryMatch{ID: rowID(hookRow, r.Config.ID), RuleID: r.Config.ID, Title: cmp.Or(r.Title, r.Config.ID),
			Order: len(out.Matches) + 1, Handler: string(r.Config.Handler.Type)}
		if r.Config.Handler.Type == hookwire.Declarative {
			m.Action = string(r.Config.Handler.Action)
		} else {
			m.WouldExecute, m.FailurePolicy = string(r.Config.Handler.Type), string(failurePolicy(r.Config))
		}
		b, found := s.hookBrick(r.Config.ID)
		m.Paused = found && b.Paused || out.AllPaused && held(r)
		if why := trippedWhy(r, b, found); why != "" && !out.AllPaused { // a tripped gate answers as it fails
			if d := eval.PausedDecision(event, r.Config, why); d.Action != hookwire.Pass {
				m.Paused, m.Action, m.WouldExecute, m.FailurePolicy = false, string(d.Action), "", ""
			}
		}
		out.Matches = append(out.Matches, m)
	}
	return out, nil
}

// failurePolicy is what a handler that fails answers, as the hooks decide it.
func failurePolicy(c hookwire.RuleConfig) hookwire.FailurePolicy {
	if c.Handler.FailurePolicy != "" {
		return c.Handler.FailurePolicy
	}
	switch c.Event {
	case hookwire.PreToolCall, hookwire.UserInputSubmit, hookwire.InteractionRequested, hookwire.TaskPlanned, hookwire.TaskReviewed:
		return hookwire.FailClosed
	}
	return hookwire.FailOpen
}
