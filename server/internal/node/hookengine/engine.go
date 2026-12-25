// Package hookengine dispatches the node's lifecycle hooks.
package hookengine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"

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
}

type Engine struct {
	evaluator *eval.Engine
	outbound  sync.Map
	turns     turnTracker
}

func New(d Dependencies) *Engine {
	dir := ""
	if d.Home != "" {
		dir = filepath.Join(d.Home, "hooks")
	}
	return &Engine{evaluator: eval.New(eval.Dependencies{ConfigDir: dir, Clock: d.Clock, Commands: d.Commands,
		HTTP: d.HTTP, Extensions: d.Extensions, Logf: d.Logf, Providers: d.Providers, Rules: d.Rules, Emit: d.Emit})}
}

func (e *Engine) Run(ctx context.Context, in hookwire.Invocation, valid func(json.RawMessage) bool) (eval.Result, error) {
	in.Plane = hookwire.Node
	return e.evaluator.Run(ctx, in, valid)
}
