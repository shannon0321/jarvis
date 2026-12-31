// Package eval evaluates lifecycle hooks using ports supplied by the host.
//
// Run is what a host calls at a dispatch site: the gate rules run one after another and decide, the observe rules run
// beside them and decide nothing. A host with its own durable queue (the Inbox consumers) uses the parts: Refresh
// outside its locks, then InboxGate, MatchObserve and Execute, which read no file.
package eval

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

type Clock interface{ Now() time.Time }

type CommandRunner interface {
	RunCommand(context.Context, hookwire.HandlerConfig, hookwire.Invocation) (CommandResult, error)
}

type CommandResult struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
}

type HTTPRunner interface {
	RunHTTP(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error)
}

type ExtensionCaller interface {
	CallExtension(context.Context, hookwire.HandlerConfig, hookwire.Invocation) ([]byte, error)
}

// Provider is a built-in gate of the host's: it is no user rule, so no user's pause, breaker or plane split reaches it.
type Provider struct {
	ID       string
	Event    hookwire.Event
	Priority int
	Evaluate func(context.Context, hookwire.Invocation) (hookwire.Decision, error)
}

// Source holds the rules the store approved: they are compiled again when its revision moves.
type Source interface {
	Revision() uint64
	Rules() ([]Stored, error)
}

// Stored is one approved rule in force: Revision is its definition's, Tripped why the breaker paused it, "" while it
// runs.
type Stored struct {
	Rule     hookwire.RuleConfig
	Revision int64
	Tripped  string
}

type Dependencies struct {
	Clock      Clock
	Commands   CommandRunner
	HTTP       HTTPRunner
	Extensions ExtensionCaller
	Logf       func(string, ...any)
	ConfigDir  string
	Providers  []Provider
	Rules      func(context.Context, hookwire.Invocation) []hookwire.RuleConfig
	Emit       func(context.Context, hookwire.Invocation, []hookwire.Message)
	Store      Source
	// Tripped is told of a stored rule the breaker paused, to keep it paused; it says whether it did.
	Tripped func(id string, revision int64, why string) bool
}

type Engine struct {
	deps    Dependencies
	refresh sync.Mutex
	current atomic.Pointer[snapshot]
	places  struct {
		sync.Mutex
		kept map[string]*workspace
	}
	breaker breaker
	watch   pool
	turns   turns
}

type Result struct {
	hookwire.Decision
	RuleID string
	// Stopped names the rule that kept a turn going past hookwire.ContinueLimit times: the turn ends instead.
	Stopped string
}

const (
	defaultHandlerTimeout = 5 * time.Second
	maxHandlerTimeout     = 120 * time.Second
	// chainTimeout bounds a whole chain of gates, and leaves one handler its full timeout.
	chainTimeout = 150 * time.Second
)

func New(deps Dependencies) *Engine {
	if deps.Clock == nil {
		deps.Clock = wallClock{}
	}
	if deps.Logf == nil {
		deps.Logf = func(string, ...any) {}
	}
	deps.Providers = slices.Clone(deps.Providers)
	return &Engine{deps: deps}
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// selection is which of the gates and rules a dispatch puts an invocation to.
type selection struct{ builtins, rules, observe, report bool }

// Run refreshes the rules, puts in to the built-in gates and the gate rules that match it, in order, and hands it to
// the observe rules. For an event that only watches (hookwire.Event.ObserveOnly) only the built-in gates run in this
// call: the rules hear of it off it, so neither reading them, the host's answer for them nor a handler holds it.
func (e *Engine) Run(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (Result, error) {
	if e == nil {
		return passed(), nil
	}
	if in.Event.ObserveOnly() {
		out, err := e.dispatch(ctx, in, valid, selection{builtins: true})
		go e.Watch(in)
		return out, err
	}
	e.Refresh()
	return e.dispatch(ctx, in, valid, selection{builtins: true, rules: true, observe: true})
}

// Report is Run for an event that has happened: what its rules decide about it is not acted on.
func (e *Engine) Report(ctx context.Context, in hookwire.Invocation) {
	if e == nil {
		return
	}
	e.Refresh()
	if _, err := e.dispatch(ctx, in, nil, selection{builtins: true, rules: true, observe: true, report: true}); err != nil {
		e.deps.Logf("hooks: %s: %v", in.Event, err)
	}
}

// Rules is Run for the user rules alone, for a call whose built-in gates the caller runs apart.
func (e *Engine) Rules(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (Result, error) {
	if e == nil {
		return passed(), nil
	}
	e.Refresh()
	return e.dispatch(ctx, in, valid, selection{rules: true, observe: true})
}

// Gate puts in to the built-in gates and the gate rules as compiled: it reads no file and hands nothing to observe
// rules.
func (e *Engine) Gate(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (Result, error) {
	if e == nil {
		return passed(), nil
	}
	return e.dispatch(ctx, in, valid, selection{builtins: true, rules: true})
}

// Builtins puts in to the host's built-in gates only, for a call whose user rules another part runs.
func (e *Engine) Builtins(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (Result, error) {
	if e == nil {
		return passed(), nil
	}
	return e.dispatch(ctx, in, valid, selection{builtins: true})
}

func passed() Result { return Result{Decision: hookwire.Decision{Action: hookwire.Pass}} }

func (e *Engine) prepare(in *hookwire.Invocation) {
	in.Timestamp = e.deps.Clock.Now().UTC()
	in.SchemaVersion = hookwire.SchemaVersion
	if in.InvocationID == "" {
		in.InvocationID = "hk_" + rand.Text()
	}
}

func (e *Engine) dispatch(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool, sel selection) (out Result, err error) {
	out = passed()
	e.prepare(&in)
	e.turns.note(in)
	var list []*rule
	for _, p := range e.deps.Providers {
		if sel.builtins && p.Event == in.Event {
			list = append(list, &rule{cfg: hookwire.RuleConfig{ID: p.ID}, builtin: p.Evaluate, order: fromBuiltin, priority: p.Priority})
		}
	}
	if sel.rules {
		if err := e.Unread(); err != nil {
			return out, err
		}
		list = append(list, e.userRules(ctx, e.snapshot(), in)...)
	}
	sortRules(list)
	if e.deps.Emit != nil {
		defer func() {
			if len(out.EmitMessages) > 0 {
				e.deps.Emit(ctx, in, out.EmitMessages)
			}
		}()
	}
	out, err = e.gate(ctx, &in, list, valid, !sel.report)
	if sel.observe {
		e.observe(in, list)
	}
	return out, err
}

// userRules are the rules of in's event: the home's files, the host's, the store's and, on a node, the workspace's.
func (e *Engine) userRules(ctx context.Context, s *snapshot, in hookwire.Invocation) []*rule {
	var out []*rule
	add := func(rules []*rule) {
		for _, r := range rules {
			if r.cfg.Event == in.Event && !inboxObserver(r) {
				out = append(out, r)
			}
		}
	}
	add(s.files.rules)
	if e.deps.Rules != nil {
		add(e.compileAll(e.checked(e.deps.Rules(ctx, in)), fromManager))
	}
	add(s.store.rules)
	if in.Plane == hookwire.Node && in.Session.RepoRoot != "" {
		root := in.Session.RepoRoot
		trusted := slices.Contains(s.files.trusted, root)
		for _, r := range e.workspaceRules(root) {
			switch {
			case r.cfg.Event != in.Event:
			case !trusted && r.executes():
				e.deps.Logf("hooks: skipped executable workspace hook %q in an untrusted workspace", r.cfg.ID)
			default:
				out = append(out, r)
			}
		}
	}
	return out
}

// checked are the rules of the host's that say only what their event can (CheckEvent); the others are logged and off.
func (e *Engine) checked(rules []hookwire.RuleConfig) []hookwire.RuleConfig {
	var out []hookwire.RuleConfig
	for _, r := range rules {
		if err := CheckEvent(r); err != nil {
			e.deps.Logf("hooks: rule %q is off: %v", r.ID, err)
			continue
		}
		out = append(out, r)
	}
	return out
}

// InboxGate is what the InboxReceived rules decide of in: each rule that matches it, in order, sets what its
// transform_payload names, and one that archives ends the chain. The decision transforms by what they set together
// (hookwire.InboxFiling), with the deciding rule's title or note as its reason, and names that rule; a pass and "" when
// none decides anything. It reads only what a Refresh compiled of the hooks files and the store, and decides nothing before
// the first one: it reads no file or store, takes no lock, runs no handler and asks no extension, so a host calls it
// under its locks and Refreshes outside them.
func (e *Engine) InboxGate(in hookwire.Invocation, cooling func(string, time.Duration) bool) (hookwire.Decision, string) {
	if e == nil || e.current.Load() == nil {
		return hookwire.Decision{Action: hookwire.Pass}, ""
	}
	return inboxGate(e.current.Load(), in, cooling, nil)
}

// Preview and admission walk the same gates. Only the Inbox can record a cooldown.
func inboxGate(s *snapshot, in hookwire.Invocation, cooling func(string, time.Duration) bool, matched func(*rule)) (hookwire.Decision, string) {
	list := slices.DeleteFunc(slices.Concat(s.files.rules, s.store.rules), func(r *rule) bool {
		return r.cfg.Event != hookwire.InboxReceived || r.cfg.Handler.Type != hookwire.Declarative || r.observes() || r.tripped != ""
	})
	sortRules(list)
	payload := inboxMatchPayload(in)
	var filing hookwire.InboxFiling
	var decided, noted *rule
	var note string
	for _, r := range list {
		if r.match == nil || !r.match(in.Session, payload) {
			continue
		}
		if matched != nil {
			matched(r)
		}
		var set hookwire.InboxFiling
		if r.cfg.Handler.Action != hookwire.TransformPayload || json.Unmarshal(r.cfg.Handler.TransformPayload, &set) != nil {
			continue
		}
		if set.Note != "" {
			noted, note = r, set.Note
		}
		if set.Tier != "" {
			payload.Tier = set.Tier
			filing.Tier, decided, filing.Note = set.Tier, r, set.Note
		}
		if set.Archive || set.CooldownMS > 0 && cooling != nil && cooling(r.cfg.ID, time.Duration(set.CooldownMS)*time.Millisecond) {
			filing.Archive, decided, filing.Note = true, r, set.Note
			break
		}
	}
	by := cmp.Or(decided, noted)
	if by == nil {
		return hookwire.Decision{Action: hookwire.Pass}, ""
	}
	if decided == nil {
		filing.Note = note
	}
	title := ""
	if by.cfg.Meta != nil {
		title = by.cfg.Meta.Title
	}
	raw, _ := json.Marshal(filing)
	return hookwire.Decision{Action: hookwire.TransformPayload, TransformPayload: raw, Reason: cmp.Or(title, filing.Note)}, by.cfg.ID
}

func inboxMatchPayload(in hookwire.Invocation) matchPayload {
	p := decodePayload(in.Payload)
	p.minute = clockMinute(in.Timestamp)
	return p
}

func sortRules(list []*rule) {
	slices.SortStableFunc(list, func(a, b *rule) int {
		if a.priority != b.priority {
			if a.priority < b.priority {
				return -1
			}
			return 1
		}
		return a.order - b.order
	})
}

// gate runs the gates of list one after another; counted: a stop they keep going counts toward the turn's limit.
func (e *Engine) gate(ctx context.Context, in *hookwire.Invocation, list []*rule, valid func(json.RawMessage) bool, counted bool) (Result, error) {
	out := passed()
	chain, cancel := context.WithTimeout(ctx, chainTimeout)
	defer cancel()
	var payload *matchPayload
	for _, r := range list {
		if r.observes() {
			continue
		}
		if r.match != nil {
			if payload == nil {
				p := decodePayload(in.Payload)
				payload = &p
			}
			if !r.match(in.Session, *payload) {
				continue
			}
		}
		var d hookwire.Decision
		if r.builtin != nil {
			var err error
			if d, err = r.builtin(ctx, *in); err != nil {
				return out, err
			}
		} else {
			d = e.decide(chain, ctx, r, *in, valid)
		}
		out.EmitMessages = append(out.EmitMessages, d.EmitMessages...)
		if d.Action == hookwire.Deny {
			d.EmitMessages = out.EmitMessages
			out = Result{Decision: d, RuleID: r.cfg.ID}
			break
		}
		if len(d.TransformPayload) != 0 {
			in.Payload, out.TransformPayload, payload = d.TransformPayload, d.TransformPayload, nil
		}
		out.InjectContext = append(out.InjectContext, d.InjectContext...)
		if rank(d.Action) > rank(out.Action) {
			out.Action, out.Reason, out.RuleID = d.Action, d.Reason, r.cfg.ID
		}
	}
	// A denied stop keeps the turn going as a continue_turn does, so both are counted.
	if counted && in.Event == hookwire.TurnEnd && (out.Action == hookwire.ContinueTurn || out.Action == hookwire.Deny) &&
		!e.turns.keep(in.Session.SessionID) {
		out.Stopped, out.Action, out.Reason = out.RuleID, hookwire.Pass, ""
	}
	return out, nil
}

// decide runs a user rule's handler: its failure is weighed by its failure policy and counted by the breaker.
func (e *Engine) decide(chain, caller context.Context, r *rule, in hookwire.Invocation, valid func(json.RawMessage) bool) hookwire.Decision {
	if why := e.paused(r); why != "" {
		return PausedDecision(in.Event, r.cfg, why)
	}
	if chain.Err() != nil && r.cfg.Handler.Type != hookwire.Declarative {
		return failed(in.Event, r.cfg) // the rules before it took the chain's time: none of its own
	}
	d, err := e.invoke(chain, r.cfg.Handler, in)
	if err == nil {
		err = validateDecision(in.Event, d)
	}
	if err == nil && len(d.TransformPayload) != 0 && (valid == nil || !valid(d.TransformPayload)) {
		err = errors.New("hook returned an invalid payload transformation")
	}
	if err == nil {
		e.breaker.succeeded(r.key)
		return d
	}
	e.deps.Logf("hooks: %s failed: %v", r.cfg.ID, err)
	if caller.Err() == nil && chain.Err() == nil {
		e.count(r, err)
	}
	return failed(in.Event, r.cfg)
}

func (e *Engine) paused(r *rule) string {
	if r.tripped != "" {
		return r.tripped
	}
	return e.breaker.why(r.key)
}

func (e *Engine) count(r *rule, err error) {
	why := e.breaker.failed(r.key, r.cfg.ID, e.deps.Clock.Now(), err)
	if why == "" {
		return
	}
	e.deps.Logf("hooks: %s paused: %s", r.cfg.ID, why)
	if r.revision > 0 && e.deps.Tripped != nil && e.deps.Tripped(r.cfg.ID, r.revision, why) {
		e.breaker.keep(r.key)
	}
}

// Unread is why the store's rules are not known: it could not be read once. Gates then refuse.
func (e *Engine) Unread() error {
	if e == nil || e.deps.Store == nil {
		return nil
	}
	if s := e.snapshot(); !s.store.read && s.store.err != nil {
		return fmt.Errorf("the stored hooks could not be read: %w", s.store.err)
	}
	return nil
}

// Paused is why this process's breaker holds the rule written as cfg back, "" when it does not.
func (e *Engine) Paused(cfg hookwire.RuleConfig) string {
	if e == nil {
		return ""
	}
	return e.breaker.why(breakerKey(cfg))
}

// Tripped are the rules the breaker paused in this process.
func (e *Engine) Tripped() []Trip {
	if e == nil {
		return nil
	}
	return e.breaker.trips()
}

func failurePolicy(event hookwire.Event, policy hookwire.FailurePolicy) hookwire.FailurePolicy {
	if policy != "" {
		return policy
	}
	switch event {
	case hookwire.PreToolCall, hookwire.UserInputSubmit, hookwire.InteractionRequested, hookwire.TaskPlanned, hookwire.TaskReviewed,
		hookwire.ChannelReceived, hookwire.ChannelSend:
		return hookwire.FailClosed
	case hookwire.A2ASend, hookwire.A2AReceived: // what cannot be judged does not cross
		return hookwire.FailClosed
	}
	return hookwire.FailOpen
}

// failed is what a rule that could not decide decides.
func failed(event hookwire.Event, cfg hookwire.RuleConfig) hookwire.Decision {
	switch failurePolicy(event, cfg.Handler.FailurePolicy) {
	case hookwire.FailOpen:
		return hookwire.Decision{Action: hookwire.Pass}
	case hookwire.FailAskOwner:
		return hookwire.Decision{Action: hookwire.AskOwner, Reason: cfg.ID}
	default:
		return hookwire.Decision{Action: hookwire.Deny, Reason: cfg.ID}
	}
}

// PausedDecision is what a paused rule decides: nothing when it fails open, and what it fails to closed otherwise. A
// trip never turns a closed gate open.
func PausedDecision(event hookwire.Event, cfg hookwire.RuleConfig, why string) hookwire.Decision {
	reason := fmt.Sprintf("hook %s is paused: %s", cfg.ID, why)
	switch failurePolicy(event, cfg.Handler.FailurePolicy) {
	case hookwire.FailOpen:
		return hookwire.Decision{Action: hookwire.Pass}
	case hookwire.FailAskOwner:
		return hookwire.Decision{Action: hookwire.AskOwner, Reason: reason}
	default:
		return hookwire.Decision{Action: hookwire.Deny, Reason: reason +
			". It fails closed: what it matches is refused until the owner pauses it or it is fixed."}
	}
}

// observe hands in to each observe rule that matches it, on the observe workers.
func (e *Engine) observe(in hookwire.Invocation, list []*rule) {
	var payload *matchPayload
	for _, r := range list {
		if !r.observes() {
			continue
		}
		if r.match != nil {
			if payload == nil {
				p := decodePayload(in.Payload)
				payload = &p
			}
			if !r.match(in.Session, *payload) {
				continue
			}
		}
		if e.paused(r) != "" {
			continue
		}
		if ok, dropped := e.watch.put(func() { e.watched(r, in) }); !ok && (dropped == 1 || dropped%100 == 0) {
			e.deps.Logf("hooks: the observe queue is full: %d runs dropped, the last %s for %s", dropped, in.Event, r.cfg.ID)
		}
	}
}

// watched runs one observe rule. It always fails open and only its messages reach anyone.
func (e *Engine) watched(r *rule, in hookwire.Invocation) {
	if e.paused(r) != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), chainTimeout)
	defer cancel()
	d, err := e.invoke(ctx, r.cfg.Handler, in)
	if err == nil {
		err = validateDecision(in.Event, d)
	}
	if err != nil {
		e.deps.Logf("hooks: %s failed: %v", r.cfg.ID, err)
		e.count(r, err)
		return
	}
	e.breaker.succeeded(r.key)
	if len(d.EmitMessages) > 0 && e.deps.Emit != nil {
		e.deps.Emit(ctx, in, d.EmitMessages)
	}
}

// Watch hands in to the observe rules only, for a call no user gate may hold back.
func (e *Engine) Watch(in hookwire.Invocation) {
	if e == nil {
		return
	}
	e.Refresh()
	e.prepare(&in)
	list := e.userRules(context.Background(), e.snapshot(), in)
	sortRules(list)
	e.observe(in, list)
}

// Snapshot is the file and store rules as compiled, for a view of them.
func (e *Engine) Snapshot() []hookwire.RuleConfig {
	s := e.snapshot()
	var out []hookwire.RuleConfig
	for _, r := range slices.Concat(s.files.rules, s.store.rules) {
		out = append(out, r.cfg)
	}
	return out
}

// Match are the compiled rules and the host's that apply to in, in the order they run. It reads no file.
func (e *Engine) Match(in hookwire.Invocation) []hookwire.RuleConfig {
	return e.matched(in, func(*rule) bool { return true })
}

// MatchObserve are the observe rules among them that run now.
func (e *Engine) MatchObserve(in hookwire.Invocation) []hookwire.RuleConfig {
	if in.Event == hookwire.InboxReceived {
		var out []hookwire.RuleConfig
		payload := inboxMatchPayload(in)
		for _, r := range e.inboxObservers() {
			if r.match(in.Session, payload) {
				out = append(out, r.cfg)
			}
		}
		return out
	}
	return e.matched(in, func(r *rule) bool { return r.observes() && e.paused(r) == "" })
}

func inboxObserver(r *rule) bool { return r.cfg.Event == hookwire.InboxReceived && r.observes() }

// InboxObserveRules are the approved Inbox consumers. Only the brick store can activate them.
func (e *Engine) InboxObserveRules() []hookwire.RuleConfig {
	var out []hookwire.RuleConfig
	for _, r := range e.inboxObservers() {
		out = append(out, r.cfg)
	}
	return out
}

func (e *Engine) inboxObservers() []*rule {
	if e == nil {
		return nil
	}
	if s := e.current.Load(); s != nil {
		return s.store.inboxObservers
	}
	return nil
}

func (e *Engine) matched(in hookwire.Invocation, keep func(*rule) bool) []hookwire.RuleConfig {
	if e == nil {
		return nil
	}
	list := e.userRules(context.Background(), e.snapshot(), in)
	sortRules(list)
	payload := decodePayload(in.Payload)
	var out []hookwire.RuleConfig
	for _, r := range list {
		if keep(r) && (r.match == nil || r.match(in.Session, payload)) {
			out = append(out, r.cfg)
		}
	}
	return out
}

// Execute runs rule's handler once for in and returns its answer, or its error as it is: no failure policy and no
// breaker, for a host that retries and counts its own.
func (e *Engine) Execute(ctx context.Context, rule hookwire.RuleConfig, in hookwire.Invocation) (hookwire.Decision, error) {
	e.prepare(&in)
	d, err := e.invoke(ctx, rule.Handler, in)
	if err == nil {
		err = validateDecision(in.Event, d)
	}
	return d, err
}

// Outcome is what a rule would do with an invocation, as a dry run says it: a declarative rule's decision, or the
// handler that would run.
type Outcome struct {
	RuleID       string               `json:"rule_id"`
	Mode         hookwire.Mode        `json:"mode"`
	Action       hookwire.Action      `json:"action,omitempty"`
	Reason       string               `json:"reason,omitempty"`
	WouldExecute hookwire.HandlerType `json:"would_execute_handler,omitempty"`
	Paused       string               `json:"paused,omitempty"`
}

// Preview is what in would meet with stored in place of the store's rules: matched in order, nothing run.
func (e *Engine) Preview(in hookwire.Invocation, stored []Stored) []Outcome {
	e.Refresh()
	s := *e.snapshot()
	s.store = storeSet{read: true, rules: e.compileStored(stored)}
	if in.Event == hookwire.InboxReceived {
		var out []Outcome
		decision, _ := inboxGate(&s, in, nil, func(r *rule) {
			out = append(out, Outcome{RuleID: r.cfg.ID, Mode: hookwire.ModeGate, Action: r.cfg.Handler.Action, Reason: r.cfg.Handler.Reason})
		})
		payload := inboxMatchPayload(in)
		var filing hookwire.InboxFiling
		if decision.Action == hookwire.TransformPayload {
			_ = json.Unmarshal(decision.TransformPayload, &filing)
		}
		if filing.Archive {
			return out
		}
		payload.Tier = cmp.Or(filing.Tier, payload.Tier)
		sortRules(s.store.rules)
		for _, r := range s.store.rules {
			if inboxObserver(r) && r.match(in.Session, payload) {
				out = append(out, Outcome{RuleID: r.cfg.ID, Mode: hookwire.ModeObserve, WouldExecute: r.cfg.Handler.Type, Paused: e.paused(r)})
			}
		}
		return out
	}
	list := e.userRules(context.Background(), &s, in)
	sortRules(list)
	payload := decodePayload(in.Payload)
	var out []Outcome
	ended := false // a deny ends the gates
	for _, r := range list {
		if r.match != nil && !r.match(in.Session, payload) || ended && !r.observes() {
			continue
		}
		o := Outcome{RuleID: r.cfg.ID, Mode: hookwire.ModeGate, Paused: e.paused(r)}
		if r.observes() {
			o.Mode = hookwire.ModeObserve
		}
		if h := r.cfg.Handler; h.Type != hookwire.Declarative {
			o.WouldExecute = h.Type
		} else if !r.observes() {
			o.Action, o.Reason = h.Action, h.Reason
			switch {
			case h.Action == hookwire.Deny:
				ended = true
			case len(h.TransformPayload) == 0:
			default:
				in.Payload = h.TransformPayload
				payload = decodePayload(in.Payload)
			}
		}
		out = append(out, o)
	}
	return out
}

// turns counts how often hooks kept each session's current turn going.
type turns struct {
	mu   sync.Mutex
	kept map[string]int
}

// note starts a session's count again with a new turn: an input of its owner's, or a stop no hook asked for.
func (t *turns) note(in hookwire.Invocation) {
	switch in.Event {
	case hookwire.UserInputSubmit, hookwire.SessionStart:
	case hookwire.TurnEnd:
		var p struct {
			Active *bool `json:"stop_hook_active"`
		}
		if json.Unmarshal(in.Payload, &p) != nil || p.Active == nil || *p.Active {
			return
		}
	default:
		return
	}
	t.mu.Lock()
	delete(t.kept, in.Session.SessionID)
	t.mu.Unlock()
}

// keep counts one more continuation of the session's turn, false past the limit.
func (t *turns) keep(session string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.kept == nil || len(t.kept) >= 4096 {
		t.kept = map[string]int{}
	}
	t.kept[session]++
	return t.kept[session] <= hookwire.ContinueLimit
}

// rank says which of the gates' answers stands. A question for the owner is above one for a supervisor: a rule that asks an
// Agent must not take the owner's question away.
func rank(action hookwire.Action) int {
	switch action {
	case hookwire.AskOwner:
		return 6
	case hookwire.AskSupervisor:
		return 5
	case hookwire.ContinueTurn, hookwire.Suppress:
		return 4
	case hookwire.TransformPayload:
		return 3
	case hookwire.InjectContext:
		return 2
	case hookwire.EmitMessages:
		return 1
	default:
		return 0
	}
}

func (e *Engine) invoke(ctx context.Context, h hookwire.HandlerConfig, in hookwire.Invocation) (hookwire.Decision, error) {
	if h.Type == hookwire.Declarative {
		return h.Decision, nil
	}
	timeout := defaultHandlerTimeout
	if h.TimeoutMS > 0 {
		timeout = min(time.Duration(h.TimeoutMS)*time.Millisecond, maxHandlerTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch h.Type {
	case hookwire.Command:
		if e.deps.Commands == nil {
			break
		}
		result, err := e.deps.Commands.RunCommand(ctx, h, in)
		if err != nil {
			return hookwire.Decision{}, err
		}
		if ctx.Err() != nil {
			return hookwire.Decision{}, ctx.Err()
		}
		switch result.ExitCode {
		case 0:
			return decode(result.Stdout)
		case 2:
			d, _ := decode(result.Stdout)
			d.Action, d.TransformPayload = hookwire.Deny, nil
			if d.Reason == "" {
				line, _, _ := strings.Cut(strings.TrimSpace(string(result.Stderr)), "\n")
				d.Reason = clip(line, 256)
			}
			return d, nil
		default:
			return hookwire.Decision{}, fmt.Errorf("command exited %d", result.ExitCode)
		}
	case hookwire.HTTP:
		if e.deps.HTTP != nil {
			raw, err := e.deps.HTTP.RunHTTP(ctx, h, in)
			return response(ctx, raw, err)
		}
	case hookwire.Extension:
		if e.deps.Extensions != nil {
			raw, err := e.deps.Extensions.CallExtension(ctx, h, in)
			return response(ctx, raw, err)
		}
	}
	return hookwire.Decision{}, fmt.Errorf("handler %q is unavailable", h.Type)
}

// clip keeps at most n runes of s, valid UTF-8.
func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func response(ctx context.Context, raw []byte, err error) (hookwire.Decision, error) {
	if err != nil {
		return hookwire.Decision{}, err
	}
	if ctx.Err() != nil {
		return hookwire.Decision{}, ctx.Err()
	}
	return decode(raw)
}

func decode(raw []byte) (hookwire.Decision, error) {
	raw = bytes.TrimSpace(raw)
	d := hookwire.Decision{Action: hookwire.Pass}
	if len(raw) == 0 {
		return d, nil
	}
	if raw[0] != '{' {
		return d, errors.New("hook response must be a JSON object")
	}
	err := json.Unmarshal(raw, &d)
	if bytes.Equal(bytes.TrimSpace(d.TransformPayload), []byte("null")) {
		d.TransformPayload = nil
	}
	return d, err
}

func validateDecision(event hookwire.Event, d hookwire.Decision) error {
	// A channel message passes, is refused or is rewritten: it has no card to wait on and no turn to add to.
	if event.Channel() && !slices.Contains([]hookwire.Action{hookwire.Pass, hookwire.Deny, hookwire.TransformPayload}, d.Action) {
		return fmt.Errorf("invalid hook action for %s", event)
	}
	if event.A2A() && !a2aAction(event, d.Action) {
		return fmt.Errorf("invalid hook action for %s", event)
	}
	switch d.Action {
	case hookwire.Pass, hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor, hookwire.InjectContext, hookwire.EmitMessages:
		return nil
	case hookwire.TransformPayload:
		if len(d.TransformPayload) != 0 {
			return nil
		}
	case hookwire.Suppress:
		if event == hookwire.TaskSignalRaised {
			return nil
		}
	case hookwire.ContinueTurn:
		if event == hookwire.TurnEnd {
			return nil
		}
	}
	return fmt.Errorf("invalid hook action for %s", event)
}

// a2aAction: an exchange between Agents passes, is refused or rewritten, and only a send may wait for a yes.
func a2aAction(event hookwire.Event, action hookwire.Action) bool {
	switch action {
	case hookwire.Pass, hookwire.Deny, hookwire.TransformPayload:
		return true
	case hookwire.AskOwner, hookwire.AskSupervisor:
		return event == hookwire.A2ASend
	}
	return false
}
