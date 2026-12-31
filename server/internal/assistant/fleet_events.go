package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/hookengine"
	"github.com/shannon0321/jarvis/server/internal/assistant/mcpdedupe"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcptrace"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// nodeEvent returns false when the manager handles a node event itself.
func (s *Service) nodeEvent(machine, event string, params json.RawMessage) bool {
	if event == "launchers.changed" {
		s.launchersChanged(machine)
		return false
	}
	if err := s.conversationParamsAvailable(context.Background(), machine, params); err != nil {
		return false
	}
	if !s.fleetOn() {
		return true
	}
	switch event {
	case hookwire.MethodEmit:
		return false
	case "sessions.changed":
		// Reuse the device's read-only snapshot instead of decoding it again.
		if s.devs != nil {
			if list, ok := s.devs.Sessions(machine); ok {
				s.setSessions(machine, list)
				return false
			}
		}
		var p struct {
			Sessions []proto.Session `json:"sessions"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.setSessions(machine, p.Sessions)
		}
		return false // the hub gets the list as the apps do (fleet.sessions)
	case "sessions.revs":
		s.syncPlanInteractions(machine)
	case "session.echo":
		var echo struct {
			Session string `json:"session_id"`
			Client  string `json:"client_msg_id"`
			Line    string `json:"line"`
		}
		if json.Unmarshal(params, &echo) == nil && echo.Line != "" {
			s.workerAnswerApplied(machine, echo.Session, echo.Client)
		}
	case proto.EventTurnStarted, proto.EventTurnEnded:
		var p proto.TurnBoundary
		if json.Unmarshal(params, &p) != nil || p.SessionID == "" || p.Turn == 0 {
			break
		}
		if event == proto.EventTurnStarted {
			s.workerAnswerApplied(machine, p.SessionID, p.ClientMessageID)
			s.supervise.runs.NativeApplied(s.sessionKey(machine, p.SessionID), p.ClientMessageID)
		}
		s.inOrder(func() {
			ctx, turn := context.Background(), strconv.FormatUint(uint64(p.Turn), 10)
			observe := s.causal.Start
			if event == proto.EventTurnEnded {
				observe = s.causal.End
			} else if p.ClientMessageID != "" {
				s.settleCausalInput(ctx, machine, p.SessionID, p.ClientMessageID, true)
			}
			if err := observe(ctx, s.canonical(machine), p.SessionID, turn); err != nil {
				s.logf("causality: native turn boundary: %v", err)
			}
		})
		if s.sessionReads.ObserveBoundary(machine, p.SessionID, p.Turn, event == proto.EventTurnEnded, time.Now()) {
			if row, ok := s.nodeSession(machine, p.SessionID); ok && (row.Status == proto.StatusIdle || row.Status == proto.StatusDone) {
				s.publishSessions(machine)
			}
		}
	case "session.items": // the channels' (fleet_follow.go); the apps get them from the hub
		s.followedItems(machine, params)
	case "session.delta":
		s.followedDelta(machine, params)
	case "interaction.dismiss":
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(params, &p) == nil {
			if s.endPreparedByID(p.ID, "dismissed", "The approval was dismissed on the computer; this card did not apply the change.") {
				return false
			}
			s.recordEnd(p.ID, "dismissed", &proto.Resolution{Dismiss: true, AnsweredBy: proto.AnsweredByTerminal})
			s.finishInteraction(p.ID)
		}
		return false
	case "interaction.cancel":
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(params, &p) == nil {
			if ix, ok := s.pendingIx(p.ID); ok && ix.MachineID == machine && ix.AssistantQuestion != "" && !time.Now().Before(ix.ExpiresAt) {
				return false // The question's deadline owns the expiry and its to-do.
			}
			if s.endPreparedByID(p.ID, "cancelled", "The approval was cancelled on the computer; nothing changed.") {
				return false
			}
			s.recordEnd(p.ID, "cancelled", nil) // or the next manager would take it for one a hook may still claim
			s.finishInteraction(p.ID)
		}
		return false
	case "codex.interactions": // the Codex questions and approvals open on this machine (fleet_ix_codex.go)
		s.inOrder(func() { s.syncCodexInteractions(machine, params) })
		return false
	case "hook.event":
		var p map[string]any
		if json.Unmarshal(params, &p) == nil {
			if sid, _ := p["session_id"].(string); sid != "" {
				// A report-only hook (node/globalhooks.go) is not Persona's hooks running in the session: it asks for
				// no card, so it must not hold the screen's back (hasHooks). Its Stop still counts for stopDuplicate.
				if p["report_only"] != true {
					s.fleet.mu.Lock()
					if s.fleet.hooked == nil {
						s.fleet.hooked = map[[2]string]bool{}
					}
					s.fleet.hooked[[2]string{machine, sid}] = true
					s.fleet.mu.Unlock()
				}
				s.noteStop(machine, sid, p)
			}
		}
		// the hub shows it to the apps (hook_event)
	}
	return true
}

// NodeRequest answers what of a node's requests is the manager's (devices.Options.Answer, with NodeAnswer's).
func (s *Service) nodeRequest(ctx context.Context, machine, method string, params json.RawMessage) (any, bool, error) {
	if err := s.conversationParamsAvailable(ctx, machine, params); err != nil {
		return nil, true, err
	}
	if !s.fleetOn() {
		return nil, false, nil
	}
	switch method {
	case hookwire.MethodRules, hookwire.MethodCall:
		return hookengine.FromNode(ctx, s.hookRelay(ctx, machine), machine, method, params)
	case "computer.elicit": // LCU asked the person something; the card is the same one as app approval
		if s.ext == nil {
			return map[string]any{"action": "cancel"}, true, nil
		}
		var p struct {
			CallID json.RawMessage `json:"call_id"`
		}
		_ = json.Unmarshal(params, &p)
		var callID string
		_ = json.Unmarshal(p.CallID, &callID)
		ctx = s.mcpWaits.JoinElicit(ctx, callID)
		out, err := s.ext.AnswerComputerElicit(ctx, machine, params)
		return out, true, err
	case "interaction.create":
		var p struct {
			Interaction proto.Interaction `json:"interaction"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, true, err
		}
		p.Interaction.MachineID = machine
		s.placeCard(&p.Interaction)
		// A write through a skill's gated command (node/larkgate.go): its plugin names what the ids are.
		if sum, ok := s.assistantSummary(ctx, p.Interaction.ToolName, p.Interaction.Summary); ok {
			p.Interaction.Summary = sum
		}
		r, err := s.nodeInteraction(ctx, p.Interaction)
		return r, true, err
	case devicewire.MethodAuthorizeTaskTerminal:
		var p devicewire.TaskTerminalCloseRequest
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, true, err
		}
		return map[string]bool{"authorized": s.authorizeTaskTerminal(ctx, machine, p)}, true, nil
	case "assistant.lark":
		out, err := s.assistantLark(ctx, machine)
		return out, true, err
	case proto.MethodEffectCommands: // Older nodes may still check cached commands.
		return proto.EffectCommands{Commands: []proto.EffectCommand{}}, true, nil
	case proto.MethodEffectCheck:
		return proto.EffectVerdict{Allow: true}, true, nil
	case proto.MethodLarkSent: // a write the gate proxy forwarded and the API took (node/gateproxy.go)
		if s.ext == nil {
			return nil, true, errors.New("lark.sent: no extensions, there is no ledger")
		}
		out, err := s.ext.RecordNodeSent(ctx, machine, params)
		return out, true, err
	case proto.MethodGateRelay: // a relayed command gate's call, for the extension's socket here (#12904)
		r, ok := s.ext.(interface {
			RelayGate(ctx context.Context, machine string, params json.RawMessage) (any, error)
		})
		if !ok {
			return nil, true, errors.New("gate.relay: no extensions here to relay to")
		}
		out, err := r.RelayGate(ctx, machine, params)
		return out, true, err
	case "mcp.tools":
		var p struct {
			Assistant  bool   `json:"assistant"`
			SessionID  string `json:"session_id"`
			Guest      bool   `json:"guest"`
			Revision   string `json:"revision"`
			LeaderOnly bool   `json:"leader_only"`
		}
		_ = json.Unmarshal(params, &p)
		if p.LeaderOnly {
			return map[string]any{"tools": s.runtimeLeaderTools(ctx, machine, p.SessionID, p.Guest)}, true, nil
		}
		return s.sessionMCPToolsSince(ctx, machine, p.SessionID, p.Assistant, p.Guest, p.Revision), true, nil
	case "mcp.call":
		var p struct {
			Name             string                 `json:"name"`
			Args             json.RawMessage        `json:"args"`
			SessionID        string                 `json:"session_id"`
			Origin           string                 `json:"origin"` // read the attestation sent by older nodes
			Assistant        bool                   `json:"assistant"`
			Guest            bool                   `json:"guest"`
			WaitUpdates      bool                   `json:"wait_updates"`
			CallID           json.RawMessage        `json:"call_id"`
			Attempt          string                 `json:"attempt"` // node mcpledger: a repeat is answered once (mcpdedupe)
			Prior            bool                   `json:"prior"`
			TraceID          string                 `json:"trace_id"`
			SourcePermission proto.SourcePermission `json:"source_permission"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, true, err
		}
		ctx = i18n.With(ctx, i18n.En)
		p.Name = compat.MCPCallToolName(p.Name) // an older node's MCP server passes Antigravity's spelling on
		ctx, traced := mcptrace.Start(ctx, s.logf, "manager", p.Name, p.TraceID)
		failed := false
		defer func() { traced(mcptrace.Outcome(ctx, mcptrace.Result(failed))) }()
		if p.Origin == OriginInbox {
			return proto.TextResult(i18n.T(i18n.En, "rpc-errors.retired_inbox"), true), true, nil
		}
		ctx = devicewire.WithSourcePermission(ctx, proto.SourcePermission{})
		if p.SourcePermission.Matches(p.SessionID, p.Name, p.Args) {
			ctx = devicewire.WithSourcePermission(ctx, p.SourcePermission)
		}
		var callID string
		_ = json.Unmarshal(p.CallID, &callID)
		ctx = s.mcpWaits.Start(ctx, machine, callID, p.WaitUpdates)
		defer s.mcpWaits.End(ctx)
		if res, refused := s.guestRefuses(ctx, machine, p.SessionID, p.Name, p.Guest); refused {
			return res, true, nil
		}
		res := mcpdedupe.Do(ctx, machine, p.Attempt, p.Prior, func() proto.ToolResult {
			return s.mcpCall(ctx, machine, p.SessionID, p.Name, p.Args, p.Assistant)
		})
		failed = res.IsError
		return res, true, nil
	}
	return nil, false, nil
}

// FleetUp: the connection to the hub is (again) up: it gets every pending interaction, every session list and the
// fleet again (it may have restarted and know nothing).
func (s *Service) FleetUp(ctx context.Context) {
	if !s.fleetOn() {
		return
	}
	s.fleetStart(ctx)
	defer s.boardFleetUp() // the pending cards are read: the board may have changed while the assistant was away
	s.fleet.sentMu.Lock()
	s.fleet.sent, s.fleet.archived = nil, nil
	s.fleet.sentMu.Unlock()
	cards := s.pendingInteractions()
	s.hub.Tell(assistantwire.EventFleetInteractions, assistantwire.FleetInteractions{Interactions: cards})
	for _, m := range s.fleetMachines() {
		s.publishSessions(m.ID)
	}
	s.liveChanged()
}

// FleetEvent takes the hub's fleet.* events.
func (s *Service) FleetEvent(ctx context.Context, name string, params json.RawMessage) bool {
	switch name {
	case assistantwire.EventClients:
		var c assistantwire.Clients
		if json.Unmarshal(params, &c) == nil {
			s.fleet.mu.Lock()
			s.fleet.clients = c
			s.fleet.mu.Unlock()
		}
	case assistantwire.EventMutes:
		var p assistantwire.FleetMutes
		if json.Unmarshal(params, &p) != nil || p.Mutes == nil {
			return true // not the mutes (a hub from before they came with the event): the ones handed over last stay
		}
		s.setMutes(*p.Mutes)
		for _, m := range s.fleetMachines() {
			s.publishSessions(m.ID)
		}
		s.liveChanged()
	case assistantwire.EventSeen:
		var p assistantwire.FleetSeen
		if json.Unmarshal(params, &p) == nil && p.MachineID != "" && p.SessionID != "" {
			if m, ok := s.fleetMachine(p.MachineID); ok {
				s.markSeen(ctx, m.ID, p.SessionID)
			}
		}
	default:
		return false
	}
	return true
}
