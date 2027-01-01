package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The assistant is the chief manager, and the user's computers are its: its process
// connects them itself (internal/devices), the hub only relays to it. This file is how the bus connection (bus.go)
// takes the hub's devices.* calls and events to that layer, and how the assistant's own calls to a machine go to it
// directly instead of round the hub.

// Devices is the manager's own connections to the computers (internal/devices.Devices).
type Devices interface {
	// Hello takes manager.hello's answer (its devices section); BusUp is told once the connection is up.
	Hello(res json.RawMessage)
	BusUp()
	// Request and Event take the hub's devices.* calls and events (handled false: not one).
	Request(ctx context.Context, method string, params json.RawMessage) (any, bool, error)
	Event(name string, params json.RawMessage) bool
	// Handler serves the apps' routes on machines that are the manager's, the rest going to next.
	Handler(next http.Handler) http.Handler
	// Has: a machine by this id; CallNode calls its node (apierr.ErrOffline, rpc.ErrClosed, the node's errors).
	Has(id string) bool
	CallNode(ctx context.Context, id, method string, params json.RawMessage) (json.RawMessage, error)
	// SetKeep: the sessions each machine's node lists however quiet (the snapshot's profile).
	SetKeep(keep map[string][]string)
	// What the fleet reads of the machines (fleet_machines.go): every machine, one's id as the devices know it (an id
	// another one absorbed: that one), its sessions as its node listed them, when its node's connection began, the
	// token usage.
	List() []devicewire.Summary
	// Summary is List's entry for the machine id names (Canonical(id)'s), false when List has none: one machine,
	// without building the others.
	Summary(id string) (devicewire.Summary, bool)
	// Shown is whether a machine's list is its node's and until when it is shown as before while its node is away
	// (devicewire.Shown); false when there is no such machine.
	Shown(id string) (devicewire.Shown, bool)
	// MachineResources returns the retained system and latest sample, including a stale sample's timestamp.
	MachineResources(id string) (*proto.Machine, *proto.MetricSample, *bool)
	Canonical(id string) string
	// Sessions copies the whole list out: the caller owns its rows (not their slices, shared and never written into).
	Sessions(id string) ([]proto.Session, bool)
	// AppendSessions is Sessions appended to dst: a reader that copies the same machine's list again and again passes
	// its last copy as dst[:0] and keeps one array (liveLoop).
	AppendSessions(dst []proto.Session, id string) ([]proto.Session, bool)
	// SessionsWhere copies out only the sessions keep accepts, read in place under the devices' lock (keep must not
	// change or keep them, nor call the devices): a view that keeps a few rows of a busy machine copies only those.
	SessionsWhere(id string, keep func(*proto.Session) bool) ([]proto.Session, bool)
	Session(id, session string) (proto.Session, bool)
	// Watched: the hub watches the session for its apps (session.watch), so one has it open.
	Watched(id, session string) bool
	ConnectedAt(id string) time.Time
	Usage() assistantwire.UsageSummary
	// CapacitySnapshot is the account-pool capacity view for scheduling (proto.CapacitySnapshot): how many
	// subscription accounts of each upstream provider are schedulable now and when the nearest one recovers.
	// Read-only, from the manager's in-memory caches; the zero value when no pool is configured.
	CapacitySnapshot(ctx context.Context) proto.CapacitySnapshot
	// GatewayRetryAt uses a bound, complete gateway inventory with fresh account observations. Zero means no hold.
	GatewayRetryAt(source, provider string, now time.Time) time.Time
	// Follow has the node send the manager a session's items and text as they are made (on), or stop.
	Follow(ctx context.Context, machine, session string, on bool) error
	// SetAttention hands over Persona Link's "Needs you" summary (fleet_attention.go) on every look; it goes on to the
	// computers only when it changed.
	SetAttention(a link.Attention)
	// LinkRang waits, within one deadline and while ctx lasts, for one of the manager's Persona Link desktops to have
	// confirmed it handed card's notification to Notification Center: false at once while there is none
	// (notifyInteraction).
	LinkRang(ctx context.Context, card string, within time.Duration) bool
	// HeldMessages are the owner's messages held for machine's Agents while it was away (internal/devices held.go,
	// #10661), by session id, oldest first, worded in lang for their rows; nil when there are none.
	HeldMessages(machine string, lang i18n.Lang) map[string][]proto.UndeliveredMessage
	// HeldRetry and HeldDelete are Retry and Delete on held message msg of session sid, whatever its machine: the
	// assistant's undelivered routes, which older apps call for every row, end there for one they do not keep.
	// found is false when no machine holds such a message; err is an *rpc.Error coded for the app otherwise.
	HeldRetry(ctx context.Context, sid, msg string) (found bool, err error)
	HeldDelete(ctx context.Context, sid, msg string) (found bool, err error)
	// HeldWake has what the held messages wait for looked at now, not at their next periodic look: a card ended.
	HeldWake()
	// HeldWakeSessions is HeldWake for the held messages of these sessions of machine alone.
	HeldWakeSessions(machine string, sessions []string)
}

// localDeviceCall is a device.call the manager answers itself: a node's method on a machine it has. The hub still
// answers what it holds (assistantwire.HubDeviceMethods: devices.list with the phone, the interactions, the sessions
// as the apps get them, following a conversation for a channel, a send under the apps' once-only guard), and relays
// machine.exec, which it writes into the computer's audit (hub/machine_trust.go).
func (b *BusHub) localDeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, bool, error) {
	d := b.opts.Devices
	if d == nil || p.Device == assistantwire.DeviceAll || assistantwire.HubDeviceMethods[p.Method] || !d.Has(p.Device) ||
		p.Method == proto.MethodMachineExec {
		return nil, false, nil
	}
	if p.Method == DeviceSessionModes && devicewire.ModeActorOf(ctx) == nil {
		ctx = devicewire.WithModeActor(ctx, devicewire.AssistantModeActor())
	}
	out, err := d.CallNode(ctx, p.Device, p.Method, p.Params)
	return out, true, err
}

// keepFromSnapshot hands the devices what the snapshot's profile says each node keeps listing.
func (b *BusHub) keepFromSnapshot(s Snapshot) {
	d := b.opts.Devices
	if d == nil || s.Profile == nil || s.Profile.Keep == nil {
		return
	}
	keep := map[string][]string{}
	for _, r := range s.Profile.Keep {
		keep[r.MachineID] = append(keep[r.MachineID], r.SessionID)
	}
	d.SetKeep(keep)
}

// NodeAnswer answers the requests of a node that are the assistant's own (devices.Options.Answer): which launcher and
// model a message the node sends a conversation by itself runs on (assistant.model), and any notices or recovery
// due before a message (assistant.context).
func (s *Service) nodeAnswer(ctx context.Context, machine, method string, params json.RawMessage) (any, bool, error) {
	if err := s.conversationParamsAvailable(ctx, machine, params); err != nil {
		return nil, true, err
	}
	var p struct {
		SessionID    string                           `json:"session_id"`
		RecoveryID   string                           `json:"recovery_id"`
		RecoveryOnly bool                             `json:"recovery_only"`
		Supervision  *bool                            `json:"supervision"`
		Ack          []assistantwire.ViewErrorReceipt `json:"ack"`
	}
	switch method {
	case assistantwire.MethodDecisionRaise:
		var p struct {
			Decision assistantwire.OutsideDecisionRequest `json:"decision"`
			Source   string                               `json:"source"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return assistantwire.OutsideDecisionReply{Code: "invalid_decision", Error: err.Error()}, true, nil
		}
		caller := &outsideCaller{key: "node:" + machine, kind: "script", name: p.Source}
		rec, inserted, err := s.raiseOutsideDecision(ctx, caller, p.Decision)
		if err != nil {
			return outsideErrorReply(err), true, nil
		}
		return outsideReply(rec, inserted), true, nil
	case assistantwire.MethodDecisionGet, assistantwire.MethodDecisionWithdraw:
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.ID == "" {
			return assistantwire.OutsideDecisionReply{Code: "invalid_decision", Error: "a decision id is required"}, true, nil
		}
		caller := &outsideCaller{key: "node:" + machine, kind: "script", name: machine}
		var rec *outsideDecision
		var err error
		if method == assistantwire.MethodDecisionGet {
			rec, err = s.outsideForCaller(ctx, caller, p.ID)
		} else {
			rec, err = s.withdrawOutsideDecision(ctx, caller, p.ID)
		}
		if err != nil {
			return outsideErrorReply(err), true, nil
		}
		return outsideReply(rec, false), true, nil
	case NodeLaunchersPull: // a provider's secrets for this computer (models_launchers_scope.go): the connection's machine decides
		out, err := s.pullLauncher(ctx, machine, params)
		return out, true, err
	case "assistant.model":
		_ = json.Unmarshal(params, &p)
		allowed := s.assistantCaller(ctx, machine, p.SessionID)
		if !allowed {
			// The main conversation may still run on its confirmed computer after the
			// default computer changes. Only its kept external pick grants this scope.
			pick, kept := s.modelPickOf(ctx, machine, p.SessionID)
			allowed = kept && proto.IsExternalLauncher(pick.Launcher) && s.externalMainScope(ctx, machine, p.SessionID)
		}
		if !allowed {
			return map[string]any{}, true, nil
		}
		out, err := s.SendParams(ctx, SendParams{MachineID: machine, SessionID: p.SessionID, Params: map[string]any{}})
		return out, true, err
	case "assistant.context":
		_ = json.Unmarshal(params, &p)
		// The machine is the connection's, not anything in params. A guest conversation gets no snapshot: it is the
		// user's state (guest.go).
		if s.isGuest(ctx, machine, p.SessionID) {
			return map[string]any{}, true, nil
		}
		if !s.assistantCaller(ctx, machine, p.SessionID) {
			if p.RecoveryOnly && p.RecoveryID != "" {
				return s.supervisorCompactRecovery(ctx, machine, p.SessionID, p.RecoveryID), true, nil
			}
			return ContextResult{}, true, nil
		}
		return s.Context(ctx, ContextParams{SessionID: p.SessionID, MachineID: machine, Ack: p.Ack, RecoveryID: p.RecoveryID, RecoveryOnly: p.RecoveryOnly, Supervision: p.Supervision}), true, nil
	}
	return nil, false, nil
}

// HandleNodeRequest dispatches a connected computer's requests after checking its trust.
func (b *BusHub) HandleNodeRequest(ctx context.Context, s *Service, machine, method string, params json.RawMessage) (any, bool, error) {
	if !waitsOnPerson(method) && method != "mcp.tools" {
		b.mu.Lock()
		closed := b.reloading
		pausing := method == "mcp.call" && s.taskStarting.Paused()
		if !closed && !pausing {
			b.admitted++
		}
		b.nodeAnswering++
		b.mu.Unlock()
		done := func() {
			b.mu.Lock()
			b.nodeAnswering--
			b.mu.Unlock()
		}
		if !rpc.AfterReply(ctx, done) {
			defer done()
		}
		if closed {
			return nil, true, reloadRefusal(ctx)
		}
		// A refused attempt is safe to retry only once the Node receives
		// the refusal. Keep its write inside the same drain as a result.
		if pausing {
			var call struct {
				Name        string `json:"name"`
				Attempt     string `json:"attempt"`
				ReloadRetry bool   `json:"reload_retry"`
			}
			if json.Unmarshal(params, &call) == nil && call.ReloadRetry && call.Attempt != "" &&
				!assistantwire.CompletesWork(compat.MCPCallToolName(call.Name)) {
				return nil, true, reloadRefusal(ctx)
			}
			b.mu.Lock()
			b.admitted++
			b.mu.Unlock()
		}
	}
	if err := s.machineTrust(ctx, machine); err != nil {
		return nil, true, err
	}
	if out, ok, err := s.NodeAnswer(ctx, machine, method, params); ok {
		return out, ok, err
	}
	return s.NodeRequest(ctx, machine, method, params)
}

// NodeUpdateHandoffGrace supplies the configured update grace to the device manager.
func (s *Service) NodeUpdateHandoffGrace() time.Duration {
	return nodeUpdateHandoffGraceOf(s.hello(context.Background()))
}

// NodePromptLanguage supplies the language for prompts sent by the device manager.
func (s *Service) NodePromptLanguage() string {
	ctx := context.Background()
	return s.replyLang(ctx, s.hello(ctx).Locale)
}

// NodeHeldChanged publishes the updated session list when the device manager's held messages change.
func (s *Service) NodeHeldChanged(machine string) { s.publishSessions(machine) }

// NodeInteractionPending reports whether the device manager must hold further input.
func (s *Service) NodeInteractionPending(machine, session string) bool {
	return s.segmentBlocked(machine, session)
}

// NodeConnectCalls are the assistant's configuration calls for a newly connected computer.
func (s *Service) NodeConnectCalls(ctx context.Context, machine string) []devicewire.NodeCall {
	return s.managedNodeCalls(ctx, machine)
}
