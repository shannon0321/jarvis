package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"maps"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func logicalRefusal(ctx context.Context, code string) error {
	wire := CodeBadRequest
	if code == "busy" {
		wire = assistantwire.CodeConversationBusy
	}
	return &rpc.Error{Code: wire, Message: i18n.T(i18n.From(ctx), "assistant-conversation_segments."+code), Data: json.RawMessage(`{"delivered":"none"}`)}
}

type logicalTransportKey struct{}

// The caller has already resolved and fenced the public identity before physical dispatch.
func (s *Service) logicalPhysical(ctx context.Context, machine, method string, params any) (json.RawMessage, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	if startScopeMethods[method] || method == DeviceSessionSendOnce || method == "assistant.segment.prepare" || method == "session.modes" {
		var execution struct {
			Launcher string `json:"launcher"`
		}
		if json.Unmarshal(raw, &execution) == nil && execution.Launcher != "" {
			if err := s.launcherScopeErr(ctx, machine, execution.Launcher); err != nil {
				return nil, err
			}
		}
	}
	ctx = context.WithValue(ctx, logicalSourceKey{}, true)
	p := DeviceCall{Device: machine, Method: method, Params: raw}
	if d := s.physicalDevices(); d != nil {
		return callPhysicalNode(ctx, d, p)
	}
	return s.hub.DeviceCall(ctx, p)
}

type physicalHistoryDevices interface {
	Has(string) bool
	CallNode(context.Context, string, string, json.RawMessage) (json.RawMessage, error)
	Request(context.Context, string, json.RawMessage) (any, bool, error)
}

// Capture raw transports before the fleet installs logical devices.
type physicalSourceReader struct {
	devices   physicalHistoryDevices
	fleet     physicalHistoryDevices
	remote    func(context.Context, DeviceCall) (json.RawMessage, error)
	available func(context.Context, string, any) error
	silent    func(string, string, error) error
}

func (s *Service) newHistoryDomain(h Hub, devices Devices) *history.Domain {
	source := physicalSourceReader{devices: devices, available: s.conversationParamsAvailable, silent: s.nodeSilent}
	switch hub := h.(type) {
	case *BusHub:
		source.remote = hub.remoteDeviceCall
		// Ordinary calls use the inline fleet. Logical segment calls use their manager's devices.
		source.fleet = devices
		if source.fleet == nil {
			source.fleet = hub.opts.Devices
			if projected, ok := hub.opts.Devices.(*logicalDevices); ok {
				source.fleet = projected.Devices
			}
		}
	case nil:
	default:
		source.remote = hub.DeviceCall
	}
	return history.New(history.Dependencies{Source: source, Available: s.conversationAvailable})
}

func (r physicalSourceReader) ReadPhysical(ctx context.Context, req history.PhysicalRead) (json.RawMessage, error) {
	if !history.IsReadMethod(req.Method) {
		return nil, errors.New("invalid physical history method")
	}
	if err := r.available(ctx, req.Machine, req.Params); err != nil {
		return nil, err
	}
	call := DeviceCall{Device: req.Machine, Method: req.Method, Params: req.Params}
	cctx, cancel, bounded := toolNodeContext(ctx, call.Method)
	defer cancel()
	result, err := r.dispatch(cctx, call, req.UseConfiguredDevices)
	if bounded && err != nil && ctx.Err() == nil && errors.Is(context.Cause(cctx), errNodeSilent) {
		return nil, r.silent(call.Device, call.Method, err)
	}
	if err != nil {
		return nil, err
	}
	if err := r.available(ctx, call.Device, req.Params); err != nil {
		return nil, err
	}
	return result, nil
}

func (r physicalSourceReader) dispatch(ctx context.Context, call DeviceCall, useConfiguredDevices bool) (json.RawMessage, error) {
	if d := r.devices; useConfiguredDevices && d != nil {
		return callPhysicalNode(ctx, d, call)
	}
	if d := r.fleet; d != nil && d.Has(call.Device) {
		return callPhysicalNode(ctx, d, call)
	}
	if r.remote == nil {
		return nil, ErrNoDevice
	}
	return r.remote(ctx, call)
}

func callPhysicalNode(ctx context.Context, d physicalHistoryDevices, call DeviceCall) (json.RawMessage, error) {
	if original, ok := ctx.Value(logicalTransportKey{}).(devicewire.NodeCall); ok {
		original.MachineID, original.Method, original.Params = call.Device, call.Method, call.Params
		request, err := json.Marshal(original)
		if err != nil {
			return nil, err
		}
		if out, handled, err := d.Request(ctx, devicewire.MethodCall, request); handled {
			if err != nil {
				return nil, err
			}
			if raw, ok := out.(json.RawMessage); ok {
				return raw, nil
			}
			return json.Marshal(out)
		}
	}
	return d.CallNode(ctx, call.Device, call.Method, call.Params)
}

// A Manager-initiated main rotation has no client coordinating the switch.
// Its first input enters the durable queue even on a direct-send client.
func automaticSwitch(op *managerstore.ConversationSwitch) bool {
	var request struct {
		Automatic bool `json:"automatic"`
	}
	return op != nil && json.Unmarshal(op.Request, &request) == nil && request.Automatic
}

func logicalSendMethod(method string) bool {
	return method == DeviceAssistantSend || method == DeviceSessionSend || method == DeviceSessionSendOnce
}

func (s *Service) logicalCall(ctx context.Context, machine, method string, raw json.RawMessage) (json.RawMessage, bool, error) {
	if ctx.Value(logicalSourceKey{}) != nil {
		return nil, false, nil
	}
	if method == DeviceSessionGet {
		// The manager resolves session.get against its public projection.
		return nil, false, nil
	}
	var p map[string]any
	if json.Unmarshal(raw, &p) != nil {
		return nil, false, nil
	}
	delete(p, "dispatch_id")
	delete(p, "supervision_instructions") // Older nodes still interpret this retired field.
	id, _ := p["session_id"].(string)
	files := roomFiles(ctx, method)
	if id == "" && files == nil {
		return nil, false, nil
	}
	fork := method == nodeproto.MethodSessionFork
	if fork && s.isMain(ctx, id) {
		return nil, true, &rpc.Error{Code: "fork_unsupported"}
	}
	st, ok := s.store().(logicalSwitchStore)
	var c *managerstore.LogicalConversation
	var err error
	if ok && id != "" {
		c, err = s.physicalLogicalConversation(ctx, st, machine, id)
		if err != nil {
			return nil, true, err
		}
	}
	if c == nil && files != nil {
		if err := s.attachRoomFiles(ctx, machine, p, files); err != nil {
			return nil, true, rpc.NotSent(err)
		}
		out, err := s.logicalPhysical(ctx, machine, method, p)
		return out, true, err
	}
	if c == nil {
		return s.sendLegacyInput(ctx, machine, id, method, p, func(params map[string]any) (json.RawMessage, error) {
			if _, external := ctx.Value(logicalTransportKey{}).(devicewire.NodeCall); external {
				return s.logicalPhysical(ctx, machine, method, params)
			}
			body, err := json.Marshal(params)
			if err != nil {
				return nil, rpc.NotSent(err)
			}
			return s.hub.DeviceCall(context.WithValue(ctx, logicalSourceKey{}, true), DeviceCall{Device: machine, Method: method, Params: body})
		})
	}
	if c.Deleted {
		return nil, true, managerstore.ErrConversationDeleted
	}
	if c.MachineID != machine || c.SessionID != id {
		return nil, true, logicalRefusal(ctx, "private_segment")
	}
	// The hub verifies the logical root's send-once ledger and clarification proofs before physical dispatch.
	if method == DeviceSessionSendOnce || method == assistantwire.DeviceAssistantAnswerAgain && p["once_id"] == nil {
		if _, external := ctx.Value(logicalTransportKey{}).(devicewire.NodeCall); !external {
			return nil, false, nil
		}
		return nil, true, logicalRefusal(ctx, "message_id_required")
	}
	if history.IsReadMethod(method) {
		var out json.RawMessage
		for attempt := 0; attempt < 3; attempt++ {
			out, err = s.logicalHistoryCall(ctx, st, c, method, raw)
			if !errors.Is(err, managerstore.ErrConversationHistoryChanged) {
				break
			}
			if attempt == 2 {
				break
			}
			c, err = st.LogicalConversation(ctx, machine, id)
			if err != nil {
				break
			}
			if c == nil || c.Deleted {
				return nil, true, managerstore.ErrConversationDeleted
			}
		}
		return out, true, err
	}
	active, ok := c.Active()
	if !ok {
		return nil, true, logicalRefusal(ctx, "unavailable")
	}
	if method == "session.watch" || method == "session.unwatch" {
		s.logical.mu.Lock()
		if s.logical.watches == nil {
			s.logical.watches = map[[2]string]json.RawMessage{}
		}
		if method == "session.watch" {
			s.logical.watches[[2]string{machine, id}] = append(json.RawMessage(nil), raw...)
		} else {
			delete(s.logical.watches, [2]string{machine, id})
		}
		s.logical.mu.Unlock()
	}
	var out any
	var inline *managerstore.ConversationInput

	err = st.WithConversationEpoch(ctx, machine, id, c.Epoch, func(current *managerstore.LogicalConversation) error {
		active, ok = current.Active()
		if !ok {
			return logicalRefusal(ctx, "unavailable")
		}
		if current.Switch != nil && (method == "session.modes" || method == "session.resume" ||
			method == assistantwire.DeviceAssistantAnswerAgain) {
			return logicalRefusal(ctx, "busy")
		}
		if logicalSendMethod(method) {
			pending, err := st.ConversationInputPending(ctx, machine, id)
			if err != nil {
				return err
			}
			client, _ := p["client_msg_id"].(string)
			synthetic := client == ""
			if synthetic {
				client, _ = p["once_id"].(string)
				if client != "" {
					client = "segment-once:" + client
					p["client_msg_id"] = client
				}
			}
			needsQueue := current.Switch != nil || pending
			// A pending receipt orders ordinary sends. Only an explicit steer
			// or a client-coordinated switch requires the original target.
			direct, _ := p[proto.FeatureDirectUserSend].(bool)
			if direct && (needsQueue && p["delivery_mode"] == proto.DeliveryModeSteer ||
				current.Switch != nil && !automaticSwitch(current.Switch)) {
				return logicalRefusal(ctx, "busy")
			}
			if client == "" && needsQueue {
				if _, external := ctx.Value(logicalTransportKey{}).(devicewire.NodeCall); external {
					return logicalRefusal(ctx, "message_id_required")
				}
				client = "segment-input:" + randomHex(16)
				p["client_msg_id"] = client
			}
			if client != "" {
				text, _ := p["text"].(string)
				original, authored := prompts.BeforePersonaAuthorship(text)
				body, e := marshalLogicalInput(ctx, method, p)
				if e != nil {
					return e
				}
				seen, e := st.ConversationInputReceipt(ctx, machine, id, client, body)
				if e != nil && authored {
					legacy := maps.Clone(p)
					for _, oldText := range prompts.PreviousInputText(original) {
						legacy["text"] = oldText
						if previous, err := marshalLogicalInput(ctx, method, legacy); err == nil {
							if state, err := st.ConversationInputReceipt(ctx, machine, id, client, previous); err == nil && state != "" {
								seen, e = state, nil
								break
							}
						}
					}
				}
				if e != nil {
					return e
				}
				if seen == "rejected" || seen == "cancelled" {
					return logicalRefusal(ctx, "unavailable")
				}
				if seen == "" {
					if _, err := s.segmentGrantPeer(ctx, active.MachineID, active.Engine); err != nil {
						return err
					}
					if pending && len(supervision.RunTargets(ctx)) != 0 {
						return logicalRefusal(ctx, "busy")
					}
					if current.Switch == nil {
						if err := s.checkSegmentLauncher(ctx, active, p); err != nil {
							return err
						}
					}
					if err := st.EnqueueConversationInput(ctx, machine, id, client, current.Epoch, body); err != nil {
						return err
					}
				}
				queuedRelay(ctx).bindInput(machine, id, client)
				if seen == "" {
					if !needsQueue {
						inline, e = st.ReserveConversationInput(ctx, machine, id, current.Epoch, client)
						if e != nil {
							return e
						}
						if inline != nil {
							return nil
						}
					}
					s.logical.wake(machine, id)
				}
				out = map[string]any{"ok": true, "queued": seen != "accepted", "duplicate": seen != "", "session_id": id, "client_msg_id": client}
				return nil
			}
		}
		if logicalSendMethod(method) && current.Epoch > 1 {
			if _, err := s.logicalPhysical(ctx, active.MachineID, "assistant.segment.restore", map[string]any{"session_id": active.SessionID}); err != nil {
				return err
			}
		}
		if method == "session.modes" || logicalSendMethod(method) {
			if err := s.checkSegmentLauncher(ctx, active, p); err != nil {
				return err
			}
		}
		physical := cloneLogicalParams(p, active)
		if err := s.attachRoomFiles(ctx, active.MachineID, physical, files); err != nil {
			return rpc.NotSent(err)
		}
		for _, key := range []string{"at_item_id", "answer_again_after"} {
			if ref, _ := physical[key].(string); ref != "" {
				source, err := activeLogicalItemID(active, ref)
				if err != nil {
					return logicalRefusal(ctx, "private_segment")
				}
				physical[key] = source
			}
		}
		if method == "session.watch" {
			for _, key := range []string{"since_seq", "after_seq"} {
				if n, ok := physical[key].(float64); ok {
					physical[key] = max(0, int(n)-active.Offset)
				}
			}
			physical["history"] = active.SourceHistory
		}
		send := func(params map[string]any) (json.RawMessage, error) {
			return s.logicalPhysical(ctx, active.MachineID, method, params)
		}
		response, handled, e := s.sendLegacyInput(ctx, machine, id, method, physical, send)
		if !handled {
			response, e = send(physical)
		}
		if e != nil || fork || len(response) == 0 {
			out = response
			return e
		}
		out, e = history.ControlResult(response, assistantwire.SessionRef{MachineID: machine, SessionID: id})
		if e == nil && method == "session.modes" {
			if modes, ok := s.store().(logicalModesStore); ok {
				value := func(key string) *string {
					if v, ok := p[key].(string); ok {
						copy := v
						return &copy
					}
					return nil
				}
				e = modes.SetConversationSegmentModes(ctx, machine, id, current.Epoch, active.ID, value("model"), value("effort"), value("permission_mode"))
				s.logicalChanged()
			}
		}
		return e
	})
	if err == nil && inline != nil {
		var reply json.RawMessage
		err = s.logical.send(ctx, st, c, inline, mainHandoff{}, &reply)
		if err == nil {
			if len(reply) == 0 {
				out = map[string]any{"ok": true, "queued": true, "session_id": id, "client_msg_id": inline.ClientMsgID}
			} else {
				out, err = history.ControlResult(reply, assistantwire.SessionRef{MachineID: machine, SessionID: id})
			}
		}
	}
	if errors.Is(err, managerstore.ErrConversationEpoch) || errors.Is(err, managerstore.ErrConversationLockBusy) {
		return nil, true, logicalRefusal(ctx, "busy")
	}
	if err != nil {
		return nil, true, err
	}
	if raw, ok := out.(json.RawMessage); ok {
		return raw, true, nil
	}
	encoded, err := json.Marshal(out)
	return encoded, true, err
}

func (s *Service) checkSegmentLauncher(ctx context.Context, active conversationlog.Segment, p map[string]any) error {
	launcher, _ := p["launcher"].(string)
	if launcher == "" || launcher == active.Launcher {
		return nil
	}
	target, err := s.logicalTarget(ctx, active.MachineID, launcher)
	if err != nil {
		return err
	}
	if target.Engine != active.Engine {
		return logicalRefusal(ctx, "explicit_switch_required")
	}
	return nil
}

// deliverNamed returns the authoritative result even when a send-once
// transport returns an empty envelope. Pending source jobs retain their ID.
func (s *Service) deliverNamed(ctx context.Context, machine string, p map[string]any, send func() error) error {
	st, ok := s.store().(logicalSwitchStore)
	session, _ := p["session_id"].(string)
	id, _ := p["client_msg_id"].(string)
	if !ok || id == "" || session == "" {
		return send()
	}
	read := func() (bool, error) {
		state, err := st.ConversationInputState(ctx, machine, session, id)
		if err != nil {
			return true, err
		}
		switch state {
		case "":
			return false, nil
		case "accepted":
			return true, nil
		case "rejected", "cancelled":
			return true, logicalRefusal(ctx, "unavailable")
		default:
			return true, errLogicalPending
		}
	}
	if known, err := read(); known {
		return err
	}
	err := send()
	if known, receiptErr := read(); known {
		return receiptErr
	}
	return err
}

// Automatic role context is resolved again at delivery and must not change a
// client's idempotency identity or leave another copy in the durable queue.
func marshalLogicalInput(ctx context.Context, method string, p map[string]any) (json.RawMessage, error) {
	params := maps.Clone(p)
	delete(params, "supervision_instructions")
	queued := logicalInput{Method: method, Params: params, RoomFiles: roomFiles(ctx, method), Targets: supervision.RunTargets(ctx), Receipts: supervision.DeliveryReceipts(ctx)}
	if q := queuedRelay(ctx); q != nil {
		queued.Relay = relayMsgID(q.to, q.current)
	}
	if action, ok := ownerfence.ActionOf(ctx); ok {
		queued.Action = &action
		queued.Answer, _ = ctx.Value(agentSendTextKey{}).(string)
	}
	if original, ok := ctx.Value(logicalTransportKey{}).(devicewire.NodeCall); ok {
		original.Params, original.Fallback = nil, nil
		original.Request = ""
		queued.Transport = &original
	}
	return json.Marshal(queued)
}

func cloneLogicalParams(p map[string]any, active conversationlog.Segment) map[string]any {
	out := make(map[string]any, len(p))
	for k, v := range p {
		out[k] = v
	}
	out["session_id"] = active.SessionID
	return out
}

// Called only after the node/hub authenticated the actual physical caller.
// An alias is never itself evidence that a retired process holds today's role.
func (s *Service) logicalCaller(ctx context.Context, machine, session string) (string, string, *managerstore.LogicalConversation, error) {
	st, ok := s.store().(logicalConversationStore)
	if !ok {
		return machine, session, nil, nil
	}
	c, err := s.physicalLogicalConversation(ctx, st, machine, session)
	if err != nil || c == nil {
		return machine, session, c, err
	}
	a, ok := c.Active()
	if c.Deleted || !ok || !s.physicalSameMachine(a.MachineID, machine) || a.SessionID != session {
		return "", "", c, logicalRefusal(ctx, "retired")
	}
	return c.MachineID, c.SessionID, c, nil
}

func logicalNotTaken(err error) bool {
	if err == nil {
		return false
	}
	// This boundary has already called the physical node. An untyped error
	// cannot be classified as a local validation refusal: the reply may be lost.
	_, coded := relayErrCode(err)
	return (coded || errors.Is(err, apierr.ErrOffline) || errors.Is(err, rpc.ErrNotSent) || errors.Is(err, rpc.ErrNotWritten)) && sendNotTaken(err)
}

// A switched conversation has an explicit execution choice. Global new-chat
// defaults cannot silently select its retired engine on the next internal send.
func (s *Service) logicalSendModel(ctx context.Context, machine, session string, p map[string]any) (bool, error) {
	st, ok := s.store().(logicalConversationStore)
	if !ok {
		return false, nil
	}
	c, err := st.LogicalConversation(ctx, machine, session)
	if err != nil {
		return true, err
	}
	if c == nil || c.Epoch == 1 {
		return false, nil
	}
	a, ok := c.Active()
	if !ok || c.Deleted {
		return true, logicalRefusal(ctx, "unavailable")
	}
	if a.Ordinal == 1 {
		return false, nil
	}
	launcher, _ := p["launcher"].(string)
	if launcher != "" {
		target, err := s.logicalTarget(ctx, a.MachineID, launcher)
		if err != nil {
			return true, err
		}
		engine := target.Engine
		if engine != a.Engine {
			return true, logicalRefusal(ctx, "explicit_switch_required")
		}
	} else {
		launcher = a.Launcher
		p["launcher"] = launcher
	}
	if launcher == "" {
		return true, logicalRefusal(ctx, "unknown_engine")
	}
	if model, _ := p["model"].(string); model == "" {
		p["model"] = a.Model
	} else if err := checkModelID(model); err != nil {
		return true, err
	}
	if effort, _ := p["effort"].(string); effort == "" {
		p["effort"] = a.Effort
	}
	if mode, _ := p["permission_mode"].(string); mode == "" {
		p["permission_mode"] = a.PermissionMode
	}
	s.resolvePickForDelivery(ctx, a.MachineID, p)
	return true, nil
}

// Execution controls may only refer to the active physical source. A retired
// reference must never select an unrelated same-ID item in the new engine.
func activeLogicalItemID(active conversationlog.Segment, ref string) (string, error) {
	if id, source, ok := proto.ParseSegmentItemID(ref); ok {
		if active.Ordinal > 1 && active.ID == id {
			return source, nil
		}
		return "", managerstore.ErrConversationEpoch
	}
	if active.Ordinal == 1 {
		return ref, nil
	}
	return "", managerstore.ErrConversationEpoch
}
