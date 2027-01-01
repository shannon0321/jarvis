package node

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/segmentjournal"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type segmentStarts struct {
	mu   sync.Mutex
	seen map[string]bool
}

// A retired segment keeps its transcript and may be restored after a rejected
// cutover. Its runtime owns the quiet boundary at which the process can exit.
func (n *Node) closeRetiredRuntimeSegment(ctx context.Context, id string) error {
	unlock := n.typing.lock(id)
	defer unlock()
	if st, _ := n.state.Get(id); !st.SegmentRetired {
		return refusal(assistantwire.CodeConversationBusy, i18n.T(i18n.From(ctx), "assistant-conversation_segments.busy"), nil)
	}
	h, err := n.runtimeFor(ctx, "session.close", id)
	if err != nil {
		return err
	}
	if h == nil || !h.builtinAgy {
		return errRuntimeAway(agyAgent)
	}
	_, err = runtimePeerCall(ctx, h, "session.close", map[string]any{"session_id": id, "only_idle": true})
	return err
}

// A positive persisted receipt can reconcile a lost manager reply. Absence is
// deliberately unknown after a node restart: it never authorizes a second start.
func (n *Node) segmentReceipt(operation string) (string, bool) {

	for id, st := range n.state.Records {
		if st.SegmentOperation == operation {
			return id, true
		}
	}
	return "", false
}

type segmentApplicationKey struct{}

// A dispatched attempt owns one physical call. Only its durable grant can
// cross this boundary, including after a connection or process replacement.
func (n *Node) handleSegmentDispatch(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var op segmentjournal.Operation
	if err := json.Unmarshal(raw, &op); err != nil {
		return nil, err
	}
	if op.Dispatch == "" {
		return n.handleMethod(ctx, method, raw)
	}
	if (method == "assistant.segment.prepare") != (op.Start != "") {
		return nil, errors.New("invalid segment dispatch")
	}
	won, err := op.Begin(n.dir)
	if err != nil {
		return nil, err
	}
	if !won {
		receipt, err := op.Reconcile(n.dir)
		if err != nil {
			return nil, err
		}
		switch {
		case receipt.Prepared:
			return receipt, nil
		case receipt.Accepted:
			return map[string]any{"ok": true, "session_id": op.Session, "queued": !receipt.Applied}, nil
		case receipt.Cancelled:
			return nil, refusal("input_cancelled", "", nil)
		case receipt.Refused:
			return nil, refusal(receipt.Code, "", nil)
		case receipt.Undispatched:
			return nil, refusal(assistantwire.CodeConversationBusy, "", nil)
		}
		return nil, &rpc.Error{Code: assistantwire.CodeDeliveryUnknown}
	}
	if op.Start == "" {
		ctx = context.WithValue(ctx, segmentApplicationKey{}, op)
	}
	var queued bool
	result, callErr := n.handleMethod(withSendQueued(ctx, &queued), method, raw)
	var receipt assistantwire.SegmentReceipt
	if callErr != nil {
		var wire *rpc.Error
		if errors.As(callErr, &wire) && deliveredOf(wire) == deliveredNone {
			receipt.Refused, receipt.Code = true, wire.Code
		}
	} else if op.Start != "" {
		data, _ := json.Marshal(result)
		if err := json.Unmarshal(data, &receipt); err != nil {
			return nil, err
		}
	} else {
		reply, _ := result.(map[string]any)
		if queued && reply != nil {
			reply["queued"] = true
		}
		data, _ := json.Marshal(result)
		receipt.Accepted, receipt.Applied = assistantwire.SegmentInputResult(data)
	}
	if err := op.Finish(n.dir, receipt); err != nil {
		return nil, err
	}
	return result, callErr
}

func (n *Node) assistantSegment(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p map[string]any
	if json.Unmarshal(raw, &p) != nil {
		return nil, errors.New("invalid segment parameters")
	}
	if method == "assistant.segment.retire" || method == "assistant.segment.restore" {
		id, _ := p["session_id"].(string)
		unlock, ok := n.typing.tryLock(id)
		if !ok {
			return nil, refusal(assistantwire.CodeConversationBusy, i18n.T(i18n.From(ctx), "assistant-conversation_segments.busy"), nil)
		}
		defer unlock()
		life, ok := n.assistantLife.tryLock(id)
		if !ok {
			return nil, refusal(assistantwire.CodeConversationBusy, i18n.T(i18n.From(ctx), "assistant-conversation_segments.busy"), nil)
		}
		defer life()
		retired := method == "assistant.segment.retire"
		if retired {
			n.mu.Lock()
			process := n.procs[id]
			n.mu.Unlock()
			if process != nil {
				process.mu.Lock()
				busy := process.busy || process.compacting || process.inventory.HasTasks()
				process.mu.Unlock()
				if busy {
					return nil, refusal(assistantwire.CodeConversationBusy, i18n.T(i18n.From(ctx), "assistant-conversation_segments.busy"), nil)
				}
			}
			if h, _, _ := n.runtimes.belongs(id); h != nil {
				status := n.runtimeStatus(h, id)
				if status == proto.StatusWorking || status == proto.StatusBlocked {
					return nil, refusal(assistantwire.CodeConversationBusy, i18n.T(i18n.From(ctx), "assistant-conversation_segments.busy"), nil)
				}
			}
			n.cancelAssistantRecovery(id)
		}
		n.state.Update(id, func(st *sessions.Record) bool { st.SegmentRetired = retired; return true })
		return map[string]bool{"ok": true}, nil
	}
	if method == "assistant.segment.input" || method == "assistant.segment.receipt" {
		var op segmentjournal.Operation
		if err := json.Unmarshal(raw, &op); err != nil {
			return nil, err
		}
		if op.Reserve {
			native, _ := p["require_native"].(bool)
			if !native {
				return op.Grant(n.dir)
			}
			if h, _, known := n.runtimes.belongs(op.Session); known {
				if h == nil {
					return nil, refusal(assistantwire.CodeConversationBusy, "", nil)
				}
				h.mu.Lock()
				outcomes := h.hello.Caps.SegmentOutcomes
				h.mu.Unlock()
				if !outcomes {
					return nil, refusal(proto.CodeNodeOutdated, i18n.T(i18n.From(ctx), "rpc-errors.node_outdated"), nil)
				}
			}
			grant, err := op.Grant(n.dir)
			if err != nil {
				return nil, err
			}
			op.Dispatch = grant.DispatchID
			if err := op.RequireNative(n.dir); err != nil {
				return nil, err
			}
			grant.SessionID = op.Session
			return grant, nil
		}
		if op.Dispatch != "" {
			if method == "assistant.segment.input" {
				n.mu.Lock()
				proc := n.procs[op.Session]
				n.mu.Unlock()
				if proc != nil && proc.cx != nil {
					if err := proc.cx.persistApplication(n.dir, op); err != nil {
						return nil, err
					}
				}
			}
			receipt, err := op.Reconcile(n.dir)
			if err != nil || receipt.DispatchID != "" || receipt.Cancelled || receipt.Refused || receipt.Undispatched || receipt.Applied || receipt.Prepared {
				return receipt, err
			}
			if method == "assistant.segment.input" {
				if n.sessionEchoStatus(ctx, op.Session, op.Client).State == proto.EchoSeen {
					receipt.Accepted, receipt.Applied = true, true
				}
			} else if id, ok := n.segmentReceipt(op.Start); ok {
				receipt.SessionID, receipt.Prepared = id, true
			}
			return receipt, nil
		}
	}
	if method == "assistant.segment.input" {
		id, _ := p["session_id"].(string)
		client, _ := p["client_msg_id"].(string)
		accepted := false
		n.echoes.mu.Lock()
		for _, r := range n.echoes.recs[id] {
			if r.ClientMsgID == client && r.Line != "" {
				accepted = true
				break
			}
		}
		n.echoes.mu.Unlock()
		return map[string]bool{"accepted": accepted, "applied": accepted}, nil
	}
	operation, _ := p["operation_id"].(string)
	launcher, _ := p["launcher"].(string)
	if method == "assistant.segment.check" {
		agent := ""
		runtime := n.assistantRuntime(launcher)
		if runtime == nil {
			switch {
			case launcher == "claude" || launcher == "codex":
				agent = launcher
			default:
				if provider, known := n.managedLauncher(launcher); known {
					agent = provider.AgentType()
				} else if !proto.IsExternalLauncher(launcher) {
					agent = n.launcherProbeCached(ctx, launcher).Agent
				} else {
					var err error
					agent, err = n.assistantAgent(ctx, launcher)
					if err != nil {
						return nil, err
					}
				}
			}
		}
		engine := proto.AssistantExecutionIdentity(agent, "", "", launcher)
		registered := agent == "claude" || agent == "codex"
		if h := runtime; h != nil {
			registered = true
			h.mu.Lock()
			agent = h.hello.Agent
			if agent == "" {
				agent = h.hello.Runtime
			}
			for _, l := range h.hello.Launchers {
				if l.Name == launcher && l.Agent != "" {
					agent = l.Agent
					break
				}
			}
			engine = proto.AssistantExecutionIdentity(agent, proto.SourceRuntime, h.hello.Runtime, launcher)
			h.mu.Unlock()
		}
		if engine == "" || !registered {
			return nil, refusal("unknown_engine", i18n.T(i18n.From(ctx), "assistant-conversation_segments.unknown_engine"), nil)
		}
		return map[string]any{"engine": engine, "registered": registered, "prepare": true}, nil
	}
	if operation == "" || len(operation) > 128 {
		return nil, errors.New("invalid segment operation")
	}
	if id, ok := n.segmentReceipt(operation); ok {
		return map[string]any{"session_id": id, "prepared": true}, nil
	}
	if method == "assistant.segment.receipt" {
		return map[string]any{"unknown": true}, nil
	}
	n.segmentStarts.mu.Lock()
	if n.segmentStarts.seen == nil {
		n.segmentStarts.seen = map[string]bool{}
	}
	if n.segmentStarts.seen[operation] {
		n.segmentStarts.mu.Unlock()
		return map[string]any{"unknown": true}, nil
	}
	n.segmentStarts.seen[operation] = true
	n.segmentStarts.mu.Unlock()
	// The preparation API accepts no input.
	for _, key := range []string{"text", "prompt", "images", "session_id", "new_session_id", "client_msg_id"} {
		delete(p, key)
	}
	delete(p, "operation_id")
	delete(p, "dispatch_id")
	data, _ := json.Marshal(p)
	result, err := n.handleMethod(ctx, "assistant.send", data)
	if err != nil {
		return nil, err
	}
	out, _ := json.Marshal(result)
	var reply struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(out, &reply) != nil || strings.TrimSpace(reply.SessionID) == "" {
		return nil, errors.New("segment start returned no identity")
	}
	state, _ := n.state.Get(reply.SessionID)
	state.SegmentOperation = operation
	n.state.Put(reply.SessionID, state)
	return map[string]any{"session_id": reply.SessionID, "prepared": true}, nil
}

func (n *Node) segmentOutcome(op segmentjournal.Operation, cancelled bool) {
	if err := op.Native(n.dir, cancelled); err != nil {
		n.logger.Printf("segment input receipt: %v", err)
	}
}
func segmentOperation(ctx context.Context) (segmentjournal.Operation, bool) {
	op, ok := ctx.Value(segmentApplicationKey{}).(segmentjournal.Operation)
	return op, ok
}
