package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/continuity"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesswire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const conversationSegmentsKey = "assistant.segments"

type logicalSwitchRequest struct {
	ContextPolicy  *proto.ContextPolicy `json:"context_policy,omitempty"`
	handoff        json.RawMessage
	snapshot       *proto.SessionHandoff
	OperationID    string `json:"operation_id"`
	ExpectedEpoch  int64  `json:"expected_epoch"`
	MachineID      string `json:"machine_id"`
	Launcher       string `json:"launcher"`
	Model          string `json:"model,omitempty"`
	Effort         string `json:"effort,omitempty"`
	PermissionMode string `json:"permission_mode,omitempty"`
}
type logicalInput struct {
	Relay     string                                   `json:"relay,omitempty"`
	Action    *ownerfence.Action                       `json:"action,omitempty"`
	Answer    string                                   `json:"answer,omitempty"`
	Targets   supervision.Targets                      `json:"targets,omitempty"`
	Receipts  map[string][]supervision.DeliveryReceipt `json:"receipts,omitempty"`
	RoomFiles *rooms.FileRef                           `json:"room_files,omitempty"`
	Method    string                                   `json:"method"`
	Params    map[string]any                           `json:"params"`
	Transport *devicewire.NodeCall                     `json:"transport,omitempty"`
}
type segmentTarget struct {
	Registered bool   `json:"registered"`
	Engine     string `json:"engine"`
	Prepare    bool   `json:"prepare"`
}

// The node resolves a registered native/runtime execution path. An empty or
// unrecognized path cannot be made valid by guessing from a launcher name.
func knownSegmentTarget(target segmentTarget) bool {
	return target.Registered && target.Prepare && proto.AssistantEngineKind(target.Engine) != ""
}
func (s *Service) logicalTarget(ctx context.Context, machine, launcher string) (segmentTarget, error) {
	var target segmentTarget
	if err := s.launcherScopeErr(ctx, machine, launcher); err != nil {
		return target, err
	}
	raw, err := s.logicalPhysical(ctx, machine, "assistant.segment.check", map[string]any{"launcher": launcher})
	if err != nil {
		return target, err
	}
	if json.Unmarshal(raw, &target) != nil || !knownSegmentTarget(target) {
		return target, logicalRefusal(ctx, "unknown_engine")
	}
	return target, nil
}

// sessionEngineAgent is the agent a session row runs: an empty agent outside a runtime is Claude Code, as the node
// lists a native Claude Code session without one (proto.Session.Agent). A runtime's empty agent stays unknown.
func sessionEngineAgent(row proto.Session) string {
	if row.Agent == "" && row.SourceKind != proto.SourceRuntime {
		return "claude"
	}
	return row.Agent
}
func (s *Service) segmentsEnabled(ctx context.Context) bool {
	if s.store() == nil {
		return false
	}
	var v struct {
		Enabled *bool `json:"enabled"`
	}
	_, err := s.store().Setting(ctx, conversationSegmentsKey, &v)
	return err == nil && (v.Enabled == nil || *v.Enabled)
}
func (s *Service) logicalSwitchRoutes() {
	s.handle("GET /api/v1/assistant/segments", func(w http.ResponseWriter, r *http.Request) {
		apierr.WriteJSON(w, map[string]any{"enabled": s.segmentsEnabled(r.Context()), "feature": "assistant_segments", "routing": true})
	})
	s.handle("PUT /api/v1/assistant/segments", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, 403, i18n.Err("assistant-model_pick.err_role"))
			return
		}
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&p); err != nil {
			apierr.Write(w, 400, err)
			return
		}
		if s.store() == nil {
			apierr.Call(w, logicalRefusal(r.Context(), "unavailable"))
			return
		}
		if err := s.store().PutSetting(r.Context(), conversationSegmentsKey, p); err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, p)
	})
	s.handle("GET /api/v1/assistant/conversations/{id}/segments", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, 403, i18n.Err("assistant-model_pick.err_role"))
			return
		}
		ctx := r.Context()
		machine, id := r.URL.Query().Get("machine_id"), r.PathValue("id")
		if machine == "" || !s.keepsPickOn(ctx, id, machine) {
			apierr.Call(w, logicalRefusal(ctx, "unavailable"))
			return
		}
		st, ok := s.store().(logicalSwitchStore)
		if !ok {
			apierr.Call(w, logicalRefusal(ctx, "unavailable"))
			return
		}
		c, err := s.physicalLogicalConversation(ctx, st, machine, id)
		if err != nil {
			apierr.Call(w, err)
			return
		}
		epoch := int64(1)
		var operation any
		if c != nil {
			if c.Deleted || c.MachineID != machine || c.SessionID != id {
				apierr.Call(w, logicalRefusal(ctx, "private_segment"))
				return
			}
			epoch = c.Epoch
			if c.Switch != nil {
				operation = map[string]any{"operation_id": c.Switch.OperationID, "phase": c.Switch.Phase}
			}
		}
		apierr.WriteJSON(w, map[string]any{"enabled": s.segmentsEnabled(ctx), "epoch": epoch, "switch": operation})
	})
	s.handle("POST /api/v1/assistant/conversations/{id}/switch", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, 403, i18n.Err("assistant-model_pick.err_role"))
			return
		}
		var p struct {
			logicalSwitchRequest
			SourceMachine string `json:"source_machine_id"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			apierr.Write(w, 400, err)
			return
		}
		op, err := s.beginLogicalSwitch(r.Context(), p.SourceMachine, r.PathValue("id"), p.logicalSwitchRequest)
		if err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, op)
	})
}

func (s *Service) logicalContextParams(ctx context.Context, p logicalSwitchRequest, params map[string]any) error {
	if params == nil {
		params = map[string]any{"launcher": p.Launcher, "model": p.Model, "effort": p.Effort}
	}
	params["context_policy"] = p.ContextPolicy
	configured, _ := s.resolveModel(ctx, purposeMain)
	return s.resolveNewChatContext(ctx, p.MachineID, params, configured, true, p.Model != "")
}

func (s *Service) beginLogicalSwitch(ctx context.Context, machine, id string, p logicalSwitchRequest) (any, error) {
	st, ok := s.store().(logicalSwitchStore)
	if !ok {
		return nil, logicalRefusal(ctx, "unavailable")
	}
	if !s.segmentsEnabled(ctx) {
		return nil, logicalRefusal(ctx, "disabled")
	}
	if machine == "" || id == "" || p.MachineID == "" || p.Launcher == "" || p.OperationID == "" || len(p.OperationID) > 128 || p.ExpectedEpoch < 1 {
		return nil, logicalRefusal(ctx, "unavailable")
	}
	request, err := json.Marshal(struct {
		logicalSwitchRequest
		Automatic bool `json:"automatic,omitempty"`
	}{p, p.handoff != nil})
	if err != nil {
		return nil, err
	}
	// Replay is checked before current status: accepted operations remain idempotent.
	old, err := st.ConversationSwitch(ctx, machine, id, p.OperationID)
	if err != nil {
		return nil, err
	}
	if old != nil {
		if string(old.Request) != string(request) {
			return nil, managerstore.ErrConversationEpoch
		}
		return map[string]any{"operation_id": old.OperationID, "phase": old.Phase}, nil
	}
	c, err := s.physicalLogicalConversation(ctx, st, machine, id)
	if err != nil {
		return nil, err
	}
	row, known := s.session(ctx, machine, id)
	if !known || !row.Assistant || row.PaneID != "" || s.isWorkMachine(p.MachineID) {
		return nil, logicalRefusal(ctx, "unavailable")
	}
	if row.Starting || row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked || row.PendingInteractions > 0 || backgroundRunning(row) || len(row.Queued) > 0 || (row.Compaction != nil && row.Compaction.State == proto.CompactionRunning) {
		return nil, logicalRefusal(ctx, "busy")
	}
	for _, ix := range s.pendingInteractions() {
		if ix.SessionID == id && ix.MachineID == machine {
			return nil, logicalRefusal(ctx, "busy")
		}
	}
	target, err := s.logicalTarget(ctx, p.MachineID, p.Launcher)
	if err != nil {
		return nil, err
	}
	if _, err := s.segmentGrantPeer(ctx, p.MachineID, target.Engine); err != nil {
		return nil, err
	}
	if err := s.logicalContextParams(ctx, p, nil); err != nil {
		return nil, err
	}
	if c == nil {
		if p.ExpectedEpoch != 1 || assistantKind(sessionEngineAgent(row)) == "" {
			return nil, logicalRefusal(ctx, "unknown_engine")
		}
		var page historyPage
		if err = s.physicalHistoryCall(ctx, machine, DeviceSessionItems, map[string]any{"session_id": id, "limit": 1, "lazy_images": true}, &page); err != nil {
			return nil, err
		}
		if page.History == "" {
			return nil, logicalRefusal(ctx, "missing_generation")
		}
		sourceEngine := proto.AssistantExecutionIdentity(sessionEngineAgent(row), row.SourceKind, row.SourceInstanceID, row.Launcher)
		if sourceEngine == "" {
			return nil, logicalRefusal(ctx, "unknown_engine")
		}
		if err = st.AdoptConversationAliases(ctx, machine, id, randomHex(16), sourceEngine, page.History, s.physicalAliases(machine)); err != nil {
			return nil, err
		}
		s.logicalChanged()
		s.historySegmentChanged(machine, id)
		c, err = st.LogicalConversation(ctx, machine, id)
		if err != nil {
			return nil, err
		}
	}
	if c == nil || c.Deleted || c.MachineID != machine || c.SessionID != id {
		return nil, logicalRefusal(ctx, "private_segment")
	}
	a, ok := c.Active()
	if !ok {
		return nil, logicalRefusal(ctx, "unavailable")
	}
	// The stretch ends where its source says. If that knows nothing now, what is said next would wait here until it does.
	if err = s.physicalHistoryCall(ctx, a.MachineID, DeviceSessionItems, map[string]any{"session_id": a.SessionID, "limit": 1, "lazy_images": true}, nil); err != nil {
		return nil, err
	}
	if p.snapshot != nil {
		p.snapshot.FromSegment, p.snapshot.ToSegment = a.ID, p.OperationID
	}
	if err = st.BeginConversationSwitch(ctx, machine, id, managerstore.ConversationSwitch{Snapshot: p.snapshot, OperationID: p.OperationID, ExpectedEpoch: p.ExpectedEpoch, SourceSegment: a.ID, Request: request, InitialHandoff: p.handoff}); err != nil {
		if errors.Is(err, managerstore.ErrConversationSwitchBusy) ||
			errors.Is(err, managerstore.ErrConversationWorkPending) ||
			errors.Is(err, managerstore.ErrConversationLockBusy) {
			return nil, logicalRefusal(ctx, "busy")
		}
		return nil, err
	}
	s.logicalChanged()
	if p.handoff == nil {
		s.logical.wake(machine, id)
	}
	return map[string]any{"operation_id": p.OperationID, "phase": "preparing", "epoch": c.Epoch}, nil
}

// A close can spend five seconds on the native conversation and another
// five shutting down its process before acknowledging.
const logicalSegmentCloseTimeout = 12 * time.Second

// The loop is independent of the switch-enable setting: disabling new switches
// must not strand existing routing, queued messages or deferred closures.
func (s *Service) logicalSweep(ctx context.Context) {
	st, ok := s.store().(logicalSwitchStore)
	if !ok {
		return
	}
	rows, err := st.LogicalConversations(ctx)
	if err != nil {
		return
	}
	candidates, err := st.ConversationPreparedCandidates(ctx)
	if err != nil {
		return
	}
	for _, candidate := range candidates {
		c, err := st.LogicalConversation(ctx, candidate.LogicalMachine, candidate.LogicalSession)
		if err != nil {
			continue
		}
		adopted := false
		if c != nil {
			for _, seg := range c.Segments {
				if seg.MachineID == candidate.MachineID && seg.SessionID == candidate.SessionID {
					adopted = true
					break
				}
			}
		}
		if adopted {
			_ = st.ConversationPreparedCandidateDone(ctx, candidate.MachineID, candidate.SessionID)
			continue
		}
		if c != nil && c.Switch != nil && c.Switch.OperationID == candidate.OperationID {
			continue
		}
		closeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, err = s.logicalPhysical(closeCtx, candidate.MachineID, "session.close", map[string]any{"session_id": candidate.SessionID})
		cancel()
		if err == nil {
			_ = st.ConversationPreparedCandidateDone(ctx, candidate.MachineID, candidate.SessionID)
		}
	}
	for _, c := range rows {
		pending, err := st.ConversationInputPending(ctx, c.MachineID, c.SessionID)
		if err != nil {
			continue
		}
		closing := false
		for _, seg := range c.Segments {
			closing = closing || seg.ClosePending
		}
		if c.Switch == nil && !pending && !closing {
			continue
		}
		s.dispatchLogical(ctx, st, [2]string{c.MachineID, c.SessionID})
	}
	closures, err := st.ConversationClosures(ctx)
	if err != nil {
		return
	}
	for _, key := range closures {
		closeCtx, cancel := context.WithTimeout(ctx, logicalSegmentCloseTimeout)
		_, err = s.logicalPhysical(closeCtx, key[0], "session.close", map[string]any{"session_id": key[1]})
		cancel()
		if err == nil {
			_ = st.ConversationClosureDone(ctx, key[0], key[1])
		}
	}
}

// wakeLogical bypasses history synchronization and its debounce. Each root
// has one worker, with a pending wake retained across the end of a pass.
func (s *Service) wakeLogical(machine, session string) {
	if run := s.running.Load(); run != nil {
		if st, ok := s.store().(logicalSwitchStore); ok {
			s.dispatchLogical(*run, st, [2]string{machine, session})
		}
	}
}

func (s *Service) dispatchLogical(ctx context.Context, st logicalSwitchStore, key [2]string) {
	s.logical.mu.Lock()
	if s.logical.running == nil {
		s.logical.running = map[[2]string]bool{}
	}
	if _, busy := s.logical.running[key]; busy {
		s.logical.running[key] = true
		s.logical.mu.Unlock()
		return
	}
	s.logical.running[key] = false
	s.logical.mu.Unlock()
	go func() {
		for {
			run, cancel := context.WithTimeout(ctx, 10*time.Minute)
			c, err := st.LogicalConversation(run, key[0], key[1])
			if err == nil && c != nil && !c.Deleted {
				err = s.advanceLogicalConversation(run, st, c)
			}
			cancel()
			// A held local fence leaves the work for the next wake or sweep.
			// A SQLite failure still carries its cause for reconciliation logs.
			if err != nil && err != managerstore.ErrConversationLockBusy &&
				!errors.Is(err, context.Canceled) && !errors.Is(err, managerstore.ErrConversationEpoch) {
				s.logf("assistant: segment operation awaits reconciliation: %v", err)
			}
			s.logical.mu.Lock()
			if !s.logical.running[key] || ctx.Err() != nil {
				delete(s.logical.running, key)
				s.logical.mu.Unlock()
				return
			}
			s.logical.running[key] = false
			s.logical.mu.Unlock()
		}
	}()
}

func (s *Service) rejectPreparation(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation, reason string, cause error) error {
	// Before claiming a start, loss of the connection or Manager leaves
	// preparation resumable, with the original durable handoff.
	if ctx.Err() != nil || errors.Is(cause, apierr.ErrOffline) {
		return cause
	}
	op := c.Switch
	if err := st.ResolveConversationSwitch(ctx, c.MachineID, c.SessionID, op.OperationID, "rejected", reason); err != nil {
		return err
	}
	s.logicalChanged()
	if automaticSwitch(op) {
		s.rolloverStopped(ctx, c.SessionID, op.OperationID)
	}
	return cause
}

func (s *Service) advanceLogicalConversation(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation) error {
	for _, seg := range c.Segments {
		if seg.ClosePending {
			closeCtx, cancel := context.WithTimeout(ctx, logicalSegmentCloseTimeout)
			_, err := s.logicalPhysical(closeCtx, seg.MachineID, "session.close", map[string]any{"session_id": seg.SessionID})
			cancel()
			if err == nil {
				_ = st.ConversationSegmentClosed(ctx, seg.ID)
				s.logicalChanged()
			}
		}
	}
	op := c.Switch
	if op != nil && (op.Phase == "preparing" || op.Phase == "in_doubt" && c.Epoch == op.ExpectedEpoch) {
		var p logicalSwitchRequest
		if err := json.Unmarshal(op.Request, &p); err != nil {
			return err
		}
		if p.PermissionMode == "" {
			source, _ := s.session(ctx, c.MachineID, c.SessionID)
			p.PermissionMode = source.PermissionMode
			if p.PermissionMode == "" {
				p.PermissionMode = "default"
			}
		}
		if mode, err := s.chatMode(ctx, c.SessionID); err != nil {
			return err
		} else if mode != "" {
			p.PermissionMode = mode
		}
		handoff, dispatch, err := st.ConversationPreparation(ctx, c.MachineID, c.SessionID, op.OperationID)
		if err != nil {
			return err
		}
		if len(handoff) == 0 {
			h, err := s.logicalSwitchHandoff(ctx, st, c)
			if err != nil {
				return err
			}
			handoff, err = json.Marshal(h)
			if err != nil {
				return err
			}
			if err = st.PutConversationHandoff(ctx, c.MachineID, c.SessionID, op.OperationID, handoff); err != nil {
				return err
			}
		}
		method := "assistant.segment.receipt"
		params := map[string]any{"operation_id": logicalNodeOperation(c, op.OperationID), "launcher": p.Launcher, "model": p.Model, "effort": p.Effort, "permission_mode": p.PermissionMode, "is_main": c.SessionID == s.settings(ctx).Main}
		if dispatch == "" {
			putMainCompactWindow(s.settings(ctx), params)
			if err := s.logicalContextParams(ctx, p, params); err != nil {
				return s.rejectPreparation(ctx, st, c, err.Error(), err)
			}
			row, _ := s.session(ctx, c.MachineID, c.SessionID)
			cwd, err := s.prepareSpace(ctx, p.MachineID, row.Space)
			if err != nil && !(automaticSwitch(op) && preparedNotesConflict(cwd, err)) {
				return s.rejectPreparation(ctx, st, c, "preparation unavailable", err)
			}
			// A reservation can be resumed until a dispatch wins below.
			won, err := st.ClaimConversationPreparation(ctx, c.MachineID, c.SessionID, op.OperationID)
			if err != nil || !won {
				return err
			}
			method = "assistant.segment.prepare"
			params["cwd"] = cwd
		} else if dispatch != "legacy" {
			params["dispatch_id"] = dispatch
		}
		var raw json.RawMessage
		err = st.WithConversationEpoch(ctx, c.MachineID, c.SessionID, c.Epoch, func(current *managerstore.LogicalConversation) error {
			if current.Switch == nil || current.Switch.OperationID != op.OperationID {
				return managerstore.ErrConversationEpoch
			}
			// A manager may have persisted the positive start receipt and crashed
			// before mapping it. That durable receipt also survives loss of the
			// node's in-memory receipt cache; never start a replacement candidate.
			candidates, err := st.ConversationPreparedCandidates(ctx)
			if err != nil {
				return err
			}
			for _, candidate := range candidates {
				if candidate.LogicalMachine == c.MachineID && candidate.LogicalSession == c.SessionID && candidate.OperationID == op.OperationID && candidate.MachineID == p.MachineID {
					raw, err = json.Marshal(map[string]any{"session_id": candidate.SessionID, "prepared": true})
					return err
				}
			}
			if dispatch == "" {
				dispatch, err = s.reserveSegmentDispatch(ctx, p.MachineID, "assistant.segment.receipt", "", map[string]any{"operation_id": params["operation_id"]})
				if err != nil {
					return err
				}
				won, err := st.DispatchConversationPreparation(ctx, c.MachineID, c.SessionID, op.OperationID, dispatch)
				if err != nil || !won {
					return err
				}
				if dispatch != "legacy" {
					params["dispatch_id"] = dispatch
				}
			}
			raw, err = s.logicalPhysical(ctx, p.MachineID, method, params)
			if err != nil {
				return err
			}
			var receipt assistantwire.SegmentReceipt
			if json.Unmarshal(raw, &receipt) == nil && receipt.Prepared && receipt.SessionID != "" {
				return st.RecordConversationPreparedCandidate(ctx, managerstore.ConversationPreparedCandidate{MachineID: p.MachineID, SessionID: receipt.SessionID, LogicalMachine: c.MachineID, LogicalSession: c.SessionID, OperationID: op.OperationID})
			}
			return nil
		})
		if err != nil {
			if method == "assistant.segment.receipt" || dispatch == "" {
				return err
			}
			if logicalNotTaken(err) {
				return s.rejectPreparation(ctx, st, c, "preparation refused", nil)
			}
			_ = st.ResolveConversationSwitch(ctx, c.MachineID, c.SessionID, op.OperationID, "in_doubt", "preparation receipt pending")
			s.logicalChanged()
			return err
		}
		var reply assistantwire.SegmentReceipt
		if len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			return err
		}
		if reply.Undispatched {
			if err := st.ReleaseConversationPreparation(ctx, c.MachineID, c.SessionID, op.OperationID, dispatch); err != nil {
				return err
			}
			s.logical.wake(c.MachineID, c.SessionID)
			return nil
		}
		if reply.Refused {
			return s.rejectPreparation(ctx, st, c, "preparation refused", nil)
		}
		if !reply.Prepared || reply.SessionID == "" {
			return nil
		}
		source, ok := c.Active()
		if !ok {
			return logicalRefusal(ctx, "unavailable")
		}
		target, err := s.logicalTarget(ctx, p.MachineID, p.Launcher)
		if err != nil {
			return err
		}
		// Pull a proven physical tail after preparation; never infer it from item count.
		var tail historyPage
		if err = s.physicalHistoryCall(ctx, source.MachineID, DeviceSessionItems, map[string]any{"session_id": source.SessionID, "limit": 1, "lazy_images": true}, &tail); err != nil {
			return err
		}
		if tail.ToSeq == nil || tail.MoreAfter {
			return logicalRefusal(ctx, "missing_generation")
		}
		targetID := randomHex(16)
		if automaticSwitch(op) {
			targetID = op.OperationID
		}
		if err = st.PrepareConversationSegment(ctx, c.MachineID, c.SessionID, op.OperationID, conversationlog.Segment{ID: targetID, MachineID: p.MachineID, SessionID: reply.SessionID, Engine: target.Engine, Launcher: p.Launcher, Model: p.Model, Effort: p.Effort, PermissionMode: p.PermissionMode}, *tail.ToSeq); err != nil {
			return err
		}
		s.logicalChanged()
		s.historySegmentChanged(p.MachineID, reply.SessionID)
		c, err = st.LogicalConversation(ctx, c.MachineID, c.SessionID)
		if err != nil {
			return err
		}
		op = c.Switch
	}
	if op != nil && op.Phase == "prepared" {
		var targetSeg conversationlog.Segment
		for _, seg := range c.Segments {
			if seg.ID == op.TargetSegment {
				targetSeg = seg
				break
			}
		}
		// Preparation can outlive the Node that negotiated the switch.
		if _, err := s.segmentGrantPeer(ctx, targetSeg.MachineID, targetSeg.Engine); err != nil {
			return s.rejectPreparation(ctx, st, c, "target needs native input receipts", err)
		}
		// Card creation/approval is fenced by this durable unfinished operation.
		for _, ix := range s.pendingInteractions() {
			if ix.MachineID == c.MachineID && ix.SessionID == c.SessionID {
				return fmt.Errorf("%w: activation blocked by a pending interaction", managerstore.ErrConversationSwitchBusy)
			}
		}
		if source, ok := c.Active(); ok {
			_, err := s.logicalPhysical(ctx, source.MachineID, "assistant.segment.retire", map[string]any{"session_id": source.SessionID})
			if err != nil && !errors.Is(err, apierr.ErrOffline) {
				return err
			}
		}
		// The next segment knows nothing its predecessor was told. The memory forgets first: nothing can tell the retired
		// one more, and a crash in between only has things told twice.
		s.told.Lost(ctx, continuity.Reader{Machine: c.MachineID, Session: c.SessionID})
		if err := st.ActivateConversationSegment(ctx, c.MachineID, c.SessionID, op.OperationID, c.Epoch); err != nil {
			return err
		}
		s.logicalChanged()
		if targetSeg.MachineID != "" && targetSeg.SessionID != "" {
			s.historySegmentChanged(targetSeg.MachineID, targetSeg.SessionID)
		}
		var err error
		c, err = st.LogicalConversation(ctx, c.MachineID, c.SessionID)
		if err != nil {
			return err
		}
		if c == nil {
			return nil
		}
		if active, ok := c.Active(); ok && (active.MachineID != targetSeg.MachineID || active.SessionID != targetSeg.SessionID) {
			s.historySegmentChanged(active.MachineID, active.SessionID)
		}
		s.logicalRebind(ctx, c)
		s.wakeUndelivered()
	}
	if c == nil {
		return nil
	}
	return s.drainLogicalInput(ctx, st, c)
}

func segmentPeerOutdated(ctx context.Context) error {
	return &rpc.Error{Code: proto.CodeNodeOutdated, Message: i18n.T(i18n.From(ctx), "rpc-errors.node_outdated"), Data: json.RawMessage(`{"delivered":"none"}`)}
}

// A grant-only Node must be upgraded before it can take a new native input.
// No-grant peers retain their existing delivery contract.
func (s *Service) segmentGrantPeer(ctx context.Context, machine, engine string) (bool, error) {
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	if !ok || !nodes.NodeAnnounced(machine, nodeproto.SegmentDispatch) {
		return false, nil
	}
	if harnesspolicy.RequiresNativeInputReceipt(engine) && !nodes.NodeAnnounced(machine, nodeproto.SegmentNativeInput) {
		return false, segmentPeerOutdated(ctx)
	}
	return true, nil
}

func (s *Service) reserveSegmentDispatch(ctx context.Context, machine, method, engine string, params map[string]any) (string, error) {
	grants, err := s.segmentGrantPeer(ctx, machine, engine)
	if err != nil {
		return "", err
	}
	if !grants {
		return "legacy", nil
	}
	native := harnesspolicy.RequiresNativeInputReceipt(engine)
	if native {
		params["require_native"] = true
	}
	params["reserve_dispatch"] = true
	raw, err := s.logicalPhysical(ctx, machine, method, params)
	if err != nil {
		return "", err
	}
	var grant assistantwire.SegmentReceipt
	if json.Unmarshal(raw, &grant) != nil || grant.DispatchID == "" {
		return "", errors.New("node did not grant segment dispatch")
	}
	if native && grant.SessionID != params["session_id"] {
		return "", segmentPeerOutdated(ctx)
	}
	return grant.DispatchID, nil
}

// A granted native input stays bound even across a Node downgrade.
// Bare send responses and presentation echoes only describe admission or display.
func needsNativeApplication(a conversationlog.Segment, dispatch string) bool {
	return harnesspolicy.RequiresNativeInputReceipt(a.Engine) && dispatch != "" && dispatch != "legacy"
}

func (s *Service) drainLogicalInput(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation) error {
	a, ok := c.Active()
	if !ok {
		return nil
	}
	var handoff mainHandoff
	if c.Switch != nil {
		raw, _, err := st.ConversationPreparation(ctx, c.MachineID, c.SessionID, c.Switch.OperationID)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &handoff); err != nil {
			return err
		}
	}
	input, err := st.ConversationUnresolvedInput(ctx, c.MachineID, c.SessionID)
	if err != nil {
		return err
	}
	if input != nil && input.DispatchID != "" {
		if input.Epoch != c.Epoch {
			return managerstore.ErrConversationEpoch
		}
		native := needsNativeApplication(a, input.DispatchID)
		if input.Applied && !native {
			return s.applyLogicalInput(ctx, st, c, *input, handoff)
		}
		params := map[string]any{"session_id": a.SessionID, "client_msg_id": input.ClientMsgID}
		if input.DispatchID != "legacy" {
			params["dispatch_id"] = input.DispatchID
		}
		raw, err := s.logicalPhysical(ctx, a.MachineID, "assistant.segment.input", params)
		if err != nil {
			// A failed receipt lookup cannot affect the outcome. Older nodes
			// can also prove application with the exact linked native input.
			if input.DispatchID == "legacy" && s.legacyInputReceipt(ctx, a.MachineID, a.SessionID, input.ClientMsgID) {
				return s.applyLogicalInput(ctx, st, c, *input, handoff)
			}
			return nil
		}
		var receipt assistantwire.SegmentReceipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			return err
		}
		if native && (receipt.Accepted || receipt.Applied || receipt.DispatchID != "" || receipt.SessionID != "") &&
			(receipt.DispatchID != input.DispatchID || receipt.SessionID != a.SessionID) {
			return nil
		}
		switch {
		case receipt.Cancelled:
			return s.settleLogicalInput(ctx, st, c, *input, "cancelled", handoff)
		case receipt.Undispatched || receipt.Refused && harnesswire.SendRefusalOf(receipt.Code) != harnesswire.FailSend:
			err = st.RequeueConversationInput(ctx, c.MachineID, c.SessionID, *input, "")
			if err == nil && receipt.Undispatched {
				s.logical.wake(c.MachineID, c.SessionID)
			}
			return err
		case receipt.Refused:
			return s.settleLogicalInput(ctx, st, c, *input, "rejected", handoff)
		case receipt.Applied ||
			input.DispatchID == "legacy" && receipt.Accepted && s.legacyInputReceipt(ctx, a.MachineID, a.SessionID, input.ClientMsgID):
			return s.applyLogicalInput(ctx, st, c, *input, handoff)
		case receipt.Accepted && !input.Accepted:
			return st.ObserveConversationInput(ctx, c.MachineID, c.SessionID, input.ClientMsgID, c.Epoch, false)
		}
		return nil
	}
	if input == nil {
		input, err = st.ClaimConversationInput(ctx, c.MachineID, c.SessionID, c.Epoch)
		if err != nil {
			return err
		}
	}
	if input == nil {
		if automaticSwitch(c.Switch) && s.isMain(ctx, c.SessionID) {
			return s.resumeMain(ctx, c)
		}
		return nil
	}
	return s.sendReservedInput(ctx, st, c, input, handoff, nil)
}

// sendReservedInput is the only physical send for a recorded input. An idle
// caller can take the head synchronously and receive the original node reply.
func (s *Service) sendReservedInput(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation, input *managerstore.ConversationInput, handoff mainHandoff, inline *json.RawMessage) (retErr error) {
	a, _ := c.Active()
	var err error
	// Until the input call is attempted, local validation/restore failures prove
	// no message was sent. Do not strand that input as an ambiguous crash claim.
	dispatched := false
	defer func() {
		if retErr == nil || dispatched {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		// A synchronous grant refusal is final only after this reservation
		// is no longer dispatchable. Never reject an already queued caller.
		if inline != nil && refusedWith(retErr, proto.CodeNodeOutdated) {
			if err := st.ResolveConversationDelivery(cleanup, c.MachineID, c.SessionID, *input, "", "rejected"); err != nil {
				s.logf("assistant: settle refused input: %v", err)
				retErr = &rpc.Error{Code: assistantwire.CodeDeliveryUnknown, Data: json.RawMessage(`{"delivered":"unknown"}`)}
			}
			return
		}
		// Restore can contend with a native write before dispatch. Keep the
		// reservation in order and acknowledge the durable queue to the caller.
		if refusedWith(retErr, assistantwire.CodeConversationBusy) {
			retErr = st.RequeueConversationInput(cleanup, c.MachineID, c.SessionID, *input, "")
			return
		}
		operation := ""
		if c.Switch != nil && !errors.Is(retErr, apierr.ErrOffline) && !errors.Is(retErr, context.Canceled) && !errors.Is(retErr, context.DeadlineExceeded) {
			operation = c.Switch.OperationID
		}
		if err := st.RequeueConversationInput(cleanup, c.MachineID, c.SessionID, *input, operation); err != nil {
			retErr = errors.Join(retErr, err)
			return
		}
		if c.Switch != nil {
			if next, err := st.LogicalConversation(cleanup, c.MachineID, c.SessionID); err == nil {
				s.logicalRebind(cleanup, next)
			}
		}
		s.historyWake()
	}()
	var queued logicalInput
	if err = json.Unmarshal(input.Payload, &queued); err != nil {
		return err
	}
	if queued.Transport != nil {
		queued.Transport.Hold = nil
		queued.Transport.InteractionHold = nil
		ctx = context.WithValue(ctx, logicalTransportKey{}, *queued.Transport)
	}
	delete(queued.Params, "supervision_instructions") // An older manager may have queued this for an older node.
	if a.Ordinal > 1 && inline == nil {
		// Execution choices were resolved against the source when this input was
		// queued. Only its content/provenance travels; the activated target owns
		// launcher/model/permission and process-specific configuration.
		for _, key := range []string{"launcher", "model", "effort", "permission_mode", "config_dir", "model_fingerprint", "runtime", "external"} {
			delete(queued.Params, key)
		}
		queued.Params["launcher"], queued.Params["model"], queued.Params["effort"], queued.Params["permission_mode"] = a.Launcher, a.Model, a.Effort, a.PermissionMode
	}
	if mode, err := s.chatMode(ctx, c.SessionID); err != nil {
		return err
	} else if mode != "" {
		// An older manager could queue the record during a switch. Consume it locally without
		// settling the switch, so the next real input still gets the handoff.
		text, _ := queued.Params["text"].(string)
		item := proto.Item{Role: "user", Kind: proto.KindText, Text: text, ClientMsgID: input.ClientMsgID}
		if in := prompts.TranscriptInjection(item); in != nil && in.State == "task_end" {
			if err := st.ResolveConversationDelivery(ctx, c.MachineID, c.SessionID, *input, "", "accepted"); err != nil {
				return err
			}
			s.historyWake()
			return nil
		}
		queued.Params["permission_mode"] = mode
	}
	if c.Switch != nil {
		text, _ := queued.Params["text"].(string)
		queued.Params["text"] = handoff.RenderSegment(string(s.lang(ctx)), text)
	}
	if c.Epoch > 1 {
		if _, err := s.logicalPhysical(ctx, a.MachineID, "assistant.segment.restore", map[string]any{"session_id": a.SessionID}); err != nil {
			return err
		}
	}
	physical := cloneLogicalParams(queued.Params, a)
	if err := s.attachRoomFiles(ctx, a.MachineID, physical, queued.RoomFiles); err != nil {
		return err
	}
	dispatch, err := s.reserveSegmentDispatch(ctx, a.MachineID, "assistant.segment.input", a.Engine, map[string]any{"session_id": a.SessionID, "client_msg_id": input.ClientMsgID})
	if err != nil {
		if refusedWith(err, proto.CodeNodeOutdated) {
			return err
		}
		// A grant cannot start a turn. Keep the same reservation and
		// active target when the admission service is unavailable.
		return nil
	}
	if queued.Relay != "" {
		live, err := s.relayStillPending(ctx, c.SessionID, queued.Relay)
		if err != nil {
			return nil
		}
		if !live {
			return s.settleLogicalInput(ctx, st, c, *input, "cancelled", handoff)
		}
	}
	var sendErr error
	var response json.RawMessage
	var accepted, applied bool
	err = st.WithConversationEpoch(ctx, c.MachineID, c.SessionID, c.Epoch, func(current *managerstore.LogicalConversation) error {
		active, ok := current.Active()
		if !ok || active.ID != a.ID {
			return managerstore.ErrConversationEpoch
		}
		won, err := st.DispatchConversationInput(ctx, c.MachineID, c.SessionID, input.ClientMsgID, c.Epoch, dispatch)
		if err != nil || !won {
			return err
		}
		dispatched = true
		input.DispatchID = dispatch
		if dispatch != "legacy" {
			physical["dispatch_id"] = dispatch
		}
		var finish func(bool) supervision.RunUpdate
		if inline == nil && len(queued.Targets) > 0 {
			mid, _ := physical[assistantwire.SupervisionMidTurnParam].(bool)
			finish = s.supervise.runs.OfferTurn(s.sessionKey(c.MachineID, c.SessionID), queued.Targets, queued.Receipts, mid, time.Now())
		}
		send := func(params map[string]any) (json.RawMessage, error) {
			return s.logicalPhysical(devicewire.WithLogicalInput(ctx), a.MachineID, queued.Method, params)
		}
		if inline != nil {
			text, _ := physical["text"].(string)
			once, _ := physical["once_id"].(string)
			if original, authored := prompts.BeforePersonaAuthorship(text); dispatch == "legacy" && authored && once != "" && input.ClientMsgID == "segment-once:"+once && !prompts.KeepsRelayClientID(original) {
				delete(physical, "client_msg_id")
			}
			var handled bool
			response, handled, sendErr = s.sendLegacyInput(ctx, c.MachineID, c.SessionID, queued.Method, physical, send)
			if !handled {
				response, sendErr = send(physical)
			}
			*inline = response
		} else {
			response, sendErr = send(physical)
		}
		accepted, applied = assistantwire.SegmentInputResult(response)
		if needsNativeApplication(a, dispatch) {
			applied = false
		}
		if finish != nil {
			if u := finish(sendErr == nil && applied); len(u.Targets) > 0 {
				s.recordSupervisionRuns(context.WithoutCancel(ctx), u)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !dispatched {
		return nil
	}
	outcome := "accepted"
	if sendErr == nil {
		if accepted {
			if err := st.ObserveConversationInput(ctx, c.MachineID, c.SessionID, input.ClientMsgID, c.Epoch, applied); err != nil {
				return err
			}
			if !applied {
				if inline != nil {
					*inline = nil
				}
				return nil
			}
		} else {
			if inline != nil {
				*inline = nil
			}
			outcome = "in_doubt"
		}
	} else {
		outcome = "in_doubt"
		if logicalNotTaken(sendErr) {
			// Concurrent admissions can both see an empty queue. A busy
			// successor took nothing, so keep the claim in order for idle.
			if code, _ := relayErrCode(sendErr); harnesswire.SendRefusalOf(code) != harnesswire.FailSend || errors.Is(sendErr, apierr.ErrOffline) || code == "held_ahead" {
				return st.RequeueConversationInput(ctx, c.MachineID, c.SessionID, *input, "")
			}
			outcome = "rejected"
		}
	}
	if inline == nil && outcome == "accepted" {
		s.logicalAnswerApplied(ctx, c, queued)
	}
	if err := s.settleLogicalInput(ctx, st, c, *input, outcome, handoff); err != nil {
		// Another admission can hold the epoch while this receipt settles.
		// The applied observation is durable. Never report it as unsent.
		if errors.Is(err, managerstore.ErrConversationLockBusy) && inline != nil && outcome == "accepted" {
			s.logical.wake(c.MachineID, c.SessionID)
			return nil
		}
		return err
	}
	return sendErr
}

// Recover the effects of an applied input even if neither its original
// caller nor its turn offer survived to observe the receipt.
func (s *Service) applyLogicalInput(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation, input managerstore.ConversationInput, handoff mainHandoff) error {
	var q logicalInput
	if err := json.Unmarshal(input.Payload, &q); err != nil {
		return err
	}
	s.logicalAnswerApplied(ctx, c, q)
	return s.settleLogicalInput(ctx, st, c, input, "accepted", handoff)
}

func (s *Service) logicalAnswerApplied(ctx context.Context, c *managerstore.LogicalConversation, q logicalInput) {
	if q.Action == nil {
		return
	}
	ctx = ownerfence.WithAction(ctx, *q.Action)
	if q.Answer != "" {
		ctx = withAgentSend(ctx, q.Answer)
	}
	s.supervisedWriteDelivered(ctx, c.MachineID, q.Method, q.Params)
}

func (s *Service) settleLogicalInput(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation, input managerstore.ConversationInput, outcome string, handoff mainHandoff) error {
	operation := ""
	if c.Switch != nil && outcome != "cancelled" {
		operation = c.Switch.OperationID
	}
	if err := st.ResolveConversationDelivery(ctx, c.MachineID, c.SessionID, input, operation, outcome); err != nil {
		return err
	}
	s.logicalChanged()
	if c.Switch != nil {
		if outcome == "accepted" {
			s.ruleFiles.Reloaded(ctx, c.SessionID)
			s.knowledge.Carried(ctx, s.sessionKey(c.MachineID, c.SessionID), handoff.Rules)
		}
		next, err := st.LogicalConversation(ctx, c.MachineID, c.SessionID)
		if err != nil {
			return err
		}
		s.logicalRebind(ctx, next)
	}
	if outcome != "in_doubt" {
		s.logical.wake(c.MachineID, c.SessionID)
		s.logicalRelaySettled(ctx, c.MachineID, c.SessionID, input.ClientMsgID)
	}
	return nil
}

func (s *Service) logicalSwitchHandoff(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation) (mainHandoff, error) {
	raw, err := s.logicalHistoryCall(ctx, st, c, DeviceAssistantHandoff, json.RawMessage(`{}`))
	if err != nil {
		return mainHandoff{}, err
	}
	var h mainHandoff
	if err = json.Unmarshal(raw, &h); err != nil {
		return h, err
	}
	previousSummary := h.Summary
	h.Summary = ""
	if a, ok := c.Active(); ok {
		if history, ok := s.store().(conversationHistoryStore); ok {
			source, err := history.ConversationHistory(ctx, a.MachineID, a.SessionID)
			if err != nil {
				return h, err
			}
			if source != nil && source.SummaryKnown && strings.TrimSpace(source.Summary) != "" {
				h.Summary = source.Summary
				return h, nil
			}
		}
	}
	// The source engine's own compaction result is always preferred. The logical
	// handoff already reads persisted summaries; ask its active source once too.
	if a, ok := c.Active(); ok {
		var source mainHandoff
		if err = s.physicalHistoryCall(ctx, a.MachineID, DeviceAssistantHandoff, map[string]any{"session_id": a.SessionID}, &source); err == nil && strings.TrimSpace(source.Summary) != "" {
			h.Summary = source.Summary
			return h, nil
		}
	}
	if len(h.Recent) == 0 {
		return h, nil
	}
	page, err := s.logicalHistoryPage(ctx, st, c, historyParams{Limit: 500, LazyImages: true})
	if err != nil {
		return h, err
	}
	input, partial := rollover.SummaryInput(page.Items, c.SessionID, page.History, previousSummary, page.Partial, page.HasMore != nil && *page.HasMore)
	h.Partial = h.Partial || partial
	call, err := checkModelCall(assistantwire.ModelCompleteParams{System: prompts.RenderSegmentSummary(answerLanguage(s.hello(ctx).Locale)), Messages: []assistantwire.ModelMessage{{Role: "user", Content: string(input)}}, MaxTokens: 2048})
	if err != nil {
		return h, err
	}
	result, err := rollover.WaitLogicalSummary(ctx, func() (assistantwire.ModelCompleteResult, error) {
		out, err := s.runModelCall(ctx, purposeConversationHandoff, "conversation handoff", "conversation handoff", call)
		if err != nil {
			return assistantwire.ModelCompleteResult{}, err
		}
		value, ok := out.(assistantwire.ModelCompleteResult)
		if !ok {
			return value, errors.New("invalid summary result")
		}
		return value, nil
	})
	if err != nil {
		return h, err
	}
	h.Summary = result.Text
	return h, nil
}

// Node receipts are scoped by logical identity as well as the public operation ID.
func logicalNodeOperation(c *managerstore.LogicalConversation, operation string) string {
	data, _ := json.Marshal([3]string{c.MachineID, c.SessionID, operation})
	digest := sha256.Sum256(data)
	return "segment-" + hex.EncodeToString(digest[:])
}
