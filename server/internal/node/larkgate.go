package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/applaunch"
	"github.com/shannon0321/jarvis/server/internal/node/gates"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// larkGate decides an assistant Bash call (see the top of the file); nil leaves it to the usual permission flow.
func (n *Node) larkGate(ctx context.Context, in hookInput, ix proto.Interaction) (any, error) {
	var a struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(in.ToolInput, &a) != nil || a.Command == "" {
		return nil, nil
	}
	decision, reason, err := n.larkCheck(ctx, in.SessionID, in.Cwd, a.Command, ix)
	if err != nil || decision == "" {
		return nil, err
	}
	return preToolDecision(decision, reason), nil
}

func (n *Node) larkCheck(ctx context.Context, session, cwd, command string, ix proto.Interaction) (string, string, error) {
	return n.toolGate().CheckLark(ctx, session, cwd, command, ix)
}

func (n *Node) toolGate() *gates.Gate {
	n.gateOnce.Do(func() {
		var guarded []string // what Persona reads again while it runs, with no approval card over it
		if n.dir != "" {
			for _, name := range []string{"hooks", "roles", applaunch.Filename, applaunch.LegacyFilename, launchpolicy.Filename} {
				guarded = append(guarded, filepath.Join(n.dir, name))
			}
		}
		n.toolPolicy = gates.New(gates.Dependencies{
			OS: runtime.GOOS, Guarded: guarded, Home: n.home, ReadCUA: n.readCUA, Lark: n.lifecycleLark, Sessions: n.cuaSessions,
			EffectCommands: n.effectCommands, EffectCheck: n.effectCheck, Broker: n.gates().broker(),
			LarkPolicy: gates.LarkDependencies{
				Config: n.assistantLark, Risk: n.larkCLIRisk, ReadCLI: readLarkCLI,
				RetiredInbox: n.recordedInbox, IsAssistant: n.isAssistantSession,
				MayBypass: func(session string) bool {
					mode, _ := n.modesOf(session)
					return mode == proto.ModeBypass && n.isAssistantSession(session) && n.guestOf(session) == nil
				},
				CanDetach:        func(session string) bool { return n.state != nil && n.isAssistantSession(session) },
				NewInteractionID: func() string { return "ix_" + randHex(6) },
				Ask:              n.ask, Always: larkRemembered{n}, Proxy: larkProxyPort{n},
			},
		})
	})
	return n.toolPolicy
}

func preToolDecision(decision, reason string) any {
	return map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PreToolUse", "permissionDecision": decision, "permissionDecisionReason": reason,
	}}
}

func (n *Node) larkAlways(session, pattern string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.larkAllowed[session+" "+pattern]
}

func (n *Node) rememberLarkAlways(session, pattern string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.larkAllowed == nil {
		n.larkAllowed = map[string]bool{}
	}
	n.larkAllowed[session+" "+pattern] = true
}

// assistantLark asks the hub for the assistant's Lark config (gate rules, lark-cli, plugins' command gates), at
// most once a minute (it may change); an empty config when the hub has none or is unreachable.
func (n *Node) assistantLark(ctx context.Context) proto.AssistantLark {
	n.mu.Lock()
	cached, at := n.larkCfg, n.larkCfgAt
	n.mu.Unlock()
	if time.Since(at) < time.Minute || n.peer == nil {
		return cached
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var cfg proto.AssistantLark
	if err := n.peer.Call(ctx, "assistant.lark", map[string]any{}, &cfg); err != nil {
		n.logger.Printf("assistant: Feishu gate config from hub: %v", err) // never the config itself
		return cached
	}
	relayGates(&cfg)
	n.mu.Lock()
	n.larkCfg, n.larkCfgAt = cfg, time.Now()
	n.mu.Unlock()
	return cfg
}

// relayGates makes each relayed gate (proto.CommandGate.Relay, #12904) one the gate proxy stands in for: an Auth of
// its own (no header: the manager puts the credentials on the call), so that everything that holds a gate with Auth to
// the proxy (larkgate.go, larkgate_env.go, gateproxy.go) holds this one too. Its socket and token stay out of the
// assistant's process (larkgate_env.go).
func relayGates(cfg *proto.AssistantLark) {
	for i := range cfg.Gates {
		if g := &cfg.Gates[i]; g.Relay && g.BaseEnv != "" && g.Auth == nil {
			g.Auth = &proto.GateAuth{}
		}
	}
}

// effectCommands are the effect commands the manager configured (proto.MethodEffectCommands, gates/effect.go), asked
// at most once a minute; none from a manager that has none or does not know the request.
func (n *Node) effectCommands(ctx context.Context) []proto.EffectCommand {
	p := n.gates()
	p.mu.Lock()
	cached, at := p.effectCmds, p.effectAt
	p.mu.Unlock()
	if time.Since(at) < time.Minute || n.peer == nil {
		return cached
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out proto.EffectCommands
	if err := n.peer.Call(ctx, proto.MethodEffectCommands, map[string]any{}, &out); err == nil {
		cached = out.Commands
	}
	p.mu.Lock()
	p.effectCmds, p.effectAt = cached, time.Now()
	p.mu.Unlock()
	return cached
}

// effectCheck asks the manager whether a session may run one effect command now (proto.MethodEffectCheck).
func (n *Node) effectCheck(ctx context.Context, c proto.EffectCheck) (proto.EffectVerdict, error) {
	var v proto.EffectVerdict
	if n.peer == nil {
		return v, errors.New("no manager is connected")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := n.peer.Call(ctx, proto.MethodEffectCheck, c, &v)
	return v, err
}

type larkProxyPort struct{ node *Node }

func (p larkProxyPort) Attach()                     { p.node.gates() }
func (p larkProxyPort) InSpace(session string) bool { return p.node.gates().spaceSession(session) }
func (p larkProxyPort) Grant(session string, grants []gates.GateGrant) bool {
	if p.node.gates().grants.Issue(session, grants...) {
		return true
	}
	p.node.logf("assistant: gate proxy: holds as many unsent grants as it keeps; refused %d confirmed call(s), not run", len(grants))
	return false
}

type larkRemembered struct{ node *Node }

func (p larkRemembered) Has(session, pattern string) bool { return p.node.larkAlways(session, pattern) }
func (p larkRemembered) Remember(session, pattern string) {
	p.node.rememberLarkAlways(session, pattern)
}
