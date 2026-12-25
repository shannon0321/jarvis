package node

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/launchkey"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A local runtime can give its provider process a narrowly scoped MCP ticket.
// Providers discover tools during startup. Calls require a session owned by
// the runtime that issued the ticket.
func (rh *RuntimeHost) runtimeMCPToken(h *runtimeConn, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"session_id"`
	}
	if h.isDaemon() || h.id() == "" || json.Unmarshal(params, &p) != nil || !runtimeIDRe.MatchString(p.SessionID) {
		return nil, errors.New("session tools require a local runtime and a session ID")
	}
	token, err := signRuntimeTools(h, p.SessionID)
	if err != nil {
		return nil, errors.New("session tool authorization is unavailable")
	}
	return map[string]string{"token": token}, nil
}

var toolTicketGeneration = identity.NewUUID()

func signRuntimeTools(h *runtimeConn, sessionID string) (string, error) {
	key, err := launchkey.Read(nodeclient.LaunchKeyPath())
	if err != nil {
		return "", err
	}
	gen := toolTicketGeneration + "/" + strconv.Itoa(h.serial)
	if r := h.runnerRecord(); r != nil {
		gen = "runner/" + r.Instance // a runner's tickets hold across this host's restarts, its sessions with them
	}
	return sessiontools.Sign(key, h.id(), sessionID, gen+"/"+h.catalogEpoch.Key(sessionID)), nil
}

func (n *Node) syncSupervisorWake(ctx context.Context, h *runtimeConn, id string, epoch *int) error {
	if epoch == nil {
		return nil
	}
	req := assistantwire.PrepareToolsRequest{SessionID: id, Role: assistantwire.ManagedRoleLeader, Epoch: *epoch}
	return sessiontools.SyncWake(ctx, h.peer, n.peer, req, n.guestOf(id) != nil, h.toolPreparation(), &h.catalogEpoch)
}

func (n *Node) scopedRuntimeMCP(ctx context.Context, req sockRequest, forward func(string, bool, bool, *runtimeConn) proto.ToolResult) any {
	list := req.Kind == "mcp.tools"
	ticket := req.SessionToolTicket
	runtimeID, _, ok := strings.Cut(ticket, ":")
	if !ok || !runtimeIDRe.MatchString(runtimeID) || !runtimeIDRe.MatchString(req.SessionID) {
		return sessiontools.OwnerUnavailable(list)
	}
	if n.runtimes == nil {
		return sessiontools.NotTheOwner(list)
	}
	n.runtimes.mu.Lock()
	h := n.runtimes.byRuntime(runtimeID)
	n.runtimes.mu.Unlock()
	owner, _, known := n.runtimes.belongs(req.SessionID)
	// A verified draining runner still owns its active sessions and their ticket epochs.
	if owner != nil && owner.runnerKind() == runtimeID {
		h = owner
	}
	if h == nil || n.peer == nil || h.isDaemon() || owner != h && (known || !list) {
		return sessiontools.NotTheOwner(list)
	}
	expected, err := signRuntimeTools(h, req.SessionID)
	if err != nil || !sessiontools.Match(expected, ticket) {
		return sessiontools.NotTheOwner(list)
	}
	guest := req.Guest || n.guestOf(req.SessionID) != nil
	h.mu.Lock()
	builtin := h.builtinAgy
	h.mu.Unlock()
	assistant := owner == h && (builtin || builtinStructuredKind(h.builtin) && h.assistant()) && n.isAssistantSession(req.SessionID)
	if list {
		caps := h.toolPreparation()
		session := sessiontools.DiscoveryID(req.SessionID, owner == h, caps)
		params := sessiontools.DiscoveryParams(req.Input, session, assistant, guest)
		params["prepared_catalog"] = caps.SupportsManagedRole(assistantwire.ManagedRoleLeader)
		snapshot := sessiontools.List(ctx, n.peer, session, assistant && !guest, params)
		if snapshot.Assistant != nil && *snapshot.Assistant && !snapshot.Unchanged {
			snapshot.Tools = append(snapshot.Tools, n.gateTools()...)
		}
		return snapshot
	}
	if assistant && !guest {
		if g := n.gateTool(req.Name); g != nil {
			return n.assistantGateTool(ctx, g, req.SessionID, req.Args)
		}
	}
	return forward(req.SessionID, assistant, guest, h)
}
