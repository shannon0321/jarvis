package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/bricks"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The manager carries the extensions, the connectors and the bots too (internal/extmgr):
// this file is how the bus connection hands that layer the hub's extensions.* calls and events and the relayed
// requests, and how what the assistant asked the hub for of them (the inbox's sources, the channels' transport, the
// connectors for the knowledge base and its directory) goes to it directly instead, as do the assistant's events that
// were the hub's to pass on to the extensions (inbox.changed, kb.changed).

// Extensions is the manager's extensions, connectors and bots (internal/extmgr.Manager).
type Extensions interface {
	Hello(res json.RawMessage)
	BusUp() // returns once its report went: the outbox goes after it (outbox.go)
	Request(ctx context.Context, method string, params json.RawMessage) (any, bool, error)
	Event(name string, params json.RawMessage) bool
	// AppCall answers the assistant's app.calls that are its (handled false: the hub's).
	AppCall(ctx context.Context, p assistantwire.AppCall) (json.RawMessage, bool, error)
	// AssistantSaid takes the assistant's events that are its (handled false: they go to the hub).
	AssistantSaid(event string, params json.RawMessage) bool
	http.Handler
}

// localAppCall is an app.call the manager's extensions answer.
func (b *BusHub) localAppCall(ctx context.Context, p AppCall) (json.RawMessage, bool, error) {
	if e := b.opts.Extensions; e != nil {
		return e.AppCall(ctx, p)
	}
	return nil, false, nil
}

// notifyHub sends the hub an event, unless it is the extensions' to take here.
func (b *BusHub) notifyHub(event string, params any) error {
	if e := b.opts.Extensions; e != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		if e.AssistantSaid(event, raw) {
			return nil
		}
		return b.client.Notify(event, json.RawMessage(raw))
	}
	return b.client.Notify(event, params)
}

// Answer is what the extensions ask the assistant in this process: the hub's calls they used to make over the bus
// (channels.receive, feishu.message, inbox.collected, kb.*…), answered as the bus would.
func (b *BusHub) Answer(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	out, err := b.answer(ctx, method, params)
	if err != nil {
		return nil, err
	}
	if raw, ok := out.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(out)
}

// TellLocal is an event the extensions tell the assistant in this process (feishu.owner, kb.kick…).
func (b *BusHub) TellLocal(event string, params json.RawMessage) { b.queueEvent(event, params) }

// ExtensionTools are the nodes' MCP tools and gated commands that are the extensions' (internal/extmgr, in this
// process): the connectors', Cua's, ego's, a gated command's card text, lark-cli's settings for the assistant's machine.
type ExtensionTools interface {
	AgentTools(ctx context.Context, assistant bool) (agents, assistantOnly []proto.Tool)
	CallTool(ctx context.Context, machine, session, name string, args json.RawMessage, assistant bool) (proto.ToolResult, bool)
	// ConnectorTool says whether name is a connector's tool (an extension's), not Cua's or ego's: what a guest
	// conversation may be given (guest.go).
	ConnectorTool(name string) bool
	AssistantSummary(ctx context.Context, tool, summary string) (string, bool)
	AssistantLark(ctx context.Context) (proto.AssistantLark, error)
	// AnswerComputerElicit answers the node's computer.elicit (LCU runtime confirmations on the phone/web cards).
	AnswerComputerElicit(ctx context.Context, machine string, params json.RawMessage) (map[string]any, error)
	// RecordNodeSent keeps a write the node's gate proxy forwarded in the sent-as-user ledger (the node's lark.sent);
	// machine is the connection's, never a field of params.
	RecordNodeSent(ctx context.Context, machine string, params json.RawMessage) (any, error)
}

// ownerHeard is told when the owner speaks in one of the assistant's conversations, a message or an answer to its
// question (extmgr: a computer-use session the user stopped on a Mac starts again on that conversation's next call,
// #7590). It must not block.
type ownerHeard interface {
	OwnerSpoke(session string)
}

// ownerHeard tells the extensions that the owner spoke in conversation session.
func (s *Service) ownerHeard(session string) {
	if s.heard != nil && session != "" {
		s.heard.OwnerSpoke(session)
	}
}

// SetExtensions gives the service the extensions' tools (before Run).
func (s *Service) SetExtensions(e ExtensionTools) {
	s.ext = e
	source, _ := e.(hookengine.ExtensionSource)
	s.wireLifecycleHooks(source)
	s.heard, _ = e.(ownerHeard)
	if r, ok := e.(launcherSecrets); ok {
		s.refs = r
	}
	s.trans, _ = e.(transcribers)
	s.repoExt, _ = e.(repository.Extensions)
	s.repoStarted = nil
	if started, ok := e.(interface{ Started() <-chan struct{} }); ok && s.repoExt != nil {
		s.repoStarted = started.Started()
	}
	s.transcriptionReadinessReset()
}

func (s *Service) wireLifecycleHooks(ext hookengine.ExtensionSource) {
	d := hookengine.Dependencies{Home: identity.HomeDir(), Logf: s.logf,
		Commands: eval.Process{Path: eval.HookPath(os.Getenv("PATH")), Dir: s.hookDir}, HTTP: eval.Webhook{}, Extensions: ext,
		Store: s.hookRules, Tripped: s.hookRules.Trip}
	if ext != nil {
		d.Rules = ext.HookRules
	}
	s.lifecycleHooks = hookengine.New(d)
}

// hookDir is where a hook command of the manager's runs: the conversation's folder when the conversation is on the
// manager's own computer. Another computer's path names a different folder here, or none.
func (s *Service) hookDir(ctx context.Context, in hookwire.Invocation) string {
	if in.Session.Cwd == "" || !slices.ContainsFunc(s.devices(ctx), func(d Device) bool {
		return d.Kind == "local" && s.sameMachine(d.ID, in.Session.MachineID)
	}) {
		return ""
	}
	return in.Session.Cwd
}

// newHookRules is persona_settings' hooks, the stored rules the lifecycle hooks run.
func (s *Service) newHookRules() *bricks.Hooks {
	return bricks.NewHooks(bricks.HookDependencies{Store: storeOf[bricks.HookStore](s), Main: s.fromMainConversation,
		Approve: s.waitPreparedCard, Language: s.lang, Home: identity.HomeDir(), Now: time.Now,
		Preview: func(in hookwire.Invocation, rules []eval.Stored) []eval.Outcome {
			return s.lifecycleHooks.Preview(in, rules)
		},
		Random: func() string { return randomHex(12) }, Logf: func(format string, args ...any) { s.logf(format, args...) }})
}

// hookRelay answers a node's hook calls: the rules of its events as its build runs them, and extension hooks.
func (s *Service) hookRelay(ctx context.Context, machine string) hookengine.Relay {
	ext, _ := s.ext.(hookengine.ExtensionSource)
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	return hookengine.Relay{Extensions: ext, Store: s.hookRules, Modern: ok && nodes.NodeAnnounced(machine, nodeproto.HooksV2),
		Owned: func() func(string) bool { return s.ownedToolNames(ctx) }}
}

// ownedToolNames says whether a rule's tool name is one of Persona's tools, whose calls the manager's hooks judge. A
// command gate's tool runs on the node (node/assistant_runtime.go), so its hooks do too.
func (s *Service) ownedToolNames(ctx context.Context) func(string) bool {
	gates := map[string]bool{}
	if s.ext != nil {
		lark, err := s.ext.AssistantLark(ctx)
		if err != nil {
			s.logf("hooks: the command gates' tools: %v", err)
		}
		for _, g := range lark.Gates {
			if g.Tool != nil {
				gates[g.Tool.Name] = true
			}
		}
	}
	names := map[string]bool{prompts.PersonaCall: true}
	for _, name := range s.toolRegistry(s.extensionCatalog(ctx, true)).Names() {
		names[name] = true
	}
	brokered, err := s.mcpSources.Catalog(ctx)
	if err != nil {
		s.logf("hooks: the brokered tools: %v", err)
	}
	for _, t := range brokered {
		names[t.Name] = true
	}
	return func(name string) bool {
		bare, persona := compat.PersonaTool(name)
		return !gates[bare] && (persona || names[bare])
	}
}

// judgedCall is a tool call as its hooks see it, false when no rule does or it cannot run anyway.
func (s *Service) judgedCall(ctx context.Context, registry toolreg.Registry, meta toolreg.ModelSession, name string,
	args json.RawMessage) (hookengine.ToolCall, bool) {
	machine, session := s.canonical(meta.Call.MachineID), meta.Call.SessionID
	info := hookwire.SessionContext{MachineID: machine, SessionID: session, Role: meta.Call.Role,
		TodoID: s.activeTodoOf(machine, session)}
	if row, ok := s.nodeSession(machine, session); ok {
		info.Harness, info.Cwd = row.Agent, row.Cwd
	}
	call := hookengine.ToolCall{Session: info, Name: compat.Tool(name), Args: args}
	if !s.lifecycleHooks.Judges(call) {
		return call, false
	}
	if _, ok := registry.Resolve(meta.Session, name); !ok {
		if _, callable, _ := registry.Unlisted(meta.Session, name); !callable || s.ext == nil || !s.ext.ConnectorTool(name) {
			return call, false
		}
	}
	call.Floor = meta.Session.Policy.(sessioncap.Policy).Floor(call.Name)
	return call, true
}

// askHook puts a hook's question about a call of name to whoever it names, as a card.
func (s *Service) askHook(meta toolreg.ModelSession, name string) hookengine.Ask {
	return func(ctx context.Context, action hookwire.Action, rule, reason string, input json.RawMessage) error {
		r, err := s.askHub(ctx, proto.Interaction{MachineID: meta.Call.MachineID, SessionID: meta.Call.SessionID,
			Kind: proto.IxPermission, ToolName: name, ToolInput: input, Summary: rule + ": " + reason, SessionTitle: "Persona",
			HookRoute: string(action)})
		switch {
		case err != nil:
			return hookengine.Refusal(rule, "held this call and nobody could be asked, so it did not run", err.Error())
		case !r.Allowed() || action == hookwire.AskOwner && !r.UserAllowed():
			return hookengine.Refusal(rule, "held this call and it was not allowed", cmp.Or(r.Message, reason))
		}
		return nil
	}
}

// AskCard is askHub for the extensions in this process: a card of theirs (a mail send, Cua's apps, persona_settings),
// waited for like a hook's; ctx ending withdraws it.
func (s *Service) AskCard(ctx context.Context, ix proto.Interaction) (proto.Resolution, error) {
	return s.askHub(ctx, ix)
}

// AskPreparedCard is the extensions' prepared-assistant-operation bridge. Only
// callers that supply an executable owner operation get CanClarify.
func (s *Service) AskPreparedCard(ctx context.Context, ix proto.Interaction, op approvalops.Operation) (approvalops.Outcome, error) {
	return s.waitPreparedCard(ctx, ix, op)
}

// askPreparedHub coordinates a hub-owned retained setting. Only its opaque ID
// and replacement scope are public; the apply closure remains in the hub.
func (b *BusHub) askPreparedHub(ctx context.Context, ix proto.Interaction, replacement string) (approvalops.Outcome, error) {
	op := approvalops.Operation{
		Replacement: replacement,
		Denied:      "The user declined the change: nothing changed.",
		Unanswered:  prompts.RenderSettingUnanswered(),
		Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
			var out assistantwire.FleetApprovalApplyResult
			err := b.client.Call(ctx, assistantwire.MethodFleetApprovalApply, assistantwire.FleetApprovalApply{InteractionID: ix.ID, Resolution: r}, &out)
			if err != nil {
				return "", busError(err)
			}
			if out.Stale {
				return "", approvalops.ErrStale
			}
			return out.Text, nil
		},
		Discard: func(ctx context.Context, status string) {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			_ = b.client.Call(ctx, assistantwire.MethodFleetApprovalDiscard, assistantwire.FleetApprovalDiscard{InteractionID: ix.ID, Status: status}, nil)
		},
	}
	return b.svc.waitPreparedCard(ctx, ix, op)
}

// mainMachine is where the assistant's conversations run (the extensions give only it the skills' gated commands).
func (s *Service) mainMachine(ctx context.Context) string { return s.settings(ctx).MachineID }

// userTZ is the user's time zone by name, "" while it is not known.
func (s *Service) userTZ() string { return s.settings(context.Background()).Timezone }

// toolsNow are the assistant's tools (a connector's may not shadow one).
func (s *Service) toolsNow() []proto.Tool { return s.Tools(context.Background()) }
