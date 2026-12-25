package gates

// Effect commands (proto.EffectCommand, configured in manager.json agents.effect_gate): a Bash call of a session that
// runs one goes only when its manager allows it at that moment (proto.MethodEffectCheck): the session works as the
// effect piece of a request whose verification was accepted, or the owner's standing authorization covers it. Every
// call asks again; nothing allowed once is remembered. A command configured with a broker gets its API's address with
// the allow (Broker), so its credential is never in the Agent's environment. A command that names an effect command in
// a way this gate cannot follow (an expansion as the program, a heredoc, a substitution it cannot read) is refused
// rather than guessed at. What a script does once it runs, and the harnesses whose shell calls do not reach the
// node's PreToolCall hook, are not covered: this gate holds commands an Agent issues, not tool output.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// effectDepth bounds how far sh -c and eval are followed.
const effectDepth = 8

func (g *Gate) effect(ctx context.Context, in hookwire.Invocation) (hookwire.Decision, error) {
	pass := hookwire.Decision{Action: hookwire.Pass}
	var tool hookwire.ToolPayload
	_ = json.Unmarshal(in.Payload, &tool)
	if tool.ToolName != "Bash" || g.deps.EffectCommands == nil || g.deps.EffectCheck == nil || in.Session.SessionID == "" {
		return pass, nil
	}
	var input map[string]json.RawMessage
	var command string
	if json.Unmarshal(tool.ToolInput, &input) != nil || json.Unmarshal(input["command"], &command) != nil || command == "" {
		return pass, nil
	}
	configured := g.deps.EffectCommands(ctx)
	calls, refusal := EffectCalls(command, configured)
	if refusal != "" {
		return hookwire.Decision{Action: hookwire.Deny, Reason: refusal}, nil
	}
	var exports []string
	for _, c := range calls {
		v, err := g.deps.EffectCheck(ctx, proto.EffectCheck{SessionID: in.Session.SessionID, Action: c.Action, Words: c.Words})
		if err != nil {
			return hookwire.Decision{Action: hookwire.Deny, Reason: "Persona could not ask its manager whether this " + c.Action +
				" command may run, so it did not run: " + err.Error()}, nil
		}
		if !v.Allow {
			return hookwire.Decision{Action: hookwire.Deny, Reason: v.Reason}, nil
		}
		if v.Broker != nil && g.deps.Broker != nil {
			base, err := g.deps.Broker.Open(*v.Broker)
			if err != nil {
				return hookwire.Decision{Action: hookwire.Deny, Reason: "Persona could not open the address that carries this " + c.Action +
					" command's credential, so it did not run: " + err.Error()}, nil
			}
			exports = append(exports, "export "+v.Broker.BaseEnv+"="+shellcmd.QuotePOSIX(base)+"; ")
		}
	}
	if len(exports) == 0 {
		return pass, nil
	}
	input["command"], _ = json.Marshal(strings.Join(exports, "") + command)
	tool.ToolInput, _ = json.Marshal(input)
	raw, _ := json.Marshal(tool)
	return hookwire.Decision{Action: hookwire.TransformPayload, TransformPayload: raw}, nil
}

// EffectCalls are the configured commands cmd runs, each once, in configuration order; refusal says why cmd is
// refused instead: it names one of them where the gate cannot follow it.
func EffectCalls(cmd string, configured []proto.EffectCommand) (calls []proto.EffectCommand, refusal string) {
	var named []proto.EffectCommand
	fields := strings.Fields(cmd)
	for _, c := range configured {
		if validEffect(c) && namesEffect(fields, c.Words) {
			named = append(named, c)
		}
	}
	if len(named) == 0 {
		return nil, ""
	}
	if !effectCallsDepth(cmd, named, 0, &calls) {
		return nil, "Persona cannot follow this command, which names a gated " + named[0].Action + " command (" +
			strings.Join(named[0].Words, " ") + "): run that command on its own, as plain words, so the gate can decide it."
	}
	return calls, ""
}

func validEffect(c proto.EffectCommand) bool {
	return c.Action != "" && len(c.Words) > 0 && !slices.Contains(c.Words, "") &&
		(c.Broker == nil || IsAssignment(c.Broker.BaseEnv+"=x"))
}

// namesEffect: the words of an effect command appear in order among a command's words (by their base names, quotes
// and all), so a command the gate cannot follow could run it.
func namesEffect(fields, words []string) bool {
	i := 0
	for _, f := range fields {
		if i < len(words) && strings.Contains(f, filepath.Base(words[i])) {
			i++
		}
	}
	return i == len(words)
}

// effectCallsDepth adds to calls the commands of named that cmd runs; false when cmd cannot be followed.
func effectCallsDepth(cmd string, named []proto.EffectCommand, depth int, calls *[]proto.EffectCommand) bool {
	segs, ok := shellcmd.Split(cmd)
	if !ok || depth > effectDepth {
		return false
	}
	for _, seg := range segs {
		for _, nested := range seg.Nested {
			if !effectCallsDepth(nested, named, depth+1, calls) {
				return false
			}
		}
		words := seg.Words
		for len(words) > 0 && IsAssignment(words[0]) {
			words = words[1:]
		}
		words, parsed := UnwrapCommand(words)
		if !parsed {
			return false
		}
		if len(words) == 0 {
			continue
		}
		if strings.ContainsAny(words[0], "$`") {
			return false // an expansion names the program
		}
		script := ""
		if i := ShellScriptIndex(words); i >= 0 {
			script = words[i]
		} else if words[0] == "eval" {
			script = strings.Join(words[1:], " ")
		}
		if script != "" && !effectCallsDepth(script, named, depth+1, calls) {
			return false
		}
		for _, c := range named {
			if runsEffect(words, c) && !slices.ContainsFunc(*calls, func(x proto.EffectCommand) bool {
				return x.Action == c.Action && slices.Equal(x.Words, c.Words)
			}) {
				*calls = append(*calls, c)
			}
		}
	}
	return true
}

// runsEffect: words (a simple command, wrappers removed) run c: the program is c's (by base name), c's other words
// follow it, with only options and their values before them, and, when c lists branches, the rest names one of them
// or names no target at all (a push of whatever the checkout tracks).
func runsEffect(words []string, c proto.EffectCommand) bool {
	if filepath.Base(words[0]) != filepath.Base(c.Words[0]) {
		return false
	}
	rest, sub := words[1:], c.Words[1:]
	at := -1
	for i := 0; i+len(sub) <= len(rest); i++ {
		if slices.Equal(rest[i:i+len(sub)], sub) && optionsOnly(rest[:i]) {
			at = i
			break
		}
	}
	if at < 0 {
		return false
	}
	if len(c.Branches) == 0 {
		return true
	}
	var targets []string
	for _, w := range rest[at+len(sub):] {
		if !strings.HasPrefix(w, "-") {
			targets = append(targets, w)
		}
	}
	if len(targets) < 2 { // no refspec: the branch is the checkout's
		return true
	}
	for _, w := range targets[1:] {
		for _, b := range c.Branches {
			if ref := w[strings.LastIndex(w, ":")+1:]; ref == b || ref == "refs/heads/"+b || strings.TrimPrefix(w, "+") == b {
				return true
			}
		}
	}
	return false
}

// optionsOnly: words are options, each followed by at most one value of its own.
func optionsOnly(words []string) bool {
	for i, w := range words {
		if strings.HasPrefix(w, "-") {
			continue
		}
		if i == 0 || !strings.HasPrefix(words[i-1], "-") || strings.Contains(words[i-1], "=") {
			return false
		}
	}
	return true
}
