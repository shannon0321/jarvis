// Package eval evaluates lifecycle hooks using ports supplied by the host.
package eval

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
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

type Provider struct {
	ID       string
	Event    hookwire.Event
	Priority int
	Evaluate func(context.Context, hookwire.Invocation) (hookwire.Decision, error)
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
}

type Engine struct {
	deps Dependencies
}

type Result struct {
	hookwire.Decision
	RuleID string
}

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

type entry struct {
	Provider
	source int
	match  func(hookwire.Invocation) bool
}

func (e *Engine) Run(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (Result, error) {
	out := Result{Decision: hookwire.Decision{Action: hookwire.Pass}}
	if e == nil {
		return out, nil
	}
	in.Timestamp = e.deps.Clock.Now().UTC()
	in.SchemaVersion = hookwire.SchemaVersion
	if in.InvocationID == "" {
		in.InvocationID = "hk_" + rand.Text()
	}
	if e.deps.Emit != nil {
		defer func() {
			if len(out.EmitMessages) > 0 {
				e.deps.Emit(ctx, in, out.EmitMessages)
			}
		}()
	}
	entries := e.entries(ctx, in, valid)
	for _, entry := range entries {
		if entry.match != nil && !entry.match(in) {
			continue
		}
		d, err := entry.Evaluate(ctx, in)
		if err != nil {
			return out, err
		}
		out.EmitMessages = append(out.EmitMessages, d.EmitMessages...)
		if d.Action == hookwire.Deny {
			d.EmitMessages = out.EmitMessages
			out = Result{Decision: d, RuleID: entry.ID}
			break
		}
		if len(d.TransformPayload) != 0 {
			in.Payload, out.TransformPayload = d.TransformPayload, d.TransformPayload
		}
		out.InjectContext = append(out.InjectContext, d.InjectContext...)
		if rank(d.Action) > rank(out.Action) {
			out.Action, out.Reason, out.RuleID = d.Action, d.Reason, entry.ID
		}
	}
	return out, nil
}

func rank(action hookwire.Action) int {
	switch action {
	case hookwire.AskOwner, hookwire.AskSupervisor:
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

func (e *Engine) entries(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) []entry {
	var entries []entry
	for _, provider := range e.deps.Providers {
		if provider.Event == in.Event {
			entries = append(entries, entry{Provider: provider})
		}
	}
	global, trusted := e.globalRules()
	add := func(rules []hookwire.RuleConfig, source int, trusted bool) {
		for _, rule := range rules {
			if rule.Event != in.Event {
				continue
			}
			if rule.Handler.Type == hookwire.HTTP && rule.Handler.SecretRef != "" && !signs(e.deps.HTTP) {
				e.deps.Logf("hooks: rejected %q: nothing here resolves its secret_ref", rule.ID)
				continue
			}
			if !trusted && (rule.Handler.Type != hookwire.Declarative || len(rule.Handler.TransformPayload) != 0) {
				e.deps.Logf("hooks: skipped executable workspace hook %q in an untrusted workspace", rule.ID)
				continue
			}
			match, err := compileMatcher(rule.Match)
			if err != nil {
				e.deps.Logf("hooks: invalid matcher for %q: %v", rule.ID, err)
				continue
			}
			// Reserve the final priority for built-in execution gates that must see the final input.
			priority := min(rule.Priority, math.MaxInt-1)
			order := source
			if rule.Handler.Type == hookwire.Extension {
				order = 1
			}
			entries = append(entries, entry{Provider: Provider{ID: rule.ID, Event: rule.Event, Priority: priority,
				Evaluate: func(ctx context.Context, in hookwire.Invocation) (hookwire.Decision, error) {
					return e.evaluate(ctx, rule, in, valid), nil
				}}, source: order, match: match})
		}
	}
	add(global, 2, true)
	if e.deps.Rules != nil {
		add(e.deps.Rules(ctx, in), 1, true)
	}
	if in.Plane == hookwire.Node && in.Session.RepoRoot != "" {
		root := in.Session.RepoRoot
		add(e.workspaceRules(root), 3, slices.Contains(trusted, root))
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		if a.Priority < b.Priority {
			return -1
		}
		if a.Priority > b.Priority {
			return 1
		}
		return a.source - b.source
	})
	return entries
}

func (e *Engine) evaluate(ctx context.Context, rule hookwire.RuleConfig, in hookwire.Invocation, valid func(json.RawMessage) bool) hookwire.Decision {
	h := rule.Handler
	d, err := e.invoke(ctx, h, in)
	if err == nil {
		err = validateDecision(in.Event, d)
	}
	if err == nil && len(d.TransformPayload) != 0 && (valid == nil || !valid(d.TransformPayload)) {
		err = errors.New("hook returned an invalid payload transformation")
	}
	if err == nil {
		return d
	}
	e.deps.Logf("hooks: %s failed: %v", rule.ID, err)
	policy := h.FailurePolicy
	if policy == "" {
		policy = hookwire.FailOpen
		switch in.Event {
		case hookwire.PreToolCall, hookwire.UserInputSubmit, hookwire.InteractionRequested, hookwire.TaskPlanned, hookwire.TaskReviewed:
			policy = hookwire.FailClosed
		}
	}
	switch policy {
	case hookwire.FailOpen:
		return hookwire.Decision{Action: hookwire.Pass}
	case hookwire.FailAskOwner:
		return hookwire.Decision{Action: hookwire.AskOwner, Reason: rule.ID}
	default:
		return hookwire.Decision{Action: hookwire.Deny, Reason: rule.ID}
	}
}

func (e *Engine) invoke(ctx context.Context, h hookwire.HandlerConfig, in hookwire.Invocation) (hookwire.Decision, error) {
	if h.Type == hookwire.Declarative {
		return h.Decision, nil
	}
	ms := h.TimeoutMS
	if ms <= 0 {
		ms = 5000
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(ms, 120000))*time.Millisecond)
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
				d.Reason = strings.ToValidUTF8(line[:min(len(line), 2048)], "")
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
