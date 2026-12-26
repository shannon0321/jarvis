package hookengine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The manager runs PreToolCall and PostToolCall for the calls of Persona's own tools and the brokered ones, on every
// computer and CLI alike (hookwire.ManagerMCPHooksV1); a node runs them for its CLIs' native tools only.

// ToolCall is one such call, as its hooks see it.
type ToolCall struct {
	Session hookwire.SessionContext
	Causal  hookwire.CausalContext
	Name    string
	Args    json.RawMessage
	// Floor: a tool of the role's floor, which no user gate holds back. Observe rules still see it.
	Floor bool
}

// Verdict is what the PreToolCall rules leave of a call: the arguments it runs with, and the notes its result carries.
type Verdict struct {
	Args  json.RawMessage
	notes []string
}

// Ask puts a hook's question to whoever its action names, nil once they allow input.
type Ask func(ctx context.Context, action hookwire.Action, rule, reason string, input json.RawMessage) error

func (c ToolCall) payload(result json.RawMessage) hookwire.ToolPayload {
	return hookwire.ToolPayload{ToolName: c.Name, RawToolName: "mcp__persona__" + c.Name, ToolInput: c.Args, ToolResult: result}
}

func (c ToolCall) invocation(event hookwire.Event, result json.RawMessage) hookwire.Invocation {
	raw, _ := json.Marshal(c.payload(result))
	return hookwire.Invocation{Plane: hookwire.Manager, Event: event, Session: c.Session, Causal: c.Causal, Payload: raw}
}

// Judges says whether any rule would see the call, or the stored ones cannot be read. A caller then refuses what it
// would refuse anyway before the rules run, so no one is asked about a call that cannot run.
func (e *Engine) Judges(call ToolCall) bool {
	if e == nil {
		return false
	}
	e.evaluator.Refresh()
	return e.evaluator.Unread() != nil || slices.ContainsFunc([]hookwire.Event{hookwire.PreToolCall, hookwire.PostToolCall}, func(event hookwire.Event) bool {
		return len(e.evaluator.Match(call.invocation(event, nil))) > 0
	})
}

// BeforeTool puts a call to the PreToolCall rules. The error is why it does not run.
func (e *Engine) BeforeTool(ctx context.Context, call ToolCall, ask Ask) (Verdict, error) {
	v := Verdict{Args: call.Args}
	if e == nil {
		return v, nil
	}
	in := call.invocation(hookwire.PreToolCall, nil)
	if call.Floor {
		e.evaluator.Watch(in)
		return v, nil
	}
	tool := call.payload(nil)
	result, err := e.evaluator.Run(ctx, in, func(raw json.RawMessage) bool { return hookwire.ValidToolTransform(tool, raw) })
	if err != nil {
		return v, err
	}
	if result.TransformPayload != nil {
		var updated hookwire.ToolPayload
		if err := json.Unmarshal(result.TransformPayload, &updated); err != nil {
			return v, err
		}
		v.Args = updated.ToolInput
	}
	switch result.Action {
	case hookwire.Deny:
		return v, Result{result}.Err()
	case hookwire.AskOwner, hookwire.AskSupervisor:
		if ask == nil {
			return v, Result{result}.Err()
		}
		if err := ask(ctx, result.Action, result.RuleID, Result{result}.HookReason(), v.Args); err != nil {
			return v, err
		}
	}
	v.notes = notes(result.InjectContext, result.EmitMessages)
	return v, nil
}

// AfterTool puts the result of a call to the PostToolCall rules, and returns it with the notes of the rules before and
// after. They decide nothing about a call that ran.
func (e *Engine) AfterTool(ctx context.Context, call ToolCall, v Verdict, res proto.ToolResult) proto.ToolResult {
	if e == nil {
		return res
	}
	raw, _ := json.Marshal(res)
	call.Args = v.Args
	in := call.invocation(hookwire.PostToolCall, raw)
	out := v.notes
	if call.Floor {
		e.evaluator.Watch(in)
	} else if after, err := e.evaluator.Run(ctx, in, nil); err == nil {
		out = append(out, notes(after.InjectContext, after.EmitMessages)...)
	}
	res.Content = slices.Clip(res.Content)
	for _, text := range out {
		res.Content = append(res.Content, proto.TextResult(text, false).Content...)
	}
	return res
}

func notes(context []hookwire.Context, messages []hookwire.Message) []string {
	var out []string
	for _, c := range context {
		if strings.TrimSpace(c.Text) != "" {
			out = append(out, c.Text)
		}
	}
	for _, m := range messages {
		if strings.TrimSpace(m.Summary) != "" {
			out = append(out, m.Summary)
		}
	}
	return out
}
