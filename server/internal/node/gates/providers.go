package gates

import (
	"context"
	"encoding/json"
	"math"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Dependencies struct {
	LarkPolicy LarkDependencies
	OS         string
	ReadCUA    func(context.Context, string, map[string]any) (json.RawMessage, bool)
	Lark       func(context.Context, hookwire.Invocation, hookwire.ToolPayload) (hookwire.Decision, error)
	// EffectCommands are the configured effect commands (none: nothing is gated); EffectCheck asks the manager about
	// one a session is about to run; Broker opens the address of an allowed one's API (effect.go).
	EffectCommands func(context.Context) []proto.EffectCommand
	EffectCheck    func(context.Context, proto.EffectCheck) (proto.EffectVerdict, error)
	Broker         interface {
		Open(proto.EffectBroker) (string, error)
	}
	// Sessions records which agent session owns each Cua Driver session label (cuadriver.Registry).
	Sessions CUASessions
	// Guarded are Persona's own files and folders that no file tool writes without the owner (config_gate.go); Home is
	// the account's, for "~".
	Guarded []string
	Home    string
}

// CUASessions records one Cua Driver call an agent session is about to make and says why it is refused, "" to let it go.
type CUASessions interface {
	Call(owner, tool string, args json.RawMessage) string
}

type Gate struct {
	deps              Dependencies
	larkWritePatterns sync.Map
}

func New(deps Dependencies) *Gate { return &Gate{deps: deps} }

func (g *Gate) Providers() []eval.Provider {
	return []eval.Provider{
		{ID: "cua-driver", Event: hookwire.PreToolCall, Priority: math.MaxInt, Evaluate: g.cua},
		{ID: "lark-cli", Event: hookwire.PreToolCall, Priority: math.MaxInt, Evaluate: g.lark},
		{ID: "effect-commands", Event: hookwire.PreToolCall, Priority: math.MaxInt, Evaluate: g.effect},
		{ID: "persona-config", Event: hookwire.PreToolCall, Priority: math.MaxInt, Evaluate: g.config},
	}
}

func (g *Gate) cua(ctx context.Context, in hookwire.Invocation) (hookwire.Decision, error) {
	var tool hookwire.ToolPayload
	_ = json.Unmarshal(in.Payload, &tool)
	var reason string
	var calls []CUACall
	switch {
	case CUATool(tool.ToolName) != "":
		reason = g.CUAVerdict(ctx, CUATool(tool.ToolName), tool.ToolInput)
		calls = []CUACall{{Tool: CUATool(tool.ToolName), Args: tool.ToolInput}}
	case tool.ToolName == "Bash":
		var input struct{ Command string }
		_ = json.Unmarshal(tool.ToolInput, &input)
		reason = g.CUABashVerdict(ctx, input.Command)
		calls, _ = CUACalls(input.Command)
	}
	for _, c := range calls {
		if reason != "" || g.deps.Sessions == nil {
			break
		}
		reason = g.deps.Sessions.Call(in.Session.SessionID, c.Tool, c.Args)
	}
	if reason != "" {
		return hookwire.Decision{Action: hookwire.Deny, Reason: reason}, nil
	}
	return hookwire.Decision{Action: hookwire.Pass}, nil
}

func (g *Gate) lark(ctx context.Context, in hookwire.Invocation) (hookwire.Decision, error) {
	var tool hookwire.ToolPayload
	_ = json.Unmarshal(in.Payload, &tool)
	if tool.ToolName == "Bash" && g.deps.Lark != nil {
		return g.deps.Lark(ctx, in, tool)
	}
	return hookwire.Decision{Action: hookwire.Pass}, nil
}
