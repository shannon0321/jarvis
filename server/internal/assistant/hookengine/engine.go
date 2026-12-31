// Package hookengine dispatches lifecycle hooks at assistant orchestration boundaries.
package hookengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

type Dependencies struct {
	Home       string
	Clock      eval.Clock
	Commands   eval.CommandRunner
	HTTP       eval.HTTPRunner
	Extensions eval.ExtensionCaller
	Logf       func(string, ...any)
	Rules      func(context.Context, hookwire.Invocation) []hookwire.RuleConfig
	Emit       func(context.Context, hookwire.Invocation, []hookwire.Message)
	// Store holds the rules the owner approved; Tripped is told of one the breaker paused, and says whether it kept it.
	Store   eval.Source
	Tripped func(id string, revision int64, why string) bool
	// Observe is told what the rules decided about each invocation they judged here (nil: nobody).
	Observe func(hookwire.Invocation, eval.Result, error)
}

type Engine struct {
	evaluator *eval.Engine
	observe   func(hookwire.Invocation, eval.Result, error)
}

type ExtensionSource interface {
	eval.ExtensionCaller
	HookRules(context.Context, hookwire.Invocation) []hookwire.RuleConfig
}

// Relay is what a manager answers a node's hook calls with.
type Relay struct {
	Extensions ExtensionSource
	// Store holds the approved rules, sent beside the extensions' to the node that runs their events.
	Store eval.Source
	// Modern: the node knows a rule's mode (nodeproto.HooksV2). Another is sent only what it runs as a gate.
	Modern bool
	// Owned says which tool names are Persona's own, whose calls the manager runs: a node is sent no rule for them.
	Owned func() func(string) bool
}

func FromNode(ctx context.Context, r Relay, machine, method string, raw json.RawMessage) (any, bool, error) {
	if len(raw) > 256<<10 {
		return nil, true, errors.New("node hook request is too large")
	}
	ext := r.Extensions
	if method == hookwire.MethodRules {
		var p hookwire.RulesRequest
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, true, err
		}
		if p.Event.Plane() != hookwire.Node {
			return nil, true, nil
		}
		rules, err := r.rules(ctx, hookwire.Invocation{Plane: hookwire.Node, Event: p.Event,
			Session: hookwire.SessionContext{MachineID: machine, SessionID: p.SessionID}})
		return rules, true, err
	}
	var p hookwire.CallRequest
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, true, err
	}
	if ext == nil || p.SessionID == "" || p.Invocation.Event.Plane() != hookwire.Node {
		return nil, true, errors.New("invalid node extension hook request")
	}
	p.Invocation.Plane = hookwire.Node
	p.Invocation.Session.MachineID, p.Invocation.Session.SessionID, p.Invocation.Session.TodoID = machine, p.SessionID, ""
	out, err := ext.CallExtension(ctx, hookwire.HandlerConfig{ExtensionID: p.ExtensionID, ContributionID: p.ContributionID}, p.Invocation)
	return json.RawMessage(out), true, err
}

// rules are what a node is sent of the manager's rules for one of its events. An error keeps the node's last answer.
func (r Relay) rules(ctx context.Context, in hookwire.Invocation) ([]hookwire.RuleConfig, error) {
	var out []hookwire.RuleConfig
	if r.Extensions != nil {
		out = r.Extensions.HookRules(ctx, in)
	}
	if r.Store != nil {
		stored, err := r.Store.Rules()
		if err != nil {
			return nil, err
		}
		for _, s := range stored {
			if rule, ok := r.forNode(s, in.Event); ok {
				out = append(out, rule)
			}
		}
	}
	// An older computer drops a match key it does not know: a rule with one its event cannot mean stays here.
	out = slices.DeleteFunc(slices.Clone(out), func(rule hookwire.RuleConfig) bool { return eval.CheckEvent(rule) != nil })
	if in.Event == hookwire.PreToolCall || in.Event == hookwire.PostToolCall {
		out = r.withoutOwned(out)
	}
	if in.Event.ObserveOnly() {
		// A computer older than modes would run these as gates; one older than the event's watching takes the mode.
		if !r.Modern {
			return nil, nil
		}
		for i := range out {
			out[i].Mode = hookwire.ModeObserve
		}
	}
	return out, nil
}

// forNode is a stored rule as a node runs it. One the store keeps paused reaches the node as the refusal or question it
// fails to, which any node runs, and as nothing when it fails open.
func (r Relay) forNode(s eval.Stored, event hookwire.Event) (hookwire.RuleConfig, bool) {
	rule := s.Rule
	if rule.Event != event || rule.Off() || rule.Observes() && (!r.Modern || s.Tripped != "") {
		return rule, false
	}
	if s.Tripped != "" {
		d := eval.PausedDecision(event, rule, s.Tripped)
		if d.Action == hookwire.Pass {
			return rule, false
		}
		rule.Handler = hookwire.HandlerConfig{Type: hookwire.Declarative, Decision: d}
	}
	if !r.Modern {
		rule.Mode, rule.Enabled = "", nil
	}
	rule.Meta = nil
	return rule, true
}

// withoutOwned drops the names of Persona's tools from rules, in every branch, and a rule that can then match nothing.
func (r Relay) withoutOwned(rules []hookwire.RuleConfig) []hookwire.RuleConfig {
	if r.Owned == nil {
		return rules
	}
	var owned func(string) bool
	name := func(tool string) bool {
		if owned == nil {
			owned = r.Owned()
		}
		return owned(tool)
	}
	out := rules[:0:0]
	for _, rule := range rules {
		match, ok := nativeMatch(rule.Match, name)
		if !ok {
			continue
		}
		rule.Match = match
		out = append(out, rule)
	}
	return out
}

// nativeMatch is m without the tool names owned, false when nothing can match it then: its names, or each branch of its
// any, were all owned. An emptied list is never left in place, where it would match every tool.
func nativeMatch(m hookwire.Matcher, owned func(string) bool) (hookwire.Matcher, bool) {
	if len(m.ToolNames) > 0 {
		names := slices.DeleteFunc(slices.Clone(m.ToolNames), owned)
		if len(names) == 0 {
			return m, false
		}
		m.ToolNames = names
	}
	if len(m.Any) > 0 {
		var branches []hookwire.Matcher
		for _, branch := range m.Any {
			if branch, ok := nativeMatch(branch, owned); ok {
				branches = append(branches, branch)
			}
		}
		if len(branches) == 0 {
			return m, false
		}
		m.Any = branches
	}
	return m, true
}

func New(d Dependencies) *Engine {
	dir := ""
	if d.Home != "" {
		dir = filepath.Join(d.Home, "hooks")
	}
	e := &Engine{evaluator: eval.New(eval.Dependencies{ConfigDir: dir, Clock: d.Clock, Commands: d.Commands,
		HTTP: d.HTTP, Extensions: d.Extensions, Logf: d.Logf, Rules: d.Rules, Emit: d.Emit, Store: d.Store,
		Tripped: d.Tripped}), observe: d.Observe}
	e.evaluator.Refresh() // the Inbox's gate reads what is compiled, under the Inbox's lock
	return e
}

// decide runs the rules on in and tells the observer what they decided.
func (e *Engine) decide(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	result, err := e.evaluator.Run(ctx, in, valid)
	if e.observe != nil {
		e.observe(in, result, err)
	}
	return result, err
}

// Paused is why the breaker holds the rule written as cfg back in this manager, "" when it does not.
func (e *Engine) Paused(cfg hookwire.RuleConfig) string {
	if e == nil {
		return ""
	}
	return e.evaluator.Paused(cfg)
}

// Preview is what in would meet with stored in place of the store's rules: matched only, nothing run.
func (e *Engine) Preview(in hookwire.Invocation, stored []eval.Stored) []eval.Outcome {
	if e == nil {
		return nil
	}
	in.Plane = hookwire.Manager
	return e.evaluator.Preview(in, stored)
}

// InboxGate is eval's InboxGate: what the InboxReceived rules decide of an item, from the compiled rules alone.
func (e *Engine) InboxGate(in hookwire.Invocation, cooling func(string, time.Duration) bool) (hookwire.Decision, string) {
	if e == nil {
		return hookwire.Decision{Action: hookwire.Pass}, ""
	}
	in.Plane = hookwire.Manager
	return e.evaluator.InboxGate(in, cooling)
}

func (e *Engine) MatchObserve(in hookwire.Invocation) []hookwire.RuleConfig {
	if e == nil {
		return nil
	}
	return e.evaluator.MatchObserve(in)
}

// HasInboxRules limits startup timezone and pause reads to managers with Inbox hooks.
func (e *Engine) HasInboxRules() bool {
	return e != nil && slices.ContainsFunc(e.evaluator.Snapshot(), func(r hookwire.RuleConfig) bool { return r.Event == hookwire.InboxReceived })
}

func (e *Engine) InboxObserveRules() []hookwire.RuleConfig {
	if e == nil {
		return nil
	}
	return e.evaluator.InboxObserveRules()
}

func (e *Engine) Execute(ctx context.Context, rule hookwire.RuleConfig, in hookwire.Invocation) (hookwire.Decision, error) {
	return e.evaluator.Execute(ctx, rule, in)
}

// Refresh compiles the rules again if a hooks file or the stored ones moved. It may read both.
func (e *Engine) Refresh() {
	if e != nil {
		e.evaluator.Refresh()
	}
}

// Watch tells the observe rules of an event that only watches (hookwire.Event.ObserveOnly). Their handlers run on the
// observe workers; a caller that may not wait for the rules to be read calls it off its own path.
func (e *Engine) Watch(event hookwire.Event, session hookwire.SessionContext, payload any) {
	if e == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	e.evaluator.Watch(hookwire.Invocation{Plane: hookwire.Manager, Event: event, Session: session, Payload: raw})
}

// Run applies a payload transformation through the caller's typed validation and returns the hook decision. With an
// error the evaluation stopped part way, so the decision is not the hooks' answer.
func (e *Engine) Run(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	if e == nil {
		return eval.Result{Decision: hookwire.Decision{Action: hookwire.Pass}}, nil
	}
	in.Plane = hookwire.Manager
	return e.decide(ctx, in, valid)
}

// Result is the orchestration outcome after the hook's payload has been validated.
type Result struct{ eval.Result }

func (r Result) HookReason() string {
	if r.Reason != "" {
		return r.Reason
	}
	return r.RuleID
}

// Err refuses what the rules deny, or ask about where nobody can be asked; nil otherwise.
func (r Result) Err() error {
	switch r.Action {
	case hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor:
		return Refusal(r.RuleID, "refused this call", r.HookReason())
	default:
		return nil
	}
}

func (e *Engine) Check(ctx context.Context, event hookwire.Event, session hookwire.SessionContext, payload any) Result {
	return e.dispatch(ctx, event, session, payload, nil)
}

func (e *Engine) dispatch(ctx context.Context, event hookwire.Event, session hookwire.SessionContext, payload any, valid func(json.RawMessage) bool) Result {
	if e == nil {
		return Result{}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return failed(err)
	}
	result, err := e.Run(ctx, hookwire.Invocation{Event: event, Session: session, Payload: raw}, valid)
	if err != nil {
		return failed(err)
	}
	return Result{result}
}

// Refusal is what an Agent reads when a rule refused or held its call: that a rule of the owner's did it (did) and
// why, so it does not send the same again. why is in quotes: it is the rule's reason or the owner's answer, not Persona's
// wording. With no rule, the hooks themselves failed and why says it all.
func Refusal(rule, did, why string) error {
	if rule == "" {
		return errors.New(why)
	}
	if why = strings.TrimRight(why, ". "); why != "" && why != rule {
		did += ": " + strconv.Quote(why)
	}
	return fmt.Errorf("hook %s (the owner's rule) %s. Do not retry it unchanged.", rule, did)
}

// failed refuses what could not be put to the hooks.
func failed(err error) Result {
	return Result{eval.Result{Decision: hookwire.Decision{Action: hookwire.Deny, Reason: err.Error()}}}
}
