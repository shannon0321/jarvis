// Package hookengine dispatches lifecycle hooks at assistant orchestration boundaries.
package hookengine

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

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
}

type Engine struct{ evaluator *eval.Engine }

type ExtensionSource interface {
	eval.ExtensionCaller
	HookRules(context.Context, hookwire.Invocation) []hookwire.RuleConfig
}

func FromNode(ctx context.Context, ext ExtensionSource, machine, method string, raw json.RawMessage) (any, bool, error) {
	if len(raw) > 256<<10 {
		return nil, true, errors.New("node hook request is too large")
	}
	if method == hookwire.MethodRules {
		var p hookwire.RulesRequest
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, true, err
		}
		if ext == nil || p.Event.Plane() != hookwire.Node {
			return nil, true, nil
		}
		in := hookwire.Invocation{Plane: hookwire.Node, Event: p.Event, Session: hookwire.SessionContext{MachineID: machine, SessionID: p.SessionID}}
		return ext.HookRules(ctx, in), true, nil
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

func New(d Dependencies) *Engine {
	dir := ""
	if d.Home != "" {
		dir = filepath.Join(d.Home, "hooks")
	}
	return &Engine{evaluator: eval.New(eval.Dependencies{ConfigDir: dir, Clock: d.Clock, Commands: d.Commands,
		HTTP: d.HTTP, Extensions: d.Extensions, Logf: d.Logf, Rules: d.Rules, Emit: d.Emit})}
}

// Run applies a payload transformation through the caller's typed validation and returns the hook decision. With an
// error the evaluation stopped part way, so the decision is not the hooks' answer.
func (e *Engine) Run(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	if e == nil {
		return eval.Result{Decision: hookwire.Decision{Action: hookwire.Pass}}, nil
	}
	in.Plane = hookwire.Manager
	return e.evaluator.Run(ctx, in, valid)
}

// Result is the orchestration outcome after the hook's payload has been validated.
type Result struct{ eval.Result }

func (r Result) HookReason() string {
	if r.Reason != "" {
		return r.Reason
	}
	return r.RuleID
}

func (r Result) Err() error {
	switch r.Action {
	case hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor:
		return errors.New(r.HookReason())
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

// failed refuses what could not be put to the hooks.
func failed(err error) Result {
	return Result{eval.Result{Decision: hookwire.Decision{Action: hookwire.Deny, Reason: err.Error()}}}
}
