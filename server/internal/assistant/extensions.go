package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/bricks"
	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/repository"
	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/assistant/wiring"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire/eval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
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

// ExtensionPort are the nodes' MCP tools and gated commands that are the extensions' (internal/extmgr, in this
// process): the connectors', Cua's, ego's, a gated command's card text, lark-cli's settings for the assistant's machine.
type ExtensionPort interface {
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
func (s *Service) SetExtensions(e ExtensionPort) {
	s.ext = e
	source, _ := e.(hookengine.ExtensionSource)
	s.wireLifecycleHooks(source)
	s.heard, _ = e.(ownerHeard)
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
		Store: s.hookRules, Tripped: s.hookRules.Trip, Observe: s.traceHook}
	if ext != nil {
		d.Rules = s.heldRules(ext.HookRules)
	}
	s.lifecycleHooks = hookengine.New(d)
	s.hookPauses(context.Background()) // the brake is known before the Inbox's first round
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
		CheckCron: func(expr string) error {
			_, err := nextInboxCron(expr, time.Now(), s.location(context.Background()))
			return err
		},
		Preview: func(in hookwire.Invocation, rules []eval.Stored) []eval.Outcome {
			if in.Event == hookwire.InboxReceived {
				in.Timestamp = in.Timestamp.In(s.location(context.Background()))
			}
			return s.lifecycleHooks.Preview(in, rules)
		},
		Random: func() string { return randomHex(12) }, Logf: func(format string, args ...any) { s.logf(format, args...) }})
}

// hookRelay answers a node's hook calls: the rules of its events as its build runs them, and extension hooks.
func (s *Service) hookRelay(ctx context.Context, machine string) hookengine.Relay {
	var ext hookengine.ExtensionSource
	if source, ok := s.ext.(hookengine.ExtensionSource); ok {
		ext = computerHooks{s, source} // the owner's pauses hold on every computer
	}
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	return hookengine.Relay{Extensions: ext, Store: relayedRules{ctx, s}, Modern: ok && nodes.NodeAnnounced(machine, nodeproto.HooksV2),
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
	if !s.hooks(ctx).Judges(call) {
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

// agentHooks puts the messages between the owner's own sessions to the lifecycle hooks (assistant/agents).
type agentHooks struct{ s *Service }

func (h agentHooks) Send(ctx context.Context, from agents.Ref, cause hookwire.CausalContext, p hookwire.A2APayload,
	fits func(string) bool) (string, error) {
	return h.s.sendA2A(ctx, from.Machine, from.Session, cause, p, fits)
}

func (h agentHooks) Received(ctx context.Context, to agents.Ref, cause hookwire.CausalContext, p hookwire.A2APayload) {
	h.s.hooks(ctx).ReceivedA2A(h.s.hookSession(ctx, to.Machine, to.Session), cause, p)
}

// peerHooks puts the exchanges with the registered Agents to the lifecycle hooks (assistant/peera2a).
type peerHooks struct{ s *Service }

func (h peerHooks) Send(ctx context.Context, machine, session string, p hookwire.A2APayload, fits func(string) bool) (string, error) {
	cause := causality.FromContext(ctx)
	if cause.Trust == "" {
		var err error
		if cause, err = h.s.causal.ForToolCall(ctx, h.s.canonical(machine), session); err != nil {
			return "", err
		}
	}
	return h.s.sendA2A(ctx, machine, session, cause, p, fits)
}

func (h peerHooks) Admit(ctx context.Context, machine, session string, cause hookwire.CausalContext, p hookwire.A2APayload,
	fits func(string) bool) (string, error) {
	return h.s.hooks(ctx).AdmitA2A(ctx, h.s.hookSession(ctx, machine, session), cause, p, fits)
}

// sendA2A puts what conversation (machine, session) is about to send to the A2ASend rules, their questions on its card.
func (s *Service) sendA2A(ctx context.Context, machine, session string, cause hookwire.CausalContext, p hookwire.A2APayload,
	fits func(string) bool) (string, error) {
	ask := s.askHook(toolreg.ModelSession{Call: toolreg.CallContext{MachineID: machine, SessionID: session}}, "a2a_send")
	return s.hooks(ctx).SendA2A(ctx, s.hookSession(ctx, machine, session), cause, p, fits, ask)
}

// hookSession is conversation (machine, session) as the hooks of an exchange match it, "" session for none.
func (s *Service) hookSession(ctx context.Context, machine, session string) hookwire.SessionContext {
	info := hookwire.SessionContext{MachineID: s.canonical(machine), SessionID: session}
	if session == "" {
		return info
	}
	info.TodoID = s.activeTodoOf(info.MachineID, session)
	assistant := s.isMain(ctx, session)
	if row, ok := s.nodeSession(info.MachineID, session); ok {
		info.Harness, info.Cwd = row.Agent, row.Cwd
		assistant = assistant || row.Assistant
	}
	// The role is the one its tool calls run under, whether or not the rest of that reading failed.
	meta, err := s.toolSession(ctx, info.MachineID, session, assistant, false)
	if err != nil {
		s.logf("hooks: the role of %s: %v", session, err)
	}
	info.Role = meta.Call.Role
	return info
}

// pauseBook is what hookPauses read last, and the stored rules' revision it read them at.
type pauseBook struct {
	mu       sync.Mutex
	read     bool
	revision uint64
	all      bool
	rules    map[string]bool // never changed once read
	braked   atomic.Bool     // all, for the Inbox's gate, which may not wait
}

// hookPauses is what the owner's pauses (Settings › Wiring) hold back: every user hook, or the rules named. It is read
// again only when the stored rules move, which every pause does. A store that cannot be read holds nothing back: a gate
// is never silently lost.
func (s *Service) hookPauses(ctx context.Context) (all bool, rules map[string]bool) {
	s.pauses.mu.Lock()
	defer s.pauses.mu.Unlock()
	revision := s.hookRules.Revision()
	if s.pauses.read && s.pauses.revision == revision {
		return s.pauses.all, s.pauses.rules
	}
	st, ok := wiringstore.Of(s.store())
	if !ok {
		return false, nil
	}
	held, err := st.PausedHooks(ctx)
	if err != nil {
		s.logf("hooks: pauses: %v", err)
		return false, nil
	}
	rules = map[string]bool{}
	for _, id := range held {
		if id == wiringstore.AllHooks {
			all = true
		} else {
			rules[id] = true
		}
	}
	s.pauses.read, s.pauses.revision, s.pauses.all, s.pauses.rules = true, revision, all, rules
	s.pauses.braked.Store(all)
	return all, rules
}

// hooks is the manager's hook engine, or while the owner's brake holds every user hook, none (a nil engine passes).
func (s *Service) hooks(ctx context.Context) *hookengine.Engine {
	if all, _ := s.hookPauses(ctx); all {
		return nil
	}
	return s.lifecycleHooks
}

// NodeUpgraded tells the NodeUpgrade rules of a step of computer machine's update. It returns at once: the owner's brake,
// the rules and their handlers are read and run off the update's path, which nothing of theirs can hold or fail.
func (s *Service) NodeUpgraded(machine string, step hookwire.NodeUpgradePayload) {
	go func() {
		ctx := context.Background()
		step.Error = clip(oneLine(redact.Text(i18n.DeploymentText(s.lang(ctx), step.Error), redactedMark)), 300)
		s.hooks(ctx).Watch(hookwire.NodeUpgrade, hookwire.SessionContext{MachineID: machine}, step)
	}()
}

// heldRules drops the extension rules the owner paused, for the manager's hooks and for a computer's alike; nothing is
// read when there are none.
func (s *Service) heldRules(rules func(context.Context, hookwire.Invocation) []hookwire.RuleConfig) func(context.Context, hookwire.Invocation) []hookwire.RuleConfig {
	return func(ctx context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
		out := rules(ctx, in)
		if len(out) == 0 {
			return out
		}
		all, paused := s.hookPauses(ctx)
		if all {
			return nil
		}
		return slices.DeleteFunc(out, func(r hookwire.RuleConfig) bool { return paused[r.ID] })
	}
}

// relayedRules are the stored rules a computer is sent: none while the owner's brake holds every user hook (the store
// leaves a rule the owner paused out by itself).
type relayedRules struct {
	ctx context.Context
	s   *Service
}

func (r relayedRules) Revision() uint64 { return r.s.hookRules.Revision() }

func (r relayedRules) Rules() ([]eval.Stored, error) {
	if all, _ := r.s.hookPauses(r.ctx); all {
		return nil, nil
	}
	return r.s.hookRules.Rules()
}

// computerHooks are the extensions' hooks as a computer's node is given them: without the paused ones, a call of a
// paused one passing, and each one run recorded.
type computerHooks struct {
	s   *Service
	ext hookengine.ExtensionSource
}

func (c computerHooks) HookRules(ctx context.Context, in hookwire.Invocation) []hookwire.RuleConfig {
	return c.s.heldRules(c.ext.HookRules)(ctx, in)
}

func (c computerHooks) CallExtension(ctx context.Context, rule hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	id := rule.ExtensionID + "/" + rule.ContributionID
	if all, paused := c.s.hookPauses(ctx); all || paused[id] {
		return []byte("{}"), nil // passes: the node may hold a list from before the pause
	}
	started := time.Now()
	out, err := c.ext.CallExtension(ctx, rule, in)
	c.s.traceComputerHook(in, id, out, err, time.Since(started))
	return out, err
}

// traceHook records what the manager's own hooks decided about an invocation; one they only passed is not recorded.
func (s *Service) traceHook(in hookwire.Invocation, r eval.Result, err error) {
	outcome := hookOutcome(r.Action)
	switch {
	case err != nil: // the rules could not be put to it: the caller refuses it
		outcome = assistantwire.WiringOutcomeFailed
	case r.Action == "" || r.Action == hookwire.Pass:
		return
	}
	s.wiringTrace.Publish(assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainHook, Event: string(in.Event),
		Plane: string(hookwire.Manager), Stage: "decision", RuleID: r.RuleID, Session: in.Session.SessionID, Outcome: outcome})
}

// traceComputerHook records an extension's handler the manager ran for a computer.
func (s *Service) traceComputerHook(in hookwire.Invocation, rule string, out []byte, err error, took time.Duration) {
	outcome := assistantwire.WiringOutcomeFailed
	var d hookwire.Decision
	if err == nil && (len(out) == 0 || json.Unmarshal(out, &d) == nil) {
		outcome = hookOutcome(d.Action)
	}
	s.wiringTrace.Publish(assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainHook, Event: string(in.Event),
		Plane: string(hookwire.Node), Stage: "run", RuleID: rule, Session: in.Session.SessionID, InvocationID: in.InvocationID,
		Outcome: outcome, DurationMS: took.Milliseconds()})
}

// hookOutcome is a hook's action as the trace names it.
func hookOutcome(action hookwire.Action) string {
	switch action {
	case hookwire.Deny:
		return assistantwire.WiringOutcomeDenied
	case hookwire.AskOwner, hookwire.AskSupervisor:
		return assistantwire.WiringOutcomeAsked
	case hookwire.Suppress:
		return assistantwire.WiringOutcomeSuppressed
	case hookwire.TransformPayload, hookwire.InjectContext:
		return assistantwire.WiringOutcomeTransformed
	}
	return assistantwire.WiringOutcomePassed
}

// wiringRules are the hook rules the manager can read: the extensions' for every event, and its own files'.
type wiringRules struct{ s *Service }

func (w wiringRules) Rules(ctx context.Context) ([]wiring.Rule, error) {
	var out []wiring.Rule
	if ext, ok := w.s.ext.(hookengine.ExtensionSource); ok {
		for _, event := range wiring.HookEvents {
			for _, r := range ext.HookRules(ctx, hookwire.Invocation{Event: event, Plane: event.Plane()}) {
				out = append(out, wiring.Rule{Config: r, From: wiring.FromExtension, Origin: "extension:" + r.Handler.ExtensionID})
			}
		}
	}
	files, err := wiring.FileRules(filepath.Join(identity.HomeDir(), "hooks"))
	out = append(out, files...)
	for i := range out {
		out[i].Tripped = w.s.lifecycleHooks.Paused(out[i].Config)
	}
	return out, err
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
	// The Hub asks only for outstanding input. A cached session mode cannot
	// authorize a request whose original call is on the other side of the bus.
	op := approvalops.Operation{
		NativeOnly:  true,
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

// ExtensionPlacement gives extensions the computer and time zone used by the assistant.
func (s *Service) ExtensionPlacement() (machine, timezone string) {
	p := s.settings(context.Background())
	return p.MachineID, p.Timezone
}

// NotifyExtension queues app updates from an extension through the manager's outbox.
func (b *BusHub) NotifyExtension(event string, params any) error {
	if bc, ok := params.(Broadcast); ok && event == assistantwire.EventBroadcast && b.out != nil {
		return b.sendBroadcast(context.Background(), bc)
	}
	return b.client.Notify(event, params)
}
