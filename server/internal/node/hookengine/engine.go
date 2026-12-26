// Package hookengine dispatches the node's lifecycle hooks.
package hookengine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
)

type Clock = eval.Clock
type CommandRunner = eval.CommandRunner
type CommandResult = eval.CommandResult
type HTTPRunner = eval.HTTPRunner
type ExtensionCaller = eval.ExtensionCaller
type Provider = eval.Provider

type Dependencies struct {
	Home       string
	Clock      Clock
	Commands   CommandRunner
	HTTP       HTTPRunner
	Extensions ExtensionCaller
	Logf       func(string, ...any)
	Providers  []Provider
	Rules      func(context.Context, hookwire.Invocation) []hookwire.RuleConfig
	Emit       func(context.Context, hookwire.Invocation, []hookwire.Message)
	// ManagerJudges says the manager runs the PreToolCall and PostToolCall rules of a call of the Persona tool named
	// (hookwire.ManagerMCPHooksV1): the node then runs its built-in gates only for it. nil: never.
	ManagerJudges func(tool string) bool
}

type Engine struct {
	evaluator *eval.Engine
	judged    func(string) bool
	outbound  sync.Map
	turns     turnTracker
}

func New(d Dependencies) *Engine {
	dir := ""
	if d.Home != "" {
		dir = filepath.Join(d.Home, "hooks")
	}
	return &Engine{judged: d.ManagerJudges, evaluator: eval.New(eval.Dependencies{ConfigDir: dir, Clock: d.Clock,
		Commands: d.Commands, HTTP: d.HTTP, Extensions: d.Extensions, Logf: d.Logf, Providers: d.Providers, Rules: d.Rules,
		Emit: d.Emit})}
}

// Run takes a native CLI's event through the node's gates and rules.
func (e *Engine) Run(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	in.Plane = hookwire.Node
	if tool, ok := calledPersonaTool(in); ok && e.managerJudges(tool) {
		return e.evaluator.Builtins(ctx, in, valid)
	}
	return e.evaluator.Run(ctx, in, valid)
}

// Gateway takes a call of a Persona tool a runtime makes through the node, named bare, as Run takes a native one.
func (e *Engine) Gateway(ctx context.Context, tool string, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	in.Plane = hookwire.Node
	if e.managerJudges(tool) {
		return e.evaluator.Builtins(ctx, in, valid)
	}
	return e.evaluator.Run(ctx, in, valid)
}

// Approval takes a tool call a CLI asks approval for through the user rules alone: the caller runs the node's own gates
// apart, as it already does.
func (e *Engine) Approval(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	in.Plane = hookwire.Node
	if tool, ok := calledPersonaTool(in); ok && e.managerJudges(tool) {
		return eval.Result{Decision: hookwire.Decision{Action: hookwire.Pass}}, nil
	}
	return e.evaluator.Rules(ctx, in, valid)
}

// Notify tells the observe rules of an event that only watches (hookwire.Event.ObserveOnly), off the caller: what
// raised it waits for nothing, session and payload being read on the way too.
func (e *Engine) Notify(event hookwire.Event, session func() hookwire.SessionContext, payload any) {
	if e == nil {
		return
	}
	go func() {
		raw, err := json.Marshal(payload)
		if err != nil {
			return
		}
		e.evaluator.Watch(hookwire.Invocation{Plane: hookwire.Node, Event: event, Session: session(), Payload: raw})
	}()
}

func (e *Engine) managerJudges(tool string) bool { return e.judged != nil && e.judged(tool) }

// calledPersonaTool is the Persona tool a PreToolCall or PostToolCall invocation calls, persona_call's inner one.
func calledPersonaTool(in hookwire.Invocation) (string, bool) {
	if in.Event != hookwire.PreToolCall && in.Event != hookwire.PostToolCall {
		return "", false
	}
	var tool hookwire.ToolPayload
	_ = json.Unmarshal(in.Payload, &tool)
	name, ok := compat.PersonaTool(tool.ToolName)
	if ok && name == "persona_call" {
		var input struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(tool.ToolInput, &input) == nil && input.Name != "" {
			name = compat.MCPCallToolName(input.Name)
		}
	}
	return name, ok
}

// RuleCache keeps the manager's last answer for each event, so a manager that does not answer drops no rule: a closed
// gate stays closed while it is away.
type RuleCache struct {
	mu    sync.Mutex
	rules map[hookwire.Event][]hookwire.RuleConfig
}

// Keep is the answer for event: rules, or the last one kept when the manager did not answer (err).
func (c *RuleCache) Keep(event hookwire.Event, rules []hookwire.RuleConfig, err error) []hookwire.RuleConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		return c.rules[event]
	}
	if c.rules == nil {
		c.rules = map[hookwire.Event][]hookwire.RuleConfig{}
	}
	c.rules[event] = rules
	return rules
}
