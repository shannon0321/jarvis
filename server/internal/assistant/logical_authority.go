package assistant

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type logicalAuthenticatedKey struct{}
type logicalAuthenticated struct {
	Machine, Session, PhysicalMachine, PhysicalSession string
	Epoch                                              int64
	Lease                                              *atomic.Bool
}

func (s *Service) checkLogicalEpoch(ctx context.Context, c *managerstore.LogicalConversation, machine, session string) error {
	active, ok := c.Active()
	if !ok || !s.physicalSameMachine(active.MachineID, machine) || active.SessionID != session {
		return logicalRefusal(ctx, "retired")
	}
	if c.Switch != nil && c.Switch.Phase != "active" {
		return logicalRefusal(ctx, "busy")
	}
	return nil
}

func (s *Service) Tool(ctx context.Context, call ToolCall) proto.ToolResult {
	ctx = asToolCall(ctx) // a model waits on it: its node calls are bounded (tool_node_wait.go)
	if caller, ok := ctx.Value(logicalAuthenticatedKey{}).(logicalAuthenticated); ok && caller.Machine == call.MachineID && caller.Session == call.SessionID {
		if caller.Lease != nil && caller.Lease.Load() {
			return s.tool(ctx, call)
		}
		call.MachineID, call.SessionID = caller.PhysicalMachine, caller.PhysicalSession
	}
	machine, session, c, err := s.logicalCaller(ctx, call.MachineID, call.SessionID)
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	if c == nil {
		return s.tool(ctx, call)
	}
	st := s.store().(logicalConversationStore)
	var verified logicalAuthenticated
	err = st.WithConversationEpoch(ctx, machine, session, c.Epoch, func(current *managerstore.LogicalConversation) error {
		if err := s.checkLogicalEpoch(ctx, current, call.MachineID, call.SessionID); err != nil {
			return err
		}
		verified = logicalAuthenticated{machine, session, call.MachineID, call.SessionID, current.Epoch, nil}
		return nil
	})
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	call.MachineID, call.SessionID = machine, session
	return s.tool(context.WithValue(ctx, logicalAuthenticatedKey{}, verified), call)
}

type logicalNodeHandler func(context.Context, string, string, json.RawMessage) (any, bool, error)

type logicalInteractionStore interface {
	ReserveConversationInteraction(context.Context, proto.Interaction, string, string, string, string, int64) error
	ConversationInteraction(context.Context, string) (*managerstore.ConversationInteractionRoute, error)
	FinishConversationInteraction(context.Context, string) error
}

func (s *Service) logicalNodeRequest(ctx context.Context, machine, method string, raw json.RawMessage, next logicalNodeHandler) (any, bool, error) {
	var request struct {
		SessionID string         `json:"session_id"`
		Other     jsontext.Value `json:",embed"`
	}
	var call toolreg.NodeCall
	var card struct {
		Interaction struct {
			proto.Interaction
			Other jsontext.Value `json:",embed"`
		} `json:"interaction"`
		Other jsontext.Value `json:",embed"`
	}
	ix := &card.Interaction.Interaction
	var envelope any = &request
	source := &request.SessionID
	switch method {
	case "mcp.call":
		envelope, source = &call, &call.SessionID
	case "interaction.create":
		envelope, source = &card, &ix.SessionID
	}
	if err := jsonv2.Unmarshal(raw, envelope, json.DefaultOptionsV1()); err != nil {
		if method == "mcp.call" || method == "interaction.create" {
			return nil, true, err
		}
		return next(ctx, machine, method, raw)
	}
	session := *source
	if session == "" {
		return next(ctx, machine, method, raw)
	}
	if method == "mcp.call" && !s.isWorkMachine(machine) && s.conversationAvailable(ctx, machine, session) == nil {
		session = call.ResolveCaller(func() (string, bool) {
			row, ok := s.agents.CallerSession(ctx, agents.Ref{Machine: s.canonical(machine), Session: session})
			return row.SessionID, ok
		})
	}
	rootMachine, rootSession, c, err := s.logicalCaller(ctx, machine, session)
	if err != nil {
		return nil, true, err
	}
	if c == nil {
		if method == "mcp.call" && session != call.SessionID {
			call.Rebind(session)
			raw, err = jsonv2.Marshal(&call, json.DefaultOptionsV1())
			if err != nil {
				return nil, true, err
			}
		}
		return next(ctx, machine, method, raw)
	}
	var verified logicalAuthenticated
	st := s.store().(logicalConversationStore)
	err = st.WithConversationEpoch(ctx, rootMachine, rootSession, c.Epoch, func(current *managerstore.LogicalConversation) error {
		if err := s.checkLogicalEpoch(ctx, current, machine, session); err != nil {
			return err
		}
		verified = logicalAuthenticated{rootMachine, rootSession, machine, session, current.Epoch, nil}
		return nil
	})
	if err != nil {
		return nil, true, err
	}
	switch method {
	case "interaction.create":
		if reservedCard(*ix) {
			return nil, true, errReservedCard
		}
		if routes, ok := s.store().(logicalInteractionStore); ok {
			if err := routes.ReserveConversationInteraction(ctx, *ix, rootMachine, rootSession, machine, session, verified.Epoch); err != nil {
				return nil, true, err
			}
		}
		ix.MachineID, ix.SessionID = rootMachine, rootSession
	case "mcp.call":
		call.Rebind(rootSession)
	default:
		request.SessionID = rootSession
	}
	projected, err := jsonv2.Marshal(envelope, json.DefaultOptionsV1())
	if err != nil {
		return nil, true, err
	}
	lease := &atomic.Bool{}
	lease.Store(true)
	defer lease.Store(false)
	verified.Lease = lease
	out, handled, err := next(context.WithValue(ctx, logicalAuthenticatedKey{}, verified), rootMachine, method, projected)
	if err == nil && method == "interaction.create" {
		err = st.WithConversationEpoch(ctx, rootMachine, rootSession, verified.Epoch, func(current *managerstore.LogicalConversation) error {
			return s.checkLogicalEpoch(ctx, current, machine, session)
		})
		if err != nil {
			out = nil
		}
	}
	if method == "interaction.create" {
		if routes, ok := s.store().(logicalInteractionStore); ok {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = routes.FinishConversationInteraction(cleanup, ix.ID)
		}
	}
	return out, handled || err != nil, err
}

func (s *Service) logicalInteractionAnswer(ctx context.Context, id string, r proto.Resolution, next func() error) error {
	routes, ok := s.store().(logicalInteractionStore)
	if !ok {
		return next()
	}
	lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	route, err := routes.ConversationInteraction(lookup, id)
	cancel()
	if err != nil {
		return err
	}
	if route == nil {
		return next()
	}
	st := s.store().(logicalConversationStore)
	err = st.WithConversationEpoch(ctx, route.MachineID, route.SessionID, route.Epoch, func(c *managerstore.LogicalConversation) error {
		return s.checkLogicalEpoch(ctx, c, route.PhysicalMachine, route.PhysicalSession)
	})
	if err != nil {
		return err
	}
	return next()
}

func (s *Service) NodeAnswer(ctx context.Context, machine, method string, params json.RawMessage) (any, bool, error) {
	return s.logicalNodeRequest(ctx, machine, method, params, s.nodeAnswer)
}

func (s *Service) NodeRequest(ctx context.Context, machine, method string, params json.RawMessage) (any, bool, error) {
	return s.logicalNodeRequest(ctx, machine, method, params, s.nodeRequest)
}

// Publication occurs after the ordinary card pipeline has validated and cleaned
// node input, expiry, Always policy and privacy. A route-only reservation is not
// an approval: if a switch wins before publication, no actionable card appears.
func (s *Service) logicalPublishInteraction(ctx context.Context, ix proto.Interaction) (bool, error) {
	caller, authenticated := ctx.Value(logicalAuthenticatedKey{}).(logicalAuthenticated)
	if !authenticated || caller.Machine != ix.MachineID || caller.Session != ix.SessionID {
		// Ordinary and manager-owned cards keep their existing lifetime,
		// including owner proposals whose caller has already disconnected.
		return false, nil
	}
	routes, ok := s.store().(logicalInteractionStore)
	if !ok {
		return false, nil
	}
	route, err := routes.ConversationInteraction(ctx, ix.ID)
	if err != nil || route == nil {
		return false, err
	}
	if !s.physicalSameMachine(caller.PhysicalMachine, route.PhysicalMachine) || caller.PhysicalSession != route.PhysicalSession || caller.Epoch != route.Epoch {
		return false, logicalRefusal(ctx, "retired")
	}
	st := s.store().(logicalConversationStore)
	cards, ok := s.store().(interface {
		InteractionOutcome(context.Context, string) (string, *proto.Resolution, error)
		InsertInteraction(context.Context, proto.Interaction) error
	})
	if !ok {
		return false, logicalRefusal(ctx, "unavailable")
	}
	fresh := false
	err = st.WithConversationEpoch(ctx, route.MachineID, route.SessionID, route.Epoch, func(c *managerstore.LogicalConversation) error {
		a, ok := c.Active()
		if !ok || !s.physicalSameMachine(a.MachineID, route.PhysicalMachine) || a.SessionID != route.PhysicalSession || ix.MachineID != route.MachineID || ix.SessionID != route.SessionID {
			return logicalRefusal(ctx, "retired")
		}
		if c.Switch != nil && c.Switch.Phase != "active" {
			return logicalRefusal(ctx, "busy")
		}
		status, _, err := cards.InteractionOutcome(ctx, ix.ID)
		if err != nil {
			return err
		}
		fresh = status == ""
		return cards.InsertInteraction(ctx, ix)
	})
	return fresh, err
}
