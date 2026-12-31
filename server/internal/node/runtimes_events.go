package node

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/herdr"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/hookengine"
	"github.com/shannon0321/jarvis/server/internal/node/segmentjournal"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func (n *Node) observeHookTurn(ctx context.Context, row proto.Session) {
	if n.lifecycleHooks != nil && !row.Archived && !n.listBlocked(row.SessionID, row.Cwd) {
		n.lifecycleHooks.Observe(ctx, row, func() hookwire.SessionContext { return n.hookSession(row.SessionID, row.Agent, row.Cwd) })
	}
}

// listenRuntimeSocket gives n a runtime socket of its own, at runtimePath, for the connection it serves itself
// (`--stdio` with no resident node: runtimehost.go). A resident node's Nodes share one instead.
func (n *Node) listenRuntimeSocket(ctx context.Context) (*RuntimeHost, error) {
	rh := &RuntimeHost{reg: n.runtimes, path: n.runtimePath(), version: n.Version, logger: n.logger, autoCompanions: n.autoCompanions}
	if rh.reg == nil {
		rh.reg = newRuntimeRegistry()
	}
	if rh.reg.logf == nil && n.logger != nil {
		rh.reg.logf = n.logger.Printf
	}
	if err := rh.Listen(ctx); err != nil {
		return nil, err
	}
	rh.attach(n)
	return rh, nil
}

func (n *Node) runtimePath() string {
	if n.runtimeSock != "" {
		return n.runtimeSock
	}
	return RuntimeSocketPath()
}

// runtimeEvent takes a runtime's push for the hub (its list is the host's: RuntimeHost.event).
func (n *Node) runtimeEvent(h *runtimeConn, event string, params json.RawMessage) {
	h.mu.Lock()
	ready := h.ready
	h.mu.Unlock()
	if !ready {
		return // hello first
	}
	var about struct {
		Cursor    int64  `json:"turn_cursor"`
		SessionID string `json:"session_id"`
	}
	if event != "session.items" && json.Unmarshal(params, &about) == nil && about.SessionID != "" && n.runtimeSessionBlocked(about.SessionID, "") {
		return // a blocked Agent folder (agentdirs.go): nothing of it is sent
	}
	switch event {
	case proto.EventStartPhase:
		var p proto.StartPhaseEvent
		if json.Unmarshal(params, &p) == nil && p.Valid() && n.starts.phase(p) {
			n.notifySessionsSoon()
		}
	case "usage.report":
		n.runtimeUsageReport(h, params, time.Now())
	case "usage.windows":
		n.runtimeUsageWindows(h, params, time.Now())
	case proto.EventModeSet:
		var e proto.ModeSetEvent
		if json.Unmarshal(params, &e) == nil && n.runtimes.owns(h, e.SessionID) && n.peer != nil {
			n.tell(&h.out, proto.EventModeSet, params, nil)
		}
	case "session.items":
		var p conversationlog.RelayPage
		if json.Unmarshal(params, &p) != nil || !n.runtimes.owns(h, p.SessionID) || n.runtimeSessionBlocked(p.SessionID, "") {
			return
		}
		if h.agyOf(p.SessionID).Conversation != "" || n.runtimeTranscript(p.SessionID) != "" {
			return // its items are the transcript's, which the node pushes itself (runtimetranscript.go)
		}
		n.flushRuntimeText(p.SessionID)
		last := 0
		if p.ToSeq != nil {
			last = *p.ToSeq
		}
		if len(p.Items) > 0 {
			last = max(last, p.Items[len(p.Items)-1].Seq)
		}
		n.runtimes.pushed(p.SessionID, last, p.History, p.FromSeq != nil && *p.FromSeq == 0)
		if n.peer == nil {
			return
		}
		if n.echoes.known(p.SessionID) || n.ttft.has(p.SessionID) {
			if rows, changed := n.runtimeItems(p.SessionID, p.Values(), true); changed {
				p.SetItems(rows)
				n.tell(&h.out, "session.items", p, nil)
				return
			}
		}
		n.tell(&h.out, "session.items", params, nil)
	case "session.delta":
		var p proto.SessionTextDelta
		if json.Unmarshal(params, &p) != nil || !n.runtimes.owns(h, p.SessionID) {
			return
		}
		if p.Text != "" {
			n.ttft.firstToken(p.SessionID, time.Now(), "")
		}
		if n.peer == nil {
			return
		}
		n.deltaMu.Lock()
		n.deltaWindows.Push(&n.deltaMu, p, func() {
			if n.runtimes.owns(h, p.SessionID) && !n.textMissed(p.Text) {
				runtimeadapter.ForwardText(&n.deltaBases, func(event string, params any) error {
					n.tell(&h.out, event, params, nil)
					return nil
				}, n.streamText.Load(), p, params)
			}
		})
		n.deltaMu.Unlock()
	case assistantwire.SegmentInputOutcome:
		var outcome assistantwire.InputOutcome
		if json.Unmarshal(params, &outcome) == nil && outcome.Dispatch != "" && outcome.Client != "" && n.runtimes.owns(h, outcome.Session) {
			n.segmentOutcome(segmentjournal.Operation{Session: outcome.Session, Client: outcome.Client, Dispatch: outcome.Dispatch}, outcome.Cancelled)
		}
	case proto.EventTurnStarted, proto.EventTurnEnded:
		n.flushRuntimeText(about.SessionID)
		// The negotiated Manager commits terminal events from runtime.sessions.
		// Never race that path with an unacknowledged live copy.
		if event == proto.EventTurnEnded && about.Cursor > 0 && n.turnReceipts.Load() {
			return
		}
		if n.peer != nil && n.streamText.Load() && n.runtimes.owns(h, about.SessionID) {
			n.tell(&h.out, event, params, nil)
		}
	case "interaction.cancel":
		if n.peer != nil {
			n.tell(&h.out, "interaction.cancel", params, nil)
		}
	}
}

func (n *Node) flushRuntimeText(id string) {
	n.deltaMu.Lock()
	n.deltaWindows.Flush(id)
	n.deltaMu.Unlock()
}

var paneIDRe = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// validPane: a pane id a runtime may name (herdr's "w1:p1", a named session's "@<session>:w1:p1": herdr.QualifyID),
// nothing that could mean something else.
func validPane(p string) bool {
	_, bare := herdr.SplitID(p)
	return paneIDRe.MatchString(bare)
}

func normalizeRuntimeSessions(h *runtimeConn, list []proto.Session) []proto.Session {
	h.mu.Lock()
	threads := h.codexThreads
	h.mu.Unlock()
	return normalizeRuntimeRows(h, list, threads)
}

func normalizeRuntimeRows(h *runtimeConn, list []proto.Session, threads map[string]string) []proto.Session {
	h.mu.Lock()
	profile := runtimeadapter.Profile{Runtime: h.hello.Runtime, Agent: h.hello.Agent, Label: h.hello.Name, Daemon: h.daemon != "", Builtin: h.builtin != "",
		ConnectedAt: h.connectedAt, AgyRuntime: agyRuntimeID, SubagentSeparator: subagentSep,
		ValidID: runtimeIDRe.MatchString, ValidPane: validPane, AgyStopped: runtimeOffline, Now: time.Now}
	c := h.hello.Caps
	if h.builtin == "codex" {
		profile.CodexThreads = threads
	}
	profile.Caps = runtimeadapter.Capabilities{Send: c.Send, Steer: c.Steer, Interrupt: c.Interrupt, Modes: c.Modes, Model: c.Model,
		Close: c.Close, Rename: c.Rename, Rewind: c.Rewind, Fork: c.Fork, QueueEdit: c.QueueEdit, QueueSendNow: c.QueueSendNow, ChildSessionRefs: c.ChildSessionRefs}
	h.mu.Unlock()
	rows, panes := profile.Normalize(list)
	h.mu.Lock()
	if h.panes == nil {
		h.panes = map[string]string{}
	}
	for id, pane := range panes {
		h.panes[id] = pane
	}
	h.mu.Unlock()
	return rows
}

// runtimeWatch asks a runtime to push a session's new items, from since on; for a session whose conversation is a
// transcript here (transcript: true), only its live text. The caller owns the registered attempt and handles an error;
// success leaves its registration untouched.
func (n *Node) runtimeWatch(h *runtimeConn, id string, since int) error {
	ctx, cancel := context.WithTimeout(context.Background(), runtimeCallTimeout)
	defer cancel()
	params := map[string]any{"session_id": id, "since_seq": since}
	n.runtimes.mu.Lock()
	history := n.runtimes.lastHistory[id]
	n.runtimes.mu.Unlock()
	if history != "" {
		params["history"] = history
	}
	if h.agyOf(id).Conversation != "" {
		if parent := n.runtimes.watchParent(id); parent != nil {
			n.watchAgy(parent, id, since, history)
		}
		params["since_seq"], params["transcript"] = 0, true
	} else if n.runtimeTranscript(id) != "" {
		params["since_seq"], params["transcript"] = 0, true
	}
	if err := h.peer.Call(ctx, "session.watch", params, nil); err != nil {
		n.logger.Printf("runtime %s: watch %s: %v", h.id(), id, err)
		return err
	}
	return nil
}

// runtimeAsk forwards a runtime's question / plan / permission to the phone and returns the answer; {dismiss: true}
// when nobody answered (expired, handed back to the computer, no hub). A hub link that drops under a resumable
// interaction (one with an id the runtime chose or a tool call id) answers with code node_gone: the runtime asks the
// next node with the same id.
func (n *Node) runtimeAsk(ctx context.Context, h *runtimeConn, params json.RawMessage) (any, error) {
	var p struct {
		Interaction proto.Interaction `json:"interaction"`
		// TimeoutSeconds: how long the runtime waits at most (default: the hook timeout).
		TimeoutSeconds int `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, fmt.Errorf("bad interaction: %w", err)
	}
	ix := p.Interaction
	switch ix.Kind {
	case proto.IxQuestion, proto.IxPlan, proto.IxPermission, proto.IxElicitation:
	default:
		return nil, fmt.Errorf("unsupported interaction kind %q", ix.Kind)
	}
	if !n.runtimes.owns(h, ix.SessionID) {
		return nil, fmt.Errorf("session %s is not listed by this runtime", ix.SessionID)
	}
	if n.runtimeSessionBlocked(ix.SessionID, ix.Cwd) {
		return proto.Resolution{Dismiss: true}, nil // a blocked Agent folder (agentdirs.go): handed back to the computer
	}
	rt := h.id()
	// An id the runtime chose is the same when it asks again: the runtime SDK asks the next node with the same card
	// after a hub link drop or a node restart (its interactionId helper derives it from the tool call).
	ownID := ix.ID != "" && runtimeIDRe.MatchString(ix.ID)
	if !ownID {
		key := ix.ToolUseID
		if key == "" {
			key = identity.NewUUID()
		}
		sum := sha256.Sum256([]byte(rt + "\x00" + ix.SessionID + "\x00" + ix.Kind + "\x00" + key))
		ix.ID = "ix_" + hex.EncodeToString(sum[:])[:16]
	}
	h.mu.Lock()
	agent, label, keepAlways := h.hello.Agent, h.hello.Name, h.hello.Caps.KeepAlways
	h.mu.Unlock()
	if agent == "" {
		agent = rt
	}
	if label == "" {
		label = rt
	}
	// A runtime running several agents (Paseo: Claude Code and others) says which one each session runs: the card is
	// that agent's, and called by the name its row gives it whenever it gives one. Paseo's other providers (Grok, Kimi,
	// Cursor…) all run under Paseo's own id, each named by its provider's label: the card and its push say "Grok", not
	// the runtime's "Paseo" (#8142).
	if s, ok := h.row(ix.SessionID); ok {
		ix.Cwd = identity.CardCwd(s.Cwd, ix.Cwd)
		ix.SessionTitle = firstNonEmpty(ix.SessionTitle, s.Title)
		if s.Agent != "" && s.Agent != agent {
			agent = s.Agent
		}
		if s.AgentLabel != "" {
			label = s.AgentLabel
		}
	}
	if agent == "claude" {
		ix.Agent, ix.AgentLabel = "", ""
	} else {
		ix.Agent, ix.AgentLabel = agent, label
	}
	now := time.Now().UTC()
	ix.MachineID, ix.Screen, ix.Dialog, ix.Secret = "", "", nil, false
	// Runtimes name their own choice. Only keep_always requests a Manager grant
	// for the whole tool. Never accept a runtime's storage keys or widen its rule.
	ix.AlwaysKeys = nil
	if ix.Kind == proto.IxPermission {
		offered := !ix.RefusesAlways() && strings.TrimSpace(ix.AlwaysLabel) != ""
		ix.AlwaysScope = proto.AlwaysNone
		switch {
		case offered && !keepAlways:
			ix.AlwaysScope = proto.AlwaysNamed
		case offered && strings.TrimSpace(ix.ToolName) != "" && len(ix.Fields) == 0 && !runtimeInSpace(h, ix):
			ix.AlwaysKeys = []string{"runtime:" + rt + ":tool:" + ix.ToolName}
			ix.AlwaysScope = proto.AlwaysTool
		default:
			ix.AlwaysLabel = "" // Older managers only understand the label and keys.
		}
	}
	ix.CreatedAt = now
	timeout := nodeclient.HookTimeout
	if p.TimeoutSeconds > 0 && time.Duration(p.TimeoutSeconds)*time.Second < timeout {
		timeout = time.Duration(p.TimeoutSeconds) * time.Second
	}
	ix.ExpiresAt = now.Add(timeout)
	if why, refused, err := n.interactionHooks(ctx, &ix, agent); err != nil {
		return nil, err
	} else if refused {
		return proto.Resolution{Dismiss: true, Message: why}, nil
	}
	// Its id is the same when the runtime asks again through the next node: one the runtime chose, or one made from
	// its tool call. The hub then keeps the card through a hub link drop, and the drop answers node_gone (askOnce), not
	// a dismiss: a dismiss reached the runtime before it heard the hub was gone (detach), and the Paseo bridge took a
	// Codex or ACP card, which has no tool call id, for one the user handed back (#8128).
	ix.Resumable = ownID || ix.ToolUseID != ""
	res, ok, err := n.ask(ctx, ix)
	if errors.Is(err, errNodeGone) {
		return nil, &rpc.Error{Message: "node going away", Code: "node_gone"}
	}
	if err != nil {
		return nil, err
	}
	res.Dismiss = !ok
	if ix.RefusesAlways() {
		res.Always = false
	}
	return res, nil
}

// runtimeInSpace: the card's session is in a space (its cwd or the row's), where every write is confirmed.
// A directory inside the space counts: a tool's `cd` may have left either there
// (identity.InSpace, #2368).
func runtimeInSpace(h *runtimeConn, ix proto.Interaction) bool {
	if identity.InSpace(ix.Cwd) {
		return true
	}
	s, ok := h.row(ix.SessionID)
	return ok && (s.Space != "" || identity.InSpace(s.Cwd))
}

func runtimeOffline(status string) bool {
	return status == proto.StatusOffline || status == proto.StatusInterrupted
}

// interactionHooks puts a card about to be raised to the InteractionRequested rules: refused with why, or sent where an
// asking rule names.
func (n *Node) interactionHooks(ctx context.Context, ix *proto.Interaction, agent string) (why string, refused bool, err error) {
	ix.HookRoute = ""
	if n.lifecycleHooks == nil {
		return "", false, nil
	}
	in := hookwire.Invocation{InvocationID: ix.ID, Event: hookwire.InteractionRequested, Session: n.hookSession(ix.SessionID, agent, ix.Cwd)}
	in.Payload, _ = json.Marshal(hookengine.Tool(ix.ToolName, ix.ToolUseID, ix.ToolInput, nil))
	result, err := n.evaluateLifecycle(ctx, in, nil)
	if err != nil {
		return "", false, err
	}
	switch result.Action {
	case hookwire.Deny:
		return cmp.Or(result.Reason, result.RuleID), true, nil
	case hookwire.AskOwner, hookwire.AskSupervisor:
		ix.HookRoute, ix.AlwaysLabel, ix.AlwaysKeys = string(result.Action), "", nil
	}
	return "", false, nil
}
